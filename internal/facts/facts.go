// Package facts reads a file once and derives from that single read the
// BLAKE3 tree, MD5, SHA-256 and the format facts.
package facts

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"sort"

	"github.com/klauspost/compress/gzip"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/model"
)

const (
	bufferSize   = 1 << 20
	bufferCount  = 8
	contentSize  = 256 << 10
	contentCount = 4
	sniffSize    = 64 << 10
)

type Options struct {
	Format        string
	ComputeHashes bool
	// Identify adds the identity facts, such as the seqcol digest of a
	// FASTA, to the same read.
	Identify bool
	// ComputeMD5 takes the MD5 of the file without the rest of ComputeHashes,
	// for the comparison with the checksums a source publishes.
	ComputeMD5 bool
	// ComputeBSDSum takes the checksum of the command sum, which is the only one
	// that some sources publish.
	ComputeBSDSum bool
	// ComputeTree takes the BLAKE3 root and its groups without the rest of
	// ComputeHashes, for the comparison with a root that is already known.
	ComputeTree bool
	// Sinks receive every byte of the read, in order, each in its own
	// goroutine beside the hashes and extractors: the .part writer of a
	// download is one. An error from a sink ends the read and is returned.
	Sinks []io.Writer
	// SkipExtractors runs no format extractor: the read computes only the
	// hashes, and the facts come from the store, keyed by the root
	// (WithStored). Content stays unknown for a compressed file.
	SkipExtractors bool
}

type Result struct {
	Size int64
	Root [32]byte
	// Groups holds one chaining value per 8 MiB group. A file of a single
	// group holds the root itself: a lone group is the root node.
	Groups    [][32]byte
	MD5       [16]byte
	SHA256    [32]byte
	Container string
	Content   string
	Facts     []model.Fact
}

func (r Result) RootHex() string   { return hex.EncodeToString(r.Root[:]) }
func (r Result) MD5Hex() string    { return hex.EncodeToString(r.MD5[:]) }
func (r Result) SHA256Hex() string { return hex.EncodeToString(r.SHA256[:]) }

func (r Result) Fact(kind string) (model.Fact, bool) {
	for _, f := range r.Facts {
		if f.Kind == kind {
			return f, true
		}
	}
	return model.Fact{}, false
}

type collector struct {
	facts []model.Fact
}

func (c *collector) add(f []model.Fact) { c.facts = append(c.facts, f...) }

