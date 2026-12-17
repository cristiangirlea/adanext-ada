package memory

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// BriefSelection is the host's current authorization decision. The host
// keeps Root open and supplies only reviewed file metadata and summaries.
type BriefSelection struct {
	Scope   BriefScope
	Root    *os.Root
	Records []BriefEvidence
}

// ProjectBriefReader resolves access on every read. A Markdown record names
// an approved file digest and range, with an empty Value to fill from disk.
func ProjectBriefReader(resolve func() (BriefSelection, bool)) BriefReader {
	if resolve == nil {
		return nil
	}
	return func() (BriefScope, []BriefEvidence, bool) {
		sel, ok := resolve()
		if !ok || !sel.Scope.valid() || len(sel.Records) > maxBriefRecords {
			return BriefScope{}, nil, false
		}
		var rows []BriefEvidence
		for _, e := range sel.Records {
			s := e.Source
			if !e.Approved || s.Scope != sel.Scope {
				continue
			}
			switch s.Kind {
			case VerifiedChange, CheckOutcome:
			case MarkdownExcerpt:
				if sel.Root == nil || !e.validMarkdownSelection() {
					return BriefScope{}, nil, false
				}
				e.Value = briefExcerpt(sel.Root, s)
			default:
				return BriefScope{}, nil, false
			}
			if !e.valid() {
				return BriefScope{}, nil, false
			}
			rows = append(rows, e)
		}
		return sel.Scope, rows, true
	}
}

func (e BriefEvidence) validMarkdownSelection() bool {
	s := e.Source
	return s.Kind == MarkdownExcerpt && e.Value == "" && e.Sequence == 0 && e.NextStep == "" &&
		validBriefID(s.Topic) && s.validExcerpt() && s.FileDigest != ([sha256.Size]byte{})
}

const maxBriefFile = 256 << 10

// Empty excerpts fail validation. Never include a path or partial text in an error.
func briefExcerpt(root *os.Root, s BriefSource) string {
	name, err := filepath.Localize(s.Path)
	if err != nil {
		return ""
	}
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > maxBriefFile {
		return ""
	}
	file, err := root.OpenFile(name, os.O_RDONLY|briefOpenFlag, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || info.Size() > maxBriefFile {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBriefFile+1))
	if err != nil || len(data) > maxBriefFile || int64(len(data)) != info.Size() || sha256.Sum256(data) != s.FileDigest {
		return ""
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bytes.IndexByte(bytes.ReplaceAll(data, []byte("\r\n"), nil), '\r') >= 0 {
		return ""
	}
	var n, offset, start int
	for line := range bytes.Lines(data) {
		n++
		if n == s.FirstLine {
			start = offset
		}
		offset += len(line)
		if n == s.LastLine {
			end := offset
			if data[end-1] == '\n' {
				end--
				if end > start && data[end-1] == '\r' {
					end--
				}
			}
			if end-start > maxBriefBytes {
				return ""
			}
			return string(data[start:end])
		}
	}
	return ""
}
