package transport

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
)

// Option changes what New makes. New returns the error of one that makes no sense.
type Option func(*Client) error

// Clock lets a test drive time: rate limiting, backoff and Retry-After dates
// all read it, so none of them needs a real sleep.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// Logger is the subset of the SPEC §9 Logger that the client uses.
type Logger interface {
	Debug(msg string, fields ...logf.Field)
	Warn(msg string, fields ...logf.Field)
}

// WithRate sets the ceiling of requests per second for a domain and its
// subdomains. It overrides the default of the same domain.
func WithRate(domain string, perSecond int) Option {
	return func(c *Client) error {
		domain = strings.ToLower(strings.TrimSpace(domain))
		if domain == "" || perSecond < 1 {
			return fmt.Errorf("transport: rate needs a domain and at least 1 request per second")
		}
		c.rates[domain] = perSecond
		return nil
	}
}

// WithDefaultRate sets the ceiling of requests per second for each host that has no
// rate of its own. It is 2 when this is not given.
func WithDefaultRate(perSecond int) Option {
	return func(c *Client) error {
		if perSecond < 1 {
			return fmt.Errorf("transport: default rate must be at least 1 request per second")
		}
		c.fallbackRate = perSecond
		return nil
	}
}

// WithMaxAttempts sets how many times a request is made, the first one included. It
// is 4 when this is not given.
func WithMaxAttempts(n int) Option {
	return func(c *Client) error {
		if n < 1 {
			return fmt.Errorf("transport: at least 1 attempt is required")
		}
		c.maxAttempts = n
		return nil
	}
}

// WithAttemptTimeout limits a request for metadata from its start to its end, and one
// for data only while nothing arrives. It is 30 s when this is not given.
func WithAttemptTimeout(d time.Duration) Option {
	return func(c *Client) error {
		if d <= 0 {
			return fmt.Errorf("transport: attempt timeout must be positive")
		}
		c.attemptTimeout = d
		return nil
	}
}

// WithBackoff sets the wait before the second attempt, which doubles at each one
// until limit. They are 1 s and DefaultBackoffCap when this is not given.
func WithBackoff(base, limit time.Duration) Option {
	return func(c *Client) error {
		if base <= 0 || limit < base {
			return fmt.Errorf("transport: backoff needs 0 < base <= cap")
		}
		c.backoffBase = base
		c.backoffCap = limit
		return nil
	}
}

// WithJitter replaces the jitter added to each backoff delay. The function
// receives the delay and returns the extra time, which must stay bounded.
func WithJitter(jitter func(delay time.Duration) time.Duration) Option {
	return func(c *Client) error {
		if jitter == nil {
			return fmt.Errorf("transport: jitter function is required")
		}
		c.jitter = jitter
		return nil
	}
}

func WithClock(clock Clock) Option {
	return func(c *Client) error {
		if clock == nil {
			return fmt.Errorf("transport: clock is required")
		}
		c.clock = clock
		return nil
	}
}

// WithMaxBodyBytes limits an answer for metadata, to 16 MiB when this is not given.
// Data has no limit.
func WithMaxBodyBytes(n int64) Option {
	return func(c *Client) error {
		if n < 1 {
			return fmt.Errorf("transport: body limit must be positive")
		}
		c.maxBody = n
		return nil
	}
}

// WithContentTypes gives the only media types that an answer for metadata may have,
// in place of those of tables, JSON and XML.
func WithContentTypes(types ...string) Option {
	return func(c *Client) error {
		allowed := make(map[string]bool, len(types))
		for _, t := range types {
			allowed[strings.ToLower(strings.TrimSpace(t))] = true
		}
		c.allowed = allowed
		return nil
	}
}

// WithHTTPClient makes the requests with another client, held to the same hosts and
// to the same rules for a redirect.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) error {
		if client == nil {
			return fmt.Errorf("transport: http client is required")
		}
		c.http = client
		return nil
	}
}

func WithLogger(logger Logger) Option {
	return func(c *Client) error {
		if logger == nil {
			return fmt.Errorf("transport: logger is required")
		}
		c.logger = logger
		return nil
	}
}

// WithKey sends the key of a source in a header of each request to a host and
// its subdomains, over https alone. No other host receives it, not even when
// a server redirects to one.
func WithKey(host, header string, value secret.Secret) Option {
	return func(c *Client) error {
		host = strings.ToLower(strings.TrimSpace(host))
		if header == "" {
			return fmt.Errorf("transport: name the header that carries the key for %s", host)
		}
		if text := value.Reveal(); text == "" || strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' }) {
			return fmt.Errorf("transport: the key for %s is empty or has a character that no header carries", host)
		}
		c.keys = append(c.keys, key{host: host, header: header, value: value})
		return nil
	}
}

// WithRestricted makes every error and every line of the log show the host alone
// of what is asked, as a restricted study needs (CONFIDENTIALITY.md §5.5).
func WithRestricted() Option {
	return func(c *Client) error {
		c.restricted = true
		return nil
	}
}

// WithObserver receives every sign of congestion the client sees before a
// body: a 429 or 503, a timeout, a reset. It must not block.
func WithObserver(observe func(Signal)) Option {
	return func(c *Client) error {
		if observe == nil {
			return fmt.Errorf("transport: observer is required")
		}
		c.observe = observe
		return nil
	}
}
