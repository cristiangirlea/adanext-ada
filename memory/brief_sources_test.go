package memory_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cristiangirlea/adanext-ada/memory"
)

const guide = "# Export\r\nBatch size: 50\r\nUTF-8: café\r\nOther text"

func ExampleProjectBriefReader() {
	dir, err := os.MkdirTemp("", "brief")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	text := []byte("# Export\nBatch size: 50\n")
	if err := os.WriteFile(filepath.Join(dir, "guide.md"), text, 0600); err != nil {
		panic(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		panic(err)
	}
	defer root.Close()
	scope := memory.BriefScope{User: "owner", TenantID: "team", ProjectID: "kiln", Revision: "r2"}
	approved := memory.BriefEvidence{Approved: true, Source: memory.BriefSource{
		Scope: scope, Kind: memory.MarkdownExcerpt, Path: "guide.md", FirstLine: 2, LastLine: 2,
		Topic: "batch-size", FileDigest: sha256.Sum256(text),
	}}
	allowed := true
	read := memory.ProjectBriefReader(func() (memory.BriefSelection, bool) {
		return memory.BriefSelection{Scope: scope, Root: root, Records: []memory.BriefEvidence{approved}}, allowed
	})
	claims, err := read.Build(scope)
	if err != nil {
		panic(err)
	}
	fmt.Println(claims[0].Value)
	allowed = false
	_, err = read.Reopen(scope, claims[0].Citation)
	fmt.Println(err)
	// Output:
	// Batch size: 50
	// project brief or citation unavailable
}

func sources(t *testing.T) (*memory.BriefSelection, memory.BriefReader) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if err = root.WriteFile("guide.md", []byte(guide), 0600); err != nil {
		t.Fatal(err)
	}
	records := selected()[:3]
	md := &records[2]
	md.Value = ""
	md.Source.FirstLine, md.Source.LastLine = 2, 3
	md.Source.FileDigest = sha256.Sum256([]byte(guide))
	sel := &memory.BriefSelection{Scope: kiln, Root: root, Records: records}
	return sel, memory.ProjectBriefReader(func() (memory.BriefSelection, bool) { return *sel, true })
}

func unavailable(t *testing.T, read memory.BriefReader) {
	t.Helper()
	if got, err := read.Build(kiln); err != memory.ErrBriefUnavailable || got != nil {
		t.Fatalf("brief %v, %v", got, err)
	}
}

