package ena

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const (
	runListURL = "https://ftp.ncbi.nlm.nih.gov/sra/reports/Metadata/SRA_Run_Members.tab"

	probeBytes = 4 << 10
	blockBytes = 64 << 10

	runColumn        = 0
	experimentColumn = 2
	statusColumn     = 7
)

var runListColumns = []string{"Run", "Member_Name", "Experiment", "Sample", "Study", "Spots", "Bases", "Status"}

type runList struct {
	source    *Source
	endpoint  secret.Endpoint
	validator string
	size      int64
	start     int64
	first     string
}

type runBlock struct {
	raw  model.RawResponse
	rows []runRow
}

type runRow struct {
	run    string
	word   string
	public bool
}

func (b runBlock) covers(run string) bool {
	return len(b.rows) > 0 && b.rows[0].run <= run && run <= b.rows[len(b.rows)-1].run
}

func (b runBlock) word(run string) (string, bool) {
	i, found := slices.BinarySearchFunc(b.rows, run, func(r runRow, run string) int { return strings.Compare(r.run, run) })
	if !found {
		return "", false
	}
	return b.rows[i].word, true
}

func (l *runList) around(ctx context.Context, run string) (runBlock, error) {
	if l.start == 0 {
		if err := l.open(ctx); err != nil {
			return runBlock{}, err
		}
	}
	low, high := l.start, l.size
	lowest, highest := l.first, ""
	for high-low > blockBytes {
		middle := low + (high-low)/2
		row, start, err := l.rowAfter(ctx, middle)
		switch {
		case err != nil:
			return runBlock{}, err
		case row.public:
			high = middle
		case row.run < lowest || highest != "" && row.run > highest:
			return runBlock{}, anotherForm()
		case row.run <= run:
			low, lowest = start, row.run
		default:
			high, highest = middle, row.run
		}
	}
	raw, err := l.read(ctx, low, high+probeBytes-low)
	if err != nil {
		return runBlock{}, err
	}
	return blockOf(raw)
}

func (l *runList) open(ctx context.Context) error {
	raw, err := l.read(ctx, 0, probeBytes)
	if err != nil {
		return err
	}
	header, rest, _ := strings.Cut(string(raw.Body), "\n")
	columns := strings.Split(header, "\t")
	if len(columns) < len(runListColumns) || !slices.Equal(columns[:len(runListColumns)], runListColumns) {
		return &model.SourceError{Source: sourceID, Kind: model.SourceMissingColumn, Detail: "the list of runs of the NCBI does not have the columns it had"}
	}
	line, _, _ := strings.Cut(rest, "\n")
	row, ok := rowOf(line)
	if !ok || row.public {
		return anotherForm()
	}
	l.start, l.first = int64(len(header))+1, row.run
	return nil
}

func (l *runList) rowAfter(ctx context.Context, offset int64) (runRow, int64, error) {
	raw, err := l.read(ctx, offset, probeBytes)
	if err != nil {
		return runRow{}, 0, err
	}
	partial, rest, _ := strings.Cut(string(raw.Body), "\n")
	line, _, _ := strings.Cut(rest, "\n")
	row, ok := rowOf(line)
	if !ok {
		return runRow{}, 0, anotherForm()
	}
	return row, offset + int64(len(partial)) + 1, nil
}

func (l *runList) read(ctx context.Context, start, length int64) (model.RawResponse, error) {
	resp, err := l.source.transport.Get(ctx, l.endpoint, &transport.ByteRange{Start: start, End: start + length - 1, IfRange: l.validator})
	if err != nil {
		return model.RawResponse{}, listUnread(err)
	}
	defer resp.Body.Close()
	if resp.Total < 0 {
		return model.RawResponse{}, listUnread(errors.New("the server does not say how long it is"))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, length))
	if err != nil {
		return model.RawResponse{}, listUnread(err)
	}
	if l.size == 0 {
		l.size, l.validator = resp.Total, resp.Validator
	}
	return model.RawResponse{
		Source:      sourceID,
		URL:         l.endpoint,
		StatusCode:  resp.Status,
		ContentType: resp.ContentType,
		FetchedAt:   l.source.now().UTC(),
		Body:        body,
	}, nil
}

func blockOf(raw model.RawResponse) (runBlock, error) {
	block := runBlock{raw: raw}
	lines := strings.Split(string(raw.Body), "\n")
	previous := ""
	for _, line := range lines[:len(lines)-1] {
		row, ok := rowOf(line)
		if ok && row.public {
			break
		}
		if !ok || row.run < previous {
			return runBlock{}, anotherForm()
		}
		block.rows, previous = append(block.rows, row), row.run
	}
	return block, nil
}

func rowOf(line string) (runRow, bool) {
	cells := strings.Split(line, "\t")
	if len(cells) < len(runListColumns) || !runPattern.MatchString(cells[runColumn]) || cells[statusColumn] == "" {
		return runRow{}, false
	}
	return runRow{run: cells[runColumn], word: cells[statusColumn], public: cells[experimentColumn] != "-"}, true
}

func anotherForm() error {
	return &model.SourceError{Source: sourceID, Kind: model.SourceNotTabular, Detail: "the list of runs of the NCBI is not in the form or the order it had, so no run can be looked for in it"}
}

func listUnread(err error) error {
	return &model.SourceError{Source: sourceID, Kind: model.SourceUnavailable, Detail: "the list of runs of the NCBI could not be read", Err: err}
}
