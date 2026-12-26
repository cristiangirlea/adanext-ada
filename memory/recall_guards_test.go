package memory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Simulate an atomic withdrawal while a source is being read.
type withdrawContext struct {
	context.Context
	remaining int
	remove    func()
}

func (c *withdrawContext) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.remove()
	}
	return c.Context.Err()
}

func TestRecallFinalAuthorization(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	grant := filepath.Join(f.dir, "recall.json")
	result, err := f.Search(ctx, "lookup")
	if err != nil {
		t.Fatal(err)
	}
	for i, op := range []func(context.Context) error{
		func(ctx context.Context) error { _, err := f.Open(ctx, result.Hits[0].Ref); return err },
		func(ctx context.Context) error { _, err := f.Digest(ctx, ""); return err },
		func(ctx context.Context) error { _, err := f.Search(ctx, "lookup"); return err },
	} {
		f.allow()
		remaining := 2
		if i == 2 {
			remaining = 3
		} // one query token before the last scan
		revoke := &withdrawContext{ctx, remaining, func() {
			if err := os.Remove(grant); err != nil {
				t.Fatal(err)
			}
		}}
		if op(revoke) == nil {
			t.Error("disclosed after withdrawal")
		}
	}
}

var credentialFixtures = []string{"bearer=fictional", "bearer:fictional", "--password fake", "--user demo:fake", "glpat-" + strings.Repeat("x", 20), "xoxb-" + strings.Repeat("x", 12), "access_key=fake", "pwd=fake"}

func TestRecallPrivacy(t *testing.T) {
	for _, value := range credentialFixtures {
		f := fixtureRecall(t)
		f.add("hrn", "objective", "goal", `{"prompt":"`+value+`"}`)
		if f.Sync(t.Context()) == nil || safeQuery(value) {
			t.Error("credential accepted")
		}
	}
}

func TestRecallConflictScopeAndExcerpt(t *testing.T) {
	f := fixtureRecall(t)
	f.add("hrn", "check", "lookup", goodCheck)
	for _, choice := range []string{"one", "two"} {
		f.add("ada", "decision", "lookup", strings.Replace(adaGoal, "Fix", choice, 1))
	}
	f.add("hrn", "knowledge", "lookup", `{"version_id":"v","audit_id":"a","entries":[{"key":"lookup","content":"allowed","source":"guide"}]}`)
	f.add("hrn", "reported", "report", `{"status":"done","final":"`+strings.Repeat("K example ", 50)+`MixedCase İstanbul"}`)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := f.Digest(ctx, "")
	if err != nil || len(h.Conflicts) != 1 || len(h.Checks) != 1 || len(h.Decisions) != 1 {
		t.Error("cross-kind conflict", err)
	}
	result, err := f.Search(ctx, "passed")
	if err != nil || result.Status != "evidence" {
		t.Error("wrong conflict", err)
	}
	result, err = f.Search(ctx, "mixedcase")
	if err != nil || len(result.Hits) != 1 || !strings.Contains(result.Hits[0].Text, "MixedCase") {
		t.Error("match missing", err)
	}
	result, err = f.Search(ctx, "istanbul")
	if err != nil || len(result.Hits) != 1 || !strings.Contains(result.Hits[0].Text, "İstanbul") {
		t.Error("unicode match missing", err)
	}
}

