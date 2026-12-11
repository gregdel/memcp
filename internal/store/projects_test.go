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

func TestProjectLinks(t *testing.T) {
	s, r, root := newStore(t)
	phone := New(&vpath.Resolver{Root: root})
	createFile(t, s, "/memories/project/note.md", "legacy note")
	for _, name := range []string{"notes", "memcp-ideas"} {
		if _, err := phone.CreateProject(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := phone.CreateProject("notes"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate project: %v", err)
	}
	const first, second, third = "/Users/greg/src/z", "/Users/greg/src/a", "/Users/greg/src/memcp"
	for _, tc := range []struct{ checkout, target, key string }{
		{first, "memcp-ideas", "memcp-ideas"}, {second, first, "memcp-ideas"}, {third, r.ProjectRoot, r.ProjectKey},
	} {
		if got, err := phone.LinkProject(tc.checkout, tc.target, false); err != nil || got != "Linked "+tc.checkout+" to projects/"+tc.key {
			t.Fatalf("link %s to %s: %q, %v", tc.checkout, tc.target, got, err)
		}
	}
	for _, tc := range []struct{ checkout, target, want string }{
		{"", "notes", "no project"},
		{first, "notes", "already linked"},
		{r.ProjectRoot, "notes", "move or delete it before linking"},
		{"/work/new", "/work/unknown", "does not exist"},
		{"/work/new", "unknown", "unknown project unknown"},
	} {
		if _, err := phone.LinkProject(tc.checkout, tc.target, false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("link %s to %s: %v, want %q", tc.checkout, tc.target, err, tc.want)
		}
	}

	alias := filepath.Join(root, "projects", "memcp-ideas", ".paths")
	if got := readFile(t, alias); got != first+"\n"+second+"\n" {
		t.Fatalf(".paths = %q", got)
	}
	if got, err := s.Projects(); err != nil || got != "Projects in the store:\n"+r.ProjectRoot+" (also: "+third+")\nmemcp-ideas: "+second+", "+first+"\nnotes (no paths)" {
		t.Fatalf("Projects = %q, %v", got, err)
	}
	linked := vpath.NewResolver(root, third)
	if linked.ProjectErr != nil || linked.ProjectKey != r.ProjectKey || linked.ProjectRoot != third {
		t.Fatalf("legacy alias resolver = %+v", linked)
	}
	if got, err := New(linked).View("/memories/project/note.md", nil); err != nil || !strings.Contains(got, "legacy note") {
		t.Fatalf("legacy alias view = %q, %v", got, err)
	}
	if got, err := phone.LinkProject(first, first, true); err != nil || got != "Unlinked "+first+" from projects/memcp-ideas" {
		t.Fatalf("unlink via alias: %q, %v", got, err)
	}
	if got := readFile(t, alias); got != second+"\n" {
		t.Fatalf(".paths after unlink = %q", got)
	}
	if fi, err := os.Stat(alias); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf(".paths permissions: %v, %v", fi, err)
	}
	if _, err := phone.LinkProject(first, "memcp-ideas", true); err == nil || !strings.Contains(err.Error(), "is not linked") {
		t.Fatalf("unlink unlinked checkout: %v", err)
	}
}

func TestLinkReportsNativeKeyCollision(t *testing.T) {
	const owner, checkout = "/work/proj-a", "/work/proj_a"
	root := t.TempDir()
	project := New(vpath.NewResolver(root, owner))
	createFile(t, project, "/memories/project/note.md", "legacy note")
	if _, err := project.CreateProject("notes"); err != nil {
		t.Fatal(err)
	}
	_, err := project.LinkProject(checkout, "notes", false)
	if want := "Error: projects/" + project.R.ProjectKey + " already exists (belongs to " + owner + "); move or delete it before linking"; err == nil || err.Error() != want {
		t.Fatalf("link collision: %v, want %q", err, want)
	}
}

func TestLinkPreventsStaleNativeClaim(t *testing.T) {
	root := t.TempDir()
	const checkout = "/work/proj"
	native := vpath.NewResolver(root, checkout)
	if native.ProjectErr != nil {
		t.Fatal(native.ProjectErr)
	}
	phone := New(&vpath.Resolver{Root: root})
	if _, err := phone.CreateProject("notes"); err != nil {
		t.Fatal(err)
	}
	if _, err := phone.LinkProject(checkout, "notes", false); err != nil {
		t.Fatal(err)
	}
	stale := New(native)
	for _, call := range []func() (string, error){
		func() (string, error) { return stale.Create("/memories/project/stale.md", "must not shadow the link") },
		func() (string, error) { return stale.PlanSave("project", "stale", "must not shadow the link", false) },
		func() (string, error) { return stale.TodoAdd("project", "must not shadow the link") },
	} {
		if _, err := call(); err == nil || err.Error() != "Error: project binding changed; retry" {
			t.Errorf("mutation with stale resolver: %v", err)
		}
	}
	if _, err := os.Lstat(native.ProjectDir()); !os.IsNotExist(err) {
		t.Fatalf("native project directory was created: %v", err)
	}
}

func TestConcurrentProjectLinks(t *testing.T) {
	phone := New(&vpath.Resolver{Root: t.TempDir()})
	for _, name := range []string{"first", "second"} {
		if _, err := phone.CreateProject(name); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := phone.LinkProject("/work/checkout", name, false)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if second != nil || first == nil || !strings.Contains(first.Error(), "already linked") {
		t.Fatalf("want one successful link, got %v and %v", first, second)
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
