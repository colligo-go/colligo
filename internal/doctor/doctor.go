// Package doctor examines where a study runs (RELIABILITY.md §4): the program,
// the disk, the database, the clock and the sources. What it says names nothing
// of the study, so that it can be pasted in public.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
	"modernc.org/sqlite"

	"github.com/colligo-go/colligo/internal/checksum"
	"github.com/colligo-go/colligo/internal/custody"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/internal/identity"
	"github.com/colligo-go/colligo/internal/render/format"
	"github.com/colligo-go/colligo/internal/store"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

const (
	spaceMargin    = 1.05
	nearlyFull     = 0.95
	hostsAtTheTime = 8
)

// State is how a check ended.
type State string

const (
	OK         State = "ok"
	NotChecked State = "not_checked"
	Advisory   State = "advisory"
	Blocking   State = "blocking"
	Fatal      State = "fatal"
)

// Check is one thing that was examined. Detail is made of fixed texts and
// numbers.
type Check struct {
	ID     string `json:"id"`
	State  State  `json:"state"`
	Detail string `json:"detail"`
}

type Report struct{ Checks []Check }

// Count is how many checks ended in one of the states given.
func (r Report) Count(states ...State) int {
	n := 0
	for _, c := range r.Checks {
		if slices.Contains(states, c.State) {
			n++
		}
	}
	return n
}

func (r Report) ExitCode() int {
	switch {
	case r.Count(Fatal) > 0:
		return verifier.ExitFatal
	case r.Count(Blocking) > 0:
		return verifier.ExitIncomplete
	}
	return verifier.ExitOK
}

// Source is a source of the configuration by the ID that a report may show. Key
// says of the credential only whether it is there. A source without Hosts is not
// asked.
type Source struct {
	ID    string
	Hosts []string
	Key   Credential
	Limit string
}

// Credential is what is known of the key of a source: Err, as config.Source.Key
// gives it, quotes nothing of what it read.
type Credential struct {
	Taken bool
	Given bool
	Err   error
}

// Options say where the study is. Study is nil when it has no database, or when
// it did not open, and OpenErr says why. Reach asks an address for anything, and
// nil asks no source.
type Options struct {
	DB         secret.Name
	Restricted bool
	Accepted   store.Exposure
	FS         fsaccess.FS
	Study      *store.Store
	OpenErr    error
	Sources    []Source
	Reach      func(ctx context.Context, host string) error
}

// Examine makes every check, and one that fails stops no other. Its error is
// only that of ctx.
func Examine(ctx context.Context, o Options) (Report, error) {
	r := Report{Checks: []Check{
		knownHashes(),
		o.syncedFolder(),
		o.permissions(),
		o.writes(),
		o.space(ctx),
		o.database(ctx),
		o.clock(ctx),
		o.canary(ctx),
		o.interrupted(),
	}}
	asked, err := o.sources(ctx)
	if err := errors.Join(err, ctx.Err()); err != nil {
		return Report{}, err
	}
	r.Checks = append(r.Checks, asked...)
	return r, nil
}

func knownHashes() Check {
	if err := errors.Join(checksum.Verify(), identity.Verify()); err != nil {
		return Check{"known_hashes", Fatal, "a hash gives another value than the known one of its test vector: the program or this machine is suspect"}
	}
	return Check{"known_hashes", OK, "BLAKE3, MD5, SHA-256 and sha512t24u give the known values of their test vectors"}
}

func (o Options) file() secret.Name {
	if file, err := o.DB.RealPath(); err == nil {
		return file
	}
	return o.DB
}

func (o Options) withoutStudy(id string) Check {
	if o.OpenErr != nil {
		return Check{id, NotChecked, "the study database did not open"}
	}
	return Check{id, NotChecked, "there is no study database yet: fetch and adopt make it"}
}

func (o Options) syncedFolder() Check {
	switch synced := store.Synced(o.DB, o.Accepted.SyncedFolders) || store.Synced(o.file(), o.Accepted.SyncedFolders); {
	case !synced:
		return Check{"synced_folder", OK, "the study is in no folder that is known to be copied to a cloud"}
	case o.Restricted && !o.Accepted.SyncedFolder:
		return Check{"synced_folder", Blocking, "a restricted study is in a folder that is copied to a cloud: move it out"}
	}
	return Check{"synced_folder", Advisory, "the study is in a folder that is copied to a cloud: the copy may take the database while it is written, and takes every partial download; move it out"}
}

