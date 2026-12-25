package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/secret"
)

func TestTheFilesOfARestrictedStudyAreFoundAndNotShown(t *testing.T) {
	folder := freshName(t).Dir()
	s, run := runOn(t, secret.RestrictedName(rawPath(folder.Join(secret.NewName("study.db"))), "study-1"))
	rels := []string{"ega/patient-7_1.fastq.gz", "ega/patient-7_2.fastq.gz"}
	declareAdopted(t, s, run, rels...)
	files, err := s.Files(context.Background())
	if err != nil || len(files) != len(rels) {
		t.Fatalf("%d files (%v)", len(files), err)
	}
	for i, f := range files {
		if rawPath(f.Path) != rels[i] || rawPath(f.Name) != rawPath(folder.Join(secret.NewName(rels[i]))) {
			t.Errorf("file %d leads to another place than %s", i, rels[i])
		}
		if shown := fmt.Sprint(s, f.Path, f.Name); strings.Contains(shown, "patient") || strings.Contains(shown, rawPath(folder)) {
			t.Errorf("a restricted study shows %s", shown)
		}
	}
}

func TestTheNameOfAFileLeftOutOfARestrictedStudyIsNotShown(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, secret.RestrictedName(rawPath(freshName(t)), "study-1"))
	declaredFile(t, s, run)
	left := LeftOut{File: secret.NewName("patient-7_2.fastq.gz"), Reason: "consent withdrawn"}
	if _, err := run.SaveSourceSet(ctx, "PRJ1", nil, []LeftOut{left}); err != nil {
		t.Fatal(err)
	}
	held, err := s.Experiments(ctx)
	if err != nil || len(held) != 1 || len(held[0].LeftOut) != 1 {
		t.Fatalf("%+v (%v)", held, err)
	}
	if got := held[0].LeftOut[0]; rawPath(got.File) != "patient-7_2.fastq.gz" || strings.Contains(fmt.Sprint(got), "patient") {
		t.Errorf("a restricted study shows %v, whose file is %q", got, rawPath(got.File))
	}
}

func TestWhatTheSourceDroppedFromARestrictedStudyComesInTheOrderOfThePaths(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, secret.RestrictedName(rawPath(freshName(t)), "study-1"))
	kept := declaredFile(t, s, run)
	declared := []SetMember{{Identity: IdentityFor(kept.Sample, kept.URL)}}
	dropped := []string{"PRJ1/b.fastq.gz", "PRJ1/a.fastq.gz", "PRJ1/d.fastq.gz", "PRJ1/c.fastq.gz"}
	for _, rel := range dropped {
		url, err := secret.NewEndpoint("https://ftp.sra.ebi.ac.uk/vol1/" + rel)
		if err != nil {
			t.Fatal(err)
		}
		f := kept
		f.URL, f.Name = url, s.root.Join(secret.NewName(rel))
		if err := saved(run.SaveFile(ctx, f)); err != nil {
			t.Fatal(err)
		}
		declared = append(declared, SetMember{Identity: IdentityFor(f.Sample, f.URL)})
	}
	if _, err := run.SaveSourceSet(ctx, "PRJ1", declared, nil); err != nil {
		t.Fatal(err)
	}
	change, err := run.SaveSourceSet(ctx, "PRJ1", declared[:1], nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, name := range change.Removed {
		got = append(got, rawPath(name))
	}
	if want := slices.Sorted(slices.Values(dropped)); !slices.Equal(got, want) {
		t.Errorf("the source dropped %q, want %q", got, want)
	}
}

func TestAPathOfTheDatabaseThatLeadsOutOfTheStudyIsNotFollowed(t *testing.T) {
	ctx := context.Background()
	s, run := runOn(t, freshName(t))
	f := declaredFile(t, s, run)
	if err := saved(run.SaveFile(ctx, f)); err != nil {
		t.Fatal(err)
	}
	if _, err := run.SaveSourceSet(ctx, "PRJ1", []SetMember{{Identity: IdentityFor(f.Sample, f.URL)}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE files SET path = '../patient-7.fastq.gz'`); err != nil {
		t.Fatal(err)
	}
	_, listed := s.Files(ctx)
	_, compared := run.SaveSourceSet(ctx, "PRJ1", nil, nil)
	for what, err := range map[string]error{"the list of files": listed, "the set of the source": compared} {
		if err == nil || !strings.Contains(err.Error(), string(f.ID())) || strings.Contains(err.Error(), "patient") {
			t.Errorf("%s gives %v, want an error that names the file by its id alone", what, err)
		}
	}
}
