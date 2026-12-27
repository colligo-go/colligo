// Package mutants makes small studies and damages each one on purpose, once for
// every way that docs/TESTING.md §7 lists in which data goes wrong and no error
// appears. Only tests import it.
package mutants

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/verifier"
)

// When a file went wrong decides what a checksum can tell: the one that its
// source published is of the intact file only in the first case.
const (
	AfterPublication  = "after it was published"
	BeforePublication = "before it was published"
	InUse             = "in how it is used"
	AtTheSourceLater  = "at the source, after the download"
)

// World is a folder of files, with the pairs of FASTQ that are used together,
// and the source that publishes them. Done is the command of colligo that ran
// there before Change, which is what the source did after the download.
type World struct {
	Files   map[string][]byte
	Pairs   [][2]string
	Publish func(*enafake.Server)
	Done    []string
	Change  func(*enafake.Server)
}

func (w World) with(base string, data []byte) World {
	w.Files = maps.Clone(w.Files)
	w.Files[base] = data
	return w
}

// Class is one way in which data goes wrong, which stands for a failure mode of
// docs/RELIABILITY.md. Command finds it, with that exit code and that finding;
// without a finding, colligo says the same of the intact files.
type Class struct {
	Label    string
	Mode     string
	Mutation string
	When     string
	Drawn    bool
	Command  []string
	Exit     int
	Finding  string
	worlds   func(*study) (intact, damaged World)
}

// Worlds makes the study of the class before and after the damage, whose place
// the seed draws when the class is Drawn, with this number of reads a file.
func (c Class) Worlds(seed int64, reads int) (intact, damaged World) {
	return c.worlds(&study{rng: rand.New(rand.NewSource(seed)), reads: reads})
}

const (
	project = "PRJEB0001"
	first   = "SRR0000001"
	second  = "SRR0000002"
	mateOne = "_1.fastq.gz"
	mateTwo = "_2.fastq.gz"

	publicStudy = "[study]\nname = \"mutants\"\ndb = \"study.db\"\n\n[sources.ena]\nclassification = \"public\"\n\n[sources.gencode]\nclassification = \"public\"\n"
)

var (
	againstTheSource = []string{"check", "--source", "ena:" + first, "."}
	bySamplesheet    = []string{"check", "--samplesheet", "samplesheet.csv"}
)

