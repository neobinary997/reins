package batch

import (
	"context"
	"errors"
	"sync"
)

// scheduler owns dispatch and run identity for the entire batch. Each worker
// owns one result slot at a time. No application code runs under the lock.
type scheduler struct {
	mu      sync.Mutex
	stopped bool
	runs    map[string]bool
}

func (s *scheduler) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
}

// Reserve before collection, even if a canceled run will have no report.
func (s *scheduler) reserve(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[id] {
		s.stopped = true
		return false
	}
	s.runs[id] = true
	return true
}

func (s *scheduler) round(ctx context.Context, opts Options, cases []Case, samples []SampleResult, prepare Prepare) error {
	next := 0
	errs := make([]error, len(cases))
	worker := func() {
		for {
			s.mu.Lock()
			if s.stopped || next == len(cases) || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			i := next
			next++
			s.mu.Unlock()

			errs[i] = samples[i].execute(ctx, opts, cases[i], prepare, s)
		}
	}
	// Use the caller as one worker, preserving the synchronous serial path.
	var wg sync.WaitGroup
	for i := 1; i < min(opts.Parallelism, len(cases)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			worker()
		}()
	}
	worker()
	wg.Wait()
	return errors.Join(errs...)
}
