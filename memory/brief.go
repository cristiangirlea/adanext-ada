package memory

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BriefScope identifies the linked Ada user and an exact project snapshot.
type BriefScope struct {
	User, TenantID, ProjectID, Revision string
}

// BriefReader obtains the caller's current identity, authorized project and
// selected evidence together. On each call, check access and reload current
// evidence. Return false on denial or a read failure. No citation is authority.
type BriefReader func() (current BriefScope, selected []BriefEvidence, ok bool)

type BriefKind int

const (
	VerifiedChange BriefKind = iota + 1
	CheckOutcome
	MarkdownExcerpt
	CodeExcerpt
)

// BriefSource names either a run and check (Topic) or a project-relative
// excerpt with a caller-assigned topic and one-based inclusive line numbers.
type BriefSource struct {
	Scope               BriefScope
	Kind                BriefKind
	Topic               string
	RunID               string
	Path                string
	FirstLine, LastLine int
	// FileDigest pins the entire Markdown file for ProjectBriefReader.
	FileDigest [sha256.Size]byte `json:",omitzero"`
}

// BriefEvidence is a selected excerpt or structured summary. Only verified
// changes carry a sequence, increasing in verification order. Only failed
// checks can supply a suggestion. The caller approves the entire record.
type BriefEvidence struct {
	Source   BriefSource
	Approved bool
	Sequence uint64
	Value    string
	NextStep string
}

// BriefCitation can be kept and reopened without storing quoted text.
type BriefCitation struct {
	Source BriefSource
	Digest [sha256.Size]byte
}

// BriefClaim quotes data. NextStep is a suggestion from the cited check,
// never an instruction to run it.
type BriefClaim struct {
	Citation BriefCitation
	Value    string
	NextStep string
}

// ErrBriefUnavailable deliberately discloses no details of inaccessible evidence.
var ErrBriefUnavailable = errors.New("project brief or citation unavailable")

// Bound a single selection and each quoted field.
const (
	maxBriefRecords = 256
	maxBriefBytes   = 4096
)

func validBriefID(s string) bool {
	return ValidIdentity(s) && strings.TrimSpace(s) != ""
}

func (s BriefScope) valid() bool {
	return validBriefID(s.User) && validBriefID(s.TenantID) && validBriefID(s.ProjectID) && validBriefID(s.Revision)
}

func validBriefText(s string) bool {
	return len(s) <= maxBriefBytes && utf8.ValidString(s) && strings.TrimSpace(s) != ""
}

func (s BriefSource) validExcerpt() bool {
	return s.RunID == "" && s.FirstLine > 0 && s.LastLine >= s.FirstLine &&
		validBriefText(s.Path) && fs.ValidPath(s.Path) && s.Path != "." &&
		!strings.ContainsAny(s.Path, "\\:") && strings.IndexFunc(s.Path, unicode.IsControl) < 0 &&
		(s.Kind == CodeExcerpt || strings.EqualFold(path.Ext(s.Path), ".md"))
}

func (e BriefEvidence) valid() bool {
	return e.validRecord(false)
}

