package facts

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"runtime"
	"slices"
	"testing"

	"github.com/klauspost/compress/gzip"

	"github.com/colligo-go/colligo/internal/format"
)

func bgzfBlock(t testing.TB, text []byte, level int) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := gzip.NewWriterLevel(&out, level)
	if err != nil {
		t.Fatal(err)
	}
	w.Extra = []byte{'B', 'C', 2, 0, 0, 0}
	if _, err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := out.Bytes()
	binary.LittleEndian.PutUint16(raw[16:], uint16(len(raw)-1))
	return raw
}

func said(res Result) []string {
	out := []string{"content " + res.Content}
	for _, f := range res.Facts {
		out = append(out, fmt.Sprintf("%s %s %s", f.Kind, f.ExtractorVersion, f.Value))
	}
	slices.Sort(out)
	return out
}

func readOneBlockAtATime(t testing.TB, data []byte, declared string, beside ...consumer) Result {
	t.Helper()
	ctx, src := context.Background(), bytes.NewReader(data)
	rg := newRing(bufferCount, bufferSize)
	first, err := rg.start(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	bgzf, _ := format.Lookup(format.ContainerBgzf)
	container := bgzf.NewExtractor()
	res, found := Result{Container: format.ContainerGzip}, collector{}
	if _, err := rg.run(ctx, src, first, append(beside, sink(container), payload(container, declared, false, &res, &found))); err != nil {
		t.Fatal(err)
	}
	fs, err := container.Finish()
	if err != nil {
		t.Fatal(err)
	}
	found.add(fs)
	res.Facts = found.facts
	return res
}

func requireSameFacts(t testing.TB, data []byte, declared string) Result {
	t.Helper()
	res, err := Compute(context.Background(), bytes.NewReader(data), Options{Format: declared})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := said(res), said(readOneBlockAtATime(t, data, declared)); !slices.Equal(got, want) {
		t.Fatalf("the blocks inflated in parallel say\n%q\nand one at a time\n%q", got, want)
	}
	return res
}

func blocksOf(t testing.TB, rng *rand.Rand, text []byte, level func() int) [][]byte {
	t.Helper()
	var out [][]byte
	for len(text) > 0 {
		n := min(len(text), 1+rng.Intn(65280))
		out = append(out, bgzfBlock(t, text[:n], level()))
		text = text[n:]
	}
	return append(out, format.BGZFEOFBlock())
}

func TestBlocksInflatedInParallelSayWhatTheySayOneAtATime(t *testing.T) {
	stored, packed := func() int { return gzip.NoCompression }, func() int { return gzip.DefaultCompression }
	damages := map[string]func(rng *rand.Rand, blocks [][]byte) [][]byte{
		"none":                func(_ *rand.Rand, blocks [][]byte) [][]byte { return blocks },
		"no block at the end": func(_ *rand.Rand, blocks [][]byte) [][]byte { return blocks[:len(blocks)-1] },
		"cut": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			all := slices.Concat(blocks...)
			return [][]byte{all[:18+rng.Intn(len(all)-18)]}
		},
		"a byte changed": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return [][]byte{flipOne(rng, slices.Concat(blocks...), 18)}
		},
		"a byte of the first": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return append([][]byte{flipOne(rng, blocks[0], 18)}, blocks[1:]...)
		},
		"bytes taken out": func(rng *rand.Rand, blocks [][]byte) [][]byte { return shiftOne(rng, blocks, nil) },
		"bytes put in":    func(rng *rand.Rand, blocks [][]byte) [][]byte { return shiftOne(rng, blocks, randomBytes(3, 40)) },
		"a size that is wrong": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func(b []byte) []byte { b[16] ^= byte(1 + rng.Intn(255)); return b })
		},
		"a size of almost nothing": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func(b []byte) []byte { b[16], b[17] = 3, 0; return b })
		},
		"a block of plain gzip": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return gz(t, makeFastq(3)) })
		},
		"another extra field": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return blockWithAnotherField(t, makeFastq(3)) })
		},
		"a block of nothing": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return format.BGZFEOFBlock() })
		},
		"two members in one": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return twoMembersInOneBlock(t) })
		},
		"more than a block": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return bgzfBlock(t, make([]byte, 65537), gzip.BestSpeed) })
		},
		"exactly a block": func(rng *rand.Rand, blocks [][]byte) [][]byte {
			return replaceOne(rng, blocks, func([]byte) []byte { return bgzfBlock(t, make([]byte, 65536), gzip.BestSpeed) })
		},
		"a header not of use": func(_ *rand.Rand, blocks [][]byte) [][]byte { blocks[0][3] |= 0x80; return blocks },
	}
	texts := map[string]struct {
		text  []byte
		level func() int
	}{
		"reads":              {incompressibleFastq(1_500), packed},
		"reads not packed":   {makeFastq(5_500), stored},
		"bytes of no format": {randomBytes(5, 1_200_000), packed},
		"zeros":              {make([]byte, 400_000), packed},
		"few reads":          {makeFastq(4), packed},
	}
	for what, of := range texts {
		for how, damage := range damages {
			t.Run(what+", "+how, func(t *testing.T) {
				t.Parallel()
				for seed := range int64(3) {
					rng := rand.New(rand.NewSource(seed))
					blocks := blocksOf(t, rng, of.text, of.level)
					requireSameFacts(t, slices.Concat(damage(rng, blocks)...), []string{"", format.ContentFastq, format.ContentGTF}[seed])
				}
			})
		}
	}
}

