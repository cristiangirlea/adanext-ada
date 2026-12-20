package tool

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ErrMCPUnavailable identifies transient transport failures. Authorization,
// invalid metadata and tool contract failures must still stop startup.
var ErrMCPUnavailable = errors.New("MCP server unavailable")

// MCPConnectionError classifies network errors without returning the URL or body.
func MCPConnectionError(err error) error {
	var op *net.OpError
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &op) && op.Op == "dial") {
		return ErrMCPUnavailable
	}
	return errors.New("connection failed")
}

func MCPStatusError(status int) error {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("%w: HTTP %d", ErrMCPUnavailable, status)
	}
	return fmt.Errorf("HTTP %d", status)
}

var platformEndpoint = regexp.MustCompile("^https://mcp[.]([a-z0-9][a-z0-9.-]+[a-z0-9])/mcp(?:/[a-z][a-z0-9-]{0,62})?$")

// PlatformIssuer returns the identity host and realm for a configured MCP endpoint.
func PlatformIssuer(endpoint string) (string, error) {
	match := platformEndpoint.FindStringSubmatch(endpoint)
	if match == nil {
		return "", errors.New("expected a platform URL like https://mcp.example.invalid/mcp")
	}
	return "https://auth." + match[1] + "/realms/mcp", nil
}

func (cfg MCPConfig) validateHTTP() error {
	if cfg.Name == "" || cfg.Command != "" || len(cfg.Args) != 0 || len(cfg.Env) != 0 {
		return errors.New("HTTP MCP requires a name and URL without process settings")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(cfg.URL, "#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return errors.New("MCP requires HTTPS or loopback HTTP without user information, query or fragment")
	}
	if cfg.HTTPClient == nil {
		if _, err := PlatformIssuer(cfg.URL); err != nil {
			return err
		}
	}
	if len(cfg.Tools) == 0 {
		return errors.New("HTTP MCP requires an explicit tools list")
	}
	seen := map[string]bool{}
	for _, name := range cfg.Tools {
		if strings.TrimSpace(name) == "" || seen[name] {
			return errors.New("HTTP MCP tool names must be nonempty and unique")
		}
		seen[name] = true
	}
	return nil
}

// The registry serializes exchanges. Closing also cancels a call that is
// waiting on a response stream. A failed operation is never replayed.
type mcpHTTP struct {
	client   *http.Client
	endpoint string
	lifetime context.Context
	cancel   context.CancelFunc
	nextID   uint64
	mu       sync.Mutex
	session  string
	closed   bool
}

func newMCPHTTP(cfg MCPConfig) *mcpHTTP {
	ctx, cancel := context.WithCancel(context.Background())
	c := *cfg.HTTPClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &mcpHTTP{client: &c, endpoint: cfg.URL, lifetime: ctx, cancel: cancel}
}

func (h *mcpHTTP) close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	id := h.session
	h.session = ""
	h.mu.Unlock()
	h.cancel()
	if id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, h.endpoint, nil)
	if err != nil {
		return errors.New("invalid MCP endpoint")
	}
	req.Header.Set("Mcp-Session-Id", id)
	req.Header.Set("MCP-Protocol-Version", mcpVersion)
	res, e := h.client.Do(req)
	if e != nil {
		return errors.New("MCP session close failed")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 && res.StatusCode != http.StatusMethodNotAllowed && res.StatusCode != http.StatusNotFound {
		return fmt.Errorf("MCP session close: HTTP %d", res.StatusCode)
	}
	return nil
}

func (h *mcpHTTP) rpc(ctx context.Context, method string, params, result any) error {
	h.mu.Lock()
	id, closed := h.session, h.closed
	h.mu.Unlock()
	if closed {
		return errors.New("MCP connection closed")
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.lifetime, cancel)
	defer stop()
	defer cancel()
	msg := mcpRequest{Version: "2.0", Method: method, Params: params}
	if result != nil {
		h.nextID++
		msg.ID = h.nextID
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return errors.New("cannot encode MCP request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.endpoint, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid MCP endpoint")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", mcpVersion)
	}
	if id != "" {
		req.Header.Set("Mcp-Session-Id", id)
	}
	res, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("MCP %s: %w", method, MCPConnectionError(err))
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		return errors.New("MCP sign-in required, sign in again")
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("MCP %s: %w", method, MCPStatusError(res.StatusCode))
	}
	if method == "initialize" {
		sid := res.Header.Get("Mcp-Session-Id")
		if len(sid) > 8192 || strings.IndexFunc(sid, func(r rune) bool { return r < 33 || r > 126 }) != -1 {
			return errors.New("invalid MCP session id")
		}
		h.mu.Lock()
		h.session = sid
		h.mu.Unlock()
	}
	if result == nil {
		if res.StatusCode != http.StatusAccepted {
			return errors.New("invalid MCP notification acknowledgement")
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 1))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return MCPConnectionError(err)
		}
		if len(body) != 0 {
			return errors.New("invalid MCP notification acknowledgement")
		}
		return nil
	}
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return errors.New("invalid MCP media type")
	}
	raw, err := readMCPResponse(res.Body, typ)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	var reply mcpReply
	if json.Unmarshal(raw, &reply) != nil || reply.Version != "2.0" || reply.Method != nil || !bytes.Equal(reply.ID, []byte(fmt.Sprint(msg.ID))) {
		return errors.New("invalid MCP HTTP reply or id")
	}
	if reply.Error != nil {
		return fmt.Errorf("MCP %s: JSON-RPC error %d", method, reply.Error.Code)
	}
	if len(reply.Result) == 0 || reply.Result[0] != '{' || json.Unmarshal(reply.Result, result) != nil {
		return errors.New("invalid MCP result")
	}
	return nil
}

func readMCPResponse(body io.Reader, typ string) ([]byte, error) {
	const limit = 8 << 20
	r := io.LimitReader(body, limit+1)
	switch typ {
	case "application/json":
		data, err := io.ReadAll(r)
		if err == nil && len(data) <= limit {
			return data, nil
		}
	case "text/event-stream":
		// A call can have several notifications before its response. Stop
		// at that response even when the server keeps the stream open.
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 32<<10), limit)
		var event []byte
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				if len(event) == 0 {
					continue
				}
				var head mcpReply
				if json.Unmarshal(event, &head) != nil || head.Version != "2.0" {
					return nil, errors.New("invalid MCP event")
				}
				if head.Method == nil {
					return event, nil
				}
				if len(head.ID) > 0 {
					return nil, errors.New("server requests are unsupported on MCP HTTP")
				}
				event = nil
			} else if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				if len(event) > 0 {
					event = append(event, '\n')
				}
				event = append(event, bytes.TrimPrefix(value, []byte(" "))...)
			}
		}
	default:
		return nil, errors.New("unsupported MCP media type")
	}
	return nil, errors.New("incomplete or oversized MCP response")
}
