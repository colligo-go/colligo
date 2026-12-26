package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/identity"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func runCompat(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compat", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "write the answer as JSON, with every sequence that differs")
	var present presentation
	present.bind(fs)
	paths, exit, finished := parseCommand(fs, "compat", args, stderr)
	if finished {
		return exit
	}
	if err := present.validate(); err != nil {
		fmt.Fprintf(stderr, "colligo compat: %v\n", err)
		return verifier.ExitUsage
	}
	names, err := request.NamesFromArguments(paths)
	if err == nil {
		names, err = distinct(names)
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo compat: %v\n", err)
		return verifier.ExitUsage
	}
	if err := identity.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was compared\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	counter, finish := present.startProgress(stderr)
	report, err := verifier.Compat(ctx, names, counter)
	finish()
	if err != nil {
		return failed(err, stderr)
	}
	code := report.ExitCode()
	if *jsonOut {
		err = jsonout.Compat(stdout, report)
	} else {
		err = text.Compat(stdout, report, present.options(stdout, code, false))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func distinct(names []secret.Name) ([]secret.Name, error) {
	var out []secret.Name
	seen := map[fsaccess.Key]bool{}
	for _, name := range names {
		if key := fsaccess.KeyOf(name.Raw); !seen[key] {
			seen[key] = true
			out = append(out, name)
		}
	}
	if len(out) < 2 {
		return nil, errors.New("give two files or more, such as genome.fa and aligned.bam")
	}
	return out, nil
}
