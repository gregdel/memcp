package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/vpath"
)

func newStore(t *testing.T) (*Store, *vpath.Resolver, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "store")
	r := &vpath.Resolver{
		Root:        root,
		ProjectRoot: "/work/proj",
		ProjectKey:  resolve.Encode("/work/proj"),
	}
	return New(r), r, root
}

func createFile(t *testing.T, s *Store, path, content string) {
	t.Helper()
	if _, err := s.Create(path, content); err != nil {
		t.Fatalf("Create(%q): %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func formattedLines(lines []string, start, end int) string {
	var b strings.Builder
	for n := start; n <= end; n++ {
		if n > start {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%6d\t%s", n, lines[n-1])
	}
	return b.String()
}

func TestViewEmptyStore(t *testing.T) {
	s, _, root := newStore(t)

	header := "Here're the files and directories up to 2 levels deep in /memories, excluding hidden items and node_modules:"
	wantRoot := header + "\n0B\t/memories\n0B\t/memories/global\n0B\t/memories/project\n(project root: /work/proj)"
	got, err := s.View("/memories", nil)
	if err != nil {
		t.Fatalf("View(/memories): %v", err)
	}
	if got != wantRoot {
		t.Fatalf("View(/memories) = %q, want %q", got, wantRoot)
	}

	for _, scope := range []string{"/memories/global", "/memories/project"} {
		want := fmt.Sprintf("Here're the files and directories up to 2 levels deep in %s, excluding hidden items and node_modules:\n0B\t%s", scope, scope)
		got, err := s.View(scope, nil)
		if err != nil {
			t.Fatalf("View(%s): %v", scope, err)
		}
		if got != want {
			t.Fatalf("View(%s) = %q, want %q", scope, got, want)
		}
	}

	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("view created the store root: %v", err)
	}
}

func TestViewFileAndRanges(t *testing.T) {
	s, _, root := newStore(t)
	createFile(t, s, "/memories/global/f.md", "alpha\nbeta\ngamma\n")
	createFile(t, s, "/memories/global/empty.md", "")

	header := "Here's the content of /memories/global/f.md with line numbers:"
	got, err := s.View("/memories/global/f.md", nil)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	want := header + "\n" + formattedLines([]string{"alpha", "beta", "gamma"}, 1, 3)
	if got != want {
		t.Fatalf("View = %q, want %q", got, want)
	}

	tests := []struct {
		name      string
		path      string
		viewRange []int
		want      string
	}{
		{"range", "/memories/global/f.md", []int{2, 3}, header + "\n" + formattedLines([]string{"alpha", "beta", "gamma"}, 2, 3)},
		{"to end", "/memories/global/f.md", []int{2, -1}, header + "\n" + formattedLines([]string{"alpha", "beta", "gamma"}, 2, 3)},
		{"start too low", "/memories/global/f.md", []int{0, 3}, "Error: Invalid view_range [0, 3]. It should be within the range of lines of the file: [1, 3]"},
		{"end before start", "/memories/global/f.md", []int{2, 1}, "Error: Invalid view_range [2, 1]. It should be within the range of lines of the file: [1, 3]"},
		{"end too high", "/memories/global/f.md", []int{1, 4}, "Error: Invalid view_range [1, 4]. It should be within the range of lines of the file: [1, 3]"},
		{"one element", "/memories/global/f.md", []int{1}, errViewRange},
		{"three elements", "/memories/global/f.md", []int{1, 2, 3}, errViewRange},
		{"directory", "/memories/global", []int{1, 2}, errViewRange},
		{"empty file", "/memories/global/empty.md", []int{1, 1}, "Error: Invalid view_range [1, 1]. It should be within the range of lines of the file: [1, 0]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.View(tt.path, tt.viewRange)
			if err != nil {
				if err.Error() != tt.want {
					t.Fatalf("error = %q, want %q", err, tt.want)
				}
				return
			}
			if got != tt.want {
				t.Fatalf("View = %q, want %q", got, tt.want)
			}
		})
	}

	emptyHeader := "Here's the content of /memories/global/empty.md with line numbers:"
	got, err = s.View("/memories/global/empty.md", nil)
	if err != nil {
		t.Fatalf("View empty: %v", err)
	}
	if got != emptyHeader {
		t.Fatalf("View empty = %q, want %q", got, emptyHeader)
	}

	if _, err := os.Stat(filepath.Join(root, "global", "empty.md")); err != nil {
		t.Fatal(err)
	}
}

func TestViewMissing(t *testing.T) {
	s, _, _ := newStore(t)
	got, err := s.View("/memories/global/nope.md", nil)
	if err == nil {
		t.Fatalf("View unexpectedly succeeded: %q", got)
	}
	want := "The path /memories/global/nope.md does not exist. Please provide a valid path."
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestViewTruncation(t *testing.T) {
	s, _, _ := newStore(t)
	content := strings.Repeat("line\n", 5000)
	createFile(t, s, "/memories/global/big.md", content)

	got, err := s.View("/memories/global/big.md", nil)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if !strings.HasSuffix(got, truncateFileNote) {
		t.Fatalf("truncated output does not end with %q", truncateFileNote)
	}
	if n := len([]rune(got)); n > MaxOutput+1+len([]rune(truncateFileNote)) {
		t.Fatalf("truncated output has %d runes, want <= %d", n, MaxOutput+1+len([]rune(truncateFileNote)))
	}
}

func TestViewDirectoryDepthAndFiltering(t *testing.T) {
	s, _, root := newStore(t)
	createFile(t, s, "/memories/global/top.md", "a")
	createFile(t, s, "/memories/global/sub/level2.md", "bb")
	createFile(t, s, "/memories/global/sub/deep/level3.md", "ccc")

	header := "Here're the files and directories up to 2 levels deep in /memories/global, excluding hidden items and node_modules:"
	want := header + "\n" +
		"6B\t/memories/global\n" +
		"5B\t/memories/global/sub\n" +
		"3B\t/memories/global/sub/deep\n" +
		"2B\t/memories/global/sub/level2.md\n" +
		"1B\t/memories/global/top.md"
	got, err := s.View("/memories/global", nil)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if got != want {
		t.Fatalf("View = %q, want %q", got, want)
	}
	if strings.Contains(got, "level3.md") {
		t.Fatalf("View listed a level-3 file: %q", got)
	}

	global := filepath.Join(root, "global")
	if err := os.MkdirAll(filepath.Join(global, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, "node_modules", "n.md"), []byte("node"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, ".hidden"), []byte("hidden"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(global, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, ".git", "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = s.View("/memories/global", nil)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if got != want {
		t.Fatalf("View with hidden entries = %q, want %q", got, want)
	}
}

func TestViewRootProjectLine(t *testing.T) {
	s, _, _ := newStore(t)
	createFile(t, s, "/memories/project/p.md", "x")
	got, err := s.View("/memories", nil)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if !strings.HasSuffix(got, "\n(project root: /work/proj)") {
		t.Fatalf("View(/memories) does not end with project root: %q", got)
	}
	if !strings.Contains(got, "\t/memories/project/p.md") {
		t.Fatalf("View(/memories) does not list project child: %q", got)
	}
}

func TestHumanSize(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0B"},
		{1023, "1023B"},
		{1024, "1.0K"},
		{4096, "4.0K"},
		{1258291, "1.2M"},
	}
	for _, tt := range tests {
		if got := humanSize(tt.n); got != tt.want {
			t.Errorf("humanSize(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestCreate(t *testing.T) {
	s, r, root := newStore(t)
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("store root exists before create")
	}

	got, err := s.Create("/memories/project/note.md", "hello")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := "File created successfully at: /memories/project/note.md"; got != want {
		t.Fatalf("Create = %q, want %q", got, want)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Fatalf("store root not created as a directory: %v", err)
	}
	if info, err := os.Stat(r.ProjectDir()); err != nil || !info.IsDir() {
		t.Fatalf("project scope not created as a directory: %v", err)
	}
	if got := readFile(t, filepath.Join(r.ProjectDir(), ".path")); got != "/work/proj\n" {
		t.Fatalf(".path = %q, want %q", got, "/work/proj\n")
	}
	if got := readFile(t, filepath.Join(r.ProjectDir(), "note.md")); got != "hello" {
		t.Fatalf("file = %q, want %q", got, "hello")
	}

	got, err = s.Create("/memories/project/note.md", "again")
	if err == nil {
		t.Fatalf("Create existing unexpectedly succeeded: %q", got)
	}
	if want := "Error: File /memories/project/note.md already exists"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}

	for _, scope := range []string{"/memories/global", "/memories/project"} {
		_, err := s.Create(scope, "x")
		want := fmt.Sprintf("Error: File %s already exists", scope)
		if err == nil || err.Error() != want {
			t.Fatalf("Create(%s) error = %v, want %q", scope, err, want)
		}
	}
	if _, err := s.Create("/memories", "x"); err != vpath.ErrOutsideScopes {
		t.Fatalf("Create(/memories) error = %v, want ErrOutsideScopes", err)
	}
}

func TestCreateLargeAndNestedAndAncestor(t *testing.T) {
	t.Run("too large", func(t *testing.T) {
		s, _, root := newStore(t)
		_, err := s.Create("/memories/global/big.md", strings.Repeat("x", MaxFileSize+1))
		if err == nil || err.Error() != errContentTooLarge {
			t.Fatalf("error = %v, want %q", err, errContentTooLarge)
		}
		if _, statErr := os.Stat(root); !os.IsNotExist(statErr) {
			t.Fatalf("failing create created the store root: %v", statErr)
		}
	})

	t.Run("nested directories", func(t *testing.T) {
		s, _, _ := newStore(t)
		got, err := s.Create("/memories/global/a/b/c.md", "deep")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if want := "File created successfully at: /memories/global/a/b/c.md"; got != want {
			t.Fatalf("Create = %q, want %q", got, want)
		}
	})

	t.Run("file ancestor", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/block", "x")
		_, err := s.Create("/memories/global/block/child.md", "y")
		if err == nil || err.Error() != "Error: failed to create /memories/global/block/child.md" {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestStrReplace(t *testing.T) {
	t.Run("success snippet", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "l1\nl2\nl3\nl4\nl5\nl6\n")
		got, err := s.StrReplace("/memories/global/f.md", "l3", "X")
		if err != nil {
			t.Fatalf("StrReplace: %v", err)
		}
		want := "The memory file has been edited.\n" + formattedLines([]string{"l1", "l2", "X", "l4", "l5", "l6"}, 1, 6)
		if got != want {
			t.Fatalf("StrReplace = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "f.md")); content != "l1\nl2\nX\nl4\nl5\nl6\n" {
			t.Fatalf("file = %q", content)
		}
	})

	t.Run("not found", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "abc")
		_, err := s.StrReplace("/memories/global/f.md", "zzz", "x")
		want := "No replacement was performed, old_str `zzz` did not appear verbatim in /memories/global/f.md."
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("multiple", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "a\nfoo\nb\nfoo\nc\n")
		_, err := s.StrReplace("/memories/global/f.md", "foo", "x")
		want := "No replacement was performed. Multiple occurrences of old_str `foo` in lines: 2, 4. Please ensure it is unique"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("delete with empty new_str", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "keep\nremove\n")
		got, err := s.StrReplace("/memories/global/f.md", "remove\n", "")
		if err != nil {
			t.Fatalf("StrReplace: %v", err)
		}
		want := "The memory file has been edited.\n" + formattedLines([]string{"keep"}, 1, 1)
		if got != want {
			t.Fatalf("StrReplace = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "f.md")); content != "keep\n" {
			t.Fatalf("file = %q, want %q", content, "keep\n")
		}
	})

	t.Run("missing", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, err := s.StrReplace("/memories/global/nope", "a", "b")
		want := "Error: The path /memories/global/nope does not exist. Please provide a valid path."
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("empty old_str", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "abc")
		_, err := s.StrReplace("/memories/global/f.md", "", "x")
		want := "No replacement was performed, old_str `` did not appear verbatim in /memories/global/f.md."
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
}

func TestInsert(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		line       int
		text       string
		want       string
		wantResult string
	}{
		{"at 0", "one\ntwo\nthree\n", 0, "zero\n", "zero\none\ntwo\nthree\n", "The file /memories/global/f.md has been edited."},
		{"middle", "one\ntwo\nthree\n", 2, "two-and-half\n", "one\ntwo\ntwo-and-half\nthree\n", "The file /memories/global/f.md has been edited."},
		{"at end", "one\ntwo\nthree\n", 3, "four\n", "one\ntwo\nthree\nfour\n", "The file /memories/global/f.md has been edited."},
		{"trailing newlines", "a\nb\n", 1, "X\n\n", "a\nX\n\nb\n", "The file /memories/global/f.md has been edited."},
		{"empty file", "", 0, "first\n", "first\n", "The file /memories/global/f.md has been edited."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, r, _ := newStore(t)
			createFile(t, s, "/memories/global/f.md", tt.content)
			got, err := s.Insert("/memories/global/f.md", tt.line, tt.text)
			if err != nil {
				t.Fatalf("Insert: %v", err)
			}
			if got != tt.wantResult {
				t.Fatalf("Insert = %q, want %q", got, tt.wantResult)
			}
			if content := readFile(t, filepath.Join(r.GlobalDir(), "f.md")); content != tt.want {
				t.Fatalf("file = %q, want %q", content, tt.want)
			}
		})
	}

	t.Run("CRLF", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "a\r\nb\r\n")
		if _, err := s.Insert("/memories/global/f.md", 1, "x\n"); err != nil {
			t.Fatalf("Insert: %v", err)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "f.md")); content != "a\r\nx\r\nb\r\n" {
			t.Fatalf("file = %q, want %q", content, "a\r\nx\r\nb\r\n")
		}
	})

	t.Run("invalid line", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "a\nb\nc\n")
		for _, line := range []int{-1, 4} {
			_, err := s.Insert("/memories/global/f.md", line, "x")
			want := fmt.Sprintf("Error: Invalid `insert_line` parameter: %d. It should be within the range of lines of the file: [0, 3]", line)
			if err == nil || err.Error() != want {
				t.Fatalf("line %d: error = %v, want %q", line, err, want)
			}
		}
	})

	t.Run("missing", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, err := s.Insert("/memories/global/nope", 0, "x")
		want := "Error: The path /memories/global/nope does not exist"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
}

