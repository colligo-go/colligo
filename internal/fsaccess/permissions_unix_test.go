//go:build unix

package fsaccess

import (
	"os"
	"path/filepath"
	"testing"
)

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func afterUmask(t *testing.T) (file, folder os.FileMode) {
	t.Helper()
	dir := t.TempDir()
	path, sub := filepath.Join(dir, "file"), filepath.Join(dir, "folder")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	return modeOf(t, path), modeOf(t, sub)
}

func TestWhatARestrictedNameCreatesIsForItsOwnerAlone(t *testing.T) {
	file, folder := afterUmask(t)
	for class, c := range map[string]struct {
		restricted   bool
		file, folder os.FileMode
	}{"public": {false, file, folder}, "restricted": {true, 0o600, 0o700}} {
		t.Run(class, func(t *testing.T) {
			dir := t.TempDir()
			at := func(parts ...string) created {
				return created{filepath.Join(append([]string{dir}, parts...)...), c.restricted}
			}
			if err := MkdirAll(at("ena", "PRJ1")); err != nil {
				t.Fatal(err)
			}
			for _, name := range []created{at("ena"), at("ena", "PRJ1")} {
				if got := modeOf(t, name.path); got != c.folder {
					t.Errorf("the folder %s has mode %04o, want %04o", name.path, got, c.folder)
				}
			}
			f, err := OS{}.OpenWrite(at("reads.part"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := WriteAtomically(OS{}, at("colligo.lock"), []byte("content")); err != nil {
				t.Fatal(err)
			}
			lock, err := OS{}.Lock(at(LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			for _, base := range []string{"reads.part", "colligo.lock", LockFileName} {
				if got := modeOf(t, filepath.Join(dir, base)); got != c.file {
					t.Errorf("%s has mode %04o, want %04o", base, got, c.file)
				}
			}
		})
	}
}

func TestATemporaryFileLeftBehindGivesItsPermissionsToNoFile(t *testing.T) {
	lock := created{filepath.Join(t.TempDir(), "colligo.lock"), true}
	if err := os.WriteFile(lock.path+".tmp", []byte("left by a killed run, and longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomically(OS{}, lock, []byte("content")); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, lock.path); got != 0o600 {
		t.Errorf("mode %04o, want 0600", got)
	}
	if raw, err := os.ReadFile(lock.path); err != nil || string(raw) != "content" {
		t.Errorf("%q %v", raw, err)
	}
}
