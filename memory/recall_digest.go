package memory

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// Handoff is a set of quotations. Reports and file mentions are never proof.
type Handoff struct {
	Objective, Reported, Checks, Blockers, Decisions, Files, Next []RecallHit
	Conflicts                                                     []string
	Stale                                                         int
	Truncated                                                     bool
}

func conflicts(rows []selectedEvent) map[[2]string]bool {
	seen := map[[2]string]string{}
	conflict := map[[2]string]bool{}
	for _, row := range rows {
		switch row.Kind {
		case "check", "decision", "knowledge":
		default:
			continue
		}
		key := [2]string{row.Kind, row.Topic}
		if prior, ok := seen[key]; ok && prior != row.Text {
			conflict[key] = true
		}
		seen[key] = row.Text
	}
	return conflict
}

func (r *Recall) Digest(ctx context.Context, session string) (Handoff, error) {
	snap, _, err := r.current(ctx)
	if err != nil {
		return Handoff{}, err
	}
	var h Handoff
	var rows []selectedEvent
	for _, row := range snap.rows {
		if row.Revision != r.scope.Revision {
			h.Stale++
			continue
		}
		rows = append(rows, row)
	}
	conflict := conflicts(rows)
	slices.SortFunc(rows, func(a, b selectedEvent) int {
		return cmp.Or(b.Time.Compare(a.Time), cmp.Compare(b.Sequence, a.Sequence), strings.Compare(a.Ref, b.Ref))
	})
	seen := map[[2]string]bool{}
	for _, row := range rows {
		if session != "" && session != row.Agent+"/"+row.Session {
			continue
		}
		if conflict[[2]string{row.Kind, row.Topic}] {
			if !slices.Contains(h.Conflicts, row.Topic) {
				h.Conflicts = append(h.Conflicts, row.Topic)
			}
			continue
		}
		if row.Kind == "objective" {
			h.Objective = []RecallHit{row.hit(false)}
			continue
		}
		key := [2]string{row.Kind, row.Text}
		if seen[key] {
			continue
		}
		seen[key] = true
		var group *[]RecallHit
		switch row.Kind {
		case "next":
			if len(h.Next) > 0 {
				continue
			}
			group = &h.Next
		case "reported":
			group = &h.Reported
		case "check":
			group = &h.Checks
		case "blocker":
			group = &h.Blockers
		case "decision", "knowledge":
			group = &h.Decisions
		case "file":
			group = &h.Files
		default:
			return Handoff{}, ErrBriefUnavailable
		}
		if len(*group) >= 4 {
			h.Truncated = true
			continue
		}
		*group = append(*group, row.hit(false))
	}
	if err := r.unchanged(ctx, snap); err != nil {
		return Handoff{}, err
	}
	return h, nil
}
