package vpath

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/gregdel/memcp/internal/resolve"
)

const MaxProjectPathsSize = 4096

var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func ValidProjectName(name string) bool { return projectName.MatchString(name) }

func cleanAbsolute(path string) bool {
	return !strings.ContainsRune(path, 0) && filepath.IsAbs(path) && filepath.Clean(path) == path
}

// ValidProjectAlias reports whether path can be recorded on one .paths line.
func ValidProjectAlias(path string) bool {
	return cleanAbsolute(path) && !strings.ContainsRune(path, '\n')
}

// NewResolver selects the project for a client checkout, or none if it is empty.
// A lookup error leaves the project unresolved without disabling global memory.
func NewResolver(storeRoot, projectRoot string) *Resolver {
	r := &Resolver{Root: storeRoot, ProjectRoot: projectRoot}
	if projectRoot == "" {
		return r
	}
	root, err := os.OpenRoot(storeRoot)
	if errors.Is(err, os.ErrNotExist) {
		r.ProjectKey = resolve.Encode(projectRoot)
		return r
	}
	if err != nil {
		r.ProjectErr = fmt.Errorf("Error: %w", err)
		return r
	}
	defer root.Close()
	r.ProjectKey, _, r.ProjectErr = ResolveProjectKey(root, projectRoot)
	return r
}

// ResolveProjectKey looks up a nonempty client root. It also reports whether
// the key already exists (as the native key or the target of an alias).
func ResolveProjectKey(root *os.Root, projectRoot string) (key string, exists bool, err error) {
	native := resolve.Encode(projectRoot)
	if _, err := root.Lstat(filepath.Join("projects", native)); err == nil {
		return native, true, nil
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENAMETOOLONG) {
		return "", false, fmt.Errorf("Error: %w", err)
	}
	entries, err := ProjectDirs(root)
	if err != nil {
		return "", false, fmt.Errorf("Error: %w", err)
	}
	for _, entry := range entries {
		paths, err := ReadProjectPaths(root, entry.Name())
		if err != nil {
			return "", false, fmt.Errorf("Error: %w", err)
		}
		if slices.Contains(paths, projectRoot) {
			if key != "" {
				return "", false, fmt.Errorf("Error: project path %s is linked to more than one project", projectRoot)
			}
			key = entry.Name()
		}
	}
	if key != "" {
		return key, true, nil
	}
	return native, false, nil
}

// ProjectDirs reads candidate project directories without following entries
// that are symlinks. A missing projects directory is an empty store.
func ProjectDirs(root *os.Root) ([]os.DirEntry, error) {
	dir, err := root.OpenFile("projects", os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	return slices.DeleteFunc(entries, func(e os.DirEntry) bool {
		return !e.IsDir() || (!ValidProjectName(e.Name()) && !strings.HasPrefix(e.Name(), "-"))
	}), err
}

// UsesProjectPath reports whether the key uses the checkout's native .path
// record rather than a name or alias.
func (r *Resolver) UsesProjectPath() bool {
	return r.ProjectRoot != "" && r.ProjectKey == resolve.Encode(r.ProjectRoot)
}

// CheckProject guards against encoded key collisions and stale aliases.
func (r *Resolver) CheckProject() error {
	if r.ProjectErr != nil {
		return r.ProjectErr
	}
	if !r.HasProject() {
		return ErrNoProject
	}
	root, err := os.OpenRoot(r.Root)
	if err == nil {
		defer root.Close()
	}
	if r.ProjectRoot == "" {
		if err == nil {
			info, statErr := root.Lstat(filepath.Join("projects", r.ProjectKey))
			if statErr == nil && info.IsDir() {
				return nil
			}
			err = statErr
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Error: %w", err)
		}
		return fmt.Errorf("Error: unknown project %s; create it with create_project", r.ProjectKey)
	}
	native := r.UsesProjectPath()
	if errors.Is(err, os.ErrNotExist) && native {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Error: %w", err)
	}
	if !native {
		paths, err := ReadProjectPaths(root, r.ProjectKey)
		if err != nil {
			return fmt.Errorf("Error: %w", err)
		}
		if !slices.Contains(paths, r.ProjectRoot) {
			return fmt.Errorf("Error: project path %s is not linked to projects/%s", r.ProjectRoot, r.ProjectKey)
		}
		return nil
	}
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
	data, err := readProjectMetadata(root, key, ".path", 4096)
	if err != nil {
		return "", err
	}
	owner := strings.TrimSuffix(string(data), "\n")
	if !cleanAbsolute(owner) {
		return "", invalidMetadata(key, ".path")
	}
	return owner, nil
}

// ReadProjectPaths reads and validates all aliases. A missing or empty record
// means the project has no aliases.
func ReadProjectPaths(root *os.Root, key string) ([]string, error) {
	data, err := readProjectMetadata(root, key, ".paths", MaxProjectPathsSize)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || len(data) == 0 {
		return nil, err
	}
	paths := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for _, path := range paths {
		if !ValidProjectAlias(path) {
			return nil, invalidMetadata(key, ".paths")
		}
	}
	return paths, nil
}

func invalidMetadata(key, file string) error {
	if file == ".path" {
		return fmt.Errorf("invalid project metadata for %s", key)
	}
	return fmt.Errorf("invalid project metadata for %s (%s)", key, file)
}

func readProjectMetadata(root *os.Root, key, file string, maxSize int) ([]byte, error) {
	name := filepath.Join("projects", key, file)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(maxSize) {
		return nil, invalidMetadata(key, file)
	}

	// Do not follow a replacement symlink or block on a replacement FIFO.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// .paths may be atomically replaced by a cooperating writer; either
	// version is safe to read. Keep the identity check for the owner record.
	if !opened.Mode().IsRegular() || opened.Size() > int64(maxSize) || (file == ".path" && !os.SameFile(info, opened)) {
		return nil, invalidMetadata(key, file)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxSize)+1))
	if len(data) > maxSize {
		return nil, invalidMetadata(key, file)
	}
	return data, err
}
