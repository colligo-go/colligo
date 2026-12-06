package model

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func tlaDefinition(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../spec/resume.tla")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\n"+name+" ==")
	if start < 0 {
		t.Fatalf("spec/resume.tla has no %s", name)
	}
	body := src[start+len(name)+4:]
	if end := strings.Index(body, "\n\n"); end >= 0 {
		body = body[:end]
	}
	return body
}

func TestTransitionsAreTheOnesTheModelChecks(t *testing.T) {
	pairs := regexp.MustCompile(`<<"(\w+)", "(\w+)">>`).FindAllStringSubmatch(tlaDefinition(t, "Transitions"), -1)
	if len(pairs) == 0 {
		t.Fatal("no transition parsed from spec/resume.tla")
	}
	inModel := map[[2]Status]bool{}
	for _, p := range pairs {
		inModel[[2]Status{Status(p[1]), Status(p[2])}] = true
	}
	inCode := map[[2]Status]bool{}
	for from, tos := range transitions {
		for _, to := range tos {
			inCode[[2]Status{from, to}] = true
		}
	}
	for pair := range inModel {
		if !inCode[pair] {
			t.Errorf("the model allows %s → %s, the code does not", pair[0], pair[1])
		}
	}
	for pair := range inCode {
		if !inModel[pair] {
			t.Errorf("the code allows %s → %s, the model does not", pair[0], pair[1])
		}
		if !CanTransition(pair[0], pair[1]) {
			t.Errorf("CanTransition refuses %s → %s", pair[0], pair[1])
		}
	}
}

func TestStatusesAreTheOnesTheModelChecks(t *testing.T) {
	var fromModel []string
	for _, m := range regexp.MustCompile(`"(\w+)"`).FindAllStringSubmatch(tlaDefinition(t, "Statuses"), -1) {
		fromModel = append(fromModel, m[1])
	}
	var fromCode []string
	for _, s := range Statuses() {
		fromCode = append(fromCode, string(s))
	}
	sort.Strings(fromModel)
	sort.Strings(fromCode)
	if strings.Join(fromModel, " ") != strings.Join(fromCode, " ") {
		t.Fatalf("model %v\ncode  %v", fromModel, fromCode)
	}
}

func TestEveryStatusOfTheTableIsKnown(t *testing.T) {
	known := map[Status]bool{}
	for _, s := range Statuses() {
		known[s] = true
	}
	for from, tos := range transitions {
		for _, s := range append([]Status{from}, tos...) {
			if !known[s] {
				t.Errorf("%s is in the table but not in Statuses", s)
			}
		}
	}
}

func TestTransitionsOutsideTheTableAreRefused(t *testing.T) {
	for _, pair := range [][2]Status{
		{StatusDone, StatusDownloading},
		{StatusPending, StatusDone},
		{StatusDownloading, StatusValidating},
		{StatusSuperseded, StatusDone},
		{StatusAbandoned, StatusDownloading},
		{"", StatusQueued},
	} {
		if CanTransition(pair[0], pair[1]) {
			t.Errorf("%s → %s allowed", pair[0], pair[1])
		}
	}
}
