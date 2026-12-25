// Package request turns what a person typed into one Request; each form of
// input is a Resolver. Resolving reads names, never data, but for the first
// bytes of a folder entry, which tell data from clutter.
package request

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/lockfile"
	"github.com/colligo-go/colligo/internal/md5sum"
	"github.com/colligo-go/colligo/internal/samplesheet"
	"github.com/colligo-go/colligo/secret"
)

type OriginKind int

const (
	FromArgument OriginKind = iota
	FromFolder
	FromListLine
	FromSheetLine
	FromLock
)

// Origin says where a file came from. Line is 1-based and only set for the
// forms that have lines.
type Origin struct {
	Kind OriginKind
	Line int
}

func (o Origin) String() string {
	switch o.Kind {
	case FromFolder:
		return "folder"
	case FromListLine:
		return fmt.Sprintf("list line %d", o.Line)
	case FromSheetLine:
		return fmt.Sprintf("samplesheet line %d", o.Line)
	case FromLock:
		return "lock"
	}
	return "argument"
}

// File is one file to read. A file named twice is one File with both origins.
type File struct {
	Name    secret.Name
	Origins []Origin
}

// Lines returns the lines of the given kind that named the file.
func (f File) Lines(kind OriginKind) []int {
	var lines []int
	for _, o := range f.Origins {
		if o.Kind == kind && !slices.Contains(lines, o.Line) {
			lines = append(lines, o.Line)
		}
	}
	return lines
}

// Provenance records how the accession of a SourceRef was obtained. Its value
// is what the JSON document and the text report show; Typed is empty because
// an accession typed exactly as it is used needs no explanation.
type Provenance string

const (
	Typed      Provenance = ""
	Normalized Provenance = "normalized"
	FromLink   Provenance = "link"
	Deduced    Provenance = "deduced"
)

type SourceRef struct {
	ID         string
	Accession  string
	Provenance Provenance
}

// Request is everything a check needs, and not which form of input produced it.
// Sheet has the pairs a samplesheet declares, Lock what a lock pins of each of
// Files, in order, and MD5List the lines of a list, which may name other files.
type Request struct {
	Files        []File
	Source       *SourceRef
	Sheet        *samplesheet.Sheet
	Lock         []lockfile.Entry
	MD5List      []md5sum.Entry
	Skipped      []string
	SkippedLinks []string
}

func (r Request) Names() []secret.Name {
	names := make([]secret.Name, len(r.Files))
	for i, f := range r.Files {
		names[i] = f.Name
	}
	return names
}

// UsageError is a mistake in what the person typed. Nothing was read, and the
// CLI exits 1 with Message.
type UsageError struct {
	Message string
}

func (e *UsageError) Error() string { return e.Message }

func usage(format string, args ...any) *UsageError {
	return &UsageError{Message: fmt.Sprintf(format, args...)}
}

// Found is what one resolver contributes.
type Found struct {
	Files        []File
	Skipped      []string
	SkippedLinks []string
	Sheet        *samplesheet.Sheet
	Lock         []lockfile.Entry
}

// Resolver turns one form of input into files.
type Resolver interface {
	Resolve(ctx context.Context) (Found, error)
}

// Inputs is what the person gave. Optional names are pointers, because a
// zero secret.Name is a valid (empty) name.
type Inputs struct {
	Paths       []secret.Name
	Recursive   bool
	ListFile    *secret.Name
	ListStdin   io.Reader
	Samplesheet *secret.Name
	Source      string
	Lock        *secret.Name
	MD5List     *secret.Name
	Root        *secret.Name
}

// Resolve checks that the forms given make sense together, runs each one and
// merges what they found. A source reference is resolved last, because
// deducing an accession needs the files.
func Resolve(ctx context.Context, in Inputs) (Request, error) {
	if err := in.validate(); err != nil {
		return Request{}, err
	}
	if !in.givesAnything() {
		return Request{}, usage("no path given; to check the files of the current folder, run: colligo check .")
	}
	list, err := in.readMD5List()
	if err != nil {
		return Request{}, err
	}
	var resolvers []Resolver
	switch {
	case in.Lock != nil:
		resolvers = append(resolvers, LockedFiles{Name: *in.Lock, Root: in.Root})
	case in.Samplesheet != nil:
		resolvers = append(resolvers, SheetFile{Name: *in.Samplesheet})
	default:
		if len(in.Paths) > 0 {
			resolvers = append(resolvers, Paths{Names: in.Paths, Recursive: in.Recursive})
		}
		if in.ListFile != nil {
			resolvers = append(resolvers, FileList{Name: *in.ListFile})
		}
		if in.ListStdin != nil {
			resolvers = append(resolvers, ListFromStdin(in.ListStdin))
		}
		if len(resolvers) == 0 {
			resolvers = append(resolvers, md5Listed(list))
		}
	}
	req, err := Merge(ctx, resolvers...)
	if err != nil {
		return Request{}, err
	}
	if list != nil && !namesAny(list, req.Files) {
		return Request{}, usage("--md5sum: the list names none of these files. It names them from its own folder; --root gives another one")
	}
	req.MD5List = list
	if in.Source != "" {
		ref, err := ParseSource(in.Source, req.Files)
		if err != nil {
			return Request{}, err
		}
		req.Source = &ref
	}
	return req, nil
}

