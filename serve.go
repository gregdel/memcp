package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/store"
	"github.com/gregdel/memcp/internal/tokens"
	"github.com/gregdel/memcp/internal/vpath"
)

// projectHeader carries the client's project root, percent-encoded with
// url.PathEscape. Without it a session has no project.
const projectHeader = "X-Memcp-Project"

type projectKey struct{}

func runServe(args []string) int {
	fs := flag.NewFlagSet("memcp serve", flag.ContinueOnError)
	listen := fs.String("listen", "", "address to listen on, e.g. 127.0.0.1:8080 (required)")
	tokenFile := fs.String("tokens", "", "token file with one \"name token\" per line (required)")
	if exit, status := parseFlags(fs, args); exit {
		return status
	}
	logger := log.New(os.Stderr, "memcp: ", 0)
	if *listen == "" || *tokenFile == "" {
		logger.Print("serve: -listen and -tokens are required")
		return 2
	}

	root, err := resolve.StoreRoot(os.Getenv)
	if err != nil {
		logger.Print(err)
		return 1
	}
	set, err := tokens.Load(*tokenFile)
	if err != nil {
		logger.Print(err)
		return 1
	}
	if set.Len() == 0 {
		logger.Printf("token file %s holds no tokens", *tokenFile)
		return 1
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		logger.Print(err)
		return 1
	}
	logger.Printf("store root: %s", root)
	logger.Printf("listening on http://%s/mcp (%d tokens)", ln.Addr(), set.Len())

	srv := &http.Server{
		Handler:           newHTTPHandler(root, set, logger),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveUntil(ctx, srv, ln, 10*time.Second, logger)
}

func serveUntil(ctx context.Context, srv *http.Server, ln net.Listener, timeout time.Duration, logger *log.Logger) int {
	stopped := make(chan struct{})
	defer close(stopped)
	shutdownErr := make(chan error, 1)
	go func() {
		select {
		case <-stopped:
			return
		case <-ctx.Done():
		}
		shutdown, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		shutdownErr <- srv.Shutdown(shutdown)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		logger.Print(err)
		return 1
	}
	// Serve returns when shutdown starts, not when active requests finish.
	if err := <-shutdownErr; err != nil {
		logger.Printf("serve: shutdown: %v", err)
		return 1
	}
	return 0
}

// newHTTPHandler serves MCP at /mcp: bearer authentication, then the optional
// project header, then a stateless Streamable HTTP handler.
func newHTTPHandler(root string, set *tokens.Set, logger *log.Logger) http.Handler {
	verifier := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		name, ok := set.Lookup(token)
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: name}, nil
	}
	getServer := func(r *http.Request) *mcp.Server {
		projectRoot, _ := r.Context().Value(projectKey{}).(string)
		r2 := &vpath.Resolver{Root: root, ProjectRoot: projectRoot}
		if projectRoot != "" {
			r2.ProjectKey = resolve.Encode(projectRoot)
		}
		st := store.New(r2)
		return newServer(projectRoot, memoryHandler(st), todoHandler(st), planHandler(st), otherProjectHandler(root), searchHandler(st))
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{Stateless: true})

	project := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		projectRoot, err := parseProjectHeader(r.Header.Values(projectHeader))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		name := ""
		if info := auth.TokenInfoFromContext(r.Context()); info != nil {
			name = info.UserID
		}
		shown := projectRoot
		if shown == "" {
			shown = "-"
		}
		logger.Printf("%s %s token=%s project=%s", r.Method, r.URL.Path, name, shown)
		ctx := context.WithValue(r.Context(), projectKey{}, projectRoot)
		mcpHandler.ServeHTTP(w, r.WithContext(ctx))
	})

	mux := http.NewServeMux()
	mux.Handle("/mcp", apiKeyHeader(auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	})(project)))
	return mux
}

// apiKeyHeader accepts the token from an X-API-Key header, for clients such as
// claude.ai custom connectors that cannot set Authorization. Authorization
// wins when both are present.
func apiKeyHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := r.Header.Get("X-API-Key"); key != "" && r.Header.Get("Authorization") == "" {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+key)
		}
		next.ServeHTTP(w, r)
	})
}

// parseProjectHeader decodes the project header. No header means no project.
// The path is only validated as a string: it names a directory on the client,
// which the server never touches.
func parseProjectHeader(values []string) (string, error) {
	switch len(values) {
	case 0:
		return "", nil
	case 1:
	default:
		return "", fmt.Errorf("%s: more than one value", projectHeader)
	}
	p, err := url.PathUnescape(values[0])
	if err != nil {
		return "", fmt.Errorf("%s: %v", projectHeader, err)
	}
	if p == "" || strings.ContainsRune(p, 0) || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return "", fmt.Errorf("%s: must be a clean absolute path", projectHeader)
	}
	return p, nil
}
