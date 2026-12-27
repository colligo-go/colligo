package secret

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

// Endpoint wraps a URL. The query string never appears in String, GoString
// or MarshalJSON, public or restricted, because that's where credentials hide.
type Endpoint struct {
	u          *url.URL
	restricted bool
}

// NewEndpoint reads a URL. An empty text is an Endpoint with no host, and no error.
func NewEndpoint(raw string) (Endpoint, error) {
	if raw == "" {
		return Endpoint{}, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Endpoint{}, err
	}
	return Endpoint{u: u}, nil
}

// Restrict returns e as one of a restricted study, which prints its host alone.
func (e Endpoint) Restrict() Endpoint { return Endpoint{u: e.u, restricted: true} }

// String is the URL without its query, user and fragment, and only its host when
// the Endpoint is restricted.
func (e Endpoint) String() string {
	if e.u != nil && e.restricted {
		return e.u.Scheme + "://" + e.u.Host + "/[REDACTED]"
	}
	return e.address()
}

// Address returns the URL that the database of a study keeps, public or
// restricted: without its query, user and fragment. As Raw of a Name, it needs
// an fsaccess.FSAccess.
func (e Endpoint) Address(fs fsaccess.FSAccess) string {
	_ = fs
	return e.address()
}

func (e Endpoint) address() string {
	if e.u == nil {
		return ""
	}
	redacted := *e.u
	redacted.User = nil
	redacted.RawQuery = ""
	redacted.Fragment = ""
	return redacted.String()
}

func (e Endpoint) GoString() string             { return e.String() }
func (e Endpoint) MarshalJSON() ([]byte, error) { return json.Marshal(e.String()) }

// Host is the host of the URL, without its port. String shows it in any
// class.
func (e Endpoint) Host() string {
	if e.u == nil {
		return ""
	}
	return e.u.Hostname()
}

// Base names the file that the path of the URL ends in, as its source calls it.
// It is empty when the path ends in none, and restricted when e is.
func (e Endpoint) Base() Name {
	if e.u == nil || e.u.Path == "" || strings.HasSuffix(e.u.Path, "/") {
		return Name{}
	}
	if e.restricted {
		return RestrictedName(path.Base(e.u.Path), "[REDACTED]")
	}
	return NewName(path.Base(e.u.Path))
}

// HasQuery reports whether the URL carries a query, user information or a
// fragment, which String leaves out.
func (e Endpoint) HasQuery() bool {
	return e.u != nil && (e.u.RawQuery != "" || e.u.User != nil || e.u.Fragment != "")
}

// Reveal returns the real URL, query string included. Only transport/ may
// call it; the noleak analyzer fails the build anywhere else.
func (e Endpoint) Reveal() string {
	if e.u == nil {
		return ""
	}
	return e.u.String()
}
