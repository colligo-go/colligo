package adopt

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/colligo-go/colligo/internal/csvtable"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	columnPath   = "path"
	columnSample = "sample"
	columnFormat = "format"
	columnMD5    = "md5"
)

var columns = []string{columnPath, columnSample, columnFormat, columnMD5}

// ReadList reads a CSV with one file for each line, under the columns path and
// sample and, when they are known, format and md5. A relative path is relative
// to the folder of the list.
func ReadList(list secret.Name) ([]File, error) {
	f, err := fsaccess.Open(list.Raw)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", list, err)
	}
	defer f.Close()
	files, err := parseList(f, list)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", list, err)
	}
	return files, nil
}

func parseList(r io.Reader, list secret.Name) ([]File, error) {
	table, err := csvtable.Open(r)
	if err != nil {
		return nil, err
	}
	header := table.Columns()
	for _, c := range header {
		if !slices.Contains(columns, c) {
			return nil, &csvtable.Error{Line: 1, Reason: fmt.Sprintf("the column %q is not one of path, sample, format and md5", c)}
		}
	}
	for _, c := range columns[:2] {
		if !slices.Contains(header, c) {
			return nil, &csvtable.Error{Line: 1, Reason: fmt.Sprintf("it needs the column %q", c)}
		}
	}
	var files []File
	for {
		row, err := table.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		raw := row.Field(columnPath)
		if raw == "" {
			return nil, &csvtable.Error{Line: row.Line, Reason: "path is empty"}
		}
		files = append(files, File{Line: row.Line, Name: besideList(list, raw), Sample: row.Field(columnSample), Format: row.Field(columnFormat), MD5: row.Field(columnMD5)})
	}
	if len(files) == 0 {
		return nil, &csvtable.Error{Line: 1, Reason: "it has a header and no file"}
	}
	return files, nil
}

func besideList(list secret.Name, raw string) secret.Name {
	if filepath.IsAbs(raw) {
		return secret.NewName(filepath.Clean(raw))
	}
	return secret.NewName(fsaccess.Resolve(list.Raw, raw))
}
