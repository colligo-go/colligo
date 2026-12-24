package store

import (
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func column(root, n secret.Name) (string, error) { return fsaccess.Rel(root.Raw, n.Raw) }

func dsn(n secret.Name) string { return "file:" + fsaccess.Reveal(n.Raw) }

func own(n secret.Name) string {
	return n.Raw(fsaccess.FSAccess{}) // want `call to n\.Raw outside internal/fsaccess or transport/`
}
