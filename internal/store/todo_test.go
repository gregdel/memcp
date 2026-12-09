package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	projectTodoPath = "/memories/project/todo.md"
	globalTodoPath  = "/memories/global/todo.md"
)

var fourHex = regexp.MustCompile(`^[0-9a-f]{4}$`)

func addedTodoID(t *testing.T, got, path, text string) string {
	t.Helper()
	_, id, _ := strings.Cut(got, " ")
	id, _, _ = strings.Cut(id, " ")
	if want := fmt.Sprintf("Added %s to %s: %s", id, path, text); !fourHex.MatchString(id) || got != want {
		t.Fatalf("add = %q, want Added {id} to %s: %s", got, path, text)
	}
	return id
}

func TestTodoListMissing(t *testing.T) {
	s, _, root := newStore(t)
	for _, createRoot := range []bool{false, true} {
		if createRoot {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.TodoList("project", false)
		if want := "Todos in " + projectTodoPath + " (0 open, 0 done):\n(none)"; err != nil || got != want {
			t.Fatalf("list = %q, %v; want %q", got, err, want)
		}
		if createRoot {
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("list populated the store root: %v, %v", entries, err)
			}
		} else if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("list created the store root: %v", err)
		}
	}
}

func TestTodoListMissingWithLock(t *testing.T) {
	s, _, root := newStore(t)
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.TodoList("project", false)
	if want := "Todos in " + projectTodoPath + " (0 open, 0 done):\n(none)"; err != nil || got != want {
		t.Fatalf("list = %q, %v; want %q", got, err, want)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != ".lock" {
		t.Fatalf("store contents = %v, %v; want only .lock", entries, err)
	}
}

func TestTodoAddToEmptyFile(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, globalTodoPath, "")
	got, err := s.TodoAdd("global", "first item")
	if err != nil {
		t.Fatal(err)
	}
	id := addedTodoID(t, got, globalTodoPath, "first item")
	if got, want := readFile(t, filepath.Join(r.GlobalDir(), "todo.md")), "# Todo\n\n- [ ] first item ^"+id+"\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestTodoCommands(t *testing.T) {
	s, r, root := newStore(t)
	file := filepath.Join(r.ProjectDir(), "todo.md")
	got, err := s.TodoAdd("project", " \tfirst item\n")
	if err != nil {
		t.Fatal(err)
	}
	first := addedTodoID(t, got, projectTodoPath, "first item")
	if got, want := readFile(t, file), "# Todo\n\n- [ ] first item ^"+first+"\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	if got, want := readFile(t, filepath.Join(r.ProjectDir(), ".path")), r.ProjectRoot+"\n"; got != want {
		t.Fatalf(".path = %q, want %q", got, want)
	}
	got, err = s.TodoAdd("project", "second item")
	if err != nil {
		t.Fatal(err)
	}
	second := addedTodoID(t, got, projectTodoPath, "second item")
	if first == second {
		t.Fatalf("duplicate id %q", first)
	}

	text, done := "  edited\r\n", true
	got, err = s.TodoUpdate("project", first, &text, &done)
	if want := "Updated " + first + " in " + projectTodoPath + ": [x] edited"; err != nil || got != want {
		t.Fatalf("update = %q, %v; want %q", got, err, want)
	}
	header := "Todos in " + projectTodoPath + " (1 open, 1 done):\n"
	got, err = s.TodoList("project", false)
	if want := header + second + " [ ] second item\n(use all=true to show done items)"; err != nil || got != want {
		t.Fatalf("list = %q, %v; want %q", got, err, want)
	}
	got, err = s.TodoList("project", true)
	if want := header + first + " [x] edited\n" + second + " [ ] second item"; err != nil || got != want {
		t.Fatalf("list all = %q, %v; want %q", got, err, want)
	}

	got, err = s.TodoRemove("project", second)
	if want := "Removed " + second + " from " + projectTodoPath + ": second item"; err != nil || got != want {
		t.Fatalf("remove = %q, %v; want %q", got, err, want)
	}
	got, err = s.TodoList("project", false)
	if want := "Todos in " + projectTodoPath + " (0 open, 1 done):\n(none)\n(use all=true to show done items)"; err != nil || got != want {
		t.Fatalf("list all done = %q, %v; want %q", got, err, want)
	}
	done = false
	got, err = s.TodoUpdate("project", first, nil, &done)
	if want := "Updated " + first + " in " + projectTodoPath + ": [ ] edited"; err != nil || got != want {
		t.Fatalf("reopen = %q, %v; want %q", got, err, want)
	}
	if got, want := readFile(t, file), "# Todo\n\n- [ ] edited ^"+first+"\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}

	info, err := os.Stat(filepath.Join(root, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("lock mode = %v, want regular file with mode 0600", info.Mode())
	}
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(d.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTodoPreservesHandEdits(t *testing.T) {
	s, r, _ := newStore(t)
	const leading = "# Heading\r\n\r\nProse with trailing spaces  \r\n"
	const ignored = "  - [x] nested ^aabb\r\n\tindented\r\n- [ ] \r\n"
	const sample = leading + "- [ ] assigned by tool  \r\n" + ignored +
		"- [X] keep first ^aabb\r\n- [ ] duplicate ^aabb\r\n- [ ] keep long id ^1234abcd\r\n"
	createFile(t, s, globalTodoPath, sample)
	file := filepath.Join(r.GlobalDir(), "todo.md")
	got, err := s.TodoList("global", true)
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`^Todos in /memories/global/todo\.md \(3 open, 1 done\):\n([0-9a-f]{4}) \[ \] assigned by tool\naabb \[x\] keep first\n([0-9a-f]{4}) \[ \] duplicate\n1234abcd \[ \] keep long id$`).FindStringSubmatch(got)
	if match == nil || match[1] == "aabb" || match[2] == "aabb" || match[1] == match[2] {
		t.Fatalf("normalized list = %q", got)
	}
	want := leading + "- [ ] assigned by tool ^" + match[1] + "\r\n" + ignored +
		"- [X] keep first ^aabb\r\n- [ ] duplicate ^" + match[2] + "\r\n- [ ] keep long id ^1234abcd\r\n"
	if got := readFile(t, file); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	if again, err := s.TodoList("global", true); err != nil || again != got {
		t.Fatalf("list after normalization = %q, %v; want %q", again, err, got)
	}
	added, err := s.TodoAdd("global", "new item")
	if err != nil {
		t.Fatal(err)
	}
	id := addedTodoID(t, added, globalTodoPath, "new item")
	want += "- [ ] new item ^" + id + "\r\n"
	if got := readFile(t, file); got != want {
		t.Fatalf("file after add = %q, want %q", got, want)
	}
}

func TestTodoHandEditedWhitespace(t *testing.T) {
	const header = "Todos in " + globalTodoPath
	for _, tt := range []struct {
		name     string
		content  string
		wantFile string
		wantList string
	}{
		{"after id", "- [ ] item ^abcd \t\r\n", "- [ ] item ^abcd\r\n", header + " (1 open, 0 done):\nabcd [ ] item"},
		{"blank text", "- [ ]  \t\n- [ ]  ^abcd\n", "- [ ]  \t\n- [ ]  ^abcd\n", header + " (0 open, 0 done):\n(none)"},
		{"stray carriage return", "- [ ] item ^abcd\r", "- [ ] item ^abcd\r", header + " (1 open, 0 done):\nabcd [ ] item"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, r, _ := newStore(t)
			createFile(t, s, globalTodoPath, tt.content)
			if got, err := s.TodoList("global", true); err != nil || got != tt.wantList {
				t.Fatalf("list = %q, %v; want %q", got, err, tt.wantList)
			}
			if got := readFile(t, filepath.Join(r.GlobalDir(), "todo.md")); got != tt.wantFile {
				t.Fatalf("file = %q, want %q", got, tt.wantFile)
			}
		})
	}
}