// Classes lists every class, in the order of docs/TESTING.md §7.
func Classes() []Class {
	return []Class{
		{"truncate", "M4", "the file is cut at any byte", AfterPublication, true,
			againstTheSource, verifier.ExitFatal, "checksum_mismatch", afterPublication((*study).cut)},
		{"truncate-record", "M6, M15", "the last read of both files is gone, and each file is well formed", BeforePublication, false,
			againstTheSource, verifier.ExitIncomplete, "count_mismatch", beforePublication(func(s *study, one, two fastq) (fastq, fastq) {
				return one[:len(one)-1], two[:len(two)-1]
			})},
		{"html-body", "M3", "an error page of the server, under the name of the file", AfterPublication, false,
			[]string{"check", "."}, verifier.ExitFatal, "html_body", afterPublication(func(*study, []byte) []byte { return []byte(errorPage) })},
		{"flip-byte", "disk", "one byte of the file is another", AfterPublication, true,
			againstTheSource, verifier.ExitFatal, "checksum_mismatch", afterPublication((*study).flip)},
		{"shift", "disk", "bytes are inserted in the middle, or missing from it", AfterPublication, true,
			againstTheSource, verifier.ExitFatal, "checksum_mismatch", afterPublication((*study).shift)},
		{"short-mate", "M15", "every read of file 2 has one base", BeforePublication, false,
			againstTheSource, verifier.ExitIncomplete, "count_mismatch", beforePublication(func(s *study, one, two fastq) (fastq, fastq) {
				return one, s.fastq(first, 2, 1)
			})},
		{"pair-desync", "M5", "one read is missing from file 2 alone", BeforePublication, true,
			[]string{"check", "."}, verifier.ExitIncomplete, "pair_count", ofThePair(func(s *study, two fastq) fastq {
				at := s.rng.Intn(len(two))
				return slices.Delete(slices.Clone(two), at, at+1)
			})},
		{"pair-swap", "M5", "file 2 is of another sample", InUse, false,
			bySamplesheet, verifier.ExitIncomplete, "pair_ids", swappedPair},
		{"pair-reorder", "M5", "two reads in the middle of file 2 trade places", BeforePublication, true,
			[]string{"check", "."}, verifier.ExitIncomplete, "pair_order", ofThePair(func(s *study, two fastq) fastq {
				out := slices.Clone(two)
				a := 1 + s.rng.Intn(len(two)-3)
				b := a + 1 + s.rng.Intn(len(two)-2-a)
				out[a], out[b] = out[b], out[a]
				return out
			})},
		{"chrom-rename", "M11", "the annotation says 1 where the genome says chr1", InUse, false,
			[]string{"compat", "genome.fa.gz", "annotation.gtf.gz"}, verifier.ExitIncomplete, "NOT COMPATIBLE", renamedChromosomes},
		{"release-swap", "M1", "the annotation is of another release, under the same name", BeforePublication, false,
			[]string{"fetch", "--config", "colligo.toml", "gencode:45"}, verifier.ExitFatal, "it was downloaded as GENCODE 45", anotherRelease},
		{"superseded", "M2", "the source publishes another file, with another checksum, at the same address", AtTheSourceLater, false,
			[]string{"recheck", "--config", "colligo.toml", "--upstream"}, verifier.ExitIncomplete, "the source now declares", (*study).superseded},
		{"suppressed", "M16", "the source withdraws the run", AtTheSourceLater, false,
			againstTheSource, verifier.ExitIncomplete, "source_status", (*study).suppressed},
		{"chemistry-swap", "M17", "the reads are of 10x v2, and the metadata says v3", InUse, false,
			[]string{"fetch", "--config", "colligo.toml", project}, verifier.ExitIncomplete, "chemistry_mismatch", anotherChemistry},
		{"matrix-colswap", "M18", "two columns of a count matrix trade names", BeforePublication, false,
			[]string{"check", "counts.tsv"}, verifier.ExitIncomplete, "", swappedColumns},
		{"duplicate-run", "M19", "two accessions have the same content", BeforePublication, false,
			bySamplesheet, verifier.ExitIncomplete, "sheet_shared_file", (*study).duplicated},
	}
}

const errorPage = "<!DOCTYPE html>\n<html><head><title>503 Service Unavailable</title></head><body><h1>Service Unavailable</h1></body></html>\n"

type study struct {
	rng   *rand.Rand
	reads int
}

type fastq [][]byte

func (s *study) fastq(run string, mate, length int) fastq {
	out := make(fastq, s.reads)
	for i := range out {
		out[i] = fmt.Appendf(nil, "@%s.%d %d/%d\n%s\n+\n%s\n", run, i+1, i+1, mate, s.drawn("ACGT", length), s.drawn("FFFF:,#", length))
	}
	return out
}

func (s *study) drawn(letters string, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = letters[s.rng.Intn(len(letters))]
	}
	return out
}

func (s *study) pair(run string) (one, two fastq) {
	return s.fastq(run, 1, 100), s.fastq(run, 2, 100)
}

func (f fastq) gz() []byte { return gz(f...) }

func gz(parts ...[]byte) []byte {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	for _, part := range parts {
		w.Write(part)
	}
	w.Close()
	return b.Bytes()
}

func ofRun(run string, one, two []byte) World {
	return World{
		Files:   map[string][]byte{run + mateOne: one, run + mateTwo: two},
		Pairs:   [][2]string{{run + mateOne, run + mateTwo}},
		Publish: paired(run, one, two),
	}
}

