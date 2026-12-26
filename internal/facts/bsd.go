package facts

import (
	"encoding/json"
	"fmt"
	"math/bits"

	"github.com/colligo-go/colligo/model"
)

const (
	bsdSumKind  = "bsd_sum"
	bsdSumBlock = 1 << 10
)

type bsdSummer struct {
	sum  uint16
	size int64
}

func (b *bsdSummer) Write(p []byte) (int, error) {
	sum := b.sum
	for _, c := range p {
		sum = bits.RotateLeft16(sum, -1) + uint16(c)
	}
	b.sum = sum
	b.size += int64(len(p))
	return len(p), nil
}

type bsdSumValue struct {
	Sum    uint16 `json:"sum"`
	Blocks int64  `json:"blocks"`
}

func (b *bsdSummer) fact() (model.Fact, error) {
	return model.NewFact(bsdSumKind, "bsd_sum-1", bsdSumValue{Sum: b.sum, Blocks: (b.size + bsdSumBlock - 1) / bsdSumBlock})
}

// BSDSum writes the checksum of the command sum -r, 16 bits and the count of
// blocks of 1 KiB, in the one form that colligo compares.
func BSDSum(sum uint16, blocks int64) string {
	return fmt.Sprintf("%05d %d", sum, blocks)
}

// BSDSumOf is the BSDSum of a fact of the kind bsd_sum.
func BSDSumOf(value []byte) (string, error) {
	var v bsdSumValue
	if err := json.Unmarshal(value, &v); err != nil {
		return "", fmt.Errorf("the BSD sum kept for a file cannot be read: %w", err)
	}
	return BSDSum(v.Sum, v.Blocks), nil
}

// BSDSum is empty when the read did not take it (Options.ComputeBSDSum).
func (r Result) BSDSum() string {
	f, ok := r.Fact(bsdSumKind)
	if !ok {
		return ""
	}
	text, err := BSDSumOf(f.Value)
	if err != nil {
		return ""
	}
	return text
}