func Compute(ctx context.Context, src io.Reader, opts Options) (Result, error) {
	rg := newRing(bufferCount, bufferSize)
	first, err := rg.start(ctx, src)
	if err != nil {
		return Result{}, err
	}
	res := Result{Container: format.DetectContainer(first.data)}

	var (
		tree   treeBuilder
		md5h   = md5.New()
		shah   = sha256.New()
		bsd    bsdSummer
		found  collector
		inner  format.Extractor
		contnr format.Extractor
	)
	switch {
	case res.Container == format.ContainerNone:
		res.Content = format.DetectContent(first.data)
		if !opts.SkipExtractors {
			inner = contentExtractor(opts.Format, res.Content, opts.Identify)
		}
	case opts.SkipExtractors:
	default:
		if v, ok := format.Lookup(res.Container); ok {
			contnr = v.NewExtractor()
		}
	}

	var consumers []consumer
	if opts.ComputeHashes || opts.ComputeTree {
		consumers = append(consumers, sink(&tree))
	}
	if opts.ComputeHashes {
		consumers = append(consumers, sink(shah))
	}
	if opts.ComputeHashes || opts.ComputeMD5 {
		consumers = append(consumers, sink(md5h))
	}
	if opts.ComputeBSDSum {
		consumers = append(consumers, sink(&bsd))
	}
	for _, w := range opts.Sinks {
		consumers = append(consumers, sink(w))
	}
	switch {
	case contnr != nil:
		consumers = append(consumers, sink(contnr), payload(contnr, opts.Format, opts.Identify, &res, &found))
	case inner != nil:
		consumers = append(consumers, sink(inner))
	}

	size, err := rg.run(ctx, src, first, consumers)
	if err != nil {
		return Result{}, err
	}
	res.Size = size

	if opts.ComputeHashes || opts.ComputeMD5 {
		copy(res.MD5[:], md5h.Sum(nil))
	}
	if opts.ComputeHashes || opts.ComputeTree {
		res.Root, res.Groups = tree.sum()
	}
	if opts.ComputeHashes {
		copy(res.SHA256[:], shah.Sum(nil))
		digests, err := digestsFact(res)
		if err != nil {
			return Result{}, err
		}
		found.add([]model.Fact{digests})
	}
	if opts.ComputeBSDSum {
		sum, err := bsd.fact()
		if err != nil {
			return Result{}, err
		}
		found.add([]model.Fact{sum})
	}
	for _, e := range []format.Extractor{contnr, inner} {
		if e == nil {
			continue
		}
		fs, err := e.Finish()
		if err != nil {
			return Result{}, err
		}
		found.add(fs)
	}
	res.Facts = found.facts
	sort.SliceStable(res.Facts, func(i, j int) bool {
		a, b := res.Facts[i], res.Facts[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ExtractorVersion < b.ExtractorVersion
	})
	return res, nil
}

func contentExtractor(declared, detected string, identify bool) format.Extractor {
	name := detected
	if declared != "" {
		name = declared
	}
	v, ok := format.Lookup(name)
	if !ok || v.Compressed() {
		return nil
	}
	return format.ExtractorFor(v, identify)
}

func sink(w io.Writer) consumer {
	return func(ctx context.Context, in <-chan *chunk, release func(*chunk)) error {
		for c := range in {
			_, err := w.Write(c.data)
			release(c)
			if err != nil {
				drain(in, release)
				return err
			}
		}
		return nil
	}
}

type payloadSource interface {
	open() (io.Reader, error)
	consumed() int64
}

type chanReader struct {
	in      <-chan *chunk
	release func(*chunk)
	cur     *chunk
	off     int
	given   int64
}

func (r *chanReader) open() (io.Reader, error) { return gzip.NewReader(r) }

func (r *chanReader) consumed() int64 { return r.given }

func (r *chanReader) Read(p []byte) (int, error) {
	for r.cur == nil || r.off == len(r.cur.data) {
		if r.cur != nil {
			r.release(r.cur)
			r.cur = nil
		}
		c, ok := <-r.in
		if !ok {
			return 0, io.EOF
		}
		r.cur, r.off = c, 0
	}
	n := copy(p, r.cur.data[r.off:])
	r.off += n
	r.given += int64(n)
	return n, nil
}

func (r *chanReader) finish() {
	if r.cur != nil {
		r.release(r.cur)
		r.cur = nil
	}
	drain(r.in, r.release)
}

type untilFailure struct {
	io.Reader
	reason error
}

func (r *untilFailure) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.reason, err = err, io.EOF
	}
	return n, err
}

func payload(container format.Extractor, declared string, identify bool, res *Result, found *collector) consumer {
	read := func(ctx context.Context, src payloadSource) error {
		report := func(decompressed int64, err error) {
			if r, ok := container.(format.PayloadReporter); ok {
				r.ReportPayload(src.consumed(), decompressed, err)
			}
		}
		inflated, err := src.open()
		if err != nil {
			report(0, err)
			return nil
		}
		content := &untilFailure{Reader: inflated}
		rg := newRing(contentCount, contentSize)
		first, err := rg.start(ctx, content)
		if err != nil {
			return err
		}
		res.Content = format.DetectContent(first.data)
		inner := contentExtractor(declared, res.Content, identify)
		var consumers []consumer
		if inner != nil {
			consumers = append(consumers, sink(inner))
		}
		decompressed, err := rg.run(ctx, content, first, consumers)
		if err != nil {
			return err
		}
		report(decompressed, content.reason)
		if inner == nil {
			return nil
		}
		fs, err := inner.Finish()
		if err != nil {
			return err
		}
		found.add(fs)
		return nil
	}
	return func(ctx context.Context, in <-chan *chunk, release func(*chunk)) error {
		cr := &chanReader{in: in, release: release}
		defer cr.finish()
		if res.Container == format.ContainerBgzf {
			return inflateBlocks(ctx, cr, read)
		}
		return read(ctx, cr)
	}
}

type digestsValue struct {
	MD5    string `json:"md5"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func digestsFact(r Result) (model.Fact, error) {
	return model.NewFact("digests", "digests-1", digestsValue{MD5: r.MD5Hex(), SHA256: r.SHA256Hex(), Size: r.Size})
}