func TestADamageAfterAChunkOfTheReadEndsIsSaidAtTheSameByte(t *testing.T) {
	text := incompressibleFastq(1_200)
	for seed := range int64(60) {
		rng := rand.New(rand.NewSource(seed))
		blocks := blocksOf(t, rng, text, func() int { return []int{gzip.NoCompression, gzip.DefaultCompression}[rng.Intn(2)] })
		requireSameFacts(t, flipOne(rng, slices.Concat(blocks...), sniffSize), "")
	}
}

func flipOne(rng *rand.Rand, raw []byte, from int) []byte {
	out := bytes.Clone(raw)
	out[from+rng.Intn(len(out)-from)] ^= byte(1 + rng.Intn(255))
	return out
}

func shiftOne(rng *rand.Rand, blocks [][]byte, more []byte) [][]byte {
	all := slices.Concat(blocks...)
	at := 18 + rng.Intn(len(all)-18)
	if more != nil {
		return [][]byte{all[:at], more, all[at:]}
	}
	return [][]byte{all[:at], all[min(len(all), at+1+rng.Intn(40)):]}
}

func replaceOne(rng *rand.Rand, blocks [][]byte, with func([]byte) []byte) [][]byte {
	at := 1 + rng.Intn(len(blocks)-1)
	blocks[at] = with(bytes.Clone(blocks[at]))
	return blocks
}

func blockWithAnotherField(t testing.TB, text []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Extra = []byte{'X', 'Y', 1, 0, 7, 'B', 'C', 2, 0, 0, 0}
	w.Name = "reads.fastq"
	if _, err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := out.Bytes()
	binary.LittleEndian.PutUint16(raw[21:], uint16(len(raw)-1))
	return raw
}

func twoMembersInOneBlock(t testing.TB) []byte {
	t.Helper()
	raw := slices.Concat(bgzfBlock(t, makeFastq(2), gzip.DefaultCompression), gz(t, makeFastq(3)))
	binary.LittleEndian.PutUint16(raw[16:], uint16(len(raw)-1))
	return raw
}

func TestABlockIsNeverWaitedForWhenItsReaderFailed(t *testing.T) {
	b := &block{done: make(chan bool, 1)}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the reader of the block did not fail")
			}
		}()
		(*inflater)(nil).inflate(b)
	}()
	select {
	case whole := <-b.done:
		if whole {
			t.Error("the block is taken for a whole one")
		}
	default:
		t.Error("the block is waited for without end")
	}
}

func TestAWholeBGZFIsInflatedInParallelToItsEnd(t *testing.T) {
	reads := incompressibleFastq(6_000)
	file := make(chan *chunk, 1)
	file <- &chunk{data: bgzf(t, reads, true)}
	close(file)
	err := inflateBlocks(context.Background(), &chanReader{in: file, release: func(*chunk) {}}, func(_ context.Context, src payloadSource) error {
		text, err := src.open()
		if err != nil {
			return err
		}
		if got, err := io.ReadAll(text); err != nil || !bytes.Equal(got, reads) {
			t.Errorf("%d bytes of %d (%v)", len(got), len(reads), err)
		}
		if src.(*blockReader).plain != nil {
			t.Error("the end of a whole file was read one block at a time")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheNumberOfProcessorsChangesNoFact(t *testing.T) {
	data := flipOne(rand.New(rand.NewSource(1)), bgzf(t, incompressibleFastq(1_500), true), sniffSize)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	want := said(computeBytes(t, data))
	for _, n := range []int{1, 2, 3, 16} {
		runtime.GOMAXPROCS(n)
		if got := said(computeBytes(t, data)); !slices.Equal(got, want) {
			t.Errorf("with %d processors it says\n%q\nand not\n%q", n, got, want)
		}
	}
}
