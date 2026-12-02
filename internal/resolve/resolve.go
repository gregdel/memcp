// Package resolve determines the memory store location and the project root/key.
package resolve

import (
	"fmt"
	"os"
	"path/filepath"
)

// Name is the store directory name used under the data directory.
// It is a placeholder for the final binary name.
const Name = "memcp"

// StoreRoot implements PLAN §2. It returns the absolute store root without
// creating it. getenv is os.Getenv in production and is injected for tests.
func StoreRoot(getenv func(string) string) (string, error) {
	var root string

	if dir := getenv("MEMCP_DIR"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("MEMCP_DIR must be an absolute path, got %q", dir)
		}
		root = dir
	} else if xdg := getenv("XDG_DATA_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		root = filepath.Join(xdg, Name)
	} else {
		home := getenv("HOME")
		if home == "" {
			return "", fmt.Errorf("cannot determine store root: HOME is empty and neither MEMCP_DIR nor an absolute XDG_DATA_HOME is set")
		}
		root = filepath.Join(home, ".local", "share", Name)
	}

	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("store root must be an absolute path, got %q", root)
	}

	info, err := os.Stat(root)
	switch {
	case err == nil:
		if !info.IsDir() {
			return "", fmt.Errorf("store root %q exists but is not a directory", root)
		}
	case os.IsNotExist(err):
		// A missing root is not an error; it is created lazily on first write.
	default:
		return "", fmt.Errorf("cannot stat store root %q: %w", root, err)
	}

	return root, nil
}

// ProjectInput returns MEMCP_PROJECT if set, otherwise the working directory.
// A relative MEMCP_PROJECT is an error.
func ProjectInput(getenv func(string) string, getwd func() (string, error)) (string, error) {
	if project := getenv("MEMCP_PROJECT"); project != "" {
		if !filepath.IsAbs(project) {
			return "", fmt.Errorf("MEMCP_PROJECT must be an absolute path, got %q", project)
		}
		return project, nil
	}

	wd, err := getwd()
	if err != nil {
		return "", fmt.Errorf("cannot determine working directory: %w", err)
	}
	return wd, nil
}

// ProjectRoot implements PLAN §4 steps 2-3: make the input absolute, resolve
// symlinks, then walk upward to the first directory containing a .git entry
// (directory, file, or anything else). If there is none, the resolved input
// path is its own project root.
func ProjectRoot(input string) (string, error) {
	abs, err := filepath.Abs(input)
	if err != nil {
		return "", fmt.Errorf("cannot make project path absolute: %w", err)
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("cannot resolve symlinks in project path %q: %w", abs, err)
	}

	dir := resolved
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("cannot inspect %q: %w", filepath.Join(dir, ".git"), err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return resolved, nil
}

// Encode turns an absolute project path into a single directory name, replacing
// every byte outside [A-Za-z0-9] with '-'. Multi-byte UTF-8 runes therefore
// produce one '-' per byte, matching Claude Code's encoding.
func Encode(root string) string {
	b := []byte(root)
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9':
		default:
			b[i] = '-'
		}
	}
	return string(b)
}
