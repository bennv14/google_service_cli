package docs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	// Prefix and suffix context lines are preserved around a middle edit.
	ctxDiff := UnifiedDiff("head\nold1\nold2\ntail\n", "head\nnew1\nold2\ntail\n", "doc-ctx.md")
	wantCtx := "--- a/doc-ctx.md\n+++ b/doc-ctx.md\n@@ -1,4 +1,4 @@\n head\n-old1\n+new1\n old2\n tail\n"
	if ctxDiff != wantCtx {
		t.Fatalf("ctxDiff mismatch:\ngot:\n%s\nwant:\n%s", ctxDiff, wantCtx)
	}

	// Fallback when differing middle exceeds DP cell limit preserves prefix/suffix
	// and emits all oldMid lines before all newMid lines.
	fallback := unifiedDiffWithLimit("head\na\nb\nc\ntail\n", "head\nx\nb\ny\ntail\n", "doc-big.md", 4)
	wantFallback := "--- a/doc-big.md\n+++ b/doc-big.md\n@@ -1,5 +1,5 @@\n head\n-a\n-b\n-c\n+x\n+b\n+y\n tail\n"
	if fallback != wantFallback {
		t.Fatalf("fallback diff mismatch:\ngot:\n%s\nwant:\n%s", fallback, wantFallback)
	}

	// Verify UnifiedDiff handles >maxDiffCells differing middle without blowing up memory.
	oldBig := make([]string, 1502)
	newBig := make([]string, 1502)
	oldBig[0], newBig[0] = "prefix", "prefix"
	oldBig[1501], newBig[1501] = "suffix", "suffix"
	for i := 1; i <= 1500; i++ {
		oldBig[i] = "old-" + strings.Repeat("a", i%5+1)
		newBig[i] = "new-" + strings.Repeat("b", i%5+1)
	}
	bigDiff := UnifiedDiff(strings.Join(oldBig, "\n"), strings.Join(newBig, "\n"), "big.md")
	if !strings.Contains(bigDiff, " prefix\n-old-") || !strings.Contains(bigDiff, "+new-") || !strings.HasSuffix(bigDiff, " suffix\n") {
		t.Fatalf("large UnifiedDiff did not preserve expected fallback structure")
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
	if runner.called || !strings.Contains(err.Error(), "inline image/object") || !strings.Contains(err.Error(), "gsvc docs edit") {
		t.Fatalf("expected editor not called and descriptive guard error, called=%v err=%q", runner.called, err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no duplicate warning written to stderr before returning guard error, got %q", stderr.String())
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
	wantForceRecovery := fmt.Sprintf(`gsvc docs update doc-e1 -f %q --tab "Main" --force`, runner.lastPath)
	if !strings.Contains(stderr.String(), wantForceRecovery) {
		t.Fatalf("expected full-tab recovery command %q on stderr, got %q", wantForceRecovery, stderr.String())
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

func TestRunEditRecoveryCommandPreservesURLTabAndSectionFlags(t *testing.T) {
	docMultiTab := map[string]any{
		"documentId": "doc-e2",
		"title":      "Multi Tab Doc",
		"revisionId": "rev-10",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "First\n"}}},
								},
							},
						},
					},
				},
			},
			{
				"tabProperties": map[string]any{"tabId": "t.2", "title": "Second"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Notes\n"}}},
								},
							},
							{
								"startIndex": 8, "endIndex": 15,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Note 1\n"}}},
								},
							},
							{
								"startIndex": 15, "endIndex": 22,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Notes\n"}}},
								},
							},
							{
								"startIndex": 22, "endIndex": 29,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Note 2\n"}}},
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-e2":
			_ = json.NewEncoder(w).Encode(docMultiTab)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid requiredRevisionId"}}`))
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

	// 1. Section edit via URL ?tab=t.2 with --index and --include-heading preserves all flags in recovery cmd.
	var stderr bytes.Buffer
	runner := &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("# Notes\n\nEdited\n"), 0o600)
	}}
	_, err := RunEdit(ctx, cl, EditOpts{
		DocID:          "doc-e2",
		URLTabID:       "t.2",
		SectionQuery:   "Notes",
		SectionIndex:   2,
		IncludeHeading: true,
		Runner:         runner,
		Getenv:         fakeEnv,
		Stderr:         &stderr,
	})
	if err == nil {
		t.Fatal("expected push failure error")
	}
	defer os.Remove(runner.lastPath)
	out := stderr.String()
	wantSection := fmt.Sprintf(`Recover with: gsvc docs section replace doc-e2 "Notes" -f %q --index 2 --include-heading --tab "t.2"`, runner.lastPath)
	if !strings.Contains(out, wantSection) {
		t.Fatalf("section recovery command mismatch:\ngot:  %q\nwant: %q", out, wantSection)
	}

	// 2. Full-tab edit via URL ?tab=t.2 includes --tab "t.2" in recovery cmd.
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("Full edit\n"), 0o600)
	}}
	_, err = RunEdit(ctx, cl, EditOpts{
		DocID:    "doc-e2",
		URLTabID: "t.2",
		Runner:   runner,
		Getenv:   fakeEnv,
		Stderr:   &stderr,
	})
	if err == nil {
		t.Fatal("expected push failure error")
	}
	defer os.Remove(runner.lastPath)
	out = stderr.String()
	wantFull := fmt.Sprintf(`Recover with: gsvc docs update doc-e2 -f %q --tab "t.2"`, runner.lastPath)
	if !strings.Contains(out, wantFull) {
		t.Fatalf("full-tab recovery command mismatch:\ngot:  %q\nwant: %q", out, wantFull)
	}

	// 3. Explicit TabFlag takes precedence over URLTabID in recovery cmd.
	stderr.Reset()
	runner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("Override tab\n"), 0o600)
	}}
	_, err = RunEdit(ctx, cl, EditOpts{
		DocID:    "doc-e2",
		TabFlag:  "Main",
		URLTabID: "t.2",
		Runner:   runner,
		Getenv:   fakeEnv,
		Stderr:   &stderr,
	})
	if err == nil {
		t.Fatal("expected push failure error")
	}
	defer os.Remove(runner.lastPath)
	out = stderr.String()
	if !strings.Contains(out, `--tab "Main"`) || strings.Contains(out, `--tab "t.2"`) {
		t.Fatalf("expected TabFlag to take precedence over URLTabID, got %q", out)
	}
}

