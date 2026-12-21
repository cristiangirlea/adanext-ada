package desktop

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cristiangirlea/adanext-ada/memory"
)

const (
	linkFile       = "desktop.json"
	instanceHeader = "X-Ada-Desktop"
	sessionLife    = 12 * time.Hour
	maxSessions    = 32
	maxRequestBody = 4096
	maxActionBody  = 64 << 10
	writeTimeout   = 30 * time.Second
)

//go:embed web
var web embed.FS

// Server shows the owner's data to a signed-in browser. Its methods are safe for concurrent use.
type Server struct {
	settings Settings
	data     Data
	status   func(string)
	dir      *os.Root

	mu       sync.Mutex
	base     string // http://host:port, what the sign-in link opens
	port     string
	instance string // new at each start, so a link left by a crash never points at another Ada
	code     string // signs in one browser, then changes
	closed   bool
	sessions map[[sha256.Size]byte]time.Time
	faults   map[string]string // the last error each page met
}

type link struct {
	URL      string `json:"url"`
	Code     string `json:"code"`
	Instance string `json:"instance"`
}

func New(settings Settings, dataDir string, data Data, status func(string)) (*Server, error) {
	if settings.Listen == "" {
		settings.Listen = DefaultListen
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open data directory: %w", err)
	}
	return &Server{settings: settings, data: data, status: status, dir: dir, instance: rand.Text(), sessions: map[[sha256.Size]byte]time.Time{}, faults: map[string]string{}}, nil
}

// Start listens and serves until stop is called; a listen error is returned, never retried on another address.
func (s *Server) Start() (stop func(), err error) {
	listener, err := net.Listen("tcp", s.settings.Listen)
	if err != nil {
		s.dir.Close()
		return nil, fmt.Errorf("desktop: %w", err)
	}
	addr := netip.MustParseAddrPort(listener.Addr().String())
	host := addr.Addr().Unmap()
	if host.IsUnspecified() {
		host = netip.MustParseAddr("127.0.0.1")
	}
	s.port = fmt.Sprint(addr.Port())
	s.base = "http://" + netip.AddrPortFrom(host, addr.Port()).String()
	if err := s.newCode(); err != nil {
		listener.Close()
		s.dir.Close()
		return nil, err
	}
	server := &http.Server{
		Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: writeTimeout, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			s.status(fmt.Sprintf("desktop stopped: %v", err))
		}
	}()
	s.status(readyLine(addr))
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			server.Close()
		}
		<-done
		// A sign-in that outlasts the shutdown must not write the link again.
		s.mu.Lock()
		defer s.mu.Unlock()
		s.closed = true
		s.dir.Remove(linkFile)
		s.dir.Close()
	}, nil
}

func readyLine(addr netip.AddrPort) string {
	open := ""
	if !addr.Addr().Unmap().IsLoopback() {
		open = ", open to the network"
	}
	return "desktop ready on http://" + addr.String() + open + ". Sign in with: ada desktop"
}

// newCode replaces the sign-in code; the saved one is what `ada desktop` prints. Callers own s.mu or run before serving.
func (s *Server) newCode() error {
	if s.closed {
		return errors.New("the desktop is stopping")
	}
	code := rand.Text()
	if err := memory.WriteJSON(s.dir, linkFile, link{URL: s.base, Code: code, Instance: s.instance}); err != nil {
		return fmt.Errorf("save desktop sign-in link: %w", err)
	}
	s.code = code
	return nil
}

// report logs a fault once until it changes or clears, since an open page asks again every moment.
func (s *Server) report(path string, err error) {
	fault := ""
	if err != nil {
		fault = err.Error()
	}
	s.mu.Lock()
	news := s.faults[path] != fault
	s.faults[path] = fault
	s.mu.Unlock()
	if news && err != nil {
		s.status(fmt.Sprintf("desktop %s: %s", path, fault))
	}
}

func (s *Server) handler() http.Handler {
	api := http.NewServeMux()
	read := func(path string, load func(*http.Request) (any, error)) {
		api.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			value, err := load(r)
			s.report(path, err)
			if err != nil {
				fail(w, http.StatusInternalServerError, "Ada could not read this. The error is in Ada's log.")
				return
			}
			reply(w, value)
		})
	}
	for path, load := range s.data.reads() {
		read(path, func(*http.Request) (any, error) { return load() })
	}
	read("talk", func(r *http.Request) (any, error) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64) // anything else asks for everything
		return s.data.talk(since)
	})
	for path, change := range s.data.actions() {
		api.HandleFunc("POST /api/"+path, s.act(path, change))
	}
	api.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"owner": s.data.Owner}) })
	api.HandleFunc("POST /api/sign-out", s.signOut)

	files, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // the embedded folder is fixed at build time
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("POST /api/sign-in", s.signIn)
	mux.Handle("/api/", s.signedIn(api))
	return s.guard(mux)
}

