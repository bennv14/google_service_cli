package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chatapi "google.golang.org/api/chat/v1"
	"google.golang.org/api/option"
)

// newTestClient points a Client at an httptest server, mirroring the pattern in
// internal/service/drive/drive_test.go.
func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cl, err := NewClient(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func TestOAuthScopes(t *testing.T) {
	want := []string{
		"https://www.googleapis.com/auth/chat.spaces.readonly",
		"https://www.googleapis.com/auth/chat.spaces.pins",
		"https://www.googleapis.com/auth/chat.messages.readonly",
		"https://www.googleapis.com/auth/chat.messages",
		"https://www.googleapis.com/auth/chat.users.readstate.readonly",
		"https://www.googleapis.com/auth/directory.readonly",
	}
	if len(OAuthScopes) != len(want) {
		t.Fatalf("OAuthScopes = %v", OAuthScopes)
	}
	for i, w := range want {
		if OAuthScopes[i] != w {
			t.Fatalf("OAuthScopes[%d] = %q, want %q", i, OAuthScopes[i], w)
		}
	}
}

func TestListSpacesPaginates(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/spaces" {
			http.NotFound(w, r)
			return
		}
		calls++
		if r.URL.Query().Get("pageToken") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spaces":        []map[string]any{{"name": "spaces/A", "displayName": "Alpha"}},
				"nextPageToken": "tok2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"spaces": []map[string]any{{"name": "spaces/B", "displayName": "Beta"}},
		})
	})

	spaces, err := cl.ListSpaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 requests, got %d", calls)
	}
	if len(spaces) != 2 || spaces[0].Name != "spaces/A" || spaces[1].DisplayName != "Beta" {
		t.Fatalf("ListSpaces() = %+v", spaces)
	}
}

func TestListSpacesStopsOnRepeatingPageToken(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"spaces":        []map[string]any{{"name": "spaces/A"}},
			"nextPageToken": "same-tok",
		})
	})

	_, err := cl.ListSpaces(context.Background())
	if err == nil {
		t.Fatal("expected an error for a repeating page token, got nil")
	}
	if !strings.Contains(err.Error(), "repeating page token") {
		t.Fatalf("err = %q, want mention of a repeating page token", err.Error())
	}
	if calls != 2 {
		t.Fatalf("expected exactly 2 requests before detecting the repeat, got %d", calls)
	}
}

func TestListSpacesStopsAtMaxPages(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"spaces":        []map[string]any{{"name": "spaces/A"}},
			"nextPageToken": fmt.Sprintf("tok-%d", calls),
		})
	})

	_, err := cl.ListSpaces(context.Background())
	if err == nil {
		t.Fatal("expected an error once the page cap is exceeded, got nil")
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%d pages", maxPages)) {
		t.Fatalf("err = %q, want mention of the %d page cap", err.Error(), maxPages)
	}
	if calls != maxPages {
		t.Fatalf("expected exactly %d requests, got %d", maxPages, calls)
	}
}

func TestListMessagesStopsOnRepeatingPageToken(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": "spaces/A/messages/t.1", "text": "one", "createTime": "2026-07-20T01:00:00Z"},
			},
			"nextPageToken": "same-tok",
		})
	})

	_, err := cl.ListMessages(context.Background(), "spaces/A", ListOpts{})
	if err == nil {
		t.Fatal("expected an error for a repeating page token, got nil")
	}
	if !strings.Contains(err.Error(), "repeating page token") {
		t.Fatalf("err = %q, want mention of a repeating page token", err.Error())
	}
	if calls != 2 {
		t.Fatalf("expected exactly 2 requests before detecting the repeat, got %d", calls)
	}
}