func (o Options) permissions() Check {
	if !o.Restricted {
		return Check{"permissions", OK, "the study is public, and may be read by other users"}
	}
	file := o.file()
	for _, place := range []struct {
		what string
		name secret.Name
	}{
		{"folder of the study", file.Dir()},
		{"study database", file},
		{"log of the database", file.WithSuffix("-wal")},
		{"index of the log of the database", file.WithSuffix("-shm")},
		{"journal of the database", file.WithSuffix("-journal")},
	} {
		loose, err := fsaccess.OthersMayUse(place.name.Raw)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return Check{"permissions", Fatal, fmt.Sprintf("the permissions of the %s cannot be read: %s", place.what, cause(err))}
		case loose:
			state := Blocking
			if o.Accepted.LoosePermissions {
				state = Advisory
			}
			return Check{"permissions", state, fmt.Sprintf("a restricted study, and others may use the %s: run chmod go= on it", place.what)}
		}
	}
	return Check{"permissions", OK, "only its owner may use the folder of the study, the database and what SQLite keeps beside it"}
}

func (o Options) writes() Check {
	there, err := o.FS.Exists(o.DB.Dir().Raw)
	if err == nil && !there {
		return Check{"folder", NotChecked, "the folder of the study is not there yet: fetch and adopt make it"}
	}
	err = errors.Join(err, fsaccess.Probe(o.FS, o.DB.Dir()))
	if err == nil {
		return Check{"folder", OK, "a file written in the folder of the study took its final name in one step, and was removed"}
	}
	doing := "be used"
	if refused := (*fsaccess.ProbeError)(nil); errors.As(err, &refused) {
		doing = refused.Step
	}
	return Check{"folder", Fatal, fmt.Sprintf("the folder of the study does not let colligo %s: %s", doing, cause(err))}
}

func (o Options) space(ctx context.Context) Check {
	space, err := o.FS.Space(o.DB.Raw)
	if err != nil {
		return Check{"disk_space", NotChecked, "this system does not say how much of the disk is free"}
	}
	free := format.Size(space.Free) + " free"
	if o.Study == nil {
		return Check{"disk_space", nearly(space), free}
	}
	queue, err := o.Study.Queue(ctx)
	switch {
	case err != nil:
		return Check{"disk_space", Fatal, "what is still to download cannot be read from the study database"}
	case queue.Files == 0:
		return Check{"disk_space", nearly(space), free + ", and nothing is left to download"}
	}
	left := fmt.Sprintf("%s still to download, in %s", format.Size(queue.Bytes), format.Plural(queue.Files, "file", "files"))
	if queue.Unsized > 0 {
		left += fmt.Sprintf(", %d of them without a declared size", queue.Unsized)
	}
	if float64(space.Free) < float64(queue.Bytes)*spaceMargin {
		return Check{"disk_space", Blocking, free + ", and " + left + ": there is no room for it with the margin of 5% that fetch asks for"}
	}
	return Check{"disk_space", nearly(space), free + ", and " + left}
}

func nearly(space fsaccess.Space) State {
	if space.Used() >= nearlyFull {
		return Advisory
	}
	return OK
}

func (o Options) database(ctx context.Context) Check {
	if o.OpenErr != nil {
		return refusedDatabase(o.OpenErr)
	}
	if o.Study == nil {
		return o.withoutStudy("database")
	}
	version, settings, err := o.Study.Engine(ctx)
	if err != nil {
		return refusedDatabase(err)
	}
	return engine(version, settings, o.Study.Filesystem())
}

func engine(version string, settings []store.Setting, on store.Filesystem) Check {
	var read []string
	for _, s := range settings {
		read = append(read, s.Pragma+" "+s.Value)
	}
	detail := fmt.Sprintf("SQLite %s on %s, read back as %s", version, on.Type, strings.Join(read, ", "))
	if !on.Local {
		return Check{"database", Advisory, detail + "; the filesystem is not known to be local, so the database has no write-ahead log and is slower"}
	}
	return Check{"database", OK, detail}
}

func refusedDatabase(err error) Check {
	var pragma *store.PragmaError
	var mode *store.JournalModeError
	var exposed *store.ExposedError
	var contract *store.ContractError
	var schema *store.SchemaError
	switch {
	case errors.As(err, &pragma):
		return Check{"database", Fatal, fmt.Sprintf("SQLite did not obey PRAGMA %s: it is %s, and the study needs %s", pragma.Pragma, pragma.Got, pragma.Want)}
	case errors.As(err, &mode):
		return Check{"database", Blocking, fmt.Sprintf("a write-ahead log was asked for on %s, which is not known to be local: take --journal-mode off", mode.Kind)}
	case errors.As(err, &exposed):
		return Check{"database", Blocking, "it was not opened: " + exposed.Reason}
	case errors.As(err, &contract):
		return Check{"database", Fatal, "it was not opened: a table is not the one that this version shares with scribo"}
	case errors.As(err, &schema):
		return Check{"database", Fatal, "it was not opened: " + schema.Reason}
	}
	return Check{"database", Fatal, "it does not open: " + cause(err)}
}

