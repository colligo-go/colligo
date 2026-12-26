package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/manifest"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files from the current output")

type goldenRun func(extra ...string) (code int, out string)

type goldenCase struct {
	name    string
	prepare func(t *testing.T, dir string) goldenRun
}

func checkRun(args []string, net transport.Transport) goldenRun {
	return func(extra ...string) (int, string) {
		var out, errb bytes.Buffer
		code := runCheck(append(append([]string{}, extra...), args...), &out, &errb, false, net)
		return code, out.String()
	}
}

func identifyRun(table identity.Table, args []string) goldenRun {
	return func(extra ...string) (int, string) {
		var out, errb bytes.Buffer
		code := runIdentify(append(append([]string{}, extra...), args...), &out, &errb, table)
		return code, out.String()
	}
}

func compatCase(args ...string) func(t *testing.T, dir string) goldenRun {
	return func(t *testing.T, dir string) goldenRun {
		put(t, dir, "genome.fa", []byte(">chr1 first\nACGTACGT\nAC\n>chr2\nACGTA\n>chrM\nACG\n"))
		put(t, dir, "genome.fa.fai", []byte("chr2\t5\t26\t5\t6\nchr1\t10\t12\t8\t9\nchrM\t3\t38\t3\t4\n"))
		put(t, dir, "annotation.gtf", []byte("chr1"+cliGencodeGene+"chr2"+cliGencodeGene))
		put(t, dir, "ensembl.vcf", []byte("##fileformat=VCFv4.2\n##contig=<ID=1,length=10>\n##contig=<ID=2,length=5>\n##contig=<ID=MT,length=3>\n#CHROM\tPOS\n1\t7\n"))
		put(t, dir, "older.vcf", []byte("##fileformat=VCFv4.2\n##contig=<ID=chr1,length=11>\n##contig=<ID=chr2,length=5>\n#CHROM\tPOS\n"))
		put(t, dir, "peaks.bed", []byte("chr1\t1\t2\nchrA\t1\t2\nchrB\t1\t2\nchrC\t1\t2\nchrD\t1\t2\nchrE\t1\t2\nchrF\t1\t2\n"))
		put(t, dir, "reads.fastq", fastq("S", 2))
		paths := make([]string, len(args))
		for i, a := range args {
			paths[i] = filepath.Join(dir, a)
		}
		return func(extra ...string) (int, string) {
			var out, errb bytes.Buffer
			code := runCompat(append(append([]string{}, extra...), paths...), &out, &errb)
			return code, out.String()
		}
	}
}

func sourceCase(accession string, mutate func(spec runSpec, files map[string][]byte), edit func(t *testing.T, body []byte) []byte) func(t *testing.T, dir string) goldenRun {
	return sourceFlagCase(accession, "ena:"+accession, mutate, edit)
}

func sourceFlagCase(accession, flagValue string, mutate func(spec runSpec, files map[string][]byte), edit func(t *testing.T, body []byte) []byte) func(t *testing.T, dir string) goldenRun {
	return func(t *testing.T, dir string) goldenRun {
		spec := specOf(t, accession)
		files := syntheticRun(spec)
		if mutate != nil {
			mutate(spec, files)
		}
		writeDecompressed(t, dir, files)
		body := recorded(t, accession)
		if edit != nil {
			body = edit(t, body)
		}
		return checkRun([]string{"--source", flagValue, dir}, &fakeTransport{body: body})
	}
}

func lockCase(change func(t *testing.T, dir string), edited string) func(t *testing.T, dir string) goldenRun {
	return func(t *testing.T, dir string) goldenRun {
		put(t, dir, "sample_R1.fastq", fastq("S", 20))
		put(t, dir, "sample_R2.fastq", mate2("S", 20))
		put(t, dir, "annotation.gtf", []byte(cliGencodeHeader+"chr1"+cliGencodeGene))
		bam := put(t, dir, "aligned.bam", []byte(smallBAM))
		lock := filepath.Join(dir, "colligo.lock")
		if code, out, errb := pin(identity.Table{}, "--out", lock, dir, bam); code != 0 {
			t.Fatalf("exit %d: %s%s", code, out, errb)
		}
		if edited != "" {
			held := strings.Join(lines(t, lock), "\n") + "\n"
			if !strings.Contains(held, edited) {
				t.Fatalf("%q is not in the lock:\n%s", edited, held)
			}
			put(t, dir, "colligo.lock", []byte(strings.Replace(held, edited, " reads=21 bases=200 coord=0123\nsample_R2", 1)))
		}
		if change != nil {
			change(t, dir)
		}
		return checkRun([]string{"--lock", lock}, nil)
	}
}

