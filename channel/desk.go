package channel

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

const (
	deskShown   = 100 // messages of the current session
	deskNotes   = 20
	deskWaiting = 20
	deskFailed  = 50
)

// Desk lets the owner talk to Ada from the desktop page, in the same queue and session as the chats.
// Only its own turns ask here for approval. What is waiting is forgotten when serve stops.
type Desk struct {
	service *Service
	mu      sync.Mutex
	version int64
	waiting []string // sent and not answered yet, oldest first
	notes   []string // progress of the running desktop turn
	failed  []DeskFailed
	notice  string // the answer to a command; not part of the session
	asks    []*deskAsk
}

type deskAsk struct {
	id       string
	request  approval.Request
	decision chan bool
}

type DeskView struct {
	Version  int64
	Busy     bool // Ada is answering the owner, here or in a chat
	Messages []DeskMessage
	Waiting  []string
	Notes    []string
	Failed   []DeskFailed
	Notice   string
	Asks     []DeskAsk
}

// DeskFailed keeps the owner's words until they dismiss them, since a failed turn leaves nothing in the session.
type DeskFailed struct{ ID, Text string }

type DeskMessage struct {
	Role  string
	Text  string
	Tools []string
}

type DeskAsk struct {
	ID, Tool, Effect, Summary string
	Expires                   time.Time
}

// NewDesk must be called before Serve.
func (s *Service) NewDesk() (*Desk, error) {
	// The desktop is Ada's own local surface, like the terminal, so its messages count as the owner's.
	if err := s.Store.Link("cli", s.Owner, s.Owner); err != nil {
		return nil, err
	}
	// A page left open over a restart must see every version of the new process as newer.
	s.desk = &Desk{service: s, version: time.Now().UnixMilli()}
	return s.desk, nil
}

func (d *Desk) origin() memory.Origin {
	return memory.Origin{Channel: "cli", Chat: "desktop", Sender: d.service.Owner, Private: true}
}

// changed tells the page that the owner's conversation moved, on any surface.
func (d *Desk) changed(user string) {
	if d != nil && user == d.service.Owner {
		d.update(func() {})
	}
}

func (d *Desk) update(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
	d.version++
}

// Say sends the owner's text. Commands work as they do in a chat.
func (d *Desk) Say(text string) error {
	s := d.service
	text = strings.TrimSpace(text)
	if text == "" {
		return memory.Refusal("write a message first")
	}
	if strings.EqualFold(text, "approve") || strings.EqualFold(text, "deny") {
		d.mu.Lock()
		asked := len(d.asks) > 0
		d.mu.Unlock()
		if asked {
			return memory.Refusal("use the buttons to answer Ada's request")
		}
	}
	if text == "/stop" {
		reply := s.stop(s.Owner)
		d.update(func() { d.notice = reply })
		return nil
	}
	if reply, ok, err := HoldCommand(s.Store, s.Owner, d.origin().Channel, d.origin().Chat, text, false); ok {
		if err != nil {
			return err
		}
		d.update(func() { d.notice = reply })
		return nil
	}
	s.mu.Lock()
	ctx := s.serving
	s.mu.Unlock()
	notReady := memory.Refusal("Ada is starting or stopping: try again in a moment")
	if ctx == nil || ctx.Err() != nil {
		return notReady
	}
	full := false
	d.update(func() {
		if full = len(d.waiting) >= deskWaiting; !full {
			d.waiting, d.notice = append(d.waiting, text), ""
		}
	})
	if full {
		return memory.Refusef("%d messages are already waiting", deskWaiting)
	}
	answered := func() error { d.answered(text); return nil }
	sent := s.enqueue(s.Owner, job{
		ctx: ctx, done: answered,
		run: func(turn context.Context) error { return d.turn(turn, text) },
		fail: func(err error) {
			d.answered(text)
			d.keep(text)
			s.status("desktop", err.Error())
		},
	})
	if !sent {
		d.answered(text)
		return notReady
	}
	return nil
}

func (d *Desk) keep(text string) {
	d.update(func() {
		d.failed = append(d.failed, DeskFailed{rand.Text(), text})
		d.failed = d.failed[max(0, len(d.failed)-deskFailed):]
	})
}

