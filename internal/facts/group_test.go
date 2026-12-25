package facts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"testing"
)

func TestGroupHasherMatchesTheTreeGroupByGroup(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for _, size := range []int{0, 1, GroupSize - 1, GroupSize, GroupSize + 1, 2*GroupSize + 7, 3 * GroupSize} {
		data := make([]byte, size)
		rng.Read(data)
		_, want := buildTree(data, 1<<20).sum()
		count := GroupCount(int64(size))
		if count != len(want) {
			t.Fatalf("size %d: GroupCount %d, tree has %d groups", size, count, len(want))
		}
		for g := 0; g < count; g++ {
			h := NewGroupHasher(g, count == 1)
			end := min((g+1)*GroupSize, size)
			for off := g * GroupSize; off < end; off += 333_333 {
				if _, err := h.Write(data[off:min(off+333_333, end)]); err != nil {
					t.Fatal(err)
				}
			}
			if got := h.Sum(); got != want[g] {
				t.Fatalf("size %d group %d: %x, want %x", size, g, got, want[g])
			}
		}
	}
}

func TestGroupHasherRefusesMoreThanOneGroup(t *testing.T) {
	h := NewGroupHasher(0, false)
	if _, err := h.Write(make([]byte, GroupSize)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Write([]byte{1}); err == nil {
		t.Fatal("a byte past the group was accepted")
	}
}

func TestGroupCount(t *testing.T) {
	for size, want := range map[int64]int{0: 1, 1: 1, GroupSize: 1, GroupSize + 1: 2, 3 * GroupSize: 3, 3*GroupSize + 1: 4} {
		if got := GroupCount(size); got != want {
			t.Errorf("GroupCount(%d) = %d, want %d", size, got, want)
		}
	}
}

type failingSink struct {
	limit int
	seen  int
}

func (f *failingSink) Write(p []byte) (int, error) {
	f.seen += len(p)
	if f.seen > f.limit {
		return 0, errSinkFull
	}
	return len(p), nil
}

var errSinkFull = errors.New("sink full")

func TestSinksSeeEveryByteOfTheSingleRead(t *testing.T) {
	data := make([]byte, 3*bufferSize+17)
	rand.New(rand.NewSource(3)).Read(data)
	var copied bytes.Buffer
	counted := &countingReader{r: bytes.NewReader(data)}
	res, err := Compute(context.Background(), counted, Options{ComputeHashes: true, Sinks: []io.Writer{&copied}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied.Bytes(), data) {
		t.Fatal("the sink did not receive the file in order")
	}
	if counted.bytes != int64(len(data)) || res.Size != int64(len(data)) {
		t.Fatalf("read %d bytes for a file of %d", counted.bytes, len(data))
	}
}

func TestAFailingSinkEndsTheRead(t *testing.T) {
	data := make([]byte, 4*bufferSize)
	_, err := Compute(context.Background(), bytes.NewReader(data), Options{ComputeHashes: true, Sinks: []io.Writer{&failingSink{limit: bufferSize}}})
	if !errors.Is(err, errSinkFull) {
		t.Fatalf("error %v", err)
	}
}
