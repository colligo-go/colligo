// Package gencode is the adapter of the GENCODE releases: the metadata is the
// official MD5SUMS of the release, and the files are the assets asked for,
// DefaultAssets when none is.
package gencode

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const (
	sourceID           = "gencode"
	defaultBase        = "https://ftp.ebi.ac.uk/pub/databases/gencode"
	defaultMaxResponse = 64 << 10
	checksumFile       = "MD5SUMS"
)

// Asset kinds are the values of reference_assets.asset_kind that GENCODE
// serves.
const (
	KindGTF         = "gtf"
	KindFASTA       = "fasta"
	KindTranscripts = "transcripts"
)

// DefaultAssets are the files a release declares when no asset is asked
// for: the comprehensive annotation and the genome of the primary assembly.
var DefaultAssets = []string{KindGTF, KindFASTA}

var (
	releasePattern  = regexp.MustCompile(`^(?i)(?:gencode)?\s*[:_-]?\s*v?(M?)([1-9][0-9]{0,2})$`)
	md5Line         = regexp.MustCompile(`^([0-9a-f]{32}) [ *]?(\S+)$`)
	genomePattern   = regexp.MustCompile(`^(GRC[hm][0-9]+)\.primary_assembly\.genome\.fa\.gz$`)
	patchedGenome   = regexp.MustCompile(`^((?:GRC[hm]|NCBIM)[0-9]+)(?:\.p[0-9]+)?\.genome\.fa\.gz$`)
	annotationName  = "gencode.v%s.annotation.gtf.gz"
	transcriptsName = "gencode.v%s.transcripts.fa.gz"
)

// Release is a GENCODE release: 44 for the human, M33 for the mouse.
type Release struct {
	Number string
	Mouse  bool
}

// Label is the release as GENCODE writes it in its GTF headers and as
// [reference] release takes it: "GENCODE 44", "GENCODE M33".
func (r Release) Label() string { return "GENCODE " + r.Number }

func (r Release) Organism() string {
	if r.Mouse {
		return "mouse"
	}
	return "human"
}

func (r Release) directory() string {
	if r.Mouse {
		return "Gencode_mouse/release_" + r.Number
	}
	return "Gencode_human/release_" + r.Number
}

// ParseRelease reads a release written as "GENCODE 44", "gencode:44", "44",
// "v44" or "M33".
func ParseRelease(text string) (Release, bool) {
	m := releasePattern.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return Release{}, false
	}
	mouse := m[1] != ""
	number := m[2]
	if mouse {
		number = "M" + number
	}
	return Release{Number: number, Mouse: mouse}, true
}

// Asset is what a GENCODE file is: its kind, the assembly and the release.
type Asset struct {
	Kind     string
	Assembly string
	Release  Release
}

type Source struct {
	transport   transport.Transport
	base        secret.Endpoint
	maxResponse int64
	now         func() time.Time
	assets      []string
}

type Option func(*Source)

func WithTransport(t transport.Transport) Option {
	return func(s *Source) { s.transport = t }
}

func WithBaseURL(base secret.Endpoint) Option {
	return func(s *Source) { s.base = base }
}

func WithMaxResponseBytes(n int64) Option {
	return func(s *Source) { s.maxResponse = n }
}

func WithClock(now func() time.Time) Option {
	return func(s *Source) { s.now = now }
}

// WithAssets chooses the files a release declares, among KindGTF, KindFASTA
// and KindTranscripts.
func WithAssets(kinds ...string) Option {
	return func(s *Source) { s.assets = append([]string(nil), kinds...) }
}