func paired(run string, one, two []byte) func(*enafake.Server) {
	return func(ena *enafake.Server) {
		ena.AddRun(project, run, "PAIRED", enafake.File{Base: run + mateOne, Data: one}, enafake.File{Base: run + mateTwo, Data: two})
	}
}

func afterPublication(damage func(*study, []byte) []byte) func(*study) (World, World) {
	return func(s *study) (World, World) {
		one, two := s.pair(first)
		intact := ofRun(first, one.gz(), two.gz())
		return intact, intact.with(first+mateOne, damage(s, intact.Files[first+mateOne]))
	}
}

func (s *study) cut(raw []byte) []byte { return raw[:1+s.rng.Intn(len(raw)-1)] }

func (s *study) flip(raw []byte) []byte {
	out := bytes.Clone(raw)
	out[s.rng.Intn(len(out))] ^= byte(1 + s.rng.Intn(255))
	return out
}

func (s *study) shift(raw []byte) []byte {
	at, n := 1+s.rng.Intn(len(raw)-65), 1+s.rng.Intn(64)
	if s.rng.Intn(2) == 0 {
		return slices.Concat(raw[:at], raw[at+n:])
	}
	return slices.Concat(raw[:at], s.drawn("\x00\x7f\xff", n), raw[at:])
}

func beforePublication(damage func(s *study, one, two fastq) (fastq, fastq)) func(*study) (World, World) {
	return func(s *study) (World, World) {
		one, two := s.pair(first)
		intact := ofRun(first, one.gz(), two.gz())
		lessOne, lessTwo := damage(s, one, two)
		damaged := ofRun(first, lessOne.gz(), lessTwo.gz())
		publish := damaged.Publish
		damaged.Publish = func(ena *enafake.Server) {
			publish(ena)
			ena.Declare(first, "read_count", fmt.Sprint(len(one)))
			ena.Declare(first, "base_count", fmt.Sprint(100*(len(one)+len(two))))
		}
		return intact, damaged
	}
}

func ofThePair(damage func(*study, fastq) fastq) func(*study) (World, World) {
	return func(s *study) (World, World) {
		one, two := s.pair(first)
		intact := ofRun(first, one.gz(), two.gz())
		return intact, ofRun(first, intact.Files[first+mateOne], damage(s, two).gz())
	}
}

func (s *study) ofTwoRuns(a, b World) World {
	w := World{Files: maps.Clone(a.Files), Pairs: slices.Concat(a.Pairs, b.Pairs), Publish: func(ena *enafake.Server) {
		a.Publish(ena)
		b.Publish(ena)
	}}
	maps.Copy(w.Files, b.Files)
	return w.listed()
}

func (w World) listed() World {
	var sheet bytes.Buffer
	sheet.WriteString("sample,fastq_1,fastq_2,strandedness\n")
	for i, pair := range w.Pairs {
		fmt.Fprintf(&sheet, "sample%d,%s,%s,auto\n", i+1, pair[0], pair[1])
	}
	return w.with("samplesheet.csv", sheet.Bytes())
}

func (s *study) two() (a, b World) {
	one, two := s.pair(first)
	other, itsMate := s.pair(second)
	return ofRun(first, one.gz(), two.gz()), ofRun(second, other.gz(), itsMate.gz())
}

func swappedPair(s *study) (World, World) {
	intact := s.ofTwoRuns(s.two())
	damaged := intact
	damaged.Pairs = [][2]string{{first + mateOne, second + mateTwo}, {second + mateOne, first + mateTwo}}
	return intact, damaged.listed()
}

func (s *study) duplicated() (World, World) {
	a, b := s.two()
	one, two := a.Files[first+mateOne], a.Files[first+mateTwo]
	return s.ofTwoRuns(a, b), s.ofTwoRuns(a, ofRun(second, one, two))
}

