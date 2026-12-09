package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"
)

const todoHeading = "# Todo\n\n"

var (
	todoLine = regexp.MustCompile(`^- \[([ xX])\] (.+)$`)
	todoID   = regexp.MustCompile(` \^([0-9a-f]{4,8})$`)
)

type todoItem struct {
	line int
	mark byte
	text string
	id   string
}

func (i todoItem) markdown() string {
	return fmt.Sprintf("- [%c] %s ^%s", i.mark, i.text, i.id)
}

func (i todoItem) status() string {
	if i.mark == ' ' {
		return "[ ]"
	}
	return "[x]"
}

type todoFile struct {
	lines  []string // includes each line's original terminator, if any
	items  []todoItem
	ids    map[string]struct{}
	ending string // preferred terminator for appended lines
}

// TodoList renders the todo list for scope, optionally including done items.
func (s *Store) TodoList(scope string, all bool) (string, error) {
	return s.runTodo(scope, "list", 0, func(f *todoFile, path string) (string, error) {
		var lines []string
		var open, done int
		for _, item := range f.items {
			if item.mark == ' ' {
				open++
			} else {
				done++
				if !all {
					continue
				}
			}
			lines = append(lines, fmt.Sprintf("%s %s %s", item.id, item.status(), item.text))
		}
		if len(lines) == 0 {
			lines = append(lines, "(none)")
		}
		if !all && done > 0 {
			lines = append(lines, "(use all=true to show done items)")
		}
		return fmt.Sprintf("Todos in %s (%d open, %d done):\n%s", path, open, done, strings.Join(lines, "\n")), nil
	})
}

// TodoAdd appends an open item to the todo list for scope.
func (s *Store) TodoAdd(scope, text string) (string, error) {
	text, err := validateTodoText(text)
	if err != nil {
		return "", err
	}
	newSize := len(todoHeading) + len(text) + len("- [ ]  ^0000\n")
	return s.runTodo(scope, "add", newSize, func(f *todoFile, path string) (string, error) {
		item := todoItem{mark: ' ', text: text, id: f.newID()}
		ending := ""
		if n := len(f.lines); n > 0 {
			_, ending = splitTodoLine(f.lines[n-1])
			switch ending {
			case "":
				f.lines[n-1] += f.ending
			case "\r":
				f.lines[n-1] += "\n"
				ending = ""
			default:
				ending = f.ending
			}
		}
		f.lines = append(f.lines, item.markdown()+ending)
		return fmt.Sprintf("Added %s to %s: %s", item.id, path, item.text), nil
	})
}

// TodoUpdate changes an item's text, done status, or both.
func (s *Store) TodoUpdate(scope, id string, text *string, done *bool) (string, error) {
	var newText string
	if text != nil {
		var err error
		newText, err = validateTodoText(*text)
		if err != nil {
			return "", err
		}
	}
	return s.runTodo(scope, "update", 0, func(f *todoFile, path string) (string, error) {
		for _, item := range f.items {
			if item.id != id {
				continue
			}
			if text != nil {
				item.text = newText
			}
			if done != nil {
				item.mark = ' '
				if *done {
					item.mark = 'x'
				}
			}
			_, ending := splitTodoLine(f.lines[item.line])
			f.lines[item.line] = item.markdown() + ending
			return fmt.Sprintf("Updated %s in %s: %s %s", id, path, item.status(), item.text), nil
		}
		return "", unknownTodo(path, id)
	})
}

// TodoRemove removes one item from the todo list for scope.
func (s *Store) TodoRemove(scope, id string) (string, error) {
	return s.runTodo(scope, "remove", 0, func(f *todoFile, path string) (string, error) {
		for _, item := range f.items {
			if item.id != id {
				continue
			}
			if item.line > 0 && item.line == len(f.lines)-1 && !strings.HasSuffix(f.lines[item.line], "\n") {
				// The preceding terminator was a separator, not a trailing newline.
				f.lines[item.line-1], _ = splitTodoLine(f.lines[item.line-1])
			}
			f.lines = append(f.lines[:item.line], f.lines[item.line+1:]...)
			return fmt.Sprintf("Removed %s from %s: %s", id, path, item.text), nil
		}
		return "", unknownTodo(path, id)
	})
}

func validateTodoText(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.ContainsAny(trimmed, "\n\r\x00") || !utf8.ValidString(text) {
		return "", errors.New("Error: todo text must be a single non-empty line")
	}
	if todoID.MatchString(trimmed) {
		return "", errors.New("Error: todo text must not end with an id such as ` ^a3f2`")
	}
	return trimmed, nil
}

func unknownTodo(path, id string) error {
	return fmt.Errorf("Error: no todo with id %s in %s", id, path)
}