// New returns an adapter that does nothing until WithTransport is given.
func New(opts ...Option) *Source {
	base, err := secret.NewEndpoint(defaultBase)
	if err != nil {
		panic(err)
	}
	s := &Source{base: base, maxResponse: defaultMaxResponse, now: time.Now, assets: DefaultAssets}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ source.Source = (*Source)(nil)

func (s *Source) ID() string { return sourceID }

func (s *Source) Hosts() []string { return []string{"ebi.ac.uk", s.base.Host()} }

func (s Source) String() string   { return "source " + sourceID }
func (s Source) GoString() string { return s.String() }

// Fetch reads the MD5SUMS of the release and declares one sample, the release,
// with its files. GENCODE publishes no size: it is the one the server
// announces.
func (s *Source) Fetch(ctx context.Context, accession string) (source.Fetched, error) {
	fetched := source.Fetched{Experiment: model.Experiment{ID: accession, Source: sourceID}}
	release, ok := ParseRelease(accession)
	if !ok {
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceInvalidAccession, Detail: "the accession is not a GENCODE release such as \"GENCODE 44\" or \"M33\""}
	}
	fetched.Experiment.ID = release.Label()
	for _, kind := range s.assets {
		if kind != KindGTF && kind != KindFASTA && kind != KindTranscripts {
			return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceInvalidAccession, Detail: fmt.Sprintf("asset %q is none of gtf, fasta, transcripts", kind)}
		}
	}
	if s.transport == nil {
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceNoTransport, Detail: "the adapter was built without a transport"}
	}
	dir := s.base.Join(nil, release.directory())
	raw, err := s.get(ctx, dir.Join(nil, checksumFile), release)
	if raw != nil {
		fetched.Raw = append(fetched.Raw, *raw)
	}
	if err != nil {
		return fetched, err
	}
	sums, issues := parseSums(raw.Body)
	fetched.Issues = issues
	if len(sums) == 0 {
		if len(issues) == 0 {
			return fetched, &model.NotFoundError{Source: sourceID, Accession: accession}
		}
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceNoUsableRuns, Detail: fmt.Sprintf("every line of MD5SUMS has a defect (%d issues)", len(issues))}
	}
	sample := model.Sample{ID: release.Label(), ExperimentID: release.Label(), Accession: release.Label(), Layout: "REFERENCE", SourceStatus: "public"}
	for _, kind := range s.assets {
		file, ok := fileFor(kind, release, sums)
		if !ok {
			detail := fmt.Sprintf("MD5SUMS of %s lists no %s file", release.Label(), kind)
			if kind == KindFASTA {
				detail = fmt.Sprintf("MD5SUMS of %s lists no genome of the primary assembly, which GENCODE publishes since releases 22 and M5; ask for the gtf alone", release.Label())
			}
			return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceNoUsableRuns, Detail: detail}
		}
		url := dir.Join(nil, file)
		sample.Artifacts = append(sample.Artifacts, model.Artifact{
			URL:          url,
			Name:         secret.NewName(file),
			MD5:          sums[file],
			Format:       formatOf(kind),
			SourceStatus: "public",
		})
	}
	if AssemblyOf(fetched) == "" {
		return fetched, &model.SourceError{Source: sourceID, Kind: model.SourceNoUsableRuns, Detail: fmt.Sprintf("MD5SUMS of %s names no genome, so nothing says of which assembly its files are", release.Label())}
	}
	fetched.Samples = []model.Sample{sample}
	return fetched, nil
}

func (s *Source) Resolve(ctx context.Context, sample model.Sample) ([]model.Artifact, error) {
	fetched, err := s.Fetch(ctx, sample.Accession)
	if err != nil {
		return nil, err
	}
	for _, candidate := range fetched.Samples {
		if candidate.Accession == fetched.Experiment.ID {
			return candidate.Artifacts, nil
		}
	}
	return nil, &model.NotFoundError{Source: sourceID, Accession: sample.Accession}
}

// AssetOf tells what a GENCODE file is from its name. The assembly of a genome
// is in the name; that of an annotation or of the transcripts is the one of
// the genome in the same MD5SUMS, which the caller passes.
func AssetOf(file string, release Release, assembly string) (Asset, bool) {
	if m := genomePattern.FindStringSubmatch(file); m != nil {
		return Asset{Kind: KindFASTA, Assembly: m[1], Release: release}, true
	}
	switch file {
	case fmt.Sprintf(annotationName, release.Number):
		return Asset{Kind: KindGTF, Assembly: assembly, Release: release}, assembly != ""
	case fmt.Sprintf(transcriptsName, release.Number):
		return Asset{Kind: KindTranscripts, Assembly: assembly, Release: release}, assembly != ""
	}
	return Asset{}, false
}

