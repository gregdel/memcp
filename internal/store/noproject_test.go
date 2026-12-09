package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gregdel/memcp/internal/vpath"
)

func TestNoProject(t *testing.T) {
	// Another project already holds memory in the same store.
	other, _, root := newStore(t)
	createFile(t, other, "/memories/project/secret.md", "secret\n")

	s := New(&vpath.Resolver{Root: root})
	createFile(t, s, "/memories/global/a.md", "a\n")

	for _, path := range []string{"/memories/project", "/memories/project/", "/memories/project/secret.md", "/memories/project/x.md"} {
		if _, err := s.View(path, nil); !errors.Is(err, vpath.ErrNoProject) {
			t.Errorf("View(%q) err = %v, want ErrNoProject", path, err)
		}
	}
	if _, err := s.Create("/memories/project/x.md", "x"); !errors.Is(err, vpath.ErrNoProject) {
		t.Errorf("Create err = %v", err)
	}
	if _, err := s.Delete("/memories/project"); !errors.Is(err, vpath.ErrNoProject) {
		t.Errorf("Delete err = %v", err)
	}
	if _, err := s.Rename("/memories/global/a.md", "/memories/project/a.md"); !errors.Is(err, vpath.ErrNoProject) {
		t.Errorf("Rename err = %v", err)
	}
	if _, err := s.TodoAdd("project", "x"); !errors.Is(err, vpath.ErrNoProject) {
		t.Errorf("TodoAdd(project) err = %v", err)
	}
	if _, err := s.TodoAdd("global", "x"); err != nil {
		t.Errorf("TodoAdd(global) err = %v", err)
	}

	got, err := s.View("/memories", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "/memories/project") || strings.Contains(got, "secret") {
		t.Fatalf("root view exposes project scope:\n%s", got)
	}
	if !strings.Contains(got, "/memories/global/a.md") || !strings.HasSuffix(got, "(no project)") {
		t.Fatalf("root view:\n%s", got)
	}

	// Nothing was written outside global.
	entries, err := os.ReadDir(filepath.Join(root, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("projects/ has %d entries, want 1", len(entries))
	}
}
