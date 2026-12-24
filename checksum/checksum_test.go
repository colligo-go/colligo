package checksum

import (
	"errors"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/model"
)

func TestVerifyPassesWithThePublishedVectors(t *testing.T) {
	if err := Verify(); err != nil {
		t.Fatalf("Verify() = %v, want nil", err)
	}
}

func TestEachHashIsTriedOnAnInputOfSeveralBlocks(t *testing.T) {
	longest := map[string]int{}
	for _, v := range vectors {
		longest[v.algorithm] = max(longest[v.algorithm], len(v.input))
	}
	for algorithm, block := range map[string]int{"BLAKE3": 16 << 10, "MD5": 64, "SHA-256": 55} {
		if longest[algorithm] <= block {
			t.Errorf("%s is tried on at most %d bytes: the code that handles longer inputs is another", algorithm, longest[algorithm])
		}
	}
}

func TestVerifyDetectsSabotage(t *testing.T) {
	original := vectors
	t.Cleanup(func() { vectors = original })

	sabotaged := make([]vector, len(original))
	copy(sabotaged, original)
	sabotaged[0].want = "0000000000000000000000000000000000000000000000000000000000000000"
	vectors = sabotaged

	err := Verify()
	if err == nil {
		t.Fatal("Verify() did not detect the sabotaged vector")
	}
	var selfTest *SelfTestError
	if !errors.As(err, &selfTest) {
		t.Fatalf("error is not a *SelfTestError: %v (%T)", err, err)
	}
	if selfTest.Severity() != model.Fatal {
		t.Errorf("Severity() = %q, want %q", selfTest.Severity(), model.Fatal)
	}
	msg := err.Error()
	for _, part := range []string{sabotaged[0].algorithm, sabotaged[0].want, selfTest.Got, "vector mismatch"} {
		if part == "" || !strings.Contains(msg, part) {
			t.Errorf("message %q does not name %q", msg, part)
		}
	}
}
