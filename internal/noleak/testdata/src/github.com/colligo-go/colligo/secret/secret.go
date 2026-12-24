package secret

import "github.com/colligo-go/colligo/internal/fsaccess"

type Name struct{ raw string }

func NewName(raw string) Name { return Name{raw: raw} }

func (n Name) Raw(fsaccess.FSAccess) string { return n.raw }
func (n Name) String() string               { return n.raw }

func (n Name) Rel(dir Name) (Name, error) {
	rel, err := fsaccess.Rel(dir.Raw, n.Raw)
	return NewName(rel), err
}
