package heavy

import (
	"flag"
	"fmt"
	"io"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/doctor"
	"github.com/colligo-go/colligo/internal/verifier"
)

const redactHelp = `usage: colligo redact-report [flags]

Writes a report of a problem that is safe to publish: the version of colligo and
of what it runs on, the class of the study and of each source, the PRAGMAs of the
database, how many files are in each status, the kind of the last failures and
what colligo doctor found. It has no name, path, address, accession, message or
key, and the study does not change. It asks nothing of any source.

Every line has a fixed name and they are always in the same order, so that the
reports of two machines can be compared with diff. Read it before you publish it.

exit codes:
  0  the report was written, whatever it says
  1  usage or configuration error: nothing was written
  2  fatal: the study database could not be read
  4  interrupted

flags:
`

func redactFrom(outside Adapters, args []string, stdout, stderr io.Writer) int {
	s := &fetchSettings{}
	cfg, code, finished := s.parseExamination("redact-report", redactHelp, args, stderr, func(*flag.FlagSet) {})
	if finished {
		return code
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	o, classes, err := outside.examination(ctx, cfg, s, nil, true)
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	if o.Study != nil {
		defer o.Study.Close()
	}
	examined, err := doctor.Examine(ctx, o)
	if err != nil {
		return stopped("redact-report", err, stderr)
	}
	hash, err := cfg.Hash()
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	report, err := doctor.Redact(ctx, o, examined, hash, classes)
	if err != nil {
		return stopped("redact-report", err, stderr)
	}
	if err := report.Write(stdout); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return verifier.ExitOK
}
