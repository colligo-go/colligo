package transport

import (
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

func (g gate) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	if !slices.ContainsFunc(g.hosts, func(domain string) bool { return under(domain, host) }) {
		return nil, foreignHost(host)
	}
	out := req.Clone(req.Context())
	out.Header.Del("Referer")
	return g.next.RoundTrip(out)
}

func under(domain, host string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}
