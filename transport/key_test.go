package transport_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const canaryKey = "7f3aCANARY9c21"

func withKey(host string) transport.Option {
	return transport.WithKey(host, "X-Api-Key", secret.NewSecret(canaryKey))
}

func TestTheKeyGoesToItsHostAloneAndOnlyOverHTTPS(t *testing.T) {
	for name, c := range map[string]struct {
		first     string
		redirects map[string]string
		asked     []string
	}{
		"its host":                     {"https://api.example.org/x", nil, []string{"https://api.example.org/x key"}},
		"a subdomain, in capitals":     {"https://EU.API.example.org/x", nil, []string{"https://EU.API.example.org/x key"}},
		"another host of the source":   {"https://files.example.org/x", nil, []string{"https://files.example.org/x"}},
		"a name that ends the same":    {"https://notapi.example.org/x", nil, []string{"https://notapi.example.org/x"}},
		"plain http":                   {"http://api.example.org/x", nil, []string{"http://api.example.org/x"}},
		"a redirect to another host":   {"https://api.example.org/x", map[string]string{"api.example.org": "https://files.example.org/x?signature=1"}, []string{"https://api.example.org/x key", "https://files.example.org/x?signature=1"}},
		"a redirect from another host": {"https://files.example.org/x", map[string]string{"files.example.org": "https://api.example.org/x"}, []string{"https://files.example.org/x", "https://api.example.org/x key"}},
		"a redirect out of the source": {"https://api.example.org/x", map[string]string{"api.example.org": "https://elsewhere.test/x"}, []string{"https://api.example.org/x key"}},
	} {
		var asked []string
		client := newClient(t, newFakeClock(), withKey("API.example.org"), transport.WithMaxAttempts(1), transport.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			said := r.URL.String()
			if r.Header.Get("X-Api-Key") == canaryKey {
				said += " key"
			}
			asked = append(asked, said)
			resp, err := answerEveryHost(r)
			if to := c.redirects[r.URL.Hostname()]; to != "" {
				resp.StatusCode = http.StatusFound
				resp.Header.Set("Location", to)
			}
			return resp, err
		})}))
		_, _ = client.Get(context.Background(), endpointOf(t, c.first), nil)
		if !slices.Equal(asked, c.asked) {
			t.Errorf("%s: asked %q, want %q", name, asked, c.asked)
		}
	}
}

func TestTheKeyIsInNoErrorAndInNoLog(t *testing.T) {
	refused := func(status int) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			resp, err := answerEveryHost(r)
			resp.StatusCode = status
			resp.Body = io.NopCloser(strings.NewReader(`{"error":"API key invalid","api-key":"` + r.Header.Get("X-Api-Key") + `"}`))
			resp.Header.Set("Location", "https://elsewhere.test/?key="+r.Header.Get("X-Api-Key"))
			return resp, err
		})
	}
	for name, net := range map[string]http.RoundTripper{
		"a refusal that says it back": refused(http.StatusBadRequest),
		"an access refused":           refused(http.StatusForbidden),
		"too many requests":           refused(http.StatusTooManyRequests),
		"a redirect that carries it":  refused(http.StatusFound),
		"an answer that is not HTTP": roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("malformed HTTP response %q", "X-Api-Key: "+r.Header.Get("X-Api-Key"))
		}),
	} {
		logger := &recordingLogger{}
		client := newClient(t, newFakeClock(), withKey("example.org"), transport.WithMaxAttempts(2), transport.WithLogger(logger), transport.WithHTTPClient(&http.Client{Transport: net}))
		_, err := client.Get(context.Background(), endpointOf(t, "https://api.example.org/x"), nil)
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if text := fmt.Sprintf("%v %+v %#v %+v", err, err, err, client) + logger.text(); strings.Contains(text, canaryKey) {
			t.Errorf("%s: %s", name, text)
		}
	}
	client := newClient(t, newFakeClock(), withKey("example.org"), transport.WithMaxAttempts(1), transport.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: "https://api.example.org/x", Err: io.ErrUnexpectedEOF}
	})}))
	if _, err := client.Get(context.Background(), endpointOf(t, "https://api.example.org/x"), nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("an error without the key lost its cause: %v", err)
	}
}

func TestAKeyThatCannotBeSentIsRefused(t *testing.T) {
	for name, opt := range map[string]transport.Option{
		"no key":                   transport.WithKey("example.org", "X-Api-Key", secret.Secret{}),
		"an empty key":             transport.WithKey("example.org", "X-Api-Key", secret.NewSecret("")),
		"a key of two lines":       transport.WithKey("example.org", "X-Api-Key", secret.NewSecret(canaryKey+"\n"+canaryKey)),
		"a key that is not ASCII":  transport.WithKey("example.org", "X-Api-Key", secret.NewSecret(canaryKey+"\u00e7")),
		"no host":                  transport.WithKey(" ", "X-Api-Key", secret.NewSecret(canaryKey)),
		"no header":                transport.WithKey("example.org", "", secret.NewSecret(canaryKey)),
		"a host that is not asked": withKey("elsewhere.test"),
		"more than what is asked":  withKey("org"),
	} {
		if _, err := transport.New([]string{"example.org"}, opt); err == nil || strings.Contains(err.Error(), canaryKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
