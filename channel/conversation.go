package channel

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/learn"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/schedule"
	"github.com/cristiangirlea/adanext-ada/tool"
	p "github.com/cristiangirlea/harness/contracts/pluginproto"
)

type Service struct {
	Skills         *learn.SkillReview
	WorkspaceRoots []string

	Knowledge    learn.KnowledgeReview
	ProposeEvery time.Duration
	OfferTTL     time.Duration
	Decision     func(user string, press learn.ButtonPress) (bool, error)
	Scheduler    *schedule.Runner
	connected    map[string]*Host
	hosts        map[string]*Host // Open ledgers, including plugins between connections.
	Store        *memory.Store
	Loop         *loop.Loop
	Owner        string
	Idle         time.Duration
	History      int
	WithoutEnv   []string
	// Isolation skips the knowledge review, which starts hrn on this computer.
	Isolation isolation.Settings
	// Gate runs the proxy of a channel whose egress is gate.
	Gate    *execgate.Gate
	Status  func(string)
	mu      sync.Mutex
	users   map[string]*queue // nil unless serving
	workers sync.WaitGroup
	desk    *Desk
	serving context.Context
}

func (s *Service) status(name, message string) {
	if s.Status != nil {
		s.Status(name + " " + message)
	}
}

// job is one message waiting for its turn, whichever surface it came from.
type job struct {
	ctx  context.Context
	run  func(context.Context) error
	done func() error // after an answer or an explicit /stop
	fail func(error)
}
type queue struct {
	jobs   []job
	cancel context.CancelCauseFunc
}

const turnFailed = "Ada could not complete this turn."

var errStopped = errors.New("stopped by user")

// enqueue reports false when the service is not serving; a chat message then stays in its ledger for replay.
func (s *Service) enqueue(user string, j job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.users == nil || j.ctx.Err() != nil {
		return false
	}
	if q := s.users[user]; q != nil {
		q.jobs = append(q.jobs, j)
		return true
	}
	turn, cancel := context.WithCancelCause(j.ctx)
	q := &queue{cancel: cancel}
	s.users[user] = q
	s.workers.Go(func() {
		for {
			err := j.run(turn)
			// An explicit /stop completes this turn. Service shutdown leaves it for replay.
			stopped := errors.Is(err, context.Canceled) && context.Cause(turn) == errStopped
			cancel(nil)
			if err == nil || stopped {
				err = j.done()
			}
			if err != nil && j.ctx.Err() == nil {
				j.fail(fmt.Errorf("turn: %w", err))
			}
			s.desk.changed(user)
			s.mu.Lock()
			if len(q.jobs) == 0 {
				delete(s.users, user)
				s.mu.Unlock()
				return
			}
			j = q.jobs[0]
			q.jobs[0] = job{}
			q.jobs = q.jobs[1:]
			turn, cancel = context.WithCancelCause(j.ctx)
			q.cancel = cancel
			s.mu.Unlock()
		}
	})
	return true
}

