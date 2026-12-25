package names

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

func relative(root, n secret.Name) secret.Name {
	rel, _ := fsaccess.Rel(root.Raw, n.Raw) // want `fsaccess\.Rel gives a path as text, for secret, internal/store and internal/format alone`
	return secret.NewName(rel)
}

func revealed(n secret.Name) string {
	return fsaccess.Reveal(n.Raw) // want `fsaccess\.Reveal gives a path as text, for secret, internal/store and internal/format alone`
}

func retyped(n secret.Name) secret.Name {
	return secret.NewName(strings.TrimSuffix(n.String(), ".part")) // want `a name made from what n prints, which is not its path when it is restricted` `a decision on what n prints`
}

func decided(a, b secret.Name, seen map[string]bool) bool {
	switch a.String() { // want `a decision on what a prints, which is not its path when it is restricted: ask fsaccess, as in KeyOf, or use the methods of secret\.Name`
	case "x":
		return true
	}
	switch {
	case a.String() == "": // want `a decision on what a prints`
		return true
	case fmt.Sprint(a) != b.String()+".gz": // want `a decision on what b prints`
		return true
	}
	return seen[a.String()] || // want `a decision on what a prints`
		filepath.Ext(b.String()) == ".gz" // want `a decision on what b prints` `a decision on what b prints`
}

func asked(a, b secret.Name, seen map[fsaccess.Key]bool) bool {
	return a == b || seen[fsaccess.KeyOf(a.Raw)] || fsaccess.KeyOf(a.Raw) == fsaccess.KeyOf(b.Raw)
}

func shown(n secret.Name) string {
	var line strings.Builder
	line.WriteString(n.String())
	return fmt.Sprintf("%s: %s", n.String(), line.String())
}

func fresh(typed string, n secret.Name) (secret.Name, bool, string) {
	return secret.NewName(strings.TrimSpace(typed)), fsaccess.Exists(n.Raw), fsaccess.KeyOf(n.Raw).String()
}
