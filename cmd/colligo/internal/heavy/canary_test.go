package heavy

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/verifier"
)

func TestAChangedCanaryStopsACommandBeforeItReadsTheStudy(t *testing.T) {
	c := newCLI(t, publicENA)
	if code, out, said := c.fetch("--config", c.conf, "ena:PRJEB0001"); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s%s", code, out, said)
	}
	path := filepath.Join(c.dir, fsaccess.CanaryFileName)
	if err := os.WriteFile(path, []byte("another"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, said bytes.Buffer
	if code := Verify([]string{"--config", c.conf, "--deep"}, &out, &said); code != verifier.ExitFatal || out.Len() != 0 {
		t.Errorf("exit %d\n%s", code, out.String())
	}
	contains(t, said.String(), "canary_failed", "and not the data")
	db, err := sql.Open("sqlite", "file:"+filepath.Join(c.dir, "study.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var exit int
	if err := db.QueryRow(`SELECT exit_code FROM tool_runs ORDER BY id DESC LIMIT 1`).Scan(&exit); err != nil {
		t.Fatal(err)
	}
	if exit != verifier.ExitFatal {
		t.Errorf("the run ended with %d", exit)
	}
}
