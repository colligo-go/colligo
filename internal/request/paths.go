package request

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

const (
	headBytes     = 64 << 10
	partialSuffix = ".part"
)

// Paths resolves files and folders given as arguments. One that does not
// exist is an error only when none of them does: the others are checked.
type Paths struct {
	Names     []secret.Name
	Recursive bool
}

func (p Paths) Resolve(ctx context.Context) (Found, error) {
	var out Found
	var missing error
	absent := 0
	for _, name := range p.Names {
		isDir, err := fsaccess.IsDir(name.Raw)
		if errors.Is(err, fs.ErrNotExist) {
			missing = errors.Join(missing, fmt.Errorf("%s: %w", name, err))
			absent++
			out.Files = append(out.Files, File{Name: name, Origins: []Origin{{Kind: FromArgument}}})
			continue
		}
		if err != nil {
			return Found{}, fmt.Errorf("%s: %w", name, err)
		}
		found, skipped, links, err := Discover(ctx, name, p.Recursive)
		if err != nil {
			return Found{}, fmt.Errorf("%s: %w", name, err)
		}
		kind := FromArgument
		if isDir {
			kind = FromFolder
		}
		for _, f := range found {
			out.Files = append(out.Files, File{Name: f, Origins: []Origin{{Kind: kind}}})
		}
		out.Skipped = append(out.Skipped, skipped...)
		out.SkippedLinks = append(out.SkippedLinks, links...)
	}
	if absent == len(p.Names) {
		return Found{}, missing
	}
	return out, nil
}

// Discover lists the data files of a folder: a known content, or a name that
// says it should be one, so a web page saved as .gtf.gz is not ignored. A
// pipe or a device is skipped unopened, since reading one may never end.
func Discover(ctx context.Context, root secret.Name, recursive bool) (names []secret.Name, skipped, dirLinks []string, err error) {
	isDir, err := fsaccess.IsDir(root.Raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if !isDir {
		return []secret.Name{root}, nil, nil, nil
	}
	entries, err := fsaccess.ReadDir(root.Raw)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		name := secret.NewName(e.Path)
		if e.Dir {
			if !recursive || hidden(name) {
				continue
			}
			sub, subSkipped, subLinks, err := Discover(ctx, name, recursive)
			if err != nil {
				return nil, nil, nil, err
			}
			names, skipped, dirLinks = append(names, sub...), append(skipped, subSkipped...), append(dirLinks, subLinks...)
			continue
		}
		if e.DirLink {
			if !hidden(name) {
				dirLinks = append(dirLinks, name.String())
			}
			continue
		}
		if hidden(name) {
			continue
		}
		if !e.Special && looksLikeData(name) {
			names = append(names, name)
		} else {
			skipped = append(skipped, name.String())
		}
	}
	sort.Strings(skipped)
	sort.Strings(dirLinks)
	return names, skipped, dirLinks, nil
}

func hidden(name secret.Name) bool {
	return strings.HasPrefix(filepath.Base(name.String()), ".")
}

func looksLikeData(name secret.Name) bool {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, headBytes)
	n, _ := io.ReadFull(f, head)
	container, content := format.Sniff(head[:n])
	switch content {
	case format.ContentFastq, format.ContentFasta, format.ContentGTF, format.ContentSRA, format.ContentSAM, format.ContentBAM, format.ContentCRAM:
		return true
	}
	nameContainer, nameContent := format.FromName(secret.NewName(strings.TrimSuffix(name.String(), partialSuffix)))
	return nameContent != "" || (nameContainer != format.ContainerNone && container == format.ContainerNone)
}
