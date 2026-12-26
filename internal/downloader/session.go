package downloader

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"syscall"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/format"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/verifier"
	"github.com/colligo-go/colligo/logf"
	"github.com/colligo-go/colligo/model"
	"github.com/colligo-go/colligo/secret"
	"github.com/colligo-go/colligo/transport"
)

type session struct {
	d         *Downloader
	req       Request
	journal   Journal
	state     State
	part      secret.Name
	validator string
	dirSynced bool
	read      *reading
	result    Result
	lastErr   error
	cause     error
	reviving  bool
	attemptAt int64

	mu       sync.Mutex
	taken    []bool
	brings   []bool
	unsynced error
}

type reading struct {
	facts facts.Result
	stamp fsaccess.Stamp
}

func (s *session) run(ctx context.Context) (Result, error) {
	for {
		if err := ctx.Err(); err != nil {
			return s.outcome(), err
		}
		var err error
		switch status := s.state.Status(); status {
		case model.StatusPending:
			err = s.enqueue(ctx)
		case model.StatusQueued, model.StatusRetrying:
			err = s.begin(ctx)
		case model.StatusDownloading:
			err = s.download(ctx)
		case model.StatusFailed:
			err = s.retryOrGiveUp(ctx)
		case model.StatusVerifying:
			err = s.verify(ctx)
		case model.StatusValidating:
			err = s.validate(ctx)
		case model.StatusAbandoned:
			if !s.reviving {
				return s.outcome(), s.cause
			}
			s.reviving = false
			err = s.revive(ctx)
		case model.StatusDone, model.StatusInvalid, model.StatusSuperseded:
			return s.outcome(), s.cause
		default:
			return s.outcome(), &StateError{Name: s.req.Name, Status: status, Reason: "is not a state a download resumes from"}
		}
		if err != nil {
			return s.outcome(), err
		}
	}
}

func (s *session) outcome() Result {
	out := s.result
	out.Status = s.state.Status()
	return out
}

func (s *session) log(msg string, fields ...logf.Field) {
	s.d.logger.Debug(msg, append([]logf.Field{logf.Name("file", s.req.Name)}, fields...)...)
}

func (s *session) commit(ctx context.Context, next State, d Durability) error {
	if err := s.journal.Commit(context.WithoutCancel(ctx), next, d); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *session) moveTo(ctx context.Context, to model.Status, d Durability, edit func(*State)) error {
	next, err := s.state.transition(to, s.d.clock.Now())
	if err != nil {
		return err
	}
	if edit != nil {
		edit(&next)
	}
	s.log("download state", logf.Str("from", string(s.state.Status())), logf.Str("to", string(to)))
	return s.commit(ctx, next, d)
}

func (s *session) withValidator(st *State) { st.Validator = s.validator }

func (s *session) saveSafeOffset(ctx context.Context) error {
	next := s.state.clone()
	s.withValidator(&next)
	return s.commit(ctx, next, Lazy)
}

func (s *session) enqueue(ctx context.Context) error {
	exists, err := s.d.fs.Exists(s.req.Name.Raw)
	if err != nil {
		return &DiskError{Name: s.req.Name, Op: "stat", Err: err}
	}
	if exists {
		return &FinalExistsError{Name: s.req.Name}
	}
	return s.moveTo(ctx, model.StatusQueued, Lazy, nil)
}

func (s *session) begin(ctx context.Context) error {
	durability := Lazy
	if s.state.Status() == model.StatusQueued {
		size, err := fsaccess.SizeOf(s.d.fs, s.part.Raw)
		if err != nil {
			return &DiskError{Name: s.part, Op: "stat", Err: err}
		}
		if size > 0 {
			return &PartExistsError{Name: s.part}
		}
		durability = Durable
	}
	if err := s.moveTo(ctx, model.StatusDownloading, durability, nil); err != nil {
		return err
	}
	return s.download(ctx)
}

