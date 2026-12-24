package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/lockfile"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

type lockSettings struct {
	presentation
	jsonOut    bool
	permissive bool
	recursive  bool
	jobs       int
	filesFrom  string
	out        string
	root       string
}

func givesStudy(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		return strings.HasPrefix(arg, "-") && (name == "config" || name == "db")
	})
}

func runLock(args []string, stdout, stderr io.Writer, table identity.Table) int {
	fs := flag.NewFlagSet("lock", flag.ContinueOnError)
	s := &lockSettings{}
	s.presentation.bind(fs)
	fs.BoolVar(&s.jsonOut, "json", false, "write the report of the check as JSON")
	fs.BoolVar(&s.permissive, "permissive", false, "pin the files that are valid and leave the others out, and exit 0 on blocking failures")
	fs.BoolVar(&s.recursive, "recursive", false, "descend into subdirectories")
	fs.IntVar(&s.jobs, "jobs", 2, "files read at the same time")
	fs.StringVar(&s.filesFrom, "files-from", "", "read the paths to pin from this file, one per line; - reads them from standard input")
	fs.StringVar(&s.out, "out", lockfile.FileName, "the lock to write, in place of the one there")
	fs.StringVar(&s.root, "root", "", "folder the names in the lock are relative to, when it is not the folder of the lock")
	fs.String("config", "", "take the files of the study of this colligo.toml, without reading them again")
	fs.String("db", "", "take the files of the study in this database, without reading them again")
	paths, code, finished := parseCommand(fs, "lock", args, stderr)
	if finished {
		return code
	}
	if err := s.presentation.validate(); err != nil {
		fmt.Fprintf(stderr, "colligo lock: %v\n", err)
		return verifier.ExitUsage
	}
	return s.run(paths, stdout, stderr, table)
}

func (s *lockSettings) run(paths []string, stdout, stderr io.Writer, table identity.Table) int {
	ctx, stop := doors.Interruptible()
	defer stop()
	refuse := func(err error) int {
		var usage *request.UsageError
		var misplaced *lockfile.PlaceError
		if !errors.As(err, &usage) && !errors.As(err, &misplaced) {
			return failed(err, stderr)
		}
		fmt.Fprintf(stderr, "colligo lock: %v\n", err)
		return verifier.ExitUsage
	}
	names, err := request.NamesFromArguments(paths)
	if err != nil {
		return refuse(err)
	}
	in := request.Inputs{Paths: names, Recursive: s.recursive}
	if err := addList(&in, s.filesFrom, os.Stdin); err != nil {
		return refuse(err)
	}
	if len(paths) == 0 && s.filesFrom == "" {
		return refuse(&request.UsageError{Message: "give the files to pin, or --config with the study that holds them"})
	}
	req, err := request.Resolve(ctx, in)
	if err != nil {
		return refuse(err)
	}
	out := secret.NewName(s.out)
	req.Files = slices.DeleteFunc(req.Files, func(f request.File) bool {
		return fsaccess.KeyOf(f.Name.Raw) == fsaccess.KeyOf(out.Raw)
	})
	place, err := lockfile.PlaceFor(out, secret.NewName(s.root))
	if err != nil {
		return refuse(err)
	}
	pinned, err := lockfile.Names(place.Root, req.Names())
	if err != nil {
		return refuse(err)
	}
	if err := errors.Join(checksum.Verify(), identity.Verify()); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was pinned\n", err)
		return verifier.ExitFatal
	}
	counter, finish := s.presentation.startProgress(stderr)
	defer finish()
	report, err := verifier.Check(ctx, req, nil, verifier.Options{Identity: &table, Unread: true, Jobs: s.jobs, Progress: counter})
	finish()
	if err != nil {
		return failed(err, stderr)
	}
	return s.emit(report, report.LockEntries(pinned), place, stdout, stderr)
}

func (s *lockSettings) emit(report verifier.Report, entries []lockfile.Entry, place lockfile.Place, stdout, stderr io.Writer) int {
	code := report.ExitCode(s.permissive)
	var err error
	if s.jsonOut {
		err = jsonout.Check(stdout, report, code)
	} else {
		err = text.Check(stdout, report, s.presentation.options(stdout, code, s.permissive))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	if len(entries) == 0 || code != verifier.ExitOK && !s.permissive {
		fmt.Fprintf(stderr, "colligo lock: %s was not written: a lock pins only files that pass, and --permissive pins those and leaves the others out\n", place.Lock)
		return code
	}
	changes, err := lockfile.Replace(place.Lock, entries)
	if err != nil {
		fmt.Fprintf(stderr, "colligo lock: %v\n", err)
		return verifier.ExitFatal
	}
	if s.quiet {
		return code
	}
	said := stdout
	if s.jsonOut {
		said = stderr
	}
	fmt.Fprintf(said, "\n%s\n", doors.LockWritten(place.Lock, len(entries), changes))
	return code
}
