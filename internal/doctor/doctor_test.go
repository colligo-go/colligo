package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/fsfake"
	"github.com/colligo-go/colligo/internal/sentineltest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

type disk struct {
	fsaccess.FS
	space fsaccess.Space
	err   error
}

func (d disk) Space(fsaccess.Path) (fsaccess.Space, error) { return d.space, d.err }

func refusing(kind fsfake.OpKind, err error) fsaccess.FS {
	return disk{FS: fsfake.NewFaulty(fsaccess.OS{}, func(op fsfake.Op) error {
		if op.Kind == kind {
			return err
		}
		return nil
	}), space: fsaccess.Space{Free: 9e9, Total: 10e9}}
}

func studyWith(t *testing.T, size int64) (secret.Name, *store.Store) {
	t.Helper()
	t.Setenv("COLLIGO_SYNC_DIRS", "")
	ctx := context.Background()
	folder := filepath.Join(t.TempDir(), sentineltest.Text)
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	name := secret.NewName(filepath.Join(folder, "study.db"))
	st, err := store.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	run, err := st.BeginRun(ctx, store.RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	url, err := secret.NewEndpoint("https://example.org/" + sentineltest.Text + ".fastq.gz")
	if err != nil {
		t.Fatal(err)
	}
	sample := store.Sample{Experiment: sentineltest.Text, Accession: sentineltest.Text, Role: "run"}
	for i, save := range []func() error{
		func() error { return run.SaveSource(ctx, store.Source{ID: "ena", Classification: "public"}) },
		func() error { return run.SaveExperiment(ctx, store.Experiment{ID: sentineltest.Text, Source: "ena"}) },
		func() error { return run.SaveSample(ctx, sample) },
		func() error {
			_, err := run.SaveFile(ctx, store.File{Sample: sample.ID(), URL: url, Name: secret.NewName(filepath.Join(folder, sentineltest.Text+".fastq.gz")), Format: "fastq", Size: size, MD5: strings.Repeat("a", 32)})
			return err
		},
		func() error { return run.End(verifier.ExitOK) },
	} {
		if err := save(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	return name, st
}

func find(t *testing.T, r Report, id string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s in %+v", id, r)
	return Check{}
}

func TestADiskThatIsFullOrRefusesAFileIsSaid(t *testing.T) {
	name, st := studyWith(t, 6e9)
	for what, c := range map[string]struct {
		fs    fsaccess.FS
		id    string
		state State
		says  string
	}{
		"room for it":            {disk{FS: fsaccess.OS{}, space: fsaccess.Space{Free: 7e9, Total: 10e9}}, "disk_space", OK, "7.0 GB free, and 6.0 GB still to download, in 1 file"},
		"no room with a margin":  {disk{FS: fsaccess.OS{}, space: fsaccess.Space{Free: 6.2e9, Total: 10e9}}, "disk_space", Blocking, "there is no room for it with the margin of 5%"},
		"nearly full":            {disk{FS: fsaccess.OS{}, space: fsaccess.Space{Free: 7e9, Total: 200e9}}, "disk_space", Advisory, "7.0 GB free"},
		"a system that is quiet": {disk{FS: fsaccess.OS{}, err: errors.ErrUnsupported}, "disk_space", NotChecked, "does not say"},
		"read only":              {refusing(fsfake.OpCreate, syscall.EROFS), "folder", Fatal, "does not let colligo create a file: read-only file system"},
		"no rename in one step":  {refusing(fsfake.OpRename, syscall.EINVAL), "folder", Fatal, "does not let colligo give a file its final name: invalid argument"},
		"full while it writes":   {refusing(fsfake.OpWrite, syscall.ENOSPC), "folder", Fatal, "does not let colligo write a file: no space left on device"},
	} {
		r, err := Examine(context.Background(), Options{DB: name, FS: c.fs, Study: st})
		if err != nil {
			t.Fatal(err)
		}
		got := find(t, r, c.id)
		if got.State != c.state || !strings.Contains(got.Detail, c.says) || strings.Contains(fmt.Sprint(r), sentineltest.Text) {
			t.Errorf("%s: %+v, want %s with %q\n%+v", what, got, c.state, c.says, r)
		}
	}
	if left, err := os.ReadDir(filepath.Dir(fsaccess.Reveal(name.Raw))); err != nil || len(left) > 3 {
		t.Errorf("%d files are in the folder (%v), and the study has only its database and its log there", len(left), err)
	}
}

func TestWhatIsStillToComeIsSaidAndIsNoFault(t *testing.T) {
	name, st := studyWith(t, 0)
	run, err := st.BeginRun(context.Background(), store.RunMeta{Step: "fetch", ArgvShape: "fetch <arg>"})
	if err != nil {
		t.Fatal(err)
	}
	beside, err := store.Open(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer beside.Close()
	roomy := disk{FS: fsaccess.OS{}, space: fsaccess.Space{Free: 9e9, Total: 10e9}}
	for what, c := range map[string]struct {
		o     Options
		id    string
		state State
		says  string
	}{
		"a folder that no command made": {Options{DB: name.Dir().Join(secret.NewName("later")).Join(name.Base()), FS: roomy}, "folder", NotChecked, "is not there yet: fetch and adopt make it"},
		"a file without a size":         {Options{DB: name, FS: roomy, Study: beside}, "disk_space", OK, "still to download, in 1 file, 1 of them without a declared size"},
		"a fetch in another process":    {Options{DB: name, FS: roomy, Study: beside}, "earlier_run", OK, "a fetch is running now"},
	} {
		r, err := Examine(context.Background(), c.o)
		if err != nil {
			t.Fatal(err)
		}
		if got := find(t, r, c.id); got.State != c.state || !strings.Contains(got.Detail, c.says) {
			t.Errorf("%s: %+v, want %s with %q", what, got, c.state, c.says)
		}
	}
	if err := run.End(verifier.ExitOK); err != nil {
		t.Fatal(err)
	}
}

func TestADatabaseThatDidNotOpenIsExplainedWithoutItsName(t *testing.T) {
	name, _ := studyWith(t, 1)
	hidden := secret.NewName("/" + sentineltest.Text)
	for _, c := range []struct {
		err   error
		state State
		says  string
	}{
		{&store.PragmaError{Pragma: "journal_mode", Want: "wal", Got: "delete"}, Fatal, "did not obey PRAGMA journal_mode: it is delete, and the study needs wal"},
		{&store.JournalModeError{Name: hidden, Kind: "nfs"}, Blocking, "on nfs, which is not known to be local"},
		{&store.ExposedError{Reason: "others may use the study database"}, Blocking, "others may use the study database"},
		{&store.ContractError{Table: sentineltest.Text}, Fatal, "shares with scribo"},
		{&store.SchemaError{Reason: "its schema is at version 9, newer than the 8 this colligo knows"}, Fatal, "it was not opened: its schema is at version 9"},
		{&store.OpenError{Name: hidden, Reason: sentineltest.Text, Err: syscall.EACCES}, Fatal, "it does not open: permission denied"},
		{errors.New(sentineltest.Text), Fatal, "the reason is in the message of the command that failed"},
	} {
		r, err := Examine(context.Background(), Options{DB: name, FS: fsaccess.OS{}, OpenErr: c.err})
		if err != nil {
			t.Fatal(err)
		}
		if got := find(t, r, "database"); got.State != c.state || !strings.Contains(got.Detail, c.says) || strings.Contains(fmt.Sprint(r), sentineltest.Text) {
			t.Errorf("%T: %+v, want %s with %q", c.err, got, c.state, c.says)
		}
		for _, id := range []string{"clock", "earlier_run"} {
			if got := find(t, r, id); got.State != NotChecked || got.Detail != "the study database did not open" {
				t.Errorf("%T: %+v", c.err, got)
			}
		}
	}
}

func TestADatabaseOnAFilesystemThatMayBeRemoteIsSaid(t *testing.T) {
	settings := []store.Setting{{Pragma: "foreign_keys", Value: "1"}, {Pragma: "journal_mode", Value: "delete"}}
	for on, want := range map[store.Filesystem]Check{
		{Type: "nfs"}:               {"database", Advisory, "SQLite 3.50.4 on nfs, read back as foreign_keys 1, journal_mode delete; the filesystem is not known to be local, so the database has no write-ahead log and is slower"},
		{Type: "ext4", Local: true}: {"database", OK, "SQLite 3.50.4 on ext4, read back as foreign_keys 1, journal_mode delete"},
	} {
		if got := engine("3.50.4", settings, on); got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}

func TestPermissionsThatCannotBeReadAreNoGoodPermissions(t *testing.T) {
	file := filepath.Join(t.TempDir(), sentineltest.Text)
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Examine(context.Background(), Options{DB: secret.NewName(filepath.Join(file, "study.db")), FS: fsaccess.OS{}, Restricted: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, r, "permissions"); got.State != Fatal || got.Detail != "the permissions of the study database cannot be read: not a directory" {
		t.Errorf("%+v", got)
	}
}

func TestASourceIsAskedOnEachOfItsHosts(t *testing.T) {
	name, st := studyWith(t, 1)
	at, err := secret.NewEndpoint("https://" + strings.ToLower(sentineltest.Text) + ".org/")
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	answers := map[string]error{
		"well.org":     nil,
		"refuses.org":  &transport.AuthError{Endpoint: at, Status: 403},
		"nothing.org":  &transport.NotFoundError{Endpoint: at, Status: 404},
		"down.org":     &transport.RetryExhaustedError{Endpoint: at, Attempts: 1, Err: &transport.StatusError{Endpoint: at, Status: 503}},
		"unknown.org":  &transport.RetryExhaustedError{Endpoint: at, Attempts: 1, Err: errors.New("dial tcp: lookup " + sentineltest.Text + ": no such host")},
		"busy.org":     &transport.RetryAfterError{Endpoint: at},
		"distrust.org": &transport.RetryExhaustedError{Endpoint: at, Attempts: 1, Err: errors.New("tls: failed to verify certificate: x509: cannot validate certificate for 10.0.0.1")},
	}
	o := Options{DB: name, FS: fsaccess.OS{}, Study: st, Reach: func(_ context.Context, host string) error {
		asked.Add(1)
		return answers[host]
	}, Sources: []Source{
		{ID: "ena", Hosts: []string{"well.org", "refuses.org", "nothing.org"}, Limit: "at most 4 requests a second"},
		{ID: "encode", Hosts: []string{"well.org", "down.org", "unknown.org", "busy.org", "distrust.org"}},
		{ID: "gencode", Hosts: []string{"well.org"}, Key: Credential{Taken: true}},
		{ID: "other_1", Key: Credential{Taken: true, Given: true}},
		{ID: "other_2", Key: Credential{Taken: true, Given: true, Err: errors.New("credential_file: there is no key in it")}},
		{ID: "other_3"},
	}}
	r, err := Examine(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]Check{
		"source_ena":     {State: OK, Detail: "3 hosts answer; at most 4 requests a second"},
		"source_encode":  {State: Blocking, Detail: "no good answer from down.org (status_503), unknown.org (no_such_host), busy.org (asked_to_wait), distrust.org (tls)"},
		"source_gencode": {State: OK, Detail: "it takes a key, and the configuration gives none; 1 host answers"},
		"source_other_1": {State: NotChecked, Detail: "its key is there; not a source of colligo itself, and not asked"},
		"source_other_2": {State: Blocking, Detail: "its key cannot be used, credential_file: there is no key in it; not a source of colligo itself, and not asked"},
		"source_other_3": {State: NotChecked, Detail: "not a source of colligo itself, and not asked"},
	} {
		if got := find(t, r, id); got.State != want.State || got.Detail != want.Detail {
			t.Errorf("%s: %s %q\nwant %s %q", id, got.State, got.Detail, want.State, want.Detail)
		}
	}
	if asked.Load() != 9 || r.ExitCode() != verifier.ExitIncomplete {
		t.Errorf("%d hosts were asked, and exit %d", asked.Load(), r.ExitCode())
	}

	o.Reach = nil
	if r, err = Examine(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := find(t, r, "source_ena"); got.State != NotChecked || got.Detail != "not asked, as --offline says; at most 4 requests a second" || asked.Load() != 9 {
		t.Errorf("%+v after %d requests", got, asked.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Examine(ctx, o); !errors.Is(err, context.Canceled) {
		t.Errorf("an examination that was cancelled gave %v", err)
	}
}

func TestTheWorstCheckIsTheExitCode(t *testing.T) {
	for _, c := range []struct {
		states []State
		code   int
	}{
		{[]State{OK, NotChecked, Advisory}, verifier.ExitOK},
		{[]State{OK, Blocking, Advisory}, verifier.ExitIncomplete},
		{[]State{Fatal, Blocking, OK}, verifier.ExitFatal},
	} {
		var r Report
		for _, s := range c.states {
			r.Checks = append(r.Checks, Check{State: s})
		}
		if got := r.ExitCode(); got != c.code {
			t.Errorf("%v is exit %d, want %d", c.states, got, c.code)
		}
	}
}
