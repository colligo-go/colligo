package custody

import (
	"context"
	"fmt"
	"slices"

	"github.com/colligo-go/colligo/facts"
	"github.com/colligo-go/colligo/lockfile"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/store"
	"github.com/colligo-go/colligo/verifier"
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
// the stat of each file under custody. It reads no content and writes nothing.
func Holdings(ctx context.Context, st *store.Store, opts StatusOptions) ([]Holding, error) {
	report, err := Status(ctx, st, opts)
	if err != nil {
		return nil, err
	}
	assets, err := st.ReferenceAssets(ctx)
	if err != nil {
		return nil, err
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
			return nil, err
		}
		if out[i].Content, err = facts.Kept(f.Root, stored); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	return out, nil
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
