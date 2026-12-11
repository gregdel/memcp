package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// proxy forwards tool calls to a shared memcp server, sending the bearer token
// and the locally resolved project root with every request.
type proxy struct {
	endpoint string
	client   *http.Client

	mu      sync.Mutex
	session *mcp.ClientSession
}

type headerTransport struct {
	base    http.RoundTripper
	token   string
	project string
}

func (t *headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	r.Header.Set(projectHeader, url.PathEscape(t.project))
	return t.base.RoundTrip(r)
}

func newProxy(endpoint, token, projectRoot string) (*proxy, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("remote URL must be an http or https URL, got %q", endpoint)
	}
	if token == "" {
		return nil, fmt.Errorf("MEMCP_TOKEN must be set with -remote")
	}
	return &proxy{
		endpoint: endpoint,
		client: &http.Client{
			Timeout: time.Minute,
			// The transport adds credentials after Go's redirect header checks.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return fmt.Errorf("memcp server redirects are not allowed; use the final endpoint URL")
			},
			Transport: &headerTransport{
				base:    http.DefaultTransport,
				token:   token,
				project: projectRoot,
			},
		},
	}, nil
}

func (p *proxy) connect(ctx context.Context) (*mcp.ClientSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != nil {
		return p.session, nil
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "memcp-proxy", Version: version}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   p.endpoint,
		HTTPClient: p.client,
	}, nil)
	if err != nil {
		return nil, err
	}
	p.session = cs
	return cs, nil
}

// drop discards cs so the next call reconnects.
func (p *proxy) drop(cs *mcp.ClientSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == cs {
		p.session = nil
		_ = cs.Close()
	}
}

func (p *proxy) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != nil {
		_ = p.session.Close()
		p.session = nil
	}
}

// handler forwards a tool call. A failed call is not retried, since it may
// have been applied; the session is dropped so the next call reconnects.
func (p *proxy) handler(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cs, err := p.connect(ctx)
	if err != nil {
		return toolResult(fmt.Sprintf("Error: cannot reach the memcp server at %s: %v", p.endpoint, err), true), nil
	}
	params := &mcp.CallToolParams{Name: req.Params.Name}
	if len(req.Params.Arguments) > 0 {
		params.Arguments = req.Params.Arguments
	}
	res, err := cs.CallTool(ctx, params)
	if err != nil {
		p.drop(cs)
		return toolResult(fmt.Sprintf("Error: memcp server call failed (%v); the command may or may not have been applied", err), true), nil
	}
	return res, nil
}
