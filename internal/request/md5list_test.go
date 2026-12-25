package request_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/request"
	"github.com/colligo-go/colligo/secret"
)

const anMD5 = "0123456789abcdef0123456789abcdef"

func TestAListOfMD5AloneBecomesTheFilesItNames(t *testing.T) {
	dir, data := t.TempDir(), t.TempDir()
	list := secret.NewName(put(t, dir, "md5sum.txt", []byte("# the study\n"+anMD5+"  b.fastq\n"+anMD5+"  S1/a.sra\n")))
	for from, in := range map[string]request.Inputs{
		dir:  {MD5List: &list},
		data: {MD5List: &list, Root: ptr(secret.NewName(data))},
	} {
		req, err := request.Resolve(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Files) != 2 || len(req.MD5List) != 2 {
			t.Fatalf("%+v", req)
		}
		for i, want := range []string{"b.fastq", "S1/a.sra"} {
			f := req.Files[i]
			if f.Name.String() != filepath.Join(from, filepath.FromSlash(want)) || !slices.Equal(f.Origins, []request.Origin{{Kind: request.FromListLine, Line: i + 2}}) {
				t.Errorf("file %d is %+v", i, f)
			}
		}
	}
}

func TestTheFilesGivenAreTheOnesOfTheRequestAndTheListStaysWhole(t *testing.T) {
	dir := t.TempDir()
	list := secret.NewName(put(t, dir, "md5sum.txt", []byte(anMD5+"  a.fastq\n"+anMD5+"  a.sra\n")))
	given := names(put(t, dir, "a.fastq", fastqRead), put(t, dir, "other.fastq", fastqRead))
	paths := secret.NewName(put(t, dir, "paths.txt", []byte("a.fastq\nother.fastq\n")))
	for name, in := range map[string]request.Inputs{
		"arguments":       {Paths: given},
		"a folder":        {Paths: names(dir), Recursive: true},
		"a list of paths": {ListFile: &paths},
		"standard input":  {ListStdin: strings.NewReader(given[0].String() + "\n" + given[1].String() + "\n")},
	} {
		in.MD5List = &list
		req, err := request.Resolve(context.Background(), in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := bases(req.Files); !slices.Equal(got, []string{"a.fastq", "other.fastq"}) || len(req.MD5List) != 2 {
			t.Errorf("%s: %v with a list of %d", name, got, len(req.MD5List))
		}
	}
}

func TestAListOfMD5ThatCannotBeUsedIsAUsageError(t *testing.T) {
	dir := t.TempDir()
	list := secret.NewName(put(t, dir, "md5sum.txt", []byte(anMD5+"  a.fastq\n")))
	edited := secret.NewName(put(t, dir, "edited.txt", []byte(anMD5+"  a.fastq\na.fastq\n")))
	gone := secret.NewName(filepath.Join(dir, "gone.txt"))
	paths := names(put(t, dir, "other.fastq", fastqRead))
	for want, in := range map[string]request.Inputs{
		"edited.txt, line 2: it is not an MD5":     {MD5List: &edited},
		"the list " + gone.String() + " does not":  {MD5List: &gone, Paths: paths},
		"--md5sum and --lock cannot be":            {MD5List: &list, Lock: &gone},
		"--md5sum and --samplesheet cannot be":     {MD5List: &list, Samplesheet: &gone},
		"--md5sum and --source cannot be":          {MD5List: &list, Source: "ena:SRR1"},
		"--recursive does not apply":               {MD5List: &list, Recursive: true},
		"the list names none of these files":       {MD5List: &list, Paths: paths},
		"none of these files. It names them from ": {MD5List: &list, Paths: names(put(t, t.TempDir(), "a.fastq", fastqRead))},
	} {
		_, err := request.Resolve(context.Background(), in)
		if msg := usageMessage(t, err); !strings.Contains(msg, want) {
			t.Errorf("want %q, got %q", want, msg)
		}
	}
}
