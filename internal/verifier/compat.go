package verifier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/colligo-go/colligo/internal/compat"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	StatusCompatible   = "compatible"
	StatusIncompatible = "incompatible"
	StatusReference    = "reference"

	CompatSchemaVersion = 1
)

// Coordinates is the answer of compat for one file. Comparison is with the
// reference of the report, and nil for it and for a file without coordinates,
// whose Reason says why.
type Coordinates struct {
	Name        secret.Name        `json:"path"`
	Status      string             `json:"status"`
	Format      string             `json:"format,omitempty"`
	Sequences   int                `json:"sequences"`
	Convention  string             `json:"chromosome_naming,omitempty"`
	CoordDigest string             `json:"coord_digest,omitempty"`
	HeaderOnly  bool               `json:"header_only"`
	Comparison  *compat.Comparison `json:"comparison,omitempty"`
	Reason      string             `json:"reason,omitempty"`
}

type CompatReport struct {
	Files   []*Coordinates
	Elapsed time.Duration
}

// Compat reads the coordinate system of each file, once and in order, and
// compares them with the one of the first FASTA or index, or of the first file.
// An error is only for cancellation.
func Compat(ctx context.Context, names []secret.Name, progress *Progress) (CompatReport, error) {
	start := time.Now()
	progress.Expect(names)
	report := CompatReport{}
	var systems []compat.System
	var read []*Coordinates
	for _, name := range names {
		answer := &Coordinates{Name: name}
		report.Files = append(report.Files, answer)
		system, err := coordinatesOf(ctx, name, progress)
		var invalid *compat.InvalidError
		switch {
		case ctx.Err() != nil:
			return CompatReport{}, ctx.Err()
		case errors.As(err, &invalid):
			answer.Status, answer.Reason = StatusInvalid, err.Error()
			continue
		case err != nil:
			answer.Status, answer.Reason = StatusUnreadable, err.Error()
			continue
		}
		answer.Format, answer.Sequences, answer.HeaderOnly = system.Format, len(system.Sequences), system.HeaderOnly
		answer.Convention, answer.CoordDigest = system.Convention(), system.Digest()
		systems, read = append(systems, system), append(read, answer)
	}
	reference := compat.Reference(systems)
	for i, answer := range read {
		if i == reference {
			answer.Status = StatusReference
			continue
		}
		found := compat.Compare(systems[reference], systems[i])
		answer.Comparison, answer.Status = &found, StatusIncompatible
		if found.Compatible {
			answer.Status = StatusCompatible
		}
	}
	report.Elapsed = time.Since(start)
	return report, nil
}

func coordinatesOf(ctx context.Context, name secret.Name, progress *Progress) (compat.System, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return compat.System{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return compat.System{}, statFailure(err)
	}
	system, err := compat.Read(untilCancelled{ctx, countingSource{readSource: f, progress: progress}}, tableOf(name))
	observed, changeErr := observedChange(name, f, stateOf(info))
	switch {
	case changeErr != nil:
		return compat.System{}, changeErr
	case observed != "":
		return compat.System{}, fmt.Errorf("%w; run compat again", &changedError{observed})
	}
	return system, err
}

func tableOf(name secret.Name) string {
	switch {
	case fsaccess.HasSuffix(name.Raw, ".fai"):
		return compat.FormatIndex
	case fsaccess.HasSuffix(name.Raw, ".bed"), fsaccess.HasSuffix(name.Raw, ".bed.gz"), fsaccess.HasSuffix(name.Raw, ".bed.bgz"):
		return compat.FormatBED
	}
	return ""
}

type untilCancelled struct {
	ctx context.Context
	io.Reader
}

func (r untilCancelled) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// Reference is the file that the others were compared with, or nil when none
// has coordinates.
func (r CompatReport) Reference() *Coordinates {
	for _, f := range r.Files {
		if f.Status == StatusReference {
			return f
		}
	}
	return nil
}

// ExitCode is 2 when a file could not be read, 3 when one is not compatible or
// has no coordinates to compare, and 0 when every file fits the reference.
func (r CompatReport) ExitCode() int {
	code := ExitOK
	if len(r.Files) < 2 {
		code = ExitIncomplete
	}
	for _, f := range r.Files {
		switch f.Status {
		case StatusUnreadable:
			return ExitFatal
		case StatusInvalid, StatusIncompatible:
			code = ExitIncomplete
		}
	}
	return code
}
