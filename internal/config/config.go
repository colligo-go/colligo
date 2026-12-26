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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"lukechampine.com/blake3"

	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/library"
	"github.com/colligo-go/colligo/secret"
)

const MaxBytes = 1 << 20

// DefaultDatabase is the database of a study whose configuration names
// none: study.db next to the configuration, or in the working directory.
const DefaultDatabase = "study.db"

type Study struct {
	ID   string
	DB   secret.Name
	Mode string
}

// Source is a [sources.<id>] section. A RateLimit of 0 is not set. The
// credentials say where the key of the source is, and never hold it.
type Source struct {
	Classification string
	RateLimit      int
	CredentialFile secret.Name
	CredentialEnv  string
}

// Download is the [download] section. Resume false is refused by fetch
// until downloading from byte 0 every time exists.
type Download struct {
	Workers     int
	Connections int
	RetryMax    int
	Resume      bool
}

type Verify struct {
	Workers     int
	ScrubWindow string
	ScrubIOCap  string
}

// Upstream is the [upstream] section: how long a study goes without asking its
// sources again before status says so.
type Upstream struct {
	RecheckWindow string
}

// Reference is the [reference] section: the assets fetch downloads of a
// release (gtf, fasta, transcripts), the first two when none is given, and the
// assembly and the release that the study is made with, empty when not declared.
type Reference struct {
	Assets   []string
	Assembly string `json:",omitempty"`
	Release  string `json:",omitempty"`
}

// Results is the [results] section: the table that Scribo writes and the fields
// that every sample must have in it (CONTRACT.md §7).
type Results struct {
	Table  string
	Fields []string
}

type Experiment struct {
	Type      string
	Chemistry string    `json:",omitempty"`
	LeftOut   []LeftOut `json:",omitempty"`
}

// LeftOut is what the study goes without, and why: a Run, or a File that its
// source no longer declares. Only one of the two is set. A name with a dot is a
// File here, and the run of a source of another module may have such an id.
type LeftOut struct {
	Run    string
	File   secret.Name
	Reason string
}

// OfPublicArchive reports whether l is a file or a run as the public archives
// number them, the only runs that a source of colligo lists.
func (l LeftOut) OfPublicArchive() bool {
	return l.Run == "" || publicRun.MatchString(l.Run)
}

// Config is the effective configuration: the defaults, then the TOML, then
// the environment, then the flags.
type Config struct {
	Study       Study
	Sources     map[string]Source
	Download    Download
	Verify      Verify
	Upstream    Upstream
	Reference   Reference
	Results     Results
	Experiments map[string]Experiment
	LogLevel    slog.Level
	JournalMode string
}

