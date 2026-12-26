package heavy

import (
	"errors"
	"fmt"

	"github.com/colligo-go/colligo/internal/fetch"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/transport"
)

func (s *fetchSettings) document(results []outcome, code int) fetchDoc {
	doc := document(results, code)
	if !s.restricted {
		return doc
	}
	for i := range doc.Experiments {
		conceal(s.study, &doc.Experiments[i], results[i].err)
	}
	return doc
}

func conceal(st *store.Store, e *experimentDoc, err error) {
	e.Accession, e.Experiment = st.Shown(e.Accession), st.Shown(e.Experiment)
	var failed *fetch.SourceFailedError
	if errors.As(err, &failed) {
		e.Error = sourceFailure(failed)
	}
	for i := range e.Failed {
		f := &e.Failed[i]
		f.Run, f.Declared, f.Observed, f.observation = st.Shown(f.Run), store.Hidden, store.Hidden, "colligo explain "+f.ID+" says what it is"
	}
	for i, run := range e.Empty {
		e.Empty[i] = st.Shown(run)
	}
	for i, r := range e.Rejected {
		e.Rejected[i] = rejectedDoc{Subject: st.Shown(r.Subject), Reason: store.Hidden}
	}
	for i, r := range e.Unlisted {
		e.Unlisted[i] = unlistedDoc{Run: st.Shown(r.Run), Status: hidden(r.Status), Reason: "the source no longer lists it"}
	}
	for i := range e.Untold {
		e.Untold[i].Run = st.Shown(e.Untold[i].Run)
	}
	for _, list := range [][]sourceWordDoc{e.Archived, e.SetAside} {
		for i, r := range list {
			list[i] = sourceWordDoc{Run: st.Shown(r.Run), Reason: store.Hidden}
		}
	}
	if n := len(e.SetAside); n > 0 {
		e.notTaken = fmt.Sprint(n)
	}
	for i, l := range e.LeftOut {
		e.LeftOut[i] = manifest.LeftOut{Experiment: st.Shown(l.Experiment), Run: st.Shown(l.Run), File: st.Conceal(l.File), Reason: store.Hidden}
	}
}

func hidden(text string) string {
	if text == "" {
		return ""
	}
	return store.Hidden
}

func sourceFailure(e *fetch.SourceFailedError) string {
	kind := "its adapter failed"
	var bad *model.SourceError
	var absent *model.NotFoundError
	switch {
	case errors.As(e.Err, &bad):
		kind = string(bad.Kind)
	case errors.As(e.Err, &absent):
		kind = "not found"
	}
	var refused *transport.AuthError
	if errors.As(e.Err, &refused) {
		kind += ": " + refused.Error()
	}
	return fmt.Sprintf("%s %s: %s", e.Source, e.Accession, kind)
}
