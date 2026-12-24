package lockfile

import "github.com/colligo-go/colligo/secret"

func repeated(a, b secret.Name) bool { return a.String() == b.String() }
