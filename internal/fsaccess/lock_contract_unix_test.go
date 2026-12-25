//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package fsaccess_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func TestALockIsHeldByOneAtATime(t *testing.T) {
	for name, c := range filesystems(t) {
		t.Run(name, func(t *testing.T) {
			p := secret.NewName(filepath.Join(c.dir, fsaccess.LockFileName))
			first, err := c.fsys.Lock(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.fsys.Lock(p); !errors.Is(err, fsaccess.ErrLocked) {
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
			if there, err := c.fsys.Exists(p.Raw); err != nil || there {
				t.Fatalf("the lock file stayed after the release: %v (%v)", there, err)
			}
		})
	}
}
