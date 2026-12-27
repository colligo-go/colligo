package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
)

// DefaultBackoffCap is the longest a request waits before it is retried. A
// Retry-After above it is an error, not a wait.
const DefaultBackoffCap = 300 * time.Second

const (
	defaultMaxAttempts    = 4
	defaultAttemptTimeout = 30 * time.Second
	defaultBackoffBase    = time.Second
	defaultMaxBodyBytes   = 16 << 20
	defaultFallbackRate   = 2
	errorBodyDrainBytes   = 4 << 10
	maxRedirects          = 10
	jitterDivisor         = 4
	maxRetryAfterSeconds  = 1 << 31
)

var defaultRates = map[string]int{
	"ebi.ac.uk":          4,
	"ftp.ensembl.org":    2,
	"ncbi.nlm.nih.gov":   3,
	"www.cbioportal.org": 2,
	"rcsb.org":           4,
	"wwpdb.org":          4,
	"dfam.org":           2,
}

var defaultContentTypes = []string{
	"text/plain",
	"text/tab-separated-values",
	"text/csv",
	"application/json",
	"application/x-ndjson",
	"application/xml",
	"text/xml",
}

// Client is the Transport over HTTP: GET only, rate limited per domain,
// retrying what is transient before the body. It is safe for concurrent use.
type Client struct {
	http           *http.Client
	userAgent      string
	maxAttempts    int
	attemptTimeout time.Duration
	backoffBase    time.Duration
	backoffCap     time.Duration
	maxBody        int64
	allowed        map[string]bool
	rates          map[string]int
	fallbackRate   int
	clock          Clock
	jitter         func(time.Duration) time.Duration
	logger         Logger
	observe        func(Signal)
	spacing        *spacer
	keys           []key
	restricted     bool
}

var _ Transport = (*Client)(nil)

// New returns a client that contacts the hosts given and their subdomains, and
// no other, not even when a server redirects to one.
func New(hosts []string, opts ...Option) (*Client, error) {
	allowed := make([]string, len(hosts))
	for i, host := range hosts {
		allowed[i] = strings.ToLower(strings.TrimSpace(host))
	}
	if len(allowed) == 0 || slices.Contains(allowed, "") {
		return nil, fmt.Errorf("transport: name the hosts it may contact")
	}
	c := &Client{
		http:           &http.Client{},
		userAgent:      "colligo/" + buildinfo.Version(),
		maxAttempts:    defaultMaxAttempts,
		attemptTimeout: defaultAttemptTimeout,
		backoffBase:    defaultBackoffBase,
		backoffCap:     DefaultBackoffCap,
		maxBody:        defaultMaxBodyBytes,
		allowed:        map[string]bool{},
		rates:          map[string]int{},
		fallbackRate:   defaultFallbackRate,
		clock:          systemClock{},
		jitter:         boundedJitter,
		logger:         (*logf.Logger)(nil),
		observe:        func(Signal) {},
		spacing:        newSpacer(),
	}
	for domain, perSecond := range defaultRates {
		c.rates[domain] = perSecond
	}
	for _, t := range defaultContentTypes {
		c.allowed[t] = true
	}
	for _, opt := range opts {
		if err := opt(c); err != nil {
			return nil, err
		}
	}
	for _, k := range c.keys {
		if !reaches(allowed, k.host) {
			return nil, fmt.Errorf("transport: the key for %q goes to a host that the client does not contact", k.host)
		}
	}
	client := *c.http
	client.CheckRedirect = keepTLS
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	client.Transport = gate{hosts: allowed, keys: c.keys, next: client.Transport}
	c.http = &client
	return c, nil
}

var errInsecureRedirect = errors.New("an https address redirected to plain http")

func keepTLS(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errInsecureRedirect
	}
	return nil
}

// Domain names the per-domain bucket an endpoint falls in: the longest
// configured domain that matches its host, or the host itself. It is empty
// for an endpoint the client cannot fetch.
func (c *Client) Domain(endpoint secret.Endpoint) string {
	target, err := parseTarget(endpoint)
	if err != nil {
		return ""
	}
	domain, _ := c.rateFor(strings.ToLower(target.Hostname()))
	return domain
}

