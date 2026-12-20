package memory

import (
	"sync"
	"time"
)

// Queue only callers already blocked by Store.mu. There is no timer, worker
// goroutine or snapshot that a later arrival can reuse.
type openQueue struct {
	mu      sync.Mutex
	waiting []*openRequest
	done    chan struct{}

	// Per-store synchronization points for the concurrency tests.
	testOverflow  func()
	testAfterScan func()
}

type openRequest struct {
	user, job string
	origin    Origin
	idle      time.Duration
	result    Session
	err       error
}

// Do not hold the queue lock while acquiring the store lock. The first
// waiter closes admission before reading any directory entry.
func (s *Store) waitOpen(r openRequest) (Session, error) {
	q := &s.opens
	q.mu.Lock()
	if len(q.waiting) >= recentSessionLimit {
		q.mu.Unlock()
		if q.testOverflow != nil {
			q.testOverflow()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.openMany([]*openRequest{&r}, s.openMetadata)
		return r.result, r.err
	}
	leader := len(q.waiting) == 0
	if leader {
		q.done = make(chan struct{})
	}
	done := q.done
	q.waiting = append(q.waiting, &r)
	q.mu.Unlock()
	if !leader {
		<-done
		return r.result, r.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	q.mu.Lock()
	group := q.waiting
	q.waiting, q.done = nil, nil
	q.mu.Unlock()
	s.openMany(group, s.openMetadata)
	close(done)
	return r.result, r.err
}

// openMany runs with Store.mu held. Only unchanged lookups can share
// directory reads. Each caller still gets its own origin slice and checks
// its pending append. After any possible write, rescan for remaining calls.
func (s *Store) openMany(group []*openRequest, load func(string) (Session, error)) {
	for len(group) > 0 {
		err := errWriterRequired
		if s.sessionLock != nil {
			err = s.scanSessions(load, func(item Session) {
				for _, r := range group {
					if item.User == r.user && item.ScheduledJob == r.job && (r.result.ID == "" || newestFirst(item, r.result) < 0) {
						r.result = item
					}
				}
			})
		}
		if err != nil {
			for _, r := range group {
				r.result, r.err = Session{}, err
			}
			return
		}
		if s.opens.testAfterScan != nil {
			s.opens.testAfterScan()
		}
		for len(group) > 0 {
			r := group[0]
			group = group[1:]
			var changed bool
			r.result, r.err = s.finishOpen(r.user, r.origin, r.idle, r.job, r.result, &changed)
			if changed || r.err != nil {
				for _, next := range group {
					next.result = Session{}
				}
				break
			}
		}
	}
}
