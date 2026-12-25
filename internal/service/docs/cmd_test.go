// internal/service/docs/cmd_test.go
package docs

import (
	"bytes"
	"context"
	"encoding/json"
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
		{[]string{"read", "doc-1", "--index", "1"}, "--index requires --section"},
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
	}

	for _, tc := range cases {
		var buf bytes.Buffer
		deps := setupTestDeps(srv, "json", true, &buf)
		cmd := New().Command(deps)
		cmd.SetArgs(tc.args)
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: got err=%v, want substring %q", tc.args, err, tc.want)
		}
	}
}