// Rate is the most requests per second that the client makes in the Domain of an
// endpoint, and 0 for an endpoint it cannot fetch.
func (c *Client) Rate(endpoint secret.Endpoint) int {
	target, err := parseTarget(endpoint)
	if err != nil {
		return 0
	}
	_, perSecond := c.rateFor(strings.ToLower(target.Hostname()))
	return perSecond
}

func parseTarget(endpoint secret.Endpoint) (*url.URL, error) {
	target, err := url.Parse(endpoint.Reveal())
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" {
		return nil, &UnsupportedEndpointError{Endpoint: endpoint}
	}
	return target, nil
}

// Get asks for metadata when rng is nil, and holds the answer to the media types and
// the size that the client takes. With a range it asks for data, held to neither. It
// asks again for a failure that may pass, but never once the body began.
func (c *Client) Get(ctx context.Context, endpoint secret.Endpoint, rng *ByteRange) (*Response, error) {
	if c.restricted {
		endpoint = endpoint.Restrict()
	}
	target, err := parseTarget(endpoint)
	if err != nil {
		return nil, err
	}
	domain, perSecond := c.rateFor(strings.ToLower(target.Hostname()))
	interval := time.Second / time.Duration(perSecond)

	var last error
	for attempt := 0; attempt < c.maxAttempts; attempt++ {
		if err := c.awaitSlot(ctx, domain, interval); err != nil {
			return nil, err
		}
		c.logger.Debug("http request",
			logf.Endpoint("url", endpoint),
			logf.Str("range", rangeHeader(rng)),
			logf.Int("attempt", int64(attempt+1)),
			logf.Int("attempts", int64(c.maxAttempts)))
		resp, fail := c.attempt(ctx, endpoint, target, rng)
		if fail == nil {
			return resp, nil
		}
		if fail.signal != "" {
			c.observe(Signal{Domain: domain, Kind: fail.signal, RetryAfter: fail.retryAfter})
		}
		if !fail.retryable {
			return nil, fail.err
		}
		if fail.retryAfter > c.backoffCap {
			return nil, &RetryAfterError{Endpoint: endpoint, After: fail.retryAfter, Cap: c.backoffCap}
		}
		last = fail.err
		if attempt == c.maxAttempts-1 {
			break
		}
		delay := max(c.backoff(attempt), fail.retryAfter)
		c.logger.Warn("http request will be retried",
			logf.Endpoint("url", endpoint),
			logf.Str("delay", delay.String()),
			logf.Err(last))
		if err := c.clock.Sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, &RetryExhaustedError{Endpoint: endpoint, Attempts: c.maxAttempts, Err: last}
}

type failure struct {
	err        error
	retryable  bool
	retryAfter time.Duration
	signal     SignalKind
}

func (c *Client) attempt(ctx context.Context, endpoint secret.Endpoint, target *url.URL, rng *ByteRange) (*Response, *failure) {
	attemptCtx, cancel, guard := c.attemptContext(ctx, rng != nil)
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		cancel()
		return nil, &failure{err: &UnsupportedEndpointError{Endpoint: endpoint}}
	}
	req.Header.Set("User-Agent", c.userAgent)
	if rng != nil {
		req.Header.Set("Range", rangeHeader(rng))
		req.Header.Set("Accept-Encoding", "identity")
		if rng.IfRange != "" {
			req.Header.Set("If-Range", rng.IfRange)
		}
	}

	started := c.clock.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			return nil, &failure{err: ctx.Err()}
		}
		if errors.Is(err, errInsecureRedirect) {
			return nil, &failure{err: &InsecureRedirectError{Endpoint: endpoint}}
		}
		var foreign foreignHost
		if errors.As(err, &foreign) {
			return nil, &failure{err: &ForeignHostError{Endpoint: endpoint, Host: string(foreign)}}
		}
		err = guard.explain(withoutURL(err))
		c.logger.Debug("http request failed",
			logf.Endpoint("url", endpoint),
			logf.Duration("elapsed", c.clock.Now().Sub(started)),
			logf.Err(err))
		signal := Reset
		if errors.Is(err, context.DeadlineExceeded) {
			signal = TimedOut
		}
		return nil, &failure{err: err, retryable: true, signal: signal}
	}

	status := resp.StatusCode
	c.logger.Debug("http response",
		logf.Endpoint("url", endpoint),
		logf.Int("status", int64(status)),
		logf.Duration("elapsed", c.clock.Now().Sub(started)),
		logf.Str("content_type", mediaType(resp.Header.Get("Content-Type"))),
		logf.Int("content_length", resp.ContentLength),
		logf.Duration("retry_after", c.parseRetryAfter(resp.Header.Get("Retry-After"))))
	switch {
	case rng != nil && (status == http.StatusOK || status == http.StatusPartialContent || status == http.StatusPreconditionFailed):
		return c.acceptData(endpoint, resp, rng, cancel, guard)
	case status >= 200 && status < 300:
		return c.accept(endpoint, resp, cancel)
	case status == http.StatusNotFound || status == http.StatusGone:
		drain(resp, cancel)
		return nil, &failure{err: &NotFoundError{Endpoint: endpoint, Status: status}}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		drain(resp, cancel)
		c.logger.Warn("source refused access", logf.Endpoint("url", endpoint), logf.Str("status", strconv.Itoa(status)))
		return nil, &failure{err: &AuthError{Endpoint: endpoint, Status: status}}
	case status == http.StatusTooManyRequests || status >= 500:
		retryAfter := c.parseRetryAfter(resp.Header.Get("Retry-After"))
		contentType := mediaType(resp.Header.Get("Content-Type"))
		drain(resp, cancel)
		signal := SignalKind("")
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			signal = Throttled
		}
		return nil, &failure{
			err:        &StatusError{Endpoint: endpoint, Status: status, ContentType: contentType},
			retryable:  true,
			retryAfter: retryAfter,
			signal:     signal,
		}
	default:
		contentType := mediaType(resp.Header.Get("Content-Type"))
		drain(resp, cancel)
		return nil, &failure{err: &StatusError{Endpoint: endpoint, Status: status, ContentType: contentType}}
	}
}

