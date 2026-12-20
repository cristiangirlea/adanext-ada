package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/terminal"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

// action is one change the owner asks for on a page. Each path reads only its own fields.
type action struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Text    string `json:"text"`
	Enabled *bool  `json:"enabled"`
	Outside bool   `json:"outside"`
	Approve *bool  `json:"approve"`
}

// actions change records through the same calls as Ada's commands, so the same rules hold.
func (d Data) actions() map[string]func(action) (string, error) {
	return map[string]func(action) (string, error){
		"pair": d.pair, "unpair": d.unpair,
		"jobs/enable": d.enableJob, "jobs/remove": d.removeJob,
		"facts/add": d.addFact, "facts/remove": d.removeFact,
		"proposals/keep":   func(a action) (string, error) { return d.decide(a, "keep") },
		"proposals/reject": func(a action) (string, error) { return d.decide(a, "reject") },
		"talk/say":         func(a action) (string, error) { return "", d.Desk.Say(a.Text) },
		"talk/answer":      d.answer,
		"talk/dismiss":     func(a action) (string, error) { d.Desk.Dismiss(a.ID); return "", nil },
	}
}

// act answers one change. A fault stays in the log, since its text can name files.
func (s *Server) act(path string, change func(action) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in action
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxActionBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "Ada could not read that request.")
			return
		}
		// Git can take longer than the server's write limit, and the answer must still arrive.
		limit := http.NewResponseController(w)
		if err := limit.SetWriteDeadline(time.Time{}); err != nil {
			s.status(fmt.Sprintf("desktop %s: %v", path, err))
		}
		done, err := change(in)
		_ = limit.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err != nil {
			s.status(fmt.Sprintf("desktop %s: %v", path, err))
			if reason, ok := refused(err); ok {
				fail(w, http.StatusConflict, terminal.Text(reason))
				return
			}
			fail(w, http.StatusInternalServerError, "Ada could not finish this. The error is in Ada's log.")
			return
		}
		if done != "" {
			s.status(fmt.Sprintf("desktop %s: %s", path, done))
		}
		reply(w, map[string]string{"done": terminal.Text(done)})
	}
}

func refused(err error) (string, bool) {
	if fact, ok := errors.AsType[*memory.FactRefusal](err); ok {
		return fact.Reason, true
	}
	_, ok := errors.AsType[memory.Refusal](err)
	return err.Error(), ok
}

// linkID names a paired account without sending its raw name, which the page shows escaped.
func linkID(l memory.Link) string {
	sum := sha256.Sum256([]byte(l.Channel + "\x00" + l.Sender))
	return hex.EncodeToString(sum[:])
}

func (d Data) pair(a action) (string, error) {
	p, err := d.Memory.Pair(strings.TrimSpace(a.Code), d.Owner)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Paired %s (%s) on %s to %s.", p.Name, p.Sender, p.Channel, d.Owner), nil
}

func (d Data) unpair(a action) (string, error) {
	links, _, err := d.Memory.Pairings()
	if err != nil {
		return "", err
	}
	for _, l := range links {
		if linkID(l) == a.ID {
			return fmt.Sprintf("%s on %s can no longer talk to Ada.", l.Sender, l.Channel), d.Memory.Unlink(l.Channel, l.Sender)
		}
	}
	return "", memory.Refusal("this account is no longer paired")
}

func (d Data) enableJob(a action) (string, error) {
	if a.Enabled == nil {
		return "", memory.Refusal("say whether the job should be on or off")
	}
	done := "The job is off."
	if *a.Enabled {
		done = "The job is on."
	}
	return done, schedule.Store{Memory: d.Memory}.SetEnabled(a.ID, *a.Enabled)
}

func (d Data) removeJob(a action) (string, error) {
	return "The job is removed.", schedule.Store{Memory: d.Memory}.Remove(a.ID)
}

func (d Data) addFact(a action) (string, error) {
	_, err := d.Memory.AddFact(d.Owner, strings.TrimSpace(a.Text), "desktop")
	return "Ada will remember this.", err
}

func (d Data) removeFact(a action) (string, error) {
	return "Ada forgot this.", d.Memory.RemoveFact(d.Owner, a.ID)
}

func (d Data) answer(a action) (string, error) {
	if a.Approve == nil {
		return "", memory.Refusal("say whether Ada may do this")
	}
	done := "Denied."
	if *a.Approve {
		done = "Approved."
	}
	return done, d.Desk.Decide(a.ID, *a.Approve)
}

func (d Data) decide(a action, decision string) (string, error) {
	p, note, err := d.Learn.DecideWithNote(d.Owner, a.ID, decision, a.Outside, time.Time{})
	if err != nil {
		return "", err
	}
	done := "Rejected."
	if decision == "keep" {
		done = "Kept."
		if p.Kind == "skill" && p.Measure != nil {
			done = fmt.Sprintf("Kept. Merge branch %s in %s to use it.", p.Measure.Branch, p.Repo)
		}
	}
	return strings.TrimSpace(done + " " + note), nil
}
