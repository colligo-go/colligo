package custody

import (
	"slices"

	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// Parent is a file that another one of the study was made from. Outdated is why
// the study would not make the other one from it now, and empty when it would.
type Parent struct {
	ID       store.FileID
	Path     secret.Name
	Root     string
	Outdated string
}

func parentsOf(files []store.FileRecord) map[store.FileID][]Parent {
	held, outdated := map[store.FileID]store.FileRecord{}, map[store.FileID]string{}
	for _, f := range files {
		held[f.ID] = f
		switch {
		case f.LeftOut:
			outdated[f.ID] = "the configuration leaves it out of the study"
		case f.Status == model.StatusSuperseded:
			outdated[f.ID] = "its source replaced it"
		}
	}
	for grew := true; grew; {
		grew = false
		for _, f := range files {
			if f.Derivation == nil || outdated[f.ID] != "" {
				continue
			}
			if slices.ContainsFunc(f.Derivation.Parents, func(p store.FileID) bool { return outdated[p] != "" }) {
				outdated[f.ID], grew = "it is out of date itself", true
			}
		}
	}
	out := map[store.FileID][]Parent{}
	for _, f := range files {
		if f.Derivation == nil {
			continue
		}
		for _, id := range f.Derivation.Parents {
			out[f.ID] = append(out[f.ID], Parent{ID: id, Path: held[id].Path, Root: held[id].Root, Outdated: outdated[id]})
		}
	}
	return out
}
