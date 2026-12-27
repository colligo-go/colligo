package transport

import (
	"fmt"
	"strconv"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

// NotFoundError is a 404 or a 410.
type NotFoundError struct {
	Endpoint secret.Endpoint
	Status   int
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s: not found (status %d)", e.Endpoint, e.Status)
}

func (*NotFoundError) Severity() model.Severity { return model.Blocking }

// AuthError is a 401 or a 403. It is not asked again.
type AuthError struct {
	Endpoint secret.Endpoint
	Status   int
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("%s: access refused (status %d); check the credential, or try again later when the source is public", e.Endpoint, e.Status)
}

func (*AuthError) Severity() model.Severity { return model.Blocking }

// StatusError is an HTTP status the client does not retry, or the last one
// seen when retries ran out. ContentType is the media type of the answer, so
// an HTML error page behind a 5xx is visible to the caller.
type StatusError struct {
	Endpoint    secret.Endpoint
	Status      int
	ContentType string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: unexpected status %d (content type %q)", e.Endpoint, e.Status, e.ContentType)
}

func (*StatusError) Severity() model.Severity { return model.Blocking }

// ContentTypeError reports a 2xx answer whose media type is not in the
// allowed list, typically an HTML page served where a TSV was expected.
type ContentTypeError struct {
	Endpoint secret.Endpoint
	Got      string
}

func (e *ContentTypeError) Error() string {
	got := "none"
	if e.Got != "" {
		got = strconv.Quote(e.Got)
	}
	return fmt.Sprintf("%s: unexpected content type %s", e.Endpoint, got)
}

func (*ContentTypeError) Severity() model.Severity { return model.Blocking }

// ResponseTooLargeError is an answer for metadata above the limit of the client. It
// comes from Get when the server says the size, and from Body when it does not.
type ResponseTooLargeError struct {
	Endpoint secret.Endpoint
	Limit    int64
}

func (e *ResponseTooLargeError) Error() string {
	return fmt.Sprintf("%s: response larger than the %d byte limit", e.Endpoint, e.Limit)
}

func (*ResponseTooLargeError) Severity() model.Severity { return model.Blocking }

// RetryAfterError reports a Retry-After above the backoff cap. The client
// neither waits that long nor retries sooner than the server asked.
type RetryAfterError struct {
	Endpoint secret.Endpoint
	After    time.Duration
	Cap      time.Duration
}

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("%s: server asked to wait %s, above the %s cap", e.Endpoint, e.After, e.Cap)
}

func (*RetryAfterError) Severity() model.Severity { return model.Blocking }

// RetryExhaustedError is the last failure, Err, of a request that was asked Attempts
// times.
type RetryExhaustedError struct {
	Endpoint secret.Endpoint
	Attempts int
	Err      error
}

func (e *RetryExhaustedError) Error() string {
	return fmt.Sprintf("%s: gave up after %d attempts: %v", e.Endpoint, e.Attempts, e.Err)
}

func (e *RetryExhaustedError) Unwrap() error { return e.Err }

func (*RetryExhaustedError) Severity() model.Severity { return model.Blocking }

// RangeUnsupportedError is a 200 answer to a request for the bytes from
// Start > 0 on, under the same validator: the server ignored the range, and
// its body is the whole file, never a continuation. Nothing is written.
type RangeUnsupportedError struct {
	Endpoint secret.Endpoint
	Start    int64
}

func (e *RangeUnsupportedError) Error() string {
	return fmt.Sprintf("%s: the server ignored the range from byte %d and sent the whole file", e.Endpoint, e.Start)
}

func (*RangeUnsupportedError) Severity() model.Severity { return model.Blocking }

// SupersededError reports that the file at the endpoint is no longer the
// one whose bytes were read before: a 412, or an answer under a validator
// other than the one sent in If-Range (RELIABILITY.md M2).
type SupersededError struct {
	Endpoint secret.Endpoint
	Status   int
	Sent     string
	Got      string
}

func (e *SupersededError) Error() string {
	got := "none"
	if e.Got != "" {
		got = strconv.Quote(e.Got)
	}
	return fmt.Sprintf("%s: the source replaced the file (status %d, validator %s, earlier %q)", e.Endpoint, e.Status, got, e.Sent)
}

func (*SupersededError) Severity() model.Severity { return model.Blocking }

// InsecureRedirectError is an https address whose server sent the request on
// to plain http, where anyone on the way can change the answer.
type InsecureRedirectError struct {
	Endpoint secret.Endpoint
}

func (e *InsecureRedirectError) Error() string {
	return fmt.Sprintf("%s: the server redirected it from https to plain http, which was not followed", e.Endpoint)
}

func (*InsecureRedirectError) Severity() model.Severity { return model.Blocking }

// ForeignHostError is an address, or the one a server redirected it to, on a
// host that the source does not declare. Nothing was asked of that host.
type ForeignHostError struct {
	Endpoint secret.Endpoint
	Host     string
}

func (e *ForeignHostError) Error() string {
	return fmt.Sprintf("%s: leads to %q, which is not a host that its source declares; nothing was asked of it", e.Endpoint, e.Host)
}

func (*ForeignHostError) Severity() model.Severity { return model.Blocking }

// UnsupportedEndpointError is an address that is no http or https URL, such as one of
// ftp.
type UnsupportedEndpointError struct {
	Endpoint secret.Endpoint
}

func (e *UnsupportedEndpointError) Error() string {
	return fmt.Sprintf("%s: only http and https endpoints are supported", e.Endpoint)
}

func (*UnsupportedEndpointError) Severity() model.Severity { return model.Fatal }
