// Package vpath maps virtual /memories paths to real filesystem paths and
// validates them before any filesystem access.
package vpath

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Scope identifies which part of the store a virtual path belongs to.
type Scope int

const (
	ScopeRoot Scope = iota // "/memories" itself
	ScopeGlobal
	ScopeProject
)

// ErrOutsideScopes is returned for paths under /memories that are neither
// /memories/global nor /memories/project.
var ErrOutsideScopes = errors.New("Error: paths must be under /memories/global or /memories/project")

// ErrNoProject is returned for project paths when the session has no project.
var ErrNoProject = errors.New("Error: no project in this session; only /memories/global is available")

// InvalidPath returns the standard validation error for v.
func InvalidPath(v string) error {
	return fmt.Errorf("Error: invalid path %s", v)
}

// Resolver maps virtual paths into a store rooted at Root for a project whose
// resolved root is ProjectRoot and whose encoded directory name is ProjectKey.
type Resolver struct {
	Root        string // store root (absolute, may not exist yet)
	ProjectRoot string // resolved project root
	ProjectKey  string // resolve.Encode(ProjectRoot)
}

// Target is the result of resolving a virtual path.
type Target struct {
	Virtual  string // the cleaned virtual path as given
	Scope    Scope
	ScopeDir string // Root/global or Root/projects/<key>; "" for ScopeRoot
	Real     string // real path; "" for ScopeRoot
	Rel      string // path relative to ScopeDir; "" for the scope dir or ScopeRoot
}

// IsProtected reports whether t is one of the three roots that cannot be
// deleted or renamed.
func (t Target) IsProtected() bool {
	if t.Scope == ScopeRoot {
		return true
	}
	return t.Rel == ""
}

// GlobalDir returns the real global scope directory.
func (r *Resolver) GlobalDir() string {
	return filepath.Join(r.Root, "global")
}

// HasProject reports whether the resolver has a project scope. Without one,
// ProjectDir must not be used: it would name the parent of every project.
func (r *Resolver) HasProject() bool {
	return r.ProjectKey != ""
}

// ProjectDir returns the real project scope directory.
func (r *Resolver) ProjectDir() string {
	return filepath.Join(r.Root, "projects", r.ProjectKey)
}

// Resolve validates v and maps it to a real path. It performs no writes and
// does not call CheckProject.
func (r *Resolver) Resolve(v string) (Target, error) {
	// 1. Reject empty, NUL, backslashes and encoded traversal/dot/separator bytes.
	if v == "" || strings.ContainsRune(v, '\x00') || strings.Contains(v, `\`) {
		return Target{}, InvalidPath(v)
	}
	lower := strings.ToLower(v)
	for _, bad := range []string{"%2e", "%2f", "%5c", "%25"} {
		if strings.Contains(lower, bad) {
			return Target{}, InvalidPath(v)
		}
	}

	// 2. Require /memories, allowing and stripping one trailing slash.
	s := v
	if strings.HasSuffix(s, "/") {
		s = strings.TrimSuffix(s, "/")
	}
	if s != "/memories" && !strings.HasPrefix(s, "/memories/") {
		return Target{}, InvalidPath(v)
	}
	if s == "/memories" {
		return Target{Virtual: "/memories", Scope: ScopeRoot}, nil
	}

	segments := strings.Split(strings.TrimPrefix(s, "/memories/"), "/")

	// 3. Reject empty, dot, dot-dot and hidden segments.
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return Target{}, InvalidPath(v)
		}
	}

	// 4. The first segment selects the scope.
	var scope Scope
	var scopeDir string
	switch segments[0] {
	case "global":
		scope = ScopeGlobal
		scopeDir = r.GlobalDir()
	case "project":
		if !r.HasProject() {
			return Target{}, ErrNoProject
		}
		scope = ScopeProject
		scopeDir = r.ProjectDir()
	default:
		return Target{}, ErrOutsideScopes
	}

	// 5. Map into the scope and verify lexical containment.
	rest := segments[1:]
	real := filepath.Clean(filepath.Join(append([]string{scopeDir}, rest...)...))
	rel, err := filepath.Rel(scopeDir, real)
	if err != nil || escapes(rel) {
		return Target{}, InvalidPath(v)
	}
	if rel == "." {
		rel = ""
	}

	virtual := "/memories/" + segments[0]
	if len(rest) > 0 {
		virtual += "/" + strings.Join(rest, "/")
	}

	target := Target{
		Virtual:  virtual,
		Scope:    scope,
		ScopeDir: scopeDir,
		Real:     real,
		Rel:      filepath.FromSlash(rel),
	}

	// 6. Reject symlinks that lead outside the store. Only ancestors that are
	// lexically inside Root need resolving; if the store does not exist yet the
	// deepest existing ancestor is above Root and is therefore safe.
	if err := r.checkSymlinks(real, v); err != nil {
		return Target{}, err
	}

	return target, nil
}

// CheckProject implements the collision guard from PLAN §4.5.
func (r *Resolver) CheckProject() error {
	if !r.HasProject() {
		return ErrNoProject
	}
	root, err := os.OpenRoot(r.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Error: %w", err)
	}
	defer root.Close()
	owner, err := ReadProjectPath(root, r.ProjectKey)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Error: %w", err)
	}
	if owner != r.ProjectRoot {
		return fmt.Errorf("Error: project memory directory projects/%s belongs to %s, not %s", r.ProjectKey, owner, r.ProjectRoot)
	}
	return nil
}

// ReadProjectPath reads the recorded project root from a store directory key.
// A missing record returns an error matching os.ErrNotExist.
func ReadProjectPath(root *os.Root, key string) (string, error) {
	const maxSize = 4096
	name := filepath.Join("projects", key, ".path")
	invalid := func() error { return fmt.Errorf("invalid project metadata for %s", key) }
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return "", invalid()
	}

	// Do not block if the file is replaced with a FIFO between Lstat and open.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return "", invalid()
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return "", err
	}
	owner := strings.TrimSuffix(string(data), "\n")
	if len(data) > maxSize || strings.ContainsRune(owner, 0) || !filepath.IsAbs(owner) || filepath.Clean(owner) != owner {
		return "", invalid()
	}
	return owner, nil
}

func (r *Resolver) checkSymlinks(real, virtual string) error {
	ancestor := real
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			break
		}
		// Any failure here (including ENOTDIR from a non-directory path
		// component) means this is not an existing ancestor. Walk upward to
		// find the deepest one; a component that exists will be Lstat'ed on
		// the next iteration.
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return fmt.Errorf("Error: %w", err)
		}
		ancestor = parent
	}

	// The store root itself does not exist: the ancestor is above it.
	if !within(r.Root, ancestor) {
		return nil
	}

	resolvedAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return fmt.Errorf("Error: %w", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(r.Root)
	if err != nil {
		return fmt.Errorf("Error: %w", err)
	}
	if !within(resolvedRoot, resolvedAncestor) {
		return InvalidPath(virtual)
	}
	return nil
}

// within reports whether path is root or lexically inside root.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || !escapes(rel)
}

// escapes reports whether a relative path leaves its base directory.
func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
}