func (e BriefEvidence) validRecord(allowMissingCheck bool) bool {
	s := e.Source
	if s.Kind != MarkdownExcerpt && s.FileDigest != ([sha256.Size]byte{}) {
		return false
	}
	missing := allowMissingCheck && s.Kind == CheckOutcome && e.Value == ""
	if (!missing && !validBriefText(e.Value)) || !validBriefID(s.Topic) {
		return false
	}
	if (e.Sequence != 0) != (s.Kind == VerifiedChange) {
		return false
	}
	if e.NextStep != "" && (s.Kind != CheckOutcome || e.Value != "failed" || !validBriefText(e.NextStep)) {
		return false
	}
	switch s.Kind {
	case VerifiedChange, CheckOutcome:
		if !validBriefID(s.RunID) || s.Path != "" || s.FirstLine != 0 || s.LastLine != 0 {
			return false
		}
		return s.Kind == VerifiedChange || missing || e.Value == "failed" || e.Value == "passed"
	case MarkdownExcerpt, CodeExcerpt:
		if !s.validExcerpt() {
			return false
		}
		// A trailing line ending belongs to the last quoted line.
		text := strings.ReplaceAll(e.Value, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		if strings.Count(strings.TrimSuffix(text, "\n"), "\n") > s.LastLine-s.FirstLine {
			return false
		}
		return true
	}
	return false
}

// Build returns one last verified change, then checks and excerpts ordered
// by kind and topic. Omit a topic if current sources disagree. Recheck the
// complete result before returning anything, including after a revocation.
func (read BriefReader) Build(scope BriefScope) ([]BriefClaim, error) {
	if read == nil || !scope.valid() {
		return nil, ErrBriefUnavailable
	}
	first, err := read.claims(scope)
	if err != nil {
		return nil, err
	}
	current, err := read.claims(scope)
	if err != nil || !slices.Equal(first, current) {
		return nil, ErrBriefUnavailable
	}
	return current, nil
}

// Reopen accepts only a citation still supported by the current brief.
func (read BriefReader) Reopen(scope BriefScope, ref BriefCitation) (BriefClaim, error) {
	if ref.Source.Scope != scope {
		return BriefClaim{}, ErrBriefUnavailable
	}
	claims, err := read.Build(scope)
	if err == nil {
		for _, c := range claims {
			if c.Citation == ref {
				return c, nil
			}
		}
	}
	return BriefClaim{}, ErrBriefUnavailable
}

func (read BriefReader) claims(scope BriefScope) ([]BriefClaim, error) {
	current, rows, ok := read()
	if !ok || current != scope || len(rows) > maxBriefRecords {
		return nil, ErrBriefUnavailable
	}
	type subject struct {
		kind  BriefKind
		topic string
	}
	type choice struct {
		claim    BriefClaim
		sequence uint64
		conflict bool
	}
	type check struct{ run, topic string }
	failed := make(map[check]bool)
	var selected []BriefEvidence
	for _, e := range rows {
		s := e.Source
		if !e.Approved || s.Scope != scope {
			continue
		}
		if !e.valid() {
			return nil, ErrBriefUnavailable
		}
		if s.Kind == CheckOutcome && e.Value == "failed" {
			failed[check{s.RunID, s.Topic}] = true
		}
		selected = append(selected, e)
	}
	choices := make(map[subject]choice)
	for _, e := range selected {
		s := e.Source
		key := subject{s.Kind, s.Topic}
		if s.Kind == VerifiedChange {
			// A failed verification disqualifies this change even if
			// another record for that same run and check says it passed.
			if failed[check{s.RunID, s.Topic}] {
				continue
			}
			key.topic = ""
		}
		old, exists := choices[key]
		if old.sequence > e.Sequence {
			continue
		}
		// All fields are validated strings, integers or booleans.
		data, err := json.Marshal(e)
		if err != nil {
			return nil, ErrBriefUnavailable
		}
		ref := BriefCitation{Source: s, Digest: sha256.Sum256(data)}
		c := BriefClaim{Citation: ref, Value: e.Value, NextStep: e.NextStep}
		if !exists || old.sequence < e.Sequence {
			choices[key] = choice{claim: c, sequence: e.Sequence}
			continue
		}
		if old.claim.Value != c.Value || old.claim.NextStep != c.NextStep {
			old.conflict = true
		}
		// Equivalent evidence can arrive in any order.
		if bytes.Compare(ref.Digest[:], old.claim.Citation.Digest[:]) < 0 {
			old.claim = c
		}
		choices[key] = old
	}
	var claims []BriefClaim
	for _, v := range choices {
		if !v.conflict {
			claims = append(claims, v.claim)
		}
	}
	slices.SortFunc(claims, func(a, b BriefClaim) int {
		x, y := a.Citation.Source, b.Citation.Source
		return cmp.Or(cmp.Compare(x.Kind, y.Kind), cmp.Compare(x.Topic, y.Topic))
	})
	return claims, nil
}
