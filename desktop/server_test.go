package desktop

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/channel"
	"github.com/cristiangirlea/adanext-ada/learn"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

type fixture struct {
	t       *testing.T
	dir     string
	store   *memory.Store
	service *channel.Service
	server  *Server
	client  *browser
	mu      sync.Mutex
	log     []string
}

func start(t *testing.T, settings Settings) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	var err error
	if f.store, err = memory.NewStore(f.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.store.Close() })
	unlock, err := f.store.LockSessions()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	f.service = &channel.Service{Store: f.store, Owner: "owner"}
	desk, err := f.service.NewDesk()
	if err != nil {
		t.Fatal(err)
	}
	data := Data{Owner: "owner", DataDir: f.dir, Memory: f.store, Learn: learn.Store{Memory: f.store}, Desk: desk}
	f.server, err = New(settings, f.dir, data, func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.log = append(f.log, line)
	})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := f.server.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	f.client = f.browser()
	return f
}

// browser stands for one browser: it keeps the token the page would keep.
type browser struct {
	http.Client
	token string
}

func (f *fixture) browser() *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return &browser{Client: http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}}
}

func (f *fixture) request(client *browser, method, path string, body any, change func(*http.Request)) (int, string) {
	f.t.Helper()
	var in io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		in = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(f.t.Context(), method, f.server.base+path, in)
	if err != nil {
		f.t.Fatal(err)
	}
	if client.token != "" {
		req.Header.Set("Authorization", "Bearer "+client.token)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", f.server.base)
	}
	if change != nil {
		change(req)
	}
	resp, err := client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

func (f *fixture) code() string {
	f.t.Helper()
	address, err := Link(f.t.Context(), f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	_, code, _ := strings.Cut(address, "#")
	return code
}

func (f *fixture) signIn(client *browser) {
	f.t.Helper()
	status, body := f.request(client, "POST", "/api/sign-in", map[string]string{"code": f.code()}, nil)
	var reply struct{ Token string }
	if err := json.Unmarshal([]byte(body), &reply); status != 200 || err != nil || reply.Token == "" {
		f.t.Fatal("sign-in failed", status, err)
	}
	client.token = reply.Token
}

func (f *fixture) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, "\n")
}

func (f *fixture) get(path string, into any) {
	f.t.Helper()
	status, body := f.request(f.client, "GET", path, nil, nil)
	if status != 200 {
		f.t.Fatal(path, status, body, f.logged())
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		f.t.Fatal(path, err, body)
	}
}

var loopback = Settings{Enabled: true, Listen: "127.0.0.1:0"}

func TestSettingsRefuseNetworkUnlessAllowed(t *testing.T) {
	for _, tc := range []struct {
		settings Settings
		want     string
	}{
		{Settings{}, ""},
		{Settings{Listen: "127.0.0.1:8095"}, ""},
		{Settings{Listen: "[::1]:8095"}, ""},
		{Settings{Listen: "[::ffff:127.0.0.1]:8095"}, ""},
		{Settings{Listen: "0.0.0.0:8095"}, "allow_network"},
		{Settings{Listen: "[::]:8095"}, "allow_network"},
		{Settings{Listen: "192.0.2.1:8095"}, "allow_network"},
		{Settings{Listen: "0.0.0.0:8095", AllowNetwork: true}, ""},
		{Settings{Listen: "localhost:8095"}, "IP address"},
		{Settings{Listen: ":8095"}, "IP address"},
		{Settings{Listen: "127.0.0.1"}, "IP address"},
	} {
		err := tc.settings.Validate()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: %v, want %q", tc.settings, err, tc.want)
		}
	}
}

