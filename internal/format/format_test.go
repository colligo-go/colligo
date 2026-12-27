package format

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
)

func extract(t *testing.T, v FormatValidator, data string, chunk int) map[string]json.RawMessage {
	t.Helper()
	e := v.NewExtractor()
	for len(data) > 0 {
		n := min(chunk, len(data))
		if _, err := e.Write([]byte(data[:n])); err != nil {
			t.Fatal(err)
		}
		data = data[n:]
	}
	facts, err := e.Finish()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]json.RawMessage{}
	for _, f := range facts {
		out[f.Kind] = f.Value
	}
	return out
}

func structureOf(t *testing.T, facts map[string]json.RawMessage) structureValue {
	t.Helper()
	var s structureValue
	if err := json.Unmarshal(facts["structure"], &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func fastq(records int, seq string) string {
	var b strings.Builder
	for i := 0; i < records; i++ {
		fmt.Fprintf(&b, "@read%d/1 extra\n%s\n+\n%s\n", i, seq, strings.Repeat("I", len(seq)))
	}
	return b.String()
}

func TestFastqValid(t *testing.T) {
	data := fastq(10, "ACGTACGT")
	for _, chunk := range []int{1, 3, 7, 4096} {
		facts := extract(t, fastqValidator{}, data, chunk)
		if s := structureOf(t, facts); !s.Valid {
			t.Fatalf("chunk %d: %+v", chunk, s)
		}
		var rec recordsValue
		if err := json.Unmarshal(facts["records"], &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Records != 10 || rec.Bases != 80 || rec.Lengths[8] != 10 {
			t.Fatalf("chunk %d: records = %+v", chunk, rec)
		}
		var ends readEndsValue
		if err := json.Unmarshal(facts["read_ends"], &ends); err != nil {
			t.Fatal(err)
		}
		if ends.First != "read0" || ends.Last != "read9" {
			t.Fatalf("chunk %d: ends = %+v", chunk, ends)
		}
	}
}

func TestFastqDetectsStructuralProblems(t *testing.T) {
	good := fastq(3, "ACGT")
	cases := map[string]string{
		"truncated mid-line":      good[:len(good)-3],
		"truncated at line break": good[:strings.LastIndex(strings.TrimSuffix(good, "\n"), "\n")+1],
		"quality too short":       "@r\nACGT\n+\nIII\n",
		"bad header":              "r\nACGT\n+\nIIII\n",
		"bad separator":           "@r\nACGT\nx\nIIII\n",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			s := structureOf(t, extract(t, fastqValidator{}, data, 5))
			if s.Valid {
				t.Fatal("not detected")
			}
			if s.Reason == "" {
				t.Fatal("no reason")
			}
		})
	}
}

func TestFastqPairSuffixStripped(t *testing.T) {
	for _, header := range []string{"@SRR1.1/1", "@SRR1.1 1:N:0:ATCACG", "@SRR1.1 1 length=4"} {
		facts := extract(t, fastqValidator{}, header+"\nACGT\n+\nIIII\n", 3)
		var ends readEndsValue
		if err := json.Unmarshal(facts["read_ends"], &ends); err != nil {
			t.Fatal(err)
		}
		if ends.First != "SRR1.1" {
			t.Errorf("%q -> %q", header, ends.First)
		}
	}
}

func TestFastqZeroAllocationsPerRecord(t *testing.T) {
	e := newFastqExtractor()
	block := []byte(fastq(1000, strings.Repeat("ACGT", 25)))
	if _, err := e.Write(block); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(50, func() { e.Write(block) })
	if allocs != 0 {
		t.Fatalf("allocs per Write of 1000 records = %v, want 0", allocs)
	}
}

func TestFastqRecordSplitAcrossWritesIsZeroAlloc(t *testing.T) {
	e := newFastqExtractor()
	data := []byte(fastq(200, strings.Repeat("ACGT", 25)))
	writeAll := func() {
		for off := 0; off < len(data); off += 97 {
			e.Write(data[off:min(off+97, len(data))])
		}
	}
	writeAll()
	if allocs := testing.AllocsPerRun(20, writeAll); allocs != 0 {
		t.Fatalf("allocs = %v, want 0", allocs)
	}
}

func TestFasta(t *testing.T) {
	good := ">chr1 desc\nACGT\nAC\n>chr2\nGG\n"
	facts := extract(t, fastaValidator{}, good, 4)
	if !structureOf(t, facts).Valid {
		t.Fatal("valid fasta rejected")
	}
	var names seqNamesValue
	if err := json.Unmarshal(facts["seq_names"], &names); err != nil {
		t.Fatal(err)
	}
	if names.Convention != ConventionUCSC || len(names.Names) != 2 {
		t.Fatalf("%+v", names)
	}
	for _, bad := range []string{">chr1", "ACGT\n", ">\nAC\n", ""} {
		if structureOf(t, extract(t, fastaValidator{}, bad, 3)).Valid {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestGTF(t *testing.T) {
	line := "1\tsrc\tgene\t1\t10\t.\t+\t.\tgene_id \"g\";\n"
	good := "#!genome-build X\n" + line + line
	facts := extract(t, gtfValidator{}, good, 6)
	if !structureOf(t, facts).Valid {
		t.Fatal("valid gtf rejected")
	}
	var names seqNamesValue
	if err := json.Unmarshal(facts["seq_names"], &names); err != nil {
		t.Fatal(err)
	}
	if names.Convention != ConventionEnsembl {
		t.Fatalf("%+v", names)
	}
	for _, bad := range []string{line + line[:len(line)-20], line + "1\tonly\tthree\n", line + "x\ty\n", ">chr1\nACGT\n"} {
		if structureOf(t, extract(t, gtfValidator{}, bad, 6)).Valid {
			t.Errorf("%q accepted", bad)
		}
	}
}

func bgzfBlock(t testing.TB, payload []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Extra = []byte{'B', 'C', 2, 0, 0, 0}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	binary.LittleEndian.PutUint16(raw[16:], uint16(len(raw)-1))
	return raw
}

func bgzfBlocks(t testing.TB, n int) []byte {
	t.Helper()
	var out []byte
	for i := 0; i < n; i++ {
		out = append(out, bgzfBlock(t, bytes.Repeat([]byte{byte(i)}, 40))...)
	}
	return out
}

func TestContainerBgzfRecordsTheEOFBlockWithoutRequiringIt(t *testing.T) {
	v := bgzfValidator{}
	for _, withEOF := range []bool{true, false} {
		e := v.NewExtractor()
		e.Write(bgzfBlocks(t, 3))
		if withEOF {
			e.Write(BGZFEOFBlock())
		}
		facts, err := e.Finish()
		if err != nil {
			t.Fatal(err)
		}
		var s containerValue
		if err := json.Unmarshal(facts[0].Value, &s); err != nil {
			t.Fatal(err)
		}
		if !s.Valid || s.EOFBlock == nil || *s.EOFBlock != withEOF {
			t.Errorf("withEOF=%v: %s", withEOF, facts[0].Value)
		}
	}
}

func TestPlainGzipCarriesNoEOFBlockField(t *testing.T) {
	e := gzipValidator{}.NewExtractor()
	e.Write([]byte{0x1f, 0x8b})
	facts, err := e.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(facts[0].Value), "eof_block") {
		t.Errorf("a plain gzip has no BGZF end-of-file block to report: %s", facts[0].Value)
	}
}

func TestContainerPayloadError(t *testing.T) {
	e := gzipValidator{}.NewExtractor()
	e.(PayloadReporter).ReportPayload(10, 5, fmt.Errorf("unexpected EOF"))
	facts, _ := e.Finish()
	var s structureValue
	json.Unmarshal(facts[0].Value, &s)
	if s.Valid || s.Reason != "unexpected EOF" || s.Offset != 10 {
		t.Fatalf("%+v", s)
	}
}

func TestDetection(t *testing.T) {
	if DetectContainer([]byte{0x1f, 0x8b, 8, 0}) != ContainerGzip {
		t.Error("gzip")
	}
	bgzfHead := []byte{0x1f, 0x8b, 8, 4, 0, 0, 0, 0, 0, 0xff, 6, 0, 'B', 'C', 2, 0, 0x1b, 0}
	if DetectContainer(bgzfHead) != ContainerBgzf {
		t.Error("bgzf")
	}
	if DetectContainer([]byte("<html>")) != ContainerNone {
		t.Error("none")
	}
	for content, want := range map[string]string{
		"@r\nA\n+\nI\n":   ContentFastq,
		">s\nAC\n":        ContentFasta,
		"<!DOCTYPE html>": ContentHTML,
		"  <html>":        ContentHTML,
		"random":          ContentUnknown,
		"":                ContentUnknown,

		"1\tensembl\tgene\t11869\t14409\t.\t+\t.\tgene_id \"E\";\n":                               ContentGTF,
		"chr1\tx\texon\t1\t9\t0.5\t.\t0\n":                                                        ContentGTF,
		"# stringtie -o a.gtf\n\nchr1\tStringTie\ttranscript\t1\t9\t1000\t-\t.\tgene_id \"S\";\n": ContentGTF,
		"##gff-version 3\n":            ContentGTF,
		"#gtf-version 2.2\n":           ContentGTF,
		"#!genome-build GRCh38.p14\n":  ContentGTF,
		"##description: evidence\n":    ContentGTF,
		"# a\n##provider: GENCODE\r\n": ContentGTF,

		entryCIF: ContentCIF,
		"#---\n#$Date: 2016-03-24 $\n\ndata_4500000\r\nloop_\r\n_publ_author_name\r\n": ContentCIF,
		"DATA_x\nSAVE_y\n":                         ContentCIF,
		"data_mmcif.dic\n\n\n_datablock.id a\n":    ContentCIF,
		"data_a\ndata_b\n":                         ContentCIF,
		"data_4HHB":                                ContentUnknown,
		"data_id\tvalue\n_a\n":                     ContentUnknown,
		"data_id\nfirst line of a table\n":         ContentUnknown,
		"_entry.id 4HHB\n":                         ContentUnknown,
		"#\\#CIF_2.0\ndata_core\n_a 1\n":           ContentUnknown,
		entryPDB:                                   ContentPDB,
		atomsPDB:                                   ContentPDB,
		atomsPDB[:83]:                              ContentPDB,
		"HETATM    1  C   ACE A   1":               ContentPDB,
		"\r\nCRYST1   63.150\r\n\r\nMODEL 1\r\n":   ContentPDB,
		"REMARK of the author\nand another line\n": ContentUnknown,
		"ROOT\nATOM      1  C\n":                   ContentUnknown,

		"@SQ\tSN:chr1\tLN:248956422\n":        ContentSAM,
		"@HD\tVN:1.6\tSO:coordinate\n":        ContentSAM,
		"@SQ1:30:FC\nACGT\n+\nFFFF\n":         ContentFastq,
		"# My project\n\nNotes.\n":            ContentUnknown,
		"# My project":                        ContentUnknown,
		"# " + strings.Repeat("a.gtf ", 1000): ContentGTF,
		"##fileformat=VCFv4.2\n" + strings.Repeat("##contig=<ID=chr1>\n", 400): ContentUnknown,
		"# Program:featureCounts v2.0.1\n":                                     ContentUnknown,
		"##fileformat=VCFv4.2\n##source=x\n#CHROM\tPOS\tID\tREF\tALT\tQUAL\tFILTER\tINFO\tFORMAT\nchr1\t10\t.\tA\tT\t50\tPASS\t.\tGT\n": ContentUnknown,
		"chr1\t100\t200\tpeak1\t7\t.\t3.1\t9.2\t6.0\n":      ContentUnknown,
		"chr1\t100\t200\t1\t7\t+\t100\t200\t255,0,0\n":      ContentUnknown,
		"gene\tchr\tstart\tend\tlen\tscore\tstrand\ta\tb\n": ContentUnknown,
	} {
		if got := DetectContent([]byte(content)); got != want {
			t.Errorf("%q: got %s want %s", content, got, want)
		}
	}
}

func TestFromNameAndPairKey(t *testing.T) {
	c, f := FromName(secret.NewName("dir/x.fastq.gz"))
	if c != ContainerGzip || f != ContentFastq {
		t.Errorf("%s %s", c, f)
	}
	for name, want := range map[string]string{
		"4hhb.cif": "none cif", "pdb_00004hhb_xyz_v4-3.cif.gz": "gzip cif", "model.MMCIF": "none cif", "4hhb.pdb.gz": "gzip pdb",
		"pdb4hhb.ent.gz": "gzip ", "r4hhbsf.ent": "none ", "4hhb.pdb1.gz": "gzip ",
	} {
		if container, content := FromName(secret.NewName(name)); container+" "+content != want {
			t.Errorf("%s: %s %s, want %s", name, container, content, want)
		}
	}
	type want struct {
		mate int
		ok   bool
	}
	cases := map[string]want{
		"a_R1.fastq.gz":            {1, true},
		"a_R2.fastq.gz":            {2, true},
		"SRR2133898_1.fastq.gz":    {1, true},
		"SRR2133898_2.fastq.gz":    {2, true},
		"s.1.fq":                   {1, true},
		"S1_L001_R1_001.fastq.gz":  {1, true},
		"run_00_SA508.R1.fastq.gz": {1, true},
		"run_00_SA508.R2.fastq.gz": {2, true},
		"S1_L001.R2_001.fq.gz":     {2, true},
		"CRR042720_f1.fq.gz":       {1, true},
		"CRR042720_r2.fq.gz":       {2, true},
		"CRR1415354_r1.fastq.gz":   {1, true},
		"CRR042720.fq.gz":          {0, false},
		"CRR042720_f2.fq.gz":       {0, false},
		"heart_r1.fastq.gz":        {0, false},
		"plain.fastq.gz":           {0, false},
		"sample.R3.fastq.gz":       {0, false},
	}
	for name, w := range cases {
		_, mate, ok := PairKey(secret.NewName(name))
		if mate != w.mate || ok != w.ok {
			t.Errorf("%s: %d %v", name, mate, ok)
		}
	}
	s1, _, _ := PairKey(secret.NewName("SRR2133898_1.fastq.gz"))
	s2, _, _ := PairKey(secret.NewName("SRR2133898_2.fastq.gz"))
	if s1 != s2 {
		t.Errorf("stems differ: %q %q", s1, s2)
	}
	r1, _, _ := PairKey(secret.NewName("S1_L001_R1_001.fastq.gz"))
	r2, _, _ := PairKey(secret.NewName("S1_L001_R2_001.fastq.gz"))
	if r1 != r2 {
		t.Errorf("stems differ: %q %q", r1, r2)
	}
	d1, _, _ := PairKey(secret.NewName("run_00_SA508.R1.fastq.gz"))
	d2, _, _ := PairKey(secret.NewName("run_00_SA508.R2.fastq.gz"))
	if d1 != d2 {
		t.Errorf("a dot before R1 and R2 gives different stems: %q %q", d1, d2)
	}
	c1, _, _ := PairKey(secret.NewName("S1.R1_001.fq.gz"))
	c2, _, _ := PairKey(secret.NewName("S1.R2_002.fq.gz"))
	if c1 == c2 {
		t.Errorf("different chunk numbers pair: %q", c1)
	}
	forward, _, _ := PairKey(secret.NewName("CRR042720_f1.fq.gz"))
	for name, same := range map[string]bool{"CRR042720_r2.fq.gz": true, "CRR042720_r1.fq.gz": true, "CRR042721_r2.fq.gz": false} {
		if stem, _, _ := PairKey(secret.NewName(name)); (stem == forward) != same {
			t.Errorf("%s has the stem %q, and CRR042720_f1 has %q", name, stem, forward)
		}
	}
}

func TestRegistry(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range Registry() {
		if seen[v.Version()] {
			t.Errorf("duplicate version %s", v.Version())
		}
		seen[v.Version()] = true
		if !Known(v.Format()) {
			t.Errorf("%s not known", v.Format())
		}
	}
	if Known("nope") || !Unread("nope") || Unread("") || Unread(ContentFastq) {
		t.Error("nope known, or a format that is said to be unread and is read")
	}
	var _ model.Fact
}

func TestAFileIsHeldToTheFormatOfItsNameUnlessNoExtractorReadsWhatItsSourceSays(t *testing.T) {
	for _, c := range []struct{ name, said, want string }{
		{"x.fastq.gz", ContentFastq, ContainerGzip},
		{"x.fastq", ContentFastq, ContentFastq},
		{"x.fa.bgz", "", ContainerBgzf},
		{"x.lib.gz", ContentFasta, ContainerGzip},
		{"x.hmm.gz", "hmm", "hmm"},
		{"x.bam", "bam", "bam"},
		{"x.bam", "", ""},
	} {
		if got := Declared(secret.NewName(c.name), c.said); got != c.want {
			t.Errorf("%s, said to be %q, is held to %q, want %q", c.name, c.said, got, c.want)
		}
	}
}

func TestBGZFTailIsFoundWhateverTheWriteSplit(t *testing.T) {
	body := bgzfBlocks(t, 4)
	full := append(append([]byte{}, body...), BGZFEOFBlock()...)
	eofBlock := func(parts ...[]byte) bool {
		e := bgzfValidator{}.NewExtractor()
		for _, p := range parts {
			e.Write(p)
		}
		facts, err := e.Finish()
		if err != nil {
			t.Fatal(err)
		}
		var s containerValue
		if err := json.Unmarshal(facts[0].Value, &s); err != nil {
			t.Fatal(err)
		}
		if !s.Valid || s.EOFBlock == nil {
			t.Fatalf("whole blocks must be valid and say whether the EOF block is there: %s", facts[0].Value)
		}
		return *s.EOFBlock
	}
	for i := 0; i <= len(full); i++ {
		for j := i; j <= len(full); j += 7 {
			if !eofBlock(full[:i], full[i:j], full[j:]) {
				t.Fatalf("EOF block lost when split at %d and %d", i, j)
			}
		}
	}
	for i := 0; i <= len(body); i += 5 {
		if eofBlock(body[:i], body[i:]) {
			t.Fatalf("an EOF block was seen where there is none (split %d)", i)
		}
	}
}

func TestEndsOnBGZFBlockTellsAWholeLastBlockFromACutOne(t *testing.T) {
	body := bgzfBlocks(t, 4)
	last := bgzfBlock(t, bytes.Repeat([]byte("ACGT"), 300))
	whole := append(append([]byte{}, body...), last...)
	cases := []struct {
		name string
		tail []byte
		want bool
	}{
		{"EOF block at the end", append(append([]byte{}, whole...), BGZFEOFBlock()...), true},
		{"whole last block, no EOF block", whole, true},
		{"only the last block", last, true},
		{"cut inside the last block", whole[:len(whole)-5], false},
		{"cut inside the last header", whole[:len(body)+7], false},
		{"last block with a wrong CRC", withByteFlipped(whole, len(whole)-8), false},
		{"last block with a wrong length", withByteFlipped(whole, len(whole)-1), false},
		{"no block at all", bytes.Repeat([]byte{7}, 300), false},
		{"empty", nil, false},
	}
	for _, tc := range cases {
		if got := EndsOnBGZFBlock(tc.tail); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	big := append(bytes.Repeat([]byte{9}, 3*BGZFMaxBlock), whole...)
	if !EndsOnBGZFBlock(big[len(big)-BGZFMaxBlock:]) {
		t.Error("the last BGZFMaxBlock bytes must be enough")
	}
}

func withByteFlipped(data []byte, at int) []byte {
	out := bytes.Clone(data)
	out[at] ^= 0xff
	return out
}

func TestFastqCRLFCountsBasesWithoutTheCarriageReturn(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&b, "@r%d/1\r\nACGTACGTAC\r\n+\r\nFFFFFFFFFF\r\n", i)
	}
	for _, chunk := range []int{1, 5, 4096} {
		facts := extract(t, fastqValidator{}, b.String(), chunk)
		if !structureOf(t, facts).Valid {
			t.Fatalf("chunk %d: CRLF file rejected", chunk)
		}
		var rec recordsValue
		if err := json.Unmarshal(facts["records"], &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Records != 4 || rec.Bases != 40 || rec.Lengths[10] != 4 {
			t.Fatalf("chunk %d: %+v", chunk, rec)
		}
		var ends readEndsValue
		json.Unmarshal(facts["read_ends"], &ends)
		if ends.Last != "r3" {
			t.Fatalf("chunk %d: ends %+v", chunk, ends)
		}
	}
}

func TestFastaCRLF(t *testing.T) {
	facts := extract(t, fastaValidator{}, ">chr1\r\nACGT\r\nAC\r\n", 3)
	var rec struct {
		Bases int64 `json:"bases"`
	}
	json.Unmarshal(facts["records"], &rec)
	if !structureOf(t, facts).Valid || rec.Bases != 6 {
		t.Fatalf("%+v", rec)
	}
}

func TestOneEnormousLineNeverFillsMemory(t *testing.T) {
	for name, v := range map[string]FormatValidator{"fasta": fastaValidator{}, "fastq": fastqValidator{}, "gtf": gtfValidator{}, "cif": cifValidator{}, "pdb": pdbValidator{}} {
		e := v.NewExtractor()
		first := map[string]string{"fasta": ">chr1\n", "fastq": "@r\n", "gtf": "", "cif": "data_x\n_a ", "pdb": "REMARK "}[name]
		e.Write([]byte(first))
		block := bytes.Repeat([]byte("A"), 1<<20)
		for i := 0; i < 64; i++ {
			e.Write(block)
		}
		var kept int
		switch x := e.(type) {
		case *fastaExtractor:
			kept = cap(x.lines.carry)
		case *fastqExtractor:
			kept = cap(x.lines.carry)
		case *gtfExtractor:
			kept = cap(x.lines.carry)
		case *cifExtractor:
			kept = cap(x.lines.carry)
		case *pdbExtractor:
			kept = cap(x.lines.carry)
		}
		if kept > 2*maxKeptLine {
			t.Errorf("%s: kept %d bytes of a line that has no end", name, kept)
		}
	}
}

func TestFastaOneLineSequenceIsCounted(t *testing.T) {
	e := newFastaExtractor()
	e.Write([]byte(">chr1\n"))
	block := bytes.Repeat([]byte("ACGT"), 1<<18)
	for i := 0; i < 8; i++ {
		e.Write(block)
	}
	e.Write([]byte("\n"))
	facts, err := e.Finish()
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Bases int64 `json:"bases"`
	}
	for _, f := range facts {
		if f.Kind == "records" {
			json.Unmarshal(f.Value, &rec)
		}
	}
	if rec.Bases != 8*int64(len(block)) {
		t.Fatalf("bases = %d", rec.Bases)
	}
}

func TestGTFLineLongerThanTheKeptPrefixIsRejected(t *testing.T) {
	long := "1\tsrc\tgene\t1\t10\t.\t+\t.\t" + strings.Repeat("x", maxKeptLine+10) + "\n"
	if structureOf(t, extract(t, gtfValidator{}, long, 1<<20)).Valid {
		t.Fatal("a feature line whose fields cannot be counted was accepted")
	}
}

func TestLengthHistogramIsBounded(t *testing.T) {
	var b strings.Builder
	const reads = maxLengthBuckets + 500
	for i := 0; i < reads; i++ {
		n := 10 + i
		fmt.Fprintf(&b, "@r%d\n%s\n+\n%s\n", i, strings.Repeat("A", n), strings.Repeat("F", n))
	}
	facts := extract(t, fastqValidator{}, b.String(), 1<<16)
	var rec recordsValue
	if err := json.Unmarshal(facts["records"], &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Records != reads || len(rec.Lengths) != maxLengthBuckets || rec.Overflow != 500 {
		t.Fatalf("records %d buckets %d overflow %d", rec.Records, len(rec.Lengths), rec.Overflow)
	}
}

func TestFastqTrailingBlankLinesAreValidButCounted(t *testing.T) {
	data := fastq(3, "ACGT") + "\n\n"
	for _, chunk := range []int{1, 7, 4096} {
		s := structureOf(t, extract(t, fastqValidator{}, data, chunk))
		if !s.Valid || s.TrailingBlankLines != 2 {
			t.Fatalf("chunk %d: %+v", chunk, s)
		}
	}
	if s := structureOf(t, extract(t, fastqValidator{}, fastq(3, "ACGT"), 7)); s.TrailingBlankLines != 0 {
		t.Fatalf("no blank lines but counted %d", s.TrailingBlankLines)
	}
}

func TestFastqBlankLineInsideIsInvalid(t *testing.T) {
	good := fastq(3, "ACGT")
	for name, data := range map[string]string{
		"between records":  fastq(1, "ACGT") + "\n" + fastq(2, "ACGT"),
		"before the first": "\n" + good,
		"inside a record":  "@r\n\nACGT\n+\nIIII\n",
	} {
		s := structureOf(t, extract(t, fastqValidator{}, data, 5))
		if s.Valid {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFastaSemicolonLinesAreRejected(t *testing.T) {
	for _, data := range []string{">chr1\n;old comment\nACGT\n", ";header comment\n>chr1\nACGT\n"} {
		s := structureOf(t, extract(t, fastaValidator{}, data, 4))
		if s.Valid || !strings.Contains(s.Reason, "';'") {
			t.Errorf("%q: %+v", data, s)
		}
	}
}

func TestTheNamesOfTheArchivesSayWhichMateTheyHold(t *testing.T) {
	for raw, says := range map[string]bool{
		"SRR1_1.fastq.gz": true, "CRR1_f1.fq.gz": true, "ENCFF001RED_2.fastq.gz": true, "patient_R1.fastq.gz": true,
		"patient_1.fastq.gz": false, "ENCFF1_1.fastq.gz": false, "ENCFF001REDx_1.fastq.gz": false, "ENCFF001RED.fastq.gz": false,
	} {
		if got := SaysMate(secret.NewName(raw)); got != says {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

func TestARestrictedNameIsReadByWhatItIsAndNotByWhatItPrints(t *testing.T) {
	for _, raw := range []string{"dir/patient_R1.fastq.gz", "SRR2133898_2.fastq", "patient.1.fq", "CRR2133898_f1.fq.gz", "patient.gtf.gz", "patient.txt"} {
		public, restricted := secret.NewName(raw), secret.RestrictedName(raw, "file-7")
		c1, f1 := FromName(public)
		c2, f2 := FromName(restricted)
		if c1 != c2 || f1 != f2 || SaysMate(public) != SaysMate(restricted) {
			t.Errorf("%s: %s %s, and restricted %s %s", raw, c1, f1, c2, f2)
		}
		s1, n1, ok1 := PairKey(public)
		s2, n2, ok2 := PairKey(restricted)
		m1, _ := MateName(public)
		m2, _ := MateName(restricted)
		if ok1 != ok2 || n1 != n2 || fsaccess.KeyOf(s1.Raw) != fsaccess.KeyOf(s2.Raw) || fsaccess.KeyOf(m1.Raw) != fsaccess.KeyOf(m2.Raw) {
			t.Errorf("%s pairs as %s with %s, and restricted it does not", raw, s1, m1)
		}
		if shown := s2.String() + m2.String(); strings.Contains(shown, "patient") || strings.Contains(shown, "RR2133898") {
			t.Errorf("%s: its pair shows its name: %s", raw, shown)
		}
	}
}

func TestMateName(t *testing.T) {
	for in, want := range map[string]string{
		"a_R1.fastq.gz":        "a_R2.fastq.gz",
		"a_R2.fq":              "a_R1.fq",
		"x_1.fastq":            "x_2.fastq",
		"S1_L001_R1_001.fastq": "S1_L001_R2_001.fastq",
		"d.1.fastq.gz":         "d.2.fastq.gz",
		"s.R1.fastq.gz":        "s.R2.fastq.gz",
		"s.R2_001.fq.gz":       "s.R1_001.fq.gz",
		"CRR042720_f1.fq.gz":   "CRR042720_r2.fq.gz",
		"CRR042720_r1.fq.gz":   "CRR042720_r2.fq.gz",
		"CRR042720_r2.fq.gz":   "CRR042720_f1.fq.gz",
	} {
		got, ok := MateName(secret.NewName("/data/" + in))
		if !ok || got != secret.NewName(want) {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := MateName(secret.NewName("reads.fastq")); ok {
		t.Error("a name without a mate suffix has no mate")
	}
}

func TestStripMateSuffixOnlyKnowsSlashAndFastqDumpReadIDs(t *testing.T) {
	for in, want := range map[string]string{
		"SRR001666.1.1": "SRR001666.1",
		"SRR001666.1.2": "SRR001666.1",
		"ERR12.345.2":   "ERR12.345",
		"DRR7.9.1":      "DRR7.9",
		"SRR1.1/1":      "SRR1.1",
		"SRR1.1":        "SRR1.1",
		"SRR1.2":        "SRR1.2",
		"SRR1.1.3":      "SRR1.1.3",
		"SRR1.1.":       "SRR1.1.",
		"SRR.1.1":       "SRR.1.1",
		"SRR1x.1.1":     "SRR1x.1.1",
		"XRR1.1.1":      "XRR1.1.1",
		"read.1.1":      "read.1.1",
		"1.1":           "1.1",
		".1":            ".1",
		"1":             "1",
		"":              "",
	} {
		if got := string(stripMateSuffix([]byte(in))); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