func TestProjectBriefLifecycle(t *testing.T) {
	sel, read := sources(t)
	md := sel.Records[2]
	sel.Records = sel.Records[:2]
	summaries, err := read.Build(kiln)
	if err != nil || len(summaries) != 2 {
		t.Fatalf("summaries %v, %v", summaries, err)
	}
	sel.Records = append(sel.Records, md)
	got, err := read.Build(kiln)
	if err != nil || len(got) != 3 || !slices.Equal(got[:2], summaries) || got[2].Value != "Batch size: 50\r\nUTF-8: café" || got[2].Citation.Source != md.Source {
		t.Fatalf("brief %v, %v", got, err)
	}
	if sel.Records[2] != md {
		t.Fatal("modified host selection")
	}
	ref := got[2].Citation
	data, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	var saved memory.BriefCitation
	if err = json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.OpenRoot(sel.Root.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	restart := memory.ProjectBriefReader(func() (memory.BriefSelection, bool) {
		return memory.BriefSelection{Scope: kiln, Root: fresh, Records: sel.Records}, true
	})
	if c, err := restart.Reopen(kiln, saved); err != nil || c != got[2] {
		t.Fatalf("reopened %v, %v", c, err)
	}
	for _, text := range []string{guide + " changed", "# Export\nBatch size: 80\nNew note\n"} {
		if err := sel.Root.WriteFile("guide.md", []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		unavailable(t, read)
		denyReopen(t, read, ref)
		sel.Records[2].Source.FileDigest = sha256.Sum256([]byte(text))
		denyReopen(t, read, ref)
		got, err = read.Build(kiln)
		if err != nil || len(got) != 3 {
			t.Fatalf("replacement %v, %v", got, err)
		}
		ref = got[2].Citation
	}
	if got[2].Value != "Batch size: 80\nNew note" {
		t.Fatal(got[2].Value)
	}
	if err := sel.Root.Remove("guide.md"); err != nil {
		t.Fatal(err)
	}
	unavailable(t, read)
	sel.Records = sel.Records[:2]
	denyReopen(t, read, ref)
	if got, err = read.Build(kiln); err != nil || !slices.Equal(got, summaries) {
		t.Fatalf("removed %v, %v", got, err)
	}
}

func TestProjectBriefAccess(t *testing.T) {
	unavailable(t, memory.ProjectBriefReader(nil))
	sel, read := sources(t)
	claims, err := read.Build(kiln)
	if err != nil {
		t.Fatal(err)
	}
	ref := claims[2].Citation
	for name, change := range map[string]func(*memory.BriefSelection){
		"revoked":       func(s *memory.BriefSelection) { s.Records[2].Approved = false },
		"stale":         func(s *memory.BriefSelection) { s.Scope.Revision = "r3" },
		"other project": func(s *memory.BriefSelection) { s.Scope.ProjectID = "different" },
		"new user":      func(s *memory.BriefSelection) { s.Scope.User = "other" },
		"removed":       func(s *memory.BriefSelection) { s.Records = s.Records[:2] },
		"edited": func(s *memory.BriefSelection) {
			if err := s.Root.WriteFile("guide.md", []byte(guide+"!"), 0600); err != nil {
				t.Error(err)
			}
		},
		"denied": func(s *memory.BriefSelection) {},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			mid := memory.ProjectBriefReader(func() (memory.BriefSelection, bool) {
				calls++
				copy := *sel
				copy.Records = slices.Clone(sel.Records)
				if calls == 2 {
					change(&copy)
					return copy, name != "denied"
				}
				return copy, true
			})
			for i := range 2 {
				if err := sel.Root.WriteFile("guide.md", []byte(guide), 0600); err != nil {
					t.Fatal(err)
				}
				calls = 0
				if i == 0 {
					unavailable(t, mid)
				} else {
					denyReopen(t, mid, ref)
				}
				if calls != 2 {
					t.Fatal(calls)
				}
			}
		})
	}
}

func TestProjectBriefScopeAndConflicts(t *testing.T) {
	sel, read := sources(t)
	md := sel.Records[2]
	md.Source.Path = "absent.md"
	other := md
	other.Source.Scope.TenantID = "another"
	md.Approved = false
	pass := sel.Records[1]
	pass.Value, pass.NextStep = "passed", ""
	sel.Records = append(sel.Records, other, md, pass)
	got, err := read.Build(kiln)
	if err != nil || len(got) != 2 || got[0].Citation.Source.Kind != memory.VerifiedChange || got[1].Citation.Source.Kind != memory.MarkdownExcerpt {
		t.Fatalf("conflict %v, %v", got, err)
	}
}

func TestProjectBriefRejected(t *testing.T) {
	for name, edit := range map[string]func(*memory.BriefSelection){
		"no root":         func(s *memory.BriefSelection) { s.Root = nil },
		"no digest":       func(s *memory.BriefSelection) { s.Records[2].Source.FileDigest = [32]byte{} },
		"digest on check": func(s *memory.BriefSelection) { s.Records[1].Source.FileDigest = s.Records[2].Source.FileDigest },
		"wrong kind":      func(s *memory.BriefSelection) { s.Records[2] = selected()[3] },
		"inline text":     func(s *memory.BriefSelection) { s.Records[2].Value = "pretend" },
		"empty topic":     func(s *memory.BriefSelection) { s.Records[2].Source.Topic = "" },
		"too many":        func(s *memory.BriefSelection) { s.Records = make([]memory.BriefEvidence, 257) },
		"special path":    func(s *memory.BriefSelection) { s.Records[2].Source.Path = "guide.md:secret.md" },
		"missing line":    func(s *memory.BriefSelection) { s.Records[2].Source.LastLine = 5 },
		"zero first":      func(s *memory.BriefSelection) { s.Records[2].Source.FirstLine = 0 },
		"reversed":        func(s *memory.BriefSelection) { s.Records[2].Source.LastLine = 1 },
		"dot":             func(s *memory.BriefSelection) { s.Records[2].Source.Path = "./guide.md" },
		"slash":           func(s *memory.BriefSelection) { s.Records[2].Source.Path = "sub/../guide.md" },
		"backslash":       func(s *memory.BriefSelection) { s.Records[2].Source.Path = "sub\\..\\guide.md" },
		"absolute":        func(s *memory.BriefSelection) { s.Records[2].Source.Path = filepath.Join(s.Root.Name(), "guide.md") },
	} {
		t.Run(name, func(t *testing.T) { sel, read := sources(t); edit(sel); unavailable(t, read) })
	}
}

