package schedule

import (
	"strings"
	"testing"
)

func TestJobHosts(t *testing.T) {
	r, now := fixture(t)
	script := func(hosts ...string) Job {
		return Job{Kind: "script", Spec: "every 1m", Argv: []string{"true"}, Hosts: hosts}
	}
	j, err := r.Store.Add(script("api.example.com", "*.example.net"), *now)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := r.Store.List()
	if err != nil || len(jobs) != 1 || strings.Join(jobs[0].Hosts, " ") != "api.example.com *.example.net" || jobs[0].ID != j.ID {
		t.Fatalf("kept %+v, %v", jobs, err)
	}
	many := make([]string, hostLimit+1)
	for i := range many {
		many[i] = "example.com"
	}
	for want, job := range map[string]Job{
		"not a host name":     script("bad host"),
		"at least two labels": script("*.com"),
		"is an address":       script("192.0.2.1"),
		"at most 32 hosts":    script(many...),
		"no argv or hosts":    {Kind: "prompt", Spec: "every 1m", Prompt: "hello", Hosts: []string{"example.com"}},
	} {
		if _, err := r.Store.Add(job, *now); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
}
