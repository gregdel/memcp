// Package store implements the memory commands as pure functions over a store
// directory. It has no MCP dependencies.
package store

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/gregdel/memcp/internal/vpath"
)

const (
	// MaxFileSize is the maximum number of bytes in a written file.
	MaxFileSize = 65536
	// MaxOutput is the maximum number of runes rendered by view.
	MaxOutput = 16000
)

const (
	errViewRange       = "Error: view_range is only valid for files and must have exactly 2 elements"
	errContentTooLarge = "Error: content exceeds 65536 bytes; split it into several files"
	errViewMissing     = "The path %s does not exist. Please provide a valid path."
	errMissing         = "Error: The path %s does not exist"
	errEditMissing     = "Error: The path %s does not exist. Please provide a valid path."
	errNotText         = "Error: %s is not a text file"
	dirHeader          = "Here're the files and directories up to 2 levels deep in %s, excluding hidden items and node_modules:"
	fileHeader         = "Here's the content of %s with line numbers:"
	truncateFileNote   = "[Output truncated at 16000 characters. Use view_range to view a specific range of lines.]"
	truncateDirNote    = "[Output truncated at 16000 characters. View a subdirectory instead.]"
)

// Store executes memory commands against a store.
type Store struct {
	R *vpath.Resolver
}

// New returns a Store backed by r.
func New(r *vpath.Resolver) *Store {
	return &Store{R: r}
}

// View renders a file or directory listing.
func (s *Store) View(path string, viewRange []int) (string, error) {
	t, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	if viewRange != nil && len(viewRange) != 2 {
		return "", errors.New(errViewRange)
	}

	if t.Scope == vpath.ScopeRoot {
		if viewRange != nil {
			return "", errors.New(errViewRange)
		}
		return s.viewVirtualRoot(path)
	}

	info, err := os.Lstat(t.Real)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", failed("view", path)
		}
		if t.IsProtected() {
			if viewRange != nil {
				return "", errors.New(errViewRange)
			}
			return s.viewDirectory(t, path, true)
		}
		return "", fmt.Errorf(errViewMissing, path)
	}

	if info.IsDir() {
		if viewRange != nil {
			return "", errors.New(errViewRange)
		}
		return s.viewDirectory(t, path, true)
	}
	return s.viewFile(t, path, viewRange)
}

// Create writes a new file.
func (s *Store) Create(path, fileText string) (string, error) {
	t, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	if t.Scope == vpath.ScopeRoot {
		return "", vpath.ErrOutsideScopes
	}
	if t.IsProtected() {
		return "", fmt.Errorf("Error: File %s already exists", path)
	}
	if len(fileText) > MaxFileSize {
		return "", errors.New(errContentTooLarge)
	}

	lock, err := s.lockStore(true)
	if err != nil {
		return "", failed("create", path)
	}
	defer lock.Close()
	t, err = s.resolve(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(t.Real); err == nil {
		return "", fmt.Errorf("Error: File %s already exists", path)
	} else if !os.IsNotExist(err) {
		return "", failed("create", path)
	}
	if hasNonDirAncestor(t.Real, t.ScopeDir) {
		return "", failed("create", path)
	}

	if err := s.ensureScope(t, "create", path); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(t.Real), 0o777); err != nil {
		return "", failed("create", path)
	}
	if err := createAtomic(t.Real, []byte(fileText), 0o666); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("Error: File %s already exists", path)
		}
		return "", failed("create", path)
	}
	return fmt.Sprintf("File created successfully at: %s", path), nil
}