// stop ends the user's running turn and drops what waits behind it, on every surface.
func (s *Service) stop(user string) string {
	message := "Nothing is running."
	var dropped []job
	s.mu.Lock()
	if q := s.users[user]; q != nil {
		q.cancel(errStopped)
		// Messages sent before /stop must not come back as new requests.
		dropped, q.jobs = q.jobs, nil
		message = "Stopped."
	}
	s.mu.Unlock()
	for _, j := range dropped {
		// A failed ledger stops only the channel it belongs to, as a failed turn does.
		if failed := j.done(); failed != nil && j.ctx.Err() == nil {
			j.fail(fmt.Errorf("turn: %w", failed))
		}
	}
	switch len(dropped) {
	case 0:
	case 1:
		message += " 1 waiting message was dropped."
	default:
		message += fmt.Sprintf(" %d waiting messages were dropped.", len(dropped))
	}
	return message
}
func cleanText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return utf8.RuneError
		}
		return r
	}, text)
}
func prefixBytes(text string, end int) string {
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// Preserve the whole model answer across the wire text and UTF-8 boundaries.
func (h *Host) answer(in *p.Inbound, text string) error {
	parts := answerParts(in.Chat.ID, &in.ID, text)
	// Commit every part with the completion evidence before exposing any part to the plugin.
	return h.ledger.record(outRecord{Deliver: &parts[0], Continuation: parts[1:], Completes: in.ID})
}

func answerParts(chat string, reply *string, text string) []p.Deliver {
	delivery := func(part string) p.Deliver {
		return p.Deliver{Type: p.TypeDeliver, ID: rand.Text()[:12], ChatID: chat, ReplyTo: reply, Text: part}
	}
	text = cleanText(text)
	var parts []p.Deliver
	for len(text) > p.MaxEventText {
		chunk := prefixBytes(text, p.MaxEventText)
		parts = append(parts, delivery(chunk))
		text = text[len(chunk):]
	}
	parts = append(parts, delivery(text))
	return parts
}

func (h *Host) receive(ctx context.Context, in *p.Inbound, replay bool) error {
	if kind := in.Chat.Type; !h.Groups && (kind == nil || *kind != p.ChatPrivate) {
		return h.ledger.processed(in.ID)
	}
	s := h.service
	user, paired := s.Store.Resolve(h.Name, in.Sender.ID)
	var err error
	switch {
	case !paired && in.Action != nil:
		// An unknown button press never starts a pairing conversation.
	case !paired:
		if !replay {
			var code string
			code, err = s.Store.OfferPairing(memory.Pairing{Channel: h.Name, Sender: in.Sender.ID, Chat: in.Chat.ID, Name: in.Sender.Name})
			if err == nil && code != "" {
				err = h.answer(in, "To talk to Ada, run: ada pair "+code+" on your computer.")
			}
		}
	case in.Action != nil:
		err = h.action(in, user, replay)
	case in.Text == "":
	case in.Text == "/stop":
		err = h.answer(in, s.stop(user))
	case in.Text == "/hold" || in.Text == "/release":
		// Answered at once, not queued, so a hold also reaches the turn already running.
		reply, _, holdErr := HoldCommand(s.Store, user, h.Name, in.Chat.ID, in.Text, replay)
		if holdErr != nil {
			// A broken hold file must not stop the channel; the person hears it failed, the log says why.
			s.status(h.Name, fmt.Sprintf("change delegation hold: %v", holdErr))
			reply = HoldFailedReply
		}
		err = h.answer(in, reply)
	case (strings.EqualFold(in.Text, "approve") || strings.EqualFold(in.Text, "deny")) && h.awaiting(in, user):
	default:
		if s.Decision != nil && (strings.EqualFold(in.Text, "keep") || strings.EqualFold(in.Text, "reject")) {
			waiting, err := h.awaitingOffer(in, user)
			if err != nil {
				s.status(h.Name, fmt.Sprintf("check learning offer: %v", err))
			}
			if waiting || err != nil {
				return h.ledger.processed(in.ID)
			}
		}
		s.enqueue(user, job{
			ctx:  ctx,
			run:  func(turn context.Context) error { return h.turn(turn, user, in, replay) },
			done: func() error { return h.ledger.processed(in.ID) },
			fail: h.fail,
		})
		return nil
	}
	if err != nil {
		return err
	}
	return h.ledger.processed(in.ID)
}
func (h *Host) turn(ctx context.Context, user string, in *p.Inbound, replay bool) error {
	s := h.service
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if current, ok := s.Store.Resolve(h.Name, in.Sender.ID); !ok || user != current {
		return nil
	}
	origin := memory.Origin{Channel: h.Name, Chat: in.Chat.ID, Sender: in.Sender.ID, Private: in.Chat.Type != nil && *in.Chat.Type == p.ChatPrivate}
	if in.Text == "/new" {
		if _, err := s.Store.NewSessionAt(user, origin, in.ID); err != nil {
			return err
		}
		return h.answer(in, "Started a new session.")
	}
	// Only a recovered message can have an exchange saved before its answer was recorded.
	if replay {
		saved, found, err := s.Store.AnswerForInbound(user, memory.InboundRef{Channel: h.Name, ID: in.ID})
		if err != nil {
			return err
		}
		if found {
			return h.answer(in, saved)
		}
	}
	ctx = schedule.WithOrigin(ctx, schedule.Target{Channel: h.Name, Chat: in.Chat.ID})
	ctx = approval.WithApprover(ctx, &ChannelApprover{host: h, in: in, user: user})
	ctx = tool.WithProgress(ctx, h.progress(in).report)
	answer, _, err := s.converse(ctx, h.Name, user, origin, in.ID, in.Text)
	if err != nil {
		return err
	}
	return h.answer(in, answer)
}

// converse runs one message in the user's current session. The caller's context carries its approver.
// saved is false when the turn failed: the answer then says so and the session is unchanged.
func (s *Service) converse(ctx context.Context, surface, user string, origin memory.Origin, inbound, text string) (answer string, saved bool, err error) {
	session, err := s.Store.OpenAt(user, origin, s.Idle)
	if err != nil {
		return "", false, err
	}
	history, err := s.Store.History(session.ID, s.History)
	if err != nil {
		return "", false, err
	}
	ctx = approval.WithSession(memory.WithUser(ctx, user), session.ID)
	ctx = tool.WithDelegationHold(ctx, func() (bool, error) {
		held, err := s.Store.DelegationHeld(user, origin.Channel, origin.Chat)
		if err != nil {
			s.status(surface, fmt.Sprintf("read delegation hold: %v", err))
		}
		return held, err
	})
	answer, next, err := s.Loop.Turn(ctx, history, text)
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if err != nil {
		s.status(surface, fmt.Sprintf("conversation turn: %v", err))
		return turnFailed, false, nil
	}
	// A budget stop can replace the provider's final text with a diagnostic.
	last := &next[len(next)-1]
	if last.Text() != answer {
		last.Content = []provider.Block{{Type: "text", Text: answer}}
	}
	return answer, true, s.Store.AppendAt(session.ID, origin, inbound, next[len(history):]...)
}