func md5Line(data []byte, name string) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:]) + "\t" + name + "\n"
}

func gsaRun(t *testing.T, dir string) (run, list string) {
	t.Helper()
	run = filepath.Join(dir, "CRR900001")
	if err := os.Mkdir(run, 0o755); err != nil {
		t.Fatal(err)
	}
	one, two := fastq("S", 20), mate2("S", 20)
	put(t, run, "CRR900001_r1.fastq", one)
	put(t, run, "CRR900001_r2.fastq", two)
	return run, put(t, dir, "md5sum.txt", []byte(md5Line(one, "/CRA900001/CRR900001/CRR900001_r1.fastq")+
		md5Line(two, "/CRA900001/CRR900001/CRR900001_r2.fastq")+
		md5Line([]byte("NCBI.sra"), "/CRA900001/CRR900001/CRR900001.sra")))
}

func md5Case(change func(t *testing.T, run string) (args []string)) func(t *testing.T, dir string) goldenRun {
	return func(t *testing.T, dir string) goldenRun {
		run, list := gsaRun(t, dir)
		return checkRun(append([]string{"--md5sum", list}, change(t, run)...), nil)
	}
}

func heldAs(t *testing.T, dir, name, custody string, data []byte) manifest.File {
	t.Helper()
	f := manifest.File{ID: name, Name: secret.NewName(name), GroupSize: facts.GroupSize, CustodyState: custody}
	if data == nil {
		return f
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := verifier.Tree(context.Background(), secret.NewName(put(t, dir, name, data)), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.Size, f.BLAKE3Root = &res.Size, res.RootHex()
	if f.Outboard, err = manifest.SaveOutboard(secret.NewName(filepath.Join(dir, "study.json")), res.Root, res.Size, res.Groups); err != nil {
		t.Fatal(err)
	}
	return f
}

func attestCase(change func(t *testing.T, dir string, m *manifest.Manifest)) func(t *testing.T, dir string) goldenRun {
	return func(t *testing.T, dir string) goldenRun {
		m := manifest.New("demo", time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
		m.Files = append(m.Files,
			heldAs(t, dir, "reads/sample_R1.fastq", "verified", fastq("S", 20)),
			heldAs(t, dir, "reads/sample_R2.fastq", "stale", mate2("S", 20)),
			heldAs(t, dir, "aligned.bam", "adopted", bytes.Repeat([]byte("BAM\x01"), 3*facts.GroupSize/4+1)))
		if change != nil {
			change(t, dir, &m)
		}
		path := filepath.Join(dir, "study.json")
		if err := m.Write(secret.NewName(path)); err != nil {
			t.Fatal(err)
		}
		return func(extra ...string) (int, string) {
			var out, errb bytes.Buffer
			code := runAttest(append([]string{"--manifest", path}, extra...), &out, &errb)
			return code, out.String()
		}
	}
}

func shortenSecondMate(accession string) func(runSpec, map[string][]byte) {
	return func(_ runSpec, files map[string][]byte) {
		name := accession + "_2.fastq.gz"
		files[name] = shortenReads(files[name])
	}
}

func goldenCases() []goldenCase {
	return []goldenCase{
		{"verified", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "sample_R1.fastq", fastq("S", 20))
			put(t, dir, "sample_R2.fastq", mate2("S", 20))
			return checkRun([]string{dir}, nil)
		}},
		{"mates-reordered", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "sample_R1.fastq", fastq("S", 20))
			second := bytes.SplitAfter(mate2("S", 20), []byte("\n"))
			for k := 0; k < 4; k++ {
				second[4*7+k], second[4*12+k] = second[4*12+k], second[4*7+k]
			}
			put(t, dir, "sample_R2.fastq", bytes.Join(second, nil))
			return checkRun([]string{dir}, nil)
		}},
		{"mate-collapsed", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "sample_R1.fastq", fastqOfLength("S", 20, 125))
			put(t, dir, "sample_R2.fastq", fastqOfLength("S", 20, 1))
			return checkRun([]string{dir}, nil)
		}},
		{"source-verified", sourceCase("DRR021374", nil, nil)},
		{"source-link", sourceFlagCase("DRR021374", "https://www.ebi.ac.uk/ena/browser/view/DRR021374", nil, nil)},
		{"source-deduced", sourceFlagCase("DRR021374", "ena", nil, nil)},
		{"list-missing-line", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "sample_R1.fastq", fastq("S", 20))
			put(t, dir, "sample_R2.fastq", mate2("S", 20))
			list := put(t, dir, "files.txt", []byte("# my run\nsample_R1.fastq\nsample_R3.fastq\nsample_R2.fastq\n"))
			return checkRun([]string{"--files-from", list}, nil)
		}},
		{"sra-archive", func(t *testing.T, dir string) goldenRun {
			path := put(t, dir, "SRR10663037.sra", append([]byte("NCBI.sra"), make([]byte, 64)...))
			return checkRun([]string{path}, nil)
		}},
		{"blocking", sourceCase("DRR021374", shortenSecondMate("DRR021374"), nil)},
		{"advisory", sourceCase("ERR5060520", nil, nil)},
		{"study", func(t *testing.T, dir string) goldenRun {
			first, second := specOf(t, "DRR021374"), specOf(t, "ERR12477684")
			files := syntheticRun(first)
			files["DRR021374_2.fastq.gz"] = shortenReads(files["DRR021374_2.fastq.gz"])
			for name, data := range syntheticRun(second) {
				files[name] = data
			}
			writeDecompressed(t, dir, files)
			rows := strings.SplitN(string(recorded(t, "ERR12477684")), "\n", 2)[1]
			body := append(recorded(t, "DRR021374"), []byte(rows)...)
			return checkRun([]string{"--source", "ena:PRJDB0001", dir}, &fakeTransport{body: body})
		}},
		{"not-declared", sourceCase("DRR021374", nil, func(t *testing.T, body []byte) []byte {
			return setField(t, body, "read_count", to(""))
		})},
		{"unreadable", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "good.fastq", fastq("S", 10))
			locked := put(t, dir, "locked.fastq", fastq("L", 10))
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(locked, 0o644) })
			return checkRun([]string{dir}, nil)
		}},
		{"samplesheet-swapped", func(t *testing.T, dir string) goldenRun {
			putMates(t, dir, "a", "AAA", 10, ".fastq", false)
			putMates(t, dir, "b", "BBB", 10, ".fastq", false)
			sheet := put(t, dir, "samples.csv", []byte("sample,fastq_1,fastq_2,strandedness\n"+
				"A,a_R1.fastq,b_R2.fastq,auto\n"+
				"B,b_R1.fastq,a_R2.fastq,auto\n"))
			return checkRun([]string{"--samplesheet", sheet}, nil)
		}},
		{"samplesheet-source", func(t *testing.T, dir string) goldenRun {
			writeDecompressed(t, dir, syntheticRun(specOf(t, "DRR021374")))
			sheet := put(t, dir, "samples.csv", []byte("sample,fastq_1,fastq_2\nS,DRR021374_1.fastq,DRR021374_2.fastq\n"))
			return checkRun([]string{"--samplesheet", sheet, "--source", "ena"}, &fakeTransport{body: recorded(t, "DRR021374")})
		}},
		{"samplesheet-source-swapped", func(t *testing.T, dir string) goldenRun {
			files := syntheticRun(specOf(t, "DRR021374"))
			for name, data := range syntheticRun(specOf(t, "ERR12477684")) {
				files[name] = data
			}
			files["ERR12477684_2.fastq.gz"] = bytes.ReplaceAll(files["ERR12477684_2.fastq.gz"], []byte("F"), []byte("I"))
			writeDecompressed(t, dir, files)
			rows := strings.SplitN(string(recorded(t, "ERR12477684")), "\n", 2)[1]
			body := append(recorded(t, "DRR021374"), []byte(rows)...)
			sheet := put(t, dir, "samples.csv", []byte("sample,fastq_1,fastq_2\n"+
				"A,DRR021374_1.fastq,ERR12477684_2.fastq\n"+
				"B,ERR12477684_1.fastq,DRR021374_2.fastq\n"))
			return checkRun([]string{"--samplesheet", sheet, "--source", "ena:PRJDB0001"}, &fakeTransport{body: body})
		}},
		{"lock-verified", lockCase(nil, "")},
		{"lock-other-file", lockCase(func(t *testing.T, dir string) {
			put(t, dir, "annotation.gtf", []byte(cliGencodeHeader+"chr1"+strings.Replace(cliGencodeGene, "DDX11L2", "DDX11L1", 1)))
			if err := os.Remove(filepath.Join(dir, "sample_R2.fastq")); err != nil {
				t.Fatal(err)
			}
		}, "")},
		{"lock-edited", lockCase(nil, " reads=20 bases=200\nsample_R2")},
		{"md5sum-files-given", md5Case(func(t *testing.T, run string) []string { return []string{run} })},
		{"md5sum-whole-list", md5Case(func(t *testing.T, run string) []string {
			put(t, run, "CRR900001.sra", []byte("NCBI.sra"))
			return nil
		})},
		{"md5sum-another-file", md5Case(func(t *testing.T, run string) []string {
			put(t, run, "CRR900001_r2.fastq", mate2("S", 21))
			return nil
		})},
		{"md5sum-file-without-a-line", md5Case(func(t *testing.T, run string) []string {
			put(t, run, "extra.fa", []byte(cliFasta))
			return []string{run}
		})},
		{"identify-fasta", func(t *testing.T, dir string) goldenRun {
			known := put(t, dir, "known.fa", []byte(cliFasta))
			return identifyRun(cliReferences, []string{known})
		}},
		{"identify-gtf-declared", func(t *testing.T, dir string) goldenRun {
			declared := put(t, dir, "declared.gtf", []byte(cliGencodeHeader+"chr1"+cliGencodeGene))
			return identifyRun(identity.Table{}, []string{declared})
		}},
		{"identify-gtf-conflict", func(t *testing.T, dir string) goldenRun {
			conflict := put(t, dir, "conflict.gtf", []byte(cliGencodeHeader+"1"+cliGencodeGene))
			return identifyRun(identity.Table{}, []string{conflict})
		}},
		{"identify-gtf-checksum", func(t *testing.T, dir string) goldenRun {
			data := []byte(cliGencodeHeader + "chr1" + cliGencodeGene)
			path := put(t, dir, "annotation.gtf", data)
			sum := md5.Sum(data)
			table := identity.Table{Checksums: []identity.Checksum{{
				Label: "GENCODE human 44", Asset: "gencode.v44.annotation.gtf", MD5: hex.EncodeToString(sum[:]),
				Origin: "https://example.org/MD5SUMS", Retrieved: "2026-10-31",
			}}}
			return identifyRun(table, []string{path})
		}},
		{"identify-entries", func(t *testing.T, dir string) goldenRun {
			return identifyRun(identity.Table{}, []string{put(t, dir, "4hhb.cif", []byte(cliCIF)), put(t, dir, "4hhb.pdb", []byte(cliPDB))})
		}},
		{"compat-fits", compatCase("annotation.gtf", "genome.fa", "genome.fa.fai")},
		{"compat-does-not-fit", compatCase("genome.fa", "ensembl.vcf", "older.vcf", "peaks.bed", "annotation.gtf")},
		{"compat-without-coordinates", compatCase("genome.fa", "reads.fastq")},
		{"compat-unreadable", compatCase("genome.fa", "gone.bam")},
		{"attest-conforms", attestCase(nil)},
		{"attest-does-not-conform", attestCase(func(t *testing.T, dir string, m *manifest.Manifest) {
			put(t, dir, "reads/sample_R1.fastq", fastq("S", 19))
			damaged := bytes.Repeat([]byte("BAM\x01"), 3*facts.GroupSize/4+1)
			damaged[7], damaged[2*facts.GroupSize] = 'X', 'X'
			put(t, dir, "aligned.bam", damaged)
			m.Files = append(m.Files, heldAs(t, dir, "gone.fastq", "verified", fastq("G", 1)), heldAs(t, dir, "late.fastq", "unverified", nil))
			if err := os.Remove(filepath.Join(dir, "gone.fastq")); err != nil {
				t.Fatal(err)
			}
		})},
		{"attest-nothing", attestCase(func(t *testing.T, dir string, m *manifest.Manifest) { m.Files = []manifest.File{} })},
		{"attest-without-a-run", attestCase(func(t *testing.T, dir string, m *manifest.Manifest) {
			m.LeftOut = []manifest.LeftOut{
				{Experiment: "PRJEB0001", Run: "SRR0000002", Reason: "suppressed by the archive"},
				{Experiment: "PRJEB0001", File: secret.NewName("sample_R3.fastq"), Reason: "the source no longer declares it"},
			}
		})},
		{"attest-part-of-a-study", attestCase(func(t *testing.T, dir string, m *manifest.Manifest) {
			m.Incomplete = []manifest.Shortfall{
				{Experiment: "PRJEB0001", Reason: "not every declared file is downloaded"},
				{Experiment: "EGAD1", Reason: "no source has declared how many files the experiment has"},
			}
		})},
		{"attest-with-signals", attestCase(func(t *testing.T, dir string, m *manifest.Manifest) {
			m.Files[0].Signals = []manifest.Signal{{Signal: "suspect", Source: "outlier:mapped_rate"}, {Signal: "identity_confirmed", Source: "somalier"}}
			m.Files[1].Signals = []manifest.Signal{{Signal: "identity_confirmed", Source: "somalier"}}
			m.Files[2].Signals = []manifest.Signal{{Signal: "identity_confirmed", Source: "somalier"}}
			put(t, dir, "aligned.bam", []byte("another file"))
		})},
		{"identify-list-missing-line", func(t *testing.T, dir string) goldenRun {
			put(t, dir, "known.fa", []byte(cliFasta))
			list := put(t, dir, "refs.txt", []byte("# references\nknown.fa\ngone.fa\nknown.fa\n"))
			return identifyRun(cliReferences, []string{"--files-from", list})
		}},
	}
}

