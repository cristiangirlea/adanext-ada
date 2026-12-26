package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/cristiangirlea/adanext-ada/internal/jsonobject"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"
)

type bridgeResult struct {
	Model      string
	Dimensions int
	Vectors    [][]float64
	Rankings   []struct {
		Index *int
		Score *float64
	}
}

var jobID = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,15}-)?[a-f0-9]{32}$`)

// The operator chooses a port, never a URL from a record or client.
// Bound both the worker job and the whole client request. Never retry a POST.
func bridgeJob(ctx context.Context, task string, input any) (bridgeResult, bool) {
	var zero bridgeResult
	port, err := strconv.ParseUint(os.Getenv("ADA_RECALL_PORT"), 10, 16)
	token := os.Getenv("ADA_RECALL_TOKEN")
	if err != nil || port == 0 || token == "" {
		return zero, false
	}
	base := "http://127.0.0.1:" + strconv.Itoa(int(port)) + "/v1/jobs"
	tr := &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 8192}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	b, err := json.Marshal(map[string]any{"task": task, "input": input, "timeout_ms": 3000})
	if err != nil || len(b) > 256<<10 {
		return zero, false
	}
	id := ""
	for i := 0; i < 80; i++ {
		method, url, status := "GET", base+"/"+id, 200
		var body io.Reader
		if i == 0 {
			method, url, status, body = "POST", base, 202, bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, body)
		if err != nil {
			return zero, false
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return zero, false
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
		res.Body.Close()
		reply, valid := parseJob(data)
		if err != nil || res.StatusCode != status || len(data) >= 256<<10 || !valid || reply.Task != task || !jobID.MatchString(reply.ID) || id != "" && reply.ID != id {
			return zero, false
		}
		id = reply.ID
		switch reply.Status {
		case "succeeded":
			return parseBridgeResult(task, reply.Result)
		case "queued", "running":
			select {
			case <-ctx.Done():
				return zero, false
			case <-time.After(50 * time.Millisecond):
			}
		default:
			return zero, false
		}
	}
	return zero, false
}

type bridgeReply struct {
	ID, Task, Status string
	Result           json.RawMessage
}

// Job snapshots can have null error, progress and pending result fields.
// Check the envelope separately so null is never accepted as a number.
func parseJob(data []byte) (bridgeReply, bool) {
	var reply bridgeReply
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return reply, false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || seen[name] {
			return reply, false
		}
		seen[name] = true
		switch name {
		case "id", "task", "status", "result", "error", "progress", "timeout_ms":
		default:
			return reply, false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || name == "error" && string(raw) != "null" {
			return reply, false
		}
	}
	if json.Unmarshal(data, &reply) != nil {
		return reply, false
	}
	return reply, true
}

func parseBridgeResult(task string, data []byte) (bridgeResult, bool) {
	var res bridgeResult
	if bytes.Contains(data, []byte("null")) {
		return res, false
	}
	if task == "embed" {
		if !exact(data, &res, "model", "dimensions", "vectors") {
			return res, false
		}
	} else {
		var rows struct{ Rankings []json.RawMessage }
		if !exact(data, &res, "model", "rankings") || json.Unmarshal(data, &rows) != nil {
			return res, false
		}
		for _, row := range rows.Rankings {
			if _, err := jsonobject.Fields(row, nil, "index", "score"); err != nil {
				return res, false
			}
		}
	}
	return res, res.Model != ""
}

func dot(a, b []float64) float64 {
	if len(a) != 384 || len(b) != 384 {
		return 0
	}
	var s float64
	for i, x := range a {
		s += x * b[i]
	}
	return s
}

func embeddings(ctx context.Context, text []string) (bridgeResult, bool) {
	res, ok := bridgeJob(ctx, "embed", map[string]any{"texts": text})
	if !ok || res.Dimensions != 384 || len(res.Vectors) != len(text) ||
		(res.Model != "hashing-bow-not-a-model" && res.Model != "sentence-transformers/all-MiniLM-L6-v2") {
		return bridgeResult{}, false
	}
	for _, v := range res.Vectors {
		if math.Abs(dot(v, v)-1) > 0.001 {
			return bridgeResult{}, false
		}
	}
	return res, true
}

// Embed drains one batch. A missing vector in a permitted current document
// represents queued work. Failed jobs leave lexical state intact.
func (r *Recall) Embed(ctx context.Context) (int, error) {
	count := 0
	err := r.store.withFileLock("recall.lock", func() error {
		snap, idx, err := r.current(ctx)
		if err != nil || !snap.grant.Bridge {
			return ErrBriefUnavailable
		}
		var refs, text []string
		for _, row := range snap.rows {
			if row.Revision != r.scope.Revision || idx.Docs[row.Ref].Model != "" {
				continue
			}
			refs = append(refs, row.Ref)
			text = append(text, row.Text)
			if len(refs) == 8 {
				break
			}
		}
		if len(refs) == 0 {
			return nil
		}
		if r.unchanged(ctx, snap) != nil {
			return ErrBriefUnavailable
		}
		res, ok := embeddings(ctx, text)
		if !ok || r.unchanged(ctx, snap) != nil {
			return ErrBriefUnavailable
		}
		for i, ref := range refs {
			doc := idx.Docs[ref]
			doc.Vector = res.Vectors[i]
			doc.Model = res.Model
			idx.Docs[ref] = doc
		}
		if err := r.save(idx); err != nil {
			return err
		}
		count = len(refs)
		return nil
	})
	return count, err
}

func (r *Recall) hybrid(ctx context.Context, snap snapshot, rows []selectedEvent, idx recallIndex, q string, lex []ranked) ([]ranked, bool) {
	if !snap.grant.Bridge || !slices.ContainsFunc(rows, func(row selectedEvent) bool { return idx.Docs[row.Ref].Model != "" }) || r.unchanged(ctx, snap) != nil {
		return lex, false
	}
	query, ok := embeddings(ctx, []string{q})
	if !ok {
		return lex, false
	}
	var vec []ranked
	for _, row := range rows {
		doc := idx.Docs[row.Ref]
		if doc.Model != query.Model {
			continue
		}
		if score := dot(doc.Vector, query.Vectors[0]); score >= 0.45 {
			vec = append(vec, ranked{row, false, score})
		}
	}
	slices.SortFunc(vec, rankOrder)
	// Reciprocal rank fusion. Preserve exact matches across both ranking stages.
	fused := map[string]ranked{}
	for _, list := range [][]ranked{lex, vec} {
		for i, item := range list[:min(len(list), 16)] {
			prior := fused[item.row.Ref]
			item.score = prior.score + 1/float64(61+i)
			item.exact = item.exact || prior.exact
			fused[item.row.Ref] = item
		}
	}
	var pool []ranked
	for _, item := range fused {
		pool = append(pool, item)
	}
	slices.SortFunc(pool, rankOrder)
	pool = pool[:min(len(pool), 8)]
	if len(pool) == 0 {
		return pool, true
	}
	var docs []string
	for _, item := range pool {
		docs = append(docs, item.row.Text)
	}
	if r.unchanged(ctx, snap) != nil {
		return lex, false
	}
	res, ok := bridgeJob(ctx, "rerank", map[string]any{"query": q, "documents": docs})
	if !ok || len(res.Rankings) != len(pool) {
		return lex, false
	}
	seen := map[int]bool{}
	for _, row := range res.Rankings {
		if row.Index == nil || row.Score == nil || *row.Index < 0 || *row.Index >= len(pool) || seen[*row.Index] {
			return lex, false
		}
		seen[*row.Index] = true
		pool[*row.Index].score = *row.Score
	}
	slices.SortStableFunc(pool, func(a, b ranked) int {
		if a.exact == b.exact && a.score == b.score {
			return 0
		}
		return rankOrder(a, b)
	})
	return pool, true
}
