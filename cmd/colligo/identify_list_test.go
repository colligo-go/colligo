package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func identifyWithStdin(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runIdentifyWith(args, &out, &errb, cliReferences, strings.NewReader(stdin))
	return code, out.String(), errb.String()
}

type identifyDoc struct {
	Files []struct {
		Path   string `json:"path"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"files"`
	ExitCode int `json:"exit_code"`
}

func identifyJSON(t *testing.T, out string) identifyDoc {
	t.Helper()
	var doc identifyDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return doc
}

func TestIdentifyFilesFromNamesTheMissingLineAndStillIdentifiesTheOthers(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "known.fa", []byte(cliFasta))
	list := put(t, dir, "refs.txt", []byte("\xef\xbb\xbf# references\r\nknown.fa\r\n\r\ngone.fa\r\n"))
	code, out, errText := identifyWithStdin(t, "", "--files-from", list, "--json")
	if code != verifier.ExitFatal {
		t.Fatalf("exit %d\n%s\n%s", code, out, errText)
	}
	doc := identifyJSON(t, out)
	if len(doc.Files) != 2 {
		t.Fatalf("%d files, want 2:\n%s", len(doc.Files), out)
	}
	if doc.Files[0].Status != verifier.IdentityIdentified {
		t.Errorf("known.fa is %s", doc.Files[0].Status)
	}
	if doc.Files[1].Status != verifier.StatusUnreadable || !strings.Contains(doc.Files[1].Reason, "list line 4") {
		t.Errorf("the missing line: %+v", doc.Files[1])
	}
}

func TestIdentifyFilesFromReadsAPathListedTwiceOnce(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "known.fa", []byte(cliFasta))
	list := put(t, dir, "refs.txt", []byte("known.fa\n./known.fa\n"))
	_, out, _ := identifyWithStdin(t, "", "--files-from", list, "--json")
	if doc := identifyJSON(t, out); len(doc.Files) != 1 {
		t.Errorf("%d answers for one file listed twice", len(doc.Files))
	}
}

func TestIdentifyFilesFromIsRelativeToTheFolderOfTheList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "refs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "known.fa", []byte(cliFasta))
	list := put(t, dir, "list.txt", []byte("known.fa\n"))
	t.Chdir(t.TempDir())
	code, out, errText := identifyWithStdin(t, "", "--files-from", list, "--json")
	if code != verifier.ExitOK || identifyJSON(t, out).Files[0].Status != verifier.IdentityIdentified {
		t.Fatalf("exit %d\n%s\n%s", code, out, errText)
	}
}

func TestIdentifyFilesFromStandardInputIsRelativeToTheWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "known.fa", []byte(cliFasta))
	t.Chdir(dir)
	code, out, errText := identifyWithStdin(t, "known.fa\n", "--files-from", "-", "--json")
	if code != verifier.ExitOK || identifyJSON(t, out).Files[0].Status != verifier.IdentityIdentified {
		t.Fatalf("exit %d\n%s\n%s", code, out, errText)
	}
}

func TestIdentifyFilesFromComesAfterThePathArguments(t *testing.T) {
	dir := t.TempDir()
	first := put(t, dir, "first.fa", []byte(">x\nACGT\n"))
	put(t, dir, "known.fa", []byte(cliFasta))
	list := put(t, dir, "refs.txt", []byte("known.fa\n"))
	_, out, _ := identifyWithStdin(t, "", "--files-from", list, "--json", first)
	doc := identifyJSON(t, out)
	if len(doc.Files) != 2 || !strings.HasSuffix(doc.Files[0].Path, "first.fa") || !strings.HasSuffix(doc.Files[1].Path, "known.fa") {
		t.Errorf("order of the answers: %+v", doc.Files)
	}
}

func TestIdentifyFilesFromUsageErrorsReadNothing(t *testing.T) {
	dir := t.TempDir()
	empty := put(t, dir, "empty.txt", []byte("# nothing\n\n"))
	folder := put(t, dir, "folder.txt", []byte(".\n"))
	cases := map[string][]string{
		"a list that does not exist": {"--files-from", filepath.Join(dir, "missing.txt")},
		"a list that names no file":  {"--files-from", empty},
		"a line that names a folder": {"--files-from", folder},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, out, errText := identifyWithStdin(t, "", args...)
			if code != verifier.ExitUsage || out != "" || !strings.HasPrefix(errText, "colligo identify: --files-from") {
				t.Errorf("exit %d, stdout %q, stderr %q", code, out, errText)
			}
		})
	}
}
