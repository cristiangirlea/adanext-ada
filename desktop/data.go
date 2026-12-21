package desktop

import (
	"strconv"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/channel"
	"github.com/cristiangirlea/adanext-ada/internal/terminal"
	"github.com/cristiangirlea/adanext-ada/learn"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

const recent = 50

// Data reads the owner's records. Text is ready to show: control and invisible characters are escaped.
type Data struct {
	Owner   string
	DataDir string
	Memory  *memory.Store
	Learn   learn.Store
	Desk    *channel.Desk
}

type pairingsView struct {
	Paired  []pairedSender  `json:"paired"`
	Waiting []waitingSender `json:"waiting"`
}
type pairedSender struct {
	ID      string `json:"id"`
	Channel string `json:"channel"`
	Sender  string `json:"sender"`
	User    string `json:"user"`
}
type waitingSender struct {
	Channel string    `json:"channel"`
	Sender  string    `json:"sender"`
	Name    string    `json:"name"`
	Expires time.Time `json:"expires"`
}
type jobsView struct {
	Jobs []jobView `json:"jobs"`
	Runs []runView `json:"runs"`
}
type jobView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Spec    string    `json:"spec"`
	Runs    string    `json:"runs"` // the prompt, or the program and its arguments
	Target  string    `json:"target"`
	Hosts   []string  `json:"hosts,omitempty"` // what an isolated script job may reach
	Enabled bool      `json:"enabled"`
	LastRun time.Time `json:"last_run,omitzero"`
}
type runView struct {
	Job       string    `json:"job"`
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished"`
	Status    string    `json:"status"`
	Output    string    `json:"output"`
	Delivered bool      `json:"delivered"`
}
type factView struct {
	ID     string    `json:"id"`
	Text   string    `json:"text"`
	Source string    `json:"source"`
	Added  time.Time `json:"added"`
}
type proposalView struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Detail  string    `json:"detail,omitempty"` // a skill's full instructions
	Verdict string    `json:"verdict,omitempty"`
	Repo    string    `json:"repo,omitempty"`
	Outside bool      `json:"outside"`
	Created time.Time `json:"created"`
}
type approvalView struct {
	ID       string    `json:"id"`
	Session  string    `json:"session"`
	Tool     string    `json:"tool"`
	Effect   string    `json:"effect"`
	Summary  string    `json:"summary"`
	Approved bool      `json:"approved"`
	Reason   string    `json:"reason"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
}

type talkView struct {
	Version  int64         `json:"version"`
	Busy     bool          `json:"busy"`
	Messages []messageView `json:"messages"` // null when nothing changed
	Waiting  []string      `json:"waiting"`
	Notes    []string      `json:"notes"`
	Failed   []failedView  `json:"failed"`
	Notice   string        `json:"notice"`
	Asks     []askView     `json:"asks"`
}
type messageView struct {
	Role  string   `json:"role"`
	Text  string   `json:"text"`
	Tools []string `json:"tools"`
}
type failedView struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
type askView struct {
	ID      string    `json:"id"`
	Tool    string    `json:"tool"`
	Effect  string    `json:"effect"`
	Summary string    `json:"summary"`
	Expires time.Time `json:"expires"`
}

func (d Data) talk(since int64) (any, error) {
	now, err := d.Desk.View(since)
	if err != nil {
		return nil, err
	}
	view := talkView{Version: now.Version, Busy: now.Busy, Notice: terminal.Text(now.Notice), Waiting: []string{}, Notes: []string{}, Failed: []failedView{}, Asks: []askView{}}
	for _, text := range now.Waiting {
		view.Waiting = append(view.Waiting, terminal.Text(text))
	}
	for _, text := range now.Notes {
		view.Notes = append(view.Notes, terminal.Text(text))
	}
	for _, f := range now.Failed {
		view.Failed = append(view.Failed, failedView{f.ID, terminal.Text(f.Text)})
	}
	for _, a := range now.Asks {
		view.Asks = append(view.Asks, askView{a.ID, terminal.Field(a.Tool), terminal.Field(a.Effect), terminal.Text(a.Summary), a.Expires})
	}
	if now.Messages != nil {
		view.Messages = []messageView{}
	}
	for _, m := range now.Messages {
		shown := messageView{Role: m.Role, Text: terminal.Text(m.Text), Tools: []string{}}
		for _, name := range m.Tools {
			shown.Tools = append(shown.Tools, terminal.Field(name))
		}
		view.Messages = append(view.Messages, shown)
	}
	return view, nil
}

func (d Data) reads() map[string]func() (any, error) {
	return map[string]func() (any, error){
		"pairings": d.pairings, "jobs": d.jobs, "facts": d.facts, "proposals": d.proposals, "approvals": d.approvals,
	}
}

func (d Data) pairings() (any, error) {
	links, waiting, err := d.Memory.Pairings()
	if err != nil {
		return nil, err
	}
	view := pairingsView{Paired: []pairedSender{}, Waiting: []waitingSender{}}
	for _, l := range links {
		view.Paired = append(view.Paired, pairedSender{linkID(l), terminal.Field(l.Channel), terminal.Field(l.Sender), terminal.Field(l.User)})
	}
	for _, p := range waiting {
		view.Waiting = append(view.Waiting, waitingSender{terminal.Field(p.Channel), terminal.Field(p.Sender), terminal.Field(p.Name), p.Expires})
	}
	return view, nil
}

func (d Data) jobs() (any, error) {
	store := schedule.Store{Memory: d.Memory}
	jobs, err := store.List()
	if err != nil {
		return nil, err
	}
	runs, err := store.Runs(recent)
	if err != nil {
		return nil, err
	}
	view := jobsView{Jobs: []jobView{}, Runs: []runView{}}
	for _, j := range jobs {
		what := terminal.Text(j.Prompt)
		if j.Kind == "script" {
			what = quoteArgs(j.Argv)
		}
		var hosts []string
		for _, h := range j.Hosts {
			hosts = append(hosts, terminal.Field(h))
		}
		view.Jobs = append(view.Jobs, jobView{terminal.Field(j.ID), terminal.Field(j.Name), terminal.Field(j.Kind), terminal.Field(j.Spec), what, terminal.Field(j.Target.String()), hosts, j.Enabled, j.LastRun})
	}
	for _, r := range runs {
		view.Runs = append(view.Runs, runView{terminal.Field(r.Job), r.Started, r.Finished, terminal.Field(r.Status), terminal.Text(r.Output), r.Delivered})
	}
	return view, nil
}

func (d Data) facts() (any, error) {
	facts, err := d.Memory.ReadFacts(d.Owner)
	if err != nil {
		return nil, err
	}
	view := []factView{}
	for _, f := range facts {
		view = append(view, factView{terminal.Field(f.ID), terminal.Field(f.Text), terminal.Field(f.Source), f.Added})
	}
	return view, nil
}

func (d Data) proposals() (any, error) {
	items, err := d.Learn.Pending(d.Owner)
	if err != nil {
		return nil, err
	}
	view := []proposalView{}
	for _, p := range items {
		item := proposalView{ID: terminal.Field(p.ID), Kind: terminal.Field(p.Kind), Text: terminal.Text(p.Text), Repo: terminal.Field(p.Repo), Outside: p.Outside, Created: p.Created}
		if p.Skill != nil {
			item.Detail = terminal.Text(p.Skill.Body)
		}
		if p.Measure != nil {
			item.Verdict = terminal.Text(p.Measure.Verdict + ": " + p.Measure.Reason)
		}
		view = append(view, item)
	}
	return view, nil
}

func (d Data) approvals() (any, error) {
	sessions, err := d.Memory.List(d.Owner, 0)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	records, err := approval.Log(d.DataDir).Latest(d.Owner, ids, recent)
	if err != nil {
		return nil, err
	}
	view := []approvalView{}
	for _, r := range records {
		view = append(view, approvalView{
			terminal.Field(r.Request.ID), terminal.Field(r.Request.Session), terminal.Field(r.Request.Tool), terminal.Field(r.Request.Effect),
			terminal.Text(r.Request.Summary), r.Decision.Approved, terminal.Field(r.Decision.Reason), terminal.Field(r.Decision.By), r.Decision.At,
		})
	}
	return view, nil
}

// quoteArgs shows where each argument starts and ends.
func quoteArgs(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = strconv.Quote(arg)
	}
	return strings.Join(quoted, " ")
}
