package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/gregdel/memcp/internal/vpath"
)

func TestSearchMatches(t *testing.T) {
	s, _, _ := newStore(t)
	createFile(t, s, "/memories/project/z.md", "skip\nfoo.bar foo.bar")
	createFile(t, s, "/memories/project/a/b.md", "foo.bar\r\nfooXbar\nFOO.BAR\r\n")
	createFile(t, s, "/memories/global/note.md", "foo.bar\n")

	for _, tc := range []struct {
		ignoreCase bool
		want       string
	}{
		{false, "Found 2 matches for \"foo.bar\" in /memories/project:\n" +
			"/memories/project/a/b.md:1: foo.bar\n" +
			"/memories/project/z.md:2: foo.bar foo.bar"},
		{true, "Found 3 matches for \"foo.bar\" in /memories/project:\n" +
			"/memories/project/a/b.md:1: foo.bar\n" +
			"/memories/project/a/b.md:3: FOO.BAR\n" +
			"/memories/project/z.md:2: foo.bar foo.bar"},
	} {
		got, err := s.Search("project", "foo.bar", tc.ignoreCase)
		if err != nil || got != tc.want {
			t.Errorf("Search(ignoreCase=%t) = %q, %v; want %q", tc.ignoreCase, got, err, tc.want)
		}
	}
}

func TestSearchSkipsEntries(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, "/memories/global/note.md", "needle")
	createFile(t, s, "/memories/global/dir/nested.md", "needle")
	createFile(t, s, "/memories/global/binary", "needle\x00")
	dir := r.GlobalDir()
	if err := os.Mkdir(filepath.Join(dir, ".hidden-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		".hidden":               "needle",
		".hidden-dir/nested.md": "needle",
		"oversized":             "needle" + strings.Repeat("x", MaxFileSize),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"linked-file": "note.md", "linked-dir": "dir"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := s.Search("global", "needle", false)
	want := "Found 2 matches for \"needle\" in /memories/global:\n" +
		"/memories/global/dir/nested.md:1: needle\n" +
		"/memories/global/note.md:1: needle"
	if err != nil || got != want {
		t.Fatalf("Search = %q, %v; want %q", got, err, want)
	}
}

func TestSearchSkipsUnreadableEntries(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read files and directories with mode 000")
	}
	s, r, _ := newStore(t)
	for _, name := range []string{"a.md", "b.md", "c/nested.md", "z.md"} {
		createFile(t, s, "/memories/global/"+name, "needle")
	}
	for _, name := range []string{"b.md", "c"} {
		path := filepath.Join(r.GlobalDir(), name)
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(path, 0o700); err != nil {
				t.Error(err)
			}
		})
	}
	got, err := s.Search("global", "needle", false)
	want := "Found 2 matches for \"needle\" in /memories/global:\n" +
		"/memories/global/a.md:1: needle\n" +
		"/memories/global/z.md:1: needle"
	if err != nil || got != want {
		t.Fatalf("Search = %q, %v; want %q", got, err, want)
	}
}

func TestSearchCaps(t *testing.T) {
	s, _, _ := newStore(t)
	line := strings.Repeat("é", 210)
	createFile(t, s, "/memories/global/note.md", strings.Repeat(line+"\n", 55))
	got, err := s.Search("global", "é", false)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	if len(lines) != 52 || !strings.HasPrefix(lines[0], "Found at least 51 matches") || !strings.Contains(lines[51], "Refine the query") {
		t.Fatalf("expected header, 50 excerpts and a truncation note, got %q", got)
	}
	for _, line := range lines[1:51] {
		_, excerpt, ok := strings.Cut(line, ": ")
		if !ok || !utf8.ValidString(excerpt) || utf8.RuneCountInString(excerpt) != 200 || !strings.HasSuffix(excerpt, "…") {
			t.Errorf("bad excerpt: %q", line)
		}
	}

	createFile(t, s, "/memories/project/note.md", strings.Repeat("needle\n", 50))
	got, err = s.Search("project", "needle", false)
	if err != nil || !strings.HasPrefix(got, "Found 50 matches") || strings.Contains(got, searchTruncated) || strings.Count(got, "\n") != 50 {
		t.Fatalf("expected header and 50 excerpts without truncation, got %q, %v", got, err)
	}
}

func TestSearchScopeSymlink(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, "/memories/project/note.md", "needle")
	if err := os.Symlink(r.ProjectDir(), r.GlobalDir()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Search("global", "needle", false)
	want := "No matches for \"needle\" in /memories/global"
	if err != nil || got != want {
		t.Fatalf("Search = %q, %v; want %q", got, err, want)
	}
}

func TestSearchMissingScopes(t *testing.T) {
	s, _, root := newStore(t)
	for _, scope := range []string{"global", "project"} {
		got, err := s.Search(scope, "needle", false)
		want := "No matches for \"needle\" in /memories/" + scope
		if err != nil || got != want {
			t.Errorf("Search(%q) = %q, %v; want %q", scope, got, err, want)
		}
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("store should not exist: %v", err)
	}
	s = New(&vpath.Resolver{Root: root})
	if _, err := s.Search("project", "needle", false); !errors.Is(err, vpath.ErrNoProject) {
		t.Fatalf("Search(project) error = %v, want %v", err, vpath.ErrNoProject)
	}
}