func (s *session) retryOrGiveUp(ctx context.Context) error {
	if s.state.Attempts >= s.d.maxAttempts {
		s.cause = &AbandonedError{Name: s.req.Name, Attempts: s.state.Attempts, Err: s.lastFailure()}
		return s.moveTo(ctx, model.StatusAbandoned, Lazy, nil)
	}
	delay := s.d.retryDelay(s.state.Attempts)
	s.d.logger.Warn("download will be retried", logf.Name("file", s.req.Name), logf.Str("delay", delay.String()), logf.Err(s.lastFailure()))
	if err := s.d.clock.Sleep(ctx, delay); err != nil {
		return err
	}
	return s.moveTo(ctx, model.StatusRetrying, Lazy, func(st *State) { st.Attempts++ })
}

func (s *session) revive(ctx context.Context) error {
	s.d.logger.Warn("abandoned download resumed with a fresh budget", logf.Name("file", s.req.Name), logf.Int("offset", s.state.safeOffset()))
	return s.moveTo(ctx, model.StatusRetrying, Lazy, func(st *State) { st.Attempts = 0 })
}

func (s *session) lastFailure() error {
	if s.lastErr == nil && s.state.LastError != "" {
		return errors.New(s.state.LastError)
	}
	return s.lastErr
}

func (s *session) spentBudget(cause error) func(*State) {
	failed := s.failedWith(cause)
	return func(st *State) {
		failed(st)
		st.Attempts = s.d.maxAttempts
	}
}

func (s *session) failedWith(cause error) func(*State) {
	return func(st *State) {
		st.Validator = s.validator
		st.LastError = cause.Error()
		if st.safeOffset() > s.attemptAt {
			s.log("attempt moved the safe offset", logf.Int("from", s.attemptAt), logf.Int("to", st.safeOffset()))
			st.Attempts = 0
		}
	}
}

func (s *session) download(ctx context.Context) error {
	s.read = nil
	s.dirSynced = false
	part, err := s.d.fs.OpenWrite(s.part)
	if err != nil {
		return s.fail(ctx, &DiskError{Name: s.part, Op: "open", Err: err})
	}
	defer part.Close()
	if err := s.reconcile(ctx, part); err != nil {
		return err
	}
	s.attemptAt = s.state.safeOffset()
	if err := s.d.fs.SyncDir(s.part.Raw); err != nil {
		return s.fail(ctx, &DiskError{Name: s.part, Op: "sync the directory of", Err: err})
	}
	s.dirSynced = true
	if !s.state.allVerified() {
		if err := s.fetch(ctx, part); err != nil {
			return s.fail(ctx, err)
		}
	}
	return s.moveTo(ctx, model.StatusVerifying, Lazy, nil)
}

func (s *session) resumable() bool {
	return s.state.Validator != "" || s.req.Expected.MD5 != "" || s.req.Expected.SHA256 != ""
}

func (s *session) groupBounds(g int) (int64, int64) {
	return s.state.groupStart(g), min(s.state.groupStart(g+1), s.state.Size)
}

const toTheEnd = 0

func (s *session) safeOffset() int64 { return s.state.safeOffset() }

func (s *session) reconcile(ctx context.Context, part fsaccess.File) error {
	size, err := part.Size()
	if err != nil {
		return &DiskError{Name: s.part, Op: "stat", Err: err}
	}
	trusted := 0
	if s.resumable() {
		buf := make([]byte, copyBufferSize)
		for g := range s.state.Groups {
			if !s.state.verified(g) {
				break
			}
			ok, err := s.groupOnDisk(ctx, part, g, size, buf)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			trusted++
		}
	}
	kept := s.state.clone()
	for g := trusted; g < len(kept.Groups); g++ {
		kept.Groups[g] = ""
	}
	if strings.Join(kept.Groups, ",") != strings.Join(s.state.Groups, ",") {
		s.log("groups withdrawn", logf.Int("kept", int64(trusted)), logf.Int("groups", int64(len(kept.Groups))))
		if err := s.commit(ctx, kept, Durable); err != nil {
			return err
		}
	}
	safe := s.safeOffset()
	if size != safe {
		if err := part.Truncate(safe); err != nil {
			return &DiskError{Name: s.part, Op: "truncate", Err: err}
		}
	}
	return nil
}

