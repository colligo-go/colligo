package verifier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

type readSource interface {
	io.Reader
	Stat() (os.FileInfo, error)
}

type changedError struct{ observed string }

func (e *changedError) Error() string {
	return fmt.Sprintf("the file changed while it was being read (%s)", e.observed)
}

// Tree reads the file at name once for its BLAKE3 root and its groups alone. A
// file that another program wrote meanwhile is an error.
func Tree(ctx context.Context, name secret.Name, progress *Progress) (facts.Result, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return facts.Result{}, err
	}
	defer f.Close()
	return readOnce(ctx, name, countingSource{readSource: f, progress: progress}, facts.Options{ComputeTree: true, SkipExtractors: true})
}

func readOnce(ctx context.Context, name secret.Name, f readSource, opts facts.Options) (facts.Result, error) {
	info, err := f.Stat()
	if err != nil {
		return facts.Result{}, statFailure(err)
	}
	before := stateOf(info)
	res, err := facts.Compute(ctx, f, opts)
	if err != nil {
		return res, readFailure(err)
	}
	observed, err := observedChange(name, f, before)
	if err != nil {
		return res, err
	}
	if observed != "" {
		return res, &changedError{observed}
	}
	return res, nil
}

func observedChange(name secret.Name, f readSource, before fileState) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", statFailure(err)
	}
	opened := stateOf(info)
	observed := ""
	if changed := before.differences(opened); len(changed) > 0 {
		observed = strings.Join(changed, ", ") + " changed"
	}
	switch pathInfo, err := fsaccess.Stat(name.Raw); {
	case errors.Is(err, fs.ErrNotExist):
		observed = "removed"
	case err != nil:
		return "", err
	case !opened.sameFile(stateOf(pathInfo)):
		observed = "replaced"
	}
	return observed, nil
}
