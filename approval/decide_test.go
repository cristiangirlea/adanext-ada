package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

// surface waits for its context unless it is given an answer.
type surface struct {
	answer *Decision
	err    error
	late   bool // answers approve only after its context ended
}

func (surface) SurfaceName() string { return "chat" }
func (s surface) Ask(ctx context.Context, _ Request) (Decision, error) {
	if s.answer != nil || s.err != nil {
		var d Decision
		if s.answer != nil {
			d = *s.answer
		}
		return d, s.err
	}
	<-ctx.Done()
	if s.late {
		return Decision{Approved: true, By: "chat"}, nil
	}
	// Surfaces report the end of their wait as a plain refusal.
	return Decision{By: "chat", Reason: "denied"}, ctx.Err()
}

func TestDecideReasons(t *testing.T) {
	type turn func(context.Context) (context.Context, context.CancelFunc)
	cancelSoon := func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(20*time.Millisecond, cancel)
		return ctx, cancel
	}
	budget := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, 20*time.Millisecond)
	}
	long := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, time.Minute)
	}
	stopped := func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, cancel
	}
	keep := func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
	for _, tc := range []struct {
		name    string
		turn    turn
		wait    time.Duration
		surface surface
		reason  string
		by      string
		err     bool
	}{
		{"stopped while waiting", cancelSoon, time.Minute, surface{}, "canceled", "", false},
		{"turn budget ends first", budget, time.Minute, surface{}, "canceled", "", false},
		{"stopped before asking", stopped, time.Minute, surface{}, "canceled", "", false},
		{"own deadline", keep, 20 * time.Millisecond, surface{}, "expired", "chat", false},
		{"own deadline inside a turn budget", long, 20 * time.Millisecond, surface{}, "expired", "chat", false},
		{"approve after the turn ended", cancelSoon, time.Minute, surface{late: true}, "canceled", "", false},
		{"denied", keep, time.Minute, surface{answer: &Decision{}}, "denied", "chat", false},
		{"approved", keep, time.Minute, surface{answer: &Decision{Approved: true}}, "approved", "chat", false},
		{"surface failed", keep, time.Minute, surface{err: errors.New("send failed")}, "denied", "chat", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := tc.turn(WithApprover(t.Context(), tc.surface))
			defer cancel()
			r := Request{Created: time.Now().UTC(), Expires: time.Now().UTC().Add(tc.wait)}
			d, err := Decide(ctx, r)
			if d.Reason != tc.reason || d.By != tc.by || (err != nil) != tc.err || d.Approved != (tc.reason == "approved") || d.At.IsZero() {
				t.Fatalf("decision = %+v, %v", d, err)
			}
		})
	}
}
