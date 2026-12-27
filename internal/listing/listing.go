// Package listing reads the small text file in which a source publishes the
// checksum of each file of a folder.
package listing

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"
	"time"

	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

// List is one such file. The last group of Line is the name of a file, and the
// ones before it are its checksum. Code begins the code of each issue.
type List struct {
	Source    string
	Accession string
	Name      secret.Name
	Code      string
	Line      *regexp.Regexp
	Limit     int64
}

// Fetch asks for the list at endpoint as a file, from its first byte, because the
// servers send it without a media type. The answer comes with an error too, when
// there was one.
func (l List) Fetch(ctx context.Context, net transport.Transport, endpoint secret.Endpoint, now time.Time) (*model.RawResponse, error) {
	resp, err := net.Get(ctx, endpoint, &transport.ByteRange{End: -1})
	if err != nil {
		var missing *transport.NotFoundError
		if errors.As(err, &missing) {
			return nil, &model.NotFoundError{Source: l.Source, Accession: l.Accession}
		}
		return nil, l.refused(model.SourceUnavailable, "the transport failed", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, l.Limit+1))
	if err != nil {
		return nil, l.refused(model.SourceUnavailable, "the body could not be read", err)
	}
	if int64(len(body)) > l.Limit {
		return nil, l.refused(model.SourceTooLarge, fmt.Sprintf("the body exceeds %d bytes", l.Limit), nil)
	}
	raw := &model.RawResponse{Source: l.Source, URL: endpoint, StatusCode: resp.Status, ContentType: resp.ContentType, FetchedAt: now.UTC(), Body: body}
	whole := resp.Status == 200 || resp.Status == 206 && resp.Start == 0 && (resp.Total < 0 || resp.Total == int64(len(body)))
	switch {
	case !whole:
		return raw, l.refused(model.SourceUnexpectedStatus, fmt.Sprintf("the status is %d from byte %d", resp.Status, resp.Start), nil)
	case strings.Contains(strings.ToLower(resp.ContentType), "html") || bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")):
		return raw, l.refused(model.SourceNotTabular, fmt.Sprintf("the body is html, expected %s", l.Name), nil)
	}
	return raw, nil
}

func (l List) refused(kind model.SourceErrorKind, detail string, cause error) error {
	return &model.SourceError{Source: l.Source, Kind: kind, Detail: detail, Err: cause}
}

// Read returns the checksum that body gives to each file, its parts with a space
// between them, and an issue for each line that cannot be used.
func (l List) Read(body []byte) (map[string]string, []model.ValidationIssue) {
	sums, disputed := map[string]string{}, map[string]bool{}
	var issues []model.ValidationIssue
	refuse := func(defect, message string) {
		issues = append(issues, model.ValidationIssue{Severity: model.Blocking, Code: l.Code + "_" + defect, Subject: l.Name.String(), Message: message})
	}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	line := 0
	for scanner.Scan() {
		line++
		text := scanner.Text()
		if strings.TrimSpace(text) == "" {
			continue
		}
		m := l.Line.FindStringSubmatch(text)
		if m == nil {
			refuse("line_malformed", fmt.Sprintf("line %d is not a checksum and the name of a file", line))
			continue
		}
		name, sum := m[len(m)-1], strings.Join(m[1:len(m)-1], " ")
		switch {
		case strings.ContainsAny(name, "/\\") || name == "." || name == "..":
			refuse("name_unsafe", fmt.Sprintf("line %d names a file outside the folder", line))
		case sums[name] != "" && sums[name] != sum:
			refuse("name_repeated", fmt.Sprintf("line %d lists %s again with another checksum", line, name))
			disputed[name] = true
		default:
			sums[name] = sum
		}
	}
	if err := scanner.Err(); err != nil {
		refuse("line_malformed", fmt.Sprintf("line %d: %v", line+1, err))
	}
	maps.DeleteFunc(sums, func(listed, _ string) bool { return disputed[listed] })
	return sums, issues
}
