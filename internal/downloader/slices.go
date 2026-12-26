package downloader

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/colligo-go/colligo/internal/facts"
	"github.com/colligo-go/colligo/internal/fsaccess"
	"github.com/colligo-go/colligo/internal/guard"
	"github.com/colligo-go/colligo/logf"
)

const (
	maxSliceGroups = 8
	sliceTarget    = 10 * time.Second
	minAdvance     = 64 << 10
)

func (s *session) fetchInSlices(ctx context.Context, part fsaccess.File) error {
	if s.safeOffset() == 0 {
		s.brings = []bool{true}
		first := func() *partWriter { return s.newPartWriter(part, 0, facts.GroupSize) }
		if err := s.bring(ctx, 0, first); err != nil {
			return err
		}
	}
	s.taken = make([]bool, len(s.state.Groups))
	s.brings = slices.Repeat([]bool{true}, s.d.connections)
	ctx, allArrived := context.WithCancel(ctx)
	defer allArrived()
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.d.connections)
	for c := range s.d.connections {
		guard.Go(g, func() error {
			if err := s.takeTurns(gctx, c, part); err != nil {
				return err
			}
			s.report(c, false)
			if !s.anyGroup(s.pending) {
				allArrived()
			}
			return nil
		})
	}
	err := g.Wait()
	switch {
	case s.unsynced != nil:
		return s.unsynced
	case s.state.allVerified():
		return nil
	}
	return err
}

func (s *session) takeTurns(ctx context.Context, c int, part fsaccess.File) error {
	for groups := 1; s.anyGroup(s.free); {
		var began time.Time
		slice := func() *partWriter {
			began = s.d.clock.Now()
			return s.take(part, groups)
		}
		if err := s.bring(ctx, c, slice); err != nil {
			return err
		}
		groups = nextSlice(groups, s.d.clock.Now().Sub(began))
	}
	return nil
}

func (s *session) bring(ctx context.Context, c int, begin func() *partWriter) error {
	s.report(c, true)
	var w *partWriter
	fruitless := 0
	for {
		err := s.request(ctx, func(l *Lease) error {
			if w == nil {
				w = begin()
			}
			if w == nil {
				return nil
			}
			return s.receive(ctx, l, w)
		})
		if err == nil || ctx.Err() != nil || w == nil || w.rangeIgnored || !transient(err) {
			return err
		}
		fruitless++
		if w.off-w.askedFrom >= minAdvance {
			fruitless = 0
		}
		if someone := s.report(c, fruitless == 0); !someone {
			return err
		}
		delay := s.d.retryDelay(fruitless)
		s.d.logger.Warn("a connection was lost; it goes on from where it stopped", logf.Name("file", s.req.Name), logf.Str("delay", delay.String()), logf.Err(err))
		if err := s.d.clock.Sleep(ctx, delay); err != nil {
			return err
		}
	}
}

func (s *session) report(c int, brings bool) (someone bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.brings[c] = brings
	return slices.Contains(s.brings, true)
}

func nextSlice(groups int, took time.Duration) int {
	switch {
	case took < sliceTarget/2:
		return min(groups*2, maxSliceGroups)
	case took > sliceTarget:
		return max(groups/2, 1)
	}
	return groups
}

func (s *session) pending(g int) bool { return !s.state.verified(g) }

func (s *session) free(g int) bool { return !s.taken[g] && s.pending(g) }

func (s *session) anyGroup(is func(g int) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for g := range s.taken {
		if is(g) {
			return true
		}
	}
	return false
}

func (s *session) take(part fsaccess.File, groups int) *partWriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := 0
	for first < len(s.taken) && !s.free(first) {
		first++
	}
	last := first
	for last < len(s.taken) && last < first+groups && s.free(last) {
		s.taken[last] = true
		last++
	}
	if last == first {
		return nil
	}
	_, end := s.groupBounds(last - 1)
	return s.newPartWriter(part, s.state.groupStart(first), end)
}

func transient(err error) bool {
	var journal *JournalError
	var disk *DiskError
	return !errors.As(err, &journal) && !errors.As(err, &disk) && !errors.Is(err, syscall.ENOSPC) &&
		!superseded(err) && !permanent(err)
}