func TestTodoTrailingWhitespaceWithoutID(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, globalTodoPath, "- [ ] item \t\n")
	got, err := s.TodoList("global", false)
	if err != nil || !regexp.MustCompile(`^Todos in /memories/global/todo\.md \(1 open, 0 done\):\n[0-9a-f]{4} \[ \] item$`).MatchString(got) {
		t.Fatalf("list = %q, %v", got, err)
	}
	if got := readFile(t, filepath.Join(r.GlobalDir(), "todo.md")); !regexp.MustCompile(`^- \[ \] item \^[0-9a-f]{4}\n$`).MatchString(got) {
		t.Fatalf("file = %q", got)
	}
}

func TestTodoUpdateTextPreservesDoneMark(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, globalTodoPath, "- [X] before ^abcd\n")
	text := "after"
	got, err := s.TodoUpdate("global", "abcd", &text, nil)
	if want := "Updated abcd in " + globalTodoPath + ": [x] after"; err != nil || got != want {
		t.Fatalf("update = %q, %v; want %q", got, err, want)
	}
	if got, want := readFile(t, filepath.Join(r.GlobalDir(), "todo.md")), "- [X] after ^abcd\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestTodoRemoveLastItem(t *testing.T) {
	s, r, _ := newStore(t)
	file := filepath.Join(r.GlobalDir(), "todo.md")
	got, err := s.TodoAdd("global", "only item")
	if err != nil {
		t.Fatal(err)
	}
	id := addedTodoID(t, got, globalTodoPath, "only item")
	if _, err := s.TodoRemove("global", id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("todo file after removing the last item: %v", err)
	}

	const kept = "# Todo\n\nNotes.\n"
	createFile(t, s, globalTodoPath, kept+"- [ ] item ^abcd\n")
	if _, err := s.TodoRemove("global", "abcd"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, file); got != kept {
		t.Fatalf("file after remove = %q, want %q", got, kept)
	}
}

