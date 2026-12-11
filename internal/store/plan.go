package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

var planName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

func checkPlanScope(scope string) error {
	if scope != "project" && scope != "global" {
		return errors.New("Error: scope must be project or global")
	}
	return nil
}

// planPath returns the virtual path of plan name in scope.
func planPath(scope, name string) (string, error) {
	if err := checkPlanScope(scope); err != nil {
		return "", err
	}
	name = strings.TrimSuffix(name, ".md")
	if !planName.MatchString(name) {
		return "", fmt.Errorf("Error: invalid plan name %q; use letters, digits, '.', '_' and '-', e.g. sync-rework", name)
	}
	return "/memories/" + scope + "/plans/" + name + ".md", nil
}

// PlanSave writes plan name in scope, replacing an existing plan only if
// overwrite is set.
func (s *Store) PlanSave(scope, name, text string, overwrite bool) (string, error) {
	path, err := planPath(scope, name)
	if err != nil {
		return "", err
	}
	if _, err := s.resolve(path); err != nil {
		return "", err
	}
	if len(text) > MaxFileSize {
		return "", errors.New(errContentTooLarge)
	}
	lock, err := s.lockStore(true)
	if err != nil {
		return "", failed("save", path)
	}
	defer lock.Close()
	t, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(t.Real)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return "", fmt.Errorf("Error: %s is not a plan file", path)
	case err == nil && !overwrite:
		return "", fmt.Errorf("Error: plan %s already exists; pass overwrite: true to replace it", path)
	case err != nil && !os.IsNotExist(err):
		return "", failed("save", path)
	}
	if hasNonDirAncestor(t.Real, t.ScopeDir) {
		return "", failed("save", path)
	}
	if err := s.ensureScope(t); err != nil {
		return "", failed("save", path)
	}
	if err := os.MkdirAll(filepath.Dir(t.Real), 0o777); err != nil {
		return "", failed("save", path)
	}
	if err := publishAtomic(t.Real, []byte(text), 0o666, overwrite); err != nil {
		if !overwrite && errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("Error: plan %s already exists; pass overwrite: true to replace it", path)
		}
		return "", failed("save", path)
	}
	return fmt.Sprintf("Saved plan at %s", path), nil
}

// PlanList lists the plans in scope with their first line.
func (s *Store) PlanList(scope string) (string, error) {
	dir := "/memories/" + scope + "/plans"
	if err := checkPlanScope(scope); err != nil {
		return "", err
	}
	t, err := s.resolve(dir)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(t.Real)
	if err != nil && !os.IsNotExist(err) {
		return "", failed("list", dir)
	}
	var lines []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || !e.Type().IsRegular() || !planName.MatchString(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(t.Real, e.Name()))
		if err != nil {
			return "", failed("list", dir)
		}
		lines = append(lines, e.Name()+"\t"+planTitle(string(data)))
	}
	if len(lines) == 0 {
		return fmt.Sprintf("No plans in %s.", dir), nil
	}
	sort.Strings(lines)
	return fmt.Sprintf("Plans in %s (%d):\n%s", dir, len(lines), strings.Join(lines, "\n")), nil
}

// planTitle returns the first non-empty line of a plan, without heading marks.
func planTitle(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		if line != "" {
			if r := []rune(line); len(r) > 80 {
				line = string(r[:80]) + "…"
			}
			return line
		}
	}
	return "(empty)"
}

// PlanView renders plan name in scope, optionally only viewRange.
func (s *Store) PlanView(scope, name string, viewRange []int) (string, error) {
	path, err := planPath(scope, name)
	if err != nil {
		return "", err
	}
	return s.View(path, viewRange)
}

// PlanDelete removes plan name in scope.
func (s *Store) PlanDelete(scope, name string) (string, error) {
	path, err := planPath(scope, name)
	if err != nil {
		return "", err
	}
	t, lock, err := s.lockTarget("delete", path)
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "", fmt.Errorf(errMissing, path)
	}
	defer lock.Close()
	info, err := os.Lstat(t.Real)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf(errMissing, path)
	}
	if err != nil {
		return "", failed("delete", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("Error: %s is not a plan file", path)
	}
	// Unlink cannot remove a directory even if the entry changes after Lstat.
	if err := syscall.Unlink(t.Real); err != nil {
		return "", failed("delete", path)
	}
	return fmt.Sprintf("Successfully deleted %s", path), nil
}