// runTodo serializes loading, normalization, and changes with one store-wide lock.
// newSize is the size of the file if this command creates it, or zero otherwise.
func (s *Store) runTodo(scope, command string, newSize int, apply func(*todoFile, string) (string, error)) (string, error) {
	if scope != "project" && scope != "global" {
		return "", errors.New("Error: scope must be project or global")
	}
	path := "/memories/" + scope + "/todo.md"
	lockPath := filepath.Join(s.R.Root, ".lock")
	if _, err := os.Lstat(lockPath); os.IsNotExist(err) {
		// Without a lock file, a missing list can be observed without creating anything.
		// If we do create the lock, re-resolve and reload after acquiring it.
		t, err := s.resolve(path)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(t.Real); os.IsNotExist(err) {
			if newSize == 0 {
				return apply(&todoFile{}, path)
			}
			if newSize > MaxFileSize {
				return "", errors.New(errContentTooLarge)
			}
			if err := os.MkdirAll(s.R.Root, 0o700); err != nil {
				return "", failed(command, path)
			}
		} else if err != nil {
			return "", failed(command, path)
		}
	} else if err != nil {
		return "", failed(command, path)
	}
	lock, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", failed(command, path)
	}
	defer lock.Close() // Closing this descriptor releases the lock.
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return "", failed(command, path)
	}

	t, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	var data []byte
	info, err := os.Stat(t.Real)
	missing := os.IsNotExist(err)
	if !missing {
		if err != nil {
			return "", failed(command, path)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf(errNotText, path)
		}
		if info.Size() > MaxFileSize {
			return "", errors.New(errContentTooLarge)
		}
		data, err = os.ReadFile(t.Real)
		if err != nil {
			return "", failed(command, path)
		}
		if len(data) > MaxFileSize {
			return "", errors.New(errContentTooLarge)
		}
		if !isText(data) {
			return "", fmt.Errorf(errNotText, path)
		}
	}

	original := string(data)
	initial := original
	if len(data) == 0 && newSize > 0 {
		initial = todoHeading
	}
	f := parseTodoFile(initial)
	result, commandErr := apply(f, path)
	content := strings.Join(f.lines, "")
	if content != original && content == todoHeading {
		// Removing the last item leaves only the tool's own scaffold: drop the file.
		if err := os.Remove(t.Real); err != nil && !os.IsNotExist(err) {
			return "", failed(command, path)
		}
	} else if content != original {
		if len(content) > MaxFileSize {
			return "", errors.New(errContentTooLarge)
		}
		if err := s.ensureScope(t); err != nil {
			return "", failed(command, path)
		}
		if err := os.MkdirAll(filepath.Dir(t.Real), 0o777); err != nil {
			return "", failed(command, path)
		}
		if err := writeAtomic(t.Real, []byte(content), 0o666); err != nil {
			return "", failed(command, path)
		}
	}
	return result, commandErr
}

func splitTodoLine(line string) (text, ending string) {
	if text, ok := strings.CutSuffix(line, "\r\n"); ok {
		return text, "\r\n"
	}
	if text, ok := strings.CutSuffix(line, "\n"); ok {
		return text, "\n"
	}
	if text, ok := strings.CutSuffix(line, "\r"); ok {
		return text, "\r"
	}
	return line, ""
}

func parseTodoFile(content string) *todoFile {
	f := &todoFile{ending: "\n", ids: make(map[string]struct{})}
	for line := range strings.SplitAfterSeq(content, "\n") {
		if line == "" {
			continue
		}
		text, ending := splitTodoLine(line)
		if ending == "\r\n" {
			f.ending = ending
		}
		n := len(f.lines)
		f.lines = append(f.lines, line)
		match := todoLine.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		trimmed := strings.TrimRight(match[2], " \t")
		item := todoItem{line: n, mark: match[1][0], text: trimmed}
		var id string
		if loc := todoID.FindStringSubmatchIndex(trimmed); loc != nil {
			id = trimmed[loc[2]:loc[3]]
			item.text = trimmed[:loc[0]]
		}
		if strings.TrimSpace(item.text) == "" {
			continue
		}
		if _, exists := f.ids[id]; id != "" && !exists {
			item.id = id
			f.ids[id] = struct{}{}
			if trimmed != match[2] {
				f.lines[n] = item.markdown() + ending
			}
		}
		f.items = append(f.items, item)
	}
	// Reserve all existing IDs before assigning new ones, including IDs on later lines.
	for i := range f.items {
		item := &f.items[i]
		if item.id == "" {
			item.id = f.newID()
			_, ending := splitTodoLine(f.lines[item.line])
			f.lines[item.line] = item.markdown() + ending
		}
	}
	return f
}

func (f *todoFile) newID() string {
	for {
		var random [2]byte
		rand.Read(random[:]) // Go 1.25's crypto/rand.Read never returns an error.
		id := fmt.Sprintf("%x", random)
		if _, exists := f.ids[id]; !exists {
			f.ids[id] = struct{}{}
			return id
		}
	}
}
