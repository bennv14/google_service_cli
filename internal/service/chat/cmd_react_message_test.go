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

func TestChatReactCLIAndFriendlyScopeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/spaces/A/messages/t1.m1/reactions" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    403,
					"message": "Request had insufficient authentication scopes.",
					"errors": []map[string]any{
						{"reason": "ACCESS_TOKEN_SCOPE_INSUFFICIENT"},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"react", "A/t1/m1", "👍"})
	err := cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "gsvc auth login") {
		t.Fatalf("err = %v, want friendly scope error", err)
	}
}

func TestChatReactCLIAddAndRemoveAcrossFormats(t *testing.T) {
	const heart = "❤️" // U+2764 U+FE0F (multi-codepoint VS16)

	var addedEmoji, deletedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/spaces/A/messages/t1.m1/reactions":
			var body struct {
				Emoji struct {
					Unicode string `json:"unicode"`
				} `json:"emoji"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			addedEmoji = body.Emoji.Unicode
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":  "spaces/A/messages/t1.m1/reactions/r1",
				"emoji": map[string]any{"unicode": body.Emoji.Unicode},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "users/99/spaces/A/spaceReadState",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/spaces/A/messages/t1.m1/reactions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reactions": []map[string]any{
					{
						"name":  "spaces/A/messages/t1.m1/reactions/r-heart",
						"emoji": map[string]any{"unicode": heart},
						"user":  map[string]any{"name": "users/99"},
					},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/spaces/A/messages/t1.m1/reactions/r-heart":
			deletedPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	// Add reaction in text, table, and json formats.
	for _, tc := range []struct {
		format   string
		explicit bool
		check    func(t *testing.T, out string)
	}{
		{
			format: "text", explicit: false,
			check: func(t *testing.T, out string) {
				if out != "Added 👍 reaction to A/t1/m1\n" {
					t.Errorf("text out = %q", out)
				}
			},
		},
		{
			format: "table", explicit: true,
			check: func(t *testing.T, out string) {
				for _, want := range []string{"ACTION", "EMOJI", "MESSAGE", "added", "👍", "A/t1/m1"} {
					if !strings.Contains(out, want) {
						t.Errorf("table out missing %q:\n%s", want, out)
					}
				}
			},
		},
		{
			format: "json", explicit: true,
			check: func(t *testing.T, out string) {
				var rr ReactionResult
				if err := json.Unmarshal([]byte(out), &rr); err != nil {
					t.Fatalf("invalid json: %v\n%s", err, out)
				}
				if rr.Action != "added" || rr.Emoji != "👍" || rr.MessageID != "A/t1/m1" {
					t.Errorf("json ReactionResult = %+v", rr)
				}
			},
		},
	} {
		t.Run("add/"+tc.format, func(t *testing.T) {
			addedEmoji = ""
			var out, errBuf bytes.Buffer
			cmd := New().Command(testDeps(t, srv, tc.format, tc.explicit, &out))
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs([]string{"react", "A/t1/m1", "👍"})
			if err := cmd.ExecuteContext(context.Background()); err != nil {
				t.Fatalf("ExecuteContext error: %v", err)
			}
			if addedEmoji != "👍" {
				t.Errorf("POST emoji = %q, want 👍", addedEmoji)
			}
			tc.check(t, out.String())
		})
	}

	// Remove multi-codepoint emoji in text and json formats.
	t.Run("remove/text", func(t *testing.T) {
		deletedPath = ""
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "text", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"react", "A/t1/m1", heart, "--remove"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("ExecuteContext error: %v", err)
		}
		if deletedPath != "/v1/spaces/A/messages/t1.m1/reactions/r-heart" {
			t.Errorf("DELETE path = %q", deletedPath)
		}
		if out.String() != "Removed "+heart+" reaction from A/t1/m1\n" {
			t.Errorf("text out = %q", out.String())
		}
	})

	t.Run("remove/json", func(t *testing.T) {
		deletedPath = ""
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "json", true, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"react", "A/t1/m1", heart, "--remove"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("ExecuteContext error: %v", err)
		}
		var rr ReactionResult
		if err := json.Unmarshal(out.Bytes(), &rr); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, out.String())
		}
		if rr.Action != "removed" || rr.Emoji != heart || rr.MessageID != "A/t1/m1" {
			t.Errorf("json ReactionResult = %+v", rr)
		}
	})

	t.Run("empty emoji fails fast before NewClient", func(t *testing.T) {
		var out bytes.Buffer
		deps := testDeps(t, srv, "text", false, &out)
		deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
			t.Fatal("NewClient must not be called when emoji is empty")
			return nil, nil
		}
		cmd := New().Command(deps)
		cmd.SilenceUsage = true
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"react", "A/t1/m1", "   "})
		if err := cmd.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "emoji") {
			t.Fatalf("err = %v, want empty emoji error", err)
		}
	})
}
