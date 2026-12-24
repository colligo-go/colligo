package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/colligo-go/colligo/acquire"
	"github.com/colligo-go/colligo/checksum"
	"github.com/colligo-go/colligo/downloader"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/manifest"
	"github.com/colligo-go/colligo/model"
	rformat "github.com/colligo-go/colligo/render/format"
	jsonout "github.com/colligo-go/colligo/render/json"
	"github.com/colligo-go/colligo/render/progress"
	"github.com/colligo-go/colligo/render/text"
	"github.com/colligo-go/colligo/render/theme"
	"github.com/colligo-go/colligo/request"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
	"github.com/colligo-go/colligo/verifier"
)

type getSettings struct {
	presentation
	jsonOut    bool
	permissive bool
	jobs       int
	dir        string
}

func runGet(args []string, stdout, stderr io.Writer, net transport.Transport) int {
	fs := flag.NewFlagSet("get", flag.ContinueOnError)
	s := &getSettings{}
	fs.BoolVar(&s.jsonOut, "json", false, "write the outcome and the report as JSON")
	s.presentation.bind(fs)
	fs.Lookup("debug").Usage = "log to standard error each metadata request, each step of each download (state, retry, safe offset) and each decision of the connection limit; never a response body"
	fs.BoolVar(&s.permissive, "permissive", false, "write samplesheet.csv and colligo.lock with only the runs whose files are all done, and exit 0 on blocking failures; the report still says the study is incomplete")
	fs.IntVar(&s.jobs, "jobs", 4, "files downloaded at the same time")
	fs.StringVar(&s.dir, "dir", ".", "directory the files, their progress, samplesheet.csv and colligo.lock go to")
	rest, code, finished := parseCommand(fs, "get", args, stderr)
	if finished {
		return code
	}
	if err := s.presentation.validate(); err != nil {
		fmt.Fprintf(stderr, "colligo get: %v\n", err)
		return verifier.ExitUsage
	}
	if len(rest) != 1 {
		fmt.Fprintln(stderr, "colligo get: give one accession, such as PRJEB12345, ena:SRR1234567 or an ENA address")
		return verifier.ExitUsage
	}
	if s.jobs < 1 {
		fmt.Fprintln(stderr, "colligo get: --jobs takes a number of files above 0")
		return verifier.ExitUsage
	}
	ref, err := accessionOf(rest[0])
	if err != nil {
		fmt.Fprintf(stderr, "colligo get: %v\n", err)
		return verifier.ExitUsage
	}
	if err := checksum.Verify(); err != nil {
		fmt.Fprintf(stderr, "colligo: %v\nthe tool or its environment is suspect; nothing was downloaded\n", err)
		return verifier.ExitFatal
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := s.presentation.logger(stderr)
	net, limiter, err := dataTransport(net, log)
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	decl, err := fetcher(net, log)(ctx, ref)
	if err != nil {
		return getSourceFailed(ref, err, stderr)
	}
	dir, err := directory(s.dir)
	if err != nil {
		fmt.Fprintf(stderr, "colligo get: %v\nnothing was downloaded\n", err)
		return verifier.ExitFatal
	}

	opts := acquire.Options{Dir: dir, Jobs: s.jobs, Permissive: s.permissive, Downloader: []downloader.Option{downloader.WithAIMD(limiter)}}
	if log != nil {
		opts.Logger = log
	}
	bar := s.startDownloadBar(stderr)
	if bar != nil {
		opts.Progress = bar.Update
	}
	res, err := acquire.Get(ctx, net, decl, opts)
	if bar != nil {
		bar.Finish()
	}
	if err != nil {
		return getFailed(err, stderr)
	}
	return emitGet(res, s, stdout, stderr)
}

func accessionOf(arg string) (request.SourceRef, error) {
	value := strings.TrimSpace(arg)
	if value == "" || strings.EqualFold(value, "ena") || strings.EqualFold(value, "ena:") {
		return request.SourceRef{}, fmt.Errorf("give the accession to download, such as PRJEB12345 or ena:SRR1234567")
	}
	if !strings.Contains(value, ":") {
		value = "ena:" + value
	}
	ref, err := request.ParseSource(value, nil)
	if err != nil {
		var usage *request.UsageError
		if errors.As(err, &usage) {
			return request.SourceRef{}, errors.New(strings.ReplaceAll(usage.Error(), "--source ", ""))
		}
		return request.SourceRef{}, err
	}
	return ref, nil
}

func directory(raw string) (secret.Name, error) {
	abs, err := fsaccess.Absolute(secret.NewName(raw).Raw)
	if err != nil {
		return secret.Name{}, err
	}
	dir := secret.NewName(abs)
	if err := fsaccess.MkdirAll(dir.Raw); err != nil {
		return secret.Name{}, fmt.Errorf("cannot create the directory %s: %w", dir, err)
	}
	return dir, nil
}

func dataTransport(net transport.Transport, log *logf.Logger) (transport.Transport, *downloader.AIMD, error) {
	var aimdOpts []downloader.AIMDOption
	if log != nil {
		aimdOpts = append(aimdOpts, downloader.WithAIMDLogger(log))
	}
	limiter, err := downloader.NewAIMD(aimdOpts...)
	if err != nil {
		return nil, nil, err
	}
	if net != nil {
		return net, limiter, nil
	}
	opts := []transport.Option{transport.WithObserver(limiter.Observe)}
	if log != nil {
		opts = append(opts, transport.WithLogger(log))
	}
	client, err := transport.New(opts...)
	if err != nil {
		return nil, nil, err
	}
	return client, limiter, nil
}

func (s *getSettings) startDownloadBar(stderr io.Writer) *progress.Bar {
	isTerminal, _ := rformat.Terminal(stderr)
	if !isTerminal || s.quiet || s.jsonOut {
		return nil
	}
	mode, _ := theme.ParseMode(s.color)
	return progress.NewWithVerb(stderr, theme.Choose(mode, true, os.Getenv("NO_COLOR") != ""), "downloading")
}

func getSourceFailed(ref request.SourceRef, err error, stderr io.Writer) int {
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "colligo: interrupted before any download; nothing was written")
		return verifier.ExitInterrupted
	}
	var bad *model.SourceError
	if errors.As(err, &bad) && bad.Kind == model.SourceInvalidAccession {
		fmt.Fprintf(stderr, "colligo get: %q is not an %s accession\n", ref.Accession, ref.ID)
		return verifier.ExitUsage
	}
	fmt.Fprintf(stderr, "colligo get: %v\nnothing was downloaded\n", err)
	return verifier.ExitFatal
}

