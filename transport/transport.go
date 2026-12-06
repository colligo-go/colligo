// Package transport fetches metadata and data over HTTP. It is the only
// package that reveals the real value of a secret.Endpoint. A metadata body
// is always bounded in size; a data body is streamed, never held.
package transport

import (
	"context"
	"io"

	"github.com/colligo-go/colligo/secret"
)

// Transport is the network seam of the adapters and of the downloader. A
// fake implementation in a test replaces the HTTP client without touching
// its caller.
type Transport interface {
	Get(ctx context.Context, endpoint secret.Endpoint, rng *ByteRange) (*Response, error)
}

// ByteRange turns a request into a data request: the body is streamed with
// no size limit and no media type check, and Accept-Encoding is identity.
// End is the last byte, inclusive; a negative End leaves the range open to
// the end of the file. IfRange is the validator the bytes before Start were
// read under, sent as If-Range; an answer under any other validator is a
// SupersededError.
type ByteRange struct {
	Start   int64
	End     int64
	IfRange string
}

// Response carries a successful answer. Body must be closed by the caller.
// ContentLength is -1 when the server did not declare it. Start is the
// offset of the first byte of Body in the file. Total is the size of the
// whole file, -1 when unknown. Validator is the strong ETag of the answer,
// else its Last-Modified, else empty: a weak ETag cannot be sent in
// If-Range, so it is never a validator.
type Response struct {
	Status        int
	ContentType   string
	ContentLength int64
	Start         int64
	Total         int64
	Validator     string
	Body          io.ReadCloser
}
