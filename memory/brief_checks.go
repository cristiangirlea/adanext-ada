package memory

import (
	"maps"
	"slices"
)

// OrderedCheck pairs an approved check with its host-supplied run order.
// A larger positive order means newer. Every check in a run has the same
// order. An empty Value records a check for which no result arrived.
type OrderedCheck struct {
	Order    uint64
	Evidence BriefEvidence
}

// BriefCheckSelection separates citable records from sorted topic IDs that
// lack a result or have contradictory current records.
type BriefCheckSelection struct {
	Records                 []BriefEvidence
	Unresolved, Conflicting []string
}

// SelectBriefChecks keeps the newest approved checks for the exact scope.
// Supply changes and excerpts in records, and all checks in checks. Recompute
// inside the reader after resolving access and the current snapshot each time.
// A host must withhold the selection if it cannot establish complete history.
func SelectBriefChecks(scope BriefScope, records []BriefEvidence, checks []OrderedCheck) (BriefCheckSelection, error) {
	if !scope.valid() || len(records) > maxBriefRecords || len(checks) > maxBriefRecords-len(records) {
		return BriefCheckSelection{}, ErrBriefUnavailable
	}
	type verification struct{ run, topic string }
	type choice struct {
		check    OrderedCheck
		conflict bool
	}
	blocked := make(map[verification]bool)
	orders := make(map[string]uint64)
	latest := make(map[string]choice)
	for _, check := range checks {
		e := check.Evidence
		s := e.Source
		if !e.Approved || s.Scope != scope {
			continue
		}
		if s.Kind != CheckOutcome || !e.validRecord(true) || check.Order == 0 {
			return BriefCheckSelection{}, ErrBriefUnavailable
		}
		if order, ok := orders[s.RunID]; ok && order != check.Order {
			return BriefCheckSelection{}, ErrBriefUnavailable
		}
		orders[s.RunID] = check.Order

		// Even a superseded failure invalidates its own change. Missing
		// verification cannot support the change either.
		if e.Value != "passed" {
			blocked[verification{s.RunID, s.Topic}] = true
		}
		old := latest[s.Topic]
		switch {
		case check.Order > old.check.Order:
			latest[s.Topic] = choice{check: check}
		case check.Order == old.check.Order:
			prior := old.check.Evidence
			if prior.Value != e.Value || prior.NextStep != e.NextStep {
				old.conflict = true
			} else if s.RunID < prior.Source.RunID {
				// Equivalent tied results need a stable citation.
				old.check = check
			}
			latest[s.Topic] = old
		}
	}
	var out BriefCheckSelection
	for _, e := range records {
		s := e.Source
		if !e.Approved || s.Scope != scope {
			continue
		}
		if s.Kind == CheckOutcome || (!e.valid() && !e.validMarkdownSelection()) {
			return BriefCheckSelection{}, ErrBriefUnavailable
		}
		if s.Kind == VerifiedChange && blocked[verification{s.RunID, s.Topic}] {
			continue
		}
		out.Records = append(out.Records, e)
	}
	for _, topic := range slices.Sorted(maps.Keys(latest)) {
		item := latest[topic]
		switch {
		case item.conflict:
			out.Conflicting = append(out.Conflicting, topic)
		case item.check.Evidence.Value == "":
			out.Unresolved = append(out.Unresolved, topic)
		default:
			out.Records = append(out.Records, item.check.Evidence)
		}
	}
	return out, nil
}
