package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestCompatNeedsTwoDifferentFiles(t *testing.T) {
	genome := put(t, t.TempDir(), "genome.fa", []byte(cliFasta))
	for _, args := range [][]string{nil, {genome}, {genome, filepath.Join(filepath.Dir(genome), ".", "genome.fa")}, {genome, genome, "--quiet", "--verbose"}} {
		if code, out, errb := invoke(append([]string{"compat"}, args...)...); code != verifier.ExitUsage || out != "" || !strings.HasPrefix(errb, "colligo compat: ") {
			t.Errorf("%v: exit %d %q %q", args, code, out, errb)
		}
	}
}

func TestCompatTellsATableByItsName(t *testing.T) {
	dir := t.TempDir()
	genome := put(t, dir, "genome.fa", []byte(">chr1\nACGTA\n"))
	line := []byte("chr1\t5\t6\t60\t61\n")
	for name, want := range map[string]int{"g.fai": verifier.ExitOK, "g.bed": verifier.ExitOK, "g.txt": verifier.ExitIncomplete} {
		if code, out, _ := invoke("compat", genome, put(t, dir, name, line)); code != want {
			t.Errorf("%s: exit %d, want %d\n%s", name, code, want, out)
		}
	}
	longer := bytes.Replace(line, []byte("5"), []byte("4"), 1)
	if code, out, _ := invoke("compat", genome, put(t, dir, "other.fai", longer)); code != verifier.ExitIncomplete || !strings.Contains(out, "chr1 is 4 here and 5 there") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if code, out, _ := invoke("compat", genome, put(t, dir, "other.bed", longer)); code != verifier.ExitOK || !strings.Contains(out, "every length of 1 file") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestCompatDoesNotTouchTheFiles(t *testing.T) {
	dir := t.TempDir()
	genome, bam := put(t, dir, "genome.fa", []byte(cliFasta)), put(t, dir, "a.vcf", []byte("##fileformat=VCFv4.2\n#CHROM\tPOS\nchrA\t1\n"))
	if code, out, _ := invoke("compat", genome, bam); code != verifier.ExitOK {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Errorf("%d entries, %v", len(entries), err)
	}
}