func TestProjectBriefLegacySource(t *testing.T) {
	// Saved by the original inline reader, before file-backed selections.
	const raw = `{"Source":{"Scope":{"User":"owner","TenantID":"team","ProjectID":"kiln","Revision":"r2"},"Kind":3,"Topic":"batch-size","RunID":"","Path":"guide.md","FirstLine":6,"LastLine":6},"Digest":[21,247,113,119,205,234,163,131,122,173,146,4,17,108,23,26,131,74,234,119,96,97,16,73,210,186,195,132,194,56,201,236]}`
	var ref memory.BriefCitation
	if err := json.Unmarshal([]byte(raw), &ref); err != nil {
		t.Fatal(err)
	}
	c, err := reader(selected()).Reopen(kiln, ref)
	if err != nil || c.Value != "50" || c.Citation != ref {
		t.Fatalf("legacy citation %v, %v", c, err)
	}
	data, err := json.Marshal(c.Citation.Source)
	if err != nil || strings.Contains(string(data), "FileDigest") {
		t.Fatalf("changed inline record encoding: %s, %v", data, err)
	}
}

func TestProjectBriefLines(t *testing.T) {
	sel, read := sources(t)
	for _, c := range []struct {
		text        string
		first, last int
		want        string
	}{
		{"a\nb", 2, 2, "b"}, {"a\r\nb\r\n", 1, 2, "a\r\nb"}, {"a\nb\n", 3, 3, ""},
		{"\n\n", 1, 2, ""}, {"a\rb", 1, 1, ""}, {"a\n\xff", 1, 1, ""}, {"a\n\x00", 1, 1, ""},
		{strings.Repeat("x", 4096) + "\n", 1, 1, strings.Repeat("x", 4096)},
		{strings.Repeat("x", 4097), 1, 1, ""},
		{"a\n" + strings.Repeat("x", (256<<10)-2), 1, 1, "a"},
		{"a\n" + strings.Repeat("x", (256<<10)-1), 1, 1, ""},
	} {
		if err := sel.Root.WriteFile("guide.md", []byte(c.text), 0600); err != nil {
			t.Fatal(err)
		}
		src := &sel.Records[2].Source
		src.FileDigest = sha256.Sum256([]byte(c.text))
		src.FirstLine, src.LastLine = c.first, c.last
		if c.want == "" {
			unavailable(t, read)
			continue
		}
		got, err := read.Build(kiln)
		if err != nil || len(got) != 3 || got[2].Value != c.want {
			t.Fatalf("size %d: %v, %v", len(c.text), got, err)
		}
	}
}

func TestProjectBriefOutside(t *testing.T) {
	sel, read := sources(t)
	outer := t.TempDir()
	if err := os.WriteFile(filepath.Join(outer, "guide.md"), []byte(guide), 0600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(outer, "project")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(child)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sel.Root = root
	if data, err := os.ReadFile(filepath.Join(child, "..", "guide.md")); err != nil || string(data) != guide {
		t.Fatalf("traversal fixture: %q, %v", data, err)
	}
	sel.Records[2].Source.Path = "../guide.md"
	unavailable(t, read)
	if err := sel.Root.Mkdir("folder.md", 0700); err != nil {
		t.Fatal(err)
	}
	sel.Records[2].Source.Path = "folder.md"
	unavailable(t, read)
	for name, target := range map[string]string{"link.md": filepath.Join(outer, "guide.md"), "sub": outer} {
		t.Run(name, func(t *testing.T) {
			if err := os.Symlink(target, filepath.Join(sel.Root.Name(), name)); err != nil {
				const privilegeNotHeld = syscall.Errno(1314)
				if runtime.GOOS == "windows" && errors.Is(err, privilegeNotHeld) {
					t.Skip("Windows cannot create links without symlink privileges")
				}
				t.Fatal(err)
			}
			if name == "sub" {
				name += "/guide.md"
			}
			sel.Records[2].Source.Path = name
			unavailable(t, read)
		})
	}
}
