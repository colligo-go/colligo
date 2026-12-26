package config

import (
	"slices"
	"strings"
	"testing"
)

func TestTheKeysThatChangedAreNamedAndNeverTheirValues(t *testing.T) {
	const was = "[study]\nname = \"s\"\n[sources.ena]\nclassification = \"public\"\n[reference]\nrelease = \"44\"\n[experiments.PRJEB1]\ntype = \"rnaseq\"\n"
	for name, c := range map[string]struct {
		from, to       string
		binding, other []string
	}{
		"nothing":                     {"", "", nil, nil},
		"the mode":                    {"[sources.ena]", "mode = \"permissive\"\n[sources.ena]", nil, []string{"[study] mode"}},
		"the release":                 {"\"44\"", "\"45\"", []string{"[reference] release"}, nil},
		"the release taken off":       {"release = \"44\"\n", "", []string{"[reference] release"}, nil},
		"a first assembly":            {"release =", "assembly = \"GRCh38\"\nrelease =", nil, []string{"[reference] assembly"}},
		"the assets":                  {"release =", "assets = [\"gtf\"]\nrelease =", nil, []string{"[reference] assets"}},
		"a type":                      {"\"rnaseq\"", "\"chipseq\"", nil, []string{"[experiments.PRJEB1] type"}},
		"a run left out":              {"type =", "left_out = [\"ERR1: withdrawn\"]\ntype =", nil, []string{"[experiments.PRJEB1] left_out"}},
		"an experiment more":          {"[experiments.PRJEB1]", "[experiments.PRJEB2]\ntype = \"rnaseq\"\n[experiments.PRJEB1]", nil, nil},
		"an experiment less":          {"[experiments.PRJEB1]\ntype = \"rnaseq\"\n", "", nil, []string{"[experiments.PRJEB1]"}},
		"a source more":               {"[reference]", "[sources.gencode]\nclassification = \"public\"\n[reference]", nil, nil},
		"what only changes the speed": {"[reference]", "rate_limit = 3\n[download]\nworkers = 1\nconnections = 4\n[verify]\nworkers = 9\n[reference]", nil, nil},
	} {
		before, err := parse(t, was).Canonical()
		if err != nil {
			t.Fatal(err)
		}
		got, err := parse(t, strings.Replace(was, c.from, c.to, 1)).Changed(before)
		if err != nil || !slices.Equal(got.Binding, c.binding) || !slices.Equal(got.Other, c.other) {
			t.Errorf("%s: %+v (%v)", name, got, err)
		}
	}
	before, err := parse(t, "[reference]\nassets = [\"gtf\"]\n").Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parse(t, "[reference]\nassets = [\"fasta\"]\n").Changed(before); err != nil || got.Binding != nil || !slices.Equal(got.Other, []string{"[reference] assets"}) {
		t.Errorf("another asset of the same reference: %+v (%v)", got, err)
	}
	if _, err := Default().Changed([]byte("{")); err == nil {
		t.Error("a configuration that is cut has no error")
	}
}
