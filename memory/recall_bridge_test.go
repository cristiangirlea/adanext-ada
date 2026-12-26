package memory

import (
	"context"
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

func TestRecallBridge(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	ctx := t.Context()
	var calls atomic.Int32
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if broken.Load() {
			http.Redirect(w, r, "/other", 307)
			return
		}
		var job struct{ Task string }
		if json.NewDecoder(r.Body).Decode(&job) != nil {
			t.Error("body")
			return
		}
		w.WriteHeader(202)
		result := map[string]any{"model": "demo", "rankings": []any{map[string]int{"index": 0, "score": 1}}}
		if job.Task == "embed" {
			v := make([]float64, 384)
			v[0] = 1
			result = map[string]any{"model": "hashing-bow-not-a-model", "dimensions": 384, "vectors": [][]float64{v}}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": strings.Repeat("a", 32), "task": job.Task, "result": result, "status": "succeeded"})
	}))
	defer srv.Close()
	t.Setenv("ADA_RECALL_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("ADA_RECALL_TOKEN", fmt.Sprint("synthetic"))
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Embed(ctx); err == nil || calls.Load() != 0 {
		t.Fatal("without consent")
	}
	f.grant.Bridge = true
	f.allow()
	if n, err := f.Embed(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := f.Embed(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	got, err := f.Hybrid(ctx, "paraphrase")
	if err != nil || got.Mode != "hybrid" || len(got.Hits) != 1 || calls.Load() != 3 {
		t.Fatal(got, err, calls.Load())
	}
	broken.Store(true)
	got, err = f.Hybrid(ctx, "lookup")
	if err != nil || got.Mode != "lexical" || len(got.Hits) != 1 || calls.Load() != 4 {
		t.Fatal(got, err)
	}
}

func TestRecallBridgeFailures(t *testing.T) {
	f := fixtureRecall(t)
	f.grant.Bridge = true
	f.add("ada", "objective", "a", adaGoal)
	f.add("hrn", "reported", "b", `{"status":"done","final":"secondary lookup"}`)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	var mode atomic.Value
	mode.Store("null")
	var calls atomic.Int32
	var posted atomic.Int32
	polled := make(chan struct{}, 1)
	id := strings.Repeat("a", 32)
	v := "[1" + strings.Repeat(",0", 383) + "]"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var job struct {
			Task  string
			Input struct{ Texts []string }
		}
		current := mode.Load().(string)
		if r.Method == "POST" {
			if json.NewDecoder(r.Body).Decode(&job) != nil {
				t.Error("body")
				return
			}
			w.WriteHeader(202)
			if (current == "poll" || current == "interrupted") && job.Task == "embed" {
				posted.Store(int32(len(job.Input.Texts)))
				fmt.Fprintf(w, `{"id":%q,"task":"embed","status":"queued","result":null}`, id)
				return
			}
		} else {
			if current == "interrupted" {
				polled <- struct{}{}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(3 * time.Second):
					t.Error("poll not cancelled")
					return
				}
			}
			job.Task = "embed"
			job.Input.Texts = make([]string, posted.Load())
		}
		if current == "large" {
			fmt.Fprint(w, strings.Repeat(" ", 257<<10))
		}
		if current == "delay" {
			time.Sleep(200 * time.Millisecond)
		}
		result := `{"model":"demo","rankings":[{"index":1,"score":2},{"index":0,"score":1}]}`
		if job.Task == "embed" {
			vectors := strings.TrimSuffix(strings.Repeat(v+",", len(job.Input.Texts)), ",")
			result = `{"model":"hashing-bow-not-a-model","dimensions":384,"vectors":[` + vectors + `]}`
			switch current {
			case "null":
				result = strings.Replace(result, ",0", ",null", 1)
			case "duplicates":
				result = strings.Replace(result, `"dimensions":384`, `"dimensions":384,"dimensions":384`, 1)
			case "withdraw":
				if err := os.Remove(filepath.Join(f.dir, "recall.json")); err != nil {
					t.Error(err)
				}
			case "different":
				result = strings.Replace(result, "hashing-bow-not-a-model", "sentence-transformers/all-MiniLM-L6-v2", 1)
			}
		} else if current == "bad-rank" {
			result = strings.Replace(result, `"index":1`, `"index":0,"index":1`, 1)
		} else if current == "repeat" {
			result = strings.Replace(result, `"index":1`, `"index":0`, 1)
		}
		fmt.Fprintf(w, `{"id":%q,"task":%q,"status":"succeeded","result":%s,"error":null}`, id, job.Task, result)
	}))
	defer srv.Close()
	t.Setenv("ADA_RECALL_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("ADA_RECALL_TOKEN", "synthetic")
	first, err := os.Stat(filepath.Join(f.dir, f.name()))
	if err != nil {
		t.Fatal(err)
	}
	for _, which := range []string{"null", "large", "duplicates", "delay", "interrupted"} {
		mode.Store(which)
		deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
		if which == "delay" {
			cancel()
			deadline, cancel = context.WithTimeout(ctx, 70*time.Millisecond)
		}
		var err error
		if which == "interrupted" {
			finished := make(chan error, 1)
			go func() { _, e := f.Embed(deadline); finished <- e }()
			select {
			case <-polled:
				cancel()
				err = <-finished
			case <-deadline.Done():
				cancel()
				<-finished
				t.Fatal("never polled")
			}
		} else {
			_, err = f.Embed(deadline)
		}
		cancel()
		if err == nil {
			t.Fatal("accepted", which)
		}
		next, err := os.Stat(filepath.Join(f.dir, f.name()))
		if err != nil || !os.SameFile(first, next) {
			t.Fatal("overwrote checkpoint")
		}
	}
	mode.Store("poll")
	if n, err := f.Embed(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	before := calls.Load()
	for _, value := range credentialFixtures {
		if _, err := f.Hybrid(ctx, value); err == nil || calls.Load() != before {
			t.Error("sensitive query")
		}
	}
	got, err := f.Hybrid(ctx, "AX-17")
	if err != nil || got.Mode != "hybrid" || len(got.Hits) != 2 || got.Hits[0].Agent != "ada" {
		t.Fatal(got, err)
	}
	for _, which := range []string{"bad-rank", "repeat", "different"} {
		mode.Store(which)
		got, err = f.Hybrid(ctx, "AX-17")
		if err != nil || len(got.Hits) != 1 || got.Hits[0].Agent != "ada" {
			t.Fatal(which, got, err)
		}
	}
	mode.Store("withdraw")
	before = calls.Load()
	if _, err := f.Hybrid(ctx, "AX-17"); err == nil || calls.Load() != before+1 {
		t.Fatal("reranked after withdrawal")
	}
}
