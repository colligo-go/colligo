// Package doors holds what the light and the heavy door of colligo share.
package doors

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/source/encode"
	"github.com/colligo-go/colligo/transport"
)

// Interruptible returns a context that the first Ctrl-C or SIGTERM cancels.
// The second one ends the process, so a shutdown that hangs can be left.
func Interruptible() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// Network returns the client that downloads data from the hosts of the sources
// and the limiter that learns from it. A transport already given, as in a
// test, is used as it is.
func Network(net transport.Transport, sources []source.Source, log *logf.Logger, opts ...transport.Option) (transport.Transport, *downloader.AIMD, error) {
	limiter, err := downloader.NewAIMD(downloader.WithAIMDLogger(log))
	if err != nil {
		return nil, nil, err
	}
	if net != nil {
		return net, limiter, nil
	}
	var hosts []string
	for _, s := range sources {
		hosts = append(hosts, s.Hosts()...)
	}
	client, err := transport.New(hosts, append([]transport.Option{transport.WithObserver(limiter.Observe), transport.WithLogger(log)}, opts...)...)
	if err != nil {
		return nil, nil, err
	}
	return client, limiter, nil
}

// Adapter returns the source of runs that id names: ENCODE, or else the ENA.
func Adapter(id string, net transport.Transport) source.Source {
	if id == "encode" {
		return encode.New(encode.WithTransport(net))
	}
	return ena.New(ena.WithTransport(net))
}

// LockWritten says what became of a lock, and what it no longer pins.
func LockWritten(lock secret.Name, files int, changes lockfile.Changes) string {
	count := format.Plural(files, "file", "files")
	if changes == (lockfile.Changes{}) {
		return fmt.Sprintf("%s already pins %s: nothing changed", lock, count)
	}
	said := fmt.Sprintf("wrote %s: %s", lock, count)
	if changes.New {
		return said
	}
	return fmt.Sprintf("%s (%d added, %d changed, %d no longer there)", said, changes.Added, changes.Changed, changes.Removed)
}

// Accession reads an accession as a person gives it: PRJEB12345, ENCSR000AEM,
// ena:srr1234567 or the address of a page of the ENA or of ENCODE.
func Accession(arg string) (request.SourceRef, error) {
	value := strings.TrimSpace(arg)
	switch strings.ToLower(strings.TrimRight(value, ": ")) {
	case "", "ena", "encode":
		return request.SourceRef{}, errors.New("give the accession to download, such as PRJEB12345, ena:SRR1234567 or encode:ENCSR000AEM")
	}
	if !strings.ContainsAny(value, ":/") {
		value = sourceOf(value) + ":" + value
	}
	ref, err := request.ParseSource(value, nil)
	var usage *request.UsageError
	if errors.As(err, &usage) {
		return request.SourceRef{}, errors.New(strings.NewReplacer("--source: ", "", "--source ", "").Replace(usage.Error()))
	}
	return ref, err
}

func sourceOf(accession string) string {
	if strings.HasPrefix(strings.ToUpper(accession), "ENC") {
		return "encode"
	}
	return "ena"
}

// Parse reads flags and arguments in any order, until a --, and returns the
// arguments: flag.Parse alone stops at the first one.
func Parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var paths []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if endedByTerminator(fs, args, len(args)-len(rest)) {
			return append(paths, rest...), nil
		}
		if len(rest) == 0 {
			return paths, nil
		}
		paths = append(paths, rest[0])
		args = rest[1:]
	}
}

func endedByTerminator(fs *flag.FlagSet, args []string, consumed int) bool {
	if consumed == 0 || args[consumed-1] != "--" {
		return false
	}
	if consumed < 2 || !strings.HasPrefix(args[consumed-2], "-") || strings.Contains(args[consumed-2], "=") {
		return true
	}
	f := fs.Lookup(strings.TrimLeft(args[consumed-2], "-"))
	if f == nil {
		return true
	}
	boolean, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && boolean.IsBoolFlag()
}