// StrReplace replaces one unique occurrence of oldStr.
func (s *Store) StrReplace(path, oldStr, newStr string) (string, error) {
	t, lock, err := s.lockTarget("str_replace", path)
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "", missingError(path, true)
	}
	defer lock.Close()
	data, err := s.readExistingFile(t, path, true)
	if err != nil {
		return "", err
	}
	if !isText(data) {
		return "", fmt.Errorf(errNotText, path)
	}

	content := string(data)
	lines := occurrenceLines(content, oldStr)
	switch len(lines) {
	case 0:
		return "", fmt.Errorf("No replacement was performed, old_str `%s` did not appear verbatim in %s.", oldStr, path)
	case 1:
		// Fall through to replacement.
	default:
		strs := make([]string, len(lines))
		for i, n := range lines {
			strs[i] = fmt.Sprint(n)
		}
		return "", fmt.Errorf("No replacement was performed. Multiple occurrences of old_str `%s` in lines: %s. Please ensure it is unique", oldStr, strings.Join(strs, ", "))
	}

	pos := strings.Index(content, oldStr)
	startLine := 1 + strings.Count(content[:pos], "\n")
	newContent := content[:pos] + newStr + content[pos+len(oldStr):]
	if len(newContent) > MaxFileSize {
		return "", errors.New(errContentTooLarge)
	}

	mode, err := fileMode(t.Real)
	if err != nil {
		return "", failed("str_replace", path)
	}
	if err := s.ensureScope(t, "str_replace", path); err != nil {
		return "", err
	}
	if err := writeAtomic(t.Real, []byte(newContent), mode); err != nil {
		return "", failed("str_replace", path)
	}

	newLines := splitLines([]byte(newContent))
	endLine := startLine + strings.Count(newStr, "\n")
	snippet := ""
	if len(newLines) > 0 {
		from := startLine - 4
		if from < 1 {
			from = 1
		}
		to := endLine + 4
		if to > len(newLines) {
			to = len(newLines)
		}
		if from <= to {
			snippet = formatLines(newLines, from, to)
		}
	}

	const success = "The memory file has been edited."
	if snippet == "" {
		return success, nil
	}
	return success + "\n" + snippet, nil
}

// Insert inserts text after the given line.
func (s *Store) Insert(path string, insertLine int, insertText string) (string, error) {
	t, lock, err := s.lockTarget("insert", path)
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "", missingError(path, false)
	}
	defer lock.Close()
	data, err := s.readExistingFile(t, path, false)
	if err != nil {
		return "", err
	}
	if !isText(data) {
		return "", fmt.Errorf(errNotText, path)
	}

	lines := splitLines(data)
	nLines := len(lines)
	if insertLine < 0 || insertLine > nLines {
		return "", fmt.Errorf("Error: Invalid `insert_line` parameter: %d. It should be within the range of lines of the file: [0, %d]", insertLine, nLines)
	}

	text := insertText
	if strings.HasSuffix(text, "\r\n") {
		text = text[:len(text)-2]
	} else if strings.HasSuffix(text, "\n") {
		text = text[:len(text)-1]
	}
	newLines := strings.Split(text, "\n")
	for i := range newLines {
		newLines[i] = strings.TrimSuffix(newLines[i], "\r")
	}

	lineEnding := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		lineEnding = "\r\n"
	}

	originalLines := make([]string, len(lines))
	for i, line := range lines {
		originalLines[i] = strings.TrimSuffix(line, "\r")
	}

	combined := make([]string, 0, len(originalLines)+len(newLines))
	combined = append(combined, originalLines[:insertLine]...)
	combined = append(combined, newLines...)
	combined = append(combined, originalLines[insertLine:]...)

	newContent := strings.Join(combined, lineEnding)
	if len(data) == 0 || strings.HasSuffix(string(data), "\n") {
		newContent += lineEnding
	}
	if len(newContent) > MaxFileSize {
		return "", errors.New(errContentTooLarge)
	}

	mode, err := fileMode(t.Real)
	if err != nil {
		return "", failed("insert", path)
	}
	if err := s.ensureScope(t, "insert", path); err != nil {
		return "", err
	}
	if err := writeAtomic(t.Real, []byte(newContent), mode); err != nil {
		return "", failed("insert", path)
	}
	return fmt.Sprintf("The file %s has been edited.", path), nil
}

// Delete removes a file or directory.
func (s *Store) Delete(path string) (string, error) {
	t, lock, err := s.lockTarget("delete", path)
	if err != nil {
		return "", err
	}
	if lock != nil {
		defer lock.Close()
	}
	if t.Scope == vpath.ScopeRoot || t.IsProtected() {
		return "", fmt.Errorf("Error: cannot delete %s", path)
	}
	if lock == nil {
		return "", fmt.Errorf(errMissing, path)
	}

	if _, err := os.Lstat(t.Real); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf(errMissing, path)
		}
		return "", failed("delete", path)
	}
	if err := os.RemoveAll(t.Real); err != nil {
		return "", failed("delete", path)
	}
	return fmt.Sprintf("Successfully deleted %s", path), nil
}

