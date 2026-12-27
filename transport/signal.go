package transport

import "time"

// Signal is one sign of congestion on a domain, the input of the adaptive
// concurrency of SPEC §12. RetryAfter is what the server asked for, zero
// when it asked nothing.
type Signal struct {
	Domain     string
	Kind       SignalKind
	RetryAfter time.Duration
}

type SignalKind string

// Throttled is a 429 or a 503, and Reset a connection that failed in any way that is
// not a timeout.
const (
	Throttled SignalKind = "throttled"
	TimedOut  SignalKind = "timeout"
	Reset     SignalKind = "reset"
)
