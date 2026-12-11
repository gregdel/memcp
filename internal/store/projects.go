package store

import (
	"errors"
	"os"
	"sort"
	"strings"
	"syscall"

	"github.com/gregdel/memcp/internal/resolve"
	"github.com/gregdel/memcp/internal/vpath"
)

// Projects lists the roots of every project with memory in the store, as
// recorded in each project directory's .path file.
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
	dir, err := root.OpenFile("projects", os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return "", failed("list", "projects")
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return "", failed("list", "projects")
	}
	var roots []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		owner, err := vpath.ReadProjectPath(root, e.Name())
		if err == nil && resolve.Encode(owner) == e.Name() {
			roots = append(roots, owner)
		}
	}
	if len(roots) == 0 {
		return empty, nil
	}
	sort.Strings(roots)
	return "Projects in the store:\n" + strings.Join(roots, "\n"), nil
}
