package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/vpath"
)

// OpenProject selects an existing named project or a checkout path. A checkout
// with no binding still gets a key so its memory can be created lazily.
func OpenProject(root, project string) (*Store, error) {
	var r *vpath.Resolver
	switch {
	case vpath.ValidProjectName(project):
		r = &vpath.Resolver{Root: root, ProjectKey: project}
	case filepath.IsAbs(project) && filepath.Clean(project) == project && !strings.ContainsRune(project, 0):
		r = vpath.NewResolver(root, project)
	default:
		return nil, fmt.Errorf("Error: project must be a clean absolute path or a valid project name, got %s", project)
	}
	if err := r.CheckProject(); err != nil {
		return nil, err
	}
	return New(r), nil
}

// CreateProject creates an empty named project without claiming any checkout.
func (s *Store) CreateProject(name string) (string, error) {
	if !vpath.ValidProjectName(name) {
		return "", fmt.Errorf("Error: invalid project name %q; use 1–64 letters, digits, '.', '_' or '-', starting with a letter or digit", name)
	}
	lock, err := s.lockStore(true)
	if err != nil {
		return "", failed("create project", name)
	}
	defer lock.Close()
	root, err := os.OpenRoot(s.R.Root)
	if err != nil {
		return "", failed("create project", name)
	}
	defer root.Close()
	if err := root.MkdirAll("projects", 0o700); err != nil {
		return "", failed("create project", name)
	}
	if err := root.Mkdir(filepath.Join("projects", name), 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("Error: project %s already exists", name)
		}
		return "", failed("create project", name)
	}
	return fmt.Sprintf("Created project %s", name), nil
}

// LinkProject binds the current checkout to project, or removes that binding
// when unlink is set. Both the conflict check and the write run under the lock.
func (s *Store) LinkProject(checkout, project string, unlink bool) (string, error) {
	if checkout == "" {
		return "", vpath.ErrNoProject
	}
	if !vpath.ValidProjectAlias(checkout) {
		return "", fmt.Errorf("Error: cannot record project path %q as an alias", checkout)
	}
	command := "link"
	if unlink {
		command = "unlink"
	}
	lock, err := s.lockStore(false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", failed(command, project)
	}
	if lock != nil {
		defer lock.Close()
	}
	missing := fmt.Errorf("Error: project %s does not exist", project)
	target, err := OpenProject(s.R.Root, project)
	if errors.Is(err, syscall.ENAMETOOLONG) {
		return "", missing
	}
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "", missing
	}
	root, err := os.OpenRoot(s.R.Root)
	if err != nil {
		return "", failed(command, project)
	}
	defer root.Close()
	key := target.R.ProjectKey
	targetDir := filepath.Join("projects", key)
	if target.R.ProjectRoot != "" {
		// OpenProject already requires a named project to exist, but a
		// checkout key can be selected before its directory is created.
		info, err := root.Lstat(targetDir)
		if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
			return "", missing
		}
		if err != nil {
			return "", failed(command, targetDir)
		}
	}
	paths, err := vpath.ReadProjectPaths(root, key)
	if err != nil {
		return "", fmt.Errorf("Error: %w", err)
	}
	if unlink {
		if !slices.Contains(paths, checkout) {
			return "", fmt.Errorf("Error: project path %s is not linked to %s", checkout, targetDir)
		}
		paths = slices.DeleteFunc(paths, func(path string) bool { return path == checkout })
	} else {
		bound, exists, err := vpath.ResolveProjectKey(root, checkout)
		if err != nil {
			return "", err
		}
		if exists {
			if bound == resolve.Encode(checkout) {
				dir := filepath.Join("projects", bound)
				if owner, err := vpath.ReadProjectPath(root, bound); err == nil {
					return "", fmt.Errorf("Error: %s already exists (belongs to %s); move or delete it before linking", dir, owner)
				}
				return "", fmt.Errorf("Error: %s already exists; move or delete it before linking", dir)
			}
			return "", fmt.Errorf("Error: project path %s is already linked to projects/%s", checkout, bound)
		}
		paths = append(paths, checkout)
	}
	text := strings.Join(paths, "\n")
	if text != "" {
		text += "\n"
	}
	if len(text) > vpath.MaxProjectPathsSize {
		return "", fmt.Errorf("Error: too many alias bytes for %s", targetDir)
	}
	if err := writeAtomic(filepath.Join(target.R.ProjectDir(), ".paths"), []byte(text), 0o600); err != nil {
		return "", failed(command, targetDir)
	}
	if unlink {
		return fmt.Sprintf("Unlinked %s from %s", checkout, targetDir), nil
	}
	return fmt.Sprintf("Linked %s to %s", checkout, targetDir), nil
}

// Projects lists named projects, recorded checkout roots, and their aliases.
func (s *Store) Projects() (string, error) {
	const empty = "No projects in the store."
	root, err := os.OpenRoot(s.R.Root)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return "", failed("list", "projects")
	}
	defer root.Close()
	entries, err := vpath.ProjectDirs(root)
	if err != nil {
		return "", failed("list", "projects")
	}
	var lines []string
	for _, e := range entries {
		key := e.Name()
		name := key
		named := vpath.ValidProjectName(key)
		if !named {
			owner, err := vpath.ReadProjectPath(root, key)
			if err != nil || resolve.Encode(owner) != key {
				continue
			}
			name = owner
		}
		paths, err := vpath.ReadProjectPaths(root, key)
		sort.Strings(paths)
		switch {
		case err != nil:
			name += " (invalid .paths)"
		case named && len(paths) == 0:
			name += " (no paths)"
		case named:
			name += ": " + strings.Join(paths, ", ")
		case len(paths) > 0:
			name += " (also: " + strings.Join(paths, ", ") + ")"
		}
		lines = append(lines, name)
	}
	if len(lines) == 0 {
		return empty, nil
	}
	sort.Strings(lines)
	return "Projects in the store:\n" + strings.Join(lines, "\n"), nil
}