// Default is the configuration with nothing set: the database study.db in
// the working directory.
func Default() Config {
	return Config{
		Study:       Study{DB: secret.NewName(DefaultDatabase), Mode: "strict"},
		Sources:     map[string]Source{},
		Download:    Download{Workers: 8, Connections: 1, RetryMax: 5, Resume: true},
		Verify:      Verify{Workers: 2, ScrubWindow: "90d", ScrubIOCap: "20GB"},
		Upstream:    Upstream{RecheckWindow: "30d"},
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
	return fmt.Sprintf("configuration line %d: %s looks like a credential, and a credential never goes in the configuration; no source of this version needs one", e.Line, e.Entry)
}

// ClassificationError is a source without its classification: there is no
// default and no inference (CONFIDENTIALITY.md §2).
type ClassificationError struct {
	Line   int
	Source string
}

func (e *ClassificationError) Error() string {
	return fmt.Sprintf("configuration line %d: source %s must declare classification = \"public\" or \"restricted\"", e.Line, e.Source)
}

var credentialKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_?key|credential|bearer)`)

var planned = map[string]bool{
	"sources.credential_command":    true,
	"sources.credential_in_query":   true,
	"sources.email":                 true,
	"cache.experiment_metadata_ttl": true,
	"cache.file_status_ttl":         true,
	"cache.reference_metadata_ttl":  true,
	"cache.raw_response_ttl":        true,
	"experiments.source":            true,
}

const notInUse = "no command of this version uses it: remove it, so that nobody relies on it"

var (
	durationValue = regexp.MustCompile(`^[1-9][0-9]*[smhd]$`)
	sizeValue     = regexp.MustCompile(`^[1-9][0-9]*(B|KB|MB|GB|TB)$`)
	publicRun     = regexp.MustCompile(`^(?:[SED]RR[0-9]+|ENCFF[0-9]{3}[A-Z]{3})$`)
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
	if _, err := Window(v.text); err != nil {
		return err.Error()
	}
	return ""
}

func size(v value) string {
	if _, err := Size(v.text); err != nil {
		return err.Error()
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
		return "must be one of " + strings.Join(allowed, ", ")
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
			return "takes only gtf, fasta and transcripts"
		}
		if seen[kind] {
			return fmt.Sprintf("%q is listed twice", kind)
		}
		seen[kind] = true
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
		"classification":  {kindString, nil},
		"rate_limit":      {kindInt, positive},
		"credential_file": {kindString, nonEmpty},
		"credential_env":  {kindString, environment},
	},
	"download": {
		"workers":     {kindInt, positive},
		"connections": {kindInt, positive},
		"retry_max":   {kindInt, nonNegative},
		"resume":      {kindBool, nil},
	},
	"verify": {
		"workers":      {kindInt, positive},
		"scrub_window": {kindString, duration},
		"scrub_io_cap": {kindString, size},
	},
	"upstream": {
		"recheck_window": {kindString, duration},
	},
	"cache": {},
	"reference": {
		"assets":   {kindStrings, assetKinds},
		"assembly": {kindString, nonEmpty},
		"release":  {kindString, nonEmpty},
	},
	"results": {
		"table":  {kindString, nonEmpty},
		"fields": {kindStrings, nil},
	},
	"experiments": {
		"type":      {kindString, oneOf(library.Types()...)},
		"chemistry": {kindString, oneOf(library.Chemistries()...)},
		"left_out":  {kindStrings, nil},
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

// Parse reads a configuration over the defaults. base is the configuration
// file: a relative db is relative to its directory.
func Parse(src []byte, base secret.Name) (Config, error) {
	doc, err := parseDocument(src)
	if err != nil {
		return Config{}, err
	}
	cfg := Default()
	cfg.Study.DB = base.Dir().Join(secret.NewName(DefaultDatabase))
	for _, header := range doc.order {
		t := doc.tables[header]
		section, id, err := sectionOf(header)
		if err != nil {
			return Config{}, &SyntaxError{Line: t.line, Reason: err.Error()}
		}
		if err := checkKeys(t, section); err != nil {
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

func checkKeys(t *table, section string) error {
	for _, k := range sortedKeys(t) {
		v := t.keys[k]
		if planned[section+"."+k] {
			return &KeyError{Line: v.line, Entry: k, Reason: notInUse}
		}
		f, ok := schema[section][k]
		if !ok && credentialKey.MatchString(k) {
			return &CredentialError{Line: v.line, Entry: k}
		}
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
	switch section {
	case "study":
		text("name", &cfg.Study.ID)
		if v, ok := k["db"]; ok {
			cfg.Study.DB = resolve(v.text, base)
		}
		text("mode", &cfg.Study.Mode)
	case "sources":
		var s Source
		c, ok := k["classification"]
		if !ok {
			return &ClassificationError{Line: t.line, Source: id}
		}
		if c.text != "public" && c.text != "restricted" {
			return &ClassificationError{Line: c.line, Source: id}
		}
		s.Classification = c.text
		num("rate_limit", &s.RateLimit)
		if err := s.locateKey(k, base); err != nil {
			return err
		}
		cfg.Sources[id] = s
	case "download":
		num("workers", &cfg.Download.Workers)
		num("connections", &cfg.Download.Connections)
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
	case "reference":
		if v, ok := k["assets"]; ok {
			cfg.Reference.Assets = v.list
		}
		text("assembly", &cfg.Reference.Assembly)
		text("release", &cfg.Reference.Release)
	case "results":
		text("table", &cfg.Results.Table)
		if v, ok := k["fields"]; ok {
			cfg.Results.Fields = v.list
		}
		if cfg.Results.Table == "" || len(cfg.Results.Fields) == 0 {
			return &KeyError{Line: t.line, Entry: "[results]", Reason: "needs both table and fields, the columns of it that every sample must have a value in"}
		}
	case "experiments":
		for other := range cfg.Experiments {
			if strings.EqualFold(other, id) {
				return &SyntaxError{Line: t.line, Reason: fmt.Sprintf("[experiments.%s] and [experiments.%s] are the same experiment: keep one of them", other, id)}
			}
		}
		var e Experiment
		text("type", &e.Type)
		text("chemistry", &e.Chemistry)
		left := k["left_out"]
		for i, entry := range left.list {
			if err := e.leaveOut(entry); err != nil {
				return &KeyError{Line: left.line, Entry: "left_out", Reason: fmt.Sprintf("entry %d %v", i+1, err)}
			}
		}
		cfg.Experiments[id] = e
	}
	return nil
}

func (e *Experiment) leaveOut(entry string) error {
	name, reason, _ := strings.Cut(entry, ": ")
	l, file := LeftOut{Reason: strings.TrimSpace(reason)}, secret.NewName(name)
	malformed := errors.New("must be a run or the name of a file, a colon, a space and why, such as \"SRR0000002: suppressed by the archive\"")
	switch {
	case l.Reason == "" || strings.ContainsFunc(l.Reason, unicode.IsControl) || fsaccess.CheckFileName(file.Raw) != nil:
		return malformed
	case strings.Contains(name, "."):
		l.File = file
	case strings.ContainsFunc(name, unicode.IsSpace):
		return malformed
	default:
		l.Run = name
	}
	if slices.ContainsFunc(e.LeftOut, func(o LeftOut) bool { return o.Run == l.Run && o.File == l.File }) {
		return errors.New("names what an earlier one does")
	}
	e.LeftOut = append(e.LeftOut, l)
	return nil
}

func resolve(text string, base secret.Name) secret.Name {
	if filepath.IsAbs(text) {
		return secret.NewName(filepath.Clean(text))
	}
	return base.Dir().Join(secret.NewName(text))
}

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

// ApplyEnv lays the environment over the configuration. A relative
// COLLIGO_DB_PATH is relative to the working directory, and an empty variable
// is unset.
func (c *Config) ApplyEnv(getenv func(string) string) error {
	if v := getenv("COLLIGO_DB_PATH"); v != "" {
		db, err := secret.NewName(v).Absolute()
		if err != nil {
			return &EnvError{Variable: "COLLIGO_DB_PATH", Reason: err.Error()}
		}
		c.Study.DB = db
	}
	if v := getenv("COLLIGO_LOG_LEVEL"); v != "" {
		level, ok := logLevels[v]
		if !ok {
			return &EnvError{Variable: "COLLIGO_LOG_LEVEL", Reason: "must be one of debug, info, warn, error"}
		}
		c.LogLevel = level
	}
	return nil
}

// Flags are the flags of the heavy door that change the configuration.
// A zero field is a flag not given.
type Flags struct {
	DB          secret.Name
	Mode        string
	JournalMode string
	Jobs        int
	Connections int
	Quiet       bool
	Debug       bool
}

func (c *Config) ApplyFlags(f Flags) error {
	if f.DB != (secret.Name{}) {
		db, err := f.DB.Absolute()
		if err != nil {
			return fmt.Errorf("--db: %w", err)
		}
		c.Study.DB = db
	}
	switch f.JournalMode {
	case "", "wal", "delete":
		if f.JournalMode != "" {
			c.JournalMode = f.JournalMode
		}
	default:
		return fmt.Errorf("--journal-mode %q is neither wal nor delete", f.JournalMode)
	}
	if f.Mode != "" {
		c.Study.Mode = f.Mode
	}
	if f.Jobs < 0 {
		return errors.New("--jobs must be at least 1")
	}
	if f.Jobs > 0 {
		c.Download.Workers = f.Jobs
	}
	if f.Connections < 0 {
		return errors.New("--connections must be at least 1")
	}
	if f.Connections > 0 {
		c.Download.Connections = f.Connections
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
	Classification string `json:"classification"`
	RateLimit      int    `json:"rate_limit"`
}

type canonical struct {
	Study       map[string]string          `json:"study"`
	Sources     map[string]canonicalSource `json:"sources"`
	Download    Download                   `json:"download"`
	Verify      Verify                     `json:"verify"`
	Reference   Reference                  `json:"reference"`
	Results     Results                    `json:"results"`
	Experiments map[string]Experiment      `json:"experiments"`
	JournalMode string                     `json:"journal_mode"`
}

// Restricted reports whether the study is: one with a restricted source is
// restricted as a whole (CONFIDENTIALITY.md §2).
func (c Config) Restricted() bool {
	for _, s := range c.Sources {
		if s.Classification == "restricted" {
			return true
		}
	}
	return false
}

// Experiment is what [experiments.<id>] declares, whatever the letter case of
// either name, and the zero value when there is no such section.
func (c Config) Experiment(id string) Experiment {
	for section, e := range c.Experiments {
		if strings.EqualFold(section, id) {
			return e
		}
	}
	return Experiment{}
}

// Hash is the config_hash of tool_runs (RELIABILITY.md M8): the BLAKE3 of
// the canonical JSON of what changes how data is acquired and verified. The
// database path, the log level and the recheck window are left out.
func (c Config) Hash() (string, error) {
	raw, err := c.Canonical()
	if err != nil {
		return "", err
	}
	sum := blake3.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Canonical is the JSON whose BLAKE3 is Hash. A study keeps it, so that a later
// run can tell which keys changed (Changed).
func (c Config) Canonical() ([]byte, error) {
	sources := map[string]canonicalSource{}
	for id, s := range c.Sources {
		sources[id] = canonicalSource{Classification: s.Classification, RateLimit: s.RateLimit}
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
		Reference:   c.Reference,
		Results:     Results{Table: c.Results.Table, Fields: fields},
		Experiments: c.Experiments,
		JournalMode: c.JournalMode,
	}
	if doc.Experiments == nil {
		doc.Experiments = map[string]Experiment{}
	}
	return json.Marshal(doc)
}

func Getenv(variable string) string { return os.Getenv(variable) }

// Window is a duration of the configuration ("90d", "12h", "30m", "45s")
// as a time.Duration.
func Window(text string) (time.Duration, error) {
	if !durationValue.MatchString(text) {
		return 0, errors.New("must be a duration such as \"30d\", \"12h\", \"90m\" or \"45s\"")
	}
	n, err := strconv.ParseInt(text[:len(text)-1], 10, 64)
	if err != nil {
		return 0, errors.New("too long a duration")
	}
	unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[text[len(text)-1]]
	if n > int64(math.MaxInt64/unit) {
		return 0, errors.New("too long a duration")
	}
	return time.Duration(n) * unit, nil
}

// Size reads a size as the configuration writes it: a whole number above 0
// followed by B, KB, MB, GB or TB, each a thousand of the one before.
func Size(text string) (int64, error) {
	if !sizeValue.MatchString(text) {
		return 0, errors.New("must be a size such as \"20GB\"")
	}
	digits := strings.TrimRight(text, "BKMGT")
	n, err := strconv.ParseInt(digits, 10, 64)
	unit := map[string]int64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12}[text[len(digits):]]
	if err != nil || n > math.MaxInt64/unit {
		return 0, errors.New("too large a size")
	}
	return n * unit, nil
}
