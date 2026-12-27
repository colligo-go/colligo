package adopt

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Derivation is how the files of a request were made: from which files of the
// study, by which program, and how it was run. Only the hash of Params is kept.
type Derivation struct {
	Parents []secret.Name
	Builder string
	Version string
	Params  string
}

// ParentError is a file made from one that the study does not answer for
// (RELIABILITY.md M12): nothing was recorded.
type ParentError struct{ Problems []Problem }

func (e *ParentError) Error() string {
	return "what a file was made from has to be under the custody of the study\n" + listed(e.Problems)
}

func (*ParentError) Severity() model.Severity { return model.Blocking }

// NamingError is a file made from two that do not name the chromosomes alike
// (RELIABILITY.md M11): nothing was recorded.
type NamingError struct{ UCSC, Ensembl secret.Name }

func (e *NamingError) Error() string {
	return fmt.Sprintf("its parents do not name the chromosomes alike: chr1 in %s, as UCSC and GENCODE do, and 1 in %s, as Ensembl does; a program that joins them loses the sequences of one and says nothing, and colligo converts neither", e.UCSC, e.Ensembl)
}

func (*NamingError) Severity() model.Severity { return model.Fatal }

func (d *Derivation) problems(files []File) []Problem {
	var out []Problem
	for _, word := range []string{d.Builder, d.Version} {
		if strings.TrimSpace(word) == "" || strings.ContainsFunc(word, unicode.IsControl) {
			out = append(out, Problem{Reason: "the program that made a file and its version cannot be empty or hold a control character"})
			break
		}
	}
	if len(d.Parents) == 0 {
		out = append(out, Problem{Reason: "a file that a program made was made from others: say which"})
	}
	seen := map[fsaccess.Key]string{}
	for _, f := range files {
		seen[fsaccess.KeyOf(f.Name.Raw)] = "a file is not made from itself"
	}
	for _, p := range d.Parents {
		key := fsaccess.KeyOf(p.Raw)
		if reason, ok := seen[key]; ok {
			out = append(out, Problem{Name: p, Reason: reason})
		}
		seen[key] = "it is given twice"
	}
	return out
}

type provenance struct {
	derivation   store.Derivation
	parents      []custody.Parent
	ofReferences bool
}

func provenanceOf(ctx context.Context, st *store.Store, req Request, files []taken, records []store.FileRecord) (*provenance, error) {
	report, err := custody.Status(ctx, st, custody.StatusOptions{})
	if err != nil {
		return nil, err
	}
	held := map[fsaccess.Key]custody.FileCustody{}
	for _, f := range report.Files {
		held[fsaccess.KeyOf(f.Path.Raw)] = f
	}
	outside := map[fsaccess.Key]string{}
	for _, r := range records {
		switch {
		case r.LeftOut:
			outside[fsaccess.KeyOf(r.Path.Raw)] = "the configuration leaves it out of the study"
		case r.Status == model.StatusSuperseded:
			outside[fsaccess.KeyOf(r.Path.Raw)] = "its source replaced it, and the study checks it no more"
		}
	}
	params := blake3.Sum256([]byte(req.Derivation.Params))
	out := &provenance{ofReferences: true, derivation: store.Derivation{Builder: req.Derivation.Builder, Version: req.Derivation.Version, ParamsHash: hex.EncodeToString(params[:]), Classification: req.Classification}}
	named := map[string]secret.Name{}
	var problems []Problem
	for _, parent := range req.Derivation.Parents {
		_, path, err := st.Locate(parent)
		if err != nil {
			problems = append(problems, Problem{Name: parent, Reason: "it is outside the folder of the study"})
			continue
		}
		f, ok := held[fsaccess.KeyOf(path.Raw)]
		reason, left := outside[fsaccess.KeyOf(path.Raw)]
		switch {
		case left:
		case !ok:
			reason = "the study does not hold it; adopt it first"
		case !f.Current:
			reason = fmt.Sprintf("%s: %s", f.Custody, f.Reason)
		}
		if reason != "" {
			problems = append(problems, Problem{Name: parent, Reason: reason})
			continue
		}
		out.derivation.Parents, out.parents = append(out.derivation.Parents, f.ID), append(out.parents, custody.Parent{ID: f.ID, Path: f.Path, Root: f.Root})
		out.ofReferences = out.ofReferences && f.Role == "reference"
		if f.Classification == store.Restricted {
			out.derivation.Classification = store.Restricted
		}
		stored, err := st.Facts(ctx, f.Root)
		if err != nil {
			return nil, err
		}
		named[verifier.ConventionOf(facts.Result{Facts: facts.Newest(stored)})] = parent
	}
	if len(problems) > 0 {
		return nil, &ParentError{Problems: problems}
	}
	ucsc, asUCSC := named[format.ConventionUCSC]
	ensembl, asEnsembl := named[format.ConventionEnsembl]
	if asUCSC && asEnsembl {
		return nil, &NamingError{UCSC: ucsc, Ensembl: ensembl}
	}
	for _, f := range files {
		if reason := remade(f.recorded, out.derivation, records); reason != "" {
			problems = append(problems, Problem{Line: f.Line, Name: f.Name, Reason: reason})
		}
	}
	if len(problems) > 0 {
		return nil, &RefusedError{Problems: problems}
	}
	return out, nil
}

func remade(r *store.FileRecord, now store.Derivation, records []store.FileRecord) string {
	switch {
	case r == nil:
		return ""
	case r.Derivation == nil && ancestor(r.ID, now.Parents, records):
		return "what it would be made from was made from it"
	case r.Derivation == nil:
		return ""
	}
	before := *r.Derivation
	if before.Builder == now.Builder && before.Version == now.Version && before.ParamsHash == now.ParamsHash && sameFiles(before.Parents, now.Parents) {
		return ""
	}
	return "the study holds it as made in another way, which is never rewritten: adopt a file that was made again under another name"
}

func sameFiles(a, b []store.FileID) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func ancestor(id store.FileID, parents []store.FileID, records []store.FileRecord) bool {
	made := map[store.FileID][]store.FileID{}
	for _, r := range records {
		if r.Derivation != nil {
			made[r.ID] = r.Derivation.Parents
		}
	}
	for waiting := slices.Clone(parents); len(waiting) > 0; waiting = waiting[1:] {
		if waiting[0] == id {
			return true
		}
		waiting = append(waiting, made[waiting[0]]...)
		delete(made, waiting[0])
	}
	return false
}
