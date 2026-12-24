package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/fsaccess"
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
credential_env = "COLLIGO_NCBI_API_KEY"
email          = "someone@example.org"

[sources.dbgap]
classification     = "restricted"
credential_command = "pass show dbgap/token"

[download]
workers   = 4
retry_max = 3

[verify]
workers      = 1
scrub_window = "60d"
scrub_io_cap = "10GB"

[upstream]
recheck_window = "7d"

[cache]
experiment_metadata_ttl = "30d"
file_status_ttl         = "1d"
reference_metadata_ttl  = "90d"
raw_response_ttl        = "90d"

[reference]
assembly = "GRCh38"
release  = "GENCODE 44"

[results]
table  = "rnaseq_qc"
fields = ["Mapped_Reads", "Alignment_Rate", "Assigned_Reads"]

[experiments.PRJEB1]
type   = "rnaseq"
source = "ena"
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
	if len(cfg.Sources) != 3 || cfg.Sources["geo"].CredentialEnv != "COLLIGO_NCBI_API_KEY" || cfg.Sources["gencode"].RateLimit != 2 || cfg.Sources["dbgap"].Classification != "restricted" {
		t.Fatalf("sources %+v", cfg.Sources)
	}
	if cfg.Download != (Download{Workers: 4, RetryMax: 3, Resume: true}) || cfg.Verify.ScrubIOCap != "10GB" || cfg.Upstream.RecheckWindow != "7d" {
		t.Fatalf("download %+v verify %+v", cfg.Download, cfg.Verify)
	}
	if cfg.Reference.Assembly != "GRCh38" || cfg.Reference.Release != "GENCODE 44" || cfg.Reference.Assets != nil {
		t.Fatalf("reference %+v", cfg.Reference)
	}
	if !reflect.DeepEqual(cfg.Results.Fields, []string{"Mapped_Reads", "Alignment_Rate", "Assigned_Reads"}) || cfg.Experiments["PRJEB1"] != (Experiment{Type: "rnaseq", Source: "ena"}) {
		t.Fatalf("results %+v experiments %+v", cfg.Results, cfg.Experiments)
	}
}

func TestTheSpecBlockIsAcceptedOnceTheCredentialKeysAreTheOnesItAllows(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "SPEC.md"))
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
	empty := parse(t, "[results]\nfields = []\n")
	if empty.Results.Fields == nil || len(empty.Results.Fields) != 0 {
		t.Fatalf("empty array %#v", empty.Results.Fields)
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
		"unknown key":        {"[study]\n\nnmae = \"x\"\n", 3},
		"wrong type":         {"[download]\nworkers = \"8\"\n", 2},
		"zero workers":       {"[download]\nworkers = 0\n", 2},
		"bad mode":           {"[study]\nmode = \"loose\"\n", 2},
		"bad duration":       {"[upstream]\nrecheck_window = \"thirty days\"\n", 2},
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
	for _, allowed := range []string{"credential_env = \"X_TOKEN\"", "credential_command = \"pass x\"", "credential_file = \"token.txt\"", "credential_in_query = true"} {
		if _, err := Parse([]byte("[sources.x]\nclassification = \"public\"\n"+allowed+"\n"), base); err != nil {
			t.Errorf("%s refused: %v", allowed, err)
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
	if def.Download.Workers != 8 || def.Study.Mode != "strict" || fsaccess.Reveal(def.Study.DB.Raw) != DefaultDatabase {
		t.Fatalf("defaults %+v", def)
	}
	cfg := parse(t, "[study]\ndb = \"from-toml.db\"\n[download]\nworkers = 4\n")
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/studies/liver/from-toml.db" || cfg.Download.Workers != 4 || cfg.Download.RetryMax != 5 {
		t.Fatalf("toml over defaults %+v", cfg)
	}
	env := map[string]string{"COLLIGO_DB_PATH": "/env/study.db", "COLLIGO_LOG_LEVEL": "warn", "COLLIGO_SYNC_DIRS": "/a:/b"}
	if err := cfg.ApplyEnv(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/env/study.db" || cfg.LogLevel != slog.LevelWarn || len(cfg.SyncDirs) != 2 {
		t.Fatalf("env over toml %+v", cfg)
	}
	if err := cfg.ApplyFlags(Flags{DB: secret.NewName("/flag/study.db"), JournalMode: "delete", Jobs: 2, Debug: true}); err != nil {
		t.Fatal(err)
	}
	if fsaccess.Reveal(cfg.Study.DB.Raw) != "/flag/study.db" || cfg.JournalMode != "delete" || cfg.Download.Workers != 2 || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("flags over env %+v", cfg)
	}
	if err := cfg.ApplyFlags(Flags{}); err != nil || cfg.Download.Workers != 2 || cfg.LogLevel != slog.LevelDebug {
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
		func(c *Config) { c.SyncDirs = []secret.Name{secret.NewName("/Dropbox")} },
		func(c *Config) { s := c.Sources["geo"]; s.CredentialEnv = "OTHER_KEY"; c.Sources["geo"] = s },
		func(c *Config) { s := c.Sources["geo"]; s.Email = "other@example.org"; c.Sources["geo"] = s },
	}
	for i, change := range same {
		b := parse(t, full)
		change(&b)
		if hashOf(t, a) != hashOf(t, b) {
			t.Errorf("change %d is about this machine or who asks, and changed the hash", i)
		}
	}
	differ := []func(*Config){
		func(c *Config) { c.Download.Workers++ },
		func(c *Config) { c.Download.RetryMax++ },
		func(c *Config) { c.JournalMode = "delete" },
		func(c *Config) { c.Reference.Release = "GENCODE 45" },
		func(c *Config) { s := c.Sources["gencode"]; s.RateLimit = 9; c.Sources["gencode"] = s },
		func(c *Config) { s := c.Sources["geo"]; s.CredentialEnv = ""; c.Sources["geo"] = s },
		func(c *Config) { c.Study.Mode = "permissive" },
		func(c *Config) { c.Results.Fields = append(c.Results.Fields, "x") },
		func(c *Config) { c.Experiments["PRJEB2"] = Experiment{Type: "rnaseq", Source: "ena"} },
		func(c *Config) { c.Cache.RawResponseTTL = "1d" },
		func(c *Config) { c.Download.Resume = false },
		func(c *Config) { c.Reference.Assets = []string{"transcripts"} },
	}
	for i, change := range differ {
		b := parse(t, full)
		change(&b)
		if hashOf(t, a) == hashOf(t, b) {
			t.Errorf("change %d alters how data is acquired and left the hash as it was", i)
		}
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