func TestEveryReadNeedsASignIn(t *testing.T) {
	f := start(t, loopback)
	paths := []string{"session", "unknown"}
	for path := range f.server.data.reads() {
		paths = append(paths, path)
	}
	for _, path := range paths {
		if status, body := f.request(f.client, "GET", "/api/"+path, nil, nil); status != 401 {
			t.Errorf("%s without a sign-in = %d %s", path, status, body)
		}
	}
	// The page itself holds no data.
	if status, body := f.request(f.client, "GET", "/", nil, nil); status != 200 || !strings.Contains(body, "app.js") {
		t.Fatal(status, body)
	}
	f.signIn(f.client)
	for path := range f.server.data.reads() {
		if status, body := f.request(f.client, "GET", "/api/"+path, nil, nil); status != 200 {
			t.Errorf("%s signed in = %d %s", path, status, body)
		}
	}
	if status, _ := f.request(f.browser(), "GET", "/api/facts", nil, nil); status != 401 {
		t.Fatal("another browser was signed in too", status)
	}
	if status, body := f.request(f.client, "POST", "/api/sign-out", map[string]string{}, nil); status != 200 {
		t.Fatal(status, body)
	}
	if status, _ := f.request(f.client, "GET", "/api/facts", nil, nil); status != 401 {
		t.Fatal("signed out browser still reads", status)
	}
}

func TestSignInLinkWorksOnceAndSessionsExpire(t *testing.T) {
	f := start(t, loopback)
	address, err := Link(t.Context(), f.dir)
	if err != nil {
		t.Fatal(err)
	}
	_, code, _ := strings.Cut(address, "#")
	for _, wrong := range []string{"", "wrong", code + "x"} {
		if status, _ := f.request(f.client, "POST", "/api/sign-in", map[string]string{"code": wrong}, nil); status != 401 {
			t.Fatalf("code %q = %d", wrong, status)
		}
	}
	body := map[string]string{"code": code}
	if status, text := f.request(f.client, "POST", "/api/sign-in", body, nil); status != 200 {
		t.Fatal(status, text)
	}
	if status, _ := f.request(f.browser(), "POST", "/api/sign-in", body, nil); status != 401 {
		t.Fatal("the link signed in twice", status)
	}
	if next, err := Link(t.Context(), f.dir); err != nil || next == address {
		t.Fatal("no new link after a sign-in", next, err)
	}
	f.server.mu.Lock()
	for key := range f.server.sessions {
		f.server.sessions[key] = time.Now().Add(-time.Second)
	}
	f.server.mu.Unlock()
	if status, _ := f.request(f.client, "GET", "/api/facts", nil, nil); status != 401 {
		t.Fatal("expired session still reads", status)
	}
	for range maxSessions + 3 {
		f.signIn(f.browser())
	}
	f.signIn(f.client)
	f.server.mu.Lock()
	count := len(f.server.sessions)
	f.server.mu.Unlock()
	if count != maxSessions {
		t.Fatalf("%d sessions kept, want %d", count, maxSessions)
	}
	if status, _ := f.request(f.client, "GET", "/api/facts", nil, nil); status != 200 {
		t.Fatal("the newest sign-in was dropped", status)
	}
}

