package docs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CleanPath normalizes a local filesystem path via filepath.Clean.
func CleanPath(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

// SanitizeFilenameSegment strips path traversal components and non-safe characters
// from untrusted metadata before using it as part of a local filename (CWE-22).
func SanitizeFilenameSegment(name string) string {
	cleaned := filepath.Clean(strings.TrimSpace(name))
	base := filepath.Base(cleaned)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "doc"
	}

	var b strings.Builder
	lastUnderscore := false
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "doc"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// ReadTextInput loads UTF-8 text content using strict priority:
// 1. filePath (--file / -f)
// 2. non-TTY stdin reader (when non-empty)
// 3. positional args (joined with a single space)
// Providing both filePath and positional args returns an explicit conflict error.
func ReadTextInput(filePath string, args []string, r io.Reader, optional bool) (string, bool, error) {
	if filePath != "" && len(args) > 0 {
		return "", false, errors.New("cannot specify text via both --file and positional arguments")
	}

	if filePath != "" {
		data, err := os.ReadFile(CleanPath(filePath))
		if err != nil {
			return "", false, fmt.Errorf("failed to read input file %q: %w", filePath, err)
		}
		return string(data), true, nil
	}

	if r != nil && !isTerminalReader(r) {
		data, err := io.ReadAll(r)
		if err != nil {
			return "", false, fmt.Errorf("failed to read stdin: %w", err)
		}
		if len(data) > 0 {
			return string(data), true, nil
		}
	}

	if len(args) > 0 {
		return strings.Join(args, " "), true, nil
	}

	if optional {
		return "", false, nil
	}
	return "", false, errors.New("no input text provided: specify text argument, --file/-f, or pipe content to stdin")
}

func isTerminalReader(r io.Reader) bool {
	return isCharDevice(r)
}

func isTerminalWriter(w io.Writer) bool {
	return isCharDevice(w)
}

func isCharDevice(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && (st.Mode()&os.ModeCharDevice) != 0
}
