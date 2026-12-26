package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
)

// Change is the keys that differ between two configurations, as they are written
// in the file and never with a value. Binding are the ones that a study was made
// with, the release and the assembly of its reference; Other are the rest.
type Change struct {
	Binding []string
	Other   []string
}

type sections struct {
	Study       map[string]any
	Sources     map[string]map[string]any
	Reference   map[string]any
	Experiments map[string]map[string]any
}

var keyNames = map[string]string{
	"name": "name", "mode": "mode", "classification": "classification",
	"Assets": "assets", "Assembly": "assembly", "Release": "release",
	"Type": "type", "Chemistry": "chemistry", "LeftOut": "left_out",
}

// Changed compares c with the Canonical of an earlier run (RELIABILITY.md M8).
// It leaves out what only changes the speed, the section of a source or of an
// experiment that is new, and a reference that is declared for the first time.
func (c Config) Changed(before []byte) (Change, error) {
	now, err := c.Canonical()
	if err != nil {
		return Change{}, err
	}
	var was, is sections
	if err := json.Unmarshal(before, &was); err != nil {
		return Change{}, fmt.Errorf("the configuration that the study kept cannot be read: %w", err)
	}
	if err := json.Unmarshal(now, &is); err != nil {
		return Change{}, err
	}
	var out Change
	out.compare("study", was.Study, is.Study)
	for _, k := range differing(was.Reference, is.Reference) {
		if entry := "[reference] " + keyNames[k]; was.Reference[k] != nil && k != "Assets" {
			out.Binding = append(out.Binding, entry)
		} else {
			out.Other = append(out.Other, entry)
		}
	}
	out.compareNamed("sources", was.Sources, is.Sources)
	out.compareNamed("experiments", was.Experiments, is.Experiments)
	return out, nil
}

func (c *Change) compareNamed(section string, was, is map[string]map[string]any) {
	for _, id := range slices.Sorted(maps.Keys(was)) {
		if now, ok := is[id]; ok {
			c.compare(section+"."+id, was[id], now)
			continue
		}
		c.Other = append(c.Other, "["+section+"."+id+"]")
	}
}

func (c *Change) compare(header string, was, is map[string]any) {
	for _, k := range differing(was, is) {
		c.Other = append(c.Other, "["+header+"] "+keyNames[k])
	}
}

func differing(was, is map[string]any) []string {
	var out []string
	for k := range keyNames {
		if !reflect.DeepEqual(was[k], is[k]) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
