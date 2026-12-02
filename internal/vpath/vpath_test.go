package vpath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gregdel/memcp/internal/resolve"
)

func newTestResolver(t *testing.T) (*Resolver, string, string) {
	t.Helper()
	root := t.TempDir()
	project := t.TempDir()
	return &Resolver{
		Root:        root,
		ProjectRoot: project,
		ProjectKey:  resolve.Encode(project),
	}, root, project
}

func TestResolveRejectsInvalidPaths(t *testing.T) {
	r, _, _ := newTestResolver(t)
	inputs := []string{
		"",
		"memories/global/a",
		"/memories/../x",
		"/memories/global/../../x",
		"/memories/global/./a",
		"/memories/global/.git",
		"/memories/global/sub/.hidden",
		"/memories/global/a\\b",
		"/memories/global/a\x00b",
		"/memories/global/%2e%2e/x",
		"/memories/global/%2E%2E/x",
		"/memories/global/a%2fb",
		"/memories/global/%252e",
		"/memories//global",
		"/memoriesX/global",
		"/etc/passwd",
	}

	for _, input := range inputs {
		t.Run(fmt.Sprintf("%q", input), func(t *testing.T) {
			_, err := r.Resolve(input)
			if err == nil {
				t.Fatalf("Resolve(%q) unexpectedly succeeded", input)
			}
			want := "Error: invalid path " + input
			if err.Error() != want {
				t.Fatalf("Resolve(%q) error = %q, want %q", input, err, want)
			}
		})
	}
}

func TestResolveOutsideScopes(t *testing.T) {
	r, _, _ := newTestResolver(t)
	for _, input := range []string{"/memories/foo.md", "/memories/projects"} {
		t.Run(input, func(t *testing.T) {
			_, err := r.Resolve(input)
			if !errors.Is(err, ErrOutsideScopes) {
				t.Fatalf("Resolve(%q) error = %v, want ErrOutsideScopes", input, err)
			}
			if err.Error() != ErrOutsideScopes.Error() {
				t.Fatalf("Resolve(%q) error = %q, want %q", input, err, ErrOutsideScopes)
			}
		})
	}
}

func TestResolveRejectsSymlinksOutsideRoot(t *testing.T) {
	r, root, _ := newTestResolver(t)
	global := filepath.Join(root, "global")
	if err := os.MkdirAll(global, 0o700); err != nil {
		t.Fatal(err)
	}

	outsideDir := t.TempDir()
	dirLink := filepath.Join(global, "link")
	if err := os.Symlink(outsideDir, dirLink); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve("/memories/global/link/x"); err == nil {
		t.Fatal("expected a directory symlink outside the store to be rejected")
	} else if want := "Error: invalid path /memories/global/link/x"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}

	outsideFile := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(global, "l.md")
	if err := os.Symlink(outsideFile, fileLink); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve("/memories/global/l.md"); err == nil {
		t.Fatal("expected a file symlink outside the store to be rejected")
	} else if want := "Error: invalid path /memories/global/l.md"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestResolveSuccess(t *testing.T) {
	r, root, project := newTestResolver(t)
	tests := []struct {
		name      string
		input     string
		scope     Scope
		virtual   string
		rel       string
		protected bool
	}{
		{"global file", "/memories/global/a.md", ScopeGlobal, "/memories/global/a.md", "a.md", false},
		{"global nested", "/memories/global/sub/b.md", ScopeGlobal, "/memories/global/sub/b.md", filepath.Join("sub", "b.md"), false},
		{"global scope dir", "/memories/global", ScopeGlobal, "/memories/global", "", true},
		{"global scope dir trailing slash", "/memories/global/", ScopeGlobal, "/memories/global", "", true},
		{"project file", "/memories/project/c.md", ScopeProject, "/memories/project/c.md", "c.md", false},
		{"project nested", "/memories/project/notes/d.md", ScopeProject, "/memories/project/notes/d.md", filepath.Join("notes", "d.md"), false},
		{"project scope dir", "/memories/project", ScopeProject, "/memories/project", "", true},
		{"project scope dir trailing slash", "/memories/project/", ScopeProject, "/memories/project", "", true},
		{"virtual root", "/memories", ScopeRoot, "/memories", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.Resolve(tt.input)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tt.input, err)
			}
			if got.Virtual != tt.virtual {
				t.Errorf("Virtual = %q, want %q", got.Virtual, tt.virtual)
			}
			if got.Scope != tt.scope {
				t.Errorf("Scope = %v, want %v", got.Scope, tt.scope)
			}
			if got.Rel != tt.rel {
				t.Errorf("Rel = %q, want %q", got.Rel, tt.rel)
			}
			if got.IsProtected() != tt.protected {
				t.Errorf("IsProtected() = %v, want %v", got.IsProtected(), tt.protected)
			}

			if tt.scope == ScopeRoot {
				if got.ScopeDir != "" || got.Real != "" {
					t.Errorf("root target has ScopeDir %q, Real %q; want empty", got.ScopeDir, got.Real)
				}
				return
			}

			var scopeDir string
			if tt.scope == ScopeGlobal {
				scopeDir = filepath.Join(root, "global")
			} else {
				scopeDir = filepath.Join(root, "projects", resolve.Encode(project))
			}
			if got.ScopeDir != scopeDir {
				t.Errorf("ScopeDir = %q, want %q", got.ScopeDir, scopeDir)
			}
			wantReal := scopeDir
			if tt.rel != "" {
				wantReal = filepath.Join(scopeDir, tt.rel)
			}
			if got.Real != wantReal {
				t.Errorf("Real = %q, want %q", got.Real, wantReal)
			}
		})
	}
}

func TestGlobalAndProjectDirs(t *testing.T) {
	r, root, project := newTestResolver(t)
	if got, want := r.GlobalDir(), filepath.Join(root, "global"); got != want {
		t.Errorf("GlobalDir() = %q, want %q", got, want)
	}
	if got, want := r.ProjectDir(), filepath.Join(root, "projects", resolve.Encode(project)); got != want {
		t.Errorf("ProjectDir() = %q, want %q", got, want)
	}
}

func TestCheckProject(t *testing.T) {
	t.Run("missing .path and directory", func(t *testing.T) {
		r, _, _ := newTestResolver(t)
		if err := r.CheckProject(); err != nil {
			t.Fatalf("CheckProject: %v", err)
		}
	})

	t.Run("missing .path in existing directory", func(t *testing.T) {
		r, _, _ := newTestResolver(t)
		if err := os.MkdirAll(r.ProjectDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckProject(); err != nil {
			t.Fatalf("CheckProject: %v", err)
		}
	})

	t.Run("matching .path", func(t *testing.T) {
		r, _, project := newTestResolver(t)
		if err := os.MkdirAll(r.ProjectDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.ProjectDir(), ".path"), []byte(project+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckProject(); err != nil {
			t.Fatalf("CheckProject: %v", err)
		}
	})

	t.Run("mismatched .path", func(t *testing.T) {
		r, _, project := newTestResolver(t)
		other := filepath.Join(t.TempDir(), "other-project")
		if err := os.MkdirAll(r.ProjectDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.ProjectDir(), ".path"), []byte(other+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		err := r.CheckProject()
		if err == nil {
			t.Fatal("expected a collision error")
		}
		want := fmt.Sprintf("Error: project memory directory projects/%s belongs to %s, not %s", resolve.Encode(project), other, project)
		if err.Error() != want {
			t.Fatalf("error = %q, want %q", err, want)
		}
	})
}