func (s *session) groupOnDisk(ctx context.Context, part fsaccess.File, g int, size int64, buf []byte) (bool, error) {
	start, end := s.groupBounds(g)
	if end > size {
		return false, nil
	}
	h := facts.NewGroupHasher(g, len(s.state.Groups) == 1)
	for off := start; off < end; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, err := part.ReadAt(buf[:min(int64(len(buf)), end-off)], off)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			off += int64(n)
		}
		if err != nil && !(errors.Is(err, io.EOF) && off == end) {
			return false, &DiskError{Name: s.part, Op: "read", Err: err}
		}
	}
	cv := h.Sum()
	return hex.EncodeToString(cv[:]) == s.state.Groups[g], nil
}

func (s *session) fetch(ctx context.Context, part fsaccess.File) error {
	if s.d.connections > 1 && s.resumable() {
		return s.fetchInSlices(ctx, part)
	}
	w := s.newPartWriter(part, s.safeOffset(), toTheEnd)
	return s.request(ctx, func(l *Lease) error { return s.receive(ctx, l, w) })
}

func (s *session) request(ctx context.Context, transfer func(*Lease) error) (err error) {
	lease, err := s.d.lease(ctx, s.req.URL)
	if err != nil {
		return err
	}
	defer func() { lease.Release(congested(ctx, err)) }()
	return transfer(lease)
}

func (s *session) receive(ctx context.Context, lease *Lease, w *partWriter) error {
	w.askedFrom = w.off
	s.log("download request", logf.Endpoint("url", s.req.URL), logf.Int("offset", w.off))
	resp, err := s.d.transport.Get(ctx, s.req.URL, s.rangeOf(w.off, w.end))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := s.adopt(resp); err != nil {
		return err
	}
	w.layOut(resp)
	whole := w.off == 0 && w.end == w.size
	body := lease.count(io.LimitReader(resp.Body, w.end-w.off))
	var res facts.Result
	if whole {
		res, err = facts.Compute(ctx, body, s.factsFor(w))
	} else {
		_, err = io.CopyBuffer(w, body, make([]byte, copyBufferSize))
	}
	if err == nil {
		err = w.finish()
	}
	if err != nil || !whole {
		return err
	}
	stamp, err := w.file.Stamp()
	if err != nil {
		return &DiskError{Name: s.part, Op: "stat", Err: err}
	}
	s.read = &reading{facts: res, stamp: stamp}
	return nil
}

func (s *session) rangeOf(start, end int64) *transport.ByteRange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &transport.ByteRange{Start: start, End: end - 1, IfRange: s.validator}
}

func (s *session) adopt(resp *transport.Response) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if resp.Total < 0 {
		return &SizeUnknownError{Endpoint: s.req.URL}
	}
	if declared := s.req.Expected.Size; declared != nil && resp.Total != *declared {
		return &DeclaredSizeError{Endpoint: s.req.URL, Declared: *declared, Served: resp.Total}
	}
	if s.state.Size >= 0 && resp.Total != s.state.Size {
		return &SizeChangedError{Endpoint: s.req.URL, Earlier: s.state.Size, Now: resp.Total}
	}
	if s.state.Size < 0 {
		s.state.Size = resp.Total
		s.state.Groups = make([]string, facts.GroupCount(resp.Total))
	}
	if s.validator == "" {
		s.validator = resp.Validator
	}
	return nil
}

func (s *session) syncGroup(part fsaccess.File, g int, cv [32]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsynced != nil {
		return s.unsynced
	}
	if err := part.Sync(); err != nil {
		s.unsynced = &DiskError{Name: s.part, Op: "fsync", Err: err}
		return s.unsynced
	}
	return s.commitGroup(context.Background(), g, cv)
}