// Rename moves oldPath to newPath.
func (s *Store) Rename(oldPath, newPath string) (string, error) {
	oldTarget, lock, err := s.lockTarget("rename", oldPath)
	if err != nil {
		return "", err
	}
	if lock != nil {
		defer lock.Close()
	}
	newTarget, err := s.resolve(newPath)
	if err != nil {
		return "", err
	}

	if oldTarget.Scope == vpath.ScopeRoot || oldTarget.IsProtected() {
		return "", fmt.Errorf("Error: cannot rename %s", oldPath)
	}
	if newTarget.Scope == vpath.ScopeRoot || newTarget.IsProtected() {
		return "", fmt.Errorf("Error: cannot rename to %s", newPath)
	}
	if lock == nil {
		return "", fmt.Errorf(errMissing, oldPath)
	}

	if _, err := os.Lstat(oldTarget.Real); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf(errMissing, oldPath)
		}
		return "", failed("rename", oldPath)
	}
	if _, err := os.Lstat(newTarget.Real); err == nil {
		return "", fmt.Errorf("Error: The destination %s already exists", newPath)
	} else if !os.IsNotExist(err) {
		return "", failed("rename", oldPath)
	}
	if oldTarget.ScopeDir == newTarget.ScopeDir &&
		strings.HasPrefix(newTarget.Real, oldTarget.Real+string(os.PathSeparator)) {
		return "", fmt.Errorf("Error: cannot move %s into itself", oldPath)
	}

	if err := s.ensureScope(newTarget, "rename", oldPath); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(newTarget.Real), 0o777); err != nil {
		return "", failed("rename", oldPath)
	}
	if err := os.Rename(oldTarget.Real, newTarget.Real); err != nil {
		return "", failed("rename", oldPath)
	}
	return fmt.Sprintf("Successfully renamed %s to %s", oldPath, newPath), nil
}

func (s *Store) resolve(path string) (vpath.Target, error) {
	t, err := s.R.Resolve(path)
	if err != nil {
		return vpath.Target{}, err
	}
	if t.Scope == vpath.ScopeProject {
		if err := s.R.CheckProject(); err != nil {
			return vpath.Target{}, err
		}
	}
	return t, nil
}

func (s *Store) readExistingFile(t vpath.Target, path string, edit bool) ([]byte, error) {
	if t.Scope == vpath.ScopeRoot {
		return nil, missingError(path, edit)
	}
	info, err := os.Lstat(t.Real)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, missingError(path, edit)
		}
		return nil, failed(commandForEdit(edit), path)
	}
	if info.IsDir() {
		return nil, missingError(path, edit)
	}
	data, err := os.ReadFile(t.Real)
	if err != nil {
		return nil, failed(commandForEdit(edit), path)
	}
	return data, nil
}

func missingError(path string, edit bool) error {
	if edit {
		return fmt.Errorf(errEditMissing, path)
	}
	return fmt.Errorf(errMissing, path)
}

func commandForEdit(edit bool) string {
	if edit {
		return "str_replace"
	}
	return "insert"
}

func failed(command, path string) error {
	return fmt.Errorf("Error: failed to %s %s", command, path)
}

