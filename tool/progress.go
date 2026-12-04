package tool

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/internal/terminal"
)

// Progress is one line about a delegated run while it runs. Each run that
// starts reports a Start line naming its run ID first and an End line last.
type Progress struct {
	Text  string
	Start bool
	End   bool
}

type progressKey struct{}

// WithProgress has delegated runs report their progress to report. Calls come
// from the goroutine running the tool, one at a time.
func WithProgress(ctx context.Context, report func(Progress)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

const (
	progressText = 150
	progressTool = 40
)

var (
	secretAfterName = regexp.MustCompile(`(?i)(authorization|bearer|token|secret|password|passwd|pwd|api[_-]?key|access[_-]?key)(["']?\s*[:=]\s*["']?|\s+)((?:basic|bearer|token|digest|negotiate|ntlm)\s+)?[^\s'"]+`)
	secretUserFlag  = regexp.MustCompile(`(^|\s)(-u|--user)(\s+|=)[^\s:]+:[^\s'"]+`)
	secretInURL     = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	secretShapes    = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,}|xox[abprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[\w-]+\.[\w-]+\.[\w-]+)`)
	secretEnvNames  = []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH", "PRIVATE"}
)

type runProgress struct {
	report  func(Progress)
	secrets []string
	runID   string
}

// newRunProgress returns nil when nobody watches the turn.
func newRunProgress(ctx context.Context, opts hrnexec.Options) *runProgress {
	report, _ := ctx.Value(progressKey{}).(func(Progress))
	if report == nil {
		return nil
	}
	p := &runProgress{report: report}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(name)
		secret := upper == "HRN_SERVER_URL" || slices.ContainsFunc(opts.WithoutEnv, func(excluded string) bool { return strings.EqualFold(name, excluded) }) ||
			slices.ContainsFunc(secretEnvNames, func(part string) bool { return strings.Contains(upper, part) })
		if secret && len(value) >= 8 {
			p.secrets = append(p.secrets, value)
		}
	}
	// A longer value first, so a shorter one inside it cannot leave its rest visible.
	slices.SortFunc(p.secrets, func(a, b string) int { return len(b) - len(a) })
	return p
}

func (p *runProgress) event() func(hrnexec.Event) {
	if p == nil {
		return nil
	}
	return func(e hrnexec.Event) {
		switch {
		case e.Kind == hrnexec.EventAccepted && p.runID == "":
			p.runID = p.clean(e.Text, progressTool)
			p.report(Progress{Text: "hrn run " + p.runID + " started", Start: true})
		case p.runID == "":
		case e.Kind == "tool_call":
			line := "hrn " + p.clean(e.Tool, progressTool)
			if text := p.clean(e.Text, progressText); text != "" {
				line += ": " + text
			}
			p.report(Progress{Text: line})
		case e.Kind == "error":
			p.report(Progress{Text: "hrn error: " + p.clean(e.Text, progressText)})
		}
	}
}

func (p *runProgress) end(status string, err error) {
	if p == nil || p.runID == "" {
		return
	}
	text := "hrn run " + p.runID + " ended: " + p.clean(status, progressTool)
	if errors.Is(err, context.Canceled) {
		text = "hrn run " + p.runID + " ended: canceled"
	} else if err != nil {
		text = "hrn run " + p.runID + " ended with an error"
	}
	p.report(Progress{Text: text, End: true})
}

// clean keeps hrn's text as data: secrets hidden, one line, controls escaped, short.
func (p *runProgress) clean(text string, limit int) string {
	for _, secret := range p.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	text = secretAfterName.ReplaceAllString(text, "${1}${2}${3}[redacted]")
	text = secretUserFlag.ReplaceAllString(text, "${1}${2}${3}[redacted]")
	text = secretInURL.ReplaceAllString(text, "://[redacted]@")
	text = secretShapes.ReplaceAllString(text, "[redacted]")
	if end := strings.IndexAny(text, "\r\n"); end >= 0 {
		text = text[:end]
	}
	text = terminal.Field(strings.TrimSpace(text))
	if len(text) <= limit {
		return text
	}
	end := limit - len("...")
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "..."
}
