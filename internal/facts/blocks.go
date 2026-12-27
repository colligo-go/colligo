package facts

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"runtime"
	"slices"

	"github.com/klauspost/compress/gzip"
	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/guard"
)

const maxInflaters = 8

type block struct {
	raw  []byte
	text []byte
	done chan bool
}

type blockReader struct {
	src    *chanReader
	work   chan *block
	blocks []block
	split  int
	given  int
	ended  bool
	text   []byte
	replay replay
	rest   chunkReader
	plain  io.Reader
}

func inflateBlocks(ctx context.Context, src *chanReader, read func(context.Context, payloadSource) error) error {
	inflaters := min(runtime.GOMAXPROCS(0), maxInflaters)
	r := &blockReader{src: src, blocks: make([]block, 2*inflaters)}
	r.work = make(chan *block, len(r.blocks))
	for i := range r.blocks {
		r.blocks[i].done = make(chan bool, 1)
	}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(inflaters + 1)
	for range inflaters {
		guard.Go(g, r.inflate)
	}
	guard.Go(g, func() error {
		defer close(r.work)
		return read(ctx, r)
	})
	return g.Wait()
}

type inflater struct {
	member gzip.Reader
	raw    bytes.Reader
}

func (r *blockReader) inflate() error {
	i := new(inflater)
	for b := range r.work {
		i.inflate(b)
	}
	return nil
}

func (i *inflater) inflate(b *block) {
	whole := false
	defer func() { b.done <- whole }()
	i.raw.Reset(b.raw)
	if i.member.Reset(&i.raw) != nil {
		return
	}
	declared := binary.LittleEndian.Uint32(b.raw[len(b.raw)-4:])
	room := int(min(declared, format.BGZFMaxBlock)) + 1
	b.text = slices.Grow(b.text[:0], room)
	for len(b.text) < room {
		n, err := i.member.Read(b.text[len(b.text):room])
		b.text = b.text[:len(b.text)+n]
		if err != nil {
			whole = err == io.EOF
			return
		}
	}
}

func (r *blockReader) open() (io.Reader, error) { return r, r.next() }

func (r *blockReader) consumed() int64 { return r.rest.at }

func (r *blockReader) Read(p []byte) (int, error) {
	for len(r.text) == 0 && r.plain == nil {
		if err := r.next(); err != nil {
			return 0, err
		}
	}
	if r.plain != nil {
		return r.plain.Read(p)
	}
	n := copy(p, r.text)
	r.text = r.text[n:]
	return n, nil
}

func (r *blockReader) next() error {
	for !r.ended && r.split-r.given < len(r.blocks) {
		r.splitOne()
	}
	if r.given == r.split {
		return io.EOF
	}
	b := r.block(r.given)
	if whole := <-b.done; !whole {
		return r.readPlainly()
	}
	r.given++
	r.replay.add(b)
	r.text = b.text
	return nil
}

func (r *blockReader) block(n int) *block { return &r.blocks[n%len(r.blocks)] }

func (r *blockReader) splitOne() {
	b := r.block(r.split)
	b.raw = slices.Grow(b.raw[:0], format.BGZFHeader)[:format.BGZFHeader]
	n, _ := io.ReadFull(r.src, b.raw)
	b.raw = b.raw[:n]
	size := format.BGZFBlockSize(b.raw)
	switch {
	case n == 0:
		r.ended = true
		return
	case size == 0:
		r.ended = true
		b.done <- false
	default:
		b.raw = slices.Grow(b.raw, size-n)[:size]
		more, _ := io.ReadFull(r.src, b.raw[n:])
		b.raw = b.raw[:n+more]
		r.work <- b
	}
	r.split++
}

func (r *blockReader) readPlainly() error {
	left := []io.Reader{bytes.NewReader(r.replay.raw)}
	for n := r.given; n < r.split; n++ {
		left = append(left, bytes.NewReader(r.block(n).raw))
	}
	r.rest = chunkReader{src: io.MultiReader(append(left, r.src)...), at: r.replay.at}
	plain, err := gzip.NewReader(&r.rest)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(io.Discard, plain, r.replay.text); err != nil {
		return err
	}
	r.plain = plain
	return nil
}

type replay struct {
	at   int64
	raw  []byte
	text int64
}

func (r *replay) add(b *block) {
	if at := r.at + int64(len(r.raw)); untilChunkEnds(at) <= int64(len(b.raw)) {
		*r = replay{at: at, raw: r.raw[:0]}
	}
	r.raw = append(r.raw, b.raw...)
	r.text += int64(len(b.text))
}

type chunkReader struct {
	src io.Reader
	at  int64
}

func (r *chunkReader) Read(p []byte) (int, error) {
	n, err := io.ReadFull(r.src, p[:min(int64(len(p)), untilChunkEnds(r.at))])
	r.at += int64(n)
	if err == io.ErrUnexpectedEOF {
		err = nil
	}
	return n, err
}

func untilChunkEnds(at int64) int64 {
	if at < sniffSize {
		return sniffSize - at
	}
	return bufferSize - (at-sniffSize)%bufferSize
}
