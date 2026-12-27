package custody

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Holding is a file of the study that no other supersedes, with what the study
// kept of its content, if it ever read it, and its asset when it is a file of a
// reference. Fatal says that it is gone, or that a fatal finding on it is open.
type Holding struct {
	FileCustody
	Fatal   bool
	Content facts.Result
	Asset   *store.ReferenceAsset
}

// Holdings returns what the study holds at the time of opts, from the store and
// the stat of each file under custody, and the report of its state. It reads no
// content and writes nothing.
func Holdings(ctx context.Context, st *store.Store, opts StatusOptions) ([]Holding, Report, error) {
	report, err := Status(ctx, st, opts)
	if err != nil {
		return nil, report, err
	}
	assets, err := st.ReferenceAssets(ctx)
	if err != nil {
		return nil, report, err
	}
	fatal := map[store.FileID]bool{}
	for _, d := range report.Open {
		fatal[d.File] = fatal[d.File] || d.Severity == model.Fatal
	}
	out := make([]Holding, len(report.Files))
	for i, f := range report.Files {
		out[i] = Holding{FileCustody: f, Fatal: f.Gone || fatal[f.ID]}
		if asset, ok := assets[f.ID]; ok {
			out[i].Asset = &asset
		}
		if f.Root == "" {
			continue
		}
		stored, err := st.Facts(ctx, f.Root)
		if err != nil {
			return nil, report, err
		}
		if out[i].Content, err = facts.Kept(f.Root, stored); err != nil {
			return nil, report, fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	return out, report, nil
}

// LockEntry is the line of the file in a lock, under the name it has there.
func (h Holding) LockEntry(name secret.Name) lockfile.Entry {
	entry := verifier.LockEntry(name, h.Content, nil)
	if h.Asset != nil && h.Asset.Confidence == "confirmed" {
		entry.Release = verifier.LockRelease(h.Asset.Release)
	}
	return entry
}

// Pinned is what became of the lock of a study. Left holds the files that are
// not Current, which nothing can pin, and Stale counts the ones pinned by a read
// that is no longer trusted. Changes is nil when the lock was not written.
type Pinned struct {
	Files   int
	Stale   int
	Left    []Holding
	Changes *lockfile.Changes
}

// Pin writes the lock of the files held at place. Unless permissive leaves out
// the files that cannot be pinned, one of them keeps it from being written.
func Pin(held []Holding, place lockfile.Place, permissive bool) (Pinned, error) {
	var out Pinned
	var current []Holding
	var files []secret.Name
	for _, h := range held {
		if !h.Current {
			out.Left = append(out.Left, h)
			continue
		}
		if h.Custody == CustodyStale {
			out.Stale++
		}
		current, files = append(current, h), append(files, h.Name)
	}
	out.Files = len(current)
	names, err := lockfile.Names(place.Root, files)
	if err != nil {
		return out, err
	}
	if len(current) == 0 || len(out.Left) > 0 && !permissive {
		return out, nil
	}
	entries := make([]lockfile.Entry, len(current))
	for i, h := range current {
		entries[i] = h.LockEntry(names[i])
	}
	changes, err := lockfile.Replace(place.Lock, entries)
	if err != nil {
		return out, err
	}
	out.Changes = &changes
	return out, nil
}

// ExitCode is 2 when a file left out is gone or was found changed, whatever
// permissive says, and 3 when one cannot be pinned or there is none to pin.
func (p Pinned) ExitCode(permissive bool) int {
	switch {
	case slices.ContainsFunc(p.Left, func(h Holding) bool { return h.Fatal }):
		return verifier.ExitFatal
	case p.Files == 0 || len(p.Left) > 0 && !permissive:
		return verifier.ExitIncomplete
	}
	return verifier.ExitOK
}

// Describe returns the manifest of the files held, without their outboards, with
// their names relative to root and what the report says is left out or not
// complete. A file that is no longer trusted keeps what its last read found.
func Describe(ctx context.Context, st *store.Store, held []Holding, report Report, study string, root secret.Name) (manifest.Manifest, error) {
	m := manifest.New(study, time.Now())
	if st.Restricted() {
		m.Classification, m.Redacted = store.Restricted, true
	}
	m.LeftOut = append(m.LeftOut, report.LeftOut()...)
	m.Incomplete = append(m.Incomplete, report.Shortfalls()...)
	files := make([]secret.Name, len(held))
	for i, h := range held {
		files[i] = h.Name
	}
	names, err := lockfile.Names(root, files)
	if err != nil {
		return m, err
	}
	verified, err := st.VerifiedFractions(ctx)
	if err != nil {
		return m, err
	}
	for i, h := range held {
		file := h.manifestFile(st, names[i])
		file.VerifiedFraction = verified[h.ID]
		m.Files = append(m.Files, file)
		if h.Asset != nil {
			m.References = append(m.References, manifest.Reference{ID: file.ID, Kind: h.Asset.Kind, Assembly: h.Asset.Assembly, Release: h.Asset.Release, ReleaseConfidence: h.Asset.Confidence,
				ChromosomeNaming: h.Asset.Convention, SeqcolDigest: h.Asset.Seqcol, CoordDigest: h.Asset.Coordinates})
		}
		if d := h.Derivation; d != nil {
			derived := manifest.Derived{ID: file.ID, Classification: d.Classification, Builder: d.Builder, BuilderVersion: d.Version, ParamsHash: d.ParamsHash, BuiltAt: d.BuiltAt}
			for _, p := range h.Parents {
				derived.Parents = append(derived.Parents, manifest.Parent{ID: st.Shown(string(p.ID)), BLAKE3Root: p.Root})
			}
			m.Derived = append(m.Derived, derived)
		}
	}
	return m, nil
}

// Export writes at out the manifest that Describe returns, and the outboards of
// its files beside it.
func Export(ctx context.Context, st *store.Store, held []Holding, report Report, study string, out, root secret.Name) (manifest.Manifest, error) {
	if err := manifest.Replaceable(out); err != nil {
		return manifest.Manifest{}, err
	}
	m, err := Describe(ctx, st, held, report, study, root)
	if err != nil {
		return m, err
	}
	for i, h := range held {
		if m.Files[i].Outboard, err = h.saveOutboard(ctx, st, out); err != nil {
			return m, fmt.Errorf("%s: %w", h.Path, err)
		}
	}
	return m, m.Write(out)
}

func (h Holding) manifestFile(st *store.Store, name secret.Name) manifest.File {
	file := manifest.File{ID: st.Shown(string(h.ID)), Name: name, Source: h.Source, Experiment: h.Experiment, Sample: h.Sample, URL: h.URL, Format: h.Format, GroupSize: facts.GroupSize, CustodyState: string(h.Custody), SourceChecksum: h.SourceChecksum(), LastVerifiedAt: h.LastVerifiedAt}
	if st.Restricted() {
		file.URL = secret.Endpoint{}
	}
	if h.Root == "" {
		return file
	}
	for _, s := range h.Signals {
		file.Signals = append(file.Signals, manifest.Signal{Signal: s.Kind, Source: s.Source})
	}
	line := h.LockEntry(name)
	if line.Format != "" {
		file.Format = line.Format
	}
	file.Size, file.Reads, file.Bases = &line.Size, line.Reads, line.Bases
	file.BLAKE3Root, file.MD5, file.SHA256 = line.BLAKE3, h.Content.MD5Hex(), h.Content.SHA256Hex()
	return file
}

func (h Holding) saveOutboard(ctx context.Context, st *store.Store, out secret.Name) (string, error) {
	if h.Root == "" {
		return "", nil
	}
	kept, _, err := st.Groups(ctx, h.ID)
	if err != nil {
		return "", err
	}
	groups := make([][32]byte, len(kept))
	for i, cv := range kept {
		if groups[i], err = facts.Digest(cv); err != nil {
			return "", fmt.Errorf("the study kept no chaining value for group %d: %w", i, err)
		}
	}
	if len(groups) != facts.GroupCount(h.Content.Size) || facts.RootFromGroups(groups) != h.Content.Root {
		return "", fmt.Errorf("the %d groups the study kept do not lead to its root", len(groups))
	}
	return manifest.SaveOutboard(out, h.Content.Root, h.Content.Size, groups)
}
