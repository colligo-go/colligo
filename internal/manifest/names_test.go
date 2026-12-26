package manifest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestARedactedManifestIsAttestedWithTheListOfItsNames(t *testing.T) {
	c := collected(t)
	list := "id,path\n"
	for i, f := range c.held.Files {
		id := strings.Repeat(string(rune('a'+i)), 16)
		list += id + "," + f.Name.String() + "\n"
		c.held.Files[i].Name = secret.NewName(id)
	}
	c.held.Classification, c.held.Redacted = "restricted", true
	c.write()
	names := filepath.Join(t.TempDir(), "names.csv")
	attest := func(text string) (Attestation, error) {
		t.Helper()
		must(t, os.WriteFile(names, []byte(text), 0o600))
		return Attest(context.Background(), secret.NewName(c.manifest), secret.NewName(c.root), AttestOptions{Names: secret.NewName(names)})
	}
	got, err := attest(list)
	if err != nil || got.Counts()[Conforming] != len(c.held.Files) {
		t.Fatalf("%v (%v)", got.Counts(), err)
	}
	for _, f := range got.Files {
		if printed := f.File.Name.String(); len(printed) != 16 {
			t.Errorf("a file prints %q", printed)
		}
	}
	for what, k := range map[string]struct{ text, says string }{
		"a list without one file": {strings.Join(strings.SplitAfter(list, "\n")[:4], ""), "does not have dddddddddddddddd"},
		"a path outside":          {"id,path\naaaaaaaaaaaaaaaa,../SECRET\n", "line 2 has no id with the path"},
		"no path":                 {"id\naaaaaaaaaaaaaaaa\n", "line 2 has no id with the path"},
		"an empty list":           {"id,path\n", "give --names"},
	} {
		_, err := attest(k.text)
		var malformed *FormatError
		if !errors.As(err, &malformed) || !strings.Contains(err.Error(), k.says) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := Attest(context.Background(), secret.NewName(c.manifest), secret.NewName(c.root), AttestOptions{}); err == nil || !strings.Contains(err.Error(), "give --names") {
		t.Errorf("without the list: %v", err)
	}
	c.held.Redacted = false
	c.write()
	if _, err := attest(list); err == nil || !strings.Contains(err.Error(), "take off --names") {
		t.Errorf("a manifest with its names: %v", err)
	}
}
