package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecallRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private data")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	config := put("settings.json", fmt.Sprintf(`{"chat_provider":"offline","providers":[{"name":"offline","kind":"openai","base_url":"http://127.0.0.1"}],"owner":"a","data_dir":%q,"knowledge":{"tenant_id":"org","project_id":"repo","revision":"rev","backend":"offline","model":"offline"}}`, dir))
	call := func(ok bool, args ...string) string {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"recall", "-config", config}, args...), strings.NewReader(""), &out, &out)
		if (err == nil) != ok || (!ok && out.Len() != 0) {
			t.Fatalf("%v: %v %q", args, err, out.String())
		}
		return out.String()
	}
	call(false, "sync")
	src := `{"type":"user","message":{"role":"user","content":"Use quartz because it survives restarts"}}`
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
	put("recall-"+digest+".json", src)
	manifest := put("recall.json", fmt.Sprintf(`{"version":1,"user":"a","tenant":"org","project":"repo","bridge":false,"records":[{"agent":"claude","session":"s","turn":"u","sequence":1,"time":"2026-01-02T03:04:05Z","revision":"rev","kind":"decision","topic":"storage","digest":"%s"}]}`, digest))
	call(true, "sync")
	call(true, "sync")
	var result struct{ Hits []struct{ Ref, Text string } }
	raw := call(true, "search", "quartz")
	if json.Unmarshal([]byte(raw), &result) != nil || len(result.Hits) != 1 || result.Hits[0].Ref == "" || !strings.Contains(result.Hits[0].Text, "survives") {
		t.Fatal(raw)
	}
	ref := result.Hits[0].Ref
	if !strings.Contains(call(true, "open", ref), "survives") {
		t.Fatal("missing original")
	}
	testLiveMCP(t, dir, ref, func() {
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
	})
	call(false, "open", ref)
	call(false, "search", "quartz")
}
