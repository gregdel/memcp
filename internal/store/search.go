package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

const (
	maxSearchMatches = 50
	maxSearchExcerpt = 200
	searchTruncated  = "[Results truncated. Refine the query to narrow the results.]"
)

// Search finds lines containing a literal substring in one memory scope.
func (s *Store) Search(scope, query string, ignoreCase bool) (string, error) {
	if err := checkPlanScope(scope); err != nil {
		return "", err
	}
	if query == "" {
		return "", errors.New("Error: search query must not be empty")
	}
	path := "/memories/" + scope
	t, err := s.resolve(path)
	if err != nil {
		return "", err
	}

	noMatches := fmt.Sprintf("No matches for %q in %s", query, path)
	info, err := os.Lstat(t.Real)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
		return truncate(noMatches, searchTruncated), nil
	}
	if err != nil {
		return "", failed("search", path)
	}
	root, err := os.OpenRoot(t.Real)
	if err != nil {
		return "", failed("search", path)
	}
	defer root.Close()

	needle := query
	if ignoreCase {
		needle = strings.ToLower(needle)
	}
	var matches strings.Builder
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil && rel == "." {
			return err
		}
		if err != nil || (rel != "." && strings.HasPrefix(d.Name(), ".")) {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data := readSearchFile(root, rel, d)
		if !isText(data) {
			return nil
		}
		for i, line := range splitLines(data) {
			line = strings.TrimSuffix(line, "\r")
			haystack := line
			if ignoreCase {
				haystack = strings.ToLower(haystack)
			}
			if !strings.Contains(haystack, needle) {
				continue
			}
			count++
			if count > maxSearchMatches {
				return fs.SkipAll
			}
			if runes := []rune(line); len(runes) > maxSearchExcerpt {
				line = string(runes[:maxSearchExcerpt-1]) + "…"
			}
			fmt.Fprintf(&matches, "\n%s/%s:%d: %s", path, rel, i+1, line)
		}
		return nil
	})
	if err != nil {
		return "", failed("search", path)
	}
	if count == 0 {
		return truncate(noMatches, searchTruncated), nil
	}
	if count > maxSearchMatches {
		text := fmt.Sprintf("Found at least %d matches for %q in %s:%s\n%s",
			count, query, path, matches.String(), searchTruncated)
		return truncate(text, searchTruncated), nil
	}
	text := fmt.Sprintf("Found %d matches for %q in %s:%s", count, query, path, matches.String())
	return truncate(text, searchTruncated), nil
}

func readSearchFile(root *os.Root, rel string, d fs.DirEntry) []byte {
	info, err := d.Info()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	// Don't block on a replacement FIFO or read a file swapped in during the walk.
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > MaxFileSize {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil || len(data) > MaxFileSize {
		return nil
	}
	return data
}
