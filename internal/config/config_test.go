package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/library"
	"github.com/colligo-go/colligo/secret"
)

var base = secret.NewName("/studies/liver/colligo.toml")

const full = `[study]
name = "liver"
db   = "data/liver.db"
mode = "strict"

[sources.gencode]
classification = "public"
rate_limit     = 2

[sources.geo]
classification = "public"
rate_limit     = 3

[sources.dbgap]
classification = "restricted"

[download]
workers     = 4
connections = 2
retry_max   = 3

[verify]
workers      = 1
scrub_window = "60d"
scrub_io_cap = "10GB"

[upstream]
recheck_window = "14d"

[reference]
assets = ["gtf"]

[results]
table  = "rnaseq_qc"
fields = ["Mapped_Reads", "Alignment_Rate", "Assigned_Reads"]

[experiments.PRJEB1]
type = "rnaseq"
`

func parse(t *testing.T, src string) Config {
	t.Helper()
	cfg, err := Parse([]byte(src), base)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestTheExampleOfTheSpecIsRead(t *testing.T) {
	cfg := parse(t, full)
	if cfg.Study.ID != "liver" || fsaccess.Reveal(cfg.Study.DB.Raw) != "/studies/liver/data/liver.db" || cfg.Study.Mode != "strict" {
		t.Fatalf("study %+v", cfg.Study)
	}
	if len(cfg.Sources) != 3 || cfg.Sources["gencode"].RateLimit != 2 || cfg.Sources["dbgap"].Classification != "restricted" {
		t.Fatalf("sources %+v", cfg.Sources)
	}
	if cfg.Download != (Download{Workers: 4, Connections: 2, RetryMax: 3, Resume: true}) || cfg.Verify.ScrubIOCap != "10GB" {
		t.Fatalf("download %+v verify %+v", cfg.Download, cfg.Verify)
	}
	if cfg.Upstream.RecheckWindow != "14d" || Default().Upstream.RecheckWindow != "30d" {
		t.Fatalf("upstream %+v, and by default %+v", cfg.Upstream, Default().Upstream)
	}
	if !reflect.DeepEqual(cfg.Reference.Assets, []string{"gtf"}) {
		t.Fatalf("reference %+v", cfg.Reference)
	}
	if !reflect.DeepEqual(cfg.Results.Fields, []string{"Mapped_Reads", "Alignment_Rate", "Assigned_Reads"}) || !reflect.DeepEqual(cfg.Experiments["PRJEB1"], Experiment{Type: "rnaseq"}) {
		t.Fatalf("results %+v experiments %+v", cfg.Results, cfg.Experiments)
	}
}

func TestTheConfigurationOfTheSpecIsAccepted(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	start := strings.Index(doc, "## 14. Configuration")
	block := doc[start:]
	block = block[strings.Index(block, "```toml\n")+len("```toml\n"):]
	block = block[:strings.Index(block, "```")]
	if _, err := Parse([]byte(block), base); err != nil {
		t.Fatalf("the configuration of SPEC §14 is refused: %v", err)
	}
}

func TestTheSubsetOfTOML(t *testing.T) {
	cfg := parse(t, "\ufeff# a comment\r\n[study] # trailing\r\nname = 'C:\\no escapes' \n[results]\nfields = [\n  \"a\", # first\n  'b',\n]\ntable = \"t\\u00e9\\\"\"\n")
	if cfg.Study.ID != `C:\no escapes` {
		t.Fatalf("literal string %q", cfg.Study.ID)
	}
	if !reflect.DeepEqual(cfg.Results.Fields, []string{"a", "b"}) || cfg.Results.Table != "té\"" {
		t.Fatalf("results %+v", cfg.Results)
	}
	empty := parse(t, "[reference]\nassets = []\n")
	if empty.Reference.Assets == nil || len(empty.Reference.Assets) != 0 {
		t.Fatalf("empty array %#v", empty.Reference.Assets)
	}
}

func TestAResultsSectionNamesATableAndItsFields(t *testing.T) {
	for _, src := range []string{"[results]\n", "[results]\ntable = \"qc\"\n", "[results]\nfields = [\"a\"]\n", "[results]\ntable = \"qc\"\nfields = []\n"} {
		var key *KeyError
		if _, err := Parse([]byte("[study]\nname = \"demo\"\n"+src), base); !errors.As(err, &key) || key.Line != 3 || key.Entry != "[results]" {
			t.Errorf("%q: %v", src, err)
		}
	}
}

func TestASectionOfAnExperimentIsFoundInAnyLetterCase(t *testing.T) {
	cfg := parse(t, "[experiments.gse1]\ntype = \"rnaseq\"\n[experiments.GSE12]\ntype = \"chipseq\"\n")
	for id, typ := range map[string]string{"GSE1": "rnaseq", "gse1": "rnaseq", "GSE12": "chipseq", "gse12": "chipseq", "GSE2": "", "GSE": "", "": ""} {
		if got := cfg.Experiment(id).Type; got != typ {
			t.Errorf("%q has the type %q, want %q", id, got, typ)
		}
	}
	_, err := Parse([]byte("[experiments.GSE1]\n\n[experiments.gse1]\ntype = \"rnaseq\"\n"), base)
	if err == nil || err.Error() != "configuration line 3: [experiments.GSE1] and [experiments.gse1] are the same experiment: keep one of them" {
		t.Errorf("two sections of one experiment: %v", err)
	}
}

func TestAnAccessionWithADotIsNamedInQuotes(t *testing.T) {
	cfg, err := Parse([]byte("[experiments.\"4.0-hmm\"]\nleft_out = [\"a.hmm.gz: the source took it away\"]\n"), base)
	if err != nil || len(cfg.Experiment("4.0-HMM").LeftOut) != 1 {
		t.Errorf("%+v (%v)", cfg.Experiments, err)
	}
	_, err = Parse([]byte("[experiments.4.0]\n"), base)
	if err == nil || !strings.Contains(err.Error(), `a name with a dot goes in quotes, as in [experiments."4.0"]`) {
		t.Errorf("without the quotes: %v", err)
	}
}

func TestAnExperimentTakesOnlyTheTypesOfTheDesign(t *testing.T) {
	declaring := func(typ string) (Config, error) {
		return Parse([]byte("[experiments.PRJEB1]\ntype = \""+typ+"\"\n"), base)
	}
	for _, typ := range library.Types() {
		if cfg, err := declaring(typ); err != nil || cfg.Experiments["PRJEB1"].Type != typ {
			t.Errorf("%s: %+v (%v)", typ, cfg.Experiments, err)
		}
	}
	for _, typ := range []string{"rna-seq", "RNASEQ", "atacseq", ""} {
		_, err := declaring(typ)
		var key *KeyError
		if !errors.As(err, &key) || key.Line != 2 || key.Entry != "type" || key.Reason != "must be one of rnaseq, singlecell, tabular, reference, structure, chipseq, generic" {
			t.Errorf("%q: %v", typ, err)
		}
	}
}

func TestAnExperimentTakesOnlyTheChemistriesThatAreTold(t *testing.T) {
	declaring := func(chemistry string) (Config, error) {
		return Parse([]byte("[experiments.GSE1]\ntype = \"singlecell\"\nchemistry = \""+chemistry+"\"\n"), base)
	}
	hashes := map[string]bool{}
	for _, chemistry := range library.Chemistries() {
		cfg, err := declaring(chemistry)
		if err != nil || cfg.Experiments["GSE1"].Chemistry != chemistry {
			t.Errorf("%s: %+v (%v)", chemistry, cfg.Experiments, err)
		}
		hash, err := cfg.Hash()
		if err != nil {
			t.Fatal(err)
		}
		hashes[hash] = true
	}
	if len(hashes) != len(library.Chemistries()) {
		t.Errorf("%d hashes of %d configurations: a chemistry changes what is verified", len(hashes), len(library.Chemistries()))
	}
	for _, chemistry := range []string{"v3", "SC3PV3", "SC3Pv1", ""} {
		_, err := declaring(chemistry)
		var key *KeyError
		if !errors.As(err, &key) || key.Line != 3 || key.Entry != "chemistry" || key.Reason != "must be one of SC3Pv2, SC5P-PE, SC5P-R2, SC3Pv3, SC3Pv4, SC5P-PE-v3, SC5P-R2-v3, ARC-v1" {
			t.Errorf("%q: %v", chemistry, err)
		}
	}
}

func TestAnythingOutsideTheSubsetIsAnErrorWithItsLine(t *testing.T) {
	cases := map[string]struct {
		src  string
		line int
	}{
		"float":              {"[download]\nworkers = 1.5\n", 2},
		"date":               {"[study]\nname = 1979-05-27\n", 2},
		"hex":                {"[download]\nworkers = 0x10\n", 2},
		"underscore":         {"[download]\nworkers = 1_000\n", 2},
		"leading zero":       {"[download]\nworkers = 08\n", 2},
		"out of range":       {"[download]\nworkers = 99999999999999999999\n", 2},
		"inline table":       {"[study]\nname = { a = 1 }\n", 2},
		"array of ints":      {"[results]\nfields = [1, 2]\n", 2},
		"array of tables":    {"[[study]]\n", 1},
		"dotted key":         {"[study]\na.b = 1\n", 2},
		"quoted key":         {"[study]\n\"name\" = \"x\"\n", 2},
		"key outside":        {"name = \"x\"\n", 1},
		"multiline string":   {"[study]\nname = \"\"\"x\"\"\"\n", 2},
		"unclosed string":    {"[study]\nname = \"x\n", 2},
		"unclosed array":     {"[results]\nfields = [\"a\",\n", 3},
		"control char":       {"[study]\nname = \"a\x01\"\n", 2},
		"bad escape":         {"[study]\nname = \"\\q\"\n", 2},
		"two values":         {"[study]\nname = \"a\" \"b\"\n", 2},
		"missing equals":     {"[study]\nname \"a\"\n", 2},
		"repeated key":       {"[study]\nname = \"a\"\nname = \"b\"\n", 3},
		"repeated section":   {"[study]\n[download]\n[study]\n", 3},
		"unknown section":    {"[nope]\n", 1},
		"too deep":           {"[sources.a.b]\n", 1},
		"unnamed source":     {"[sources]\nclassification = \"public\"\n", 1},
		"named study":        {"[study.x]\n", 1},
		"quoted space":       {"[experiments.\"GENCODE 44\"]\n", 1},
		"quoted for nothing": {"[experiments.\"GSE1\"]\n", 1},
		"quoted source":      {"[sources.\"a.b\"]\nclassification = \"public\"\n", 1},
		"quoted letter":      {"[experiments.\"4.\u0142\"]\n", 1},
		"quoted unclosed":    {"[experiments.\"4.0]\n", 1},
		"unknown key":        {"[study]\n\nnmae = \"x\"\n", 3},
		"wrong type":         {"[download]\nworkers = \"8\"\n", 2},
		"zero workers":       {"[download]\nworkers = 0\n", 2},
		"no connection":      {"[download]\nconnections = 0\n", 2},
		"bad mode":           {"[study]\nmode = \"loose\"\n", 2},
		"bad duration":       {"[upstream]\nrecheck_window = \"thirty days\"\n", 2},
		"long duration":      {"[verify]\nscrub_window = \"99999999999d\"\n", 2},
		"bad size":           {"[verify]\nscrub_io_cap = \"20 gigs\"\n", 2},
		"bad env name":       {"[sources.x]\nclassification = \"public\"\ncredential_env = \"lower case\"\n", 3},
		"not utf8":           {"[study]\nname = \"\xff\"\n", 2},
		"true with suffix":   {"[sources.x]\nclassification = \"public\"\ncredential_in_query = truely\n", 3},
		"empty name":         {"[study]\nname = \"  \"\n", 2},
		"bare word":          {"[study]\nname = liver\n", 2},
		"empty header":       {"[]\n", 1},
		"header junk":        {"[study] x\n", 1},
		"unknown key source": {"[sources.x]\nclassification = \"public\"\nmirror = \"y\"\n", 3},
		"unknown asset":      {"[reference]\nassets = [\"gff3\"]\n", 2},
		"asset twice":        {"[reference]\nassets = [\"gtf\", \"gtf\"]\n", 2},
		"left out as text":   {"[experiments.x]\nleft_out = \"SRR0000002: suppressed\"\n", 2},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			_, err := Parse([]byte(c.src), base)
			var syntax *SyntaxError
			var key *KeyError
			switch {
			case errors.As(err, &syntax):
				if syntax.Line != c.line {
					t.Fatalf("line %d, want %d: %v", syntax.Line, c.line, err)
				}
			case errors.As(err, &key):
				if key.Line != c.line {
					t.Fatalf("line %d, want %d: %v", key.Line, c.line, err)
				}
			default:
				t.Fatalf("got %v, want an error on line %d", err, c.line)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Fatalf("message %q has no line", err)
			}
		})
	}
}

