package resolve

import (
	"os"
	"path/filepath"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestStoreRoot(t *testing.T) {
	t.Run("MEMCP_DIR set", func(t *testing.T) {
		dir := t.TempDir()
		got, err := StoreRoot(env(map[string]string{"MEMCP_DIR": dir}))
		if err != nil {
			t.Fatalf("StoreRoot: %v", err)
		}
		if got != dir {
			t.Fatalf("got %q, want %q", got, dir)
		}
	})

	t.Run("relative MEMCP_DIR rejected", func(t *testing.T) {
		if _, err := StoreRoot(env(map[string]string{"MEMCP_DIR": "relative/store"})); err == nil {
			t.Fatal("expected an error for a relative MEMCP_DIR")
		}
	})

	t.Run("XDG_DATA_HOME set", func(t *testing.T) {
		xdg := t.TempDir()
		got, err := StoreRoot(env(map[string]string{"XDG_DATA_HOME": xdg, "HOME": "/ignored"}))
		if err != nil {
			t.Fatalf("StoreRoot: %v", err)
		}
		want := filepath.Join(xdg, Name)
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("relative XDG_DATA_HOME ignored", func(t *testing.T) {
		home := t.TempDir()
		got, err := StoreRoot(env(map[string]string{"XDG_DATA_HOME": "relative/data", "HOME": home}))
		if err != nil {
			t.Fatalf("StoreRoot: %v", err)
		}
		want := filepath.Join(home, ".local", "share", Name)
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("HOME empty and no overrides", func(t *testing.T) {
		if _, err := StoreRoot(env(map[string]string{})); err == nil {
			t.Fatal("expected an error when HOME is empty")
		}
	})

	t.Run("root is an existing regular file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := StoreRoot(env(map[string]string{"MEMCP_DIR": file})); err == nil {
			t.Fatal("expected an error when the root is a regular file")
		}
	})

	t.Run("missing root is ok", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "missing", "store")
		got, err := StoreRoot(env(map[string]string{"MEMCP_DIR": root}))
		if err != nil {
			t.Fatalf("StoreRoot: %v", err)
		}
		if got != root {
			t.Fatalf("got %q, want %q", got, root)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("StoreRoot created the root: %v", err)
		}
	})
}

func TestProjectInput(t *testing.T) {
	t.Run("MEMCP_PROJECT set", func(t *testing.T) {
		project := t.TempDir()
		got, err := ProjectInput(env(map[string]string{"MEMCP_PROJECT": project}), func() (string, error) {
			return "/wrong", nil
		})
		if err != nil {
			t.Fatalf("ProjectInput: %v", err)
		}
		if got != project {
			t.Fatalf("got %q, want %q", got, project)
		}
	})

	t.Run("working directory fallback", func(t *testing.T) {
		got, err := ProjectInput(env(nil), func() (string, error) {
			return "/work/dir", nil
		})
		if err != nil {
			t.Fatalf("ProjectInput: %v", err)
		}
		if got != "/work/dir" {
			t.Fatalf("got %q, want %q", got, "/work/dir")
		}
	})

	t.Run("relative MEMCP_PROJECT rejected", func(t *testing.T) {
		if _, err := ProjectInput(env(map[string]string{"MEMCP_PROJECT": "relative"}), func() (string, error) {
			return "/work/dir", nil
		}); err == nil {
			t.Fatal("expected an error for a relative MEMCP_PROJECT")
		}
	})
}

func TestProjectRoot(t *testing.T) {
	t.Run("cwd in a repo subdirectory", func(t *testing.T) {
		repo := t.TempDir()
		sub := filepath.Join(repo, "a", "b")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}

		got, err := ProjectRoot(sub)
		if err != nil {
			t.Fatalf("ProjectRoot: %v", err)
		}
		want, err := filepath.EvalSymlinks(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run(".git is a file (worktree)", func(t *testing.T) {
		repo := t.TempDir()
		sub := filepath.Join(repo, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		got, err := ProjectRoot(sub)
		if err != nil {
			t.Fatalf("ProjectRoot: %v", err)
		}
		want, err := filepath.EvalSymlinks(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("no repo returns the input", func(t *testing.T) {
		dir := t.TempDir()
		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ProjectRoot(dir)
		if err != nil {
			t.Fatalf("ProjectRoot: %v", err)
		}
		if got != want {
			t.Skipf("an ancestor of %q contains .git; got %q", dir, got)
		}
	})

	t.Run("symlinked cwd resolves to the target repo", func(t *testing.T) {
		repo := t.TempDir()
		sub := filepath.Join(repo, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(sub, link); err != nil {
			t.Fatal(err)
		}

		got, err := ProjectRoot(link)
		if err != nil {
			t.Fatalf("ProjectRoot: %v", err)
		}
		want, err := filepath.EvalSymlinks(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestEncode(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"/home/u/src/foo", "-home-u-src-foo"},
		{"/", "-"},
		{"a_b.c", "a-b-c"},
		{"héllo", "h--llo"},
		{"aé/b", "a---b"},
	}
	for _, tt := range tests {
		if got := Encode(tt.in); got != tt.want {
			t.Errorf("Encode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