func (s *session) commitGroup(ctx context.Context, g int, cv [32]byte) error {
	if !s.dirSynced {
		return &StateError{Name: s.req.Name, Status: model.StatusDownloading, Reason: "would verify a group before the directory of its .part was synced"}
	}
	next := s.state.clone()
	next.Groups[g] = hex.EncodeToString(cv[:])
	s.withValidator(&next)
	return s.commit(ctx, next, Lazy)
}

func (s *session) fail(ctx context.Context, err error) error {
	var journal *JournalError
	var disk *DiskError
	var unsupported *transport.RangeUnsupportedError
	switch {
	case ctx.Err() != nil:
		return errors.Join(ctx.Err(), s.saveSafeOffset(ctx))
	case errors.As(err, &journal):
		return err
	case errors.Is(err, syscall.ENOSPC):
		return errors.Join(&DiskSpaceError{Name: s.part, Err: err}, s.saveSafeOffset(ctx))
	case errors.As(err, &disk):
		return errors.Join(err, s.saveSafeOffset(ctx))
	case superseded(err):
		s.cause = err
		return s.moveTo(ctx, model.StatusSuperseded, Lazy, func(st *State) {
			s.withValidator(st)
			st.LastError = err.Error()
		})
	case errors.As(err, &unsupported):
		s.lastErr = err
		s.d.logger.Warn("the server does not resume downloads; the file is abandoned and its .part kept", logf.Name("file", s.req.Name), logf.Err(err))
		return s.moveTo(ctx, model.StatusFailed, Lazy, s.spentBudget(err))
	case permanent(err):
		return errors.Join(err, s.moveTo(ctx, model.StatusFailed, Lazy, s.failedWith(err)))
	default:
		s.lastErr = err
		s.d.logger.Warn("download failed", logf.Name("file", s.req.Name), logf.Err(err))
		return s.moveTo(ctx, model.StatusFailed, Lazy, s.failedWith(err))
	}
}

func superseded(err error) bool {
	var swapped *transport.SupersededError
	var resized *SizeChangedError
	return errors.As(err, &swapped) || errors.As(err, &resized)
}

func permanent(err error) bool {
	var (
		unsupported *transport.RangeUnsupportedError
		notFound    *transport.NotFoundError
		auth        *transport.AuthError
		status      *transport.StatusError
		retryAfter  *transport.RetryAfterError
		endpoint    *transport.UnsupportedEndpointError
		unknown     *SizeUnknownError
		declared    *DeclaredSizeError
		insecure    *transport.InsecureRedirectError
		foreign     *transport.ForeignHostError
		exhausted   *transport.RetryExhaustedError
		magic       *MagicError
	)
	if errors.As(err, &exhausted) {
		return false
	}
	return errors.As(err, &unsupported) || errors.As(err, &notFound) || errors.As(err, &auth) ||
		errors.As(err, &status) || errors.As(err, &retryAfter) || errors.As(err, &endpoint) || errors.As(err, &unknown) || errors.As(err, &declared) ||
		errors.As(err, &insecure) || errors.As(err, &foreign) || errors.As(err, &magic)
}

var errChanged = errors.New("it changed while it was read")

func (s *session) readOf(ctx context.Context, name secret.Name) (reading, error) {
	if s.read != nil {
		return *s.read, nil
	}
	f, err := s.d.fs.Open(name.Raw)
	if err != nil {
		return reading{}, &DiskError{Name: name, Op: "open", Err: err}
	}
	defer f.Close()
	before, err := f.Stamp()
	if err != nil {
		return reading{}, &DiskError{Name: name, Op: "stat", Err: err}
	}
	res, err := facts.Compute(ctx, io.NewSectionReader(f, 0, before.Size), s.factsFor())
	if err != nil {
		if ctx.Err() != nil {
			return reading{}, ctx.Err()
		}
		return reading{}, &DiskError{Name: name, Op: "read", Err: err}
	}
	after, err := f.Stamp()
	if err != nil {
		return reading{}, &DiskError{Name: name, Op: "stat", Err: err}
	}
	if before != after {
		return reading{}, &DiskError{Name: name, Op: "read", Err: errChanged}
	}
	return reading{facts: res, stamp: after}, nil
}

