package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/tokens"
)

// connectProxy runs a proxy for projectRoot in memory and returns a client
// connected to it.
func connectProxy(t *testing.T, endpoint, token, projectRoot string) *mcp.ClientSession {
	t.Helper()
	p, err := newProxy(endpoint, token, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	srv := newServer(projectRoot, p.handler, p.handler, p.handler, p.handler, p.handler)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestNewProxyValidation(t *testing.T) {
	for _, endpoint := range []string{"", "ftp://h/mcp", "localhost:8080", "http:///mcp"} {
		if _, err := newProxy(endpoint, "t", "/p"); err == nil {
			t.Errorf("newProxy(%q) succeeded", endpoint)
		}
	}
	if _, err := newProxy("http://h/mcp", "", "/p"); err == nil {
		t.Error("newProxy without a token succeeded")
	}
}

func TestProxyRoundTrip(t *testing.T) {
	ts, root := newTestHTTPServer(t)
	project := "/home/u/src/é x"
	cs := connectProxy(t, ts.URL+"/mcp", testToken, project)

	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "("+project+")") {
		t.Fatalf("instructions = %q", got)
	}
	mustOK(t, callTool(t, cs, map[string]any{"command": "create", "path": "/memories/project/x.md", "file_text": "x\n"}))
	res := mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories"}))
	if !strings.Contains(resultText(t, res), "(project root: "+project+")") {
		t.Fatalf("view: %s", resultText(t, res))
	}
	mustOK(t, callNamedTool(t, cs, "todo", map[string]any{"command": "add", "text": "t"}))
	res = mustOK(t, callNamedTool(t, cs, "todo", map[string]any{"command": "list"}))
	if !strings.Contains(resultText(t, res), "[ ] t") {
		t.Fatalf("todo list: %s", resultText(t, res))
	}

	// Tool errors pass through unchanged.
	res = callTool(t, cs, map[string]any{"command": "view", "path": "/memories/project/missing.md"})
	if !res.IsError || !strings.Contains(resultText(t, res), "does not exist") {
		t.Fatalf("missing file: %s", resultText(t, res))
	}

	if _, err := os.Stat(filepath.Join(root, "projects", resolve.Encode(project), "x.md")); err != nil {
		t.Fatal(err)
	}
}

func TestProxyRejectsRedirect(t *testing.T) {
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)

	cs := connectProxy(t, redirect.URL+"/mcp", testToken, "/p")
	res := callTool(t, cs, map[string]any{"command": "view", "path": "/memories"})
	if !res.IsError || !strings.Contains(resultText(t, res), "redirects are not allowed") {
		t.Errorf("unexpected result: %s", resultText(t, res))
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("redirect destination received %d requests, want 0", got)
	}
}

func TestProxyWrongToken(t *testing.T) {
	ts, _ := newTestHTTPServer(t)
	cs := connectProxy(t, ts.URL+"/mcp", "wrong", "/p")
	res := callTool(t, cs, map[string]any{"command": "view", "path": "/memories"})
	if !res.IsError || !strings.Contains(resultText(t, res), "cannot reach") {
		t.Fatalf("result: %s", resultText(t, res))
	}
}

// TestProxyServerRestart checks that the proxy reports an unreachable server
// as a tool error and recovers once the server is back.
func TestProxyServerRestart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	tokenFile := filepath.Join(t.TempDir(), "tokens")
	if err := os.WriteFile(tokenFile, []byte("laptop "+testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := tokens.Load(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	handler := newHTTPHandler(root, set, log.New(io.Discard, "", 0))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	start := func(ln net.Listener) *http.Server {
		srv := &http.Server{Handler: handler}
		go func() { _ = srv.Serve(ln) }()
		return srv
	}
	srv := start(ln)

	cs := connectProxy(t, "http://"+addr+"/mcp", testToken, "/p")
	mustOK(t, callTool(t, cs, map[string]any{"command": "create", "path": "/memories/global/a.md", "file_text": "a\n"}))

	_ = srv.Close()
	res := callTool(t, cs, map[string]any{"command": "view", "path": "/memories/global/a.md"})
	if !res.IsError {
		t.Fatalf("call succeeded with the server down: %s", resultText(t, res))
	}

	ln, err = net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("cannot listen again on %s: %v", addr, err)
	}
	srv = start(ln)
	t.Cleanup(func() { _ = srv.Close() })
	res = mustOK(t, callTool(t, cs, map[string]any{"command": "view", "path": "/memories/global/a.md"}))
	if !strings.Contains(resultText(t, res), "a") {
		t.Fatalf("view: %s", resultText(t, res))
	}
}
