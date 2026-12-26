package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/service"
)

func TestChatPinsCommandMetadata(t *testing.T) {
	root := New().Command(&service.Deps{})
	find := func(name string) *cobra.Command {
		for _, c := range root.Commands() {
			if c.Name() == name {
				return c
			}
		}
		t.Fatalf("missing subcommand %q", name)
		return nil
	}

	pins := find("pins")
	if pins.Flags().Lookup("space") != nil {
		t.Error("chat pins must not define --space")
	}
	if pins.Flags().Lookup("refresh-names") == nil {
		t.Error("chat pins must define --refresh-names")
	}
	if got := pins.Flags().Lookup("limit").DefValue; got != "0" {
		t.Errorf("chat pins --limit default = %q, want 0", got)
	}
	if pins.Flags().Lookup("group") == nil || pins.Flags().Lookup("links") == nil {
		t.Error("chat pins must define --group and --links")
	}

	for _, name := range []string{"pin", "unpin"} {
		c := find(name)
		if c.Annotations[annotationNoDirectory] != "true" {
			t.Errorf("chat %s must declare annotationNoDirectory=true", name)
		}
		if c.Flags().Lookup("refresh-names") != nil {
			t.Errorf("chat %s must not define --refresh-names", name)
		}
		if c.Flags().Lookup("space") == nil {
			t.Errorf("chat %s must define --space", name)
		}
		if c.Flags().Lookup("yes") != nil {
			t.Errorf("chat %s must not require --yes", name)
		}
	}
}

