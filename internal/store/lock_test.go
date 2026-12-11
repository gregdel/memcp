package store

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gregdel/memcp/internal/vpath"
)

func TestConcurrentEditsAcrossProcesses(t *testing.T) {
	const edits = 48
	if role := os.Getenv("MEMCP_TEST_LOCK_WRITER"); role != "" {
		s := New(&vpath.Resolver{Root: os.Getenv("MEMCP_TEST_LOCK_ROOT")})
		fmt.Println("ready")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		if role == "todo" {
			if _, err := s.TodoList("global", false); err != nil {
				t.Fatal(err)
			}
		}
		for i := range edits {
			switch role {
			case "memory":
				before := fmt.Sprintf("draft-%02d", i)
				if _, err := s.Insert(globalTodoPath, 0, before); err != nil {
					t.Fatal(err)
				}
				if _, err := s.StrReplace(globalTodoPath, before, fmt.Sprintf("memory-%02d", i)); err != nil {
					t.Fatal(err)
				}
			case "todo":
				if _, err := s.TodoAdd("global", fmt.Sprintf("todo-%02d", i)); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatalf("unexpected writer %q", role)
			}
		}
		return
	}

	s, r, root := newStore(t)
	createFile(t, s, globalTodoPath, "- [ ] seed\n")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer release.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	type writer struct {
		role   string
		cmd    *exec.Cmd
		output *bufio.Reader
	}
	var writers []writer
	for _, role := range []string{"memory", "todo"} {
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestConcurrentEditsAcrossProcesses$")
		cmd.Env = append(os.Environ(), "MEMCP_TEST_LOCK_WRITER="+role, "MEMCP_TEST_LOCK_ROOT="+root)
		cmd.Stdin = gate
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		output := bufio.NewReader(stdout)
		if line, err := output.ReadString('\n'); err != nil || line != "ready\n" {
			t.Fatalf("%s writer startup: %q, %v", role, line, err)
		}
		writers = append(writers, writer{role, cmd, output})
	}
	// Both writers are waiting on stdin; EOF releases them together.
	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
	for _, w := range writers {
		out, readErr := io.ReadAll(w.output)
		if err := w.cmd.Wait(); err != nil || readErr != nil {
			t.Fatalf("%s writer: %v, %v\n%s", w.role, err, readErr, out)
		}
	}

	data := readFile(t, filepath.Join(r.GlobalDir(), "todo.md"))
	for i := range edits {
		for _, want := range []string{fmt.Sprintf("memory-%02d\n", i), fmt.Sprintf("- [ ] todo-%02d ^", i)} {
			if strings.Count(data, want) != 1 {
				t.Errorf("expected exactly one %q in final file", want)
			}
		}
	}
	if !strings.Contains(data, "- [ ] seed ^") {
		t.Error("seed item was not normalized")
	}
}

func TestMutationsRequireStoreLock(t *testing.T) {
	s, _, root := newStore(t)
	const path = "/memories/global/plans/note.md"
	createFile(t, s, path, "old")
	createFile(t, s, globalTodoPath, "- [ ] normalize me\n")
	lockPath := filepath.Join(root, ".lock")
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		call func() (string, error)
	}{
		{"create", func() (string, error) { return s.Create("/memories/global/other.md", "new") }},
		{"str_replace", func() (string, error) { return s.StrReplace(path, "old", "new") }},
		{"insert", func() (string, error) { return s.Insert(path, 0, "new") }},
		{"delete", func() (string, error) { return s.Delete(path) }},
		{"rename", func() (string, error) { return s.Rename(path, "/memories/global/renamed.md") }},
		{"plan save", func() (string, error) { return s.PlanSave("global", "note", "new", true) }},
		{"plan delete", func() (string, error) { return s.PlanDelete("global", "note") }},
		{"todo list", func() (string, error) { return s.TodoList("global", false) }},
	} {
		if result, err := tc.call(); err == nil {
			t.Errorf("%s succeeded without the lock: %s", tc.name, result)
		}
	}
	if got, err := s.View(path, nil); err != nil || !strings.HasSuffix(got, "\told") {
		t.Fatalf("view with unavailable lock = %q, %v; want original contents", got, err)
	}
}

func TestMissingSourceMutationsDoNotCreateStore(t *testing.T) {
	s, _, root := newStore(t)
	const path = "/memories/global/missing.md"
	for _, call := range []func() (string, error){
		func() (string, error) { return s.StrReplace(path, "old", "new") },
		func() (string, error) { return s.Insert(path, 0, "new") },
		func() (string, error) { return s.Delete(path) },
		func() (string, error) { return s.Rename(path, "/memories/global/new.md") },
		func() (string, error) { return s.PlanDelete("global", "missing") },
	} {
		if _, err := call(); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("expected missing source error, got %v", err)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("missing-source operations created the store: %v", err)
	}
}