func TestListMessagesSendsFilterAndStopsAtLimit(t *testing.T) {
	const filter = `create_time > "2026-07-19T00:00:00Z"`
	var gotFilter string
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/spaces/A/messages" {
			http.NotFound(w, r)
			return
		}
		calls++
		gotFilter = r.URL.Query().Get("filter")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": "spaces/A/messages/t.2", "text": "two", "createTime": "2026-07-20T02:00:00Z"},
				{"name": "spaces/A/messages/t.1", "text": "one", "createTime": "2026-07-20T01:00:00Z"},
			},
			"nextPageToken": "more",
		})
	})

	msgs, err := cl.ListMessages(context.Background(), "spaces/A", ListOpts{Filter: filter, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if gotFilter != filter {
		t.Fatalf("filter = %q, want %q", gotFilter, filter)
	}
	if calls != 1 {
		t.Fatalf("limit reached but client kept paginating: %d calls", calls)
	}
	if len(msgs) != 2 || msgs[1].Text != "two" {
		t.Fatalf("ListMessages() = %+v", msgs)
	}
}

// The Chat API orders messages `create_time ASC` by default, so a limited
// request must ask for DESC or it silently returns the OLDEST n messages.
func TestListMessagesLimitTakesTheNewestNotTheOldest(t *testing.T) {
	var gotOrder string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotOrder = r.URL.Query().Get("orderBy")
		// A DESC-ordered server hands back the newest page first.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": "spaces/A/messages/t.5", "text": "newest", "createTime": "2026-07-20T05:00:00Z"},
				{"name": "spaces/A/messages/t.4", "text": "newer", "createTime": "2026-07-20T04:00:00Z"},
			},
			"nextPageToken": "older",
		})
	})

	msgs, err := cl.ListMessages(context.Background(), "spaces/A", ListOpts{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if gotOrder != "createTime DESC" {
		t.Fatalf("orderBy = %q, want %q so that --limit cuts the newest end", gotOrder, "createTime DESC")
	}
	// Callers downstream expect oldest-first, so the newest page is reversed.
	if len(msgs) != 2 || msgs[0].Text != "newer" || msgs[1].Text != "newest" {
		t.Fatalf("ListMessages() = %+v, want oldest-first [newer newest]", msgs)
	}
}

// Limit counts messages that survived Keep, so a client-side filter cannot be
// starved by a limit that was spent on messages the caller discards.
func TestListMessagesLimitCountsKeptMessages(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("pageToken") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{"name": "spaces/A/messages/t.5", "text": "skip", "createTime": "2026-07-20T05:00:00Z"},
					{"name": "spaces/A/messages/t.4", "text": "keep me", "createTime": "2026-07-20T04:00:00Z"},
					{"name": "spaces/A/messages/t.3", "text": "skip", "createTime": "2026-07-20T03:00:00Z"},
				},
				"nextPageToken": "p2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": "spaces/A/messages/t.2", "text": "keep me too", "createTime": "2026-07-20T02:00:00Z"},
				{"name": "spaces/A/messages/t.1", "text": "skip", "createTime": "2026-07-20T01:00:00Z"},
			},
		})
	})

	msgs, err := cl.ListMessages(context.Background(), "spaces/A", ListOpts{
		Limit: 2,
		Keep:  func(m *chatapi.Message) bool { return strings.HasPrefix(m.Text, "keep") },
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected the client to page on until 2 kept messages, got %d calls", calls)
	}
	if len(msgs) != 2 || msgs[0].Text != "keep me too" || msgs[1].Text != "keep me" {
		t.Fatalf("ListMessages() = %+v, want the two kept messages oldest-first", msgs)
	}
}

func TestSpaceReadStateReturnsCanonicalNameAndTime(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/users/me/spaces/A/spaceReadState" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":         "users/108812449/spaces/A/spaceReadState",
			"lastReadTime": "2026-07-25T15:45:00Z",
		})
	})

	name, ts, err := cl.SpaceReadState(context.Background(), "spaces/A")
	if err != nil {
		t.Fatal(err)
	}
	if name != "users/108812449/spaces/A/spaceReadState" {
		t.Fatalf("name = %q", name)
	}
	if ts.UTC().Format("2006-01-02T15:04:05Z") != "2026-07-25T15:45:00Z" {
		t.Fatalf("lastReadTime = %v", ts)
	}
}

func TestSpaceReadStateToleratesMissingTime(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "users/1/spaces/A/spaceReadState",
		})
	})
	_, ts, err := cl.SpaceReadState(context.Background(), "spaces/A")
	if err != nil {
		t.Fatalf("a never-read space must not be an error: %v", err)
	}
	if !ts.IsZero() {
		t.Fatalf("lastReadTime = %v, want zero", ts)
	}
}

