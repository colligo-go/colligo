package main

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/mutants"
	"github.com/colligo-go/colligo/internal/verifier"
)

const publishedSums = "published.md5"

type tool struct {
	label   string
	version []string
	over    func(w mutants.World) [][]string
}

func ofEachFile(w mutants.World, args ...string) (commands [][]string) {
	for _, pair := range w.Pairs {
		commands = append(commands, slices.Concat(args, pair[:1]), slices.Concat(args, pair[1:]))
	}
	return commands
}

func ofEachPair(w mutants.World, args ...string) (commands [][]string) {
	for _, pair := range w.Pairs {
		commands = append(commands, slices.Concat(args, pair[:]))
	}
	return commands
}

var iSeq = tool{"iSeq", []string{"iseq", "--version"}, func(w mutants.World) [][]string {
	if w.Pairs == nil {
		return nil
	}
	return [][]string{{"iseq", "-i", "PRJEB0001", "-d", "ena", "-g", "-r", "https", "-Q", "-o", "iseq"}}
}}

var tools = []tool{
	{"`md5sum -c`", []string{"md5sum", "--version"}, func(mutants.World) [][]string {
		return [][]string{{"md5sum", "-c", publishedSums}}
	}},
	{"`gzip -t`", []string{"gzip", "--version"}, func(w mutants.World) (commands [][]string) {
		for _, base := range slices.Sorted(maps.Keys(w.Files)) {
			if strings.HasSuffix(base, ".gz") {
				commands = append(commands, []string{"gzip", "-t", base})
			}
		}
		return commands
	}},
	{"`samtools quickcheck`", []string{"samtools", "--version"}, func(w mutants.World) [][]string {
		return ofEachFile(w, "samtools", "quickcheck", "-u")
	}},
	{"`seqkit seq -v`", []string{"seqkit", "version"}, func(w mutants.World) [][]string {
		return ofEachFile(w, "seqkit", "seq", "-v", "-o", os.DevNull)
	}},
	{"`fastq_info`", []string{"fastq_info", "-h"}, func(w mutants.World) [][]string {
		return slices.Concat(ofEachFile(w, "fastq_info"), ofEachPair(w, "fastq_info", "-r", "-s"))
	}},
	{"`fqtools validate`", []string{"fqtools", "-v"}, func(w mutants.World) [][]string {
		return ofEachPair(w, "fqtools", "validate")
	}},
	{"FastQC", []string{"fastqc", "--version"}, func(w mutants.World) [][]string {
		return ofEachPair(w, "fastqc", "--outdir", ".")
	}},
	iSeq,
}

func forTheBenchmark(t *testing.T, programs ...string) {
	t.Helper()
	if os.Getenv("COLLIGO_BENCHMARK") == "" {
		t.Skip("set COLLIGO_BENCHMARK=1 to compare colligo with other tools (docs/BENCHMARK.md)")
	}
	for _, program := range programs {
		if _, err := exec.LookPath(program); err != nil {
			t.Fatalf("the benchmark needs %s: %v (docs/BENCHMARK.md says how to get the tools)", program, err)
		}
	}
}

func (p *place) equip(published map[string][]byte) {
	p.t.Helper()
	var list bytes.Buffer
	for _, base := range slices.Sorted(maps.Keys(published)) {
		if base != "colligo.toml" && base != "samplesheet.csv" {
			fmt.Fprintf(&list, "%x  %s\n", md5.Sum(published[base]), base)
		}
	}
	put(p.t, p.dir, publishedSums, list.Bytes())
	home := filepath.Join(p.dir, "home", ".ncbi")
	if err := os.MkdirAll(home, 0o755); err != nil {
		p.t.Fatal(err)
	}
	put(p.t, home, "user-settings.mkfg", []byte("/LIBS/GUID = \"00000000-0000-0000-0000-000000000000\"\n/tls/ca.crt/test = \""+strings.ReplaceAll(p.authority(), "\n", `\r\n`)+"\"\n"))
	p.env = append(p.env, "HOME="+filepath.Dir(home), "TERM=dumb")
}

