package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func privateFolder(t *testing.T, under ...string) string {
	t.Helper()
	folder := filepath.Join(append([]string{t.TempDir()}, under...)...)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return folder
}

func openRestricted(t *testing.T, folder string, opts ...Option) (*Store, error) {
	t.Helper()
	s, err := openLocal(t, secret.NewName(filepath.Join(folder, "patient-7.db")), append([]Option{WithStudy("trial", Restricted), withPlatform("linux")}, opts...)...)
	if err == nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

func TestAPublicStudyInASyncedFolderIsOpenedWithAWarning(t *testing.T) {
	for folder, warned := range map[string]bool{"Dropbox": true, "work": false} {
		name := secret.NewName(filepath.Join(privateFolder(t, folder), "study.db"))
		s, err := openLocal(t, name)
		if err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(s.Warnings(), "\n"); strings.Contains(said, "copied to a cloud") != warned {
			t.Errorf("in %s it says %q", folder, said)
		}
		s.Close()
	}
}

func TestARestrictedStudyIsNotOpenedWhereOthersReachIt(t *testing.T) {
	loose := privateFolder(t)
	if err := os.Chmod(loose, 0o750); err != nil {
		t.Fatal(err)
	}
	looseFile := privateFolder(t)
	if err := os.WriteFile(filepath.Join(looseFile, "patient-7.db"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(looseFile, "patient-7.db"), 0o640); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(privateFolder(t), "study")
	if err := os.Symlink(privateFolder(t, "Dropbox"), linked); err != nil {
		t.Fatal(err)
	}
	own := privateFolder(t, "shared-by-us", "study")
	for what, c := range map[string]struct {
		folder  string
		opts    []Option
		says    string
		allowed Exposure
	}{
		"a folder of a group":            {loose, nil, "--allow-insecure-permissions", Exposure{LoosePermissions: true}},
		"a database of a group":          {looseFile, nil, "study database", Exposure{LoosePermissions: true}},
		"a folder of Dropbox":            {privateFolder(t, "Dropbox (Personal)", "study"), nil, "--allow-synced-path", Exposure{SyncedFolder: true}},
		"a folder of OneDrive":           {privateFolder(t, "OneDrive - Hospital"), nil, "--allow-synced-path", Exposure{SyncedFolder: true}},
		"a folder of iCloud":             {privateFolder(t, "Mobile Documents", "com~apple~CloudDocs"), nil, "--allow-synced-path", Exposure{SyncedFolder: true}},
		"a link into Dropbox":            {linked, nil, "--allow-synced-path", Exposure{SyncedFolder: true}},
		"a folder of COLLIGO_SYNC_DIRS":  {own, []Option{WithExposure(Exposure{SyncedFolders: []secret.Name{secret.NewName(filepath.Dir(own))}})}, "--allow-synced-path", Exposure{SyncedFolder: true, SyncedFolders: []secret.Name{secret.NewName(filepath.Dir(own))}}},
		"native Windows, with no way in": {privateFolder(t), []Option{withPlatform("windows")}, "WSL", Exposure{}},
	} {
		t.Run(what, func(t *testing.T) {
			before, _ := os.ReadDir(c.folder)
			_, err := openRestricted(t, c.folder, c.opts...)
			var exposed *ExposedError
			if !errors.As(err, &exposed) || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "patient") {
				t.Fatalf("got %v, want a refusal that says %q", err, c.says)
			}
			if after, _ := os.ReadDir(c.folder); len(after) != len(before) {
				t.Errorf("%d files are there after the refusal, and %d before", len(after), len(before))
			}
			if c.allowed.LoosePermissions || c.allowed.SyncedFolder {
				s, err := openRestricted(t, c.folder, WithExposure(c.allowed))
				if err != nil {
					t.Fatal(err)
				}
				if warned := strings.Join(s.Warnings(), "\n"); !strings.Contains(warned, "--allow-") {
					t.Errorf("it opens with the warnings %q", warned)
				}
			}
		})
	}
	for _, folder := range []string{privateFolder(t, "synchrotron"), privateFolder(t, "syncope-trial"), privateFolder(t, "my-dropbox-notes")} {
		if _, err := openRestricted(t, folder); err != nil {
			t.Errorf("%s: %v", filepath.Base(folder), err)
		}
	}
	if s, err := openLocal(t, secret.NewName(filepath.Join(loose, "public.db")), WithStudy("s", Public)); err != nil || len(s.Warnings()) != 0 {
		t.Errorf("a public study there gives %v", err)
	} else {
		s.Close()
	}
}

func TestWhatARestrictedStudyPrintsIsStableAndOfItsOwn(t *testing.T) {
	folder := privateFolder(t)
	first, err := openRestricted(t, folder)
	if err != nil {
		t.Fatal(err)
	}
	id := first.Shown("SRR0000001")
	if len(id) != 16 || strings.Contains(id, "SRR") || id == first.Shown("SRR0000002") || first.Shown("") != "" {
		t.Errorf("SRR0000001 is shown as %q", id)
	}
	name := first.Conceal(secret.NewName("patient-7.bam"))
	if rawPath(name) != "patient-7.bam" || name.String() != first.Shown("patient-7.bam") {
		t.Errorf("a name is shown as %s and leads to %q", name, rawPath(name))
	}
	if strings.Contains(first.String(), "patient") {
		t.Errorf("the study prints %s", first)
	}
	first.Close()
	again, err := openRestricted(t, folder)
	if err != nil {
		t.Fatal(err)
	}
	other, err := openRestricted(t, privateFolder(t))
	if err != nil {
		t.Fatal(err)
	}
	if again.Shown("SRR0000001") != id || other.Shown("SRR0000001") == id {
		t.Error("the opaque id must be the same in the study and another one in the next")
	}
	public, err := openLocal(t, freshName(t), WithStudy("s", Public))
	if err != nil {
		t.Fatal(err)
	}
	defer public.Close()
	if got := public.Shown("SRR0000001"); got != "SRR0000001" || public.Restricted() || len(public.salt) != 0 {
		t.Errorf("a public study shows %q", got)
	}
	var salts int
	if err := public.db.QueryRow(`SELECT count(*) FROM study_meta WHERE key = 'salt'`).Scan(&salts); err != nil || salts != 0 {
		t.Errorf("a public study has %d salts (%v)", salts, err)
	}
}

func TestAStudyNeverOpensAsTheOtherClass(t *testing.T) {
	folder := privateFolder(t)
	s, err := openRestricted(t, folder)
	if err != nil {
		t.Fatal(err)
	}
	name := secret.NewName(filepath.Join(folder, "patient-7.db"))
	if _, err := s.db.Exec(`UPDATE study_meta SET value = x'00' WHERE key = 'salt'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var schema *SchemaError
	for what, opts := range map[string][]Option{"public": {WithStudy("trial", Public)}, "without a class": nil, "restricted, with a salt cut short": {WithStudy("trial", Restricted)}} {
		if s, err := openLocal(t, name, opts...); !errors.As(err, &schema) {
			t.Errorf("%s: got %v", what, err)
			if err == nil {
				s.Close()
			}
		}
	}
}

func TestARestrictedStudyKeepsNoBodyAndTheRealAddress(t *testing.T) {
	ctx := context.Background()
	s, err := openRestricted(t, privateFolder(t))
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.BeginRun(ctx, RunMeta{Step: "fetch"})
	if err != nil {
		t.Fatal(err)
	}
	f := declaredFile(t, s, run)
	mate := f
	mate.URL, err = secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/SRR0000001/SRR0000001_2.fastq.gz?token=abc")
	if err != nil {
		t.Fatal(err)
	}
	mate.Name = s.root.Join(secret.NewName("PRJ1/SRR0000001_2.fastq.gz"))
	re, err := run.SaveFile(ctx, mate)
	if err != nil {
		t.Fatal(err)
	}
	if re.Recorded.Name.String() != s.Shown("PRJ1/SRR0000001_2.fastq.gz") {
		t.Errorf("the file declared is shown as %s", re.Recorded.Name)
	}
	raw := model.RawResponse{Source: "ena", URL: mate.URL, Body: []byte("patient-7 of the ward"), FetchedAt: time.Now()}
	if err := run.SaveRawResponse(ctx, "PRJ1", raw); err != nil {
		t.Fatal(err)
	}
	files, err := s.Files(ctx)
	if err != nil || len(files) != 2 {
		t.Fatalf("%d files (%v)", len(files), err)
	}
	for _, f := range files {
		if f.URL.String() != "https://ftp.sra.ebi.ac.uk/[REDACTED]" {
			t.Errorf("the address is shown as %s", f.URL)
		}
	}
	if files[0].Path.String() == files[1].Path.String() {
		t.Error("two files are shown by one id")
	}
	if body, found, err := s.RawResponse(ctx, "ena", "PRJ1"); found || err != nil || body != nil {
		t.Errorf("a body is given back: %q (%v)", body, err)
	}
	var kept, encoding, hash, address string
	var size int
	if err := s.db.QueryRow(`SELECT coalesce(body, ''), body_encoding, body_hash, body_size, (SELECT url FROM files WHERE url LIKE '%\_2.fastq.gz' ESCAPE '\') FROM raw_responses`).Scan(&kept, &encoding, &hash, &size, &address); err != nil {
		t.Fatal(err)
	}
	if kept != "" || encoding != "hash_only" || len(hash) != 64 || size != len(raw.Body) || !strings.HasPrefix(address, "https://") || strings.Contains(address, "token") {
		t.Errorf("kept %q as %s, %s, %d bytes, from %s", kept, encoding, hash, size, address)
	}
	if err := run.End(0); err != nil {
		t.Fatal(err)
	}
	s.Close()
	stored, err := os.ReadFile(rawPath(s.name))
	if err != nil || bytes.Contains(stored, raw.Body) {
		t.Errorf("the body is in the database (%v)", err)
	}
}