// AssemblyOf returns the assembly of a release, which is in the name of its
// genome: from the declared files, or, when the genome was not asked for, from
// the MD5SUMS that Fetch read. The oldest releases list only one with patches.
func AssemblyOf(fetched source.Fetched) string {
	var names []string
	for _, s := range fetched.Samples {
		for _, a := range s.Artifacts {
			names = append(names, a.Name.String())
		}
	}
	for _, raw := range fetched.Raw {
		sums, _ := parseSums(raw.Body)
		listed := make([]string, 0, len(sums))
		for name := range sums {
			listed = append(listed, name)
		}
		sort.Strings(listed)
		names = append(names, listed...)
	}
	for _, pattern := range []*regexp.Regexp{genomePattern, patchedGenome} {
		for _, name := range names {
			if m := pattern.FindStringSubmatch(name); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

func formatOf(kind string) string {
	if kind == KindGTF {
		return "gtf"
	}
	return "fasta"
}

func fileFor(kind string, release Release, sums map[string]string) (string, bool) {
	var want string
	switch kind {
	case KindGTF:
		want = fmt.Sprintf(annotationName, release.Number)
	case KindTranscripts:
		want = fmt.Sprintf(transcriptsName, release.Number)
	case KindFASTA:
		for file := range sums {
			if genomePattern.MatchString(file) {
				return file, true
			}
		}
		return "", false
	}
	_, ok := sums[want]
	return want, ok
}

func parseSums(body []byte) (map[string]string, []model.ValidationIssue) {
	sums := map[string]string{}
	var issues []model.ValidationIssue
	scanner := bufio.NewScanner(bytes.NewReader(body))
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(text) == "" {
			continue
		}
		m := md5Line.FindStringSubmatch(text)
		switch {
		case m == nil:
			issues = append(issues, issue("md5sums_line_malformed", fmt.Sprintf("line %d is not an MD5 and a file name", line)))
		case strings.ContainsAny(m[2], "/\\") || m[2] == "." || m[2] == "..":
			issues = append(issues, issue("md5sums_name_unsafe", fmt.Sprintf("line %d names a file outside the release", line)))
		case sums[m[2]] != "" && sums[m[2]] != m[1]:
			issues = append(issues, issue("md5sums_name_repeated", fmt.Sprintf("line %d lists %s again with another MD5", line, m[2])))
			delete(sums, m[2])
		default:
			sums[m[2]] = m[1]
		}
	}
	if err := scanner.Err(); err != nil {
		issues = append(issues, issue("md5sums_line_malformed", fmt.Sprintf("line %d: %v", line+1, err)))
	}
	return sums, issues
}

func (s *Source) get(ctx context.Context, endpoint secret.Endpoint, release Release) (*model.RawResponse, error) {
	resp, err := s.transport.Get(ctx, endpoint, &transport.ByteRange{End: -1})
	if err != nil {
		var missing *transport.NotFoundError
		if errors.As(err, &missing) {
			return nil, &model.NotFoundError{Source: sourceID, Accession: release.Label()}
		}
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the transport failed", Err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, s.maxResponse+1))
	if err != nil {
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the body could not be read", Err: err}
	}
	if int64(len(body)) > s.maxResponse {
		return nil, &model.SourceError{Source: sourceID, Kind: model.SourceTooLarge, Detail: fmt.Sprintf("the body exceeds %d bytes", s.maxResponse)}
	}
	raw := &model.RawResponse{
		Source:      sourceID,
		URL:         endpoint,
		StatusCode:  resp.Status,
		ContentType: resp.ContentType,
		FetchedAt:   s.now().UTC(),
		Body:        body,
	}
	whole := resp.Status == 200 || resp.Status == 206 && resp.Start == 0 && (resp.Total < 0 || resp.Total == int64(len(body)))
	if !whole {
		return raw, &model.SourceError{Source: sourceID, Kind: model.SourceUnexpectedStatus, Detail: fmt.Sprintf("the status is %d from byte %d", resp.Status, resp.Start)}
	}
	trimmed := bytes.TrimSpace(body)
	if strings.Contains(strings.ToLower(resp.ContentType), "html") || bytes.HasPrefix(trimmed, []byte("<")) {
		return raw, &model.SourceError{Source: sourceID, Kind: model.SourceNotTabular, Detail: "the body is html, expected MD5SUMS"}
	}
	return raw, nil
}

func issue(code, message string) model.ValidationIssue {
	return model.ValidationIssue{Severity: model.Blocking, Code: code, Subject: checksumFile, Message: message}
}
