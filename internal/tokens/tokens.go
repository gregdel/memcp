// Package tokens generates bearer tokens and loads the static token file.
//
// The file holds one "name token" pair per line; blank lines and lines
// starting with # are ignored.
package tokens

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

// Generate returns a new random token: 32 bytes, base64url without padding.
func Generate() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidName reports whether name is a non-empty [A-Za-z0-9._-]+ string.
func ValidName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

type entry struct {
	name, token string
}

// Set is a loaded token file.
type Set struct {
	entries []entry
}

// Load reads the token file at path. It refuses a file readable or writable
// by group or others, malformed lines, and duplicate names or tokens.
func Load(path string) (*Set, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("token file %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("token file %s has mode %04o; it must not be accessible by group or others", path, perm)
	}

	s := &Set{}
	names := map[string]bool{}
	tokens := map[string]bool{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !ValidName(fields[0]) {
			return nil, fmt.Errorf("%s:%d: expected \"name token\"", path, n)
		}
		name, token := fields[0], fields[1]
		if names[name] {
			return nil, fmt.Errorf("%s:%d: duplicate name %s", path, n, name)
		}
		if tokens[token] {
			return nil, fmt.Errorf("%s:%d: duplicate token", path, n)
		}
		names[name], tokens[token] = true, true
		s.entries = append(s.entries, entry{name: name, token: token})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Len returns the number of tokens.
func (s *Set) Len() int {
	return len(s.entries)
}

// Lookup returns the name of token. Every entry is compared in constant time.
func (s *Set) Lookup(token string) (string, bool) {
	name, found := "", false
	for _, e := range s.entries {
		if subtle.ConstantTimeCompare([]byte(e.token), []byte(token)) == 1 {
			name, found = e.name, true
		}
	}
	return name, found
}
