package secret

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
)

const canary = "CANARY-MUST-NOT-LEAK"

func assertNeverLeaks(t *testing.T, label string, v any) {
	t.Helper()
	forms := []string{
		fmt.Sprintf("%v", v),
		fmt.Sprintf("%s", v),
		fmt.Sprintf("%+v", v),
		fmt.Sprintf("%#v", v),
	}
	if b, err := json.Marshal(v); err != nil {
		t.Fatalf("%s: json.Marshal: %v", label, err)
	} else {
		forms = append(forms, string(b))
	}
	for _, f := range forms {
		if strings.Contains(f, canary) {
			t.Errorf("%s: leaked the canary in %q", label, f)
		}
	}
}

func TestSecretNeverLeaks(t *testing.T) {
	assertNeverLeaks(t, "Secret", NewSecret(canary))
}

func TestRestrictedNameNeverLeaks(t *testing.T) {
	assertNeverLeaks(t, "restricted Name", Name{raw: canary, opaque: "op4c0id", restricted: true})
}

func TestPublicNameShowsThePath(t *testing.T) {
	n := NewName("reads.fastq.gz")
	if got := n.String(); got != "reads.fastq.gz" {
		t.Errorf("String() = %q, want %q", got, "reads.fastq.gz")
	}
}

func TestNameRaw(t *testing.T) {
	n := Name{raw: canary, restricted: true, opaque: "op4c0id"}
	if got := fsaccess.Reveal(n.Raw); got != canary {
		t.Errorf("Raw() = %q, want the real path", got)
	}
}

func TestEndpointNeverLeaksQuery(t *testing.T) {
	e, err := NewEndpoint("https://example.org/path?token=" + canary)
	if err != nil {
		t.Fatal(err)
	}
	assertNeverLeaks(t, "Endpoint with a query", e)
}

func TestRestrictedEndpointNeverLeaksThePath(t *testing.T) {
	e, err := NewEndpoint("https://example.org/" + canary + "?x=1")
	if err != nil {
		t.Fatal(err)
	}
	e.restricted = true
	assertNeverLeaks(t, "restricted Endpoint", e)
	if got := e.String(); got != "https://example.org/[REDACTED]" {
		t.Errorf("restricted String() = %q", got)
	}
}

func TestJoinedEndpointHidesItsQuery(t *testing.T) {
	base, err := NewEndpoint("https://mirror.example/api/")
	if err != nil {
		t.Fatal(err)
	}
	joined := base.Join(url.Values{"token": {canary}}, "filereport")
	if got := joined.String(); got != "https://mirror.example/api/filereport" {
		t.Errorf("String = %q", got)
	}
	if joined.u.Query().Get("token") != canary {
		t.Errorf("the query was not set: %q", joined.u.RawQuery)
	}
	assertNeverLeaks(t, "joined Endpoint", joined)
}

func TestJoinedEndpointStaysRestricted(t *testing.T) {
	base := Endpoint{u: &url.URL{Scheme: "https", Host: "private.example", Path: "/" + canary}, restricted: true}
	joined := base.Join(url.Values{"q": {"1"}}, "more")
	if !joined.restricted {
		t.Fatal("the restriction was lost")
	}
	assertNeverLeaks(t, "joined restricted Endpoint", joined)
}

func TestJoinOnTheZeroEndpointIsZero(t *testing.T) {
	if got := (Endpoint{}).Join(url.Values{"a": {"b"}}, "x").String(); got != "" {
		t.Errorf("String = %q", got)
	}
}

func TestNoAddressIsTheZeroEndpoint(t *testing.T) {
	e, err := NewEndpoint("")
	if err != nil || e != (Endpoint{}) {
		t.Errorf("no address became a value of its own (%v)", err)
	}
}

func TestEndpointRevealKeepsTheQueryThatStringDrops(t *testing.T) {
	e, err := NewEndpoint("https://example.org/a?api_key=SENTINEL")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Reveal(); got != "https://example.org/a?api_key=SENTINEL" {
		t.Fatalf("Reveal %q", got)
	}
	if strings.Contains(e.String(), "SENTINEL") {
		t.Fatalf("String leaks the query: %q", e.String())
	}
	if (Endpoint{}).Reveal() != "" {
		t.Fatal("zero Endpoint must reveal an empty string")
	}
}

func TestARestrictedEndpointShowsItsHostAndKeepsItsAddress(t *testing.T) {
	e, err := NewEndpoint("https://example.org/" + canary + "/a?key=" + canary)
	if err != nil {
		t.Fatal(err)
	}
	restricted := e.Restrict()
	assertNeverLeaks(t, "a restricted Endpoint", restricted)
	if !strings.Contains(restricted.String(), "example.org") || restricted.Reveal() != e.Reveal() {
		t.Errorf("it shows %s", restricted)
	}
	if public := NewName(canary).Restrict("file-1"); !public.Restricted() || public.String() != "file-1" {
		t.Errorf("a public name made restricted shows %s", public)
	}
}

