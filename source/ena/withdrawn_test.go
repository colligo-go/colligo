package ena_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source/ena"
	"github.com/colligo-go/colligo/transport"
)

var listed = time.Date(2026, 12, 24, 10, 16, 56, 0, time.UTC)

type archives struct {
	*enafake.Server
	transport.Transport
	source *ena.Source
	ranges []transport.ByteRange
	read   int
	before func(request int)
}

func (a *archives) Get(ctx context.Context, endpoint secret.Endpoint, rng *transport.ByteRange) (*transport.Response, error) {
	if rng != nil {
		a.ranges = append(a.ranges, *rng)
		if a.before != nil {
			a.before(len(a.ranges))
		}
	}
	resp, err := a.Transport.Get(ctx, endpoint, rng)
	if err == nil {
		resp.Body = counted{resp.Body, &a.read}
	}
	return resp, err
}

type counted struct {
	io.ReadCloser
	read *int
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	*c.read += n
	return n, err
}

func (a *archives) runsCutByARequest(list []byte) []string {
	var runs []string
	for _, r := range a.ranges {
		if r.Start == 0 {
			continue
		}
		row := list[bytes.LastIndexByte(list[:r.Start], '\n')+1:]
		run, _, _ := bytes.Cut(row, []byte("\t"))
		runs = append(runs, string(run))
	}
	return runs
}

func newArchives(t *testing.T, list []byte) *archives {
	t.Helper()
	server := enafake.New(t)
	client, err := transport.New(ena.New().Hosts(),
		transport.WithHTTPClient(server.HTTPClient()),
		transport.WithRate("ebi.ac.uk", 100000),
		transport.WithRate("ncbi.nlm.nih.gov", 100000),
		transport.WithDefaultRate(100000),
		transport.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	a := &archives{Server: server, Transport: client}
	a.source = ena.New(ena.WithTransport(a), ena.WithClock(func() time.Time { return listed.Add(time.Hour) }))
	a.serve(list, listed)
	return a
}

func (a *archives) serve(list []byte, changed time.Time) {
	a.ServeRunMembers(func(w http.ResponseWriter, req *http.Request) { enafake.ServeAsNCBI(w, req, changed, list) })
}

func outOfThePublic(n int) map[string]string {
	runs := map[string]string{}
	for i := range n {
		word := "suppressed"
		if i%3 == 0 {
			word = "unpublished"
		}
		runs[fmt.Sprintf("%sRR%d", []string{"D", "E", "S"}[i%3], 900000+7*i)] = word
	}
	return runs
}

func inThePublic(n int) []string {
	runs := make([]string, n)
	for i := range runs {
		runs[i] = fmt.Sprintf("%sRR%d", []string{"D", "E", "S"}[i%3], 900003+7*i)
	}
	return runs
}

func TestWithdrawnAgreesWithAReadOfTheWholeList(t *testing.T) {
	for _, size := range []struct{ out, public int }{{1, 0}, {1, 5000}, {90, 10}, {1500, 0}, {1600, 1}, {3000, 200}, {9000, 6000}} {
		t.Run(fmt.Sprintf("%d out and %d public", size.out, size.public), func(t *testing.T) {
			t.Parallel()
			out, public := outOfThePublic(size.out), inThePublic(size.public)
			sorted := slices.Sorted(maps.Keys(out))
			list := enafake.RunMembers(out, public)
			a := newArchives(t, list)
			asked := []string{sorted[0], sorted[len(sorted)-1], "DRR1", "ERR1", "SRR1", "SRR99999999"}
			for i := 1; i < 20; i++ {
				asked = append(asked, sorted[i*len(sorted)/20])
				if len(public) > 0 {
					asked = append(asked, public[i*len(public)/20])
				}
			}
			if _, _, err := a.source.Withdrawn(context.Background(), asked); err != nil {
				t.Fatal(err)
			}
			asked = append(asked, a.runsCutByARequest(list)...)
			for _, run := range asked {
				want := map[string]string{}
				if word, ok := out[run]; ok {
					want[run] = word
				}
				got, raw, err := a.source.Withdrawn(context.Background(), []string{run})
				if err != nil || !maps.Equal(got, want) {
					t.Errorf("%s gave %v (%v), want %v", run, got, err, want)
				}
				if len(raw) != 1+len(want) {
					t.Errorf("%s kept %d answers, want the one of the ENA and %d", run, len(raw), len(want))
				}
			}
			want := map[string]string{}
			for _, run := range asked {
				if word, ok := out[run]; ok {
					want[run] = word
				}
			}
			got, _, err := a.source.Withdrawn(context.Background(), asked)
			if err != nil || !maps.Equal(got, want) {
				t.Errorf("all together gave %v (%v), want %v", got, err, want)
			}
		})
	}
}

func TestWithdrawnReadsLittleOfTheList(t *testing.T) {
	out := outOfThePublic(9000)
	sorted := slices.Sorted(maps.Keys(out))
	list := enafake.RunMembers(out, inThePublic(6000))
	a := newArchives(t, list)
	near := sorted[8000:8004]
	if _, _, err := a.source.Withdrawn(context.Background(), near[:1]); err != nil {
		t.Fatal(err)
	}
	alone := len(a.ranges)
	for i, r := range a.ranges {
		if (r.IfRange == "") != (i == 0) {
			t.Errorf("request %d of the list was sent under the validator %q", i+1, r.IfRange)
		}
	}
	if a.read > len(list)/8 {
		t.Errorf("read %d of the %d bytes of the list", a.read, len(list))
	}
	got, raw, err := a.source.Withdrawn(context.Background(), near)
	if err != nil || len(got) != len(near) || len(a.ranges) != 2*alone {
		t.Errorf("four runs side by side gave %v (%v) in %d requests, and one of them took %d", got, err, len(a.ranges)-alone, alone)
	}
	if len(raw) != 2 || raw[0].URL.String() != "https://www.ebi.ac.uk/ena/portal/api/search" || string(raw[0].Body) != "run_accession\n" {
		t.Fatalf("kept %d answers, the first %+v, for a request to the ENA and one block", len(raw), raw[0])
	}
	kept := raw[1]
	if kept.Source != "ena" || kept.URL.String() != "https://ftp.ncbi.nlm.nih.gov/sra/reports/Metadata/SRA_Run_Members.tab" || kept.StatusCode != 206 || kept.ContentType != "" || !kept.FetchedAt.Equal(listed.Add(time.Hour)) {
		t.Errorf("the answer kept is %+v", kept)
	}
	for _, run := range near {
		if !bytes.Contains(kept.Body, []byte(run+"\t-\t-\t-\t-\t-\t-\t"+out[run]+"\t-\n")) {
			t.Errorf("the answer kept does not hold the row of %s", run)
		}
	}
}

func TestWithdrawnLooksForRunsAlone(t *testing.T) {
	a := newArchives(t, enafake.RunMembers(outOfThePublic(10), nil))
	got, raw, err := a.source.Withdrawn(context.Background(), []string{"PRJEB1", "SRP900000", "SAMEA1", "SRR", "", "SRR1 "})
	if err != nil || len(got) != 0 || len(raw) != 0 || len(a.ranges) != 0 {
		t.Errorf("gave %v, %d answers (%v) in %d requests", got, len(raw), err, len(a.ranges))
	}
}

func TestARunTheENAStillListsIsNotWithdrawnWhateverTheNCBISays(t *testing.T) {
	out := outOfThePublic(450)
	a := newArchives(t, enafake.RunMembers(out, nil))
	want := maps.Clone(out)
	for i, run := range slices.Sorted(maps.Keys(out)) {
		if i%7 == 0 {
			a.AddRun("PRJEB1", run, "SINGLE")
			delete(want, run)
		}
	}
	got, raw, err := a.source.Withdrawn(context.Background(), slices.Repeat(slices.Collect(maps.Keys(out)), 2))
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("gave %d runs (%v), want %d", len(got), err, len(want))
	}
	if len(raw) != 6 {
		t.Errorf("kept %d answers, want 5 requests to the ENA for 450 runs and one block", len(raw))
	}
}

