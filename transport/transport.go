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

// ByteRange asks for data: the body is streamed with no limit of size. End is
// the last byte, inclusive, and negative for the rest of the file. IfRange is
// the validator the bytes before Start were read under.
type ByteRange struct {
	Start   int64
	End     int64
	IfRange string
}

// Response is a successful answer, whose Body the caller closes. ContentLength
// and Total are -1 when unknown. Validator is the strong ETag, else
// Last-Modified, else empty: a weak ETag cannot be sent in If-Range.
type Response struct {
	Status        int
	ContentType   string
	ContentLength int64
	Start         int64
	Total         int64
	Validator     string
	Body          io.ReadCloser
}
