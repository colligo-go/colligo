package manifest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

// State is what a file of the manifest turned out to be in the folder that was
// attested.
type State string

const (
	Conforming    State = "conforming"
	Diverging     State = "diverging"
	SizeDivergent State = "size_divergent"
	Missing       State = "missing"
	Unreadable    State = "unreadable"
	NotAttestable State = "not_attestable"
)

var States = []State{Conforming, Diverging, SizeDivergent, Missing, Unreadable, NotAttestable}

// Attested is a file of the manifest as it was found. Groups holds the groups
// that differ, when its outboard tells which, and Reason what is wrong.
type Attested struct {
	File   File
	State  State
	Groups []int
	Reason string
}

// Attestation is what comparing a folder with a manifest found, file by file in
// the order of the manifest. BytesRead counts the bytes that were read.
type Attestation struct {
	Manifest  Manifest
	Files     []Attested
	BytesRead int64
	Elapsed   time.Duration
}

func (a Attestation) Counts() map[State]int {
	out := map[State]int{}
	for _, f := range a.Files {
		out[f.State]++
	}
	return out
}

// ExitCode is 0 only when the manifest lists files and every one conforms.
func (a Attestation) ExitCode() int {
	if len(a.Files) == 0 || a.Counts()[Conforming] < len(a.Files) {
		return verifier.ExitIncomplete
	}
	return verifier.ExitOK
}

// AttestOptions configures Attest. Jobs is the number of files read at the same
// time, and Names the list of the files of a redacted manifest, empty without it.
type AttestOptions struct {
	Jobs     int
	Names    secret.Name
	Progress *verifier.Progress
}

// Attest compares the files in the folder root with the manifest at name. Each
// one of the declared size is read once, and its bytes are judged against the
// root the manifest gives, so nothing else of the manifest is trusted.
func Attest(ctx context.Context, name, root secret.Name, opts AttestOptions) (Attestation, error) {
	start := time.Now()
	m, err := Read(name)
	if err != nil {
		return Attestation{}, err
	}
	if err := m.name(opts.Names); err != nil {
		return Attestation{}, err
	}
	switch isFolder, err := fsaccess.IsDir(root.Raw); {
	case errors.Is(err, fs.ErrNotExist):
		return Attestation{}, &lockfile.PlaceError{Name: root, Reason: "does not exist"}
	case err != nil:
		return Attestation{}, fmt.Errorf("%s: %w", root, err)
	case !isFolder:
		return Attestation{}, &lockfile.PlaceError{Name: root, Reason: "is not a folder"}
	}
	files := make([]secret.Name, len(m.Files))
	for i, f := range m.Files {
		files[i] = root.Join(f.Name)
	}
	opts.Progress.Expect(files)
	out := Attestation{Manifest: m, Files: make([]Attested, len(m.Files))}
	bytesRead := make([]int64, len(m.Files))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(max(opts.Jobs, 1))
	for i, f := range m.Files {
		guard.Go(g, func() (err error) {
			out.Files[i], bytesRead[i], err = attestFile(gctx, name, files[i], f, opts.Progress)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return Attestation{}, err
	}
	for _, n := range bytesRead {
		out.BytesRead += n
	}
	out.Elapsed = time.Since(start)
	return out, nil
}

func attestFile(ctx context.Context, manifest, name secret.Name, f File, progress *verifier.Progress) (Attested, int64, error) {
	found := func(state State, reason string, args ...any) (Attested, int64, error) {
		return Attested{File: f, State: state, Reason: fmt.Sprintf(reason, args...)}, 0, nil
	}
	if f.BLAKE3Root == "" {
		return found(NotAttestable, "the study never read it (%s), so the manifest cannot say what it holds", f.CustodyState)
	}
	info, err := fsaccess.Stat(name.Raw)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return found(Missing, "no file has this name")
	case err != nil:
		return found(Unreadable, "%v", err)
	case !info.Mode().IsRegular():
		return found(Unreadable, "it is not a regular file")
	case info.Size() != *f.Size:
		return found(SizeDivergent, "it has %d bytes, and the manifest gives it %d; it was not read", info.Size(), *f.Size)
	}
	res, err := verifier.Tree(ctx, name, progress)
	if ctx.Err() != nil {
		return Attested{}, res.Size, ctx.Err()
	}
	if err != nil {
		return found(Unreadable, "%v", err)
	}
	out := Attested{File: f, State: Conforming}
	if res.RootHex() == f.BLAKE3Root {
		return out, res.Size, nil
	}
	out.State = Diverging
	groups, err := f.groups(manifest)
	if err != nil {
		out.Reason = fmt.Sprintf("its content is another one, and the manifest cannot tell where: %v", err)
		return out, res.Size, nil
	}
	for i, cv := range groups {
		if cv != res.Groups[i] {
			out.Groups = append(out.Groups, i)
		}
	}
	verb := "differ"
	if len(out.Groups) == 1 {
		verb = "differs"
	}
	out.Reason = fmt.Sprintf("%s %s", facts.GroupList(out.Groups, len(groups)), verb)
	return out, res.Size, nil
}

func (f File) groups(manifest secret.Name) ([][32]byte, error) {
	root, err := facts.Digest(f.BLAKE3Root)
	count := facts.GroupCount(*f.Size)
	switch {
	case err != nil:
		return nil, err
	case count == 1:
		return [][32]byte{root}, nil
	case f.Outboard == "":
		return nil, errors.New("it has no outboard for this file")
	}
	name := manifest.Dir().Join(secret.NewName(f.Outboard))
	outboard, err := contents(name, int64(count)*64)
	if err != nil {
		return nil, err
	}
	return facts.GroupsFromOutboard(root, *f.Size, outboard)
}
