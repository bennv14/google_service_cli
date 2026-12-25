package docs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type fakeEditorRunner struct {
	fn       func(cmdParts []string, filePath string) error
	lastPath string
	lastCmd  []string
	called   bool
}

func (f *fakeEditorRunner) Run(_ context.Context, cmdParts []string, filePath string) error {
	f.called = true
	f.lastCmd = cmdParts
	f.lastPath = filePath
	if f.fn != nil {
		return f.fn(cmdParts, filePath)
	}
	return nil
}

func TestResolveEditorCmdAndUnifiedDiff(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	got, err := ResolveEditorCmd(env(map[string]string{"VISUAL": `code --wait`, "EDITOR": "nano"}))
	if err != nil || len(got) != 2 || got[0] != "code" || got[1] != "--wait" {
		t.Fatalf("VISUAL precedence = %v, %v", got, err)
	}

	got, err = ResolveEditorCmd(env(map[string]string{"EDITOR": `"/usr/local/bin/my editor" -w`}))
	if err != nil || len(got) != 2 || got[0] != "/usr/local/bin/my editor" || got[1] != "-w" {
		t.Fatalf("quoted EDITOR = %v, %v", got, err)
	}

	got, err = ResolveEditorCmd(env(map[string]string{"EDITOR": `'vim' -u NONE`}))
	if err != nil || len(got) != 3 || got[0] != "vim" || got[1] != "-u" || got[2] != "NONE" {
		t.Fatalf("single-quoted EDITOR = %v, %v", got, err)
	}

	got, err = ResolveEditorCmd(env(map[string]string{}))
	if err != nil || len(got) != 1 || got[0] != "vi" {
		t.Fatalf("fallback editor = %v, %v", got, err)
	}

	if _, err := ResolveEditorCmd(env(map[string]string{"EDITOR": `"unterminated`})); err == nil {
		t.Fatal("expected error for unterminated quote")
	}

	diff := UnifiedDiff("line1\nline2\n", "line1\nline2-edited\n", "doc-1.md")
	if !strings.Contains(diff, "--- a/doc-1.md") || !strings.Contains(diff, "-line2") || !strings.Contains(diff, "+line2-edited") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}
}