func TestSpaceReadStateRejectsMalformedTime(t *testing.T) {
	const badTime = "not-a-timestamp"
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":         "users/1/spaces/A/spaceReadState",
			"lastReadTime": badTime,
		})
	})
	_, ts, err := cl.SpaceReadState(context.Background(), "spaces/A")
	if err == nil {
		t.Fatal("expected an error for a malformed lastReadTime, got nil")
	}
	if !strings.Contains(err.Error(), badTime) {
		t.Fatalf("err = %q, want it to quote %q", err.Error(), badTime)
	}
	if !strings.Contains(err.Error(), "spaces/A") {
		t.Fatalf("err = %q, want it to name the space", err.Error())
	}
	if !ts.IsZero() {
		t.Fatalf("lastReadTime = %v, want zero on error", ts)
	}
}

func TestFindDirectMessageAndGetSpace(t *testing.T) {
	var dmName string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces:findDirectMessage":
			dmName = r.URL.Query().Get("name")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "spaces/DM1", "spaceType": "DIRECT_MESSAGE",
			})
		case "/v1/spaces/A":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "spaces/A", "displayName": "Alpha", "spaceType": "SPACE",
			})
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()

	dm, err := cl.FindDirectMessage(ctx, "users/linh@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if dmName != "users/linh@example.com" || dm.Name != "spaces/DM1" {
		t.Fatalf("name param = %q, space = %+v", dmName, dm)
	}

	sp, err := cl.GetSpace(ctx, "spaces/A")
	if err != nil {
		t.Fatal(err)
	}
	if sp.DisplayName != "Alpha" {
		t.Fatalf("GetSpace = %+v", sp)
	}
}

func TestLatestMessagesAsksForNewestFirst(t *testing.T) {
	var gotOrder, gotSize string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/spaces/DM1/messages" {
			http.NotFound(w, r)
			return
		}
		gotOrder = r.URL.Query().Get("orderBy")
		gotSize = r.URL.Query().Get("pageSize")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": "spaces/DM1/messages/t1.t1", "createTime": "2026-07-25T09:00:00Z",
					"sender": map[string]any{"name": "users/1"}},
			},
		})
	})

	msgs, err := cl.LatestMessages(context.Background(), "spaces/DM1", 5)
	if err != nil {
		t.Fatal(err)
	}
	// The API defaults to create_time ASC, which would hand back the oldest
	// message ever sent — the exact opposite of what the probe needs.
	if gotOrder != "createTime DESC" {
		t.Fatalf("orderBy = %q, want createTime DESC", gotOrder)
	}
	if gotSize != "5" {
		t.Fatalf("pageSize = %q, want 5", gotSize)
	}
	if len(msgs) != 1 || msgs[0].Sender.Name != "users/1" {
		t.Fatalf("LatestMessages = %+v", msgs)
	}
}

func TestGetMessageFetchesOneMessageWithTheListFieldMask(t *testing.T) {
	var gotFields string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/spaces/A/messages/t1.t1" {
			http.NotFound(w, r)
			return
		}
		gotFields = r.URL.Query().Get("fields")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":       "spaces/A/messages/t1.t1",
			"createTime": "2026-07-20T09:00:00Z",
			"text":       "Friday deploy plan",
			"thread":     map[string]any{"name": "spaces/A/threads/t1"},
			"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
		})
	})

	m, err := cl.GetMessage(context.Background(), "spaces/A/messages/t1.t1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Text != "Friday deploy plan" {
		t.Fatalf("GetMessage = %+v", m)
	}
	// The same mask as messages.list, so the head converts through
	// messageInfo() with no special case.
	if gotFields != messageFields {
		t.Fatalf("fields = %q, want %q", gotFields, messageFields)
	}
}

func TestDownloadMediaStreamsContent(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/media/spaces/A/messages/m1/attachments/att1/media" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4 mock content"))
	})

	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "out.pdf")
	err := cl.DownloadMedia(context.Background(), "spaces/A/messages/m1/attachments/att1/media", outPath)
	if err != nil {
		t.Fatalf("DownloadMedia error: %v", err)
	}

	body, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile error: %v", err)
	}
	if string(body) != "%PDF-1.4 mock content" {
		t.Fatalf("got body %q, want %%PDF-1.4 mock content", string(body))
	}
}