func normalized(out, dir string) string {
	return strings.ReplaceAll(out, dir, "<dir>")
}

func goldenFile(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden file missing: %v", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden file; run with -update and review the diff\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func TestJSONGolden(t *testing.T) {
	for _, c := range goldenCases() {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			code, out := c.prepare(t, dir)("--json")
			goldenFile(t, filepath.Join("json", c.name+".json"), normalized(out, dir))
			goldenFile(t, filepath.Join("json", c.name+".exit"), strconv.Itoa(code)+"\n")
		})
	}
}

var elapsedPattern = regexp.MustCompile(`(?m)( · )(\d+ ms|\d+\.\d s|\d+ m \d{2} s|\d+ h \d{2} m)(\x1b\[0m)?$`)

func normalizedText(out, dir string) string {
	return elapsedPattern.ReplaceAllString(normalized(out, dir), "${1}<time>${3}")
}

func TestTextGolden(t *testing.T) {
	for _, c := range goldenCases() {
		for _, mode := range []string{"never", "always"} {
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				code, out := c.prepare(t, dir)("--color=" + mode)
				suffix := map[string]string{"never": "plain", "always": "color"}[mode]
				goldenFile(t, filepath.Join("text", c.name+"."+suffix+".txt"), normalizedText(out, dir))
				goldenFile(t, filepath.Join("text", c.name+".exit"), strconv.Itoa(code)+"\n")
			})
		}
	}
}