func TestACredentialInTheConfigurationNamesTheKeyAndTheLineNeverTheValue(t *testing.T) {
	for _, entry := range []string{"token", "api_key", "apikey", "Password", "passwd", "client_secret", "bearer", "credential"} {
		t.Run(entry, func(t *testing.T) {
			src := "[sources.dbgap]\nclassification = \"restricted\"\n" + entry + " = \"SENTINEL-CREDENTIAL\"\n"
			_, err := Parse([]byte(src), base)
			var cred *CredentialError
			if !errors.As(err, &cred) || cred.Line != 3 || cred.Entry != entry {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), "SENTINEL") || !strings.Contains(err.Error(), entry) || !strings.Contains(err.Error(), "line 3") {
				t.Fatalf("message %q", err)
			}
		})
	}
	_, err := Parse([]byte("[download]\ntoken = 3\n"), base)
	var cred *CredentialError
	if !errors.As(err, &cred) {
		t.Fatalf("a credential outside [sources.*] gave %v", err)
	}
}

func TestNoMessageOfTheConfigurationShowsAValue(t *testing.T) {
	const key, digits = "7f3aCANARY9c21", "90071992547409931234"
	public := "[sources.ena]\nclassification = \"public\"\n"
	for name, src := range map[string]string{
		"alone on a line":            public + key + "\n",
		"in quotes on a line":        public + "\"" + key + "\"\n",
		"with a dot":                 public + key + "." + key + "\n",
		"outside a section":          key + "\n",
		"without quotes":             public + "rate_limit = " + key[4:] + "\n",
		"a number":                   public + "rate_limit = 7" + key + "\n",
		"a number too large":         public + "rate_limit = " + digits + "\n",
		"a leading zero":             public + "rate_limit = 0" + digits + "\n",
		"after a sign":               public + "rate_limit = +" + key[4:] + "\n",
		"after a word":               public + "rate_limit = true" + key + "\n",
		"after the value":            public + "rate_limit = 2 " + key + "\n",
		"in an escape":               public + "rate_limit = \"\\u" + key[4:] + "\"\n",
		"in an array":                "[reference]\nassets = [" + key[4:] + "]\n",
		"as an asset":                "[reference]\nassets = [\"" + key + "\"]\n",
		"as what is left out":        "[experiments.x]\nleft_out = [\"" + key + " withdrawn: why\"]\n",
		"as why it is left out":      "[experiments.x]\nleft_out = [\"SRR0000002: a\\n" + key + "\"]\n",
		"as the classification":      "[sources.ena]\nclassification = \"" + key + "\"\n",
		"as the mode":                "[study]\nmode = \"" + key + "\"\n",
		"as a duration":              "[verify]\nscrub_window = \"" + key + "\"\n",
		"as a size":                  "[verify]\nscrub_io_cap = \"" + key + "\"\n",
		"in the header of a section": "[sources.\"" + key + "\"]\n",
		"in the one of an accession": "[experiments.\"" + key + "\"]\n",
		"after the header":           "[study] " + key + "\n",
	} {
		_, err := Parse([]byte(src), base)
		if err == nil || !strings.Contains(err.Error(), "line ") {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if text := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(text, "CANA") || strings.Contains(text, digits) {
			t.Errorf("%s: %s", name, text)
		}
	}
	cfg := Default()
	if err := cfg.ApplyEnv(func(k string) string { return map[string]string{"COLLIGO_LOG_LEVEL": key}[k] }); err == nil || strings.Contains(err.Error(), "CANARY") {
		t.Errorf("COLLIGO_LOG_LEVEL: %v", err)
	}
}

func TestAKeyNoCommandUsesIsRefusedAndSaysSo(t *testing.T) {
	for entry := range planned {
		section, key, _ := strings.Cut(entry, ".")
		header := section
		if named[section] {
			header += ".x"
		}
		_, err := Parse([]byte("["+header+"]\n"+key+" = \"1d\"\n"), base)
		var unused *KeyError
		if !errors.As(err, &unused) || unused.Line != 2 || unused.Entry != key || !strings.Contains(err.Error(), "no command of this version uses it") {
			t.Errorf("%s gave %v", entry, err)
		}
	}
}

func TestWhatAnExperimentGoesWithoutIsNamedWithItsReason(t *testing.T) {
	cfg := parse(t, "[experiments.PRJEB1]\nleft_out = [\n  \"SRR0000002: suppressed: by the archive \",\n  \"SRR0000001_2.fastq.gz: the ENA publishes only the first read now\",\n]\ntype = \"rnaseq\"\n\n[experiments.PRJEB2]\nleft_out = []\n\n[experiments.ENCSR000AEM]\nleft_out = [\"ENCFF001RED: replaced by ENCFF001AAA\", \"ENCFF001RED_2.fastq.gz: a\"]\n")
	want := map[string]Experiment{
		"PRJEB1": {Type: "rnaseq", LeftOut: []LeftOut{
			{Run: "SRR0000002", Reason: "suppressed: by the archive"},
			{File: secret.NewName("SRR0000001_2.fastq.gz"), Reason: "the ENA publishes only the first read now"},
		}},
		"PRJEB2": {},
		"ENCSR000AEM": {LeftOut: []LeftOut{
			{Run: "ENCFF001RED", Reason: "replaced by ENCFF001AAA"},
			{File: secret.NewName("ENCFF001RED_2.fastq.gz"), Reason: "a"},
		}},
	}
	if !reflect.DeepEqual(cfg.Experiments, want) {
		t.Fatalf("got %+v", cfg.Experiments)
	}
}

func TestWhatIsLeftOutIsARunOrAFileAndHasAReason(t *testing.T) {
	const form = `entry 2 must be a run or the name of a file, a colon, a space and why, such as "SRR0000002: suppressed by the archive"`
	for name, c := range map[string]struct{ entry, reason string }{
		"no reason":          {"SRR0000002", form},
		"an empty reason":    {"SRR0000002:  ", form},
		"no space":           {"SRR0000002:suppressed", form},
		"nothing":            {"", form},
		"no name":            {": suppressed", form},
		"a line break":       {`SRR0000002: suppressed\nby the archive`, form},
		"a run with a space": {"SRR0000002 : suppressed", form},
		"more than an id":    {"SRR0000002 suppressed: by the archive", form},
		"a folder":           {"ena/SRR0000002: suppressed", form},
		"a path":             {"ena/PRJEB1/SRR0000001_2.fastq.gz: not declared", form},
		"a folder above":     {"..: not declared", form},
		"the same run twice": {"SRR0000001: suppressed again", "entry 2 names what an earlier one does"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte("[experiments.PRJEB1]\nleft_out = [\"SRR0000001: suppressed\", \""+c.entry+"\"]\n"), base)
			var key *KeyError
			if !errors.As(err, &key) || key.Line != 2 || key.Entry != "left_out" || key.Reason != c.reason {
				t.Fatalf("got %v", err)
			}
		})
	}
	if _, err := Parse([]byte("[experiments.PRJEB1]\nleft_out = [\"SRR0000001: a\", \"SRR0000001.fastq.gz: a\", \"SRR0000002: a\", \"SRR0000002.fastq.gz: a\"]\n"), base); err != nil {
		t.Errorf("two runs and a file of each are four things: %v", err)
	}
}

