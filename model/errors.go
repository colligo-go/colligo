package model

import "fmt"

// SourceErrorKind says what was wrong with an answer, for a program to act on.
type SourceErrorKind string

// SourceUnavailable and SourceUnexpectedStatus are of the network or of the server,
// and may pass. The others are an accession that cannot be asked for, or an answer
// that the adapter cannot read.
const (
	SourceInvalidAccession SourceErrorKind = "invalid_accession"
	SourceNoTransport      SourceErrorKind = "no_transport"
	SourceUnavailable      SourceErrorKind = "unavailable"
	SourceUnexpectedStatus SourceErrorKind = "unexpected_status"
	SourceTooLarge         SourceErrorKind = "too_large"
	SourceEmptyResponse    SourceErrorKind = "empty_response"
	SourceNotTabular       SourceErrorKind = "not_tabular"
	SourceMissingColumn    SourceErrorKind = "missing_column"
	SourceNoUsableRuns     SourceErrorKind = "no_usable_runs"
)

// SourceError reports a response that cannot be trusted. Detail never carries
// a URL, a path or any part of the response body.
type SourceError struct {
	Source string
	Kind   SourceErrorKind
	Detail string
	Err    error
}

func (e *SourceError) Error() string {
	msg := fmt.Sprintf("source %s: %s: %s", e.Source, e.Kind, e.Detail)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *SourceError) Unwrap() error { return e.Err }

func (e *SourceError) Severity() Severity { return Blocking }

// NotFoundError says that the source answered, and that it does not have the
// accession. A source that did not answer is a SourceError.
type NotFoundError struct {
	Source    string
	Accession string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("source %s: accession %s not found", e.Source, e.Accession)
}

func (e *NotFoundError) Severity() Severity { return Blocking }