func (s *session) factsFor(sinks ...io.Writer) facts.Options {
	return facts.Options{Format: format.Uncompressed(s.req.Format), ComputeHashes: true, ComputeBSDSum: s.req.Expected.BSDSum != "", Identify: s.req.Identify, Sinks: sinks}
}

func (s *session) judge(r reading) {
	s.result = Result{Facts: r.facts, Stamp: r.stamp, Assertions: verifier.Evaluate(s.req.Name, r.facts, s.req.Expected, s.req.Format, true)}
}

func (s *session) verify(ctx context.Context) error {
	read, err := s.readOf(ctx, s.part)
	if errors.Is(err, fs.ErrNotExist) {
		return s.sendBack(ctx, err)
	}
	if err != nil {
		return err
	}
	cvs, err := s.state.cvs()
	if err != nil {
		return &StateError{Name: s.req.Name, Status: model.StatusVerifying, Reason: err.Error()}
	}
	cause := checksumMismatch(s.part, read.facts, s.req.Expected)
	if read.facts.Size != s.state.Size || facts.RootFromGroups(cvs) != read.facts.Root {
		cause = &RootMismatchError{Name: s.part}
	}
	if cause == nil {
		s.read = &read
		return s.moveTo(ctx, model.StatusValidating, Durable, nil)
	}
	return s.sendBack(ctx, cause)
}

func (s *session) sendBack(ctx context.Context, cause error) error {
	s.read = nil
	s.lastErr = cause
	s.d.logger.Warn("download failed verification", logf.Name("file", s.req.Name), logf.Err(cause))
	return s.moveTo(ctx, model.StatusFailed, Durable, func(st *State) {
		st.LastError = cause.Error()
		for g := range st.Groups {
			st.Groups[g] = ""
		}
	})
}

func checksumMismatch(name secret.Name, res facts.Result, exp verifier.Expected) error {
	for _, c := range []struct{ algorithm, want, got string }{
		{"MD5", exp.MD5, res.MD5Hex()},
		{"SHA-256", exp.SHA256, res.SHA256Hex()},
		{"BSD sum", exp.BSDSum, res.BSDSum()},
	} {
		if c.want != "" && !strings.EqualFold(c.want, c.got) {
			return &ChecksumError{Name: name, Algorithm: c.algorithm, Declared: strings.ToLower(c.want), Observed: c.got}
		}
	}
	return nil
}

func (s *session) validate(ctx context.Context) error {
	partThere, err := s.d.fs.Exists(s.part.Raw)
	if err != nil {
		return &DiskError{Name: s.part, Op: "stat", Err: err}
	}
	finalThere, err := s.d.fs.Exists(s.req.Name.Raw)
	if err != nil {
		return &DiskError{Name: s.req.Name, Op: "stat", Err: err}
	}
	target := s.part
	switch {
	case partThere:
	case finalThere:
		target, s.read = s.req.Name, nil
	default:
		return &StateError{Name: s.req.Name, Status: model.StatusValidating, Reason: "has neither its .part nor its final name"}
	}
	read, err := s.readOf(ctx, target)
	if err != nil {
		return err
	}
	cvs, err := s.state.cvs()
	if err != nil {
		return &StateError{Name: s.req.Name, Status: model.StatusValidating, Reason: err.Error()}
	}
	diverging := divergingGroups(cvs, read.facts.Groups)
	s.judge(read)
	if len(diverging) > 0 || blocking(s.result.Assertions) {
		return s.moveTo(ctx, model.StatusInvalid, Durable, func(st *State) {
			for _, g := range diverging {
				st.Groups[g] = ""
			}
		})
	}
	if target == s.part {
		if err := s.d.fs.Rename(s.part.Raw, s.req.Name.Raw); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return &FinalExistsError{Name: s.req.Name}
			}
			return &DiskError{Name: s.part, Op: "rename", Err: err}
		}
	}
	if err := s.d.fs.SyncDir(s.req.Name.Raw); err != nil {
		return &DiskError{Name: s.req.Name, Op: "sync the directory of", Err: err}
	}
	return s.moveTo(ctx, model.StatusDone, Lazy, nil)
}

