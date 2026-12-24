// Package config reads the configuration of the heavy door (SPEC §14): a
// strict subset of TOML read with the standard library, then the
// environment, then the flags, and the canonical hash of what results.
package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/secret"
)

// MaxBytes bounds the size of a configuration file.
const MaxBytes = 1 << 20

// DefaultDatabase is the database of a study whose configuration names
// none: study.db next to the configuration, or in the working directory.
const DefaultDatabase = "study.db"

// Study is the [study] section.
type Study struct {
	ID   string
	DB   secret.Name
	Mode string
}

// Source is a [sources.<id>] section. CredentialEnv, CredentialCommand and
// CredentialFile say where the credential comes from; the credential itself
// never is in the configuration.
type Source struct {
	Classification    string
	RateLimit         int
	CredentialEnv     string
	CredentialCommand string
	CredentialFile    secret.Name
	CredentialInQuery bool
	Email             string
}

// Download is the [download] section. Resume false is refused by fetch
// until downloading from byte 0 every time exists.
type Download struct {
	Workers  int
	RetryMax int
	Resume   bool
}

type Verify struct {
	Workers     int
	ScrubWindow string
	ScrubIOCap  string
}

type Upstream struct {
	RecheckWindow string
}

type Cache struct {
	ExperimentMetadataTTL string
	SourceStatusTTL       string
	ReferenceMetadataTTL  string
	RawResponseTTL        string
}

// Reference is the [reference] section: the assembly and the release of
// the reference the study uses, such as GRCh38 and "GENCODE 44", and the
// assets fetch downloads for it (gtf, fasta, transcripts); none means the
// annotation GTF and the primary assembly FASTA.
type Reference struct {
	Assembly string
	Release  string
	Assets   []string
}

// Results is the optional [results] section that Scribo reads (CONTRACT.md
// §7).
type Results struct {
	Table  string
	Fields []string
}

// Experiment is an [experiments.<accession>] section.
type Experiment struct {
	Type   string
	Source string
}

// Config is the effective configuration: the defaults, then the TOML, then
// the environment, then the flags.
type Config struct {
	Study       Study
	Sources     map[string]Source
	Download    Download
	Verify      Verify
	Upstream    Upstream
	Cache       Cache
	Reference   Reference
	Results     Results
	Experiments map[string]Experiment
	LogLevel    slog.Level
	SyncDirs    []secret.Name
	JournalMode string
}

// Default is the configuration with nothing set: the database study.db in
// the working directory.
func Default() Config {
	return Config{
		Study:       Study{DB: secret.NewName(DefaultDatabase), Mode: "strict"},
		Sources:     map[string]Source{},
		Download:    Download{Workers: 8, RetryMax: 5, Resume: true},
		Verify:      Verify{Workers: 2, ScrubWindow: "90d", ScrubIOCap: "20GB"},
		Upstream:    Upstream{RecheckWindow: "30d"},
		Cache:       Cache{ExperimentMetadataTTL: "30d", SourceStatusTTL: "1d", ReferenceMetadataTTL: "90d", RawResponseTTL: "90d"},
		Experiments: map[string]Experiment{},
		LogLevel:    slog.LevelInfo,
	}
}

// KeyError is a key the configuration does not know, or a value it does
// not accept.
type KeyError struct {
	Line   int
	Entry  string
	Reason string
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("configuration line %d: %s: %s", e.Line, e.Entry, e.Reason)
}

// CredentialError is a credential written in the configuration
// (CONFIDENTIALITY.md §5.4). It names the key and the line, never the value.
type CredentialError struct {
	Line  int
	Entry string
}

func (e *CredentialError) Error() string {
	return fmt.Sprintf("configuration line %d: %s looks like a credential, and a credential never goes in the configuration: declare credential_env, credential_command or credential_file instead", e.Line, e.Entry)
}

// ClassificationError is a source without its classification: there is no
// default and no inference (CONFIDENTIALITY.md §2).
type ClassificationError struct {
	Line   int
	Source string
	Value  string
}

