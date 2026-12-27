package custody

import (
	"github.com/colligo-go/colligo/internal/store"
)

func conceal(st *store.Store, r *Report) {
	if !st.Restricted() {
		return
	}
	for i := range r.Files {
		r.Files[i].FileRecord = Shown(st, r.Files[i].FileRecord)
	}
	for i := range r.Superseded {
		f := &r.Superseded[i]
		f.Experiment, f.Sample = st.Shown(f.Experiment), st.Shown(f.Sample)
	}
	ConcealDuplicates(st, r.Duplicates)
	for i := range r.Experiments {
		e := &r.Experiments[i]
		e.ID = st.Shown(e.ID)
		for j := range e.Samples {
			e.Samples[j].Accession = st.Shown(e.Samples[j].Accession)
		}
		for _, list := range [][]string{e.Empty, e.Rejected, e.Unlisted} {
			for j := range list {
				list[j] = st.Shown(list[j])
			}
		}
		for j := range e.LeftOut {
			l := &e.LeftOut[j]
			l.Experiment, l.Run, l.Reason = st.Shown(l.Experiment), st.Shown(l.Run), store.Hidden
		}
	}
	for i := range r.Open {
		d := &r.Open[i]
		d.Experiment = st.Shown(d.Experiment)
		if d.File == "" || d.Field == store.FileLeftOut {
			d.Declared, d.Observed = st.Shown(d.Declared), store.Hidden
		}
	}
}

// Shown is a file of the study as it may be printed: with the opaque ids of its
// sample and experiment when the study is restricted.
func Shown(st *store.Store, f store.FileRecord) store.FileRecord {
	f.Experiment, f.Sample, f.Derivation = st.Shown(f.Experiment), st.Shown(f.Sample), ShownDerivation(st, f.Derivation)
	return f
}

// ShownDerivation is d as it may be printed. Who adopted the file typed what made
// it, which may name anything, so a restricted study hides it.
func ShownDerivation(st *store.Store, d *store.Derivation) *store.Derivation {
	if d == nil || !st.Restricted() {
		return d
	}
	shown := *d
	shown.Builder, shown.Version, shown.ParamsHash = store.Hidden, store.Hidden, ""
	return &shown
}

// ConcealDuplicates makes every file of all as Shown gives it.
func ConcealDuplicates(st *store.Store, all []Duplicate) {
	for _, d := range all {
		for i, f := range d.Files {
			d.Files[i] = Shown(st, f)
		}
	}
}
