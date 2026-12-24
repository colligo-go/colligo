package names

import (
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func relative(root, n secret.Name) secret.Name {
	rel, _ := fsaccess.Rel(root.Raw, n.Raw) // want `fsaccess\.Rel gives a path as text, for secret and internal/store alone`
	return secret.NewName(rel)
}

func revealed(n secret.Name) string {
	return fsaccess.Reveal(n.Raw) // want `fsaccess\.Reveal gives a path as text, for secret and internal/store alone`
}

func retyped(n secret.Name) secret.Name {
	return secret.NewName(strings.TrimSuffix(n.String(), ".part")) // want `a name made from what n prints, which is not its path when it is restricted`
}

func fresh(typed string, n secret.Name) (secret.Name, bool, string) {
	return secret.NewName(strings.TrimSpace(typed)), fsaccess.Exists(n.Raw), fsaccess.KeyOf(n.Raw).String()
}
