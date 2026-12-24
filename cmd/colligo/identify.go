package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/identity"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/verifier"
)

func runIdentify(args []string, stdout, stderr io.Writer, table identity.Table) int {
	return runIdentifyWith(args, stdout, stderr, table, os.Stdin)
}

func runIdentifyWith(args []string, stdout, stderr io.Writer, table identity.Table, stdin io.Reader) int {
	fs := flag.NewFlagSet("identify", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "write the answer as JSON")
	filesFrom := fs.String("files-from", "", "read the paths to identify from this file, one per line; - reads them from standard input")
	var present presentation
	present.bind(fs)
	paths, exit, finished := parseCommand(fs, "identify", args, stderr)
	if finished {
		return exit
	}
	if err := present.validate(); err != nil {
		fmt.Fprintf(stderr, "colligo identify: %v\n", err)
		return verifier.ExitUsage
	}
	if len(paths) == 0 && *filesFrom == "" {
		fmt.Fprintln(stderr, "colligo identify: no path given")
		return verifier.ExitUsage
	}
	if err := identity.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was identified\n", err)
		return verifier.ExitFatal
	}

	ctx, stop := doors.Interruptible()
	defer stop()

	arguments, err := request.NamesFromArguments(paths)
	if err != nil {
		return failed(err, stderr)
	}
	in := request.Inputs{Paths: arguments}
	if err := addList(&in, *filesFrom, stdin); err != nil {
		return failed(err, stderr)
	}
	req, err := request.Resolve(ctx, in)
	if err != nil {
		var usage *request.UsageError
		if errors.As(err, &usage) {
			fmt.Fprintf(stderr, "colligo identify: %v\n", usage)
			return verifier.ExitUsage
		}
		return failed(err, stderr)
	}
	counter, finish := present.startProgress(stderr)
	report, err := verifier.Identify(ctx, req, table, verifier.WithProgress(counter))
	finish()
	if err != nil {
		return failed(err, stderr)
	}
	code := report.ExitCode()
	if *jsonOut {
		err = jsonout.Identify(stdout, report)
	} else {
		err = text.Identify(stdout, report, present.options(stdout, code, false))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}