func (o Options) clock(ctx context.Context) Check {
	if o.Study == nil {
		return o.withoutStudy("clock")
	}
	behind, err := o.Study.ClockBehind(ctx)
	switch {
	case err != nil:
		return Check{"clock", Fatal, "the last event of the study cannot be read"}
	case behind != nil:
		return Check{"clock", Blocking, fmt.Sprintf("this clock is %s behind the last event of the study: correct it, and no command that writes begins until then", behind.Last.Sub(behind.Now).Round(time.Second))}
	}
	return Check{"clock", OK, "this clock is not behind the last event of the study"}
}

func (o Options) canary(ctx context.Context) Check {
	folder := o.DB.Dir()
	there, err := o.FS.Exists(folder.Join(secret.NewName(fsaccess.CanaryFileName)).Raw)
	if err != nil || !there {
		return Check{"canary", NotChecked, "there is no file of known content yet: the next command that writes in the study makes it"}
	}
	if err := custody.Canary(ctx, folder); err != nil {
		return Check{"canary", Fatal, "a file of known content was read as another: the disk, the memory or the program is suspect, and not the data"}
	}
	return Check{"canary", OK, "a file of known content was read as it was written"}
}

func (o Options) interrupted() Check {
	if o.Study == nil {
		return o.withoutStudy("earlier_run")
	}
	in := o.Study.Interrupted()
	switch {
	case in == nil:
		return Check{"earlier_run", OK, "the last run ended"}
	case in.Running:
		return Check{"earlier_run", OK, "a " + in.Step + " is running now"}
	}
	var left []string
	for _, l := range []struct {
		n    int
		what string
	}{{in.NotDone, "not done"}, {in.NotAdopted, "not adopted"}, {in.NotVerified, "not verified"}, {in.Stale, "stale"}} {
		if l.n > 0 {
			left = append(left, fmt.Sprintf("%d %s", l.n, l.what))
		}
	}
	detail := "the last " + in.Step + " did not end"
	if len(left) > 0 {
		detail += ", and leaves files " + strings.Join(left, ", ")
	}
	return Check{"earlier_run", Advisory, detail + "; colligo status says how to go on"}
}

func (o Options) sources(ctx context.Context) ([]Check, error) {
	if len(o.Sources) == 0 {
		return []Check{{"sources", NotChecked, "the configuration names no source"}}, nil
	}
	silent := make([][]string, len(o.Sources))
	for i, s := range o.Sources {
		silent[i] = make([]string, len(s.Hosts))
	}
	var g errgroup.Group
	g.SetLimit(hostsAtTheTime)
	for i, s := range o.Sources {
		for j, host := range s.Hosts {
			if o.Reach == nil {
				continue
			}
			guard.Go(&g, func() error {
				if why := silence(o.Reach(ctx, host)); why != "" {
					silent[i][j] = fmt.Sprintf("%s (%s)", host, why)
				}
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	var out []Check
	for i, s := range o.Sources {
		out = append(out, s.check(o.Reach != nil, slices.DeleteFunc(silent[i], func(s string) bool { return s == "" })))
	}
	return out, nil
}

func (s Source) check(asked bool, silent []string) Check {
	state, said := OK, []string{}
	switch {
	case s.Key.Err != nil:
		state, said = Blocking, append(said, "its key cannot be used, "+s.Key.Err.Error())
	case s.Key.Given:
		said = append(said, "its key is there")
	case s.Key.Taken:
		said = append(said, "it takes a key, and the configuration gives none")
	}
	switch {
	case len(silent) > 0:
		state, said = Blocking, append(said, "no good answer from "+strings.Join(silent, ", "))
	case len(s.Hosts) == 0:
		said = append(said, "not a source of colligo itself, and not asked")
	case !asked:
		said = append(said, "not asked, as --offline says")
	default:
		said = append(said, format.Plural(len(s.Hosts), "host answers", "hosts answer"))
	}
	if s.Limit != "" {
		said = append(said, s.Limit)
	}
	if state == OK && (!asked || len(s.Hosts) == 0) {
		state = NotChecked
	}
	return Check{"source_" + s.ID, state, strings.Join(said, "; ")}
}

func silence(err error) string {
	var gaveUp *transport.RetryExhaustedError
	var later *transport.RetryAfterError
	switch {
	case errors.As(err, &gaveUp):
		return Kind(gaveUp.Err.Error())
	case errors.As(err, &later):
		return Kind(later.Error())
	}
	return ""
}

func cause(err error) string {
	var failure *sqlite.Error
	var number syscall.Errno
	switch {
	case errors.As(err, &failure):
		if text, known := sqlite.ErrorCodeString[failure.Code()&0xff]; known {
			return text
		}
	case errors.As(err, &number):
		return number.Error()
	}
	return "the reason is in the message of the command that failed"
}