func (s *study) superseded() (World, World) {
	one, two := s.pair(first)
	other := s.fastq(first, 1, 100).gz()
	intact := ofRun(first, one.gz(), two.gz()).with("colligo.toml", []byte(publicStudy))
	intact.Done = []string{"fetch", "--config", "colligo.toml", "ena:" + project}
	damaged := intact
	damaged.Change = func(ena *enafake.Server) { ena.Swap(first, first+mateOne, other) }
	return intact, damaged
}

func (s *study) suppressed() (World, World) {
	one, two := s.pair(first)
	intact := ofRun(first, one.gz(), two.gz())
	damaged := intact
	damaged.Change = func(ena *enafake.Server) { ena.Withdraw(first, "suppressed") }
	return intact, damaged
}

func anotherChemistry(s *study) (World, World) {
	conf := []byte(publicStudy + "\n[experiments." + project + "]\ntype = \"singlecell\"\nchemistry = \"SC3Pv3\"\n")
	transcript := s.fastq(first, 2, 91).gz()
	return ofRun(first, s.fastq(first, 1, 28).gz(), transcript).with("colligo.toml", conf),
		ofRun(first, s.fastq(first, 1, 26).gz(), transcript).with("colligo.toml", conf)
}

var chromosomes = []string{"chr1", "chr2", "chrX"}

func (s *study) genome() []byte {
	var b bytes.Buffer
	for _, chromosome := range chromosomes {
		fmt.Fprintf(&b, ">%s\n", chromosome)
		for range max(s.reads/len(chromosomes), 1) {
			fmt.Fprintf(&b, "%s\n", s.drawn("ACGT", 60))
		}
	}
	return b.Bytes()
}

func (s *study) annotation(release, ensembl int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "##description: evidence-based annotation of the human genome (GRCh38), version %d (Ensembl %d)\n##provider: GENCODE\n", release, ensembl)
	for _, chromosome := range chromosomes {
		for i := range max(s.reads/len(chromosomes), 1) {
			fmt.Fprintf(&b, "%s\tHAVANA\tgene\t%d\t%d\t.\t+\t.\tgene_id \"ENSG%s\";\n", chromosome, 60*i+1, 60*i+50, s.drawn("0123456789", 11))
		}
	}
	return b.Bytes()
}

func renamedChromosomes(s *study) (World, World) {
	annotation := s.annotation(44, 110)
	intact := World{Files: map[string][]byte{"genome.fa.gz": gz(s.genome()), "annotation.gtf.gz": gz(annotation)}}
	return intact, intact.with("annotation.gtf.gz", gz(bytes.ReplaceAll(annotation, []byte("\nchr"), []byte("\n"))))
}

func anotherRelease(s *study) (World, World) {
	genome := gz(s.genome())
	of := func(annotation []byte) World {
		release := enafake.Release{"gencode.v45.annotation.gtf.gz": gz(annotation), "GRCh38.primary_assembly.genome.fa.gz": genome}
		return World{Files: maps.Clone(release), Publish: func(ena *enafake.Server) { ena.Host("ftp.ebi.ac.uk", release) }}.with("colligo.toml", []byte(publicStudy))
	}
	return of(s.annotation(45, 111)), of(s.annotation(46, 112))
}

func swappedColumns(s *study) (World, World) {
	columns := []string{"gene", "GSM0000001", "GSM0000002", "GSM0000003", "GSM0000004"}
	var counts bytes.Buffer
	for i := range s.reads {
		fmt.Fprintf(&counts, "ENSG%011d\t%d\t%d\t%d\t%d\n", i, s.rng.Intn(900), s.rng.Intn(900), s.rng.Intn(900), s.rng.Intn(900))
	}
	under := func(columns []string) World {
		return World{Files: map[string][]byte{"counts.tsv": append([]byte(strings.Join(columns, "\t")+"\n"), counts.Bytes()...)}}
	}
	intact := under(columns)
	columns[2], columns[3] = columns[3], columns[2]
	return intact, under(columns)
}