func TestARunOfAnySourceIsLeftOutByItsID(t *testing.T) {
	cfg := parse(t, "[experiments.C0001]\nleft_out = [\"S01: no consent\", \"tumour: swapped\", \"S02.T: no consent\", \"SRR1: a\", \"ENCFF001RED: b\"]\n")
	want := []LeftOut{
		{Run: "S01", Reason: "no consent"},
		{Run: "tumour", Reason: "swapped"},
		{File: secret.NewName("S02.T"), Reason: "no consent"},
		{Run: "SRR1", Reason: "a"},
		{Run: "ENCFF001RED", Reason: "b"},
	}
	got := cfg.Experiments["C0001"].LeftOut
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	for i, public := range []bool{false, false, true, true, true} {
		if got[i].OfPublicArchive() != public {
			t.Errorf("%+v: of a public archive %v, want %v", got[i], !public, public)
		}
	}
	for _, name := range []string{"PRJEB1", "SRX0000002", "ERS1", "SAMEA1", "GSM1", "ENCSR000AEM", "ENCBS000AAA"} {
		if (LeftOut{Run: name}).OfPublicArchive() {
			t.Errorf("%s is no run", name)
		}
	}
}

func TestEverySourceDeclaresItsClassification(t *testing.T) {
	_, err := Parse([]byte("[study]\nname = \"x\"\n\n[sources.ena]\nrate_limit = 2\n"), base)
	var class *ClassificationError
	if !errors.As(err, &class) || class.Source != "ena" || class.Line != 4 || !strings.Contains(err.Error(), "ena") {
		t.Fatalf("got %v", err)
	}
	_, err = Parse([]byte("[sources.ena]\nclassification = \"secret-ish\"\n"), base)
	if !errors.As(err, &class) || class.Line != 2 {
		t.Fatalf("an unknown classification gave %v", err)
	}
}