func divergingGroups(declared, observed [][32]byte) []int {
	var out []int
	for g := range declared {
		if g >= len(observed) || declared[g] != observed[g] {
			out = append(out, g)
		}
	}
	return out
}

func blocking(as []model.Assertion) bool {
	for _, a := range as {
		if !a.Passed && !a.Skipped && a.Severity.Rank() >= model.Blocking.Rank() {
			return true
		}
	}
	return false
}

const headSize = 64 << 10

type partWriter struct {
	s            *session
	file         fsaccess.File
	off          int64
	end          int64
	size         int64
	askedFrom    int64
	rangeIgnored bool
	group        int
	hasher       *facts.GroupHasher
	magic        []byte
	head         []byte
}

func (s *session) newPartWriter(file fsaccess.File, start, end int64) *partWriter {
	w := &partWriter{s: s, file: file, off: start, end: end, group: int(start / facts.GroupSize)}
	if v, ok := format.Lookup(s.req.Format); ok {
		w.magic = v.MagicPrefix()
	}
	return w
}

func (w *partWriter) layOut(resp *transport.Response) {
	w.size, w.rangeIgnored = resp.Total, resp.Status == http.StatusOK
	if w.end == toTheEnd || w.rangeIgnored {
		w.end = w.size
	}
	w.end = min(w.end, w.size)
	if w.hasher == nil {
		w.hasher = facts.NewGroupHasher(w.group, facts.GroupCount(w.size) == 1)
	}
}

func (w *partWriter) checkHead() error {
	if format.DetectContainer(w.head) == format.ContainerNone && format.DetectContent(w.head) == format.ContentHTML {
		return &MagicError{Name: w.s.part, Declared: w.s.req.Format, Observed: "an HTML page"}
	}
	if len(w.magic) == 0 || bytes.HasPrefix(w.head, w.magic) || (len(w.head) < len(w.magic) && bytes.HasPrefix(w.magic, w.head)) {
		return nil
	}
	return &MagicError{Name: w.s.part, Declared: w.s.req.Format, Observed: hex.EncodeToString(w.head[:min(len(w.head), len(w.magic))])}
}

func (w *partWriter) Write(p []byte) (int, error) {
	if missing := headSize - w.off; missing > 0 {
		w.head = append(w.head, p[:min(int64(len(p)), missing)]...)
	}
	done := 0
	for len(p) > 0 {
		end := min(int64(w.group+1)*facts.GroupSize, w.size)
		take := int(min(int64(len(p)), end-w.off))
		if take <= 0 {
			return done, &IncompleteError{Endpoint: w.s.req.URL, Got: w.off + int64(len(p)), Want: w.size}
		}
		chunk := p[:take]
		n, err := w.file.WriteAt(chunk, w.off)
		if err == nil && n != len(chunk) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return done, &DiskError{Name: w.s.part, Op: "write", Err: err}
		}
		if err := w.s.d.space.wrote(int64(n)); err != nil {
			return done, err
		}
		if w.s.d.progress != nil {
			w.s.d.progress(int64(n))
		}
		if len(w.head) > 0 && int64(len(w.head)) == min(headSize, w.size) {
			if err := w.checkHead(); err != nil {
				return done, err
			}
			w.head = nil
		}
		if _, err := w.hasher.Write(chunk); err != nil {
			return done, err
		}
		w.off += int64(take)
		done += take
		p = p[take:]
		if w.off == end {
			if err := w.closeGroup(); err != nil {
				return done, err
			}
		}
	}
	return done, nil
}

func (w *partWriter) closeGroup() error {
	if err := w.s.syncGroup(w.file, w.group, w.hasher.Sum()); err != nil {
		return err
	}
	w.group++
	w.hasher = facts.NewGroupHasher(w.group, false)
	return nil
}