func (c *Client) attemptContext(ctx context.Context, isData bool) (context.Context, context.CancelFunc, *watchdog) {
	if !isData {
		attemptCtx, cancel := context.WithTimeout(ctx, c.attemptTimeout)
		return attemptCtx, cancel, nil
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	guard := &watchdog{limit: c.attemptTimeout}
	guard.timer = time.AfterFunc(c.attemptTimeout, func() {
		guard.fired.Store(true)
		cancel()
	})
	return attemptCtx, func() { guard.timer.Stop(); cancel() }, guard
}

func (c *Client) acceptData(endpoint secret.Endpoint, resp *http.Response, rng *ByteRange, cancel context.CancelFunc, guard *watchdog) (*Response, *failure) {
	status := resp.StatusCode
	validator := validatorOf(resp.Header)
	superseded := &SupersededError{Endpoint: endpoint, Status: status, Sent: rng.IfRange, Got: validator}
	if status == http.StatusPreconditionFailed {
		drain(resp, cancel)
		return nil, &failure{err: superseded}
	}
	if rng.IfRange != "" && validator != rng.IfRange && (status == http.StatusOK || validator != "") {
		drain(resp, cancel)
		return nil, &failure{err: superseded}
	}
	out := &Response{
		Status:        status,
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
		Total:         -1,
		Validator:     validator,
		Body:          &idleBody{rc: resp.Body, guard: guard, cancel: cancel},
	}
	switch status {
	case http.StatusOK:
		if rng.Start > 0 {
			drain(resp, cancel)
			return nil, &failure{err: &RangeUnsupportedError{Endpoint: endpoint, Start: rng.Start}}
		}
		out.Total = resp.ContentLength
	default:
		start, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != rng.Start {
			drain(resp, cancel)
			return nil, &failure{err: &RangeUnsupportedError{Endpoint: endpoint, Start: rng.Start}}
		}
		out.Start, out.Total = start, total
	}
	guard.timer.Stop()
	return out, nil
}

func rangeHeader(rng *ByteRange) string {
	switch {
	case rng == nil:
		return "none"
	case rng.End < 0:
		return "bytes=" + strconv.FormatInt(rng.Start, 10) + "-"
	default:
		return "bytes=" + strconv.FormatInt(rng.Start, 10) + "-" + strconv.FormatInt(rng.End, 10)
	}
}

func validatorOf(h http.Header) string {
	if etag := strings.TrimSpace(h.Get("ETag")); etag != "" && !strings.HasPrefix(etag, "W/") {
		return etag
	}
	return strings.TrimSpace(h.Get("Last-Modified"))
}

func parseContentRange(value string) (start, total int64, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(value), "bytes ")
	if !found {
		return 0, 0, false
	}
	span, size, found := strings.Cut(spec, "/")
	if !found {
		return 0, 0, false
	}
	first, last, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(first, 10, 64)
	end, err2 := strconv.ParseInt(last, 10, 64)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return 0, 0, false
	}
	if size == "*" {
		return start, -1, true
	}
	total, err := strconv.ParseInt(size, 10, 64)
	if err != nil || total <= end {
		return 0, 0, false
	}
	return start, total, true
}

