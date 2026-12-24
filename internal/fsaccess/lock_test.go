package fsaccess

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestALockIsHeldByOneAtATime(t *testing.T) {
	for name, c := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			p := at(filepath.Join(c.dir, LockFileName))
			first, err := c.fsys.Lock(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.fsys.Lock(p); !errors.Is(err, ErrLocked) {
				t.Fatalf("a second lock over a held one: %v", err)
			}
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			second, err := c.fsys.Lock(p)
			if err != nil {
				t.Fatalf("a lock after the first was released: %v", err)
			}
			if err := second.Close(); err != nil {
				t.Fatal(err)
			}
			if there, err := c.fsys.Exists(p); err != nil || there {
				t.Fatalf("the lock file stayed after the release: %v (%v)", there, err)
			}
		})
	}
}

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

func TestOpenWriteNeverFollowsALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "precious.txt")
	if err := os.WriteFile(target, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "reads.fastq.gz.part")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if f, err := (OS{}).OpenWrite(at(link)); err == nil {
		f.Close()
		t.Fatal("a .part that is a link was opened through it")
	}
}
