package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/render/progress"
	"github.com/colligo-go/colligo/internal/render/text"
	"github.com/colligo-go/colligo/internal/render/theme"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
)

type presentation struct {
	quiet   bool
	verbose bool
	debug   bool
	color   string
}

func (p *presentation) bind(fs *flag.FlagSet) {
	fs.BoolVar(&p.quiet, "quiet", false, "print only the verdict line")
	fs.BoolVar(&p.verbose, "verbose", false, "also list skipped files and every assertion that passed")
	fs.StringVar(&p.color, "color", "auto", "colour the text report: auto, always or never")
	fs.BoolVar(&p.debug, "debug", false, "log each metadata request to standard error: endpoint, status, duration, attempt and response size, type and hash; never a response body")
}

func (p *presentation) logger(stderr io.Writer) *logf.Logger {
	level := slog.LevelWarn
	switch {
	case p.debug:
		level = slog.LevelDebug
	case p.quiet:
		level = slog.LevelError
	}
	return logf.NewLogger(stderr, level)
}

func (p *presentation) validate() error {
	if _, ok := theme.ParseMode(p.color); !ok {
		return fmt.Errorf("--color takes auto, always or never, not %q", p.color)
	}
	if p.quiet && p.verbose {
		return fmt.Errorf("--quiet and --verbose cannot be combined")
	}
	return nil
}

func (p *presentation) startProgress(stderr io.Writer) (*verifier.Progress, func()) {
	isTerminal, _ := format.Terminal(stderr)
	if !isTerminal || p.quiet {
		return nil, func() {}
	}
	mode, _ := theme.ParseMode(p.color)
	bar := progress.New(stderr, theme.Choose(mode, true, os.Getenv("NO_COLOR") != ""))
	return verifier.NewProgress(bar.Update), bar.Finish
}

func (p *presentation) options(stdout io.Writer, exitCode int, permissive bool) text.Options {
	mode, _ := theme.ParseMode(p.color)
	isTerminal, width := format.Terminal(stdout)
	return text.Options{
		Theme:      theme.Choose(mode, isTerminal, os.Getenv("NO_COLOR") != ""),
		Width:      width,
		Quiet:      p.quiet,
		Verbose:    p.verbose,
		Permissive: permissive,
		ExitCode:   exitCode,
	}
}