func TestTodoWithoutTrailingNewline(t *testing.T) {
	s, r, _ := newStore(t)
	const content = "# Heading\r\n- [X] keep ^abcd"
	createFile(t, s, globalTodoPath, content)
	file := filepath.Join(r.GlobalDir(), "todo.md")
	got, err := s.TodoAdd("global", "new item")
	if err != nil {
		t.Fatal(err)
	}
	id := addedTodoID(t, got, globalTodoPath, "new item")
	if got, want := readFile(t, file), content+"\r\n- [ ] new item ^"+id; got != want {
		t.Fatalf("file after add = %q, want %q", got, want)
	}
	if _, err := s.TodoRemove("global", id); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, file); got != content {
		t.Fatalf("file after remove = %q, want %q", got, content)
	}
}

func TestTodoErrors(t *testing.T) {
	s, r, _ := newStore(t)
	wantUnknown := "Error: no todo with id absent in " + projectTodoPath
	for _, exists := range []bool{false, true} {
		if exists {
			createFile(t, s, projectTodoPath, "- [ ] normalize me")
		}
		done := true
		if _, err := s.TodoUpdate("project", "absent", nil, &done); err == nil || err.Error() != wantUnknown {
			t.Fatalf("update error = %v, want %q", err, wantUnknown)
		}
		if _, err := s.TodoRemove("project", "absent"); err == nil || err.Error() != wantUnknown {
			t.Fatalf("remove error = %v, want %q", err, wantUnknown)
		}
	}
	if got := readFile(t, filepath.Join(r.ProjectDir(), "todo.md")); !regexp.MustCompile(`^- \[ \] normalize me \^[0-9a-f]{4}$`).MatchString(got) {
		t.Fatalf("file after unknown id = %q", got)
	}
	if _, err := s.TodoList("bogus", false); err == nil || err.Error() != "Error: scope must be project or global" {
		t.Fatalf("invalid scope error = %v", err)
	}
	const notOneLine = "Error: todo text must be a single non-empty line"
	for text, want := range map[string]string{
		"":                      notOneLine,
		" \t ":                  notOneLine,
		"x\ny":                  notOneLine,
		"x\ry":                  notOneLine,
		"x\x00y":                notOneLine,
		"ends in an id ^0a1b  ": "Error: todo text must not end with an id such as ` ^a3f2`",
	} {
		if _, err := s.TodoAdd("global", text); err == nil || err.Error() != want {
			t.Errorf("add %q error = %v, want %q", text, err, want)
		}
		if _, err := s.TodoUpdate("global", "abcd", &text, nil); err == nil || err.Error() != want {
			t.Errorf("update %q error = %v, want %q", text, err, want)
		}
	}
	createFile(t, s, globalTodoPath, "\xff\x00")
	if _, err := s.TodoList("global", false); err == nil || err.Error() != "Error: /memories/global/todo.md is not a text file" {
		t.Fatalf("non-text file error = %v", err)
	}
}

