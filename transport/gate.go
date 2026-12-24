package transport

import (
	"errors"
	"net/http"
	"slices"
	"strings"
)

type gate struct {
	hosts []string
	next  http.RoundTripper
}

type foreignHost string

func (foreignHost) Error() string { return "the host is not one that the source declares" }

var errRedirectAddress = errors.New("the server redirected it to an address that cannot be read")

func (g gate) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	if !slices.ContainsFunc(g.hosts, func(domain string) bool { return under(domain, host) }) {
		return nil, foreignHost(host)
	}
	out := req.Clone(req.Context())
	out.Header.Del("Referer")
	resp, err := g.next.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	if _, err := resp.Location(); resp.StatusCode/100 == 3 && err != nil && !errors.Is(err, http.ErrNoLocation) {
		_ = resp.Body.Close()
		return nil, errRedirectAddress
	}
	return resp, nil
}

func under(domain, host string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}
