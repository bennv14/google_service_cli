// internal/service/docs/cmd_test.go
package docs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/api/option"

	"github.com/bennv14/google_service_cli/internal/output"
	"github.com/bennv14/google_service_cli/internal/service"
)

func setupTestDeps(srv *httptest.Server, format string, explicit bool, buf *bytes.Buffer) *service.Deps {
	testClientOpts = []option.ClientOption{option.WithEndpoint(srv.URL + "/"), option.WithoutAuthentication()}
	return &service.Deps{
		OutputFormat:   format,
		OutputExplicit: explicit,
		NewOut:         func(f string) output.Writer { return output.NewWriter(f, buf) },
		Out:            output.NewWriter(format, buf),
		NewClient: func(ctx context.Context, scopes ...string) (*http.Client, error) {
			return srv.Client(), nil
		},
	}
}

func TestDocsServiceNameAndScopes(t *testing.T) {
	s := New()
	if s.Name() != "docs" {
		t.Fatalf("Name() = %q, want %q", s.Name(), "docs")
	}
	scopes := s.Scopes()
	for _, want := range []string{ScopeDocuments, ScopeReadonly, ScopeDriveReadonly} {
		if !slices.Contains(scopes, want) {
			t.Fatalf("missing scope %q in %v", want, scopes)
		}
	}
	if slices.Contains(scopes, "https://www.googleapis.com/auth/drive") {
		t.Fatal("full drive write scope must never be requested")
	}
	scopes[0] = "mutated"
	if OAuthScopes[0] == "mutated" {
		t.Fatal("Scopes() must return a defensive copy of OAuthScopes")
	}
}

