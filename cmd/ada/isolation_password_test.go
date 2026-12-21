package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestIsolationPasswordCommand(t *testing.T) {
	var kept, forgotten []string
	oldStore, oldForget := storePassword, forgetPassword
	storePassword = func(account, password string) error {
		kept = append(kept, account+"="+password)
		return nil
	}
	forgetPassword = func(account string) error {
		forgotten = append(forgotten, account)
		return nil
	}
	t.Cleanup(func() { storePassword, forgetPassword = oldStore, oldForget })
	var out, diagnostics bytes.Buffer
	// The password is one line of standard input, with or without a Windows line end.
	for _, typed := range []string{"s3cret word\r\n", "s3cret word\n", "s3cret word"} {
		kept = nil
		if err := run(t.Context(), []string{"isolation", "password", "ada-work"}, strings.NewReader(typed+"ignored\n"), &out, &diagnostics); err != nil {
			t.Fatal(err)
		}
		want := "ada-work=s3cret word"
		if typed == "s3cret word" {
			// With no line end the next words are the same line.
			want += "ignored"
		}
		if len(kept) != 1 || kept[0] != want {
			t.Fatalf("typed %q, kept %q", typed, kept)
		}
	}
	if strings.Contains(out.String()+diagnostics.String(), "s3cret") {
		t.Fatalf("the password was printed: %q %q", out.String(), diagnostics.String())
	}
	if err := run(t.Context(), []string{"isolation", "forget", "ada-work"}, strings.NewReader(""), &out, &diagnostics); err != nil || len(forgotten) != 1 || forgotten[0] != "ada-work" {
		t.Fatalf("forget: %q, %v", forgotten, err)
	}
	kept = nil
	if err := run(t.Context(), []string{"isolation", "password", "ada-work"}, strings.NewReader(""), &out, &diagnostics); err == nil || len(kept) != 0 {
		t.Fatalf("kept %q from an empty standard input: %v", kept, err)
	}
	for _, args := range [][]string{{"isolation"}, {"isolation", "password"}, {"isolation", "show", "ada-work"}, {"isolation", "password", "ada-work", "s3cret"}} {
		if err := run(t.Context(), args, strings.NewReader("x\n"), &out, &diagnostics); err == nil || !strings.Contains(err.Error(), "usage: ada isolation") || len(kept) != 0 {
			t.Fatalf("%q: %v, kept %q", args, err, kept)
		}
	}
	storePassword = func(string, string) error { return errors.New("the store refused") }
	if err := run(t.Context(), []string{"isolation", "password", "ada-work"}, strings.NewReader("s3cret\n"), &out, &diagnostics); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("a refused store: %v", err)
	}
}
