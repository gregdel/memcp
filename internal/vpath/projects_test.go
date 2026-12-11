package vpath

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/gregdel/memcp/internal/resolve"
)

func TestValidProjectName(t *testing.T) {
	for _, name := range []string{"a", "0", "A.b_9-", strings.Repeat("a", 64)} {
		if !ValidProjectName(name) {
			t.Errorf("valid name rejected: %q", name)
		}
	}
	for _, name := range []string{"", ".", "..", "-path-key", "_x", ".hidden", "a/b", "a\\b", "a b", "a\x00", "a\n", "é", strings.Repeat("a", 65)} {
		if ValidProjectName(name) {
			t.Errorf("invalid name accepted: %q", name)
		}
	}
}

func TestResolverProjectAliasPrecedence(t *testing.T) {
	const checkout, collision = "/work/proj-a", "/work/proj_a"
	root := t.TempDir()
	writeRecord := func(key, file, text string) {
		t.Helper()
		dir := filepath.Join(root, "projects", key)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRecord("notes", ".paths", checkout+"\n")
	r := NewResolver(root, checkout)
	if r.ProjectErr != nil || r.ProjectRoot != checkout || r.ProjectKey != "notes" {
		t.Fatalf("NewResolver = %+v", r)
	}
	if err := r.CheckProject(); err != nil {
		t.Fatalf("alias rejected: %v", err)
	}
	writeRecord("ideas", ".paths", checkout+"\n")
	r = NewResolver(root, checkout)
	if r.ProjectKey != "" || r.ProjectErr == nil || !strings.Contains(r.ProjectErr.Error(), "linked to more than one project") {
		t.Fatalf("ambiguous alias: %+v", r)
	}
	if _, err := r.Resolve("/memories/project"); err != r.ProjectErr {
		t.Errorf("Resolve project = %v, want %v", err, r.ProjectErr)
	}
	if err := r.CheckProject(); err != r.ProjectErr {
		t.Errorf("CheckProject = %v, want %v", err, r.ProjectErr)
	}
	if _, err := r.Resolve("/memories/global"); err != nil {
		t.Errorf("Resolve global = %v", err)
	}
	key := resolve.Encode(checkout)
	writeRecord(key, ".path", collision+"\n")
	r = NewResolver(root, checkout)
	if r.ProjectErr != nil || r.ProjectKey != key {
		t.Fatalf("native key did not take precedence: %+v", r)
	}
	if err := r.CheckProject(); err == nil || !strings.Contains(err.Error(), "belongs to "+collision) {
		t.Fatalf("native collision was not rejected: %v", err)
	}
}

func TestReadProjectPaths(t *testing.T) {
	dir := t.TempDir()
	const key = "notes"
	project := filepath.Join(dir, "projects", key)
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if got, err := ReadProjectPaths(root, key); len(got) != 0 || err != nil {
		t.Fatalf("missing .paths: %v, %v", got, err)
	}
	path := filepath.Join(project, ".paths")
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"empty", "", nil},
		{"valid", "/work/one\n/client/two spaces", []string{"/work/one", "/client/two spaces"}},
		{"relative", "/work/one\nrelative\n", nil},
		{"unclean", "/work/../bad\n", nil},
		{"nul", "/work/bad\x00\n", nil},
		{"blank line", "/work/one\n\n", nil},
		{"oversized", "/" + strings.Repeat("a", MaxProjectPathsSize), nil},
	} {
		if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadProjectPaths(root, key)
		if invalid := tc.name != "empty" && tc.want == nil; (err != nil) != invalid || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
	for _, makeFile := range []func() error{
		func() error { return os.Symlink(filepath.Join(dir, "missing"), path) },
		func() error { return os.Mkdir(path, 0o700) },
		func() error { return syscall.Mkfifo(path, 0o600) },
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := makeFile(); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadProjectPaths(root, key); err == nil {
			t.Errorf("accepted non-regular .paths")
		}
	}
}