func TestPrecedenceIsDefaultsThenTOMLThenEnvironmentThenFlags(t *testing.T) {
	def := Default()
	if def.Download.Workers != 8 || def.Download.Connections != 1 || def.Study.Mode != "strict" || fsaccess.Reveal(def.Study.DB.Raw) != DefaultDatabase {
		t.Fatalf("defaults %+v", def)
	}
	cfg := parse(t, "[study]\ndb = \"from-toml.db\"\n[download]\nworkers = 4\n")
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/studies/liver/from-toml.db" || cfg.Download.Workers != 4 || cfg.Download.RetryMax != 5 {
		t.Fatalf("toml over defaults %+v", cfg)
	}
	env := map[string]string{"COLLIGO_DB_PATH": "/env/study.db", "COLLIGO_LOG_LEVEL": "warn"}
	if err := cfg.ApplyEnv(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/env/study.db" || cfg.LogLevel != slog.LevelWarn {
		t.Fatalf("env over toml %+v", cfg)
	}
	if err := cfg.ApplyFlags(Flags{DB: secret.NewName("/flag/study.db"), Mode: "permissive", JournalMode: "delete", Jobs: 2, Connections: 3, Debug: true}); err != nil {
		t.Fatal(err)
	}
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/flag/study.db" || cfg.Study.Mode != "permissive" || cfg.JournalMode != "delete" || cfg.Download.Workers != 2 || cfg.Download.Connections != 3 || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("flags over env %+v", cfg)
	}
	if err := cfg.ApplyFlags(Flags{}); err != nil || cfg.Download.Workers != 2 || cfg.Download.Connections != 3 || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("an empty flag set changed the configuration: %v", err)
	}
	if err := cfg.ApplyFlags(Flags{Quiet: true}); err != nil || cfg.LogLevel != slog.LevelError {
		t.Fatalf("--quiet over COLLIGO_LOG_LEVEL gave %s (%v)", cfg.LogLevel, err)
	}
	wd, _ := os.Getwd()
	relative := Default()
	if err := relative.ApplyEnv(func(k string) string {
		if k == "COLLIGO_DB_PATH" {
			return "rel.db"
		}
		return ""
	}); err != nil || fsaccess.Reveal(relative.Study.DB.Raw) != filepath.Join(wd, "rel.db") {
		t.Fatalf("a relative COLLIGO_DB_PATH is %v (%v)", relative.Study.DB, err)
	}
	other := Default()
	if err := other.ApplyFlags(Flags{JournalMode: "memory"}); err == nil {
		t.Fatal("--journal-mode memory accepted")
	}
	if err := other.ApplyFlags(Flags{Connections: -1}); err == nil {
		t.Fatal("--connections -1 accepted")
	}
	bad := Default()
	var envErr *EnvError
	if err := bad.ApplyEnv(func(k string) string {
		if k == "COLLIGO_LOG_LEVEL" {
			return "loud"
		}
		return ""
	}); !errors.As(err, &envErr) {
		t.Fatalf("an unknown log level gave %v", err)
	}
}