// Dismiss forgets one failed message.
func (d *Desk) Dismiss(id string) {
	d.update(func() {
		d.failed = slices.DeleteFunc(d.failed, func(f DeskFailed) bool { return f.ID == id })
	})
}

func (d *Desk) answered(text string) {
	d.update(func() {
		if i := slices.Index(d.waiting, text); i >= 0 {
			d.waiting = slices.Delete(d.waiting, i, i+1)
		}
		d.notes = nil
	})
}

func (d *Desk) turn(ctx context.Context, text string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s := d.service
	if text == "/new" {
		if _, err := s.Store.NewSessionAt(s.Owner, d.origin(), ""); err != nil {
			return err
		}
		d.update(func() { d.notice = "Started a new session." })
		return nil
	}
	ctx = approval.WithApprover(ctx, d)
	ctx = tool.WithProgress(ctx, func(line tool.Progress) {
		d.update(func() {
			d.notes = append(d.notes, line.Text)
			d.notes = d.notes[max(0, len(d.notes)-deskNotes):]
		})
	})
	_, saved, err := s.converse(ctx, d.SurfaceName(), s.Owner, d.origin(), "", text)
	if err == nil && !saved {
		d.keep(text)
	}
	return err
}

func (d *Desk) SurfaceName() string { return "desktop" }

func (d *Desk) Ask(ctx context.Context, r approval.Request) (approval.Decision, error) {
	decision := approval.Decision{By: d.SurfaceName()}
	if r.User != d.service.Owner || ctx.Err() != nil {
		return decision, ctx.Err()
	}
	ask := &deskAsk{id: rand.Text(), request: r, decision: make(chan bool, 1)}
	d.update(func() { d.asks = append(d.asks, ask) })
	defer d.update(func() {
		d.asks = slices.DeleteFunc(d.asks, func(a *deskAsk) bool { return a == ask })
	})
	select {
	case decision.Approved = <-ask.decision:
	case <-ctx.Done():
	}
	return decision, nil
}

// Decide answers the one request the owner saw; an old page cannot answer a newer request.
func (d *Desk) Decide(id string, approved bool) error {
	var err error = memory.Refusal("this request is no longer waiting")
	d.update(func() {
		i := slices.IndexFunc(d.asks, func(a *deskAsk) bool { return a.id == id })
		if i < 0 || !time.Now().Before(d.asks[i].request.Expires) {
			return
		}
		d.asks[i].decision <- approved
		d.asks = slices.Delete(d.asks, i, i+1)
		err = nil
	})
	return err
}

// View returns the current session and what is going on. Messages is nil when nothing changed since version.
func (d *Desk) View(since int64) (DeskView, error) {
	s := d.service
	s.mu.Lock()
	view := DeskView{Busy: s.users[s.Owner] != nil}
	s.mu.Unlock()
	d.mu.Lock()
	view.Version, view.Notice = d.version, d.notice
	view.Waiting, view.Notes, view.Failed = slices.Clone(d.waiting), slices.Clone(d.notes), slices.Clone(d.failed)
	for _, a := range d.asks {
		view.Asks = append(view.Asks, DeskAsk{a.id, a.request.Tool, a.request.Effect, a.request.Summary, a.request.Expires})
	}
	d.mu.Unlock()
	if view.Version == since {
		return view, nil
	}
	view.Messages = []DeskMessage{}
	session, ok, err := s.Store.Current(s.Owner, s.Idle)
	if err != nil || !ok {
		return view, err
	}
	_, err = s.Store.VisitMessages(s.Owner, session.ID, func(_ int, m provider.Message, _ bool) {
		shown := DeskMessage{Role: m.Role, Text: m.Text()}
		for _, b := range m.Content {
			if b.Type == "tool_use" {
				shown.Tools = append(shown.Tools, b.Name)
			}
		}
		if shown.Text != "" || len(shown.Tools) > 0 {
			view.Messages = append(view.Messages, shown)
			view.Messages = view.Messages[max(0, len(view.Messages)-deskShown):]
		}
	})
	return view, err
}