func TestRunEditWorkflowCases(t *testing.T) {
	batchCalls := 0
	failBatch := false
	var lastRequiredRev string

	docWithImageOutsideCleanSection := map[string]any{
		"documentId": "doc-e1",
		"title":      "Edit Doc",
		"revisionId": "rev-50",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 9,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Media\n"}}},
								},
							},
							{
								"startIndex": 9, "endIndex": 12,
								"paragraph": map[string]any{
									"elements": []map[string]any{
										{"inlineObjectElement": map[string]any{"inlineObjectId": "img-9"}},
										{"textRun": map[string]any{"content": "\n"}},
									},
								},
							},
							{
								"startIndex": 12, "endIndex": 19,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Notes\n"}}},
								},
							},
							{
								"startIndex": 19, "endIndex": 27,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Old txt\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-e1":
			_ = json.NewEncoder(w).Encode(docWithImageOutsideCleanSection)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			batchCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastRequiredRev = ""
			if wc, ok := body["writeControl"].(map[string]any); ok {
				lastRequiredRev, _ = wc["requiredRevisionId"].(string)
			}
			if failBatch {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid requiredRevisionId"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-e1",
				"writeControl": map[string]any{"requiredRevisionId": "rev-51"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()
	fakeEnv := func(k string) string {
		if k == "EDITOR" {
			return "fake-ed"
		}
		return ""
	}

	// 1. Full-tab edit blocked when non-Markdown exists and --force is false.
	var stderr bytes.Buffer
	runner := &fakeEditorRunner{}
	_, err := RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if _, ok := errors.AsType[*NonMarkdownGuardError](err); !ok {
		t.Fatalf("expected NonMarkdownGuardError, got %v", err)
	}
	if runner.called || !strings.Contains(stderr.String(), "inline image/object") {
		t.Fatalf("expected editor not called and warning printed, called=%v stderr=%q", runner.called, stderr.String())
	}

	// 2. --section Notes ignores image in Media section; no-op skips API and removes temp file.
	stderr.Reset()
	runner = &fakeEditorRunner{}
	res, err := RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", SectionQuery: "Notes", Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if err != nil {
		t.Fatalf("no-op edit error: %v", err)
	}
	if res.Action != "unchanged" || batchCalls != 0 || !strings.Contains(stderr.String(), "No changes made.") {
		t.Fatalf("no-op result=%+v batchCalls=%d stderr=%q", res, batchCalls, stderr.String())
	}
	if _, statErr := os.Stat(runner.lastPath); !os.IsNotExist(statErr) {
		t.Fatalf("temp file not cleaned after no-op: %s", runner.lastPath)
	}

	// 3. --dry-run prints diff to stderr, skips API, cleans temp file.
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("Updated txt\n"), 0o600)
	}}
	res, err = RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", SectionQuery: "Notes", DryRun: true, Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if err != nil {
		t.Fatalf("dry-run error: %v", err)
	}
	if res.Action != "dry_run" || batchCalls != 0 || !strings.Contains(stderr.String(), "+Updated txt") {
		t.Fatalf("dry-run res=%+v batchCalls=%d stderr=%q", res, batchCalls, stderr.String())
	}
	if _, statErr := os.Stat(runner.lastPath); !os.IsNotExist(statErr) {
		t.Fatalf("temp file not cleaned after dry-run: %s", runner.lastPath)
	}

	// 4. Successful section edit pushes with RequiredRevisionId="rev-50" and cleans temp file.
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("New notes\n"), 0o600)
	}}
	res, err = RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", SectionQuery: "Notes", Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if err != nil {
		t.Fatalf("section edit error: %v", err)
	}
	if res.Action != "section_replaced" || res.RevisionID != "rev-51" || lastRequiredRev != "rev-50" {
		t.Fatalf("section edit res=%+v lastRequiredRev=%q", res, lastRequiredRev)
	}
	if _, statErr := os.Stat(runner.lastPath); !os.IsNotExist(statErr) {
		t.Fatalf("temp file not cleaned after success: %s", runner.lastPath)
	}

	// 5. Push failure preserves temp file on disk and prints recovery command to stderr.
	failBatch = true
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("Unsaved work\n"), 0o600)
	}}
	_, err = RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", SectionQuery: "Notes", Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if err == nil {
		t.Fatal("expected push failure error")
	}
	defer os.Remove(runner.lastPath)
	saved, readErr := os.ReadFile(runner.lastPath)
	if readErr != nil || string(saved) != "Unsaved work\n" {
		t.Fatalf("expected temp file preserved with edited content, got %q (%v)", string(saved), readErr)
	}
	if !strings.Contains(stderr.String(), runner.lastPath) || !strings.Contains(stderr.String(), "gsvc docs section replace") {
		t.Fatalf("expected recovery path and command on stderr, got: %q", stderr.String())
	}

	// 6. Editor non-zero exit deletes temp file and never calls BatchUpdate.
	failBatch = false
	beforeCalls := batchCalls
	runner = &fakeEditorRunner{fn: func(_ []string, _ string) error {
		return errors.New("exit status 1")
	}}
	if _, err := RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", SectionQuery: "Notes", Runner: runner, Getenv: fakeEnv, Stderr: &stderr}); err == nil {
		t.Fatal("expected editor error")
	}
	if batchCalls != beforeCalls {
		t.Fatalf("BatchUpdate should not be called when editor exits non-zero")
	}
	if _, statErr := os.Stat(runner.lastPath); !os.IsNotExist(statErr) {
		t.Fatalf("temp file not cleaned after editor error: %s", runner.lastPath)
	}

	// 7. Full-tab edit with --force bypasses guard and recovers with `gsvc docs update` on failure.
	failBatch = true
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("temp file mode = %o, want 0600", info.Mode().Perm())
		}
		return os.WriteFile(p, []byte("Full tab override\n"), 0o600)
	}}
	_, err = RunEdit(ctx, cl, EditOpts{DocID: "doc-e1", TabFlag: "Main", Force: true, Runner: runner, Getenv: fakeEnv, Stderr: &stderr})
	if err == nil {
		t.Fatal("expected push failure on full-tab forced edit")
	}
	defer os.Remove(runner.lastPath)
	if lastRequiredRev != "" {
		t.Fatalf("expected empty requiredRevisionId when --force is set, got %q", lastRequiredRev)
	}
	if !strings.Contains(stderr.String(), "gsvc docs update doc-e1 -f "+runner.lastPath) || !strings.Contains(stderr.String(), `--tab "Main"`) {
		t.Fatalf("expected full-tab recovery command on stderr, got %q", stderr.String())
	}
}

func TestRunEditFlagValidationAndRunnerEdgeCases(t *testing.T) {
	ctx := context.Background()
	cl := &Client{}

	if _, err := RunEdit(ctx, cl, EditOpts{DocID: "doc-1", IncludeHeading: true}); err == nil {
		t.Fatal("expected error for --include-heading without --section")
	}
	if _, err := RunEdit(ctx, cl, EditOpts{DocID: "doc-1", SectionIndex: 1}); err == nil {
		t.Fatal("expected error for --index without --section")
	}

	runner := NewExecEditorRunner(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err := runner.Run(ctx, nil, "ignored.md"); err == nil {
		t.Fatal("expected error for empty editor command parts")
	}
}