func getFailed(err error, stderr io.Writer) int {
	var low *downloader.LowSpaceError
	var busy *acquire.BusyError
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(stderr, "colligo: interrupted; every file keeps the bytes already verified, and colligo get resumes from them")
		return verifier.ExitInterrupted
	case errors.As(err, &busy):
		fmt.Fprintf(stderr, "colligo get: %v\nnothing was downloaded\n", err)
		return verifier.ExitUsage
	case errors.As(err, &low):
		fmt.Fprintf(stderr, "colligo get: %v\nnothing was downloaded; free some space or choose another --dir\n", err)
		return verifier.ExitFatal
	}
	fmt.Fprintf(stderr, "colligo get: %v\n", err)
	return verifier.ExitFatal
}

func emitGet(res acquire.Result, s *getSettings, stdout, stderr io.Writer) int {
	code := res.ExitCode(s.permissive)
	doc := getDocument(res, code)
	var err error
	if s.jsonOut {
		err = jsonout.Get(stdout, doc)
	} else {
		o := s.presentation.options(stdout, code, s.permissive)
		if err = writeDownloads(stdout, res, doc, o); err == nil {
			err = text.Check(stdout, res.Report, o)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "colligo: %v\n", err)
		return verifier.ExitFatal
	}
	return code
}

func getDocument(res acquire.Result, code int) jsonout.GetDocument {
	doc := jsonout.GetDocument{Accession: res.Accession, Complete: res.Complete, Removed: res.Removed, Report: res.Report, ExitCode: code}
	for _, f := range res.Files {
		d := jsonout.Download{Run: f.Run, Name: f.Name, Status: f.Status, Action: actionFor(f)}
		if f.Err != nil {
			d.Error = f.Err.Error()
		}
		doc.Downloads = append(doc.Downloads, d)
	}
	for _, k := range res.Kept {
		doc.Kept = append(doc.Kept, jsonout.Kept{Name: k.Name, Edited: k.Edited})
	}
	for _, e := range res.Excluded {
		doc.Excluded = append(doc.Excluded, jsonout.Excluded{Run: e.Run, Reason: e.Reason})
	}
	for _, w := range res.Written {
		written := w
		switch {
		case strings.HasSuffix(w.String(), acquire.SamplesheetName):
			doc.Samplesheet = &written
		case strings.HasSuffix(w.String(), manifest.LockFileName):
			doc.Lock = &written
		}
	}
	return doc
}

func actionFor(f acquire.File) string {
	var (
		unsupported *transport.RangeUnsupportedError
		state       *downloader.StateError
		recheck     *downloader.RecheckError
		abandoned   *downloader.AbandonedError
		full        *downloader.DiskSpaceError
		size        *downloader.DeclaredSizeError
	)
	part, journal := f.Name.WithSuffix(".part"), downloader.StateFileFor(f.Name)
	switch {
	case f.Status == model.StatusSuperseded:
		return fmt.Sprintf("the source replaced the file after the download began; the bytes of the old one are kept in %s and nothing was deleted; to download the new file, remove %s and %s", part, part, journal)
	case f.Status == model.StatusInvalid && f.Err == nil:
		return fmt.Sprintf("the file the source serves fails its checks (see the report below), and running colligo get again gives the same bytes; they are kept in %s; to download it again, remove %s and %s", part, part, journal)
	case errors.As(f.Err, &unsupported):
		return fmt.Sprintf("the server does not resume downloads, and colligo get never cuts a .part on its own; to start over, remove %s and %s", part, journal)
	case errors.As(f.Err, &state):
		return fmt.Sprintf("the progress recorded in %s does not match the disk; to start over, remove %s", journal, journal)
	case errors.As(f.Err, &recheck):
		return fmt.Sprintf("the file on disk is not the one downloaded; to download it again, remove %s and %s", f.Name, journal)
	case errors.As(f.Err, &size):
		return "run colligo get again: it asks the source again what it declares"
	case errors.As(f.Err, &full):
		return "free some space and run colligo get again: the bytes already verified are kept"
	case errors.As(f.Err, &abandoned) || f.Status == model.StatusAbandoned:
		return "run colligo get again: it resumes from the bytes already verified"
	}
	return ""
}