func TestChatPinsCLITextTableJSONAndStderrHygiene(t *testing.T) {
	var (
		mu            sync.Mutex
		requestedMsgs []string
		peopleLookups atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "spaces/A", "displayName": "Alpha",
				"spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES",
			})
		case "/v1/spaces/A/messagePins":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messagePins": []map[string]any{
					{"name": "spaces/A/messagePins/t1.m9", "message": "spaces/A/messages/t1.m9"},
					{"name": "spaces/A/messagePins/t2.m1", "message": "spaces/A/messages/t2.m1"},
				},
			})
		case "/v1/spaces/BAD", "/v1/spaces/BAD2":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": 404, "message": "Space not found"},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "users/999/spaces/A/spaceReadState",
			})
		case "/v1/spaces/A/messages/t1.m9":
			mu.Lock()
			requestedMsgs = append(requestedMsgs, r.URL.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m9",
				"text":       "Release checklist pinned",
				"createTime": "2026-07-25T10:00:00Z",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
			})
		case "/v1/spaces/A/messages/t1.t1":
			mu.Lock()
			requestedMsgs = append(requestedMsgs, r.URL.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.t1",
				"text":       "Q3 Release Thread",
				"createTime": "2026-07-25T09:00:00Z",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
			})
		case "/v1/spaces/A/messages/t2.m1":
			mu.Lock()
			requestedMsgs = append(requestedMsgs, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": 404, "message": "Message deleted"},
			})
		case "/v1/people:batchGet":
			peopleLookups.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"responses": []map[string]any{{
					"requestedResourceName": "people/1",
					"person": map[string]any{
						"names": []map[string]any{{"displayName": "Linh Tran"}},
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	t.Run("default text output renders tree with thread title and pinned summary on stderr", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "table", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"pins", "A"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pins text error: %v", err)
		}
		if !strings.Contains(out.String(), "◆ Alpha") || !strings.Contains(out.String(), "Release checklist pinned") || !strings.Contains(out.String(), "Q3 Release Thread") {
			t.Fatalf("unexpected text stdout:\n%s", out.String())
		}
		if !strings.Contains(errBuf.String(), "warning: 1 pinned message: could not be read") {
			t.Fatalf("missing unreadable-pin warning on stderr:\n%s", errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "scanned 1 space · 1 pinned message · 1 thread") {
			t.Fatalf("missing pinned summary on stderr:\n%s", errBuf.String())
		}
	})

	t.Run("table and --group flat outputs skip thread title fetch", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			format   string
			explicit bool
			args     []string
			wantOut  string
		}{
			{"table", "table", true, []string{"pins", "spaces/A"}, "SENDER"},
			{"group flat", "table", false, []string{"pins", "spaces/A", "--group", "flat"}, "Alpha/t1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mu.Lock()
				requestedMsgs = nil
				mu.Unlock()

				var out, errBuf bytes.Buffer
				cmd := New().Command(testDeps(t, srv, tc.format, tc.explicit, &out))
				cmd.SetOut(&out)
				cmd.SetErr(&errBuf)
				cmd.SetArgs(tc.args)
				if err := cmd.ExecuteContext(context.Background()); err != nil {
					t.Fatalf("pins %s error: %v", tc.name, err)
				}
				if !strings.Contains(out.String(), tc.wantOut) || !strings.Contains(out.String(), "Linh Tran") {
					t.Fatalf("unexpected %s stdout:\n%s", tc.name, out.String())
				}
				mu.Lock()
				msgs := append([]string(nil), requestedMsgs...)
				mu.Unlock()
				for _, p := range msgs {
					if p == "/v1/spaces/A/messages/t1.t1" {
						t.Fatalf("%s output must not fetch thread head message, got %v", tc.name, msgs)
					}
				}
			})
		}
	})

	t.Run("single-space and multi-space total failures return friendly errors", func(t *testing.T) {
		var out bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "text", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pins", "BAD"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not found:") {
			t.Fatalf("single-space err = %v, want friendly not found error", err)
		}

		out.Reset()
		cmd = New().Command(testDeps(t, srv, "text", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pins", "BAD", "BAD2"})
		err = cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "all spaces failed:") || !strings.Contains(err.Error(), "spaces/BAD:") || !strings.Contains(err.Error(), "spaces/BAD2:") {
			t.Fatalf("multi-space total failure err = %v, want per-space breakdown", err)
		}
	})

	t.Run("json output stays pristine even with partial space error and message warning", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "json", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"pins", "A", "BAD"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pins partial-failure error: %v", err)
		}
		var groups []map[string]any
		if err := json.Unmarshal(out.Bytes(), &groups); err != nil {
			t.Fatalf("stdout must remain valid JSON: %v\n%s", err, out.String())
		}
		if len(groups) != 1 {
			t.Fatalf("got %d space groups, want 1", len(groups))
		}
		if !strings.Contains(errBuf.String(), "warning: spaces/BAD:") || !strings.Contains(errBuf.String(), "warning: 1 pinned message: could not be read") {
			t.Fatalf("stderr missing expected warnings:\n%s", errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "scanned 1 space · 1 pinned message") {
			t.Fatalf("stderr missing summary:\n%s", errBuf.String())
		}
	})

	t.Run("refresh-names bypasses cached directory name", func(t *testing.T) {
		var out bytes.Buffer
		deps := testDeps(t, srv, "table", true, &out)
		before := peopleLookups.Load()

		run := func(args ...string) {
			t.Helper()
			out.Reset()
			c := New().Command(deps)
			c.SetOut(&out)
			c.SetErr(new(bytes.Buffer))
			c.SetArgs(args)
			if err := c.ExecuteContext(context.Background()); err != nil {
				t.Fatalf("pins %v error: %v", args, err)
			}
		}

		run("pins", "spaces/A")
		run("pins", "spaces/A")
		if got := peopleLookups.Load() - before; got != 1 {
			t.Fatalf("expected 1 people lookup before --refresh-names, got %d", got)
		}

		run("pins", "spaces/A", "--refresh-names")
		if got := peopleLookups.Load() - before; got != 2 {
			t.Fatalf("expected 2 people lookups after --refresh-names, got %d", got)
		}
	})

	t.Run("fails fast locally on invalid space ID or --group without calling NewClient", func(t *testing.T) {
		for _, args := range [][]string{
			{"pins", "Backend Team"},
			{"pins", "linh@example.com"},
			{"pins", "spaces/.."},
			{"pins", "spaces/A", "--group", "sideways"},
		} {
			var out bytes.Buffer
			deps := testDeps(t, srv, "text", false, &out)
			deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
				t.Fatalf("NewClient must not be called for invalid args %v", args)
				return nil, nil
			}
			cmd := New().Command(deps)
			cmd.SetOut(&out)
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(args)
			if err := cmd.ExecuteContext(context.Background()); err == nil {
				t.Errorf("pins %v succeeded, want validation error", args)
			}
		}
	})
}

func TestChatPinAndUnpinCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/spaces/A/messagePins":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "spaces/A/messagePins/t1.m1",
				"message": body["message"],
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/spaces/A/messagePins/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/spaces/NOSCOPE/messagePins":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    403,
					"message": "Request had insufficient authentication scopes.",
					"errors":  []map[string]any{{"reason": "ACCESS_TOKEN_SCOPE_INSUFFICIENT"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	t.Run("pin text table and json", func(t *testing.T) {
		var out bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "table", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pin", "A/t1/m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pin text error: %v", err)
		}
		if out.String() != "Pinned message A/t1/m1\n" {
			t.Fatalf("pin text = %q", out.String())
		}

		out.Reset()
		cmd = New().Command(testDeps(t, srv, "table", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pin", "t1.m1", "--space", "A"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pin table error: %v", err)
		}
		if !strings.Contains(out.String(), "ACTION") || !strings.Contains(out.String(), "pinned") || !strings.Contains(out.String(), "A/t1/m1") {
			t.Fatalf("pin table = %q", out.String())
		}

		out.Reset()
		cmd = New().Command(testDeps(t, srv, "json", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pin", "A/t1/m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pin json error: %v", err)
		}
		var got PinResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("pin json unmarshal error: %v\n%s", err, out.String())
		}
		if got.Action != "pinned" || got.MessageID != "A/t1/m1" || got.Name != "spaces/A/messagePins/t1.m1" {
			t.Fatalf("pin json = %+v", got)
		}
	})

	t.Run("unpin by message ID and pin resource name across text table json", func(t *testing.T) {
		var out bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "table", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"unpin", "spaces/A/messagePins/t1.m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("unpin text error: %v", err)
		}
		if out.String() != "Unpinned message A/t1/m1\n" {
			t.Fatalf("unpin text = %q", out.String())
		}

		out.Reset()
		cmd = New().Command(testDeps(t, srv, "table", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"unpin", "A/t1/m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("unpin table error: %v", err)
		}
		if !strings.Contains(out.String(), "ACTION") || !strings.Contains(out.String(), "unpinned") || !strings.Contains(out.String(), "A/t1/m1") {
			t.Fatalf("unpin table = %q", out.String())
		}

		out.Reset()
		cmd = New().Command(testDeps(t, srv, "json", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"unpin", "spaces/A/messagePins/t1.m1"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("unpin json error: %v", err)
		}
		var got PinResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("unpin json unmarshal error: %v\n%s", err, out.String())
		}
		if got.Action != "unpinned" || got.MessageID != "A/t1/m1" || got.Name != "spaces/A/messagePins/t1.m1" {
			t.Fatalf("unpin json = %+v", got)
		}
	})

	t.Run("missing pins scope maps to friendly auth login error", func(t *testing.T) {
		var out bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "text", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"pin", "NOSCOPE/t1/m1"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "gsvc auth login") {
			t.Fatalf("err = %v, want friendly scope error", err)
		}
	})

	t.Run("pin and unpin fail fast locally on invalid space or conflict before NewClient", func(t *testing.T) {
		for _, args := range [][]string{
			{"pins", "A", "--limit", "-1"},
			{"pin", "t1.m1", "--space", "Backend Team"},
			{"pin", "A/t1/m1", "--space", "B"},
			{"unpin", "spaces/A/messagePins/t1.m1", "--space", "B"},
			{"unpin", "spaces/A/messagePins/.."},
		} {
			var out bytes.Buffer
			deps := testDeps(t, srv, "text", false, &out)
			deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
				t.Fatalf("NewClient must not be called for invalid args %v", args)
				return nil, nil
			}
			cmd := New().Command(deps)
			cmd.SetOut(&out)
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(args)
			if err := cmd.ExecuteContext(context.Background()); err == nil {
				t.Errorf("%v succeeded, want validation error", args)
			}
		}
	})
}
