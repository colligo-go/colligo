package secret

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
)

// Endpoint wraps a URL. The query string never appears in String, GoString
// or MarshalJSON, public or restricted, because that's where credentials hide.
type Endpoint struct {
	u          *url.URL
	restricted bool
}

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

func (e Endpoint) String() string {
	if e.u == nil {
		return ""
	}
	if e.restricted {
		return e.u.Scheme + "://" + e.u.Host + "/[REDACTED]"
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