func resumable(f acquire.File) bool {
	var (
		unsupported *transport.RangeUnsupportedError
		state       *downloader.StateError
		recheck     *downloader.RecheckError
		exists      *downloader.FinalExistsError
		foreign     *downloader.PartExistsError
		name        *acquire.NameError
	)
	switch {
	case f.Status == model.StatusDone, f.Status == model.StatusInvalid, f.Status == model.StatusSuperseded:
		return false
	case errors.As(f.Err, &unsupported), errors.As(f.Err, &state), errors.As(f.Err, &recheck),
		errors.As(f.Err, &exists), errors.As(f.Err, &foreign), errors.As(f.Err, &name):
		return false
	}
	return true
}

func writeDownloads(w io.Writer, res acquire.Result, doc jsonout.GetDocument, o text.Options) error {
	t := o.Theme
	done, resumes := 0, false
	var lines []string
	for _, f := range res.Files {
		resumes = resumes || resumable(f)
		if f.Status == model.StatusDone && f.Err == nil {
			done++
			continue
		}
		problem := string(f.Status)
		if f.Err != nil {
			problem += ": " + f.Err.Error()
		}
		lines = append(lines, fmt.Sprintf("  %s %s  %s", t.Apply(theme.Bad, t.Failed), f.Declared.Name, problem))
		if action := actionFor(f); action != "" {
			lines = append(lines, "    "+t.Apply(theme.Dim, "→ "+action))
		}
	}
	head := fmt.Sprintf("colligo get %s: %d of %s done", res.Accession, done, rformat.Plural(len(res.Files), "file", "files"))
	empty := map[string]bool{}
	for _, run := range res.Empty {
		empty[run] = true
		if len(res.Files) > 0 {
			lines = append(lines, fmt.Sprintf("  %s %s  %s", t.Apply(theme.Bad, t.Failed), run, acquire.NoFileListed))
		}
	}
	if len(res.Files) == 0 {
		head = fmt.Sprintf("colligo get %s: %s", res.Accession, acquire.NoFileListed)
	}
	out := append([]string{head}, lines...)
	for _, e := range res.Excluded {
		if empty[e.Run] {
			continue
		}
		out = append(out, fmt.Sprintf("  %s %s not in the samplesheet: %s", t.Apply(theme.Warn, t.Advisory), e.Run, e.Reason))
	}
	if doc.Samplesheet != nil {
		out = append(out, fmt.Sprintf("  wrote %s (%s)", *doc.Samplesheet, rformat.Plural(len(res.Entries), "run", "runs")))
	}
	if doc.Lock != nil {
		out = append(out, fmt.Sprintf("  wrote %s", *doc.Lock))
	}
	for _, r := range res.Removed {
		out = append(out, fmt.Sprintf("  removed %s: it described an earlier run that no longer holds", r))
	}
	for _, k := range res.Kept {
		switch {
		case k.Edited:
			out = append(out, fmt.Sprintf("  kept %s as it is: it was edited after colligo wrote it", k.Name))
		case res.Complete || o.Permissive:
			out = append(out, fmt.Sprintf("  %s %s was not written: the file there now is not one colligo wrote, or was edited since", t.Apply(theme.Bad, t.Failed), k.Name))
			out = append(out, "    "+t.Apply(theme.Dim, "→ move it away, or choose another --dir, and run colligo get again"))
		default:
			out = append(out, fmt.Sprintf("  kept %s: it is not one colligo wrote, or was edited since, and it may not describe these files", k.Name))
		}
	}
	if !res.Complete {
		note := "the study is incomplete, so no samplesheet.csv or colligo.lock was written; running colligo get again will not change that: see what to do above and in the report"
		if resumes {
			note = "the study is incomplete, so no samplesheet.csv or colligo.lock was written; run colligo get again to resume"
		}
		if doc.Samplesheet != nil || doc.Lock != nil {
			note = "the study is incomplete: samplesheet.csv and colligo.lock hold only what is done (--permissive)"
		}
		out = append(out, "  "+t.Apply(theme.Strong, note))
	}
	_, err := io.WriteString(w, strings.Join(out, "\n")+"\n\n")
	return err
}