func TestRunEditDefaultRunnerRoutesStdoutToStderr(t *testing.T) {
	// Verify defaultEditorRunner fallback when opts.Stderr is nil uses os.Stderr (not os.Stdout or io.Discard).
	nilRunner, ok := defaultEditorRunner(nil).(*execEditorRunner)
	if !ok {
		t.Fatal("expected *execEditorRunner from defaultEditorRunner(nil)")
	}
	if nilRunner.stdout != os.Stderr || nilRunner.stderr != os.Stderr {
		t.Fatalf("defaultEditorRunner(nil) streams = (%v, %v), want (os.Stderr, os.Stderr)", nilRunner.stdout, nilRunner.stderr)
	}

	// Verify RunEdit with Runner == nil routes editor stdout to opts.Stderr and leaves os.Stdout clean.
	doc := map[string]any{
		"documentId": "doc-e3",
		"title":      "Stream Doc",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"textRun": map[string]any{"content": "Hello\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-e3" {
			_ = json.NewEncoder(w).Encode(doc)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	origStdout := os.Stdout
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = pw
	defer func() {
		os.Stdout = origStdout
		_ = pr.Close()
	}()

	var stderr bytes.Buffer
	res, runErr := RunEdit(context.Background(), testClient(t, srv), EditOpts{
		DocID:  "doc-e3",
		Stderr: &stderr,
		Getenv: func(k string) string {
			if k == "EDITOR" {
				return `sh -c 'printf from-editor-stdout' _`
			}
			return ""
		},
	})

	_ = pw.Close()
	var stdoutBuf bytes.Buffer
	_, _ = stdoutBuf.ReadFrom(pr)
	os.Stdout = origStdout

	if runErr != nil {
		t.Fatalf("RunEdit error: %v", runErr)
	}
	if res.Action != "unchanged" {
		t.Fatalf("expected unchanged action, got %+v", res)
	}
	if stdoutBuf.Len() != 0 {
		t.Fatalf("expected os.Stdout to remain empty, got %q", stdoutBuf.String())
	}
	if !strings.Contains(stderr.String(), "from-editor-stdout") {
		t.Fatalf("expected editor stdout on opts.Stderr, got %q", stderr.String())
	}
}

func TestSplitCommandLinePreservesWindowsPathsInDoubleQuotes(t *testing.T) {
	got, err := splitCommandLine(`"C:\Program Files\Vim\vim.exe" --wait "my \"arg\"" "dir\\"`)
	if err != nil {
		t.Fatalf("splitCommandLine error: %v", err)
	}
	want := []string{`C:\Program Files\Vim\vim.exe`, `--wait`, `my "arg"`, `dir\`}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRunEditSectionIncludesTrailingHRAndGuardsTrailingPositionedObject(t *testing.T) {
	hrDoc := map[string]any{
		"documentId": "doc-edit-hr",
		"title":      "Edit HR",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{
										"namedStyleType": "NORMAL_TEXT",
										"borderBottom":   map[string]any{"width": map[string]any{"magnitude": 1, "unit": "PT"}},
									},
									"elements": []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	posDoc := map[string]any{
		"documentId": "doc-edit-pos",
		"title":      "Edit Pos",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle":      map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"positionedObjectIds": []string{"kix.float1"},
									"elements":            []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/documents/doc-edit-hr":
			_ = json.NewEncoder(w).Encode(hrDoc)
		case "/v1/documents/doc-edit-pos":
			_ = json.NewEncoder(w).Encode(posDoc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)

	// RunEdit --section must populate temp file with trailing HR "---\n".
	var captured string
	runner := &fakeEditorRunner{
		fn: func(_ []string, path string) error {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			captured = string(b)
			return nil
		},
	}
	var stderr bytes.Buffer
	res, err := RunEdit(context.Background(), cl, EditOpts{
		DocID:        "doc-edit-hr",
		SectionQuery: "Intro",
		Runner:       runner,
		Getenv:       func(string) string { return "vi" },
		Stderr:       &stderr,
	})
	if err != nil || res.Action != "unchanged" {
		t.Fatalf("RunEdit trailing HR = (%+v, %v)", res, err)
	}
	if captured != "---\n" {
		t.Fatalf("editor initial content = %q, want %q", captured, "---\n")
	}

	// RunEdit --section must block on trailing PositionedObjectIds without --force.
	blockedRunner := &fakeEditorRunner{}
	_, err = RunEdit(context.Background(), cl, EditOpts{
		DocID:        "doc-edit-pos",
		SectionQuery: "Intro",
		Runner:       blockedRunner,
		Getenv:       func(string) string { return "vi" },
		Stderr:       &stderr,
	})
	if _, ok := errors.AsType[*NonMarkdownGuardError](err); !ok {
		t.Fatalf("expected NonMarkdownGuardError, got %v", err)
	}
	if blockedRunner.called {
		t.Fatal("editor runner must not be invoked when NonMarkdownGuardError blocks edit")
	}
}
