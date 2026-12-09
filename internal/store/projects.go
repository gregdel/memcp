package store

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Projects lists the roots of every project with memory in the store, as
// recorded in each project directory's .path file.
func (s *Store) Projects() (string, error) {
	entries, err := os.ReadDir(filepath.Join(s.R.Root, "projects"))
	if err != nil && !os.IsNotExist(err) {
		return "", failed("list", "projects")
	}
	var roots []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.R.Root, "projects", e.Name(), ".path"))
		if err != nil {
			continue
		}
		if root := strings.TrimSuffix(string(data), "\n"); root != "" {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		return "No projects in the store.", nil
	}
	sort.Strings(roots)
	return "Projects in the store:\n" + strings.Join(roots, "\n"), nil
}
