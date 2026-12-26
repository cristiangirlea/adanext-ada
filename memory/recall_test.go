package memory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

type synthetic struct {
	*Recall
	t     *testing.T
	dir   string
	grant recallGrant
}

func fixtureRecall(t *testing.T) *synthetic {
	dir := t.TempDir()
	r, err := OpenRecall(dir, BriefScope{"a", "t", "p", "rev"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return &synthetic{r, t, dir, recallGrant{1, "a", "t", "p", false, []RecallEvent{}}}
}
func (f *synthetic) write(name, text string) {
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *synthetic) allow() {
	b, err := json.Marshal(f.grant)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write("recall.json", string(b))
}
func (f *synthetic) add(agent, kind, topic, src string) {
	h := sumRecall([]byte(src))
	f.write("recall-"+h+".json", src)
	n := len(f.grant.Records) + 1
	f.grant.Records = append(f.grant.Records, RecallEvent{agent, "s", "turn", uint64(n), time.Unix(int64(n), 0).UTC(), "rev", kind, topic, h})
	f.allow()
}

const adaGoal = `{"message":{"Role":"user","Content":[{"Type":"text","Text":"Fix lookup AX-17"}]}}`
const goodCheck = `{"run":"s","topic":"lookup","revision":"rev","outcome":"passed"}`
const badCheck = `{"run":"s","topic":"lookup","revision":"rev","outcome":"failed"}`

func TestRecallHandoff(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	f.add("hrn", "check", "lookup", goodCheck)
	f.add("claude", "decision", "cache", `{"type":"user","message":{"role":"user","content":"Choose quartz"}}`)
	f.add("codex", "reported", "lookup", `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"passed per assistant"}]}}`)
	f.add("hrn", "knowledge", "cache", `{"version_id":"v7","audit_id":"audit","entries":[{"key":"cache","content":"Use bounded cache","source":"design"}]}`)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := f.Digest(ctx, "")
	if err != nil || len(h.Checks) != 1 || h.Checks[0].Check == nil || len(h.Reported) != 1 || len(h.Decisions) != 2 || len(h.Objective) != 1 || len(h.Next) != 0 {
		t.Fatalf("%+v %v", h, err)
	}
	just, err := f.Digest(ctx, "ada/s")
	if err != nil || len(just.Checks) != 0 || len(just.Objective) != 1 {
		t.Fatal(just, err)
	}
	f.add("hrn", "check", "lookup", badCheck)
	f.grant.Records[4].Revision = "past"
	f.allow()
	if err := f.Sync(ctx); err == nil {
		t.Fatal("mutated metadata")
	}
	f.grant.Records[4].Revision = "rev"
	f.allow()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	h, err = f.Digest(ctx, "")
	if err != nil || len(h.Checks) != 0 || len(h.Conflicts) != 1 {
		t.Fatal(h, err)
	}
	got, err := f.Search(ctx, "lookup")
	if err != nil || got.Status != "conflict" {
		t.Fatal(got, err)
	}
}

func TestRecallReject(t *testing.T) {
	for _, row := range [][3]string{
		{"claude", "decision", `{"type":"assistant","message":{"role":"assistant","content":"yes"}}`},
		{"codex", "reported", `{"type":"response_item","payload":{"type":"reasoning","role":"assistant","content":[]}}`},
		{"ada", "objective", strings.Replace(adaGoal, "text", "thinking", 1)},
		{"hrn", "check", `{"final":"passed","status":"done"}`},
		{"hrn", "reported", `{"final":"x","final":"y","status":"done"}`},
		{"hrn", "objective", `{"prompt":"password=synthetic"}`},
		{"hrn", "objective", `{"prompt":"../restricted"}`},
		{"hrn", "objective", `{"prompt":"test","extra":false}`},
		{"hrn", "objective", "{"},
	} {
		f := fixtureRecall(t)
		f.add(row[0], row[1], "lookup", row[2])
		if f.Sync(t.Context()) == nil {
			t.Error("accepted", row[0], row[1])
		}
	}
}

func TestRecallRecovery(t *testing.T) {
	f := fixtureRecall(t)
	ctx := t.Context()
	f.add("ada", "objective", "lookup", adaGoal)
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(ctx, "AX-17")
	if err != nil || len(got.Hits) != 1 {
		t.Fatal(got, err)
	}
	ref := got.Hits[0].Ref
	for _, scope := range []BriefScope{{"b", "t", "p", "rev"}, {"a", "other", "p", "rev"}, {"a", "t", "other", "rev"}} {
		other, err := OpenRecall(f.dir, scope)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.Open(ctx, ref); err == nil {
			t.Error("scope leak")
		}
		other.Close()
	}
	path := "recall-" + f.grant.Records[0].Digest + ".json"
	f.write(path, "{}")
	if _, err := f.Open(ctx, ref); err == nil || f.Sync(ctx) == nil {
		t.Fatal("mutation")
	}
	f.write(path, adaGoal)
	f.write(".tmp-interrupted", "{")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if f.Sync(canceled) == nil {
		t.Fatal("cancel")
	}
	f.grant.Records = append(f.grant.Records, f.grant.Records[0])
	f.allow()
	if f.Sync(ctx) == nil {
		t.Fatal("duplicate")
	}
	f.grant.Records = f.grant.Records[:1]
	f.allow()
	if _, err := f.Open(ctx, ref); err != nil {
		t.Fatal(err)
	}
	f.grant.Records = []RecallEvent{}
	f.allow()
	if _, err := f.Open(ctx, ref); err == nil {
		t.Fatal("revocation")
	}
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	f.add("ada", "objective", "different", adaGoal)
	if f.Sync(ctx) == nil {
		t.Fatal("forgot mutation after deletion")
	}
	f.write(f.name(), "{")
	if f.Sync(ctx) == nil {
		t.Fatal("overwrote corrupt checkpoint")
	}
}

func TestRecallConcurrentAndStale(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	f.add("hrn", "check", "lookup", goodCheck)
	f.grant.Records[0].Revision = "past"
	f.allow()
	ctx := t.Context()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- f.Sync(ctx) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.Search(ctx, "AX-17")
	if err != nil || result.Stale != 1 || result.Status != "no-answer" || len(result.Hits) != 0 {
		t.Fatal(result, err)
	}
	f.grant.Version = 2
	f.allow()
	if f.Sync(ctx) == nil {
		t.Fatal("version")
	}
	f.grant.Version = 1
	f.grant.Records[0].Session = "../outside"
	f.allow()
	if f.Sync(ctx) == nil {
		t.Fatal("session")
	}
}

func TestRecallSymlink(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	name := filepath.Join(f.dir, "recall-"+f.grant.Records[0].Digest+".json")
	if err := os.Rename(name, name+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name+".real", name); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skip("Windows symlink privilege unavailable")
		}
		t.Fatal(err)
	}
	if f.Sync(t.Context()) == nil {
		t.Fatal("followed link")
	}
}
