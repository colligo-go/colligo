package heavy

import (
	"strings"
	"testing"

	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

type named struct {
	source.Source
	id string
}

func (n named) ID() string { return n.id }

func TestAnAdapterHasAnIDOfItsOwn(t *testing.T) {
	for ids, says := range map[string]string{
		"lab":         "",
		"lab clinic":  "",
		"lab lab":     "the id lab of an adapter is already that of another",
		"lab ena":     "the id ena of an adapter is already that of another",
		"gencode":     "the id gencode of an adapter is already that of another",
		"lab Clinic":  "the id \"Clinic\" of an adapter is not in lower-case letters, digits, _ and -",
		"../lab":      "the id \"../lab\" of an adapter is not in lower-case letters, digits, _ and -",
		"1000genomes": "the id \"1000genomes\" of an adapter is not in lower-case letters, digits, _ and -",
	} {
		var all []func(transport.Transport) source.Source
		for _, id := range strings.Fields(ids) {
			all = append(all, func(transport.Transport) source.Source { return named{id: id} })
		}
		outside, err := AdaptersOf(all)
		if says == "" && (err != nil || len(outside) != len(all)) || says != "" && (err == nil || err.Error() != says) {
			t.Errorf("%s: %d adapters, %v, want %q", ids, len(outside), err, says)
		}
	}
}
