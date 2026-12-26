package memory

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A valid batch can exceed the serialized index budget. Exercise the
// publication failure through Sync, without manually restoring a checkpoint.
func TestRecallCapacityRetry(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for i := range 1024 {
		fmt.Fprintf(&text, "%03x ", i)
	}
	f.add("hrn", "objective", "many", `{"prompt":"`+strings.TrimSpace(text.String())+`"}`)
	for len(f.grant.Records) < 256 {
		row := f.grant.Records[1]
		row.Sequence = uint64(len(f.grant.Records) + 1)
		f.grant.Records = append(f.grant.Records, row)
	}
	f.allow()
	if err := f.Sync(ctx); err == nil {
		t.Fatal("published oversized index")
	}
	f.grant.Records = f.grant.Records[:1]
	f.allow()
	old, err := f.Search(ctx, "AX-17")
	if err != nil || len(old.Hits) != 1 {
		t.Fatal("lost prior evidence", err)
	}
	f.grant.Records = f.grant.Records[:2]
	f.allow()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	fresh, err := f.Search(ctx, "3ff")
	if err != nil || len(fresh.Hits) != 1 {
		t.Fatal(fresh, err)
	}
}

func TestRecallTie(t *testing.T) {
	f := fixtureRecall(t)
	for _, session := range []string{"left", "right"} {
		f.add("ada", "objective", "lookup", adaGoal)
		row := &f.grant.Records[len(f.grant.Records)-1]
		row.Session = session
		row.Sequence = 1
		row.Time = time.Unix(1, 0).UTC()
	}
	f.allow()
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := f.Search(ctx, "lookup")
	if err != nil || len(a.Hits) != 2 {
		t.Fatal(a, err)
	}
	f.grant.Records[0], f.grant.Records[1] = f.grant.Records[1], f.grant.Records[0]
	f.allow()
	b, err := f.Search(ctx, "lookup")
	if err != nil || len(b.Hits) != 2 || a.Hits[0].Ref != b.Hits[0].Ref {
		t.Fatal("unstable tie")
	}
	h, err := f.Digest(ctx, "ada/left")
	if err != nil || len(h.Objective) != 1 || h.Objective[0].Session != "left" {
		t.Fatal(h, err)
	}
}

func TestRecallWithdrawDuringEmbed(t *testing.T) {
	f := fixtureRecall(t)
	f.grant.Bridge = true
	f.add("ada", "objective", "lookup", adaGoal)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		v := make([]float64, 384)
		v[0] = 1
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(map[string]any{"id": strings.Repeat("a", 32), "task": "embed", "status": "succeeded", "result": map[string]any{"model": "hashing-bow-not-a-model", "dimensions": 384, "vectors": [][]float64{v}}})
	}))
	defer server.Close()
	t.Setenv("ADA_RECALL_PORT", strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	t.Setenv("ADA_RECALL_TOKEN", "synthetic")
	revoke := &withdrawContext{ctx, 2, func() {
		if err := os.Remove(filepath.Join(f.dir, "recall.json")); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err := f.Embed(revoke); err == nil || calls.Load() != 0 {
		close(finish)
		t.Fatal("sent after withdrawal")
	}
	f.allow()
	embedded, synced := make(chan error, 1), make(chan error, 1)
	go func() { _, err := f.Embed(ctx); embedded <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(finish)
		t.Fatal("request did not start")
	}
	go func() { synced <- f.Sync(ctx) }()
	before, err := f.Search(ctx, "lookup")
	f.grant.Records = []RecallEvent{}
	f.allow()
	after, later := f.Search(ctx, "lookup")
	close(finish)
	if err != nil || len(before.Hits) != 1 || later != nil || len(after.Hits) != 0 {
		t.Fatal(before, after, err, later)
	}
	if err := <-embedded; err == nil {
		t.Fatal("published after withdrawal")
	}
	if err := <-synced; err != nil {
		t.Fatal(err)
	}
}
