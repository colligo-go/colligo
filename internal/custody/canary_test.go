package custody

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func TestTheCanaryIsWrittenOnceAndReadEveryTime(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, fsaccess.CanaryFileName)
	if err := Canary(context.Background(), secret.NewName(folder)); err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(path)
	if err != nil || len(whole) != 128<<10 {
		t.Fatalf("%d bytes (%v)", len(whole), err)
	}
	changed := append([]byte{}, whole...)
	changed[70000] ^= 1
	for what, content := range map[string][]byte{"one bit": changed, "cut": whole[:len(whole)-1], "longer": append(append([]byte{}, whole...), 0), "empty": {}} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		var failed *CanaryError
		if err := Canary(context.Background(), secret.NewName(folder)); !errors.As(err, &failed) || failed.Severity() != model.Fatal {
			t.Errorf("%s: %v", what, err)
		}
		if left, err := os.ReadFile(path); err != nil || len(left) != len(content) {
			t.Errorf("%s: the canary was written over: %d bytes (%v)", what, len(left), err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Canary(context.Background(), secret.NewName(folder)); err != nil {
		t.Errorf("after it was removed: %v", err)
	}
}

func TestAStoppedCanaryIsNotAFailedOne(t *testing.T) {
	folder := secret.NewName(t.TempDir())
	if err := Canary(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	var failed *CanaryError
	if err := Canary(ctx, folder); !errors.Is(err, context.Canceled) || errors.As(err, &failed) {
		t.Errorf("got %v", err)
	}
}
