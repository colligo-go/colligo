package heavy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/colligo-go/colligo/cmd/colligo/internal/doors"
	"github.com/colligo-go/colligo/internal/buildinfo"
	"github.com/colligo-go/colligo/internal/config"
	"github.com/colligo-go/colligo/internal/doctor"
	"github.com/colligo-go/colligo/internal/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/printable"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/source"
	"github.com/colligo-go/colligo/transport"
)

const answerWithin = 10 * time.Second

const doctorHelp = `usage: colligo doctor [flags]

Examines where a study runs, and changes nothing in it: the hashes against known
values, the folder of the study (whether a program copies it to a cloud, who may
use it, whether a file takes its final name in one step, and the free space
against what is still to download), the database, the clock, a file of known
content, the last run that did not end, and for each source of the configuration
its key, whether its servers answer and how much is asked of them.

What it writes names no file, path, accession or study, so it can be pasted in a
public place. A source that is not one of colligo is a number there.

colligo fetch and colligo get try the folder and the free space by themselves
before they download.

exit codes:
  0  nothing stops a run; what is only worth a look is said
  1  usage or configuration error: nothing was examined
  2  fatal: the program, the disk or the database is not to be trusted
  3  blocking: a run would stop, or a source does not answer
  4  interrupted

flags:
`

func (s *fetchSettings) parseExamination(command, help string, args []string, stderr io.Writer, more func(*flag.FlagSet)) (cfg config.Config, code int, finished bool) {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	s.command = command
	fs.StringVar(&s.configFile, "config", "", "the study configuration (TOML, SPEC §14)")
	fs.StringVar(&s.db, "db", "", "the study database; overrides [study] db and COLLIGO_DB_PATH")
	fs.StringVar(&s.journalMode, "journal-mode", "", "delete to use a rollback journal on a local filesystem; wal is refused on one not known to be local")
	s.bindExposure(fs)
	more(fs)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		io.WriteString(stderr, help)
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return cfg, verifier.ExitOK, true
	case err != nil:
		fmt.Fprintf(stderr, "colligo %s: %s\nrun colligo %s -h for the flags\n", command, printable.Text(err.Error()), command)
		return cfg, verifier.ExitUsage, true
	case fs.NArg() > 0:
		fmt.Fprintf(stderr, "colligo %s: it looks at the whole study and takes no argument\n", command)
		return cfg, verifier.ExitUsage, true
	}
	if cfg, err = settle(s, fs); err != nil {
		fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
		return cfg, verifier.ExitUsage, true
	}
	return cfg, verifier.ExitOK, false
}

type client interface {
	transport.Transport
	Domain(secret.Endpoint) string
	Rate(secret.Endpoint) int
}

func (a Adapters) examination(ctx context.Context, cfg config.Config, s *fetchSettings, net transport.Transport, offline bool) (doctor.Options, []doctor.Class, error) {
	o := doctor.Options{DB: cfg.Study.DB, Restricted: cfg.Restricted(), Accepted: s.exposure(), FS: fsaccess.OS{}}
	var ours []source.Source
	var theirs []string
	for _, id := range slices.Sorted(maps.Keys(cfg.Sources)) {
		if slices.Contains(ownSources, id) {
			ours = append(ours, a.adapter(id, nil, cfg))
		} else {
			theirs = append(theirs, id)
		}
	}
	var classes []doctor.Class
	add := func(declared config.Source, adapter source.Source, examined doctor.Source) {
		examined.Key = keyOf(declared, adapter)
		o.Sources = append(o.Sources, examined)
		classes = append(classes, doctor.Class{ID: examined.ID, Classification: declared.Classification})
	}
	if len(ours) > 0 {
		net, limiter, err := doors.Network(net, ours, nil, append(networkOf(cfg), transport.WithMaxAttempts(1), transport.WithAttemptTimeout(answerWithin))...)
		if err != nil {
			return o, nil, err
		}
		for _, s := range ours {
			add(cfg.Sources[s.ID()], s, doctor.Source{ID: s.ID(), Hosts: s.Hosts(), Limit: limitOf(net, limiter, s.Hosts()[0])})
		}
		if !offline {
			o.Reach = func(ctx context.Context, host string) error { return reach(ctx, net, host) }
		}
	}
	for i, id := range theirs {
		var adapter source.Source
		if a[id] != nil {
			adapter = a[id](nil)
		}
		add(cfg.Sources[id], adapter, doctor.Source{ID: fmt.Sprintf("other_%d", i+1)})
	}
	switch there, err := o.FS.Exists(cfg.Study.DB.Raw); {
	case err != nil:
		o.OpenErr = err
	case there:
		o.Study, o.OpenErr = openStudy(ctx, cfg, s)
	}
	return o, classes, nil
}