func TestRecallContract(t *testing.T) {
	f := fixtureRecall(t)
	f.add("hrn", "check", "lookup", goodCheck)
	raw, _ := json.Marshal(f.grant)
	for _, change := range [][2]string{{`"sequence":1`, `"sequence":0`}, {`"version":1`, `"version":1,"version":1`}, {`"turn":"turn"`, `"turn":"turn","turn":"u"`}, {"01Z", "01+01:00"}, {`"lookup"`, `"wrong"`}, {`"session":"s"`, `"session":"other"`}, {`"rev"`, `"other"`}} {
		f.write("recall.json", strings.Replace(string(raw), change[0], change[1], 1))
		if f.Sync(t.Context()) == nil {
			t.Error("accepted invalid field", change[0])
		}
	}
	f.write("recall.json", strings.Repeat(" ", (256<<10)+1))
	if f.Sync(t.Context()) == nil {
		t.Fatal("oversized manifest")
	}
	for _, row := range [][2]string{{"check", strings.Replace(goodCheck, "passed", "perhaps", 1)}, {"knowledge", `{"version_id":"v","audit_id":"","entries":[{"key":"lookup","content":"approved","source":"guide"}]}`}, {"objective", `{"prompt":"` + strings.Repeat("a", 17000) + `"}`}} {
		f.grant.Records = nil
		f.add("hrn", row[0], "lookup", row[1])
		if f.Sync(t.Context()) == nil {
			t.Fatal("invalid source")
		}
	}
}

func TestRecallCheckpoint(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, f.name())
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if next, err := os.Stat(path); err != nil || !os.SameFile(first, next) {
		t.Fatal("rewrote unchanged checkpoint")
	}
	idx, err := f.load(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if f.save(idx) == nil {
		t.Fatal("expected rename failure")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, "recall-"+f.grant.Records[0].Digest+".json")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Search(ctx, "lookup"); err == nil {
		t.Fatal("deleted source exposed before restart")
	}
	after, err := OpenRecall(f.dir, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	if _, err := after.Search(ctx, "lookup"); err == nil {
		t.Fatal("deleted source")
	}
	f.grant.Records = nil
	f.add("ada", "objective", "lookup", strings.Replace(adaGoal, "AX-17", "AX-19", 1))
	f.grant.Records[0].Sequence = 2
	f.allow()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(ctx, "AX-19")
	if err != nil || len(got.Hits) != 1 || got.Hits[0].Sequence != 2 {
		t.Fatal(got, err)
	}
	h, err := f.Digest(ctx, "ada/s")
	if err != nil || len(h.Objective) != 1 || h.Objective[0].Sequence != 2 {
		t.Fatal(h, err)
	}
	if old, err := f.Search(ctx, "17"); err != nil || len(old.Hits) != 0 {
		t.Fatal("removed evidence")
	}
}

func TestRecallBoundedHandoff(t *testing.T) {
	f := fixtureRecall(t)
	for _, v := range []string{"one", "two", "three", "four", "five", "five"} {
		f.add("hrn", "reported", "report", `{"status":"done","final":"`+v+`"}`)
		f.grant.Records[len(f.grant.Records)-1].Time = time.Unix(1, 0).UTC()
	}
	f.allow()
	if err := f.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Digest(t.Context(), "hrn/s")
	if err != nil || len(got.Reported) != 4 || got.Reported[0].Sequence != 6 || got.Reported[1].Sequence != 4 || !got.Truncated || len(got.Checks) != 0 {
		t.Fatal(got, err)
	}
}

func TestRecallLegacyUnchanged(t *testing.T) {
	f := fixtureRecall(t)
	dir := filepath.Join(f.dir, "sessions", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f.write("sessions/fixture/meta.json", `{"id":"fixture","user":"a","updated":"2026-01-01T00:00:00Z"}`)
	f.write("sessions/fixture/messages.jsonl", adaGoal+"\n")
	f.add("hrn", "objective", "query", `{"prompt":"private demo"}`)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "messages.jsonl"))
	if err != nil || string(before) != adaGoal+"\n" {
		t.Fatal("session changed")
	}
	for _, q := range []string{"AX-17", "private"} {
		hits, err := f.store.Search("a", q, 0, "")
		if err != nil || q == "AX-17" && (len(hits) != 1 || hits[0].Ref != "session:fixture#0") || q == "private" && len(hits) != 0 {
			t.Fatal(hits, err)
		}
	}
}
