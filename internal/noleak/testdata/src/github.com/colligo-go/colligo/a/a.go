package a

import "github.com/colligo-go/colligo/internal/fsaccess"

type Name struct{ raw string }

func (n Name) Raw(fsaccess.FSAccess) string { return n.raw }

func Reveal() string { return "" }

type Artifact struct {
	Name     string // want `field/parameter "Name" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
	FilePath string // want `field/parameter "FilePath" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
	URL      string // want `field/parameter "URL" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
	Comment  string
	N        Name
}

func Fetch(token string) { // want `field/parameter "token" is a raw string where the domain requires secret\.Name, secret\.Endpoint or secret\.Secret`
	_ = token
}

func useRaw(n Name) string {
	return n.Raw(fsaccess.FSAccess{}) // want `call to n\.Raw outside internal/fsaccess or transport/`
}

func handRaw(n Name) {
	fsaccess.Open(n.Raw)
}

func keepRaw(n Name) string {
	raw := n.Raw // want `n\.Raw is kept as a value: hand it only to a function of internal/fsaccess or transport/`
	return raw(fsaccess.FSAccess{})
}

func passRaw(n Name) {
	other(n.Raw) // want `n\.Raw is kept as a value: hand it only to a function of internal/fsaccess or transport/`
}

func other(read func(fsaccess.FSAccess) string) {}

type Fetched struct{ Raw []byte }

func fieldNamedRaw(f Fetched) int { return len(f.Raw) }

func useReveal() string {
	return Reveal() // want `call to Reveal outside internal/fsaccess or transport/`
}
