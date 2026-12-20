package tool

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
)

const (
	ranShown  = 20
	ranText   = 200
	ranErrors = 3
	// A small model fills a gap in the result with what it expects, so the result says what grounds a claim.
	checkRule = "Report test, vet, build or format results only from a check tool's output or from the commands listed here. " +
		`"No error reported" covers the whole command line, not each step in it, and does not show that a test passed. ` +
		"The run's own answer below is not a check result."
)

// The names hrn's backends give their command tools, and the tools known to run no command.
var (
	shellTools     = []string{"bash", "powershell", "run_command", "shell", "command_execution", "exec_command", "local_shell", "run_shell_command"}
	noCommandTools = []string{
		"read", "read_file", "view", "notebookread", "read_many_files",
		"edit", "multiedit", "write", "notebookedit", "write_file", "edit_file", "apply_patch", "file_change", "create_file", "replace",
		"grep", "glob", "ls", "list_files", "list_directory", "search", "search_file_content", "find", "codebase_search", "file_search",
		"webfetch", "websearch", "web_search", "web_fetch", "fetch", "google_web_search",
		"todowrite", "update_plan", "todo", "todoread",
	}
)

type ranCommand struct {
	text       string
	group      int
	background bool
}

// ranGroup is a set of calls that waited for their results at the same time.
// hrn's events carry no call ID, so a result can only be matched to its group.
type ranGroup struct{ size, results, failed int }

// ranLog keeps what a delegated run reported doing, from its own event stream.
type ranLog struct {
	cleaner  *runProgress
	commands []ranCommand // the last ranShown commands
	total    int
	groups   []ranGroup
	waiting  int
	other    map[string]int
	errors   []string // the last ranErrors errors the run reported
}

func (l *ranLog) event(e hrnexec.Event) {
	name := strings.ToLower(e.Tool)
	shell := slices.Contains(shellTools, name)
	switch {
	case e.Kind == "tool_call" && shell:
		if l.waiting == 0 {
			l.groups = append(l.groups, ranGroup{})
		}
		l.groups[len(l.groups)-1].size++
		l.waiting++
		// Joined, so a command after a "cd" or a comment line still shows; redacted first, so a secret spanning lines still matches.
		text := strings.Join(strings.Fields(l.cleaner.redact(e.Text)), " ")
		l.commands = append(l.commands, ranCommand{text: l.cleaner.clean(text, ranText), group: len(l.groups) - 1, background: e.Input.Background})
		if len(l.commands) > ranShown {
			l.commands = slices.Delete(l.commands, 0, 1)
		}
		l.total++
	case e.Kind == "error":
		l.errors = append(l.errors, l.cleaner.quote(e.Text))
		if len(l.errors) > ranErrors {
			l.errors = slices.Delete(l.errors, 0, 1)
		}
	case e.Kind == "tool_call":
		if l.other == nil {
			l.other = make(map[string]int)
		}
		l.other[l.cleaner.clean(e.Tool, progressTool)]++
	case e.Kind == "tool_result" && shell && l.waiting > 0:
		g := &l.groups[len(l.groups)-1]
		g.results++
		if e.IsError {
			g.failed++
		}
		l.waiting--
	}
}

func (l *ranLog) outcome(c ranCommand) string {
	g := l.groups[c.group]
	switch {
	case c.background && g.results > 0 && g.failed == 0:
		return "started in the background, outcome not known"
	case g.results == 0:
		return "no result"
	case g.size == 1 && g.failed == 1:
		return "failed or refused"
	case g.size == 1:
		return "no error reported"
	case g.results == g.size && g.failed == 0:
		return "no error reported"
	case g.failed == g.size:
		return "failed or refused"
	case g.failed > 0:
		return "outcome not known: it ran alongside other commands and not all of them succeeded"
	default:
		return "outcome not known: it ran alongside other commands and not every result was reported"
	}
}

// onlyNoCommandTools reports whether every other tool the run called is known to run no command.
func (l *ranLog) onlyNoCommandTools() bool {
	for name := range l.other {
		if !slices.Contains(noCommandTools, strings.ToLower(name)) {
			return false
		}
	}
	return true
}

// report states what the run executed, with secrets and the home folder hidden.
func (l *ranLog) report() string {
	var b strings.Builder
	switch {
	case l.total == 0 && len(l.other) == 0:
		b.WriteString("The run reported no tool calls, so Ada cannot tell which commands it ran. Treat any test or check result in its answer as unchecked.")
	case l.total == 0 && l.onlyNoCommandTools():
		b.WriteString("The run executed no shell commands, so it ran no tests, builds or other checks.")
	case l.total == 0:
		b.WriteString("The run reported no shell commands, but it called other tools that may run commands. Treat any test or check result in its answer as unchecked.")
	default:
		fmt.Fprintf(&b, "Shell commands the run ran or tried (%d):", l.total)
		if hidden := l.total - len(l.commands); hidden > 0 {
			fmt.Fprintf(&b, "\n(%d earlier commands not shown)", hidden)
		}
		for _, c := range l.commands {
			fmt.Fprintf(&b, "\n- %s: %s", l.outcome(c), c.text)
		}
	}
	if len(l.other) > 0 {
		var tally []string
		for _, name := range slices.Sorted(maps.Keys(l.other)) {
			tally = append(tally, fmt.Sprintf("%s %d", name, l.other[name]))
		}
		b.WriteString("\nOther tool calls: " + strings.Join(tally, ", ") + ".")
	}
	b.WriteString("\n" + checkRule)
	return b.String()
}