func TestWithdrawnFailsWhenTheENADoesNotAnswer(t *testing.T) {
	for name, f := range map[string]*fakeTransport{
		"an error":        {err: errors.New("connection refused")},
		"an html page":    respond(200, "text/html", []byte("<html></html>")),
		"nothing":         respond(200, "text/plain", nil),
		"another table":   respond(200, "text/plain", []byte("study_accession\nPRJEB1\n")),
		"a refused query": respond(400, "text/plain", []byte("Invalid accession")),
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := newSource(f).Withdrawn(context.Background(), []string{"SRR1"})
			if sourceErrorKind(t, err); len(got) != 0 || len(f.requests) != 1 {
				t.Errorf("gave %v (%v) after %d requests", got, err, len(f.requests))
			}
		})
	}
}

func TestARunOfTheDDBJIsWithdrawnOnlyWhenTheDDBJNoLongerHasIt(t *testing.T) {
	a := newArchives(t, enafake.RunMembers(map[string]string{"DRR000235": "suppressed", "DRR016182": "suppressed", "SRR3544617": "suppressed"}, nil))
	a.AnswerAtDDBJ("DRR016182", http.StatusOK)
	a.AnswerAtDDBJ("SRR3544617", http.StatusOK)
	got, _, err := a.source.Withdrawn(context.Background(), []string{"SRR3544617", "DRR016182", "DRR000235"})
	if want := map[string]string{"DRR000235": "suppressed", "SRR3544617": "suppressed"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("gave %v (%v), want %v", got, err, want)
	}

	a.AnswerAtDDBJ("DRR016182", http.StatusInternalServerError)
	got, _, err = a.source.Withdrawn(context.Background(), []string{"DRR016182", "DRR000235"})
	if want := map[string]string{"DRR000235": "suppressed"}; sourceErrorKind(t, err) != model.SourceUnavailable || !maps.Equal(got, want) {
		t.Errorf("with the DDBJ down gave %v (%v), want %v and an error", got, err, want)
	}
}