func TestReadAndExportCommands(t *testing.T) {
	var requestedScope string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-1":
			_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-1", "rev-1"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files/doc-1/export"):
			_, _ = w.Write([]byte("# Exported\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer func() { testClientOpts = nil }()

	// 1. info accepts full Google Docs URL and outputs table/json.
	var buf bytes.Buffer
	deps := setupTestDeps(srv, "json", true, &buf)
	deps.NewClient = func(ctx context.Context, scopes ...string) (*http.Client, error) {
		if len(scopes) > 0 {
			requestedScope = scopes[0]
		}
		return srv.Client(), nil
	}
	cmd := New().Command(deps)
	cmd.SetArgs([]string{"info", "https://docs.google.com/document/d/doc-1/edit?tab=t.0"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("info: %v", err)
	}
	if requestedScope != ScopeReadonly {
		t.Fatalf("info requested scope %q, want %q", requestedScope, ScopeReadonly)
	}
	if !strings.Contains(buf.String(), `"documentId": "doc-1"`) {
		t.Fatalf("info json = %s", buf.String())
	}

	// 2. read defaults naturally to clean Markdown text when OutputExplicit is false.
	buf.Reset()
	deps = setupTestDeps(srv, "table", false, &buf)
	cmd = New().Command(deps)
	cmd.SetArgs([]string{"read", "doc-1"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("read default: %v", err)
	}
	if buf.String() != "# Intro\n\nHello\n" {
		t.Fatalf("read default text = %q, want %q", buf.String(), "# Intro\n\nHello\n")
	}

	// 3. read -o json overrides natural default and emits structured JSON.
	buf.Reset()
	deps = setupTestDeps(srv, "json", true, &buf)
	cmd = New().Command(deps)
	cmd.SetArgs([]string{"read", "doc-1", "--section", "Intro"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("read json: %v", err)
	}
	var parsed DocumentContent
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid read json: %v\n%s", err, buf.String())
	}
	if parsed.Markdown != "Hello" || parsed.Section == nil || parsed.Section.Title != "Intro" {
		t.Fatalf("parsed read content = %+v", parsed)
	}

	// 4. export uses drive.readonly, writes file, and sends confirmation to stderr only.
	outFile := filepath.Join(t.TempDir(), "doc.md")
	buf.Reset()
	var stdoutBuf, stderrBuf bytes.Buffer
	deps = setupTestDeps(srv, "table", false, &buf)
	deps.NewClient = func(ctx context.Context, scopes ...string) (*http.Client, error) {
		if len(scopes) > 0 {
			requestedScope = scopes[0]
		}
		return srv.Client(), nil
	}
	cmd = New().Command(deps)
	cmd.SetOut(&stdoutBuf)
	cmd.SetErr(&stderrBuf)
	cmd.SetArgs([]string{"export", "doc-1", "--out", outFile})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("export: %v", err)
	}
	if requestedScope != ScopeDriveReadonly {
		t.Fatalf("export scope = %q, want %q", requestedScope, ScopeDriveReadonly)
	}
	if stdoutBuf.Len() != 0 || !strings.Contains(stderrBuf.String(), "Exported to ") {
		t.Fatalf("stdout=%q stderr=%q", stdoutBuf.String(), stderrBuf.String())
	}
	b, err := os.ReadFile(outFile)
	if err != nil || string(b) != "# Exported\n" {
		t.Fatalf("exported file = %q, %v", string(b), err)
	}

	// 5. read --format text renders plain text without Markdown formatting.
	buf.Reset()
	deps = setupTestDeps(srv, "table", false, &buf)
	cmd = New().Command(deps)
	cmd.SetArgs([]string{"read", "doc-1", "--format", "text"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("read format text: %v", err)
	}
	if buf.String() != "Intro\n\nHello\n" {
		t.Fatalf("read plain text = %q, want %q", buf.String(), "Intro\n\nHello\n")
	}

	// 6. export to stdout streams bytes directly to stdout and keeps stderr empty.
	stdoutBuf.Reset()
	stderrBuf.Reset()
	deps = setupTestDeps(srv, "table", false, &buf)
	cmd = New().Command(deps)
	cmd.SetOut(&stdoutBuf)
	cmd.SetErr(&stderrBuf)
	cmd.SetArgs([]string{"export", "doc-1", "--format", "md"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("export stdout: %v", err)
	}
	if stdoutBuf.String() != "# Exported\n" || stderrBuf.Len() != 0 {
		t.Fatalf("export stdout=%q stderr=%q", stdoutBuf.String(), stderrBuf.String())
	}
}

func TestReadFlagValidation(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	defer func() { testClientOpts = nil }()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"read", "doc-1", "--format", "yaml"}, "invalid --format"},
		{[]string{"read", "doc-1", "--include-heading"}, "--include-heading requires --section"},
		{[]string{"read", "doc-1", "--index", "-1"}, "--index must be >= 1"},
		{[]string{"read", "doc-1", "--index", "0"}, "--index must be >= 1"},
		{[]string{"read", "doc-1", "--section", "Intro", "--index", "0"}, "--index must be >= 1"},
		{[]string{"read", "doc-1", "--index", "1"}, "--index requires --section"},
		{[]string{"section", "read", "doc-1", "Intro", "--index", "0"}, "--index must be >= 1"},
		{[]string{"section", "replace", "doc-1", "Intro", "--index", "0", "hi"}, "--index must be >= 1"},
		{[]string{"section", "append", "doc-1", "Intro", "--index", "0", "hi"}, "--index must be >= 1"},
		{[]string{"edit", "doc-1", "--section", "Intro", "--index", "0"}, "--index must be >= 1"},
	}

	for _, tc := range cases {
		var buf bytes.Buffer
		deps := setupTestDeps(srv, "table", false, &buf)
		cmd := New().Command(deps)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(tc.args)
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: got err=%v, want substring %q", tc.args, err, tc.want)
		}
	}
}

func TestFriendlyErrorsMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.Contains(p, "404"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Requested entity was not found."}}`))
		case strings.Contains(p, "403-docs-disabled"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Google Docs API has not been used in project 123 or SERVICE_DISABLED"}}`))
		case strings.Contains(p, "403-drive-disabled"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Google Drive API has not been used in project 123"}}`))
		case strings.Contains(p, "403-scope"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Request had insufficient authentication scopes."}}`))
		case strings.Contains(p, "403-perm"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"The caller does not have permission"}}`))
		case strings.Contains(p, "400-rev"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid requiredRevisionId: mismatch"}}`))
		case strings.Contains(p, "403-not-exportable"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Export only supports Docs Editors files.","errors":[{"reason":"fileNotExportable","message":"Export only supports Docs Editors files."}]}}`))
		case strings.Contains(p, "400-conversion-unsupported"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"The requested conversion is not supported.","errors":[{"reason":"conversionUnsupported","message":"The requested conversion is not supported."}]}}`))
		case strings.Contains(p, "400-notdoc"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"This operation is not supported for this document"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer func() { testClientOpts = nil }()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"info", "404-id"}, "document not found (verify document ID or URL)"},
		{[]string{"info", "403-docs-disabled"}, "https://console.cloud.google.com/apis/library/docs.googleapis.com"},
		{[]string{"export", "403-drive-disabled"}, "https://console.cloud.google.com/apis/library/drive.googleapis.com"},
		{[]string{"info", "403-scope"}, "missing OAuth scopes: run 'gsvc auth login' again"},
		{[]string{"info", "403-perm"}, "permission denied (ensure your account has access to this document)"},
		{[]string{"info", "400-rev"}, "document was modified concurrently (revision conflict)"},
		{[]string{"info", "400-notdoc"}, "file is not a Google Doc"},
		{[]string{"export", "403-not-exportable"}, "file is not a Google Doc"},
		{[]string{"export", "400-conversion-unsupported"}, "file is not a Google Doc"},
	}

	for _, tc := range cases {
		var buf bytes.Buffer
		deps := setupTestDeps(srv, "json", true, &buf)
		cmd := New().Command(deps)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(tc.args)
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: got err=%v, want substring %q", tc.args, err, tc.want)
		}
	}
}

func TestWriteSectionAndEditCommands(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "fake-ed")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-created",
				"title":      "Plan",
				"revisionId": "rev-1",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-1":
			_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-1", "rev-2"))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-1",
				"writeControl": map[string]any{"requiredRevisionId": "rev-3"},
				"replies":      []map[string]any{{"replaceAllText": map[string]any{"occurrencesChanged": 1}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer func() {
		testClientOpts = nil
		testEditorRunner = nil
	}()

	runJSON := func(args []string, stdin string) (map[string]any, string) {
		t.Helper()
		var outBuf, errBuf bytes.Buffer
		deps := setupTestDeps(srv, "json", true, &outBuf)
		cmd := New().Command(deps)
		cmd.SetErr(&errBuf)
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("cmd %v failed: %v", args, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(outBuf.Bytes(), &obj); err != nil {
			t.Fatalf("cmd %v produced invalid JSON stdout: %v\nstdout=%q\nstderr=%q", args, err, outBuf.String(), errBuf.String())
		}
		return obj, errBuf.String()
	}

	// create (empty and with text)
	obj, _ := runJSON([]string{"create", "Plan"}, "")
	if obj["documentId"] != "doc-created" {
		t.Fatalf("create json = %+v", obj)
	}

	// append via piped stdin
	obj, _ = runJSON([]string{"append", "doc-1"}, "Piped line")
	if obj["action"] != "appended" {
		t.Fatalf("append json = %+v", obj)
	}

	// insert at index
	obj, _ = runJSON([]string{"insert", "doc-1", "--at", "7", "Inserted"}, "")
	if obj["action"] != "inserted" {
		t.Fatalf("insert json = %+v", obj)
	}

	// replace
	obj, _ = runJSON([]string{"replace", "doc-1", "Hello", "Hi", "--match-case"}, "")
	if obj["occurrencesChanged"].(float64) != 1 {
		t.Fatalf("replace json = %+v", obj)
	}

	// update via --file
	mdFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(mdFile, []byte("# Updated\n\nBody"), 0o600); err != nil {
		t.Fatal(err)
	}
	obj, _ = runJSON([]string{"update", "doc-1", "-f", mdFile}, "")
	if obj["action"] != "updated" {
		t.Fatalf("update json = %+v", obj)
	}

	// clear
	obj, _ = runJSON([]string{"clear", "doc-1"}, "")
	if obj["action"] != "cleared" {
		t.Fatalf("clear json = %+v", obj)
	}

	// section list
	obj, _ = runJSON([]string{"section", "list", "doc-1"}, "")
	if len(obj["sections"].([]any)) != 1 {
		t.Fatalf("section list json = %+v", obj)
	}

	// section read defaults to text when OutputExplicit is false
	var secTextBuf bytes.Buffer
	depsText := setupTestDeps(srv, "table", false, &secTextBuf)
	cmdSecRead := New().Command(depsText)
	cmdSecRead.SetArgs([]string{"sec", "read", "doc-1", "Intro"})
	if err := cmdSecRead.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("sec read: %v", err)
	}
	if secTextBuf.String() != "Hello\n" {
		t.Fatalf("sec read text = %q, want %q", secTextBuf.String(), "Hello\n")
	}

	// section replace & section append
	obj, _ = runJSON([]string{"section", "replace", "doc-1", "Intro", "New body"}, "")
	if obj["action"] != "section_replaced" {
		t.Fatalf("section replace json = %+v", obj)
	}
	obj, _ = runJSON([]string{"section", "append", "doc-1", "Intro", "More text"}, "")
	if obj["action"] != "section_appended" {
		t.Fatalf("section append json = %+v", obj)
	}

	// edit with --dry-run keeps stdout pristine JSON while diff prints to stderr
	testEditorRunner = &fakeEditorRunner{fn: func(_ []string, p string) error {
		return os.WriteFile(p, []byte("# Intro\n\nEdited\n"), 0o600)
	}}
	obj, errOut := runJSON([]string{"edit", "doc-1", "--dry-run"}, "")
	if obj["action"] != "dry_run" || !strings.Contains(errOut, "+Edited") {
		t.Fatalf("edit dry-run json=%+v stderr=%q", obj, errOut)
	}

	// edit unchanged prints "No changes made." to stderr while stdout remains valid JSON
	testEditorRunner = &fakeEditorRunner{}
	obj, errOut = runJSON([]string{"edit", "doc-1"}, "")
	if obj["action"] != "unchanged" || !strings.Contains(errOut, "No changes made.") {
		t.Fatalf("edit unchanged json=%+v stderr=%q", obj, errOut)
	}
}

func TestLocalValidationBeforeAuth(t *testing.T) {
	deps := &service.Deps{
		Out: output.NewWriter("json", &bytes.Buffer{}),
		NewClient: func(ctx context.Context, scopes ...string) (*http.Client, error) {
			t.Fatal("NewClient must not be called when local validation fails")
			return nil, nil
		},
	}

	invalidInvocations := [][]string{
		{"info", "https://drive.google.com/file/d/123"},
		{"read", "doc-1", "--format", "bogus"},
		{"read", "doc-1", "--include-heading"},
		{"export", "doc-1", "--format", "xlsx"},
		{"insert", "doc-1", "--at", "0", "hi"},
		{"replace", "doc-1", "", "x"},
		{"update", "doc-1", "--revision", "r1", "--force", "hi"},
		{"update", "doc-1"},
		{"edit", "doc-1", "--include-heading"},
		{"edit", "doc-1", "--index", "0"},
		{"edit", "doc-1", "--section", "   "},
		{"read", "doc-1", "--section", "   "},
		{"section", "read", "doc-1", "Intro", "--index", "0"},
		{"section", "read", "doc-1", "   "},
		{"section", "replace", "doc-1", "   ", "body"},
		{"section", "append", "doc-1", "   ", "body"},
	}

	for _, args := range invalidInvocations {
		cmd := New().Command(deps)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(context.Background()); err == nil {
			t.Fatalf("expected validation error for %v", args)
		}
	}
}

func TestNonMarkdownGuardDoesNotDuplicateStderrWarning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-img" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-img",
				"title":      "With Image",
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
											"elements":       []map[string]any{{"textRun": map[string]any{"content": "Intro\n"}}},
										},
									},
									{
										"startIndex": 7, "endIndex": 10,
										"paragraph": map[string]any{
											"elements": []map[string]any{
												{"inlineObjectElement": map[string]any{"inlineObjectId": "img-1"}},
												{"textRun": map[string]any{"content": "\n"}},
											},
										},
									},
								},
							},
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	defer func() { testClientOpts = nil }()

	for _, args := range [][]string{
		{"update", "doc-img", "new text"},
		{"section", "replace", "doc-img", "Intro", "new text"},
	} {
		var outBuf, errBuf bytes.Buffer
		deps := setupTestDeps(srv, "json", true, &outBuf)
		cmd := New().Command(deps)
		cmd.SilenceErrors = true
		cmd.SilenceUsage = true
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "inline image/object") {
			t.Fatalf("args %v: expected NonMarkdownGuardError, got %v", args, err)
		}
		if errBuf.Len() != 0 {
			t.Fatalf("args %v: expected empty stderr (no duplicate warning before root error print), got %q", args, errBuf.String())
		}
	}
}
