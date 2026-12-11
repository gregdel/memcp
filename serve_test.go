package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/tokens"
)

const testToken = "test-token"

// newTestHTTPServer starts the network server on a fresh store.
func newTestHTTPServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "store")
	tokenFile := filepath.Join(t.TempDir(), "tokens")
	if err := os.WriteFile(tokenFile, []byte("laptop "+testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := tokens.Load(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(newHTTPHandler(root, set, log.New(io.Discard, "", 0)))
	t.Cleanup(ts.Close)
	return ts, root
}

// connectHTTP connects a client with the given token and raw project header
// value ("" sends no header).
func connectHTTP(t *testing.T, endpoint, token, project string) (*mcp.ClientSession, error) {
	t.Helper()
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	if project != "" {
		header.Set(projectHeader, project)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: &staticHeaders{header}},
	}, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

type staticHeaders struct{ h http.Header }

func (s *staticHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range s.h {
		r.Header[k] = v
	}
	return http.DefaultTransport.RoundTrip(r)
}

func postStatus(t *testing.T, endpoint string, header http.Header) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestServeGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	testCtx, cancelTest := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelTest()
	ctx, cancel := context.WithCancel(testCtx)
	defer cancel()
	release, unblock := context.WithCancel(testCtx)
	started := make(chan struct{})
	shuttingDown := make(chan struct{})
	const body = "complete response\n"
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release.Done()
		_, _ = io.WriteString(w, body)
	})}
	defer srv.Close()
	defer unblock()
	srv.RegisterOnShutdown(func() { close(shuttingDown) })
	served := make(chan int, 1)
	go func() {
		served <- serveUntil(ctx, srv, ln, 10*time.Second, log.New(io.Discard, "", 0))
	}()

	req, err := http.NewRequestWithContext(testCtx, http.MethodGet, "http://"+ln.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	requestDone := make(chan error, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			requestDone <- err
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err == nil && (res.StatusCode != http.StatusOK || string(data) != body) {
			err = fmt.Errorf("response: status %d, body %q", res.StatusCode, data)
		}
		requestDone <- err
	}()

	select {
	case <-started:
	case err := <-requestDone:
		t.Fatalf("request finished before handler started: %v", err)
	case <-testCtx.Done():
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case <-shuttingDown:
	case <-testCtx.Done():
		t.Fatal("shutdown did not start")
	}
	// Give Serve time to return after the listener closes, while the handler
	// is still blocked. A nonblocking check could miss an early return.
	select {
	case code := <-served:
		t.Fatalf("serve returned %d with a request still in flight", code)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	select {
	case err := <-requestDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-testCtx.Done():
		t.Fatal("request did not finish")
	}
	select {
	case code := <-served:
		if code != 0 {
			t.Fatalf("serve returned %d, want 0", code)
		}
	case <-testCtx.Done():
		t.Fatal("serve did not return")
	}
}

func TestServeRejects(t *testing.T) {
	ts, _ := newTestHTTPServer(t)
	endpoint := ts.URL + "/mcp"
	auth := func(token string) http.Header {
		return http.Header{"Authorization": {"Bearer " + token}}
	}

	if got := postStatus(t, endpoint, http.Header{}); got != http.StatusUnauthorized {
		t.Errorf("no token: status %d", got)
	}
	if got := postStatus(t, endpoint, auth("wrong")); got != http.StatusUnauthorized {
		t.Errorf("wrong token: status %d", got)
	}
	for _, project := range []string{"relative/path", "/a/../b", "/a/", "/a%00b", "%zz"} {
		h := auth(testToken)
		h.Set(projectHeader, project)
		if got := postStatus(t, endpoint, h); got != http.StatusBadRequest {
			t.Errorf("project %q: status %d, want 400", project, got)
		}
	}
	h := auth(testToken)
	h.Add(projectHeader, "/a")
	h.Add(projectHeader, "/b")
	if got := postStatus(t, endpoint, h); got != http.StatusBadRequest {
		t.Errorf("two project headers: status %d, want 400", got)
	}
	if _, err := connectHTTP(t, endpoint, "wrong", ""); err == nil {
		t.Error("client connected with a wrong token")
	}
}

func TestServeProjects(t *testing.T) {
	ts, root := newTestHTTPServer(t)
	endpoint := ts.URL + "/mcp"
	// Neither path exists on the server.
	projA := "/nonexistent/home/u/project a"
	projB := "/nonexistent/home/u/b"

	a, err := connectHTTP(t, endpoint, testToken, url.PathEscape(projA))
	if err != nil {
		t.Fatal(err)
	}
	b, err := connectHTTP(t, endpoint, testToken, url.PathEscape(projB))
	if err != nil {
		t.Fatal(err)
	}
	if got := a.InitializeResult().Instructions; !strings.Contains(got, "("+projA+")") {
		t.Fatalf("instructions = %q", got)
	}

	mustOK(t, callTool(t, a, map[string]any{"command": "create", "path": "/memories/project/x.md", "file_text": "from a\n"}))
	mustOK(t, callTool(t, a, map[string]any{"command": "create", "path": "/memories/global/g.md", "file_text": "shared\n"}))
	mustOK(t, callNamedTool(t, a, "todo", map[string]any{"command": "add", "text": "follow up"}))

	data, err := os.ReadFile(filepath.Join(root, "projects", resolve.Encode(projA), "x.md"))
	if err != nil || string(data) != "from a\n" {
		t.Fatalf("project file: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "projects", resolve.Encode(projA), "todo.md")); err != nil {
		t.Fatalf("project todo: %v", err)
	}

	res := callTool(t, b, map[string]any{"command": "view", "path": "/memories/project/x.md"})
	if !res.IsError {
		t.Fatalf("project b sees project a: %s", resultText(t, res))
	}
	res = mustOK(t, callTool(t, b, map[string]any{"command": "view", "path": "/memories/global/g.md"}))
	if !strings.Contains(resultText(t, res), "shared") {
		t.Fatalf("global not shared: %s", resultText(t, res))
	}
}

func TestServeNamedProjectAlias(t *testing.T) {
	ts, root := newTestHTTPServer(t)
	endpoint := ts.URL + "/mcp"
	const checkout = "/client/work/my project"
	phone, err := connectHTTP(t, endpoint, testToken, "")
	if err != nil {
		t.Fatal(err)
	}
	client, err := connectHTTP(t, endpoint, testToken, url.PathEscape(checkout))
	if err != nil {
		t.Fatal(err)
	}
	mustOK(t, callNamedTool(t, phone, "other_project", map[string]any{"command": "create_project", "project": "ideas"}))
	mustOK(t, callNamedTool(t, phone, "plan", map[string]any{"command": "save", "project": "ideas", "name": "first", "text": "from phone"}))
	mustOK(t, callNamedTool(t, client, "other_project", map[string]any{"command": "link", "project": "ideas"}))

	res := mustOK(t, callNamedTool(t, client, "plan", map[string]any{"command": "view", "name": "first"}))
	if got := resultText(t, res); !strings.Contains(got, "from phone") {
		t.Fatalf("view via header alias: %q", got)
	}
	if got := client.InitializeResult().Instructions; !strings.Contains(got, "("+checkout+")") {
		t.Fatalf("instructions: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "projects", resolve.Encode(checkout))); !os.IsNotExist(err) {
		t.Fatalf("checkout unexpectedly has its own directory: %v", err)
	}
}

func TestServeNoProject(t *testing.T) {
	ts, root := newTestHTTPServer(t)
	endpoint := ts.URL + "/mcp"
	withProject, err := connectHTTP(t, endpoint, testToken, "/work/proj")
	if err != nil {
		t.Fatal(err)
	}
	mustOK(t, callTool(t, withProject, map[string]any{"command": "create", "path": "/memories/project/secret.md", "file_text": "secret\n"}))

	cs, err := connectHTTP(t, endpoint, testToken, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "no project") {
		t.Fatalf("instructions = %q", got)
	}

	mustOK(t, callTool(t, cs, map[string]any{"command": "create", "path": "/memories/global/g.md", "file_text": "g\n"}))
	res := mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories"}))
	if text := resultText(t, res); strings.Contains(text, "/memories/project") || strings.Contains(text, "secret") || !strings.HasSuffix(text, "(no project)") {
		t.Fatalf("root view: %s", text)
	}
	res = callTool(t, cs, map[string]any{"command": "view", "path": "/memories/project"})
	if !res.IsError || !strings.Contains(resultText(t, res), "no project") {
		t.Fatalf("project view: %s", resultText(t, res))
	}

	mustOK(t, callNamedTool(t, cs, "todo", map[string]any{"command": "add", "text": "phone todo"}))
	if _, err := os.Stat(filepath.Join(root, "global", "todo.md")); err != nil {
		t.Fatalf("todo did not default to global: %v", err)
	}
	res = callNamedTool(t, cs, "todo", map[string]any{"command": "list", "scope": "project"})
	if !res.IsError {
		t.Fatalf("project todo list succeeded: %s", resultText(t, res))
	}
}

func mustOK(t *testing.T, res *mcp.CallToolResult) *mcp.CallToolResult {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %s", resultText(t, res))
	}
	return res
}

func TestServeAPIKeyHeader(t *testing.T) {
	ts, _ := newTestHTTPServer(t)
	endpoint := ts.URL + "/mcp"
	for key, want := range map[string]int{testToken: http.StatusOK, "wrong": http.StatusUnauthorized} {
		if got := postStatus(t, endpoint, http.Header{"X-Api-Key": {key}}); got != want {
			t.Errorf("X-API-Key %q: status %d, want %d", key, got, want)
		}
	}
	// Authorization wins over X-API-Key.
	h := http.Header{"X-Api-Key": {testToken}, "Authorization": {"Bearer wrong"}}
	if got := postStatus(t, endpoint, h); got != http.StatusUnauthorized {
		t.Errorf("both headers: status %d, want 401", got)
	}

	// A full client session authenticated only with X-API-Key.
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: &staticHeaders{http.Header{"X-Api-Key": {testToken}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories"}))

	const project = "/work/phone"
	mustOK(t, callNamedTool(t, cs, "plan", map[string]any{
		"command": "save", "project": project, "name": "idea", "text": "Phone plan",
	}))
	res := mustOK(t, callNamedTool(t, cs, "plan", map[string]any{"command": "list"}))
	if got := resultText(t, res); got != "No plans in /memories/global/plans." {
		t.Fatalf("default plan scope: %s", got)
	}
	for _, tool := range []string{"plan", "other_project"} {
		res := mustOK(t, callNamedTool(t, cs, tool, map[string]any{"command": "projects"}))
		if got := resultText(t, res); got != "Projects in the store:\n"+project {
			t.Fatalf("%s projects: %s", tool, got)
		}
	}
	res = mustOK(t, callNamedTool(t, cs, "other_project", map[string]any{
		"command": "view", "project": project, "path": "/memories/project/plans/idea.md",
	}))
	if !strings.Contains(resultText(t, res), "Phone plan") {
		t.Fatalf("explicit project view: %s", resultText(t, res))
	}
}