func TestDownloadMediaCleansUpOnStreamError(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short")) // Truncated body causes unexpected EOF on copy
	})

	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "partial.pdf")
	err := cl.DownloadMedia(context.Background(), "spaces/A/messages/m1/attachments/att1/media", outPath)
	if err == nil {
		t.Fatal("expected error on truncated stream, got nil")
	}

	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected partial file %q to be deleted, but it exists", outPath)
	}
}

func TestDownloadMediaPreservesExistingFileOnStreamError(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	})

	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "existing.pdf")
	if err := os.WriteFile(outPath, []byte("original content"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := cl.DownloadMedia(context.Background(), "spaces/A/messages/m1/attachments/att1/media", outPath)
	if err == nil {
		t.Fatal("expected error on truncated stream, got nil")
	}

	got, readErr := os.ReadFile(outPath)
	if readErr != nil {
		t.Fatalf("existing file must not be deleted on failed download: %v", readErr)
	}
	if string(got) != "original content" {
		t.Fatalf("existing file corrupted: got %q, want %q", string(got), "original content")
	}

	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "existing.pdf" {
		t.Fatalf("expected no leftover temp files, found %v", entries)
	}
}

func TestMessageFieldsIncludesAttachments(t *testing.T) {
	if !strings.Contains(messageFields, "attachment(") {
		t.Fatalf("messageFields %q does not request attachment fields", messageFields)
	}
	if !strings.Contains(messageFields, "attachmentDataRef(resourceName)") {
		t.Fatalf("messageFields %q does not request attachment resourceName", messageFields)
	}
	if !strings.Contains(messageFields, "driveDataRef(driveFileId)") {
		t.Fatalf("messageFields %q does not request driveFileId", messageFields)
	}
}

func TestListMessagePinsPaginates(t *testing.T) {
	var calls int
	var gotPageSize, gotFields string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/spaces/A/messagePins" {
			http.NotFound(w, r)
			return
		}
		calls++
		gotPageSize = r.URL.Query().Get("pageSize")
		gotFields = r.URL.Query().Get("fields")
		if r.URL.Query().Get("pageToken") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messagePins": []map[string]any{
					{"name": "spaces/A/messagePins/t1.m1", "message": "spaces/A/messages/t1.m1"},
				},
				"nextPageToken": "tok2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messagePins": []map[string]any{
				{"name": "spaces/A/messagePins/t2.m2", "message": "spaces/A/messages/t2.m2"},
			},
		})
	})

	pins, err := cl.ListMessagePins(context.Background(), "spaces/A")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 requests, got %d", calls)
	}
	if gotPageSize != "100" {
		t.Fatalf("pageSize = %q, want 100", gotPageSize)
	}
	if gotFields != "messagePins(name,message),nextPageToken" {
		t.Fatalf("fields = %q, want messagePins(name,message),nextPageToken", gotFields)
	}
	if len(pins) != 2 || pins[0].Message != "spaces/A/messages/t1.m1" || pins[1].Name != "spaces/A/messagePins/t2.m2" {
		t.Fatalf("ListMessagePins() = %+v", pins)
	}
}

func TestListMessagePinsStopsOnRepeatingPageToken(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messagePins": []map[string]any{
				{"name": "spaces/A/messagePins/t1.m1", "message": "spaces/A/messages/t1.m1"},
			},
			"nextPageToken": "same-tok",
		})
	})

	_, err := cl.ListMessagePins(context.Background(), "spaces/A")
	if err == nil {
		t.Fatal("expected an error for a repeating page token, got nil")
	}
	if !strings.Contains(err.Error(), "repeating page token") {
		t.Fatalf("err = %q, want mention of a repeating page token", err.Error())
	}
	if calls != 2 {
		t.Fatalf("expected exactly 2 requests before detecting the repeat, got %d", calls)
	}
}

func TestListMessagePinsStopsAtMaxPages(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messagePins": []map[string]any{
				{"name": "spaces/A/messagePins/t1.m1", "message": "spaces/A/messages/t1.m1"},
			},
			"nextPageToken": fmt.Sprintf("tok-%d", calls),
		})
	})

	_, err := cl.ListMessagePins(context.Background(), "spaces/A")
	if err == nil {
		t.Fatal("expected an error once the page cap is exceeded, got nil")
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%d pages", maxPages)) {
		t.Fatalf("err = %q, want mention of the %d page cap", err.Error(), maxPages)
	}
	if calls != maxPages {
		t.Fatalf("expected exactly %d requests, got %d", maxPages, calls)
	}
}

