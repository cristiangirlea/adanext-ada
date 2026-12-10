package tool

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
)

const (
	ranShown = 20
	ranText  = 200
	// A small model fills a gap in the result with what it expects, so the result says what grounds a claim.
	checkRule = "Report test, vet, build or format results only from a check tool's output or from the commands listed here. The run's own answer below is not a check result."
)

// shellTools are the names hrn's backends give their command tools.
var shellTools = []string{"bash", "powershell", "shell", "run_command", "run_shell_command"}

type ranCommand struct {
	text          string
	ended, failed bool
}

// ranLog keeps what a delegated run reported doing, from its own event stream.
type ranLog struct {
	commands []ranCommand
	waiting  []int
	other    map[string]int
}

func (l *ranLog) event(e hrnexec.Event) {
	shell := slices.Contains(shellTools, strings.ToLower(e.Tool))
	switch {
	case e.Kind == "tool_call" && shell:
		l.commands = append(l.commands, ranCommand{text: e.Text})
		l.waiting = append(l.waiting, len(l.commands)-1)
	case e.Kind == "tool_call":
		if l.other == nil {
			l.other = make(map[string]int)
		}
		l.other[e.Tool]++
	case e.Kind == "tool_result" && shell && len(l.waiting) > 0:
		// Backends report results in the order of their calls.
		c := &l.commands[l.waiting[0]]
		l.waiting = l.waiting[1:]
		c.ended, c.failed = true, e.IsError
	}
}

// report states what the run executed; clean hides secrets and the home folder.
func (l *ranLog) report(clean func(string, int) string) string {
	var b strings.Builder
	switch {
	case len(l.commands) == 0 && len(l.other) == 0:
		b.WriteString("The run reported no tool calls, so Ada cannot tell which commands it ran. Treat any test or check result in its answer as unchecked.")
	case len(l.commands) == 0:
		b.WriteString("The run executed no shell commands, so it ran no tests, builds or other checks.")
	default:
		fmt.Fprintf(&b, "Shell commands the run executed (%d):", len(l.commands))
		shown := l.commands
		if len(shown) > ranShown {
			fmt.Fprintf(&b, "\n(%d earlier commands not shown)", len(shown)-ranShown)
			shown = shown[len(shown)-ranShown:]
		}
		for _, c := range shown {
			outcome := "no result"
			switch {
			case c.failed:
				outcome = "failed or refused"
			case c.ended:
				outcome = "ok"
			}
			fmt.Fprintf(&b, "\n- %s: %s", outcome, clean(c.text, ranText))
		}
	}
	if len(l.other) > 0 {
		var tally []string
		for _, name := range slices.Sorted(maps.Keys(l.other)) {
			tally = append(tally, fmt.Sprintf("%s %d", clean(name, progressTool), l.other[name]))
		}
		b.WriteString("\nOther tool calls: " + strings.Join(tally, ", ") + ".")
	}
	b.WriteString("\n" + checkRule)
	return b.String()
}
