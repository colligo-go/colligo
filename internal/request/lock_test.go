package request_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/secret"
)

func TestALockBecomesTheFilesItPinsBesideItOrUnderTheRootGiven(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	root := strings.Repeat("ab", 32)
	lock := secret.NewName(put(t, dir, "colligo.lock", []byte("colligo-lock 1\n\"a name.gtf\" blake3="+root+" size=1\nreads/b.fastq blake3="+root+" size=2\n")))
	for from, in := range map[string]request.Inputs{
		dir:  {Lock: &lock},
		data: {Lock: &lock, Root: ptr(secret.NewName(data))},
	} {
		req, err := request.Resolve(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Files) != 2 || len(req.Lock) != 2 || req.Lock[1].Size != 2 {
			t.Fatalf("%+v", req)
		}
		for i, want := range []string{"a name.gtf", "reads/b.fastq"} {
			if got := req.Files[i].Name.String(); got != filepath.Join(from, filepath.FromSlash(want)) {
				t.Errorf("file %d is %s", i, got)
			}
		}
	}
}

func TestALockThatCannotBeUsedIsAUsageError(t *testing.T) {
	dir := t.TempDir()
	lock := secret.NewName(put(t, dir, "colligo.lock", []byte("colligo-lock 1\nword\n")))
	gone, root := secret.NewName(filepath.Join(dir, "gone.lock")), secret.NewName(dir)
	paths := names(put(t, dir, "a.fastq", fastqRead))
	for want, in := range map[string]request.Inputs{
		"colligo.lock line 2":                     {Lock: &lock},
		"gone.lock does not exist":                {Lock: &gone},
		"the lock lists the files":                {Lock: &lock, Paths: paths},
		"--lock and --files-from cannot be":       {Lock: &lock, ListFile: &gone},
		"--lock and --samplesheet cannot be":      {Lock: &lock, Samplesheet: &gone},
		"--lock and --source cannot be":           {Lock: &lock, Source: "ena:SRR1"},
		"--recursive does not apply":              {Lock: &lock, Recursive: true},
		"--root says where the files of --lock":   {Root: &root, Paths: paths},
		"--root says where the files of --lock o": {Root: &root},
	} {
		_, err := request.Resolve(context.Background(), in)
		if msg := usageMessage(t, err); !strings.Contains(msg, want) {
			t.Errorf("want %q, got %q", want, msg)
		}
	}
}

func ptr[T any](v T) *T { return &v }
