package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatEditCLI(t *testing.T) {
	var gotText, gotMarkupSyntax, gotMask string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/spaces/A/messages/t1.m1":
			gotMask = r.URL.Query().Get("updateMask")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotText, _ = body["text"].(string)
			gotMarkupSyntax, _ = body["markupSyntax"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       body["text"],
				"createTime": "2026-11-14T10:00:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
			})
		case r.URL.Path == "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	t.Run("positional text renders table and sets MARKUP_SYNTAX_CHAT", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "table", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"edit", "A/t1/m1", "new body"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("ExecuteContext error: %v", err)
		}
		if gotMask != "text" {
			t.Fatalf("updateMask = %q, want text", gotMask)
		}
		if gotMarkupSyntax != "MARKUP_SYNTAX_CHAT" {
			t.Fatalf("markupSyntax = %q, want MARKUP_SYNTAX_CHAT", gotMarkupSyntax)
		}
		if !strings.Contains(out.String(), "TIME") || !strings.Contains(out.String(), "new body") {
			t.Fatalf("table output = %q", out.String())
		}
	})

	t.Run("multi-line stdin via URL preserves newlines and sets MARKUP_SYNTAX_CHAT", func(t *testing.T) {
		const multiLine = "line 1\nline 2\nline 3\n"
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "json", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetIn(strings.NewReader(multiLine))
		cmd.SetArgs([]string{"edit", "https://chat.google.com/room/A/t1/m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("ExecuteContext error: %v", err)
		}
		if gotMask != "text" {
			t.Fatalf("updateMask = %q, want text", gotMask)
		}
		if gotText != multiLine {
			t.Fatalf("request text = %q, want %q", gotText, multiLine)
		}
		if gotMarkupSyntax != "MARKUP_SYNTAX_CHAT" {
			t.Fatalf("request markupSyntax = %q, want MARKUP_SYNTAX_CHAT", gotMarkupSyntax)
		}
		var decoded MessageInfo
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, out.String())
		}
		if decoded.Text != multiLine {
			t.Fatalf("decoded.Text = %q, want %q", decoded.Text, multiLine)
		}
	})

	t.Run("empty text fails fast before NewClient", func(t *testing.T) {
		var out bytes.Buffer
		deps := testDeps(t, srv, "text", false, &out)
		deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
			t.Fatal("NewClient must not be called when edit text is empty")
			return nil, nil
		}
		cmd := New().Command(deps)
		cmd.SilenceUsage = true
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetIn(strings.NewReader("   "))
		cmd.SetArgs([]string{"edit", "A/t1/m1"})
		if err := cmd.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("err = %v, want empty text error", err)
		}
	})
}