func TestDelete(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/f.md", "x")
		got, err := s.Delete("/memories/global/f.md")
		if err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if want := "Successfully deleted /memories/global/f.md"; got != want {
			t.Fatalf("Delete = %q, want %q", got, want)
		}
		if _, err := os.Stat(filepath.Join(r.GlobalDir(), "f.md")); !os.IsNotExist(err) {
			t.Fatalf("file still exists: %v", err)
		}
	})

	t.Run("directory recursive", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/d/a/b.md", "x")
		got, err := s.Delete("/memories/global/d")
		if err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if want := "Successfully deleted /memories/global/d"; got != want {
			t.Fatalf("Delete = %q, want %q", got, want)
		}
		if _, err := os.Stat(filepath.Join(r.GlobalDir(), "d")); !os.IsNotExist(err) {
			t.Fatalf("directory still exists: %v", err)
		}
	})

	t.Run("missing", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, err := s.Delete("/memories/global/nope")
		want := "Error: The path /memories/global/nope does not exist"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("protected", func(t *testing.T) {
		s, _, _ := newStore(t)
		for _, path := range []string{"/memories", "/memories/global", "/memories/project"} {
			_, err := s.Delete(path)
			want := fmt.Sprintf("Error: cannot delete %s", path)
			if err == nil || err.Error() != want {
				t.Fatalf("Delete(%s) error = %v, want %q", path, err, want)
			}
		}
	})
}