type usageCase struct {
	name    string
	prepare func(t *testing.T, dir string) []string
}

func usageCases() []usageCase {
	return []usageCase{
		{"deduce-two-runs", func(t *testing.T, dir string) []string {
			writeDecompressed(t, dir, syntheticRun(specOf(t, "DRR021374")))
			writeDecompressed(t, dir, syntheticRun(specOf(t, "ERR12477684")))
			return []string{"check", "--source", "ena", dir}
		}},
		{"deduce-from-a-study-file-name", func(t *testing.T, dir string) []string {
			path := put(t, dir, "PRJDB0001_1.fastq", fastq("S", 5))
			return []string{"check", "--source", "ena", path}
		}},
		{"link-not-ena", func(t *testing.T, dir string) []string {
			path := put(t, dir, "a.fastq", fastq("S", 5))
			return []string{"check", "--source", "https://www.ncbi.nlm.nih.gov/sra/SRR10663037", path}
		}},
		{"link-without-accession", func(t *testing.T, dir string) []string {
			path := put(t, dir, "a.fastq", fastq("S", 5))
			return []string{"check", "--source", "https://www.ebi.ac.uk/ena/browser/home", path}
		}},
		{"unknown-flag", func(t *testing.T, dir string) []string {
			return []string{"check", "--sorce", "ena", dir}
		}},
		{"no-path", func(t *testing.T, dir string) []string {
			return []string{"check"}
		}},
		{"xlsx-as-samplesheet", func(t *testing.T, dir string) []string {
			sheet := put(t, dir, "samples.xlsx", append([]byte("PK\x03\x04"), make([]byte, 64)...))
			return []string{"check", "--samplesheet", sheet}
		}},
		{"files-from-with-samplesheet", func(t *testing.T, dir string) []string {
			list := put(t, dir, "files.txt", []byte("a.fastq\n"))
			sheet := put(t, dir, "samples.csv", []byte("sample,fastq_1,fastq_2\nA,a.fastq,\n"))
			return []string{"check", "--files-from", list, "--samplesheet", sheet}
		}},
		{"lock-with-a-merge-conflict", func(t *testing.T, dir string) []string {
			lock := put(t, dir, "colligo.lock", []byte("colligo-lock 1\n<<<<<<< HEAD\n"))
			return []string{"check", "--lock", lock}
		}},
		{"lock-of-a-newer-colligo", func(t *testing.T, dir string) []string {
			lock := put(t, dir, "colligo.lock", []byte("colligo-lock 2\n"))
			return []string{"check", "--lock", lock}
		}},
		{"lock-outside-the-root", func(t *testing.T, dir string) []string {
			path := put(t, dir, "a.fastq", fastq("S", 5))
			return []string{"lock", "--root", filepath.Join(dir, "elsewhere"), "--out", filepath.Join(dir, "colligo.lock"), path}
		}},
		{"lock-over-another-file", func(t *testing.T, dir string) []string {
			path := put(t, dir, "a.fastq", fastq("S", 5))
			return []string{"lock", "--out", path, path}
		}},
		{"attest-without-a-manifest", func(t *testing.T, dir string) []string {
			return []string{"attest", "--root", dir}
		}},
		{"attest-with-a-path", func(t *testing.T, dir string) []string {
			return []string{"attest", "study.json"}
		}},
		{"attest-with-another-document", func(t *testing.T, dir string) []string {
			report := put(t, dir, "report.json", []byte(`{"schema_version":1,"files":[],"exit_code":0}`))
			return []string{"attest", "--manifest", report}
		}},
		{"attest-without-the-folder", func(t *testing.T, dir string) []string {
			attestCase(nil)(t, dir)
			return []string{"attest", "--manifest", filepath.Join(dir, "study.json"), "--root", filepath.Join(dir, "gone")}
		}},
		{"attest-in-a-file", func(t *testing.T, dir string) []string {
			attestCase(nil)(t, dir)
			return []string{"attest", "--manifest", filepath.Join(dir, "study.json"), "--root", filepath.Join(dir, "aligned.bam")}
		}},
		{"identify-files-from-missing-list", func(t *testing.T, dir string) []string {
			return []string{"identify", "--files-from", filepath.Join(dir, "refs.txt")}
		}},
		{"identify-files-from-names-no-file", func(t *testing.T, dir string) []string {
			list := put(t, dir, "refs.txt", []byte("# nothing yet\n\n"))
			return []string{"identify", "--files-from", list}
		}},
	}
}

func TestUsageGolden(t *testing.T) {
	for _, c := range usageCases() {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			args := c.prepare(t, dir)
			var out, errb bytes.Buffer
			code := run(args, &out, &errb)
			if out.Len() != 0 {
				t.Errorf("a usage error wrote to stdout: %q", out.String())
			}
			goldenFile(t, filepath.Join("usage", c.name+".txt"), normalized(errb.String(), dir))
			goldenFile(t, filepath.Join("usage", c.name+".exit"), strconv.Itoa(code)+"\n")
		})
	}
}
