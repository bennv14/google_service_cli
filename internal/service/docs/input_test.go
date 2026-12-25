package docs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanPathAndSanitizeFilenameSegment(t *testing.T) {
	if got := CleanPath(""); got != "" {
		t.Fatalf("CleanPath empty = %q", got)
	}
	if got := CleanPath("./a/../b/out.md"); got != filepath.Join("b", "out.md") {
		t.Fatalf("CleanPath = %q, want %q", got, filepath.Join("b", "out.md"))
	}

	cases := map[string]string{
		"1AbC-def_123":      "1AbC-def_123",
		"../../etc/passwd":  "passwd",
		"doc/with spaces!":  "with_spaces",
		"../../../":         "doc",
		"":                  "doc",
		strings.Repeat("a", 80): strings.Repeat("a", 64),
	}
	for in, want := range cases {
		if got := SanitizeFilenameSegment(in); got != want {
			t.Fatalf("SanitizeFilenameSegment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadTextInputPrecedence(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(tmp, []byte("# From File\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. File takes priority over stdin.
	got, has, err := ReadTextInput(tmp, nil, strings.NewReader("from stdin"), false)
	if err != nil || !has || got != "# From File\n" {
		t.Fatalf("file input = (%q, %v, %v)", got, has, err)
	}

	// 2. File + positional args conflict error.
	if _, _, err := ReadTextInput(tmp, []string{"extra"}, nil, false); err == nil {
		t.Fatal("expected error when both --file and positional args are provided")
	}

	// 3. Non-TTY stdin takes priority over positional args.
	got, has, err = ReadTextInput("", []string{"from", "args"}, strings.NewReader("from stdin"), false)
	if err != nil || !has || got != "from stdin" {
		t.Fatalf("stdin input = (%q, %v, %v)", got, has, err)
	}

	// 4. Empty stdin falls back to positional args joined with space.
	got, has, err = ReadTextInput("", []string{"hello", "world"}, strings.NewReader(""), false)
	if err != nil || !has || got != "hello world" {
		t.Fatalf("positional input = (%q, %v, %v)", got, has, err)
	}

	// 5. Missing input fails when required.
	if _, _, err := ReadTextInput("", nil, strings.NewReader(""), false); err == nil {
		t.Fatal("expected error when no input provided and optional=false")
	}

	// 6. Missing input returns hasInput=false when optional=true.
	got, has, err = ReadTextInput("", nil, strings.NewReader(""), true)
	if err != nil || has || got != "" {
		t.Fatalf("optional empty = (%q, %v, %v), want (\"\", false, nil)", got, has, err)
	}

	// 7. Missing file returns error.
	if _, _, err := ReadTextInput(filepath.Join(t.TempDir(), "nope.md"), nil, nil, false); err == nil {
		t.Fatal("expected error for missing file")
	}
}