// Any web site can make the owner's browser send requests to loopback.
func TestForeignSitesAreRefused(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	port := f.server.port
	for _, tc := range []struct {
		name, method string
		change       func(*http.Request)
		want         int
	}{
		{"localhost", "GET", func(r *http.Request) { r.Host = "localhost:" + port }, 200},
		{"rebound name", "GET", func(r *http.Request) { r.Host = "evil.example:" + port }, 403},
		{"name starting like loopback", "GET", func(r *http.Request) { r.Host = "127.0.0.1.evil.example:" + port }, 403},
		{"network address", "GET", func(r *http.Request) { r.Host = "192.0.2.1:" + port }, 403},
		{"other port", "GET", func(r *http.Request) { r.Host = "127.0.0.1:1" }, 403},
		{"no port", "GET", func(r *http.Request) { r.Host = "127.0.0.1" }, 403},
		{"foreign origin", "GET", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, 403},
		{"other local port as origin", "POST", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") }, 403},
		{"null origin", "POST", func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
		{"post without origin", "POST", func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{"read from this page", "GET", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") }, 200},
		{"read from another local port", "GET", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, 403},
		{"read from another site", "GET", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/api/facts"
			if tc.method == "POST" {
				path = "/api/sign-out"
			}
			// The request is signed in: the refusal must not depend on the token being absent.
			status, body := f.request(f.client, tc.method, path, nil, tc.change)
			if status != tc.want {
				t.Fatalf("= %d %s, want %d", status, body, tc.want)
			}
		})
	}
}

// Browsers send cookies to every port of a host, so a sign-in must not rest on one.
func TestOtherLocalServersCannotReplayTheSignIn(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	var seen http.Header
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = r.Header.Clone() }))
	defer other.Close()
	resp, err := f.client.Get(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	status, _ := f.request(f.browser(), "GET", "/api/facts", nil, func(r *http.Request) { r.Header = seen })
	if seen == nil || status != 401 {
		t.Fatal("another local server read Ada's records", status)
	}
}

func TestSigningInAgainEndsTheEarlierSession(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	first := &browser{Client: f.client.Client, token: f.client.token}
	f.signIn(f.client)
	if status, _ := f.request(first, "GET", "/api/facts", nil, nil); status != 401 {
		t.Fatal("the earlier session still reads", status)
	}
	if status, _ := f.request(f.client, "GET", "/api/facts", nil, nil); status != 200 {
		t.Fatal("the new session does not read", status)
	}
}

func TestPageHeadersAndLog(t *testing.T) {
	f := start(t, loopback)
	code := f.code()
	f.signIn(f.client)
	resp, err := f.client.Get(f.server.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for name, want := range map[string]string{"Content-Security-Policy": "default-src 'none'", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
		if !strings.Contains(resp.Header.Get(name), want) {
			t.Errorf("%s = %q", name, resp.Header.Get(name))
		}
	}
	if log := f.logged(); strings.Contains(log, code) || strings.Contains(log, f.client.token) {
		t.Error("a sign-in secret reached the log")
	}
}

func TestLogSaysWhenThePagesAreOpenToTheNetwork(t *testing.T) {
	if log := start(t, loopback).logged(); !strings.Contains(log, "http://127.0.0.1:") || strings.Contains(log, "network") {
		t.Error(log)
	}
	// Only the line is checked: really listening on every address can raise a firewall prompt.
	for _, addr := range []string{"0.0.0.0:8095", "[::]:8095", "192.0.2.1:8095"} {
		if line := readyLine(netip.MustParseAddrPort(addr)); !strings.Contains(line, "http://"+addr+", open to the network") {
			t.Error(line)
		}
	}
}

func TestLinkNeedsThisServer(t *testing.T) {
	if _, err := Link(t.Context(), filepath.Join(t.TempDir(), "missing")); err == nil || !strings.Contains(err.Error(), "ada serve") {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Another program took the port after a crash left the file behind.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	other := &http.Server{Handler: http.NotFoundHandler()}
	go other.Serve(listener)
	defer other.Close()
	another := start(t, loopback) // an Ada for another data directory
	for _, base := range []string{"http://" + listener.Addr().String(), another.server.base} {
		saved := `{"url":"` + base + `","code":"left-behind","instance":"gone"}`
		if err := os.WriteFile(filepath.Join(dir, linkFile), []byte(saved), 0600); err != nil {
			t.Fatal(err)
		}
		if address, err := Link(t.Context(), dir); err == nil || address != "" {
			t.Fatal("gave a link to another server", address)
		}
	}
}

func TestStopRemovesTheLinkAndStartReportsATakenPort(t *testing.T) {
	dir := t.TempDir()
	first, err := New(loopback, dir, Data{}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := first.Start()
	if err != nil {
		t.Fatal(err)
	}
	taken := strings.TrimPrefix(first.base, "http://")
	second, err := New(Settings{Listen: taken}, t.TempDir(), Data{}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Start(); err == nil {
		t.Error("two servers on one port")
	}
	stop()
	first.mu.Lock()
	err = first.newCode() // a sign-in that outlasted the shutdown
	first.mu.Unlock()
	if err == nil {
		t.Error("a stopped desktop wrote a new link")
	}
	if _, err := os.Stat(filepath.Join(dir, linkFile)); !os.IsNotExist(err) {
		t.Fatal("link left behind", err)
	}
}

func TestPagesShowTheOwnersRecords(t *testing.T) {
	f := start(t, loopback)
	hidden := "evil\u202etxt"
	if err := f.store.Link("cli", "owner", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Link("echo", "alice", "owner"); err != nil {
		t.Fatal(err)
	}
	code, err := f.store.OfferPairing(memory.Pairing{Channel: "echo", Chat: "room", Sender: "bob", Name: hidden})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddFact("owner", "likes tea", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddFact("someone-else", "likes coffee", "test"); err != nil {
		t.Fatal(err)
	}
	jobs := schedule.Store{Memory: f.store}
	if _, err := jobs.Add(schedule.Job{Name: "backup", Spec: "every 1h", Kind: "script", Argv: []string{"copy files", "to"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	session, err := f.store.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, id := range []string{"older", "newer"} {
		at := now.Add(time.Duration(i) * time.Minute)
		request := approval.Request{ID: id, User: "owner", Session: session.ID, Tool: "write_note", Effect: "write", Summary: "note\x1b[2J", Created: at, Expires: at.Add(time.Minute)}
		if err := approval.Log(f.dir).Record(request, approval.Decision{Approved: i == 1, By: "cli", At: at, Reason: "approved"}); err != nil {
			t.Fatal(err)
		}
	}
	f.signIn(f.client)

	status, raw := f.request(f.client, "GET", "/api/pairings", nil, nil)
	if status != 200 || strings.Contains(raw, code) {
		t.Fatal("pairings failed or show the code", status)
	}
	var pairings pairingsView
	f.get("/api/pairings", &pairings)
	if len(pairings.Paired) != 1 || pairings.Paired[0].Sender != "alice" || len(pairings.Waiting) != 1 || pairings.Waiting[0].Name != `evil\u202etxt` {
		t.Fatalf("pairings = %+v", pairings)
	}
	var facts []factView
	f.get("/api/facts", &facts)
	if len(facts) != 1 || facts[0].Text != "likes tea" {
		t.Fatalf("facts = %+v", facts)
	}
	var schedules jobsView
	f.get("/api/jobs", &schedules)
	if len(schedules.Jobs) != 1 || schedules.Jobs[0].Runs != `"copy files" "to"` || schedules.Jobs[0].Target != "local only" || schedules.Runs == nil {
		t.Fatalf("jobs = %+v", schedules)
	}
	var approvals []approvalView
	f.get("/api/approvals", &approvals)
	if len(approvals) != 2 || approvals[0].ID != "newer" || !approvals[0].Approved || approvals[1].Approved || approvals[0].Summary != `note\x1b[2J` {
		t.Fatalf("approvals = %+v", approvals)
	}
}

func TestReadErrorStaysInTheLog(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	if err := os.WriteFile(filepath.Join(f.dir, "identities.json"), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	status, body := f.request(f.client, "GET", "/api/pairings", nil, nil)
	if status != 500 || strings.Contains(body, "identities.json") {
		t.Fatal(status, body)
	}
	if log := f.logged(); !strings.Contains(log, "identities.json") {
		t.Fatal("error missing from the log", log)
	}
}

func TestKnownHostOnPort80(t *testing.T) {
	s := &Server{port: "80"}
	for host, want := range map[string]bool{
		"127.0.0.1": true, "localhost": true, "[::1]": true, "127.0.0.1:80": true,
		"evil.example": false, "192.0.2.1": false, "": false,
	} {
		if got := s.knownHost(host); got != want {
			t.Errorf("knownHost(%q) = %v, want %v", host, got, want)
		}
	}
	open := &Server{port: "8095", settings: Settings{AllowNetwork: true}}
	if !open.knownHost("192.0.2.1:8095") || open.knownHost("evil.example:8095") {
		t.Error("allow_network must accept addresses and still refuse names")
	}
}