func TestTodoSizeCap(t *testing.T) {
	s, r, root := newStore(t)
	maxText := strings.Repeat("x", MaxFileSize-len("# Todo\n\n- [ ]  ^abcd\n"))
	if _, err := s.TodoAdd("global", maxText+"x"); err == nil || err.Error() != errContentTooLarge {
		t.Fatalf("oversized add error = %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("oversized add created the store root: %v", err)
	}
	got, err := s.TodoAdd("global", maxText)
	if err != nil {
		t.Fatal(err)
	}
	id := addedTodoID(t, got, globalTodoPath, maxText)
	file := filepath.Join(r.GlobalDir(), "todo.md")
	original := readFile(t, file)
	if len(original) != MaxFileSize {
		t.Fatalf("file size = %d, want %d", len(original), MaxFileSize)
	}
	if _, err := s.TodoAdd("global", "another"); err == nil || err.Error() != errContentTooLarge {
		t.Fatalf("add to full file error = %v", err)
	}
	tooLong := maxText + "x"
	if _, err := s.TodoUpdate("global", id, &tooLong, nil); err == nil || err.Error() != errContentTooLarge {
		t.Fatalf("oversized update error = %v", err)
	}
	if got := readFile(t, file); got != original {
		t.Fatal("oversized write changed the file")
	}
	createFile(t, s, projectTodoPath, "- [ ] x\n"+strings.Repeat("x", MaxFileSize-len("- [ ] x\n")))
	if _, err := s.TodoList("project", false); err == nil || err.Error() != errContentTooLarge {
		t.Fatalf("oversized normalization error = %v", err)
	}
}

func TestTodoScopesAndCollision(t *testing.T) {
	s, r, _ := newStore(t)
	createFile(t, s, projectTodoPath, "- [ ] project only ^abcd\n")
	createFile(t, s, globalTodoPath, "- [ ] global only ^abcd\n")
	for _, scope := range []string{"project", "global"} {
		got, err := s.TodoList(scope, false)
		if want := fmt.Sprintf("Todos in /memories/%s/todo.md (1 open, 0 done):\nabcd [ ] %s only", scope, scope); err != nil || got != want {
			t.Fatalf("list %s = %q, %v; want %q", scope, got, err, want)
		}
	}
	if err := os.WriteFile(filepath.Join(r.ProjectDir(), ".path"), []byte("/work/other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("Error: project memory directory projects/%s belongs to /work/other, not %s", r.ProjectKey, r.ProjectRoot)
	if _, err := s.TodoList("project", false); err == nil || err.Error() != want {
		t.Fatalf("collision error = %v, want %q", err, want)
	}
	if _, err := s.TodoAdd("project", "no"); err == nil || err.Error() != want {
		t.Fatalf("add collision error = %v, want %q", err, want)
	}
	if _, err := s.TodoRemove("global", "abcd"); err != nil {
		t.Fatalf("global remove under project collision: %v", err)
	}
}

func TestTodoConcurrentAdds(t *testing.T) {
	_, r, _ := newStore(t)
	const n = 32
	start := make(chan struct{})
	errs := make(chan error, n)
	for i := range n {
		go func() {
			<-start
			_, err := New(r).TodoAdd("project", fmt.Sprintf("item %d", i))
			errs <- err
		}()
	}
	close(start)
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("concurrent add: %v", err)
		}
	}
	// Inspect the raw file so list can't hide any duplicate IDs by normalizing them.
	content := readFile(t, filepath.Join(r.ProjectDir(), "todo.md"))
	ids := make(map[string]bool)
	for _, m := range regexp.MustCompile(`(?m)^- \[ \] item [0-9]+ \^([0-9a-f]{4})$`).FindAllStringSubmatch(content, -1) {
		if ids[m[1]] {
			t.Fatalf("duplicate id %s", m[1])
		}
		ids[m[1]] = true
	}
	if len(ids) != n {
		t.Fatalf("got %d additions, want %d", len(ids), n)
	}
}
