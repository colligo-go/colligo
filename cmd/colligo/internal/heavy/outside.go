package heavy

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

// Adapters are the sources of another module by their id. A source of colligo
// that has the id of one of them is not used.
type Adapters map[string]func(net transport.Transport) source.Source

var sourceID = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func isOwn(id string) bool {
	_, isReference := references[id]
	return isReference || slices.Contains([]string{"ena", "encode"}, id)
}

// AdaptersOf gives each adapter its id. One that is no id, or that is already
// taken, is an error.
func AdaptersOf(all []func(net transport.Transport) source.Source) (Adapters, error) {
	out := Adapters{}
	for _, adapter := range all {
		id := adapter(nil).ID()
		switch {
		case !sourceID.MatchString(id):
			return nil, fmt.Errorf("the id %q of an adapter is not in lower-case letters, digits, _ and -", id)
		case isOwn(id) || out[id] != nil:
			return nil, fmt.Errorf("the id %s of an adapter is already that of another", id)
		}
		out[id] = adapter
	}
	return out, nil
}
