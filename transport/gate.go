package transport

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/secret"
)

type gate struct {
	hosts []string
	keys  []key
	next  http.RoundTripper
}

type key struct {
	host   string
	header string
	value  secret.Secret
}

type foreignHost string

func (foreignHost) Error() string { return "the host is not one that the source declares" }

var (
	errRedirectAddress = errors.New("the server redirected it to an address that cannot be read")
	errKeyInError      = errors.New("the request failed, and the error is not shown because it holds the key of the source")
)

func (g gate) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	if !reaches(g.hosts, host) {
		return nil, foreignHost(host)
	}
	out := req.Clone(req.Context())
	out.Header.Del("Referer")
	for _, k := range g.keys {
		if under(k.host, host) && req.URL.Scheme == "https" {
			out.Header.Set(k.header, k.value.Reveal())
		}
	}
	resp, err := g.next.RoundTrip(out)
	if err != nil {
		return nil, g.withoutKeys(err)
	}
	if _, err := resp.Location(); resp.StatusCode/100 == 3 && err != nil && !errors.Is(err, http.ErrNoLocation) {
		_ = resp.Body.Close()
		return nil, errRedirectAddress
	}
	return resp, nil
}

func (g gate) withoutKeys(err error) error {
	for _, k := range g.keys {
		if strings.Contains(err.Error(), k.value.Reveal()) {
			return errKeyInError
		}
	}
	return err
}

func reaches(hosts []string, host string) bool {
	return slices.ContainsFunc(hosts, func(domain string) bool { return under(domain, host) })
}

func under(domain, host string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}