func (s *Store) ensureScope(t vpath.Target, command, path string) error {
	if t.Scope == vpath.ScopeRoot {
		return nil
	}
	if err := os.MkdirAll(s.R.Root, 0o700); err != nil {
		return failed(command, path)
	}
	if t.Scope == vpath.ScopeProject {
		if !s.R.UsesProjectPath() {
			// Named and aliased scopes exist already; never claim their .path.
			return s.R.CheckProject()
		}
		if _, err := os.Lstat(t.ScopeDir); errors.Is(err, os.ErrNotExist) {
			// A link may have won the store lock since this call resolved its
			// key. Do not create a native directory that would shadow it.
			r := vpath.NewResolver(s.R.Root, s.R.ProjectRoot)
			if r.ProjectErr != nil {
				return r.ProjectErr
			}
			if r.ProjectKey != s.R.ProjectKey {
				return errors.New("Error: project binding changed; retry")
			}
		} else if err != nil {
			return failed(command, path)
		}
		if err := os.MkdirAll(filepath.Join(s.R.Root, "projects"), 0o700); err != nil {
			return failed(command, path)
		}
	}
	if err := os.MkdirAll(t.ScopeDir, 0o700); err != nil {
		return failed(command, path)
	}
	if t.Scope == vpath.ScopeProject {
		pathFile := filepath.Join(t.ScopeDir, ".path")
		if _, err := os.Lstat(pathFile); errors.Is(err, os.ErrNotExist) {
			if err := createAtomic(pathFile, []byte(s.R.ProjectRoot+"\n"), 0o600); err != nil && !errors.Is(err, os.ErrExist) {
				return failed(command, path)
			}
		} else if err != nil {
			return failed(command, path)
		}
		// Another writer may have claimed this encoded directory since resolve.
		return s.R.CheckProject()
	}
	return nil
}

func hasNonDirAncestor(real, scopeDir string) bool {
	p := filepath.Dir(real)
	for {
		if info, err := os.Stat(p); err == nil {
			if !info.IsDir() {
				return true
			}
		} else if !os.IsNotExist(err) {
			return true
		}
		if p == scopeDir {
			return false
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// viewVirtualRoot renders /memories, including synthetic scope directories and
// their direct children.
func (s *Store) viewVirtualRoot(displayPath string) (string, error) {
	type scopeDir struct {
		virtual string
		real    string
	}
	scopes := []scopeDir{{"/memories/global", s.R.GlobalDir()}}
	rootSize := dirSize(s.R.Root)
	footer := fmt.Sprintf("(project root: %s)", s.R.ProjectRoot)
	if s.R.ProjectKey != "" {
		scopes = append(scopes, scopeDir{"/memories/project", s.R.ProjectDir()})
	} else {
		// Without a resolved project, report only the global scope.
		rootSize = dirSize(s.R.GlobalDir())
		if !s.R.HasProject() {
			footer = "(no project)"
		}
	}
	entries := []listingEntry{{
		virtual: "/memories",
		size:    rootSize,
	}}

	for _, scope := range scopes {
		entries = append(entries, listingEntry{
			virtual: scope.virtual,
			size:    dirSize(scope.real),
		})
		children, err := listEntries(scope.real, scope.virtual, 1, 1)
		if err != nil {
			return "", failed("view", displayPath)
		}
		entries = append(entries, children...)
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].virtual < entries[j].virtual })

	lines := make([]string, 0, len(entries)+1)
	for _, e := range entries {
		lines = append(lines, fmt.Sprintf("%s\t%s", humanSize(e.size), e.virtual))
	}
	lines = append(lines, footer)

	rendered := fmt.Sprintf(dirHeader, displayPath) + "\n" + strings.Join(lines, "\n")
	return truncate(rendered, truncateDirNote), nil
}

func (s *Store) viewDirectory(t vpath.Target, displayPath string, includeChildren bool) (string, error) {
	lines := []string{fmt.Sprintf("%s\t%s", humanSize(dirSize(t.Real)), t.Virtual)}
	if includeChildren {
		entries, err := listEntries(t.Real, t.Virtual, 2, 1)
		if err != nil {
			return "", failed("view", displayPath)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].virtual < entries[j].virtual })
		for _, e := range entries {
			lines = append(lines, fmt.Sprintf("%s\t%s", humanSize(e.size), e.virtual))
		}
	}

	rendered := fmt.Sprintf(dirHeader, displayPath) + "\n" + strings.Join(lines, "\n")
	return truncate(rendered, truncateDirNote), nil
}