func keyOf(declared config.Source, adapter source.Source) doctor.Credential {
	_, taken := adapter.(source.Keyed)
	key := doctor.Credential{Taken: taken, Given: declared.HasKey()}
	switch {
	case key.Given && adapter != nil && !taken:
		key.Err = errors.New("the source takes none: remove credential_file or credential_env")
	case key.Given:
		_, key.Err = declared.Key(config.Getenv)
	}
	return key
}

func reach(ctx context.Context, net transport.Transport, host string) error {
	at, err := secret.NewEndpoint("https://" + host + "/")
	if err != nil {
		return err
	}
	answer, err := net.Get(ctx, at, nil)
	if err != nil {
		return err
	}
	return answer.Body.Close()
}

func limitOf(net transport.Transport, limiter *downloader.AIMD, host string) string {
	at, err := secret.NewEndpoint("https://" + host + "/")
	c, known := net.(client)
	if err != nil || !known {
		return ""
	}
	return fmt.Sprintf("at most %d requests a second and %d connections to %s", c.Rate(at), limiter.Ceiling(c.Domain(at)), host)
}

type doctorDoc struct {
	SchemaVersion int            `json:"schema_version"`
	Colligo       programDoc     `json:"colligo"`
	Checks        []doctor.Check `json:"checks"`
	ExitCode      int            `json:"exit_code"`
}

type programDoc struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Runtime string `json:"go"`
	System  string `json:"system"`
}

func doctorFrom(outside Adapters, args []string, stdout, stderr io.Writer, net transport.Transport) int {
	s := &fetchSettings{}
	offline := false
	cfg, code, finished := s.parseExamination("doctor", doctorHelp, args, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&s.jsonOut, "json", false, "write what was found as JSON")
		fs.BoolVar(&offline, "offline", false, "ask nothing of the sources, as on a node of a cluster without network")
	})
	if finished {
		return code
	}
	ctx, stop := doors.Interruptible()
	defer stop()
	o, _, err := outside.examination(ctx, cfg, s, net, offline)
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	if o.Study != nil {
		defer o.Study.Close()
	}
	report, err := doctor.Examine(ctx, o)
	if err != nil {
		return stopped("doctor", err, stderr)
	}
	program := programDoc{Version: buildinfo.Version(), Commit: buildinfo.GitSHA(), Runtime: runtime.Version(), System: runtime.GOOS + "/" + runtime.GOARCH}
	if s.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(doctorDoc{SchemaVersion: 1, Colligo: program, Checks: report.Checks, ExitCode: report.ExitCode()})
	} else {
		_, err = io.WriteString(stdout, examinedText(report, program))
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return report.ExitCode()
}

func examinedText(r doctor.Report, p programDoc) string {
	var out strings.Builder
	fmt.Fprintf(&out, "colligo doctor: colligo %s (%s), %s, %s\n", p.Version, p.Commit, p.Runtime, p.System)
	mark := theme.NoColor()
	marks := map[doctor.State]string{doctor.OK: mark.Verified, doctor.NotChecked: mark.NotChecked, doctor.Advisory: mark.Advisory, doctor.Blocking: mark.Failed, doctor.Fatal: mark.Failed}
	for _, c := range r.Checks {
		fmt.Fprintf(&out, "  %s %-14s %s\n", marks[c.State], c.ID, c.Detail)
	}
	passed, unmade := r.Count(doctor.OK), r.Count(doctor.NotChecked)
	worth, wrong := r.Count(doctor.Advisory), r.Count(doctor.Blocking, doctor.Fatal)
	verdict := mark.Verified + " NOTHING WRONG"
	switch {
	case wrong > 0:
		verdict = fmt.Sprintf("%s %d %s", mark.Failed, wrong, plural(wrong, "PROBLEM", "PROBLEMS"))
	case worth > 0:
		verdict = mark.Advisory + " NOTHING STOPS A RUN"
	}
	said := []string{fmt.Sprintf("%d passed", passed)}
	if worth > 0 {
		said = append(said, fmt.Sprintf("%d worth a look", worth))
	}
	if unmade > 0 {
		said = append(said, fmt.Sprintf("%d not made", unmade))
	}
	fmt.Fprintf(&out, "%s  %s  exit %d\n", verdict, strings.Join(said, ", "), r.ExitCode())
	return out.String()
}

func stopped(command string, err error, stderr io.Writer) int {
	fmt.Fprintf(stderr, "colligo %s: %v\n", command, err)
	if errors.Is(err, context.Canceled) {
		return verifier.ExitInterrupted
	}
	return verifier.ExitFatal
}
