//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package fsaccess

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func at(path string) Path { return func(FSAccess) string { return path } }

func TestLockedTellsAHeldLockFromAFileLeftBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	if held, err := Locked(at(path)); err != nil || held {
		t.Fatalf("no lock file: held %v (%v)", held, err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if held, err := Locked(at(path)); err != nil || held {
		t.Fatalf("a file a killed process left: held %v (%v)", held, err)
	}
	lock, err := OS{}.Lock(at(path))
	if err != nil {
		t.Fatalf("a file a killed process left blocks the next one: %v", err)
	}
	defer lock.Close()
	if held, err := Locked(at(path)); err != nil || !held {
		t.Fatalf("a held lock: held %v (%v)", held, err)
	}
}

func TestALockWaitsForALookThatEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	holder, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(2 * lockPause)
		holder.Close()
	}()
	lock, err := OS{}.Lock(at(path))
	if err != nil {
		t.Fatalf("a lock held for a moment: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestALockOverARemovedFileIsNotALock(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	first, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if stillAt(first, path) {
		t.Fatal("a lock whose file is gone still counts")
	}
	second, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if stillAt(first, path) || !stillAt(second, path) {
		t.Fatal("the lock of the file that is there now is the one that counts")
	}
}