func (s *Store) viewFile(t vpath.Target, displayPath string, viewRange []int) (string, error) {
	data, err := os.ReadFile(t.Real)
	if err != nil {
		return "", failed("view", displayPath)
	}
	if !isText(data) {
		return "", fmt.Errorf(errNotText, displayPath)
	}
	lines := splitLines(data)
	n := len(lines)

	start, end := 1, n
	if viewRange != nil {
		start, end = viewRange[0], viewRange[1]
		if n < 1 || start < 1 || start > n || (end != -1 && (end < start || end > n)) {
			return "", fmt.Errorf("Error: Invalid view_range [%d, %d]. It should be within the range of lines of the file: [1, %d]", start, end, n)
		}
		if end == -1 {
			end = n
		}
	}

	rendered := fmt.Sprintf(fileHeader, displayPath)
	if n > 0 {
		rendered += "\n" + formatLines(lines, start, end)
	}
	return truncate(rendered, truncateFileNote), nil
}

type listingEntry struct {
	virtual string
	size    int64
}

func listEntries(dir, virtualDir string, maxDepth, depth int) ([]listingEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var result []listingEntry
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		real := filepath.Join(dir, name)
		virtual := virtualDir + "/" + name

		var size int64
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			size = 0
		case info.IsDir():
			size = dirSize(real)
		default:
			size = info.Size()
		}
		result = append(result, listingEntry{virtual: virtual, size: size})

		if depth < maxDepth && info.IsDir() {
			children, err := listEntries(real, virtual, maxDepth, depth+1)
			if err != nil {
				return nil, err
			}
			result = append(result, children...)
		}
	}
	return result, nil
}

func dirSize(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		real := filepath.Join(dir, name)
		switch {
		case info.Mode()&os.ModeSymlink != 0:
		case info.IsDir():
			total += dirSize(real)
		default:
			total += info.Size()
		}
	}
	return total
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	for _, unit := range []string{"K", "M", "G", "T"} {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f%s", v, unit)
		}
	}
	return fmt.Sprintf("%.1fT", v)
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	parts := strings.Split(string(data), "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func formatLines(lines []string, start, end int) string {
	var b strings.Builder
	for n := start; n <= end; n++ {
		if n > start {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%6d\t%s", n, strings.TrimSuffix(lines[n-1], "\r"))
	}
	return b.String()
}

func occurrenceLines(content, oldStr string) []int {
	if oldStr == "" {
		return nil
	}
	var positions []int
	offset := 0
	for {
		i := strings.Index(content[offset:], oldStr)
		if i < 0 {
			break
		}
		pos := offset + i
		positions = append(positions, pos)
		offset = pos + len(oldStr)
	}
	lines := make([]int, len(positions))
	for i, pos := range positions {
		lines[i] = 1 + strings.Count(content[:pos], "\n")
	}
	return lines
}

func isText(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, '\x00')
}

func truncate(s, note string) string {
	runes := []rune(s)
	if len(runes) <= MaxOutput {
		return s
	}
	prefix := string(runes[:MaxOutput])
	if i := strings.LastIndex(prefix, "\n"); i >= 0 {
		prefix = prefix[:i]
	}
	return prefix + "\n" + note
}

func fileMode(real string) (os.FileMode, error) {
	info, err := os.Stat(real)
	if err != nil {
		return 0, err
	}
	return info.Mode().Perm(), nil
}

func writeAtomic(real string, data []byte, perm os.FileMode) error {
	return publishAtomic(real, data, perm, true)
}

func createAtomic(real string, data []byte, perm os.FileMode) error {
	return publishAtomic(real, data, perm, false)
}

func publishAtomic(real string, data []byte, perm os.FileMode, replace bool) error {
	createPerm := perm
	preserve := false
	if replace {
		if info, err := os.Stat(real); err == nil {
			createPerm = info.Mode().Perm()
			preserve = true
		}
	}

	dir := filepath.Dir(real)
	base := filepath.Base(real)
	tmp, err := createTemp(dir, base, createPerm)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpName)
	}()

	if preserve {
		if err := os.Chmod(tmpName, createPerm); err != nil {
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if replace {
		return os.Rename(tmpName, real)
	}
	// Link publishes the completed file only if the destination does not exist.
	return os.Link(tmpName, real)
}

func createTemp(dir, base string, perm os.FileMode) (*os.File, error) {
	for range 100 {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%x", base, random))
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
	}
	return nil, errors.New("cannot create temporary file")
}
