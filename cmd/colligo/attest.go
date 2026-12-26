package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/manifest"
	jsonout "github.com/colligo-go/colligo/internal/render/json"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
)

func runAttest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("attest", flag.ContinueOnError)
	var present presentation
	present.bind(fs)
	given := fs.String("manifest", "", "the manifest that says what the files must be, as colligo manifest export wrote it")
	folder := fs.String("root", "", "folder that holds the files, when it is not the folder of the manifest")
	names := fs.String("names", "", "for the manifest of a restricted study, the list of the file that each opaque id stands for, as colligo manifest export --names wrote it")
	jsonOut := fs.Bool("json", false, "write the attestation as JSON")
	jobs := fs.Int("jobs", 2, "files read at the same time")
	rest, code, finished := parseCommand(fs, "attest", args, stderr)
	if finished {
		return code
	}
	err := present.validate()
	switch {
	case err != nil:
	case len(rest) > 0:
		err = fmt.Errorf("it takes no path (%s): the manifest says which files to read, and --root where they are", secret.NewName(rest[0]))
	case *given == "":
		err = errors.New("give --manifest, the manifest that says what the files must be")
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo attest: %v\n", err)
		return verifier.ExitUsage
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was attested\n", err)
		return verifier.ExitFatal
	}
	name, root := secret.NewName(*given), secret.NewName(*folder)
	if *folder == "" {
		root = name.Dir()
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	counter, finish := present.startProgress(stderr)
	a, err := manifest.Attest(ctx, name, root, manifest.AttestOptions{Jobs: *jobs, Names: secret.NewName(*names), Progress: counter})
	finish()
	var malformed *manifest.FormatError
	var misplaced *lockfile.PlaceError
	if errors.As(err, &malformed) || errors.As(err, &misplaced) {
		fmt.Fprintf(stderr, "colligo attest: %v\n", err)
		return verifier.ExitUsage
	}
	if err != nil {
		return failed(err, stderr)
	}
	code = a.ExitCode()
	if *jsonOut {
		err = jsonout.Attest(stdout, a, name, root)
	} else {
		err = text.Attest(stdout, a, present.options(stdout, code, false))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}