func TestCreateMessagePin(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":    "spaces/A/messagePins/t1.m1",
			"message": gotBody["message"],
		})
	})

	pin, err := cl.CreateMessagePin(context.Background(), "spaces/A", "spaces/A/messages/t1.m1")
	if err != nil {
		t.Fatalf("CreateMessagePin error: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/spaces/A/messagePins" {
		t.Fatalf("request = %s %s, want POST /v1/spaces/A/messagePins", gotMethod, gotPath)
	}
	if gotBody["message"] != "spaces/A/messages/t1.m1" {
		t.Fatalf("body message = %v, want spaces/A/messages/t1.m1", gotBody["message"])
	}
	if pin.Name != "spaces/A/messagePins/t1.m1" || pin.Message != "spaces/A/messages/t1.m1" {
		t.Fatalf("pin = %+v", pin)
	}
}

func TestDeleteMessagePin(t *testing.T) {
	var gotMethod, gotPath string
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})

	if err := cl.DeleteMessagePin(context.Background(), "spaces/A/messagePins/t1.m1"); err != nil {
		t.Fatalf("DeleteMessagePin error: %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/v1/spaces/A/messagePins/t1.m1" {
		t.Fatalf("request = %s %s, want DELETE /v1/spaces/A/messagePins/t1.m1", gotMethod, gotPath)
	}
}

func TestDownloadMediaCleansUpTempFileOnRenameFailure(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("valid download bytes"))
	})

	parent := t.TempDir()
	// Make targetPath an existing directory so os.Rename(file, dir) fails.
	targetDir := filepath.Join(parent, "existing-dir")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}

	err := cl.DownloadMedia(context.Background(), "spaces/A/messages/m1/attachments/att1/media", targetDir)
	if err == nil {
		t.Fatal("expected rename error when targetPath is a directory, got nil")
	}

	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "existing-dir" {
		t.Fatalf("expected temp file to be cleaned up on rename failure, parent entries = %v", entries)
	}
}

func TestUploadAttachmentErrorsWhenAttachmentDataRefMissing(t *testing.T) {
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})

	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := cl.UploadAttachment(context.Background(), "spaces/A", file)
	if err == nil || !strings.Contains(err.Error(), "attachmentDataRef") {
		t.Fatalf("err = %v, want missing attachmentDataRef error", err)
	}
}

func TestListReactionsStopsOnRepeatingPageToken(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"reactions": []map[string]any{
				{"name": "spaces/A/messages/t1.m1/reactions/r1", "emoji": map[string]any{"unicode": "👍"}},
			},
			"nextPageToken": "same-tok",
		})
	})

	_, err := cl.ListReactions(context.Background(), "spaces/A/messages/t1.m1", "")
	if err == nil || !strings.Contains(err.Error(), "repeating page token") {
		t.Fatalf("err = %v, want repeating page token error", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestListReactionsStopsAtMaxPages(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"reactions": []map[string]any{
				{"name": "spaces/A/messages/t1.m1/reactions/r1", "emoji": map[string]any{"unicode": "👍"}},
			},
			"nextPageToken": fmt.Sprintf("tok-%d", calls),
		})
	})

	_, err := cl.ListReactions(context.Background(), "spaces/A/messages/t1.m1", "")
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d pages", maxPages)) {
		t.Fatalf("err = %v, want maxPages error", err)
	}
	if calls != maxPages {
		t.Fatalf("calls = %d, want %d", calls, maxPages)
	}
}

func TestListMessagesStopsAtMaxPages(t *testing.T) {
	var calls int
	cl := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{
				{"name": fmt.Sprintf("spaces/A/messages/t1.m%d", calls), "createTime": "2026-07-25T09:00:00Z"},
			},
			"nextPageToken": fmt.Sprintf("tok-%d", calls),
		})
	})

	_, err := cl.ListMessages(context.Background(), "spaces/A", ListOpts{})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d pages", maxPages)) {
		t.Fatalf("err = %v, want maxPages error", err)
	}
	if calls != maxPages {
		t.Fatalf("calls = %d, want %d", calls, maxPages)
	}
}