func (in Inputs) givesAnything() bool {
	return len(in.Paths) > 0 || in.ListFile != nil || in.ListStdin != nil || in.Samplesheet != nil || in.Lock != nil || in.MD5List != nil
}

func (in Inputs) validate() error {
	switch {
	case in.Root != nil && in.Lock == nil && in.MD5List == nil:
		return usage("--root says where the files of --lock or --md5sum are, and neither was given")
	case in.MD5List != nil && in.Lock != nil:
		return usage("--md5sum and --lock cannot be combined: check the files against each one in a command of its own")
	case in.MD5List != nil && in.Samplesheet != nil:
		return usage("--md5sum and --samplesheet cannot be combined: check the files against each one in a command of its own")
	case in.MD5List != nil && in.Source != "":
		return usage("--md5sum and --source cannot be combined: check the files against each one in a command of its own")
	case in.MD5List != nil && in.Recursive && len(in.Paths) == 0:
		return usage("--recursive does not apply: without a folder, the files are the ones of the list")
	case in.Lock != nil && len(in.Paths) > 0:
		return usage("the lock lists the files; no other path is accepted with --lock")
	case in.Lock != nil && (in.ListFile != nil || in.ListStdin != nil):
		return usage("--lock and --files-from cannot be combined: each one says which files to read")
	case in.Lock != nil && in.Samplesheet != nil:
		return usage("--lock and --samplesheet cannot be combined: each one says which files to read")
	case in.Lock != nil && in.Source != "":
		return usage("--lock and --source cannot be combined: check the files against each one in a command of its own")
	case in.Lock != nil && in.Recursive:
		return usage("--recursive does not apply: the lock lists the files")
	case in.Samplesheet != nil && len(in.Paths) > 0:
		return usage("--samplesheet lists the files; no other path is accepted")
	case in.Samplesheet != nil && (in.ListFile != nil || in.ListStdin != nil):
		return usage("--samplesheet and --files-from cannot be combined: each one says which files to read")
	case in.Samplesheet != nil && in.Recursive:
		return usage("--recursive does not apply: the samplesheet lists the files")
	case in.ListFile != nil && in.ListStdin != nil:
		return usage("--files-from was given twice")
	case in.Recursive && len(in.Paths) == 0 && (in.ListFile != nil || in.ListStdin != nil):
		return usage("--recursive does not apply to --files-from: the list names the files; give a folder as an argument to descend into it")
	}
	return nil
}

// Merge runs the resolvers and joins their files, in order. A path named
// more than once, by one resolver or by two, is one File with every origin.
func Merge(ctx context.Context, resolvers ...Resolver) (Request, error) {
	var req Request
	at := map[fsaccess.Key]int{}
	for _, r := range resolvers {
		found, err := r.Resolve(ctx)
		if err != nil {
			return Request{}, err
		}
		for _, f := range found.Files {
			key := fsaccess.KeyOf(f.Name.Raw)
			if i, repeated := at[key]; repeated {
				req.Files[i].Origins = append(req.Files[i].Origins, f.Origins...)
				continue
			}
			at[key] = len(req.Files)
			req.Files = append(req.Files, f)
		}
		req.Skipped = append(req.Skipped, found.Skipped...)
		req.SkippedLinks = append(req.SkippedLinks, found.SkippedLinks...)
		if found.Sheet != nil {
			req.Sheet = found.Sheet
		}
		if found.Lock != nil {
			req.Lock = found.Lock
		}
	}
	return req, nil
}

// DescribeLines names lines the way a report does: "line 3", "lines 3 and 7",
// "lines 1, 2 and 5".
func DescribeLines(lines []int) string {
	lines = slices.Sorted(slices.Values(lines))
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = fmt.Sprint(l)
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return "line " + parts[0]
	case 2:
		return "lines " + parts[0] + " and " + parts[1]
	}
	return "lines " + strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func NamesFromArguments(args []string) ([]secret.Name, error) {
	names := make([]secret.Name, len(args))
	for i, a := range args {
		name, err := NameFromArgument(a)
		if err != nil {
			return nil, err
		}
		names[i] = name
	}
	return names, nil
}
