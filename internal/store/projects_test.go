package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/vpath"
)

func TestProjectsValidatesMetadata(t *testing.T) {
	s, r, root := newStore(t)
	createFile(t, s, "/memories/project/note.md", "note")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("/work/link\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, text string
	}{
		{name: "missing"},
		{name: "relative", text: "relative\n"},
		{name: "unclean", text: "/work/../unclean\n"},
		{name: "nul", text: "/work/nul\x00\n"},
		{name: "oversized", text: "/" + strings.Repeat("a", 5000)},
		{name: "mismatch", text: "/work/different\n"},
		{name: "link"},
		{name: "directory"},
	} {
		project := "/work/" + tc.name
		bad := &vpath.Resolver{Root: root, ProjectRoot: project, ProjectKey: resolve.Encode(project)}
		if err := os.Mkdir(bad.ProjectDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		record := filepath.Join(bad.ProjectDir(), ".path")
		var err error
		switch tc.name {
		case "missing":
		case "link":
			err = os.Symlink(outside, record)
		case "directory":
			err = os.Mkdir(record, 0o700)
		default:
			err = os.WriteFile(record, []byte(tc.text), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := bad.CheckProject(); (err != nil) != (tc.name != "missing") {
			t.Errorf("CheckProject for %s: %v", tc.name, err)
		}
	}
	if got, err := s.Projects(); err != nil || got != "Projects in the store:\n"+r.ProjectRoot {
		t.Fatalf("Projects = %q, %v; want only %s", got, err, r.ProjectRoot)
	}
}

func TestProjectsRejectsOutsideDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "projects")); err != nil {
		t.Fatal(err)
	}
	s := New(&vpath.Resolver{Root: root})
	if got, err := s.Projects(); got != "" || err == nil {
		t.Fatalf("Projects = %q, %v; want a containment error", got, err)
	}
}

func TestConcurrentProjectClaims(t *testing.T) {
	const first, second = "/work/project-one", "/work/project_one"
	for range 8 {
		root := t.TempDir()
		type result struct {
			project, file string
			err           error
		}
		start := make(chan struct{})
		results := make(chan result, 2)
		for i, project := range []string{first, second} {
			go func() {
				s := New(&vpath.Resolver{Root: root, ProjectRoot: project, ProjectKey: resolve.Encode(project)})
				file := fmt.Sprintf("note-%d.md", i)
				<-start
				_, err := s.Create("/memories/project/"+file, project)
				results <- result{project, file, err}
			}()
		}
		close(start)
		winner, loser := <-results, <-results
		if loser.err == nil {
			winner, loser = loser, winner
		}
		if winner.err != nil || loser.err == nil {
			t.Fatalf("expected one successful claim, got %+v and %+v", winner, loser)
		}
		dir := filepath.Join(root, "projects", resolve.Encode(winner.project))
		if got := readFile(t, filepath.Join(dir, ".path")); got != winner.project+"\n" {
			t.Fatalf(".path = %q, want %q", got, winner.project)
		}
		if got := readFile(t, filepath.Join(dir, winner.file)); got != winner.project {
			t.Errorf("winning file = %q, want %q", got, winner.project)
		}
		if _, err := os.Lstat(filepath.Join(dir, loser.file)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("losing writer's file should not exist: %v", err)
		}
	}
}