func (c *Client) accept(endpoint secret.Endpoint, resp *http.Response, cancel context.CancelFunc) (*Response, *failure) {
	contentType := mediaType(resp.Header.Get("Content-Type"))
	if !c.allowed[contentType] {
		drain(resp, cancel)
		return nil, &failure{err: &ContentTypeError{Endpoint: endpoint, Got: contentType}}
	}
	tooLarge := &ResponseTooLargeError{Endpoint: endpoint, Limit: c.maxBody}
	if resp.ContentLength > c.maxBody {
		drain(resp, cancel)
		return nil, &failure{err: tooLarge}
	}
	body := &boundedBody{rc: resp.Body, limit: c.maxBody, exceeded: tooLarge, cancel: cancel}
	return &Response{
		Status:        resp.StatusCode,
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
		Total:         resp.ContentLength,
		Body:          body,
	}, nil
}

func (c *Client) awaitSlot(ctx context.Context, domain string, interval time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := c.clock.Now()
	slot := c.spacing.reserve(domain, interval, now)
	if wait := slot.Sub(now); wait > 0 {
		return c.clock.Sleep(ctx, wait)
	}
	return nil
}

func (c *Client) rateFor(host string) (string, int) {
	matched, rate := "", c.fallbackRate
	for domain, perSecond := range c.rates {
		if under(domain, host) && len(domain) > len(matched) {
			matched, rate = domain, perSecond
		}
	}
	if matched == "" {
		return host, rate
	}
	return matched, rate
}

func (c *Client) backoff(attempt int) time.Duration {
	delay := c.backoffBase
	for i := 0; i < attempt && delay < c.backoffCap; i++ {
		delay *= 2
	}
	delay = min(delay, c.backoffCap)
	return delay + c.jitter(delay)
}

func (c *Client) parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(min(seconds, maxRetryAfterSeconds)) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(date.Sub(c.clock.Now()), 0)
	}
	return 0
}

func boundedJitter(delay time.Duration) time.Duration {
	return time.Duration(rand.Int64N(int64(delay)/jitterDivisor + 1))
}

func mediaType(header string) string {
	parsed, _, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	return parsed
}

func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func drain(resp *http.Response, cancel context.CancelFunc) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, errorBodyDrainBytes))
	_ = resp.Body.Close()
	cancel()
}

type boundedBody struct {
	rc       io.ReadCloser
	limit    int64
	read     int64
	exceeded error
	cancel   context.CancelFunc
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if b.read > b.limit {
		return 0, b.exceeded
	}
	if room := b.limit - b.read + 1; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := b.rc.Read(p)
	b.read += int64(n)
	if b.read > b.limit {
		return n - int(b.read-b.limit), b.exceeded
	}
	return n, err
}

type watchdog struct {
	timer *time.Timer
	limit time.Duration
	fired atomic.Bool
}

func (w *watchdog) explain(err error) error {
	if w == nil || !w.fired.Load() {
		return err
	}
	return fmt.Errorf("no data for %s: %w", w.limit, context.DeadlineExceeded)
}

type idleBody struct {
	rc     io.ReadCloser
	guard  *watchdog
	cancel context.CancelFunc
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.guard.timer.Reset(b.guard.limit)
	n, err := b.rc.Read(p)
	b.guard.timer.Stop()
	if err != nil && err != io.EOF {
		return n, b.guard.explain(err)
	}
	return n, err
}

func (b *idleBody) Close() error {
	err := b.rc.Close()
	b.cancel()
	return err
}

func (b *boundedBody) Close() error {
	err := b.rc.Close()
	b.cancel()
	return err
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