func TestRename(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/a.md", "x")
		got, err := s.Rename("/memories/global/a.md", "/memories/global/b.md")
		if err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if want := "Successfully renamed /memories/global/a.md to /memories/global/b.md"; got != want {
			t.Fatalf("Rename = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "b.md")); content != "x" {
			t.Fatalf("file = %q, want %q", content, "x")
		}
	})

	t.Run("directory", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/d/a.md", "x")
		got, err := s.Rename("/memories/global/d", "/memories/global/e")
		if err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if want := "Successfully renamed /memories/global/d to /memories/global/e"; got != want {
			t.Fatalf("Rename = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "e", "a.md")); content != "x" {
			t.Fatalf("file = %q, want %q", content, "x")
		}
	})

	t.Run("cross scope global to project", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/global/promote.md", "x")
		got, err := s.Rename("/memories/global/promote.md", "/memories/project/promoted.md")
		if err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if want := "Successfully renamed /memories/global/promote.md to /memories/project/promoted.md"; got != want {
			t.Fatalf("Rename = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.ProjectDir(), "promoted.md")); content != "x" {
			t.Fatalf("file = %q, want %q", content, "x")
		}
		if got := readFile(t, filepath.Join(r.ProjectDir(), ".path")); got != "/work/proj\n" {
			t.Fatalf(".path = %q, want %q", got, "/work/proj\n")
		}
	})

	t.Run("cross scope project to global", func(t *testing.T) {
		s, r, _ := newStore(t)
		createFile(t, s, "/memories/project/demote.md", "x")
		got, err := s.Rename("/memories/project/demote.md", "/memories/global/demoted.md")
		if err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if want := "Successfully renamed /memories/project/demote.md to /memories/global/demoted.md"; got != want {
			t.Fatalf("Rename = %q, want %q", got, want)
		}
		if content := readFile(t, filepath.Join(r.GlobalDir(), "demoted.md")); content != "x" {
			t.Fatalf("file = %q, want %q", content, "x")
		}
	})

	t.Run("missing source", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, err := s.Rename("/memories/global/nope", "/memories/global/b")
		want := "Error: The path /memories/global/nope does not exist"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("existing destination", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/a", "a")
		createFile(t, s, "/memories/global/b", "b")
		_, err := s.Rename("/memories/global/a", "/memories/global/b")
		want := "Error: The destination /memories/global/b already exists"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("protected", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/a", "a")
		_, err := s.Rename("/memories/global", "/memories/global/x")
		if want := "Error: cannot rename /memories/global"; err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		_, err = s.Rename("/memories/global/a", "/memories/global")
		if want := "Error: cannot rename to /memories/global"; err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		_, err = s.Rename("/memories", "/memories/global/x")
		if want := "Error: cannot rename /memories"; err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("into itself", func(t *testing.T) {
		s, _, _ := newStore(t)
		createFile(t, s, "/memories/global/d/a", "a")
		_, err := s.Rename("/memories/global/d", "/memories/global/d/sub")
		want := "Error: cannot move /memories/global/d into itself"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
}

func TestCheckProjectCollision(t *testing.T) {
	s, r, _ := newStore(t)
	if err := os.MkdirAll(r.ProjectDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	other := "/work/other"
	if err := os.WriteFile(filepath.Join(r.ProjectDir(), ".path"), []byte(other+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	want := fmt.Sprintf("Error: project memory directory projects/%s belongs to %s, not %s", r.ProjectKey, other, r.ProjectRoot)
	for _, call := range []func() (string, error){
		func() (string, error) { return s.View("/memories/project", nil) },
		func() (string, error) { return s.Create("/memories/project/x", "x") },
		func() (string, error) { return s.Delete("/memories/project/x") },
	} {
		_, err := call()
		if err == nil || err.Error() != want {
			t.Fatalf("project command error = %v, want %q", err, want)
		}
	}

	if _, err := s.Create("/memories/global/x", "x"); err != nil {
		t.Fatalf("global create failed under project collision: %v", err)
	}
}

func TestConcurrentCreateOnly(t *testing.T) {
	for _, tool := range []string{"memory", "plan"} {
		t.Run(tool, func(t *testing.T) {
			_, r, _ := newStore(t)
			path := "/memories/global/item.md"
			if tool == "plan" {
				path = "/memories/global/plans/item.md"
			}
			const writers = 16
			type result struct {
				text string
				err  error
			}
			start := make(chan struct{})
			results := make(chan result, writers)
			for i := range writers {
				go func() {
					s := New(r)
					text := fmt.Sprintf("contents %d", i)
					<-start
					var err error
					if tool == "plan" {
						_, err = s.PlanSave("global", "item", text, false)
					} else {
						_, err = s.Create(path, text)
					}
					results <- result{text, err}
				}()
			}
			close(start)
			var winner string
			successes := 0
			for range writers {
				res := <-results
				if res.err == nil {
					successes++
					winner = res.text
				} else if !strings.Contains(res.err.Error(), "already exists") {
					t.Errorf("unexpected error: %v", res.err)
				}
			}
			if successes != 1 {
				t.Fatalf("%d writers reported success, want 1", successes)
			}
			target, err := r.Resolve(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, target.Real); got != winner {
				t.Errorf("file = %q, want %q", got, winner)
			}
			entries, err := os.ReadDir(filepath.Dir(target.Real))
			if err != nil || len(entries) != 1 {
				t.Errorf("destination directory should only contain the final file: %v, %v", entries, err)
			}
		})
	}
}

func TestPlanDeleteRejectsSymlink(t *testing.T) {
	s, r, _ := newStore(t)
	if _, err := s.PlanSave("global", "target", "plan", false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.GlobalDir(), "plans")
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink("target.md", link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PlanDelete("global", "link"); err == nil {
		t.Fatal("plan delete accepted a symlink")
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "target.md")); got != "plan" {
		t.Errorf("target = %q, want the original plan", got)
	}
}

func TestNoTempFilesLeft(t *testing.T) {
	s, _, root := newStore(t)
	createFile(t, s, "/memories/project/f.md", "a\nb\nc\n")
	if _, err := s.StrReplace("/memories/project/f.md", "b", "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Insert("/memories/project/f.md", 1, "x\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rename("/memories/project/f.md", "/memories/global/g.md"); err != nil {
		t.Fatal(err)
	}

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(d.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNotText(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, "/memories/global/placeholder", "x")
	file := filepath.Join(r.GlobalDir(), "binary.md")
	if err := os.WriteFile(file, []byte{0xff, 0xfe}, 0o600); err != nil {
		t.Fatal(err)
	}
	want := "Error: /memories/global/binary.md is not a text file"
	if _, err := s.View("/memories/global/binary.md", nil); err == nil || err.Error() != want {
		t.Fatalf("View error = %v, want %q", err, want)
	}
	if _, err := s.StrReplace("/memories/global/binary.md", "a", "b"); err == nil || err.Error() != want {
		t.Fatalf("StrReplace error = %v, want %q", err, want)
	}
	if _, err := s.Insert("/memories/global/binary.md", 0, "a"); err == nil || err.Error() != want {
		t.Fatalf("Insert error = %v, want %q", err, want)
	}

	withNUL := filepath.Join(r.GlobalDir(), "nul.md")
	if err := os.WriteFile(withNUL, []byte{'a', 0, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	wantNUL := "Error: /memories/global/nul.md is not a text file"
	if _, err := s.View("/memories/global/nul.md", nil); err == nil || err.Error() != wantNUL {
		t.Fatalf("View NUL error = %v, want %q", err, wantNUL)
	}
}

func TestModePreserved(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, "/memories/global/f.md", "a\nb\n")
	file := filepath.Join(r.GlobalDir(), "f.md")
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StrReplace("/memories/global/f.md", "a", "A"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want %o", got, 0o600)
	}
}
