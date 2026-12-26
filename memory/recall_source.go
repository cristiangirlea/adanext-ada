package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/internal/jsonobject"
)

// RecallEvent is a reviewed selection, never metadata supplied by a search client.
// The containing manifest supplies version and scope. Digest pins the original bytes.
type RecallEvent struct {
	Agent    string    `json:"agent"`
	Session  string    `json:"session"`
	Turn     string    `json:"turn"`
	Sequence uint64    `json:"sequence"`
	Time     time.Time `json:"time"`
	Revision string    `json:"revision"`
	Kind     string    `json:"kind"`
	Topic    string    `json:"topic"`
	Digest   string    `json:"digest"`
}

type recallGrant struct {
	Version int           `json:"version"`
	User    string        `json:"user"`
	Tenant  string        `json:"tenant"`
	Project string        `json:"project"`
	Bridge  bool          `json:"bridge"`
	Records []RecallEvent `json:"records"`
}

var (
	recallID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,127}$`)
	digestID  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	sensitive = regexp.MustCompile(`(?i)(bearer\s+|basic\s+[a-z0-9+/]{8}|(?:-u|--user)(?:\s+|=)[^\s:]+:|glpat-|xox[abprs]-|(?:bearer|password|passwd|pwd|access[_-]?key|secret|token|api[_-]?key|authorization|cookie|credential|private[_-]?key)["']?(?:\s*[:=]|\s+)|-----BEGIN |://[^/\s]+@|gh[pousr]_|github_pat_|sk-[a-z0-9_-]{10}|AKIA[A-Z0-9]{16}|eyJ[\w-]+\.[\w-]+\.|<[/]?(?:think|analysis|reasoning)|(?:[a-z]:[\\/]|/(?:home|users|root|etc|var|tmp)/|\.\.[\\/]))`)
)

func sumRecall(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func recallHash(v any) string   { b, _ := json.Marshal(v); return sumRecall(b) }

func recallFile(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrBriefUnavailable
	}
	f, err := root.OpenFile(name, os.O_RDONLY|briefOpenFlag, 0)
	if err != nil {
		return nil, ErrBriefUnavailable
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, ErrBriefUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, ErrBriefUnavailable
	}
	return data, nil
}

func exact(data []byte, v any, keys ...string) bool {
	_, err := jsonobject.Fields(data, nil, keys...)
	return err == nil && json.Unmarshal(data, v) == nil
}

func grantFor(root *os.Root, scope BriefScope) (recallGrant, error) {
	var g recallGrant
	data, err := recallFile(root, "recall.json", 256<<10)
	if err != nil || !scope.valid() || !exact(data, &g, "version", "user", "tenant", "project", "bridge", "records") ||
		g.Version != 1 || g.User != scope.User || g.Tenant != scope.TenantID || g.Project != scope.ProjectID || len(g.Records) > maxBriefRecords {
		return recallGrant{}, ErrBriefUnavailable
	}
	var raw struct{ Records []json.RawMessage }
	if json.Unmarshal(data, &raw) != nil {
		return recallGrant{}, ErrBriefUnavailable
	}
	seen := map[string]bool{}
	for i, e := range g.Records {
		if _, err := jsonobject.Fields(raw.Records[i], nil, "agent", "session", "turn", "sequence", "time", "revision", "kind", "topic", "digest"); err != nil {
			return recallGrant{}, ErrBriefUnavailable
		}
		for _, id := range []string{e.Session, e.Turn, e.Topic, e.Revision, e.Kind, e.Agent} {
			if !recallID.MatchString(id) || sensitive.MatchString(id) {
				return recallGrant{}, ErrBriefUnavailable
			}
		}
		key := e.identity(scope)
		if seen[key] || e.Sequence == 0 || e.Time.IsZero() || e.Time.Location() != time.UTC || !digestID.MatchString(e.Digest) {
			return recallGrant{}, ErrBriefUnavailable
		}
		seen[key] = true
	}
	return g, nil
}

func (e RecallEvent) identity(s BriefScope) string {
	return recallHash([]any{1, s.User, s.TenantID, s.ProjectID, e.Agent, e.Session, e.Sequence})
}

type projection struct {
	Text, Origin string
	Check        *BriefCitation
}

func (e RecallEvent) source(root *os.Root, scope BriefScope) (projection, error) {
	data, err := recallFile(root, "recall-"+e.Digest+".json", 16<<10)
	if err != nil || sumRecall(data) != e.Digest {
		return projection{}, ErrBriefUnavailable
	}
	p := e.project(data, scope)
	if !validBriefText(p.Text) || sensitive.MatchString(p.Origin) || sensitive.MatchString(p.Text) || strings.ContainsRune(p.Text, unicode.ReplacementChar) ||
		strings.IndexFunc(p.Text, func(r rune) bool { return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
		return projection{}, ErrBriefUnavailable
	}
	return p, nil
}

// Only single public text blocks are accepted. No flattening of hidden blocks,
// tool arguments or arbitrary log fields into an assistant message.
func (e RecallEvent) project(data []byte, scope BriefScope) projection {
	var role, text string
	switch e.Agent {
	case "ada", "claude", "codex":
		role, text = messageText(e.Agent, data)
	case "hrn":
		switch e.Kind {
		case "check":
			var c struct{ Run, Topic, Revision, Outcome string }
			if !exact(data, &c, "run", "topic", "revision", "outcome") || c.Run != e.Session || c.Topic != e.Topic || c.Revision != e.Revision {
				return projection{}
			}
			scope.Revision = e.Revision
			ev := BriefEvidence{Approved: true, Source: BriefSource{Scope: scope, Topic: e.Topic, RunID: e.Session, Kind: CheckOutcome}, Value: c.Outcome}
			read := BriefReader(func() (BriefScope, []BriefEvidence, bool) { return scope, []BriefEvidence{ev}, true })
			claims, err := read.Build(scope)
			if err != nil || len(claims) != 1 {
				return projection{}
			}
			return projection{e.Topic + " " + claims[0].Value, "reviewed-check", &claims[0].Citation}
		case "knowledge":
			var packet hrnexec.KnowledgePacket
			if !exact(data, &packet, "version_id", "audit_id", "entries") || !recallID.MatchString(packet.VersionID) || !recallID.MatchString(packet.AuditID) || len(packet.Entries) != 1 {
				return projection{}
			}
			var raw struct{ Entries []json.RawMessage }
			var entry hrnexec.KnowledgeEntry
			if json.Unmarshal(data, &raw) != nil || !exact(raw.Entries[0], &entry, "key", "content", "source") || entry.Key != e.Topic || !recallID.MatchString(entry.Source) {
				return projection{}
			}
			return projection{Text: entry.Content, Origin: "admitted:" + packet.VersionID + ":" + packet.AuditID + ":" + entry.Source}
		case "objective":
			var t struct{ Prompt string }
			if exact(data, &t, "prompt") {
				role, text = "user", t.Prompt
			}
		default:
			var r struct{ Final, Status string }
			if exact(data, &r, "final", "status") && recallID.MatchString(r.Status) {
				role, text = "assistant", r.Final
			}
		}
	}
	switch e.Kind {
	case "decision", "objective":
		if role != "user" {
			return projection{}
		}
	case "reported", "blocker", "next":
	case "file":
		if !fs.ValidPath(text) || text == "." || strings.ContainsAny(text, "\\:") || strings.Contains(strings.ToLower(text), ".env") || strings.ContainsAny(text, "\n\t") {
			return projection{}
		}
	default:
		return projection{}
	}
	if role != "user" && role != "assistant" {
		return projection{}
	}
	return projection{Text: text, Origin: role}
}

func messageText(agent string, data []byte) (string, string) {
	var row struct {
		Type             string
		Message, Payload json.RawMessage
	}
	if agent == "ada" {
		if !exact(data, &row, "message") {
			return "", ""
		}
	} else if agent == "codex" {
		if !exact(data, &row, "type", "payload") || row.Type != "response_item" {
			return "", ""
		}
		row.Message = row.Payload
	} else if !exact(data, &row, "type", "message") {
		return "", ""
	}
	var msg struct {
		Type, Role string
		Content    json.RawMessage
	}
	fields := []string{"role", "content"}
	if agent == "codex" {
		fields = append(fields, "type")
	}
	if agent == "ada" {
		fields = []string{"Role", "Content"}
	}
	if !exact(row.Message, &msg, fields...) || agent == "codex" && msg.Type != "message" || agent == "claude" && msg.Role != row.Type {
		return "", ""
	}
	var text string
	if agent == "claude" && json.Unmarshal(msg.Content, &text) == nil {
		return msg.Role, text
	}
	var blocks []json.RawMessage
	var b struct{ Type, Text string }
	keys := []string{"type", "text"}
	if agent == "ada" {
		keys = []string{"Type", "Text"}
	}
	if json.Unmarshal(msg.Content, &blocks) != nil || len(blocks) != 1 || !exact(blocks[0], &b, keys...) {
		return "", ""
	}
	want := "text"
	if agent == "codex" {
		want = "input_text"
		if msg.Role == "assistant" {
			want = "output_text"
		}
	}
	if b.Type != want {
		return "", ""
	}
	return msg.Role, b.Text
}