func TestANameMadeFromAnotherKeepsItsClassification(t *testing.T) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reads := canary + ".fastq.gz"
	whole := filepath.Join(folder, reads)
	made := map[string]struct {
		from       func(Name) (Name, error)
		raw, shown string
	}{
		"WithSuffix":    {func(n Name) (Name, error) { return n.WithSuffix(".part"), nil }, whole + ".part", "file-7.part"},
		"WithoutSuffix": {func(n Name) (Name, error) { return n.WithoutSuffix(".gz"), nil }, filepath.Join(folder, canary+".fastq"), "file-7"},
		"Dir":           {func(n Name) (Name, error) { return n.Dir(), nil }, folder, "file-7/.."},
		"Base":          {func(n Name) (Name, error) { return n.Base(), nil }, reads, "file-7"},
		"Join":          {func(n Name) (Name, error) { return n.Join(NewName(reads)), nil }, filepath.Join(whole, reads), "file-7/[REDACTED]"},
		"Absolute":      {Name.Absolute, whole, "file-7"},
		"RealPath":      {Name.RealPath, whole, "file-7"},
		"Restrict":      {func(n Name) (Name, error) { return n.Restrict("file-8"), nil }, whole, "file-8"},
		"Rel":           {func(n Name) (Name, error) { return n.Rel(NewName(folder)) }, reads, "file-7"},
	}
	for m := range reflect.TypeFor[Name]().Methods() {
		if m.Type.NumOut() > 0 && m.Type.Out(0) == reflect.TypeFor[Name]() && made[m.Name].from == nil {
			t.Errorf("%s makes a name, and no case here says how it looks when it is restricted", m.Name)
		}
	}
	for method, want := range made {
		n, err := want.from(RestrictedName(whole, "file-7"))
		if err != nil || n != RestrictedName(want.raw, want.shown) {
			t.Errorf("%s of a restricted name is %#v (%v), want one that shows %s", method, n, err, want.shown)
		}
		assertNeverLeaks(t, method, n)
		if method == "Restrict" {
			continue
		}
		if n, err := want.from(NewName(whole)); err != nil || n != NewName(want.raw) {
			t.Errorf("%s of a public name is %s (%v), want %s", method, n, err, want.raw)
		}
	}
}

func TestARestrictedNameStaysSoInAPublicFolder(t *testing.T) {
	n := NewName("study").Join(RestrictedName(canary, "file-7"))
	if n != RestrictedName(filepath.Join("study", canary), "file-7") || !n.Restricted() || NewName("study").Restricted() {
		t.Errorf("got %#v", n)
	}
}

func TestANameIsPlacedBesideAnother(t *testing.T) {
	for beside, want := range map[string]string{"study/inputs/samples.csv": "study/inputs/reads/r1.fq", "samples.csv": "reads/r1.fq"} {
		if got := NewName(beside).Dir().Join(NewName("reads/r1.fq")); got.String() != filepath.FromSlash(want) {
			t.Errorf("beside %s it is %s, want %s", beside, got, want)
		}
	}
}

func TestANameOutsideTheFolderIsNotRelativeToIt(t *testing.T) {
	_, err := RestrictedName("/clinic/"+canary, "file-7").Rel(NewName("/study"))
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Errorf("got %v, want an error without the path", err)
	}
}

func TestTheHostOfAnEndpointIsItsNameAlone(t *testing.T) {
	for raw, want := range map[string]string{"https://user:pass@Example.org:8443/x?key=1": "Example.org", "http://[::1]:80/": "::1", "": ""} {
		e, err := NewEndpoint(raw)
		if err != nil || e.Host() != want {
			t.Errorf("the host of %q is %q (%v), want %q", raw, e.Host(), err, want)
		}
	}
}

func TestHasQueryNamesWhatStringLeavesOut(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://ftp.ebi.ac.uk/a.fastq.gz":          false,
		"https://ftp.ebi.ac.uk/a.fastq.gz?token=x":  true,
		"https://user:pw@ftp.ebi.ac.uk/a.fastq.gz":  true,
		"https://ftp.ebi.ac.uk/a.fastq.gz#fragment": true,
	} {
		e, err := NewEndpoint(raw)
		if err != nil {
			t.Fatal(err)
		}
		if e.HasQuery() != want {
			t.Errorf("HasQuery(%s) = %v", e, !want)
		}
	}
	if (Endpoint{}).HasQuery() {
		t.Error("an empty endpoint has a query")
	}
}

func TestTheBaseOfAnEndpointIsTheNameOfTheFileAtTheSource(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.org/files/ENCFF1/@@download/ENCFF1.fastq.gz": "ENCFF1.fastq.gz",
		"https://example.org/reads%20one.fastq.gz?token=" + canary:    "reads one.fastq.gz",
		"https://example.org/files/":                                  "",
		"https://example.org":                                         "",
		"":                                                            "",
	} {
		e, err := NewEndpoint(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.Base(); got != NewName(want) {
			t.Errorf("Base() of %s = %q, want %q", e, got, want)
		}
		e.restricted = true
		if got := e.Base(); want != "" && (!got.Restricted() || fsaccess.Reveal(got.Raw) != want) {
			t.Errorf("Base() of a restricted endpoint = %q, restricted %t", fsaccess.Reveal(got.Raw), got.Restricted())
		}
	}
	e, err := NewEndpoint("https://example.org/" + canary)
	if err != nil {
		t.Fatal(err)
	}
	e.restricted = true
	assertNeverLeaks(t, "Base of a restricted Endpoint", e.Base())
}
