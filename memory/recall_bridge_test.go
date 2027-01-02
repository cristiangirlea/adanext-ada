package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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

func TestRecallSemanticSupport(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "storage", strings.Replace(adaGoal, "Fix lookup AX-17", "Use quartz for restart recovery", 1))
	f.add("hrn", "reported", "report", `{"final":"Inspect queue depth first","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Inspect queue depth again","status":"done"}`)
	f.grant.Bridge = true
	f.allow()
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	var maxBatch atomic.Int32
	var incomplete atomic.Bool
	var failRerank atomic.Bool
	var rejectedRerank atomic.Bool
	var interrupt atomic.Value
	interrupt.Store(func(string) {})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job struct {
			Task  string
			Input struct{ Texts, Documents []string }
		}
		if json.NewDecoder(r.Body).Decode(&job) != nil {
			t.Error("body")
			return
		}
		interrupt.Load().(func(string))(job.Task)
		var result any
		switch job.Task {
		case "embed":
			if len(job.Input.Texts) > 8 {
				t.Error("oversized batch")
			}
			if n := int32(len(job.Input.Texts)); n > maxBatch.Load() {
				maxBatch.Store(n)
			}
			var vectors [][]float64
			for _, s := range job.Input.Texts {
				v := make([]float64, 384)
				switch s {
				case "Use quartz for restart recovery":
					v[0] = 1
				case "latest queue depth", "older queue depth queue depth":
					v[0] = 1 // Orthogonal to the full query.
				case "Inspect queue depth first", "strong queue depth queue depth":
					v[1] = 1
				case "Inspect queue depth again":
					v[2] = 1
				case "resuming after process failure":
					v[0] = .4
					v[1] = .2
				case "close match":
					v[0] = .4
					v[1] = .38
				case "queue depth":
					v[1] = .6
					v[2] = .6
				case "how long does restart recovery take":
					v[0] = .95
				case "restart cost":
					v[0] = .65
				case "restart":
					v[0] = .85
				}
				v[3] = math.Sqrt(1 - dot(v, v))
				vectors = append(vectors, v)
			}
			if incomplete.Load() {
				vectors = vectors[:1]
			}
			result = map[string]any{"model": "sentence-transformers/all-MiniLM-L6-v2", "dimensions": 384, "vectors": vectors}
		case "rerank":
			if failRerank.Load() {
				rejectedRerank.Store(true)
				w.WriteHeader(503)
				return
			}
			var ranks []map[string]int
			for i, doc := range job.Input.Documents {
				score := 0
				if strings.HasSuffix(doc, "first") {
					score = 10
				}
				ranks = append(ranks, map[string]int{"index": i, "score": score})
			}
			result = map[string]any{"model": "demo", "rankings": ranks}
		}
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(map[string]any{"id": strings.Repeat("a", 32), "task": job.Task, "result": result, "status": "succeeded"})
	}))
	defer srv.Close()
	t.Setenv("ADA_RECALL_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("ADA_RECALL_TOKEN", "synthetic")
	if n, err := f.Embed(ctx); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	for _, test := range []struct{ q, want string }{
		{"resuming after process failure", "quartz"},
		{"close match", ""},
		{"restart cost", ""},
		{"how long does restart recovery take", ""},
		{"queue depth", "again"},
		{"one two three four five six seven eight nine ten", ""},
	} {
		got, err := f.Hybrid(ctx, test.q)
		if err != nil || got.Mode != "hybrid" || test.want == "" && got.Status != "no-answer" || test.want != "" && (len(got.Hits) == 0 || !strings.Contains(got.Hits[0].Text, test.want)) {
			t.Errorf("%s: %v %v", test.q, got, err)
		}
	}
	if maxBatch.Load() != 8 {
		t.Fatal("missing bounded query batch", maxBatch.Load())
	}
	incomplete.Store(true)
	want, err := f.Search(ctx, "queue depth")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.Hybrid(ctx, "queue depth"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("incomplete query fallback", got, err)
	}
	incomplete.Store(false)
	for _, task := range []string{"embed", "rerank"} {
		child, cancel := context.WithCancel(ctx)
		interrupt.Store(func(name string) {
			if name == task {
				cancel()
			}
		})
		got, err := f.Hybrid(child, "queue depth")
		cancel()
		if err == nil || len(got.Hits) > 0 {
			t.Fatal("returned cancelled evidence", task, got)
		}
	}
	interrupt.Store(func(string) {})
	// All documents tie on vector score. The oldest is the only one with
	// a duration. It must survive both cutoffs even without lexical overlap.
	duration := fixtureRecall(t)
	duration.grant.Bridge = true
	duration.add("hrn", "reported", "report", `{"final":"Archival processing `+strings.Repeat("detail ", 60)+`lasts 7 minutes","status":"done"}`)
	for i := 0; i < 17; i++ {
		duration.add("hrn", "reported", "report", fmt.Sprintf(`{"final":"Archival processing ticket %d","status":"done"}`, i))
	}
	if err := duration.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		n, err := duration.Embed(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	query := "how long does preservation take"
	if got, err := duration.Search(ctx, query); err != nil || len(got.Hits) > 0 {
		t.Fatal(got, err)
	}
	for _, mode := range []string{"hybrid", "lexical"} {
		if mode == "lexical" {
			failRerank.Store(true)
			query = "how long does archival processing take"
		}
		got, err := duration.Hybrid(ctx, query)
		if err != nil || got.Mode != mode || len(got.Hits) != 1 || got.Hits[0].Sequence != 1 || got.Hits[0].Origin != "assistant" || !strings.Contains(got.Hits[0].Text, "7 minutes") {
			t.Fatal(got, err)
		}
	}
	failRerank.Store(false)
	if !rejectedRerank.Load() {
		t.Fatal("fallback did not reach reranking")
	}
	// All older records have higher term frequency. For the eight-slot
	// cutoff they also get a vector boost. For the sixteen-slot cutoff
	// all document vectors are orthogonal to the query. In neither case
	// can vector search rescue the newest exact match.
	for _, total := range []int{9, 17} {
		order := fixtureRecall(t)
		order.grant.Bridge = true
		order.add("hrn", "reported", "report", `{"final":"latest queue depth","status":"done"}`)
		order.grant.Records[0].Time = time.Unix(300, 0).UTC()
		older := `{"final":"older queue depth queue depth","status":"done"}`
		if total == 9 {
			older = `{"final":"strong queue depth queue depth","status":"done"}`
		}
		for len(order.grant.Records) < total {
			order.add("hrn", "reported", "report", older)
		}
		if err := order.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		for {
			n, err := order.Embed(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				break
			}
		}
		got, err := order.Hybrid(ctx, "queue depth")
		if err != nil || got.Mode != "hybrid" || len(got.Hits) != 8 {
			t.Fatal(total, got, err)
		}
		for i, hit := range got.Hits {
			want := 1
			if i > 0 {
				want = total - i + 1
			}
			if int(hit.Sequence) != want {
				t.Errorf("%d matches, rank %d: got %d want %d", total, i+1, hit.Sequence, want)
				break
			}
		}
	}
}

func TestVectorAdmission(t *testing.T) {
	for _, tc := range []struct {
		score, other, shorter float64
		want                  bool
	}{
		{.29999, 0, 0, false}, {.30, 0, 0, true}, {.30, .22, 0, true}, {.30, .221, 0, false},
		{.36, .28, 0, true}, {.36, .28001, 0, false},
		{.5, 0, .58, true}, {.5, 0, .581, false},
		{.57, 0, .65, true}, {.57, 0, .65001, false},
	} {
		var rows []selectedEvent
		idx := recallIndex{Docs: map[string]indexedEvent{}}
		for i, s := range []float64{tc.score, tc.other} {
			if s == 0 {
				continue
			}
			name := fmt.Sprint(i)
			rows = append(rows, selectedEvent{Ref: name})
			v := make([]float64, 384)
			v[i] = 1
			idx.Docs[name] = indexedEvent{Model: recallEncoder, Vector: v}
		}
		v, w := make([]float64, 384), make([]float64, 384)
		v[0], v[1], w[0] = tc.score, tc.other, tc.shorter
		v[2] = math.Sqrt(1 - dot(v, v))
		w[2] = math.Sqrt(1 - dot(w, w))
		q := bridgeResult{Model: recallEncoder, Vectors: [][]float64{v, w}}
		if got := vectorCandidates(rows, idx, q); (len(got) > 0) != tc.want {
			t.Error(tc, len(got))
		}
	}
}

func TestUnqualifiedVectorFloor(t *testing.T) {
	for _, model := range []string{recallEncoder, "hashing-bow-not-a-model"} {
		v := make([]float64, 384)
		v[0] = 1
		idx := recallIndex{Docs: map[string]indexedEvent{"a": {Model: model, Vector: v}}}
		for _, score := range []float64{.44999, .45} {
			w := make([]float64, 384)
			w[0], w[1] = score, math.Sqrt(1-score*score)
			q := bridgeResult{Model: model, Vectors: [][]float64{w}}
			got := vectorCandidates([]selectedEvent{{Ref: "a"}}, idx, q)
			if (len(got) > 0) != (score == .45) {
				t.Error(model, score, len(got))
			}
		}
	}
}