func TestARunTheNCBICallsLiveIsNotWithdrawn(t *testing.T) {
	a := newArchives(t, enafake.RunMembers(map[string]string{"SRR1": "live", "SRR2": "suppressed"}, nil))
	got, _, err := a.source.Withdrawn(context.Background(), []string{"SRR1", "SRR2"})
	if want := map[string]string{"SRR2": "suppressed"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("gave %v (%v), want %v", got, err, want)
	}
}

func TestWithdrawnRefusesAListInAnotherForm(t *testing.T) {
	out := outOfThePublic(9000)
	sorted := slices.Sorted(maps.Keys(out))
	good := string(enafake.RunMembers(out, inThePublic(6000)))
	header, rows, _ := strings.Cut(good, "\n")
	lines := strings.SplitAfter(rows, "\n")
	swapped := slices.Clone(lines)
	swapped[4500], swapped[4501] = swapped[4501], swapped[4500]
	halves := slices.Concat(lines[4500:9000], lines[:4500], lines[9000:])
	moved := slices.Concat(lines[:2000], lines[5000:7000], lines[2000:5000], lines[7000:9000])
	for name, c := range map[string]struct {
		list string
		run  string
		kind model.SourceErrorKind
	}{
		"another column":                {strings.Replace(good, "Status", "State", 1), sorted[0], model.SourceMissingColumn},
		"fewer columns":                 {strings.Replace(good, "\tStatus\tBioSample", "", 1), sorted[0], model.SourceMissingColumn},
		"a page in place of the list":   {"<html>\n<body>busy</body>\n</html>\n", sorted[0], model.SourceMissingColumn},
		"public runs first":             {header + "\n" + strings.Join(lines[9000:], ""), sorted[0], model.SourceNotTabular},
		"nothing but the header":        {header + "\n", sorted[0], model.SourceNotTabular},
		"two rows out of order":         {header + "\n" + strings.Join(swapped, ""), sorted[4500], model.SourceNotTabular},
		"later runs before the earlier": {header + "\n" + strings.Join(halves, ""), sorted[8999], model.SourceNotTabular},
		"later runs in the middle":      {header + "\n" + strings.Join(moved, ""), sorted[2100], model.SourceNotTabular},
		"a row without a status":        {strings.Replace(good, sorted[4500]+"\t-\t-\t-\t-\t-\t-\t"+out[sorted[4500]], sorted[4500]+"\t-\t-\t-\t-\t-\t-\t", 1), sorted[4500], model.SourceNotTabular},
		"a row longer than a request":   {header + "\n" + strings.Join(lines[:2000], "") + "SRR0\t" + strings.Repeat("x", 2<<20), sorted[1999], model.SourceNotTabular},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := newArchives(t, []byte(c.list)).source.Withdrawn(context.Background(), []string{c.run})
			if kind := sourceErrorKind(t, err); kind != c.kind || len(got) != 0 {
				t.Errorf("gave %v with %s, want %s", got, kind, c.kind)
			}
		})
	}
}

func TestWithdrawnFailsWhenTheListCannotBeSearched(t *testing.T) {
	out := outOfThePublic(9000)
	sorted := slices.Sorted(maps.Keys(out))
	list := enafake.RunMembers(out, nil)
	for name, c := range map[string]struct {
		prepare func(a *archives)
		cause   any
	}{
		"another list takes its place": {func(a *archives) {
			a.before = func(request int) {
				if request == 3 {
					a.serve(list, listed.Add(24*time.Hour))
				}
			}
		}, new(*transport.SupersededError)},
		"no ranges": {func(a *archives) {
			a.ServeRunMembers(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(len(list)))
				w.Write(list)
			})
		}, new(*transport.RangeUnsupportedError)},
		"no list": {func(a *archives) { a.ServeRunMembers(http.NotFound) }, new(*transport.NotFoundError)},
		"no length": {func(a *archives) {
			a.ServeRunMembers(func(w http.ResponseWriter, req *http.Request) {
				var start, end int
				fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/*", start, end))
				w.WriteHeader(http.StatusPartialContent)
				w.Write(list[start : end+1])
			})
		}, nil},
		"a body cut short": {func(a *archives) {
			a.ServeRunMembers(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-4095/%d", len(list)))
				w.Header().Set("Content-Length", "4096")
				w.WriteHeader(http.StatusPartialContent)
				w.Write(list[:100])
			})
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			a := newArchives(t, list)
			c.prepare(a)
			got, _, err := a.source.Withdrawn(context.Background(), []string{sorted[4000]})
			if kind := sourceErrorKind(t, err); kind != model.SourceUnavailable || len(got) != 0 {
				t.Errorf("gave %v with %s", got, kind)
			}
			if c.cause != nil && !errors.As(err, c.cause) {
				t.Errorf("the cause is lost: %v", err)
			}
			if asked := 4096 * len(a.ranges); a.read > asked {
				t.Errorf("read %d bytes, and asked for %d", a.read, asked)
			}
		})
	}
}

func TestWithdrawnWithoutTransport(t *testing.T) {
	_, _, err := ena.New().Withdrawn(context.Background(), []string{"SRR1"})
	if kind := sourceErrorKind(t, err); kind != model.SourceNoTransport {
		t.Errorf("kind = %s", kind)
	}
}
