package memory

import (
	"path/filepath"
	"syscall"
	"testing"
)

// Hold the previous checkpoint open without FILE_SHARE_DELETE so Windows
// rejects the actual publication rename after Sync writes the temporary file.
func TestRecallPublicationRetry(t *testing.T) {
	f := fixtureRecall(t)
	ctx := t.Context()
	f.add("ada", "objective", "first", adaGoal)
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := f.Search(ctx, "AX-17")
	if err != nil || len(before.Hits) != 1 {
		t.Fatal(before, err)
	}
	path, err := syscall.UTF16PtrFromString(filepath.Join(f.dir, f.name()))
	if err != nil {
		t.Fatal(err)
	}
	f.add("hrn", "objective", "second", `{"prompt":"New evidence"}`)
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	failure := f.Sync(ctx)
	if err := syscall.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	if failure == nil {
		t.Fatal("renamed locked checkpoint")
	}
	if got, err := f.Search(ctx, "evidence"); err != ErrBriefUnavailable || len(got.Hits) != 0 {
		t.Fatal("failed publication exposed the expanded selection", got, err)
	}
	f.grant.Records = f.grant.Records[:1]
	f.allow()
	if _, err := f.Open(ctx, before.Hits[0].Ref); err != nil {
		t.Fatal("prior citation lost", err)
	}
	f.grant.Records = f.grant.Records[:2]
	f.allow()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(ctx, "evidence")
	if err != nil || len(got.Hits) != 1 || got.Hits[0].Session != "s" || got.Hits[0].Topic != "second" {
		t.Fatal(got, err)
	}
}