// guard refuses requests another web site could make the owner's browser send.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set(instanceHeader, s.instance)
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !s.knownHost(r.Host) {
			fail(w, http.StatusForbidden, "unknown host")
			return
		}
		origin := r.Header.Get("Origin")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		if origin != "" && origin != "http://"+r.Host || origin == "" && !safe {
			fail(w, http.StatusForbidden, "unknown origin")
			return
		}
		// Browsers leave Origin out of some cross-site reads, but name the site here.
		if site := r.Header.Get("Sec-Fetch-Site"); strings.HasPrefix(r.URL.Path, "/api/") && site != "" && site != "same-origin" && site != "none" {
			fail(w, http.StatusForbidden, "unknown site")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// knownHost accepts only addresses and localhost: a web site can point its own name at this computer, not an address.
func (s *Server) knownHost(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil { // browsers leave out port 80
		host, port = strings.Trim(hostport, "[]"), "80"
	}
	if port != s.port {
		return false
	}
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && (addr.Unmap().IsLoopback() || s.settings.AllowNetwork)
}

// session finds the caller's token. It is never a cookie: browsers send those to every port of a host.
func session(r *http.Request) [sha256.Size]byte {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return sha256.Sum256([]byte(token))
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "expected a sign-in code")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(in.Code), []byte(s.code)) != 1 {
		fail(w, http.StatusUnauthorized, "This sign-in link was already used or has expired. Run: ada desktop")
		return
	}
	// The used code must be replaced before it grants anything, or the same link would sign in again.
	if err := s.newCode(); err != nil {
		s.status(fmt.Sprintf("desktop sign-in: %v", err))
		fail(w, http.StatusInternalServerError, "Ada could not finish the sign-in. The error is in Ada's log.")
		return
	}
	delete(s.sessions, session(r)) // signing in again must not leave the earlier session behind
	now := time.Now()
	var oldest [sha256.Size]byte
	for key, expires := range s.sessions {
		if !now.Before(expires) {
			delete(s.sessions, key)
		} else if first, ok := s.sessions[oldest]; !ok || expires.Before(first) {
			oldest = key
		}
	}
	if len(s.sessions) >= maxSessions {
		delete(s.sessions, oldest)
	}
	token := rand.Text()
	s.sessions[sha256.Sum256([]byte(token))] = now.Add(sessionLife)
	reply(w, map[string]string{"token": token})
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	delete(s.sessions, session(r))
	s.mu.Unlock()
	reply(w, map[string]bool{"signed_out": true})
}

func (s *Server) signedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		expires, ok := s.sessions[session(r)]
		s.mu.Unlock()
		if !ok || !time.Now().Before(expires) {
			fail(w, http.StatusUnauthorized, "Not signed in. Run: ada desktop")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// Link returns the address that signs one browser in to the server running on dataDir.
func Link(ctx context.Context, dataDir string) (string, error) {
	notServing := errors.New("the desktop is not being served: set desktop.enabled and run ada serve")
	root, err := os.OpenRoot(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return "", notServing
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	data, err := root.ReadFile(linkFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", notServing
	}
	if err != nil {
		return "", fmt.Errorf("read desktop sign-in link: %w", err)
	}
	var saved link
	if err := json.Unmarshal(data, &saved); err != nil || saved.Code == "" || saved.Instance == "" {
		return "", fmt.Errorf("invalid %s: restart ada serve", linkFile)
	}
	base, err := url.Parse(saved.URL)
	if err != nil || base.Scheme != "http" || base.Host == "" {
		return "", fmt.Errorf("invalid %s: restart ada serve", linkFile)
	}
	// A file left by a crash can name a port another program uses now.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, saved.URL+"/api/session", nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return "", notServing
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxRequestBody))
	resp.Body.Close()
	if resp.Header.Get(instanceHeader) != saved.Instance {
		return "", notServing
	}
	// A fragment stays in the browser: it is never sent to a server or written to its log.
	return saved.URL + "/#" + saved.Code, nil
}