func (w *partWriter) finish() error {
	if w.off != w.end {
		return &IncompleteError{Endpoint: w.s.req.URL, Got: w.off, Want: w.end}
	}
	if w.size == 0 {
		return w.closeGroup()
	}
	return nil
}

func (s *session) recheck(ctx context.Context) (Result, error) {
	there, err := s.d.fs.Exists(s.req.Name.Raw)
	if err != nil {
		return s.outcome(), &DiskError{Name: s.req.Name, Op: "stat", Err: err}
	}
	if !there {
		s.d.logger.Warn("file recorded as done is gone; downloading it again", logf.Name("file", s.req.Name))
		s.state, s.validator = NewState(), ""
		return s.run(ctx)
	}
	read, err := s.readOf(ctx, s.req.Name)
	if err != nil {
		return s.outcome(), err
	}
	res := read.facts
	s.judge(read)
	cvs, err := s.state.cvs()
	if err != nil {
		return s.outcome(), &StateError{Name: s.req.Name, Status: model.StatusDone, Reason: err.Error()}
	}
	change, diverging := "", divergingGroups(cvs, res.Groups)
	switch {
	case res.Size != s.state.Size:
		change = fmt.Sprintf("its size changed from %d to %d bytes", s.state.Size, res.Size)
	case len(diverging) > 0:
		change = "its content no longer matches the groups verified when it was downloaded (" + facts.GroupList(diverging, len(cvs)) + ")"
	}
	var reasons []string
	if change != "" {
		reasons = append(reasons, change)
	}
	if cause := checksumMismatch(s.req.Name, res, s.req.Expected); cause != nil {
		reasons = append(reasons, cause.Error())
	}
	if blocking(s.result.Assertions) {
		reasons = append(reasons, "it fails a check it passed when it was downloaded")
	}
	s.log("file recorded as done read again", logf.Int("bytes", res.Size), logf.Int("problems", int64(len(reasons))))
	if len(reasons) > 0 {
		return s.outcome(), &RecheckError{Name: s.req.Name, Reasons: reasons, Change: change, Diverging: diverging}
	}
	return s.outcome(), nil
}

func (s *session) overStale(ctx context.Context) (Result, error) {
	there, err := s.d.fs.Exists(s.req.Name.Raw)
	if err != nil {
		return s.outcome(), &DiskError{Name: s.req.Name, Op: "stat", Err: err}
	}
	if there {
		return s.outcome(), &StaleError{Name: s.req.Name}
	}
	s.d.logger.Warn("file recorded as stale was removed; downloading it again", logf.Name("file", s.req.Name))
	s.state, s.validator = NewState(), ""
	return s.run(ctx)
}

func (s *session) reexamine(ctx context.Context) (Result, error) {
	target, err := s.keptBytes()
	if err != nil {
		return s.outcome(), err
	}
	if target == (secret.Name{}) {
		s.d.logger.Warn("file recorded as invalid has no bytes left; downloading it again", logf.Name("file", s.req.Name))
		s.state, s.validator = NewState(), ""
		return s.run(ctx)
	}
	read, err := s.readOf(ctx, target)
	if err != nil {
		return s.outcome(), err
	}
	s.judge(read)
	s.log("file recorded as invalid read again", logf.Int("bytes", read.facts.Size))
	if !blocking(s.result.Assertions) {
		return s.outcome(), &StateError{Name: s.req.Name, Status: model.StatusInvalid, Reason: "is recorded, but the bytes kept for it pass every check now"}
	}
	return s.outcome(), nil
}

func (s *session) keptBytes() (secret.Name, error) {
	for _, name := range []secret.Name{s.part, s.req.Name} {
		there, err := s.d.fs.Exists(name.Raw)
		if err != nil {
			return secret.Name{}, &DiskError{Name: name, Op: "stat", Err: err}
		}
		if there {
			return name, nil
		}
	}
	return secret.Name{}, nil
}
