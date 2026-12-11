package tool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/tool"
)

func TestDelegationWarningPrintsOneEscapedLine(t *testing.T) {
	const rlo = "\xe2\x80\xae" // U+202E, written as UTF-8 bytes so the source stays plain ASCII
	const bs = `\`
	t.Setenv("ADA_TEST_DELEGATE", "1")
	t.Setenv("ADA_TEST_DELEGATE_RUN_ID", "run\x1b[2J"+rlo+"\nfake")
	root := t.TempDir()
	record := func(string, string, string) error { return errors.New("bad\x1b]0;t\x07\nrecord") }
	r := new(tool.Registry)
	if err := r.Add(tool.Delegate{Roots: []string{root}, Options: hrnexec.Options{HRNPath: os.Args[0]}, Mode: "readonly", Backend: "configured", RecordDelegation: record}); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	writer, flags := log.Writer(), log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	defer func() { log.SetOutput(writer); log.SetFlags(flags) }()
	raw, _ := json.Marshal(map[string]string{"prompt": "change the code", "dir": root, "purpose": "implement"})
	l := loop.Loop{Provider: codingProvider{raw}, Tools: r}
	answer, _, err := l.Turn(t.Context(), nil, "Update this repo")
	if err != nil || !strings.Contains(answer, "readonly code analysis") {
		t.Fatalf("Turn = %q, %v", answer, err)
	}
	want := "hrn run run" + bs + "x1b[2J" + bs + "u202e" + bs + "nfake was not recorded for knowledge review: bad" + bs + "x1b]0;t" + bs + "a" + bs + "nrecord\n"
	if logged.String() != want {
		t.Fatalf("log = %q, want %q", logged.String(), want)
	}
}