func hashOf(t *testing.T, c Config) string {
	t.Helper()
	h, err := c.Hash()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestTheHashFollowsWhatChangesTheDataAndNothingElse(t *testing.T) {
	a := parse(t, full)
	reordered := parse(t, strings.Replace(full, "[sources.gencode]\nclassification = \"public\"\nrate_limit     = 2\n", "", 1)+"\n[sources.gencode]\nrate_limit = 2\nclassification = \"public\"\n")
	if hashOf(t, a) != hashOf(t, reordered) {
		t.Fatal("the order of sections and keys changed the hash")
	}
	if len(hashOf(t, a)) != 64 {
		t.Fatal("not a 64-digit hash")
	}
	same := []func(*Config){
		func(c *Config) { c.Study.DB = secret.NewName("/elsewhere/liver.db") },
		func(c *Config) { c.LogLevel = slog.LevelDebug },
		func(c *Config) { c.Upstream.RecheckWindow = "1d" },
		func(c *Config) { s := c.Sources["gencode"]; s.CredentialEnv = "KEY"; c.Sources["gencode"] = s },
	}
	for i, change := range same {
		b := parse(t, full)
		change(&b)
		if hashOf(t, a) != hashOf(t, b) {
			t.Errorf("change %d is no change of the data, and changed the hash", i)
		}
	}
	differ := []func(*Config){
		func(c *Config) { c.Download.Workers++ },
		func(c *Config) { c.Download.RetryMax++ },
		func(c *Config) { c.Download.Connections++ },
		func(c *Config) { c.JournalMode = "delete" },
		func(c *Config) { s := c.Sources["gencode"]; s.RateLimit = 9; c.Sources["gencode"] = s },
		func(c *Config) { c.Study.Mode = "permissive" },
		func(c *Config) { c.Results.Fields = append(c.Results.Fields, "x") },
		func(c *Config) { c.Experiments["PRJEB2"] = Experiment{Type: "rnaseq"} },
		func(c *Config) { c.Download.Resume = false },
		func(c *Config) { c.Reference.Assets = []string{"transcripts"} },
		func(c *Config) {
			c.Experiments["PRJEB1"] = Experiment{Type: "rnaseq", LeftOut: []LeftOut{{Run: "SRR1", Reason: "a"}}}
		},
	}
	for i, change := range differ {
		b := parse(t, full)
		change(&b)
		if hashOf(t, a) == hashOf(t, b) {
			t.Errorf("change %d alters how data is acquired and left the hash as it was", i)
		}
	}
	if hashOf(t, a) != "26f56e83f34ff449f2ae49b2072a968aecc60bd778737c320ac913c2df8c1375" {
		t.Errorf("the hash of a configuration written before left_out is %s", hashOf(t, a))
	}
}

func TestLoadReadsAFileAndBoundsItsSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "colligo.toml")
	if err := os.WriteFile(path, []byte("[study]\nname = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(secret.NewName(path))
	if err != nil || cfg.Study.ID != "x" || fsaccess.Reveal(cfg.Study.DB.Raw) != filepath.Join(dir, DefaultDatabase) {
		t.Fatalf("loaded %+v (%v)", cfg.Study, err)
	}
	if err := os.WriteFile(path, make([]byte, MaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(secret.NewName(path)); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("an oversized file gave %v", err)
	}
	if _, err := Load(secret.NewName(filepath.Join(dir, "missing.toml"))); err == nil {
		t.Fatal("a missing file loaded")
	}
	if err := os.WriteFile(path, []byte("[nope]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(secret.NewName(path)); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("a bad file gave %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(full))
	f.Add([]byte("[results]\nfields = [\n\"a\",\n]\n"))
	f.Add([]byte("[study]\nname = \"\\u00e9\\U0001F600\"\n"))
	f.Add([]byte("[sources.x]\ntoken = \"y\"\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		cfg, err := Parse(src, base)
		if err != nil {
			var syntax *SyntaxError
			var key *KeyError
			var cred *CredentialError
			var class *ClassificationError
			if !errors.As(err, &syntax) && !errors.As(err, &key) && !errors.As(err, &cred) && !errors.As(err, &class) {
				t.Fatalf("an error of no known type: %T %v", err, err)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Fatalf("an error without its line: %v", err)
			}
			return
		}
		for id, s := range cfg.Sources {
			if s.Classification != "public" && s.Classification != "restricted" {
				t.Fatalf("source %s accepted with classification %q", id, s.Classification)
			}
		}
		if _, err := cfg.Hash(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAWindowIsADurationOfTheConfiguration(t *testing.T) {
	for text, want := range map[string]time.Duration{"90d": 90 * 24 * time.Hour, "12h": 12 * time.Hour, "30m": 30 * time.Minute, "45s": 45 * time.Second} {
		if got, err := Window(text); err != nil || got != want {
			t.Errorf("Window(%q) = %v, %v; want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "0d", "90", "1w", "-1d", "99999999999999999999d", "9999999999999d"} {
		if _, err := Window(text); err == nil {
			t.Errorf("Window(%q) has no error", text)
		}
	}
}

func TestASizeIsReadInThousands(t *testing.T) {
	for text, want := range map[string]int64{"1B": 1, "7KB": 7e3, "200MB": 2e8, "20GB": 2e10, "3TB": 3e12, "9223372TB": 9223372e12} {
		if got, err := Size(text); err != nil || got != want {
			t.Errorf("Size(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", "0GB", "20", "20 GB", "20gb", "20GiB", "-1GB", "1.5GB", "9223373TB", "99999999999999999999B"} {
		if n, err := Size(text); err == nil {
			t.Errorf("Size(%q) = %d without an error", text, n)
		}
	}
}
