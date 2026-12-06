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

const (
	Throttled SignalKind = "throttled"
	TimedOut  SignalKind = "timeout"
	Reset     SignalKind = "reset"
)
