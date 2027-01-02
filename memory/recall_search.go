package memory

import (
	"cmp"
	"context"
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
	row     selectedEvent
	exact   bool
	score   float64
	witness int // end of the supporting value in row.Text, if required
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

// Ignore common question scaffolding for partial matches only. Exact phrases
// and topic names still use the original query.
func filler(w string) bool {
	switch w {
	case "a", "an", "the", "of", "for", "to", "with", "by", "from", "at", "and", "in", "on",
		"what", "which", "who", "where", "when", "how", "why", "is", "was", "were", "are",
		"do", "did", "does", "can", "we", "our", "it", "has", "have", "had":
		return true
	}
	return false
}

// Probe the existing hashed index for common English inflections.
// One query word can contribute at most one match, even if both forms occur.
func termForms(w string) []string {
	forms := []string{sumRecall([]byte(w))}
	if len(w) < 4 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz") != "" {
		return forms
	}
	base := w
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 5:
		base = strings.TrimSuffix(w, "ies") + "y"
	case strings.HasSuffix(w, "ss"), strings.HasSuffix(w, "us"), strings.HasSuffix(w, "is"):
		return forms
	case strings.HasSuffix(w, "s"):
		base = strings.TrimSuffix(w, "s")
	case strings.HasSuffix(w, "ing") && len(w) >= 7:
		base = strings.TrimSuffix(w, "ing")
		forms = append(forms, sumRecall([]byte(base+"e")))
	case strings.HasSuffix(w, "ied") && len(w) >= 6:
		base = strings.TrimSuffix(w, "ied") + "y"
	case strings.HasSuffix(w, "ed") && len(w) >= 6:
		base = strings.TrimSuffix(w, "ed")
		forms = append(forms, sumRecall([]byte(base+"e")))
	}
	if base != w {
		forms = append(forms, sumRecall([]byte(base)))
	}
	variants := []string{base + "s", base + "ed", base + "ing"}
	if strings.HasSuffix(base, "y") && !strings.ContainsRune("aeiou", rune(base[len(base)-2])) {
		variants[0] = strings.TrimSuffix(base, "y") + "ies"
		variants[1] = strings.TrimSuffix(base, "y") + "ied"
	} else if strings.HasSuffix(base, "e") {
		variants[1] = base + "d"
		variants[2] = strings.TrimSuffix(base, "e") + "ing"
	}
	for _, v := range variants {
		if v != w {
			forms = append(forms, sumRecall([]byte(v)))
		}
	}
	return forms
}

func lexical(ctx context.Context, rows []selectedEvent, idx recallIndex, query string) []ranked {
	query = strings.ToLower(strings.TrimSpace(query))
	var list []ranked
	scores := make([]float64, len(rows))
	matched := make([]int, len(rows))
	distinctive := make([]bool, len(rows))
	seen := map[string]bool{}
	linked, inflected := false, false
	tokens(ctx, query, func(w string, _ int) {
		if filler(w) {
			// A leading "what is the" does not make a short topic phrase
			// descriptive. Look for connecting words after the first term.
			if len(seen) > 0 {
				linked = true
			}
			return
		}
		if seen[w] {
			return
		}
		seen[w] = true
		if len(w) >= 6 && (strings.HasSuffix(w, "ing") || strings.HasSuffix(w, "ed")) {
			inflected = true
		}
		forms := termForms(w)
		df := 0
		counts := make([]int, len(rows))
		for i, row := range rows {
			doc := idx.Docs[row.Ref]
			for _, term := range forms {
				counts[i] = max(counts[i], doc.Terms[term])
			}
			if counts[i] > 0 {
				df++
			}
		}
		if df == 0 {
			return
		}
		rare := utf8.RuneCountInString(w) >= 4 && df <= max(1, len(rows)/10)
		for i, tf := range counts {
			if tf > 0 {
				distinctive[i] = distinctive[i] || rare
				matched[i]++
				scores[i] += (1 + math.Log(float64(tf))) * math.Log1p(float64(len(rows))/float64(df))
			}
		}
	})
	// Short queries often name a topic plus an essential qualifier.
	// In a description, one uncommon word can be the only lexical anchor
	// left after rephrasing. Do not extend this to short keyword lookups.
	required := len(seen)
	description := required >= 4 || required >= 3 && (linked || inflected)
	if required >= 4 {
		required = (required + 1) / 2
	}
	for i, row := range rows {
		exact := strings.Contains(strings.ToLower(row.Text), query) || strings.ToLower(row.Topic) == query
		if exact || required > 0 && matched[i] >= required || description && distinctive[i] {
			list = append(list, ranked{row: row, exact: exact, score: scores[i]})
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
	fact := requestedFact(q)
	list := fact.filter(lexical(ctx, rows, idx, q))
	if hybrid {
		if ranked, ok := r.hybrid(ctx, snap, rows, idx, q, list, fact); ok {
			list = ranked
			result.Mode = "hybrid"
		}
	}
	match := strings.ToLower(strings.TrimSpace(q))
	for _, m := range list[:min(len(list), 8)] {
		hit := m.row.hit(false)
		lower := strings.ToLower(m.row.Text)
		if m.witness > 0 {
			_, size := utf8.DecodeLastRuneInString(m.row.Text[:m.witness])
			hit.Text = excerpt(m.row.Text, m.witness-size)
		} else if at := strings.Index(lower, match); at > 0 {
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
