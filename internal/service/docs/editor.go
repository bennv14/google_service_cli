package docs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// EditorRunner launches an interactive external editor on filePath.
type EditorRunner interface {
	Run(ctx context.Context, cmdParts []string, filePath string) error
}

type execEditorRunner struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

// NewExecEditorRunner creates an EditorRunner backed by os/exec attached to the given stdio streams.
func NewExecEditorRunner(stdin io.Reader, stdout, stderr io.Writer) EditorRunner {
	return &execEditorRunner{stdin: stdin, stdout: stdout, stderr: stderr}
}

func (r *execEditorRunner) Run(ctx context.Context, cmdParts []string, filePath string) error {
	if len(cmdParts) == 0 {
		return errors.New("editor command is empty")
	}
	args := append(append([]string(nil), cmdParts[1:]...), filePath)
	cmd := exec.CommandContext(ctx, cmdParts[0], args...)
	cmd.Stdin = r.stdin
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	return cmd.Run()
}

// ResolveEditorCmd resolves $VISUAL -> $EDITOR -> vi into executable + arguments.
func ResolveEditorCmd(getenv func(string) string) ([]string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := strings.TrimSpace(getenv("VISUAL"))
	if raw == "" {
		raw = strings.TrimSpace(getenv("EDITOR"))
	}
	if raw == "" {
		raw = "vi"
	}
	parts, err := splitCommandLine(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid editor command %q: %w", raw, err)
	}
	if len(parts) == 0 {
		return []string{"vi"}, nil
	}
	return parts, nil
}