func (p *place) authority() string {
	p.t.Helper()
	for _, variable := range p.env {
		if file, ok := strings.CutPrefix(variable, "SSL_CERT_FILE="); ok {
			pem, err := os.ReadFile(file)
			if err != nil {
				p.t.Fatal(err)
			}
			return string(pem)
		}
	}
	p.t.Fatal("the environment names no authority")
	return ""
}

func (p *place) finds(commands [][]string) (found bool, took time.Duration) {
	p.t.Helper()
	start := time.Now()
	for _, args := range commands {
		if code, _ := p.run(args[0], args[1:]...); code != 0 {
			return true, time.Since(start)
		}
	}
	return false, time.Since(start)
}

type verdicts struct {
	mu    sync.Mutex
	tried map[string]int
	found map[string]int
	took  map[string]time.Duration
}

func newVerdicts() *verdicts {
	return &verdicts{tried: map[string]int{}, found: map[string]int{}, took: map[string]time.Duration{}}
}

func (v *verdicts) add(class, by string, found bool, took time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.tried[class+by]++
	if found {
		v.found[class+by]++
		v.took[class+by] = took
	}
}

func (v *verdicts) said(class, by string) string {
	switch tried, found := v.tried[class+by], v.found[class+by]; {
	case tried == 0:
		return "–"
	case found == 0:
		return "missed"
	case found == tried:
		return "caught"
	default:
		return fmt.Sprintf("%d of %d", found, tried)
	}
}

func (v *verdicts) after(class, by string) string {
	if v.found[class+by] == 0 {
		return "–"
	}
	return fmt.Sprintf("%.1f s", v.took[class+by].Seconds())
}

func damagedPlace(t *testing.T, class mutants.Class, intact, damaged mutants.World) *place {
	t.Helper()
	p := settle(t, damaged)
	published := damaged.Files
	if class.When == mutants.AfterPublication {
		published = intact.Files
		for base, data := range damaged.Files {
			if run, _, ok := strings.Cut(base, "_"); ok && !bytes.Equal(data, intact.Files[base]) {
				p.source.Replace(run, base, data)
			}
		}
	}
	p.equip(published)
	return p
}

func (v *verdicts) judge(t *testing.T, class mutants.Class, seed int64, reads int, worth func(by string) bool) {
	t.Helper()
	intact, damaged := class.Worlds(seed, reads)
	calm, p := settle(t, intact), damagedPlace(t, class, intact, damaged)
	calm.equip(intact.Files)
	if damaged.Change != nil {
		p.finds(iSeq.over(damaged))
	}
	if worth("Colligo") {
		passes, _ := calm.judge(class, intact)
		code, out, took := p.timed(class, damaged)
		v.add(class.Label, "Colligo", passes == verifier.ExitOK && code == class.Exit && strings.Contains(out, class.Finding), took)
	}
	for _, tool := range tools {
		commands := tool.over(damaged)
		if commands == nil || !worth(tool.label) || tool.label == iSeq.label && class.When == mutants.InUse {
			continue
		}
		if refuses, _ := calm.finds(tool.over(intact)); refuses {
			t.Fatalf("%s refuses the intact files of %s", tool.label, class.Label)
		}
		found, took := p.finds(commands)
		v.add(class.Label, tool.label, found, took)
	}
}

func table(columns []string, rows [][]string) string {
	var b strings.Builder
	line := func(cells []string) { b.WriteString("| " + strings.Join(cells, " | ") + " |\n") }
	line(columns)
	line(slices.Repeat([]string{"---"}, len(columns)))
	for _, row := range rows {
		line(row)
	}
	return b.String()
}

func versioned(t *testing.T, section, measured string, held bool) {
	t.Helper()
	document := filepath.Join("..", "..", "docs", "BENCHMARK.md")
	doc, err := os.ReadFile(document)
	if err != nil {
		t.Fatal(err)
	}
	begin, end := "<!-- "+section+" -->\n", "<!-- end of "+section+" -->\n"
	before, rest, opened := strings.Cut(string(doc), begin)
	written, after, closed := strings.Cut(rest, end)
	if !opened || !closed {
		t.Fatalf("docs/BENCHMARK.md has no section %q", section)
	}
	switch {
	case *updateGolden:
		if err := os.WriteFile(document, []byte(before+begin+measured+end+after), 0o644); err != nil {
			t.Fatal(err)
		}
	case !held:
		t.Logf("%s, measured now:\n%s", section, measured)
	case written != measured:
		t.Errorf("%s: docs/BENCHMARK.md says\n%s\nand now it is\n%s", section, written, measured)
	}
}

