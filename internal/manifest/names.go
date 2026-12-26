package manifest

import (
	"errors"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/internal/csvtable"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/secret"
)

func (m *Manifest) name(list secret.Name) error {
	named := map[fsaccess.Key]secret.Name{}
	if list != (secret.Name{}) {
		var err error
		if named, err = readNames(list.Restrict("the list of names")); err != nil {
			return err
		}
	}
	switch {
	case !m.Redacted && len(named) == 0:
		return nil
	case !m.Redacted:
		return &FormatError{Reason: "it has the real names already: take off --names"}
	case len(named) == 0:
		return &FormatError{Reason: "it is redacted, of a restricted study: give --names, the list that colligo manifest export --names wrote"}
	}
	for i, f := range m.Files {
		file, ok := named[fsaccess.KeyOf(f.Name.Raw)]
		if !ok {
			return &FormatError{Reason: fmt.Sprintf("the list of names does not have %s: it is of another study or of an older manifest", f.Name)}
		}
		m.Files[i].Name = file
	}
	return nil
}

func readNames(list secret.Name) (map[fsaccess.Key]secret.Name, error) {
	f, err := fsaccess.Open(list.Raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", list, err)
	}
	defer f.Close()
	table, err := csvtable.Open(io.LimitReader(f, MaxBytes))
	if err != nil {
		return nil, &FormatError{Reason: fmt.Sprintf("%s: %v", list, err)}
	}
	out := map[fsaccess.Key]secret.Name{}
	for {
		row, err := table.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, &FormatError{Reason: fmt.Sprintf("%s: %v", list, err)}
		}
		id, path := row.Field("id"), row.Field("path")
		if id == "" || lockfile.NameProblem(path) != "" {
			return nil, &FormatError{Reason: fmt.Sprintf("%s: line %d has no id with the path of a file below one folder", list, row.Line)}
		}
		out[fsaccess.KeyOf(secret.NewName(id).Raw)] = secret.NewName(path).Restrict(id)
	}
}