func (e *ClassificationError) Error() string {
	if e.Value == "" {
		return fmt.Sprintf("configuration line %d: source %s has no classification: declare classification = \"public\" or \"restricted\"", e.Line, e.Source)
	}
	return fmt.Sprintf("configuration line %d: source %s: classification %q is neither public nor restricted", e.Line, e.Source, e.Value)
}

var credentialKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_?key|credential|bearer)`)

var credentialOrigins = map[string]bool{"credential_env": true, "credential_command": true, "credential_file": true, "credential_in_query": true}

var (
	durationValue = regexp.MustCompile(`^[1-9][0-9]*[smhd]$`)
	sizeValue     = regexp.MustCompile(`^[1-9][0-9]*(B|KB|MB|GB|TB)$`)
	envName       = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

type field struct {
	kind  kind
	check func(v value) string
}

func positive(v value) string {
	if v.num < 1 {
		return "must be at least 1"
	}
	return ""
}

func nonNegative(v value) string {
	if v.num < 0 {
		return "must not be negative"
	}
	return ""
}

func duration(v value) string {
	if !durationValue.MatchString(v.text) {
		return fmt.Sprintf("%q is not a duration such as \"30d\", \"12h\", \"90m\" or \"45s\"", v.text)
	}
	return ""
}

func size(v value) string {
	if !sizeValue.MatchString(v.text) {
		return fmt.Sprintf("%q is not a size such as \"20GB\"", v.text)
	}
	return ""
}

func oneOf(allowed ...string) func(value) string {
	return func(v value) string {
		for _, a := range allowed {
			if v.text == a {
				return ""
			}
		}
		return fmt.Sprintf("%q is not one of %s", v.text, strings.Join(allowed, ", "))
	}
}

func nonEmpty(v value) string {
	if strings.TrimSpace(v.text) == "" {
		return "must not be empty"
	}
	return ""
}

func assetKinds(v value) string {
	seen := map[string]bool{}
	for _, kind := range v.list {
		if kind != "gtf" && kind != "fasta" && kind != "transcripts" {
			return fmt.Sprintf("%q is none of gtf, fasta, transcripts", kind)
		}
		if seen[kind] {
			return fmt.Sprintf("%q is listed twice", kind)
		}
		seen[kind] = true
	}
	return ""
}

func environmentName(v value) string {
	if !envName.MatchString(v.text) {
		return fmt.Sprintf("%q is not the name of an environment variable", v.text)
	}
	return ""
}

var schema = map[string]map[string]field{
	"study": {
		"name": {kindString, nonEmpty},
		"db":   {kindString, nonEmpty},
		"mode": {kindString, oneOf("strict", "permissive")},
	},
	"sources": {
		"classification":      {kindString, nil},
		"rate_limit":          {kindInt, positive},
		"credential_env":      {kindString, environmentName},
		"credential_command":  {kindString, nonEmpty},
		"credential_file":     {kindString, nonEmpty},
		"credential_in_query": {kindBool, nil},
		"email":               {kindString, nonEmpty},
	},
	"download": {
		"workers":   {kindInt, positive},
		"retry_max": {kindInt, nonNegative},
		"resume":    {kindBool, nil},
	},
	"verify": {
		"workers":      {kindInt, positive},
		"scrub_window": {kindString, duration},
		"scrub_io_cap": {kindString, size},
	},
	"upstream": {
		"recheck_window": {kindString, duration},
	},
	"cache": {
		"experiment_metadata_ttl": {kindString, duration},
		"file_status_ttl":         {kindString, duration},
		"reference_metadata_ttl":  {kindString, duration},
		"raw_response_ttl":        {kindString, duration},
	},
	"reference": {
		"assembly": {kindString, nonEmpty},
		"release":  {kindString, nonEmpty},
		"assets":   {kindStrings, assetKinds},
	},
	"results": {
		"table":  {kindString, nonEmpty},
		"fields": {kindStrings, nil},
	},
	"experiments": {
		"type":   {kindString, nonEmpty},
		"source": {kindString, nonEmpty},
	},
}

var named = map[string]bool{"sources": true, "experiments": true}

func sectionOf(header string) (section, id string, err error) {
	section, id, nested := strings.Cut(header, ".")
	if _, ok := schema[section]; !ok {
		return "", "", fmt.Errorf("unknown section [%s]", header)
	}
	if named[section] != nested {
		if nested {
			return "", "", fmt.Errorf("section [%s] takes no name", section)
		}
		return "", "", fmt.Errorf("section [%s] needs a name, such as [%s.<id>]", section, section)
	}
	return section, id, nil
}

// Parse reads a configuration. base is the configuration file: a relative
// db or credential_file is relative to its directory. The result is the
// defaults with the configuration over them.
func Parse(src []byte, base secret.Name) (Config, error) {
	doc, err := parseDocument(src)
	if err != nil {
		return Config{}, err
	}
	cfg := Default()
	cfg.Study.DB = secret.NewName(fsaccess.Resolve(base.Raw, DefaultDatabase))
	for _, header := range doc.order {
		t := doc.tables[header]
		section, id, err := sectionOf(header)
		if err != nil {
			return Config{}, &SyntaxError{Line: t.line, Reason: err.Error()}
		}
		if err := checkKeys(t, schema[section]); err != nil {
			return Config{}, err
		}
		if err := apply(&cfg, section, id, t, base); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func sortedKeys(t *table) []string {
	keys := make([]string, 0, len(t.keys))
	for k := range t.keys {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return t.keys[keys[i]].line < t.keys[keys[j]].line })
	return keys
}

func checkKeys(t *table, fields map[string]field) error {
	for _, k := range sortedKeys(t) {
		v := t.keys[k]
		if credentialKey.MatchString(k) && !credentialOrigins[k] {
			return &CredentialError{Line: v.line, Entry: k}
		}
		f, ok := fields[k]
		if !ok {
			return &KeyError{Line: v.line, Entry: k, Reason: fmt.Sprintf("unknown key in [%s]", t.header)}
		}
		if v.kind != f.kind {
			return &KeyError{Line: v.line, Entry: k, Reason: "must be " + f.kind.String()}
		}
		if f.check != nil {
			if reason := f.check(v); reason != "" {
				return &KeyError{Line: v.line, Entry: k, Reason: reason}
			}
		}
	}
	return nil
}

func apply(cfg *Config, section, id string, t *table, base secret.Name) error {
	k := t.keys
	text := func(entry string, into *string) {
		if v, ok := k[entry]; ok {
			*into = v.text
		}
	}
	num := func(entry string, into *int) {
		if v, ok := k[entry]; ok {
			*into = int(v.num)
		}
	}
	path := func(entry string, into *secret.Name) {
		if v, ok := k[entry]; ok {
			*into = resolve(v.text, base)
		}
	}
	switch section {
	case "study":
		text("name", &cfg.Study.ID)
		path("db", &cfg.Study.DB)
		text("mode", &cfg.Study.Mode)
	case "sources":
		var s Source
		c, ok := k["classification"]
		if !ok {
			return &ClassificationError{Line: t.line, Source: id}
		}
		if c.text != "public" && c.text != "restricted" {
			return &ClassificationError{Line: c.line, Source: id, Value: c.text}
		}
		s.Classification = c.text
		num("rate_limit", &s.RateLimit)
		text("credential_env", &s.CredentialEnv)
		text("credential_command", &s.CredentialCommand)
		path("credential_file", &s.CredentialFile)
		if v, ok := k["credential_in_query"]; ok {
			s.CredentialInQuery = v.flag
		}
		text("email", &s.Email)
		cfg.Sources[id] = s
	case "download":
		num("workers", &cfg.Download.Workers)
		num("retry_max", &cfg.Download.RetryMax)
		if v, ok := k["resume"]; ok {
			cfg.Download.Resume = v.flag
		}
	case "verify":
		num("workers", &cfg.Verify.Workers)
		text("scrub_window", &cfg.Verify.ScrubWindow)
		text("scrub_io_cap", &cfg.Verify.ScrubIOCap)
	case "upstream":
		text("recheck_window", &cfg.Upstream.RecheckWindow)
	case "cache":
		text("experiment_metadata_ttl", &cfg.Cache.ExperimentMetadataTTL)
		text("file_status_ttl", &cfg.Cache.SourceStatusTTL)
		text("reference_metadata_ttl", &cfg.Cache.ReferenceMetadataTTL)
		text("raw_response_ttl", &cfg.Cache.RawResponseTTL)
	case "reference":
		text("assembly", &cfg.Reference.Assembly)
		text("release", &cfg.Reference.Release)
		if v, ok := k["assets"]; ok {
			cfg.Reference.Assets = v.list
		}
	case "results":
		text("table", &cfg.Results.Table)
		if v, ok := k["fields"]; ok {
			cfg.Results.Fields = v.list
		}
	case "experiments":
		var e Experiment
		text("type", &e.Type)
		text("source", &e.Source)
		cfg.Experiments[id] = e
	}
	return nil
}

func resolve(text string, base secret.Name) secret.Name {
	if filepath.IsAbs(text) {
		return secret.NewName(filepath.Clean(text))
	}
	return secret.NewName(fsaccess.Resolve(base.Raw, text))
}

// Load reads the configuration file name.
func Load(name secret.Name) (Config, error) {
	f, err := fsaccess.Open(name.Raw)
	if err != nil {
		return Config{}, fmt.Errorf("configuration %s: %w", name, err)
	}
	defer f.Close()
	src, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return Config{}, fmt.Errorf("configuration %s: %w", name, err)
	}
	if len(src) > MaxBytes {
		return Config{}, fmt.Errorf("configuration %s is larger than %d bytes", name, MaxBytes)
	}
	cfg, err := Parse(src, name)
	if err != nil {
		return Config{}, fmt.Errorf("configuration %s: %w", name, err)
	}
	return cfg, nil
}

// EnvError is an environment variable whose value the configuration does
// not accept.
type EnvError struct {
	Variable string
	Reason   string
}

func (e *EnvError) Error() string { return e.Variable + ": " + e.Reason }

var logLevels = map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError}

// ApplyEnv lays the environment over the configuration: COLLIGO_DB_PATH (a
// relative path is relative to the working directory), COLLIGO_LOG_LEVEL
// and COLLIGO_SYNC_DIRS (directories separated as in PATH). An empty
// variable is unset.
func (c *Config) ApplyEnv(getenv func(string) string) error {
	if v := getenv("COLLIGO_DB_PATH"); v != "" {
		abs, err := fsaccess.Absolute(secret.NewName(v).Raw)
		if err != nil {
			return &EnvError{Variable: "COLLIGO_DB_PATH", Reason: err.Error()}
		}
		c.Study.DB = secret.NewName(abs)
	}
	if v := getenv("COLLIGO_LOG_LEVEL"); v != "" {
		level, ok := logLevels[v]
		if !ok {
			return &EnvError{Variable: "COLLIGO_LOG_LEVEL", Reason: fmt.Sprintf("%q is not one of debug, info, warn, error", v)}
		}
		c.LogLevel = level
	}
	if v := getenv("COLLIGO_SYNC_DIRS"); v != "" {
		c.SyncDirs = nil
		for _, dir := range filepath.SplitList(v) {
			if dir != "" {
				c.SyncDirs = append(c.SyncDirs, secret.NewName(dir))
			}
		}
	}
	return nil
}

// Flags are the flags of the heavy door that change the configuration.
// A zero field is a flag not given.
type Flags struct {
	DB          secret.Name
	JournalMode string
	Jobs        int
	Quiet       bool
	Debug       bool
}

// ApplyFlags lays the flags over the configuration, last of all.
func (c *Config) ApplyFlags(f Flags) error {
	if f.DB != (secret.Name{}) {
		abs, err := fsaccess.Absolute(f.DB.Raw)
		if err != nil {
			return fmt.Errorf("--db: %w", err)
		}
		c.Study.DB = secret.NewName(abs)
	}
	switch f.JournalMode {
	case "", "wal", "delete":
		if f.JournalMode != "" {
			c.JournalMode = f.JournalMode
		}
	default:
		return fmt.Errorf("--journal-mode %q is neither wal nor delete", f.JournalMode)
	}
	if f.Jobs < 0 {
		return errors.New("--jobs must be at least 1")
	}
	if f.Jobs > 0 {
		c.Download.Workers = f.Jobs
	}
	if f.Quiet {
		c.LogLevel = slog.LevelError
	}
	if f.Debug {
		c.LogLevel = slog.LevelDebug
	}
	return nil
}

type canonicalSource struct {
	Classification    string `json:"classification"`
	RateLimit         int    `json:"rate_limit"`
	CredentialOrigin  string `json:"credential_origin"`
	CredentialInQuery bool   `json:"credential_in_query"`
	Contact           bool   `json:"email_set"`
}

type canonical struct {
	Study       map[string]string          `json:"study"`
	Sources     map[string]canonicalSource `json:"sources"`
	Download    Download                   `json:"download"`
	Verify      Verify                     `json:"verify"`
	Upstream    Upstream                   `json:"upstream"`
	Cache       Cache                      `json:"cache"`
	Reference   Reference                  `json:"reference"`
	Results     Results                    `json:"results"`
	Experiments map[string]Experiment      `json:"experiments"`
	JournalMode string                     `json:"journal_mode"`
}

func origin(s Source) string {
	switch {
	case s.CredentialEnv != "":
		return "env"
	case s.CredentialCommand != "":
		return "command"
	case s.CredentialFile != (secret.Name{}):
		return "file"
	}
	return ""
}

// Hash is the canonical hash of the configuration that tool_runs records
// as config_hash (RELIABILITY.md M8): the BLAKE3 of its canonical JSON, map
// keys sorted. It holds what changes how data is acquired and verified,
// and leaves out what only says where things are on this machine or who
// asks: the database path, the log level, the cloud-sync directories, the
// name of the credential variable or command, and the e-mail, of which
// only the presence counts.
func (c Config) Hash() (string, error) {
	sources := map[string]canonicalSource{}
	for id, s := range c.Sources {
		sources[id] = canonicalSource{Classification: s.Classification, RateLimit: s.RateLimit, CredentialOrigin: origin(s), CredentialInQuery: s.CredentialInQuery, Contact: s.Email != ""}
	}
	fields := c.Results.Fields
	if fields == nil {
		fields = []string{}
	}
	doc := canonical{
		Study:       map[string]string{"name": c.Study.ID, "mode": c.Study.Mode},
		Sources:     sources,
		Download:    c.Download,
		Verify:      c.Verify,
		Upstream:    c.Upstream,
		Cache:       c.Cache,
		Reference:   c.Reference,
		Results:     Results{Table: c.Results.Table, Fields: fields},
		Experiments: c.Experiments,
		JournalMode: c.JournalMode,
	}
	if doc.Experiments == nil {
		doc.Experiments = map[string]Experiment{}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	sum := blake3.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Getenv is the environment of the process, for ApplyEnv.
func Getenv(variable string) string { return os.Getenv(variable) }

// Window is a duration of the configuration ("90d", "12h", "30m", "45s")
// as a time.Duration: the scrub window of [verify], the recheck window of
// [upstream].
func Window(text string) (time.Duration, error) {
	if !durationValue.MatchString(text) {
		return 0, fmt.Errorf("%q is not a duration such as \"30d\", \"12h\", \"90m\" or \"45s\"", text)
	}
	n, err := strconv.ParseInt(text[:len(text)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is too long a duration", text)
	}
	unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[text[len(text)-1]]
	if n > int64(math.MaxInt64/unit) {
		return 0, fmt.Errorf("%q is too long a duration", text)
	}
	return time.Duration(n) * unit, nil
}
