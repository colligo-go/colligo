// Package study runs the commands of a study of colligo with the source
// adapters of another module, so that one written for a private source stays out
// of this repository (docs/CONTRIBUTING.md, "Adapter for a private source").
package study

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/heavy"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

// Adapter makes a source that reaches the network through net alone. It is also
// called with a nil net, to ask the source for its ID, Hosts and Key.
type Adapter = func(net transport.Transport) source.Source

// Run runs a command of a study as colligo does, one of heavy.Commands such as
// fetch or status, and returns its exit code. What an adapter has is asked for
// as <id>:<accession>, and its class is that of [sources.<id>].
func Run(args []string, stdout, stderr io.Writer, adapters ...Adapter) int {
	outside, err := heavy.AdaptersOf(adapters)
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return 1
	}
	if len(args) == 0 || !slices.Contains(heavy.Commands, args[0]) {
		fmt.Fprintf(stderr, "give a command of a study: %s\n", strings.Join(heavy.Commands, ", "))
		return 1
	}
	return heavy.RunWith(outside, args[0], args[1:], stdout, stderr)
}