func labels() []string {
	out := []string{"Colligo"}
	for _, tool := range tools {
		out = append(out, tool.label)
	}
	return out
}

func (v *verdicts) rows(cell func(class, by string) string) (rows [][]string) {
	for _, class := range mutants.Classes() {
		row := []string{"`" + class.Label + "`"}
		for _, by := range labels() {
			row = append(row, cell(class.Label, by))
		}
		rows = append(rows, row)
	}
	return rows
}

func (v *verdicts) totals() []string {
	row := []string{fmt.Sprintf("**caught, of %d**", len(mutants.Classes()))}
	for _, by := range labels() {
		whole, partly := 0, 0
		for _, class := range mutants.Classes() {
			switch found := v.found[class.Label+by]; {
			case found == 0:
			case found == v.tried[class.Label+by]:
				whole++
			default:
				partly++
			}
		}
		total := fmt.Sprintf("**%d**", whole)
		if partly > 0 {
			total += fmt.Sprintf(", and %d in part", partly)
		}
		row = append(row, total)
	}
	return row
}

func TestTheDocumentOfTheBenchmarkSaysWhatEachClassIs(t *testing.T) {
	var rows [][]string
	for _, class := range mutants.Classes() {
		finds := "`colligo " + strings.Join(class.Command, " ") + "`"
		if class.Finding == "" {
			finds = "nothing: " + finds + " says the same of the intact file"
		}
		rows = append(rows, []string{"`" + class.Label + "`", class.Mutation, class.When, class.Mode, finds, fmt.Sprint(class.Exit)})
	}
	versioned(t, "classes", table([]string{"Class", "What is wrong", "It goes wrong", "Mode", "What finds it", "Exit"}, rows), true)
}

func TestBenchmarkOfTheKindsOfDamage(t *testing.T) {
	forTheBenchmark(t, "md5sum", "gzip", "samtools", "seqkit", "fastq_info", "fqtools", "fastqc", "iseq")
	small, large := newVerdicts(), newVerdicts()
	t.Run("small", func(t *testing.T) {
		for _, class := range mutants.Classes() {
			seeds := 1
			if class.Drawn {
				seeds = 10
			}
			for seed := range int64(seeds) {
				t.Run(fmt.Sprintf("%s %d", class.Label, seed), func(t *testing.T) {
					t.Parallel()
					small.judge(t, class, seed, 2_000, func(string) bool { return true })
				})
			}
		}
	})
	columns := append([]string{"Class"}, labels()...)
	versioned(t, "detection", table(columns, append(small.rows(small.said), small.totals())), true)
	for _, class := range mutants.Classes() {
		large.judge(t, class, 1, 250_000, func(by string) bool { return small.found[class.Label+by] > 0 })
	}
	versioned(t, "time to detection", table(columns, large.rows(large.after)), false)
	versioned(t, "versions", theVersions(t), false)
}

var versionNumber = regexp.MustCompile(`\d+(\.\d+)+`)

func theVersions(t *testing.T) string {
	t.Helper()
	var said []string
	for _, tool := range tools {
		out, _ := exec.Command(tool.version[0], tool.version[1:]...).CombinedOutput()
		said = append(said, tool.label+" "+versionNumber.FindString(string(out)))
	}
	model := "an unknown processor"
	if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		if found := regexp.MustCompile(`model name\s*: (.*)`).FindSubmatch(info); found != nil {
			model = string(found[1])
		}
	}
	return fmt.Sprintf("Measured on %s, with %s on %s (%d processors), and %s.\n", time.Now().Format(time.DateOnly), runtime.Version(), model, runtime.NumCPU(), strings.Join(said, ", "))
}