func splitCommandLine(s string) ([]string, error) {
	var (
		parts   []string
		cur     strings.Builder
		inToken bool
		quote   rune
		escaped bool
	)
	for _, r := range s {
		if escaped {
			if quote == '"' && r != '"' && r != '\\' && r != '$' && r != '`' {
				cur.WriteByte('\\')
			}
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		if quote != 0 {
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
			inToken = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				parts = append(parts, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if escaped {
		cur.WriteByte('\\')
	}
	if inToken {
		parts = append(parts, cur.String())
	}
	return parts, nil
}

const maxDiffCells = 2_000_000

// UnifiedDiff renders a clean line-level unified diff for --dry-run inspection.
func UnifiedDiff(oldText, newText, label string) string {
	return unifiedDiffWithLimit(oldText, newText, label, maxDiffCells)
}

func unifiedDiffWithLimit(oldText, newText, label string, maxCells int) string {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)

	m, n := len(oldLines), len(newLines)
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", label, label)
	fmt.Fprintf(&b, "@@ -1,%d +1,%d @@\n", m, n)

	// Trim matching leading and trailing lines before running LCS.
	prefix := 0
	for prefix < m && prefix < n && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < m-prefix && suffix < n-prefix && oldLines[m-1-suffix] == newLines[n-1-suffix] {
		suffix++
	}

	for _, line := range oldLines[:prefix] {
		fmt.Fprintf(&b, " %s\n", line)
	}

	oldMid := oldLines[prefix : m-suffix]
	newMid := newLines[prefix : n-suffix]
	om, on := len(oldMid), len(newMid)

	if om > 0 && on > 0 && maxCells >= 0 && om <= maxCells/on {
		dp := make([][]int, om+1)
		for i := range dp {
			dp[i] = make([]int, on+1)
		}
		for i := om - 1; i >= 0; i-- {
			for j := on - 1; j >= 0; j-- {
				if oldMid[i] == newMid[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}

		i, j := 0, 0
		for i < om || j < on {
			switch {
			case i < om && j < on && oldMid[i] == newMid[j]:
				fmt.Fprintf(&b, " %s\n", oldMid[i])
				i++
				j++
			case i < om && (j == on || dp[i+1][j] >= dp[i][j+1]):
				fmt.Fprintf(&b, "-%s\n", oldMid[i])
				i++
			default:
				fmt.Fprintf(&b, "+%s\n", newMid[j])
				j++
			}
		}
	} else {
		for _, line := range oldMid {
			fmt.Fprintf(&b, "-%s\n", line)
		}
		for _, line := range newMid {
			fmt.Fprintf(&b, "+%s\n", line)
		}
	}

	for _, line := range oldLines[m-suffix:] {
		fmt.Fprintf(&b, " %s\n", line)
	}
	return b.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// EditOpts configures an interactive $EDITOR workflow run.
type EditOpts struct {
	DocID          string
	TabFlag        string
	URLTabID       string
	SectionQuery   string
	SectionIndex   int
	IncludeHeading bool
	Force          bool
	DryRun         bool
	Runner         EditorRunner
	Getenv         func(string) string
	Stderr         io.Writer
}

func defaultEditorRunner(stderr io.Writer) EditorRunner {
	out := stderr
	if out == nil {
		out = os.Stderr
	}
	return NewExecEditorRunner(os.Stdin, out, out)
}

// RunEdit executes the full pull -> edit -> diff/push -> cleanup/recover lifecycle.
func RunEdit(ctx context.Context, cl *Client, opts EditOpts) (*WriteResult, error) {
	if opts.SectionQuery != "" && strings.TrimSpace(opts.SectionQuery) == "" {
		return nil, errors.New("section heading cannot be empty")
	}
	if opts.SectionQuery == "" && opts.IncludeHeading {
		return nil, errors.New("--include-heading requires --section")
	}
	if opts.SectionQuery == "" && opts.SectionIndex > 0 {
		return nil, errors.New("--index requires --section")
	}
	runner := opts.Runner
	if runner == nil {
		runner = defaultEditorRunner(opts.Stderr)
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}

	doc, err := cl.GetDocument(ctx, opts.DocID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, opts.TabFlag, opts.URLTabID)
	if err != nil {
		return nil, err
	}
	revisionID := doc.RevisionId

	var (
		rendered    RenderResult
		sec         SectionInfo
		reachesEnd  bool
		sectionPath string
	)
	if opts.SectionQuery != "" {
		headings := ExtractSections(tab.Body)
		sec, err = ResolveSection(headings, opts.SectionQuery, opts.SectionIndex)
		if err != nil {
			return nil, err
		}
		reachesEnd = sectionReachesTabEnd(headings, sec)
		sectionPath = sec.Path
		bounds := sectionReadRange(headings, sec, tab.BodyEndIndex(), opts.IncludeHeading)
		rendered = RenderRange(tab, &bounds)
	} else {
		rendered = RenderTab(tab)
	}

	if rendered.NonMarkdown.Total > 0 && !opts.Force && !opts.DryRun {
		return nil, &NonMarkdownGuardError{
			Report:    rendered.NonMarkdown,
			IsSection: opts.SectionQuery != "",
			ForEdit:   true,
		}
	}

	cmdParts, err := ResolveEditorCmd(opts.Getenv)
	if err != nil {
		return nil, err
	}

	safeID := SanitizeFilenameSegment(opts.DocID)
	tmpFile, err := os.CreateTemp("", fmt.Sprintf("gsvc-doc-%s-*.md", safeID))
	if err != nil {
		return nil, fmt.Errorf("failed to create temporary edit file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Chmod(0o600)

	initialContent := rendered.Markdown
	if initialContent != "" && !strings.HasSuffix(initialContent, "\n") {
		initialContent += "\n"
	}
	initialBytes := []byte(initialContent)
	if _, err := tmpFile.Write(initialBytes); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("failed to write temporary edit file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("failed to close temporary edit file: %w", err)
	}
	initialHash := sha256.Sum256(initialBytes)

	if err := runner.Run(ctx, cmdParts, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("editor exited with error: %w", err)
	}

	editedBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read edited file %q: %w", tmpPath, err)
	}
	if sha256.Sum256(editedBytes) == initialHash {
		_ = os.Remove(tmpPath)
		fmt.Fprintln(opts.Stderr, "No changes made.")
		return &WriteResult{
			DocumentID: opts.DocID,
			TabID:      tab.TabID,
			Section:    sectionPath,
			Action:     "unchanged",
			RevisionID: revisionID,
		}, nil
	}

	if opts.DryRun {
		label := safeID + ".md"
		if sectionPath != "" {
			label = fmt.Sprintf("%s (%s)", label, sectionPath)
		}
		fmt.Fprint(opts.Stderr, UnifiedDiff(string(initialBytes), string(editedBytes), label))
		_ = os.Remove(tmpPath)
		return &WriteResult{
			DocumentID: opts.DocID,
			TabID:      tab.TabID,
			Section:    sectionPath,
			Action:     "dry_run",
			RevisionID: revisionID,
		}, nil
	}

	var res *WriteResult
	if opts.SectionQuery != "" {
		if opts.Force {
			res, err = cl.ReplaceSection(ctx, opts.DocID, opts.TabFlag, opts.URLTabID, opts.SectionQuery, opts.SectionIndex, opts.IncludeHeading, string(editedBytes), false, "", true)
		} else {
			res, err = cl.applySectionReplace(ctx, opts.DocID, tab, sec, reachesEnd, opts.IncludeHeading, string(editedBytes), false, revisionID, false)
		}
	} else {
		if opts.Force {
			res, err = cl.Update(ctx, opts.DocID, opts.TabFlag, opts.URLTabID, string(editedBytes), false, "", true)
		} else {
			res, err = cl.applyTabUpdate(ctx, opts.DocID, tab, string(editedBytes), false, revisionID, false)
		}
	}

	if err != nil {
		// Preserve tmpPath so the user's edits are never lost.
		fmt.Fprintf(opts.Stderr, "Edit preserved locally at: %s\n", tmpPath)
		effectiveTab := opts.TabFlag
		if effectiveTab == "" {
			effectiveTab = opts.URLTabID
		}
		if opts.SectionQuery != "" {
			extra := ""
			if opts.SectionIndex > 0 {
				extra += fmt.Sprintf(" --index %d", opts.SectionIndex)
			}
			if opts.IncludeHeading {
				extra += " --include-heading"
			}
			if effectiveTab != "" {
				extra += fmt.Sprintf(" --tab %q", effectiveTab)
			}
			if opts.Force {
				extra += " --force"
			}
			fmt.Fprintf(opts.Stderr, "Recover with: gsvc docs section replace %s %q -f %q%s\n", opts.DocID, opts.SectionQuery, tmpPath, extra)
		} else {
			extra := ""
			if effectiveTab != "" {
				extra += fmt.Sprintf(" --tab %q", effectiveTab)
			}
			if opts.Force {
				extra += " --force"
			}
			fmt.Fprintf(opts.Stderr, "Recover with: gsvc docs update %s -f %q%s\n", opts.DocID, tmpPath, extra)
		}
		return nil, err
	}

	_ = os.Remove(tmpPath)
	return res, nil
}
