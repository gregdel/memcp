package tokens

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokens")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGenerate(t *testing.T) {
	a, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("tokens are equal")
	}
	if len(a) != 43 || strings.ContainsAny(a, "+/= \n") {
		t.Fatalf("unexpected token %q", a)
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"laptop": true, "phone-1": true, "a.b_c": true,
		"": false, "a b": false, "a/b": false, "é": false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestLoad(t *testing.T) {
	path := writeFile(t, "# comment\n\nlaptop  tok1\n  phone\ttok2  \n", 0o600)
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Len() != 2 {
		t.Fatalf("Len = %d, want 2", s.Len())
	}
	for token, want := range map[string]string{"tok1": "laptop", "tok2": "phone"} {
		if name, ok := s.Lookup(token); !ok || name != want {
			t.Errorf("Lookup(%q) = %q, %v", token, name, ok)
		}
	}
	for _, token := range []string{"", "tok", "tok10", "laptop"} {
		if _, ok := s.Lookup(token); ok {
			t.Errorf("Lookup(%q) succeeded", token)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		mode    os.FileMode
		want    string
	}{
		"group readable": {"a tok\n", 0o640, "must not be accessible"},
		"world readable": {"a tok\n", 0o604, "must not be accessible"},
		"one field":      {"a\n", 0o600, "expected"},
		"three fields":   {"a tok x\n", 0o600, "expected"},
		"bad name":       {"a/b tok\n", 0o600, "expected"},
		"dup name":       {"a tok1\na tok2\n", 0o600, "duplicate name"},
		"dup token":      {"a tok\nb tok\n", 0o600, "duplicate token"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeFile(t, tc.content, tc.mode))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file loaded")
	}
}
