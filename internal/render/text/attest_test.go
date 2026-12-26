package text_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/render/text"
)

func TestAnAttestationSaysWhatTheSourcePublishedNoChecksumFor(t *testing.T) {
	const none, weak = "the source publishes no checksum for ", "the source publishes no other checksum for "
	for _, c := range []struct {
		checksum string
		files    int
		says     string
	}{
		{manifest.NoChecksum, 1, "what 1 file was when it left its source: " + none + "it, so it is the file that"},
		{manifest.NoChecksum, 2, "what 2 files were when they left their source: " + none + "them, so they are the files that"},
		{manifest.WeakChecksum, 1, "what 1 file was when it left its source, but for a sum of 16 bits: " + weak + "it,"},
		{manifest.WeakChecksum, 2, "what 2 files were when they left their source, but for a sum of 16 bits each: " + weak + "them,"},
	} {
		a := manifest.Attestation{Manifest: manifest.Manifest{StudyID: "demo"}, Files: []manifest.Attested{{State: manifest.Missing, File: manifest.File{SourceChecksum: c.checksum}}}}
		for range c.files {
			a.Files = append(a.Files, manifest.Attested{State: manifest.Conforming, File: manifest.File{SourceChecksum: c.checksum}})
		}
		o := options(a.ExitCode())
		o.Width = 400
		var out bytes.Buffer
		if err := text.Attest(&out, a, o); err != nil || !strings.Contains(out.String(), c.says) {
			t.Errorf("%d of %s (%v): no %q in\n%s", c.files, c.checksum, err, c.says, out.String())
		}
	}
}

func TestTheVerdictOfAnAttestationCountsItsFiles(t *testing.T) {
	for want, states := range map[string][]manifest.State{
		"✓ CONFORMS  1 file of the study demo is what its manifest lists":                    {manifest.Conforming},
		"✓ CONFORMS  2 files of the study demo are what its manifest lists":                  {manifest.Conforming, manifest.Conforming},
		"✗ DOES NOT CONFORM  1 of 1 file of the study demo is not what its manifest lists":   {manifest.Missing},
		"✗ DOES NOT CONFORM  1 of 3 files of the study demo is not what its manifest lists":  {manifest.Conforming, manifest.Diverging, manifest.Conforming},
		"✗ DOES NOT CONFORM  2 of 3 files of the study demo are not what its manifest lists": {manifest.Unreadable, manifest.NotAttestable, manifest.Conforming},
		"✗ NOTHING ATTESTED  the manifest of the study demo lists no file":                   nil,
	} {
		a := manifest.Attestation{Manifest: manifest.Manifest{StudyID: "demo"}}
		for _, state := range states {
			a.Files = append(a.Files, manifest.Attested{State: state})
		}
		o := options(a.ExitCode())
		o.Quiet = true
		var out bytes.Buffer
		if err := text.Attest(&out, a, o); err != nil || !strings.HasPrefix(out.String(), want+"  exit ") || strings.Count(out.String(), "\n") != 1 {
			t.Errorf("%v gives %q (%v), want %q", states, out.String(), err, want)
		}
	}
}
