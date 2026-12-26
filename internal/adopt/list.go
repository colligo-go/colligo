package adopt

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/csvtable"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/md5sum"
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

// TakeMD5 gives each of files the MD5 that the list of a download has for it.
// The ones that the list does not name, or that came with another MD5, are the
// problems of a RefusedError: none is adopted without the comparison asked for.
func TakeMD5(files []File, list secret.Name) error {
	entries, err := md5sum.Read(list, list.Dir())
	if err != nil {
		return fmt.Errorf("list %s: %w", list, err)
	}
	listed := map[fsaccess.Key]string{}
	for _, e := range entries {
		listed[fsaccess.KeyOf(e.Name.Raw)] = e.MD5
	}
	var problems []Problem
	for i := range files {
		f := &files[i]
		sum, named := listed[fsaccess.KeyOf(f.Name.Raw)]
		switch {
		case !named:
			problems = append(problems, Problem{Line: f.Line, Name: f.Name, Reason: "the list of MD5 does not name it; it names files from its own folder"})
		case f.MD5 != "" && !strings.EqualFold(f.MD5, sum):
			problems = append(problems, Problem{Line: f.Line, Name: f.Name, Reason: "the list of MD5 has another MD5 for it"})
		}
		f.MD5 = sum
	}
	if len(problems) > 0 {
		return &RefusedError{Problems: problems}
	}
	return nil
}

func parseList(r io.Reader, list secret.Name) ([]File, error) {
	table, err := csvtable.Open(r)
	if err != nil {
		return nil, err
	}
	header := table.Columns()
	for i, c := range header {
		if !slices.Contains(columns, c) {
			return nil, &csvtable.Error{Line: 1, Reason: unknownColumn(list, i, c)}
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

func unknownColumn(list secret.Name, i int, c string) string {
	if list.Restricted() {
		return fmt.Sprintf("column %d is not one of path, sample, format and md5", i+1)
	}
	return fmt.Sprintf("the column %q is not one of path, sample, format and md5", c)
}

func besideList(list secret.Name, raw string) secret.Name {
	file := secret.NewName(filepath.Clean(raw))
	if list.Restricted() {
		file = file.Restrict(list.String())
	}
	if filepath.IsAbs(raw) {
		return file
	}
	return list.Dir().Join(file)
}
