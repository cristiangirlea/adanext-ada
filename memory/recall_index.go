package memory

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
)

const maxRecallIndex = 16 << 20

// Recall is bound to the trusted caller, independent of any query arguments.
type Recall struct {
	store *Store
	scope BriefScope
}

func OpenRecall(dir string, scope BriefScope) (*Recall, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrBriefUnavailable
	}
	return &Recall{&Store{root: root}, scope}, nil
}

func (r *Recall) Close() error { return r.store.Close() }

type recallIndex struct {
	Version int
	// Seen retains only opaque identities and event fingerprints after deletion.
	Seen map[string]string
	Docs map[string]indexedEvent
}
type indexedEvent struct {
	Terms  map[string]int
	Model  string    `json:",omitempty"`
	Vector []float64 `json:",omitempty"`
}

func (r *Recall) name() string {
	s := r.scope
	return "recall-index-" + recallHash([]string{s.User, s.TenantID, s.ProjectID}) + ".json"
}

type checkpoint struct {
	Index  json.RawMessage
	Digest string
}

func (r *Recall) load(create bool) (recallIndex, error) {
	var idx recallIndex
	root := r.store.root
	if _, err := root.Lstat(r.name()); create && errors.Is(err, fs.ErrNotExist) {
		return recallIndex{1, map[string]string{}, map[string]indexedEvent{}}, nil
	}
	b, err := recallFile(root, r.name(), maxRecallIndex)
	var c checkpoint
	if err != nil || !exact(b, &c, "Index", "Digest") || sumRecall(c.Index) != c.Digest || json.Unmarshal(c.Index, &idx) != nil ||
		idx.Version != 1 || idx.Seen == nil || idx.Docs == nil || len(idx.Docs) > maxBriefRecords {
		return recallIndex{}, ErrBriefUnavailable
	}
	return idx, nil
}

func (r *Recall) save(idx recallIndex) error {
	data, err := json.Marshal(idx)
	if err != nil || len(data) > maxRecallIndex-256 {
		return ErrBriefUnavailable
	}
	if WriteJSON(r.store.root, r.name(), checkpoint{data, sumRecall(data)}) != nil {
		return ErrBriefUnavailable
	}
	return nil
}

func terms(ctx context.Context, text string) map[string]int {
	tf := map[string]int{}
	tokens(ctx, text, func(w string, _ int) { tf[sumRecall([]byte(w))]++ })
	return tf
}

type selectedEvent struct {
	RecallEvent
	projection
	Ref string
}

type snapshot struct {
	grant recallGrant
	rows  []selectedEvent
}

func (r *Recall) selection(ctx context.Context) (snapshot, error) {
	g, err := grantFor(r.store.root, r.scope)
	if err != nil {
		return snapshot{}, err
	}
	snap := snapshot{grant: g}
	for _, e := range g.Records {
		if err := ctx.Err(); err != nil {
			return snapshot{}, err
		}
		p, err := e.source(r.store.root, r.scope)
		if err != nil {
			return snapshot{}, err
		}
		ref := recallHash([]string{e.identity(r.scope), recallHash(e)})
		snap.rows = append(snap.rows, selectedEvent{e, p, ref})
	}
	return snap, nil
}

func (r *Recall) unchanged(ctx context.Context, s snapshot) error {
	if scan, err := r.selection(ctx); err != nil || scan.grant.Bridge != s.grant.Bridge || !slices.Equal(scan.grant.Records, s.grant.Records) {
		return ErrBriefUnavailable
	}
	// Read consent last. A withdrawal during the projection scan must win.
	current, err := grantFor(r.store.root, r.scope)
	if err != nil || current.Bridge != s.grant.Bridge || !slices.Equal(current.Records, s.grant.Records) {
		return ErrBriefUnavailable
	}
	return ctx.Err()
}

// Sync is the only lexical writer. Publish the entire bounded working set and
// checkpoint together. An interrupted writer leaves the previous file usable.
func (r *Recall) Sync(ctx context.Context) error {
	return r.store.withFileLock("recall.lock", func() error {
		snap, err := r.selection(ctx)
		if err != nil {
			return err
		}
		idx, err := r.load(true)
		if err != nil {
			return err
		}
		live := map[string]bool{}
		changed := false
		for _, row := range snap.rows {
			key := row.identity(r.scope)
			if prior, ok := idx.Seen[key]; ok && prior != row.Ref {
				return ErrBriefUnavailable
			}
			live[row.Ref] = true
			doc, ok := idx.Docs[row.Ref]
			if !ok {
				doc.Terms = terms(ctx, row.Topic+" "+row.Text)
				idx.Seen[key] = row.Ref
				changed = true
			}
			if !snap.grant.Bridge && doc.Model != "" {
				doc.Model = ""
				doc.Vector = nil
				changed = true
			}
			idx.Docs[row.Ref] = doc
		}
		maps.DeleteFunc(idx.Docs, func(ref string, _ indexedEvent) bool {
			if !live[ref] {
				changed = true
			}
			return !live[ref]
		})
		if err := r.unchanged(ctx, snap); err != nil {
			return err
		}
		if !changed {
			if _, err := r.store.root.Lstat(r.name()); err == nil {
				return nil
			}
		}
		return r.save(idx)
	})
}

func (r *Recall) current(ctx context.Context) (snapshot, recallIndex, error) {
	snap, err := r.selection(ctx)
	if err != nil {
		return snapshot{}, recallIndex{}, err
	}
	idx, err := r.load(false)
	if err != nil {
		return snapshot{}, recallIndex{}, err
	}
	for _, row := range snap.rows {
		if _, ok := idx.Docs[row.Ref]; !ok || idx.Seen[row.identity(r.scope)] != row.Ref {
			return snapshot{}, recallIndex{}, ErrBriefUnavailable
		}
	}
	return snap, idx, nil
}

func safeQuery(q string) bool {
	return validBriefText(q) && len(q) <= 512 && !sensitive.MatchString(q) && !strings.ContainsRune(q, 0)
}
