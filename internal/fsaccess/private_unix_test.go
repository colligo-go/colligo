//go:build unix

package fsaccess

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPrivateFileIsOneThatNobodyElseCanUse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "patient-123.key")
	for mode, allowed := range map[os.FileMode]bool{0o600: true, 0o400: true, 0o640: false, 0o604: false, 0o620: false, 0o601: false} {
		if err := os.WriteFile(p, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		data, err := ReadPrivate(named(p), 7)
		if allowed != (err == nil) || allowed != (string(data) == "content") {
			t.Errorf("mode %04o: %q, %v", mode, data, err)
		}
		if err != nil && (!strings.Contains(err.Error(), "chmod 600") || strings.Contains(err.Error(), "patient-123")) {
			t.Errorf("mode %04o: %v", mode, err)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadPrivate(named(p), 7); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "patient-123") {
		t.Errorf("a file that is not there: %v", err)
	}
	if err := os.WriteFile(p, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadPrivate(named(p), 6); err == nil || data != nil {
		t.Errorf("a file larger than the limit: %q, %v", data, err)
	}
}
