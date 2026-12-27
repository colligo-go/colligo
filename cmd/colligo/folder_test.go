package main

import (
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/verifier"
)

func TestAFolderWithNothingToCheckIsBlocking(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "README.txt", []byte("notes about the run\n"))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "NOTHING CHECKED") || !strings.Contains(out, "exit 3") {
		t.Fatalf("exit %d, want 3\n%s", code, out)
	}
	if code, out, _ := invoke("check", "--json", dir); code != verifier.ExitIncomplete || !strings.Contains(out, `"exit_code": 3`) {
		t.Fatalf("--json: exit %d\n%s", code, out)
	}
	if code, _, _ := invoke("check", "--permissive", dir); code != verifier.ExitOK {
		t.Fatalf("--permissive: exit %d, want 0", code)
	}
}

func TestAnEmptyFolderIsBlocking(t *testing.T) {
	if code, out, _ := invoke("check", t.TempDir()); code != verifier.ExitIncomplete {
		t.Fatalf("exit %d, want 3\n%s", code, out)
	}
}

func TestAnSRAArchiveInAFolderIsNamedAndBlocking(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "SRR123", append([]byte("NCBI.sra"), make([]byte, 64)...))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "input_sra") || strings.Contains(out, "NOTHING CHECKED") {
		t.Fatalf("exit %d, want 3 with input_sra\n%s", code, out)
	}
}

func TestACRAMFileInAFolderIsNamedLikeABAM(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "aligned.bin", append([]byte("CRAM\x03\x01"), make([]byte, 64)...))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "input_alignment") {
		t.Fatalf("exit %d, want 3 with input_alignment\n%s", code, out)
	}
}

func TestAnOrdinaryProjectFolderPasses(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "sample.fastq", fastq("S", 10))
	put(t, dir, "README.md", []byte("# My project\n\nReads of the pilot.\n"))
	put(t, dir, "calls.vcf", []byte("##fileformat=VCFv4.2\n#CHROM\tPOS\tID\tREF\tALT\tQUAL\tFILTER\tINFO\n"))
	put(t, dir, "counts.tsv.gz", gz([]byte("gene\ta\n")))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitOK || !strings.Contains(out, "✓ VERIFIED") || !strings.Contains(out, "3 other files skipped") {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
}

func TestASAMFileInAFolderIsAnAlignmentAndNotABrokenFASTQ(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "aligned.sam", []byte("@HD\tVN:1.6\n@SQ\tSN:chr1\tLN:10\n"))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitIncomplete || !strings.Contains(out, "input_alignment") || strings.Contains(out, "structure_invalid") {
		t.Fatalf("exit %d, want 3 with input_alignment\n%s", code, out)
	}
}

func TestAFastQCZipNextToTheReadsDoesNotFailTheFolder(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "sample.fastq", fastq("S", 10))
	put(t, dir, "sample_fastqc.zip", append([]byte("PK\x03\x04"), make([]byte, 64)...))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitOK || strings.Contains(out, "input_archive") {
		t.Fatalf("exit %d, want 0: a FastQC report beside the reads is not a mistake\n%s", code, out)
	}
}

func TestIdentifyWithNothingToIdentifyIsBlocking(t *testing.T) {
	if code, out, _ := invoke("identify", t.TempDir()); code != verifier.ExitIncomplete || !strings.Contains(out, "NOTHING IDENTIFIED") {
		t.Fatalf("exit %d, want 3\n%s", code, out)
	}
}

func TestTheStructuresOfAFolderAreChecked(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "r4hhbsf.ent", []byte(cliCIF))
	put(t, dir, "pdb4hhb.ent.gz", gz([]byte(cliPDB)))
	code, out, _ := invoke("check", dir)
	if code != verifier.ExitOK || !strings.Contains(out, "2 files pass every check run") {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	put(t, dir, "cut.cif", []byte(strings.TrimSuffix(cliCIF, "# \n")))
	if code, out, _ = invoke("check", dir); code != verifier.ExitIncomplete || !strings.Contains(out, "structure_invalid") {
		t.Fatalf("exit %d, want 3 with structure_invalid\n%s", code, out)
	}
}
