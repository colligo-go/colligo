package doctor

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/sentineltest"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

func errorTypes(t *testing.T, folder ...string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(append(folder, "*.go")...))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go file in %v (%v)", folder, err)
	}
	out := map[string]bool{}
	for _, path := range files {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			if method, ok := d.(*ast.FuncDecl); ok && method.Recv != nil && method.Name.Name == "Error" {
				if pointer, ok := method.Recv.List[0].Type.(*ast.StarExpr); ok {
					out[pointer.X.(*ast.Ident).Name] = true
				}
			}
		}
	}
	return out
}

func TestEveryFailureOfADownloadIsNamedWithoutItsText(t *testing.T) {
	file := secret.NewName("/data/" + sentineltest.Text + "/" + sentineltest.Text + ".fastq.gz")
	at, err := secret.NewEndpoint("https://" + strings.ToLower(sentineltest.Text) + ".org/" + sentineltest.Text)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, c := range []struct {
		err  error
		kind string
	}{
		{&transport.NotFoundError{Endpoint: at, Status: 404}, "not_found"},
		{&transport.AuthError{Endpoint: at, Status: 403}, "access_refused"},
		{&transport.StatusError{Endpoint: at, Status: 503, ContentType: sentineltest.Text}, "status_503"},
		{&transport.ContentTypeError{Endpoint: at, Got: sentineltest.Text}, "content_type"},
		{&transport.ResponseTooLargeError{Endpoint: at, Limit: 9}, "response_too_large"},
		{&transport.RetryAfterError{Endpoint: at}, "asked_to_wait"},
		{&transport.RetryExhaustedError{Endpoint: at, Attempts: 4, Err: errors.New("dial tcp: lookup " + sentineltest.Text + ": no such host")}, "gave_up, no_such_host"},
		{&transport.RangeUnsupportedError{Endpoint: at, Start: 8}, "range_ignored"},
		{&transport.SupersededError{Endpoint: at, Status: 412}, "replaced_at_the_source"},
		{&transport.InsecureRedirectError{Endpoint: at}, "insecure_redirect"},
		{&transport.ForeignHostError{Endpoint: at, Host: sentineltest.Text}, "foreign_host"},
		{&transport.UnsupportedEndpointError{Endpoint: at}, "unsupported_address"},
		{&downloader.JournalError{Name: file, Reason: sentineltest.Text}, "journal"},
		{&downloader.TransitionError{From: model.StatusDone, To: model.StatusQueued}, "transition"},
		{&downloader.DiskError{Name: file, Op: "sync", Err: syscall.EIO}, "disk, input_output"},
		{&downloader.DiskSpaceError{Name: file, Err: syscall.ENOSPC}, "disk_full"},
		{&downloader.LowSpaceError{Name: file, Free: 1, Need: 2}, "low_space"},
		{&downloader.MagicError{Name: file, Declared: "gzip", Observed: "html"}, "another_format"},
		{&downloader.FinalExistsError{Name: file}, "final_exists"},
		{&downloader.PartExistsError{Name: file}, "part_exists"},
		{&downloader.IncompleteError{Endpoint: at, Got: 1, Want: 2}, "body_cut"},
		{&downloader.SizeUnknownError{Endpoint: at}, "size_unknown"},
		{&downloader.SizeChangedError{Endpoint: at, Now: 1, Earlier: 2}, "replaced_at_the_source"},
		{&downloader.DeclaredSizeError{Endpoint: at, Declared: 1, Served: 2}, "size_served"},
		{&downloader.ChecksumError{Name: file, Algorithm: "MD5", Observed: "0a", Declared: "0b"}, "checksum"},
		{&downloader.ChecksumError{Name: file, Algorithm: "SHA-256", Observed: "0a", Declared: "0b"}, "checksum"},
		{&downloader.ChecksumError{Name: file, Algorithm: "BSD sum", Observed: "49151 137815", Declared: "49152 137815"}, "checksum"},
		{&downloader.RootMismatchError{Name: file}, "root"},
		{&downloader.AbandonedError{Name: file, Attempts: 5, Err: &transport.RetryExhaustedError{Endpoint: at, Attempts: 4, Err: &transport.StatusError{Endpoint: at, Status: 429}}}, "abandoned, gave_up, status_429"},
		{&downloader.StateError{Name: file, Status: model.StatusValidating, Reason: "has neither its .part nor its final name"}, "journal_state"},
		{&downloader.StateError{Name: file, Status: model.StatusStale, Reason: "is not a state a download resumes from"}, "journal_state"},
		{&downloader.StaleError{Name: file}, "stale"},
		{errors.New("a.fastq.gz: stale: an earlier read found that it no longer matches what was verified when it was downloaded; the file stays where it is"), "stale"},
		{&downloader.RecheckError{Name: file, Reasons: []string{sentineltest.Text}}, "changed_after_done"},
		{fmt.Errorf("read tcp 10.0.0.1:1->10.0.0.2:443: read: %w", syscall.ECONNRESET), "connection_reset"},
		{fmt.Errorf("dial tcp [::1]:443: connect: %w", syscall.EADDRNOTAVAIL), "network_unreachable"},
		{errors.New("tls: failed to verify certificate: x509: cannot validate certificate for 10.0.0.1"), "tls"},
		{errors.New("the clinic " + sentineltest.Text + " said something else"), "other"},
	} {
		if got := Kind(c.err.Error()); got != c.kind {
			t.Errorf("%T is %q, want %q\n%v", c.err, got, c.kind, c.err)
		}
		named[strings.TrimPrefix(reflect.TypeOf(c.err).String(), "*")] = true
	}
	for of, folder := range map[string]string{"transport": filepath.Join("..", "..", "transport"), "downloader": filepath.Join("..", "downloader")} {
		for name := range errorTypes(t, folder) {
			if !named[of+"."+name] {
				t.Errorf("%s.%s has no kind of its own in this test", of, name)
			}
		}
	}
}

func TestEveryThingThatADownloadCannotDoOnTheDiskIsADiskFailure(t *testing.T) {
	done := map[string]bool{}
	err := filepath.WalkDir("..", func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			field, ok := n.(*ast.KeyValueExpr)
			if !ok || fmt.Sprint(field.Key) != "Op" {
				return true
			}
			if op, ok := field.Value.(*ast.BasicLit); ok {
				done[strings.Trim(op.Value, `"`)] = true
			}
			return true
		})
		return nil
	})
	if err != nil || len(done) < 10 {
		t.Fatalf("%d things that a disk refuses are in the code (%v)", len(done), err)
	}
	for op := range done {
		if got := Kind((&downloader.DiskError{Name: secret.NewName("a"), Op: op, Err: syscall.EIO}).Error()); got != "disk, input_output" {
			t.Errorf("cannot %s is %q", op, got)
		}
	}
}
