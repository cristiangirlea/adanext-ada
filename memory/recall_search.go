package memory

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// RecallHit quotes untrusted data. Only a reviewed check has a BriefCitation.
type RecallHit struct {
	RecallEvent
	Ref, Origin, Text string
	Check             *BriefCitation `json:",omitempty"`
}
type RecallResult struct {
	Status    string
	Mode      string
	Hits      []RecallHit
	Stale     int
	Conflicts []string
}

func (row selectedEvent) hit(full bool) RecallHit {
	text := row.Text
	if !full {
		text = excerpt(text, 0)
	}
	return RecallHit{row.RecallEvent, row.Ref, row.Origin, text, row.Check}
}

func (r *Recall) Open(ctx context.Context, ref string) (RecallHit, error) {
	snap, _, err := r.current(ctx)
	if err != nil {
		return RecallHit{}, err
	}
	for _, row := range snap.rows {
		if row.Ref == ref && row.Revision == r.scope.Revision && r.unchanged(ctx, snap) == nil {
			return row.hit(true), nil
		}
	}
	return RecallHit{}, ErrBriefUnavailable
}

type ranked struct {
	row   selectedEvent
	exact bool
	score float64
}

func rankOrder(a, b ranked) int {
	if a.exact != b.exact {
		if a.exact {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(b.score, a.score), b.row.Time.Compare(a.row.Time), cmp.Compare(b.row.Sequence, a.row.Sequence), strings.Compare(a.row.Ref, b.row.Ref))
}

func lexical(ctx context.Context, rows []selectedEvent, idx recallIndex, query string) []ranked {
	query = strings.ToLower(strings.TrimSpace(query))
	var list []ranked
	scores := make([]float64, len(rows))
	for _, term := range slices.Sorted(maps.Keys(terms(ctx, query))) {
		df := 0
		for _, row := range rows {
			if idx.Docs[row.Ref].Terms[term] > 0 {
				df++
			}
		}
		if df == 0 {
			continue
		}
		for i, row := range rows {
			if tf := idx.Docs[row.Ref].Terms[term]; tf > 0 {
				scores[i] += (1 + math.Log(float64(tf))) * math.Log1p(float64(len(rows))/float64(df))
			}
		}
	}
	for i, row := range rows {
		exact := strings.Contains(strings.ToLower(row.Text), query) || strings.ToLower(row.Topic) == query
		if scores[i] > 0 || exact {
			list = append(list, ranked{row, exact, scores[i]})
		}
	}
	slices.SortFunc(list, rankOrder)
	return list
}

func (r *Recall) Search(ctx context.Context, q string) (RecallResult, error) {
	return r.search(ctx, q, false)
}

func (r *Recall) Hybrid(ctx context.Context, q string) (RecallResult, error) {
	return r.search(ctx, q, true)
}

func (r *Recall) search(ctx context.Context, q string, hybrid bool) (RecallResult, error) {
	if !safeQuery(q) {
		return RecallResult{}, ErrBriefUnavailable
	}
	snap, idx, err := r.current(ctx)
	if err != nil {
		return RecallResult{}, err
	}
	result := RecallResult{Status: "no-answer", Mode: "lexical", Hits: []RecallHit{}}
	var rows []selectedEvent
	for _, row := range snap.rows {
		if row.Revision != r.scope.Revision {
			result.Stale++
			continue
		}
		rows = append(rows, row)
	}
	conflict := conflicts(rows)
	list := lexical(ctx, rows, idx, q)
	if hybrid {
		if ranked, ok := r.hybrid(ctx, snap, rows, idx, q, list); ok {
			list = ranked
			result.Mode = "hybrid"
		}
	}
	match := strings.ToLower(strings.TrimSpace(q))
	for _, m := range list[:min(len(list), 8)] {
		hit := m.row.hit(false)
		lower := strings.ToLower(m.row.Text)
		if at := strings.Index(lower, match); at > 0 {
			// Lowercasing preserves rune count but can change the byte length.
			n := utf8.RuneCountInString(lower[:at])
			for pos := range m.row.Text {
				if n == 0 {
					hit.Text = excerpt(m.row.Text, pos)
					break
				}
				n--
			}
		}
		result.Hits = append(result.Hits, hit)
		result.Status = "evidence"
		if conflict[[2]string{m.row.Kind, m.row.Topic}] && !slices.Contains(result.Conflicts, m.row.Topic) {
			result.Conflicts = append(result.Conflicts, m.row.Topic)
		}
	}
	if len(result.Conflicts) > 0 {
		result.Status = "conflict"
	}
	if err := r.unchanged(ctx, snap); err != nil {
		return RecallResult{}, err
	}
	return result, nil
}
