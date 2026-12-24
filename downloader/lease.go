package downloader

import (
	"context"
	"errors"
	"io"
	"syscall"

	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

func (d *Downloader) lease(ctx context.Context, url secret.Endpoint) (*Lease, error) {
	if d.limiter == nil {
		return nil, nil
	}
	lease, err := d.limiter.Acquire(ctx, d.domainOf(url))
	var later *transport.RetryAfterError
	if errors.As(err, &later) {
		later.Endpoint = url
	}
	return lease, err
}

func (l *Lease) count(r io.Reader) io.Reader {
	if l == nil {
		return r
	}
	return &countedBody{r: r, lease: l}
}

type countedBody struct {
	r     io.Reader
	lease *Lease
}

func (c *countedBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.lease.Transferred(int64(n))
	}
	return n, err
}

func congested(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var cut *IncompleteError
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &cut)
}
