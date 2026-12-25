package custody

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestVerifyNeverReadsASupersededFile(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET status = 'superseded' WHERE path = ?`, big)
	if err := os.WriteFile(s.path(big), []byte("not the bytes that were downloaded"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{Gated, Deep, TrustMtime} {
		res := s.verify(Options{Mode: mode})
		if _, read := byPath(res)[big]; read || len(res.Files) != 2 || res.NotDone != 0 {
			t.Fatalf("mode %v: files %+v, not done %d: a superseded file is outside custody, neither read nor counted", mode, res.Files, res.NotDone)
		}
	}
	var status string
	if err := s.query(`SELECT status FROM files WHERE path = ?`, big).Scan(&status); err != nil || status != "superseded" {
		t.Fatalf("status %s (%v)", status, err)
	}
}

func TestAFileWhoseDownloadFailedACheckIsInvalidInStatus(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET status = 'invalid' WHERE path = ?`, big)
	c := custodyByPath(s.status(StatusOptions{}))[big]
	if c.Custody != CustodyInvalid || !strings.Contains(c.Reason, "its download failed a check") {
		t.Fatalf("custody %+v", c)
	}
}

func TestALastReadWhoseTimeCannotBeReadIsNeverVerified(t *testing.T) {
	s := fetched(t)
	s.exec(`UPDATE files SET last_verified_at = 'yesterday' WHERE path = ?`, big)
	c := custodyByPath(s.status(StatusOptions{}))[big]
	if c.Custody != CustodyStale || !strings.Contains(c.Reason, "unreadable time (yesterday)") {
		t.Fatalf("custody %+v", c)
	}
}

func TestAFileReplacedWithTheSameSizeAndTimeIsCaughtByItsInode(t *testing.T) {
	s := fetched(t)
	path := s.path(big)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := path + ".copy"
	dst, err := os.Create(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	src.Close()
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(copyPath, path); err != nil {
		t.Fatal(err)
	}
	f := byPath(s.verify(Options{Mode: TrustMtime}))[big]
	if f.Outcome != Changed || f.BytesRead != 0 || f.Reason != "its inode changed since its last read, and it was not read" {
		t.Fatalf("trust-mtime result %+v", f)
	}
	if f := byPath(s.verify(Options{}))[big]; f.Outcome != Verified || f.BytesRead == 0 {
		t.Fatalf("gated result %+v: a new inode is a changed stat, so the gate reads it", f)
	}
}
