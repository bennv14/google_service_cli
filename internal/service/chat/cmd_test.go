package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	chatapi "google.golang.org/api/chat/v1"
	"google.golang.org/api/option"

	"github.com/bennv14/google_service_cli/internal/config"
	"github.com/bennv14/google_service_cli/internal/output"
	"github.com/bennv14/google_service_cli/internal/service"
)

// chatServer serves one space with two messages in one thread.
func chatServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spaces": []map[string]any{{
					"name": "spaces/A", "displayName": "Alpha",
					"spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES",
				}},
			})
		case "/v1/spaces/A":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "spaces/A", "displayName": "Alpha",
				"spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES",
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":         "users/114427003/spaces/A/spaceReadState",
				"lastReadTime": "2026-07-25T00:00:00Z",
			})
		case "/v1/spaces/A/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{
						"name": "spaces/A/messages/t1.t1", "text": "hello",
						"createTime": "2026-07-25T09:12:00Z",
						"thread":     map[string]any{"name": "spaces/A/threads/t1"},
						"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
					},
					{
						"name": "spaces/A/messages/t1.t2", "text": "ok",
						"createTime": "2026-07-25T09:20:00Z",
						"thread":     map[string]any{"name": "spaces/A/threads/t1"},
						"sender":     map[string]any{"name": "users/2", "displayName": "Huy", "type": "HUMAN"},
					},
				},
			})
		case "/v1/people:batchGet":
			names := map[string]string{"people/1": "Linh Tran", "people/2": "Huy Nguyen"}
			var responses []map[string]any
			for _, n := range r.URL.Query()["resourceNames"] {
				if display, ok := names[n]; ok {
					responses = append(responses, map[string]any{
						"requestedResourceName": n,
						"person": map[string]any{
							"names":          []map[string]any{{"displayName": display}},
							"emailAddresses": []map[string]any{{"value": strings.ToLower(strings.Split(display, " ")[0]) + "@example.com"}},
						},
					})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": responses})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// testDeps wires Deps at a test server, with the requested --output format.
func testDeps(t *testing.T, srv *httptest.Server, format string, explicit bool, out *bytes.Buffer) *service.Deps {
	t.Helper()
	testClientOpts = []option.ClientOption{
		option.WithEndpoint(srv.URL + "/"), option.WithoutAuthentication(),
	}
	t.Cleanup(func() { testClientOpts = nil })
	return &service.Deps{
		Profile:        config.Profile{Name: "test", Defaults: map[string]string{"chat_account_index": "1"}},
		ConfigDir:      t.TempDir(),
		OutputFormat:   format,
		OutputExplicit: explicit,
		NewOut:         func(f string) output.Writer { return output.NewWriter(f, out) },
		Out:            output.NewWriter(format, out),
		NewClient: func(context.Context, ...string) (*http.Client, error) {
			return srv.Client(), nil
		},
	}
}

func TestChatServiceNameAndScopes(t *testing.T) {
	s := New()
	if s.Name() != "chat" {
		t.Fatalf("Name() = %q", s.Name())
	}
	if len(s.Scopes()) != 6 {
		t.Fatalf("Scopes() = %v", s.Scopes())
	}
	hasWrite := false
	hasPins := false
	for _, sc := range s.Scopes() {
		if sc == chatapi.ChatMessagesScope {
			hasWrite = true
		}
		if sc == chatapi.ChatSpacesPinsScope {
			hasPins = true
		}
	}
	if !hasWrite {
		t.Errorf("Scopes() %v missing %q", s.Scopes(), chatapi.ChatMessagesScope)
	}
	if !hasPins {
		t.Errorf("Scopes() %v missing %q", s.Scopes(), chatapi.ChatSpacesPinsScope)
	}
}

func TestNameCachePathIsPerProfile(t *testing.T) {
	d := &service.Deps{ConfigDir: "/cfg", Profile: config.Profile{Name: "work"}}
	if got, want := nameCachePath(d), filepath.Join("/cfg", "cache", "people-work.json"); got != want {
		t.Fatalf("nameCachePath = %q, want %q", got, want)
	}
	// A different profile must never read the first profile's names.
	other := &service.Deps{ConfigDir: "/cfg", Profile: config.Profile{Name: "personal"}}
	if nameCachePath(other) == nameCachePath(d) {
		t.Fatal("two profiles must not share one cache file")
	}
}

// Without somewhere safe to write, caching is skipped rather than guessed at.
func TestNameCachePathIsEmptyWithoutAConfigDirOrProfile(t *testing.T) {
	if got := nameCachePath(&service.Deps{Profile: config.Profile{Name: "work"}}); got != "" {
		t.Errorf("no ConfigDir must disable the cache, got %q", got)
	}
	if got := nameCachePath(&service.Deps{ConfigDir: "/cfg"}); got != "" {
		t.Errorf("no profile name must disable the cache, got %q", got)
	}
}

func TestNewDirectoryCachesWhenItHasSomewhereToWrite(t *testing.T) {
	srv := chatServer(t)
	d := testDeps(t, srv, "json", true, new(bytes.Buffer))

	dir, err := newDirectory(context.Background(), d, srv.Client(), false)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := dir.(*cachedDirectory)
	if !ok {
		t.Fatalf("newDirectory = %T, want a *cachedDirectory", dir)
	}
	if c.path != nameCachePath(d) {
		t.Fatalf("cache path = %q, want %q", c.path, nameCachePath(d))
	}
	if _, ok := c.inner.(*peopleDirectory); !ok {
		t.Fatalf("cached directory wraps %T, want a *peopleDirectory", c.inner)
	}
}

func TestNewDirectorySkipsTheCacheWithNowhereToWrite(t *testing.T) {
	srv := chatServer(t)
	d := testDeps(t, srv, "json", true, new(bytes.Buffer))
	d.ConfigDir = ""

	dir, err := newDirectory(context.Background(), d, srv.Client(), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dir.(*peopleDirectory); !ok {
		t.Fatalf("newDirectory = %T, want an uncached *peopleDirectory", dir)
	}
}

// --refresh-names is useless on a command that cannot show a name, so every
// chat subcommand that queries directories or renders person names carries it —
// including spaces, send, and edit. Commands that never show person names
// (delete, react) declare annotationNoDirectory.
func TestRefreshNamesFlagIsOnEverySubcommand(t *testing.T) {
	cmd := New().Command(&service.Deps{})
	for _, c := range cmd.Commands() {
		if c.Annotations[annotationNoDirectory] == "true" {
			continue
		}
		if c.Flags().Lookup("refresh-names") == nil {
			t.Errorf("chat %s is missing --refresh-names", c.Name())
		}
	}
}

func TestChatMessagesRendersJSON(t *testing.T) {
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, chatServer(t), "json", true, &out))
	cmd.SetArgs([]string{"messages", "--space", "spaces/A"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("output is not a JSON array: %v\n%s", err, out.String())
	}
	if len(got) != 1 {
		t.Fatalf("got %d spaces: %s", len(got), out.String())
	}
	sp := got[0]["space"].(map[string]any)
	if sp["link"] != "https://chat.google.com/u/1/app/chat/A" {
		t.Errorf("chat_account_index from the profile should reach the link, got %v", sp["link"])
	}
}

func TestChatMessagesDefaultsToText(t *testing.T) {
	var out bytes.Buffer
	// OutputExplicit is false: the user did not pass -o, so chat picks text.
	cmd := New().Command(testDeps(t, chatServer(t), "table", false, &out))
	cmd.SetArgs([]string{"messages", "--space", "spaces/A"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "◆ Alpha") {
		t.Fatalf("expected the text tree, got:\n%s", out.String())
	}
}

func TestChatExplicitOutputWins(t *testing.T) {
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, chatServer(t), "table", true, &out))
	cmd.SetArgs([]string{"messages", "--space", "spaces/A"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "SENDER") {
		t.Fatalf("expected the table header, got:\n%s", out.String())
	}
}

func TestChatSummaryGoesToStderr(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, chatServer(t), "json", true, &out))
	cmd.SetArgs([]string{"messages", "--space", "spaces/A"})
	cmd.SetErr(&errBuf)
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errBuf.String(), "scanned 1 space") {
		t.Fatalf("summary missing from stderr: %q", errBuf.String())
	}
	if strings.Contains(out.String(), "scanned") {
		t.Fatalf("summary leaked into stdout: %s", out.String())
	}
	if err := json.Unmarshal(out.Bytes(), new([]any)); err != nil {
		t.Fatalf("stdout must stay valid JSON: %v", err)
	}
}

func TestChatSpacesListsSpaces(t *testing.T) {
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, chatServer(t), "json", true, &out))
	cmd.SetArgs([]string{"spaces"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"Alpha"`) {
		t.Fatalf("spaces output = %s", out.String())
	}
}

func TestChatPresetsExistWithTheRightDefaults(t *testing.T) {
	cmd := New().Command(&service.Deps{})
	byName := map[string]bool{}
	for _, c := range cmd.Commands() {
		byName[c.Name()] = true
	}
	for _, want := range []string{"spaces", "threads", "messages", "unread", "mentions", "thread"} {
		if !byName[want] {
			t.Errorf("missing subcommand %q", want)
		}
	}

	find := func(name string) *cobra.Command {
		for _, c := range cmd.Commands() {
			if c.Name() == name {
				return c
			}
		}
		t.Fatalf("no subcommand %q", name)
		return nil
	}
	if got := find("messages").Flags().Lookup("limit").DefValue; got != "50" {
		t.Errorf("messages --limit default = %q, want 50", got)
	}
	if got := find("threads").Flags().Lookup("limit").DefValue; got != "20" {
		t.Errorf("threads --limit default = %q, want 20", got)
	}
	if got := find("threads").Flags().Lookup("since").DefValue; got != "30d" {
		t.Errorf("threads --since default = %q, want 30d", got)
	}
	if got := find("mentions").Flags().Lookup("since").DefValue; got != "7d" {
		t.Errorf("mentions --since default = %q, want 7d", got)
	}
	// Every command that scans more than one space can narrow that scan.
	for _, name := range []string{"messages", "unread", "mentions", "spaces"} {
		if find(name).Flags().Lookup("type") == nil {
			t.Errorf("%s is missing --type", name)
		}
	}
}

func TestChatRejectsBadTimeAndGroup(t *testing.T) {
	var out bytes.Buffer
	deps := testDeps(t, chatServer(t), "json", true, &out)

	cmd := New().Command(deps)
	cmd.SetArgs([]string{"messages", "--space", "spaces/A", "--since", "yesterday"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err == nil {
		t.Error("expected --since yesterday to be rejected")
	}

	cmd = New().Command(deps)
	cmd.SetArgs([]string{"messages", "--space", "spaces/A", "--group", "sideways"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err == nil {
		t.Error("expected --group sideways to be rejected")
	}
}

func TestShowsThreadTitlesFollowsTheChosenOutput(t *testing.T) {
	// A title costs a request per thread whose opening message the scan missed,
	// so only the outputs that actually print one should ask for it.
	cases := []struct {
		name     string
		format   string
		explicit bool
		group    string
		want     bool
	}{
		{"default output is chat's text tree", "table", false, "", true},
		{"--group flat has no thread header", "table", false, "flat", false},
		{"--group space keeps the header", "table", false, "space", true},
		{"--group thread keeps the header", "table", false, "thread", true},
		{"-o table shows the thread ID, not a label", "table", true, "", false},
		{"-o table stays off whatever the grouping", "table", true, "space", false},
		{"-o json always carries thread.title", "json", true, "", true},
		{"-o json carries it even under --group flat", "json", true, "flat", true},
		{"-o text is the tree again", "text", true, "", true},
		{"-o text obeys --group flat", "text", true, "flat", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &service.Deps{OutputFormat: c.format, OutputExplicit: c.explicit}
			if got := showsThreadTitles(d, &queryFlags{group: c.group}); got != c.want {
				t.Fatalf("showsThreadTitles(%q, explicit=%v, --group %q) = %v, want %v",
					c.format, c.explicit, c.group, got, c.want)
			}
		})
	}
}

func TestSkipThreadTitlesSuppressesTheFetch(t *testing.T) {
	// The other half of the decision: the engine must honour it. Only a reply is
	// in hand, so this thread would otherwise cost one GetMessage.
	api := titleAPI(t,
		rawMsg("spaces/A/messages/t1.t9", "spaces/A/threads/t1", "users/2", "Huy", "which server?", "2026-07-25T09:05:00Z"),
	)
	api.getMessage = func(name string) (*chatapi.Message, error) {
		t.Fatalf("unexpected GetMessage(%q): this output has no thread header", name)
		return nil, nil
	}

	res, err := NewEngine(api, &fakeDirectory{}).Run(context.Background(), Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"), skipThreadTitles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Spaces[0].Threads[0].Thread.Title; got != "" {
		t.Fatalf("title = %q, want none", got)
	}
}

func TestChatMessagesShowsResolvedNames(t *testing.T) {
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, chatServer(t), "json", true, &out))
	cmd.SetArgs([]string{"messages", "--space", "spaces/A"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"Linh Tran"`) {
		t.Fatalf("sender name was not resolved:\n%s", out.String())
	}
	if !strings.Contains(out.String(), `"linh@example.com"`) {
		t.Fatalf("sender email was not resolved:\n%s", out.String())
	}
}

func TestChatMessageCommandTextAndJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Single message content",
				"createTime": "2026-07-25T09:12:00Z",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att1",
						"contentName": "notes.txt",
						"contentType": "text/plain",
						"source":      "UPLOADED_CONTENT",
					},
				},
			})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"responses": []map[string]any{
					{
						"requestedResourceName": "people/1",
						"person": map[string]any{
							"names": []map[string]any{{"displayName": "Linh Tran"}},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	// Test Text output
	var outText bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &outText))
	cmd.SetArgs([]string{"message", "A/t1/m1"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	if !strings.Contains(outText.String(), "Single message content") {
		t.Fatalf("text output missing content:\n%s", outText.String())
	}
	if !strings.Contains(outText.String(), "📎 notes.txt (text/plain)") {
		t.Fatalf("text output missing attachment:\n%s", outText.String())
	}

	// Test JSON output
	var outJSON bytes.Buffer
	cmd = New().Command(testDeps(t, srv, "json", true, &outJSON))
	cmd.SetArgs([]string{"message", "A/t1/m1"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	var decoded MessageInfo
	if err := json.Unmarshal(outJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal error: %v\nJSON:\n%s", err, outJSON.String())
	}
	if decoded.ID != "A/t1/m1" || len(decoded.Attachments) != 1 || decoded.Attachments[0].ContentName != "notes.txt" {
		t.Fatalf("unexpected decoded message: %+v", decoded)
	}
}

func TestChatMessageDownloadFlag(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Download test",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att1",
						"contentName": "hello.txt",
						"contentType": "text/plain",
						"source":      "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{
							"resourceName": "spaces/A/messages/t1.m1/attachments/att1/media",
						},
					},
				},
			})
		case "/v1/media/spaces/A/messages/t1.m1/attachments/att1/media":
			_, _ = w.Write([]byte("hello world"))
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--output-dir", tmp})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}

	downloadedFile := filepath.Join(tmp, "hello.txt")
	content, err := os.ReadFile(downloadedFile)
	if err != nil {
		t.Fatalf("ReadFile error: %v", err)
	}
	if string(content) != "hello world" {
		t.Errorf("content = %q, want hello world", string(content))
	}
	if !strings.Contains(out.String(), "Downloaded hello.txt") {
		t.Errorf("stdout missing download confirmation:\n%s", out.String())
	}
}

func TestChatMessageDownloadNoAttachmentsPrintsNotice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/spaces/A/messages/t1.m1" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "No attachments here",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	var errBuf bytes.Buffer
	deps := testDeps(t, srv, "text", false, new(bytes.Buffer))
	cmd := New().Command(deps)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download"})
	cmd.SetErr(&errBuf)
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	if !strings.Contains(errBuf.String(), "No attachments found in message.") {
		t.Fatalf("expected notice in stderr, got:\n%s", errBuf.String())
	}
}

func TestChatMessageDownloadJSONPristine(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Download test",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att1",
						"contentName": "doc.txt",
						"contentType": "text/plain",
						"source":      "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{
							"resourceName": "spaces/A/messages/t1.m1/attachments/att1/media",
						},
					},
				},
			})
		case "/v1/media/spaces/A/messages/t1.m1/attachments/att1/media":
			_, _ = w.Write([]byte("pristine json"))
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var outJSON, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "json", true, &outJSON))
	cmd.SetOut(&outJSON)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--output-dir", tmp})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}

	// stdout must be strictly valid JSON
	var decoded MessageInfo
	if err := json.Unmarshal(outJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("stdout must stay pristine JSON: %v\nJSON:\n%s", err, outJSON.String())
	}
	if decoded.ID != "A/t1/m1" {
		t.Fatalf("unexpected message ID: %s", decoded.ID)
	}

	// stderr must contain download confirmation
	if !strings.Contains(errBuf.String(), "Downloaded doc.txt ->") {
		t.Errorf("stderr missing download confirmation:\n%s", errBuf.String())
	}
}

func TestChatMessageCustomOutFlag(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Single asset",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att1",
						"contentName": "remote.txt",
						"contentType": "text/plain",
						"source":      "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{
							"resourceName": "spaces/A/messages/t1.m1/attachments/att1/media",
						},
					},
				},
			})
		case "/v1/media/spaces/A/messages/t1.m1/attachments/att1/media":
			_, _ = w.Write([]byte("custom output content"))
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	customPath := filepath.Join(tmp, "custom_name.txt")
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--out", customPath})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}

	content, err := os.ReadFile(customPath)
	if err != nil {
		t.Fatalf("ReadFile error: %v", err)
	}
	if string(content) != "custom output content" {
		t.Errorf("content = %q, want custom output content", string(content))
	}
}

func TestChatMessageShortIDWithSpaceFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/SPACE_1/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/SPACE_1/messages/t1.m1",
				"text":       "Space flag test",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
			})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"message", "t1.m1", "--space", "SPACE_1"})
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	if !strings.Contains(out.String(), "Space flag test") {
		t.Fatalf("output missing message content:\n%s", out.String())
	}
}

func TestChatMessageDriveAttachmentDownloadSuggestsDriveCommand(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Drive attachment test",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/drive1",
						"contentName": "report.pdf",
						"contentType": "application/pdf",
						"source":      "DRIVE_FILE",
						"driveDataRef": map[string]any{
							"driveFileId": "drive-file-999",
						},
					},
				},
			})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/99/spaces/A/spaceReadState"})
		default:
			t.Errorf("unexpected HTTP request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	deps := testDeps(t, srv, "text", false, &out)
	origNewClient := deps.NewClient
	var clientCalls int
	deps.NewClient = func(ctx context.Context, scopes ...string) (*http.Client, error) {
		clientCalls++
		for _, sc := range scopes {
			if strings.Contains(sc, "drive") {
				t.Errorf("unexpected drive OAuth scope requested: %q", sc)
			}
		}
		return origNewClient(ctx, scopes...)
	}

	cmd := New().Command(deps)
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--output-dir", tmp})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	if clientCalls != 1 {
		t.Errorf("NewClient called %d times, want 1", clientCalls)
	}

	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatalf("ReadDir error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected %s to remain empty, found %d entries", tmp, len(entries))
	}
	if strings.Contains(out.String(), "Downloaded report.pdf") {
		t.Errorf("stdout unexpectedly reported download:\n%s", out.String())
	}
	if !strings.Contains(errBuf.String(), "gsvc drive download drive-file-999") {
		t.Errorf("stderr missing gsvc drive download suggestion:\n%s", errBuf.String())
	}
}

func TestChatMessageDownloadTablePristineFriendlyErrorsAndFallbackName(t *testing.T) {
	tmp := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Table download test",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att1",
						"contentName": "",
						"contentType": "text/plain",
						"source":      "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{
							"resourceName": "spaces/A/messages/t1.m1/attachments/att1/media",
						},
					},
					{
						"name":        "spaces/A/messages/t1.m1/attachments/att2",
						"contentName": "secret.pdf",
						"contentType": "application/pdf",
						"source":      "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{
							"resourceName": "spaces/A/messages/t1.m1/attachments/att2/media",
						},
					},
				},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
		case "/v1/media/spaces/A/messages/t1.m1/attachments/att1/media":
			_, _ = w.Write([]byte("ok bytes"))
		case "/v1/media/spaces/A/messages/t1.m1/attachments/att2/media":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Forbidden"}}`))
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			t.Errorf("unexpected HTTP request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	deps := testDeps(t, srv, "table", true, &out)
	origNewClient := deps.NewClient
	var clientCalls int
	deps.NewClient = func(ctx context.Context, scopes ...string) (*http.Client, error) {
		clientCalls++
		return origNewClient(ctx, scopes...)
	}

	cmd := New().Command(deps)
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--output-dir", tmp})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}

	if clientCalls != 1 {
		t.Errorf("NewClient called %d times, want 1", clientCalls)
	}
	if strings.Contains(out.String(), "Downloaded") {
		t.Errorf("table stdout must stay pristine, got:\n%s", out.String())
	}
	if !strings.Contains(errBuf.String(), "Downloaded att1 ->") {
		t.Errorf("stderr should use saved filename fallback when ContentName is empty, got:\n%s", errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "permission denied") {
		t.Errorf("stderr should wrap download errors with gerr.Friendly, got:\n%s", errBuf.String())
	}
}

func TestChatThreadRequiresSpaceOnlyForShortIDAndDerivesFromFullRefOrURL(t *testing.T) {
	t.Run("bare short thread ID fails fast before NewClient", func(t *testing.T) {
		srv := chatServer(t)
		var out, errBuf bytes.Buffer
		deps := testDeps(t, srv, "text", false, &out)
		deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
			t.Fatal("NewClient must not be called when bare thread ID lacks --space")
			return nil, nil
		}
		cmd := New().Command(deps)
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"thread", "t1"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "--space") {
			t.Fatalf("expected --space required error, got %v", err)
		}
	})

	for _, args := range [][]string{
		{"thread", "spaces/A/threads/t1"},
		{"thread", "https://chat.google.com/room/A/t1/m9"},
		{"messages", "--thread", "spaces/A/threads/t1"},
		{"messages", "--thread", "https://chat.google.com/room/A/t1/m9"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var gotFilter string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/spaces/A":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"name": "spaces/A", "displayName": "Engineering", "spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES",
					})
				case "/v1/spaces/A/messages":
					gotFilter = r.URL.Query().Get("filter")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"messages": []map[string]any{{
							"name":       "spaces/A/messages/t1.t1",
							"thread":     map[string]any{"name": "spaces/A/threads/t1"},
							"createTime": "2026-06-01T09:00:00Z",
							"text":       "opening message",
							"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
						}},
					})
				case "/v1/users/me/spaces/A/spaceReadState":
					_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
				case "/v1/people:batchGet":
					_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
				default:
					t.Errorf("unexpected HTTP request to %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			var out, errBuf bytes.Buffer
			cmd := New().Command(testDeps(t, srv, "json", true, &out))
			cmd.SilenceUsage = true
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(args)
			if err := cmd.ExecuteContext(context.Background()); err != nil {
				t.Fatalf("ExecuteContext(%v) error: %v", args, err)
			}
			if want := `thread.name = "spaces/A/threads/t1"`; gotFilter != want {
				t.Fatalf("filter = %q, want %q", gotFilter, want)
			}
		})
	}
}

func TestChatThreadRespectsExplicitLimitAndResolvesDisplayName(t *testing.T) {
	var gotFilter string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spaces": []map[string]any{
					{"name": "spaces/A", "displayName": "Engineering", "spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES"},
				},
			})
		case "/v1/spaces/A/messages":
			gotFilter = r.URL.Query().Get("filter")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{
						"name":       "spaces/A/messages/t1.m2",
						"thread":     map[string]any{"name": "spaces/A/threads/t1"},
						"createTime": "2026-06-02T09:00:00Z",
						"text":       "newer reply",
						"sender":     map[string]any{"name": "users/2", "type": "HUMAN"},
					},
					{
						"name":       "spaces/A/messages/t1.t1",
						"thread":     map[string]any{"name": "spaces/A/threads/t1"},
						"createTime": "2026-06-01T09:00:00Z",
						"text":       "opening message",
						"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
					},
				},
			})
		case "/v1/spaces/A/messages/t1.t1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.t1",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"createTime": "2026-06-01T09:00:00Z",
				"text":       "opening message",
				"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			t.Errorf("unexpected HTTP request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "json", true, &out))
	cmd.SilenceUsage = true
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"thread", "t1", "--space", "Engineering", "--limit", "1"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}
	if want := `thread.name = "spaces/A/threads/t1"`; gotFilter != want {
		t.Fatalf("filter = %q, want %q", gotFilter, want)
	}
	var groups []SpaceGroup
	if err := json.Unmarshal(out.Bytes(), &groups); err != nil {
		t.Fatalf("json.Unmarshal error: %v\n%s", err, out.String())
	}
	if len(groups) != 1 || len(groups[0].Threads) != 1 || len(groups[0].Threads[0].Messages) != 1 {
		t.Fatalf("expected --limit 1 to return 1 message, got %+v", groups)
	}
	if groups[0].Threads[0].Messages[0].Text != "newer reply" {
		t.Fatalf("got message %q, want newest message \"newer reply\"", groups[0].Threads[0].Messages[0].Text)
	}
}

func TestChatSpacesUnreadReportsSpaceErrorsToStderrAndKeepsJSONPristine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spaces": []map[string]any{
					{"name": "spaces/A", "displayName": "Alpha", "spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES"},
					{"name": "spaces/B", "displayName": "BrokenSpace", "spaceType": "SPACE", "spaceThreadingState": "THREADED_MESSAGES"},
				},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":         "users/99/spaces/A/spaceReadState",
				"lastReadTime": "2026-07-20T00:00:00Z",
			})
		case "/v1/users/me/spaces/B/spaceReadState":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Forbidden"}}`))
		case "/v1/spaces/A/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]any{
					{
						"name":       "spaces/A/messages/t1.t1",
						"thread":     map[string]any{"name": "spaces/A/threads/t1"},
						"createTime": "2026-07-25T09:00:00Z",
						"text":       "hello",
						"sender":     map[string]any{"name": "users/1", "type": "HUMAN"},
					},
				},
			})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "json", true, &out))
	cmd.SilenceUsage = true
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"spaces", "--unread"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("cmd.ExecuteContext error: %v", err)
	}

	var spaces []SpaceInfo
	if err := json.Unmarshal(out.Bytes(), &spaces); err != nil {
		t.Fatalf("stdout must stay valid JSON: %v\n%s", err, out.String())
	}
	if len(spaces) != 1 || spaces[0].ID != "spaces/A" {
		t.Fatalf("spaces = %+v, want spaces/A", spaces)
	}
	if !strings.Contains(errBuf.String(), "BrokenSpace") || !strings.Contains(errBuf.String(), "permission denied") {
		t.Fatalf("stderr should report failed space error, got:\n%s", errBuf.String())
	}
}

func TestReportSpaceErrorsSanitizesSpaceName(t *testing.T) {
	var buf bytes.Buffer
	reportSpaceErrors(&buf, []SpaceError{{
		SpaceID:   "spaces/B",
		SpaceName: "Evil\x1b]52;c;YWJj\x07Space\r\n",
		Err:       errors.New("denied"),
	}})
	got := buf.String()
	if strings.ContainsAny(got, "\x1b\x07\r") || strings.Contains(got, "52;c;") {
		t.Fatalf("reportSpaceErrors leaked control sequence: %q", got)
	}
	if !strings.Contains(got, "EvilSpace") {
		t.Fatalf("expected sanitized space name in %q", got)
	}
}

func TestChatMessageDownloadSanitizesAttachmentOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"createTime": "2026-07-25T09:12:00Z",
				"text":       "with file",
				"sender":     map[string]any{"name": "users/1", "displayName": "Alice", "type": "HUMAN"},
				"attachment": []map[string]any{{
					"name":              "spaces/A/messages/t1.m1/attachments/a1",
					"contentName":       "evil\x1b]52;c;YWJj\x07.txt",
					"source":            "UPLOADED_CONTENT",
					"attachmentDataRef": map[string]any{"resourceName": "media/res1"},
				}},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
		case "/v1/media/media/res1":
			_, _ = w.Write([]byte("payload"))
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	outDir := t.TempDir()
	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--output-dir", outDir})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("ExecuteContext error: %v", err)
	}
	combined := out.String() + errBuf.String()
	if strings.ContainsAny(combined, "\x1b\x07") || strings.Contains(combined, "52;c;") {
		t.Fatalf("download output leaked terminal escape sequence:\n%q", combined)
	}
	if !strings.Contains(out.String(), "Downloaded evil.txt -> ") {
		t.Fatalf("expected sanitized download status line, got:\n%s", out.String())
	}
}

func TestChatMessageAcceptsCanonicalNonDottedIDAndRejectsSpaceConflict(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/client-custom-id":
			gotPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/client-custom-id",
				"thread":     map[string]any{"name": "spaces/A/threads/t1"},
				"createTime": "2026-07-25T09:12:00Z",
				"text":       "custom id msg",
				"sender":     map[string]any{"name": "users/1", "displayName": "Alice", "type": "HUMAN"},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "spaces/A/messages/client-custom-id"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("message with non-dotted canonical ID failed: %v", err)
	}
	if gotPath != "/v1/spaces/A/messages/client-custom-id" {
		t.Fatalf("requested path = %q", gotPath)
	}
	if !strings.Contains(out.String(), "custom id msg") {
		t.Fatalf("expected message body in output, got:\n%s", out.String())
	}

	// Conflicting --space must fail fast locally.
	out.Reset()
	errBuf.Reset()
	cmd2 := New().Command(testDeps(t, srv, "text", false, &out))
	cmd2.SetOut(&out)
	cmd2.SetErr(&errBuf)
	cmd2.SetArgs([]string{"message", "spaces/A/messages/client-custom-id", "--space", "B"})
	err := cmd2.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected conflict error, got: %v", err)
	}
}

func TestInvalidSpaceTypeFlagRejected(t *testing.T) {
	srv := chatServer(t)
	for _, subArgs := range [][]string{
		{"spaces", "--type", "dms"},
		{"messages", "--type", "room"},
	} {
		var out, errBuf bytes.Buffer
		cmd := New().Command(testDeps(t, srv, "text", false, &out))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(subArgs)
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid --type") {
			t.Errorf("%v: err = %v, want invalid --type error", subArgs, err)
		}
	}
}

func TestChatThreadRejectsRedundantThreadFlagAndUpdatesHelp(t *testing.T) {
	srv := chatServer(t)
	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"thread", "t1", "--space", "spaces/A", "--thread", "t2"})
	err := cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--thread") {
		t.Fatalf("expected error rejecting --thread on 'chat thread', got: %v", err)
	}

	// Check messages --thread flag help mentions short ID / URL / --space.
	messagesSub, _, err := cmd.Find([]string{"messages"})
	if err != nil {
		t.Fatal(err)
	}
	usage := messagesSub.Flags().Lookup("thread").Usage
	if !strings.Contains(usage, "URL") || !strings.Contains(usage, "--space") {
		t.Errorf("messages --thread usage = %q, want mention of URL and --space", usage)
	}
}

func TestChatMessageDownloadOutWithMultipleAttachmentsFailsBeforeRender(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/spaces/A/messages/t1.m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":       "spaces/A/messages/t1.m1",
				"text":       "Two files",
				"createTime": "2026-07-25T09:12:00Z",
				"sender":     map[string]any{"name": "users/1", "displayName": "Linh", "type": "HUMAN"},
				"attachment": []map[string]any{
					{
						"name":              "spaces/A/messages/t1.m1/attachments/a1",
						"contentName":       "one.txt",
						"source":            "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{"resourceName": "res1"},
					},
					{
						"name":              "spaces/A/messages/t1.m1/attachments/a2",
						"contentName":       "two.txt",
						"source":            "UPLOADED_CONTENT",
						"attachmentDataRef": map[string]any{"resourceName": "res2"},
					},
				},
			})
		case "/v1/users/me/spaces/A/spaceReadState":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "users/1/spaces/A/spaceReadState"})
		case "/v1/people:batchGet":
			_ = json.NewEncoder(w).Encode(map[string]any{"responses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var out, errBuf bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "json", true, &out))
	cmd.SilenceUsage = true
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"message", "A/t1/m1", "--download", "--out", filepath.Join(t.TempDir(), "single.txt")})
	err := cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "multiple attachments") {
		t.Fatalf("err = %v, want multiple attachments --out error", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout must remain empty when --out validation fails, got:\n%s", out.String())
	}
}

func TestChatThreadAndThreadsRejectEmptyInputsAndFlagMisuse(t *testing.T) {
	srv := chatServer(t)
	cases := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"thread", "", "--space", "Engineering"}, "thread"},
		{[]string{"thread", "   ", "--space", "Engineering"}, "thread"},
		{[]string{"threads", "--space", ""}, "--space"},
		{[]string{"threads", "--space", "   "}, "--space"},
		{[]string{"threads", "--space", "Engineering", "--thread", "t1"}, "--thread"},
		{[]string{"messages", "--since", "2026-07-25", "--until", "2026-07-20"}, "--since"},
		{[]string{"messages", "--since", "2026-07-25", "--until", "2026-07-25"}, "--since"},
		{[]string{"messages", "--limit", "-1"}, "--limit"},
		{[]string{"threads", "--space", "Engineering", "--limit", "-5"}, "--limit"},
	}

	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, errBuf bytes.Buffer
			deps := testDeps(t, srv, "text", false, &out)
			deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
				t.Fatalf("NewClient must not be called for invalid args %v", tc.args)
				return nil, nil
			}
			cmd := New().Command(deps)
			cmd.SilenceUsage = true
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(tc.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%v: err = %v, want substring %q", tc.args, err, tc.wantErr)
			}
		})
	}

	// Ensure --thread is hidden on chat threads.
	var out bytes.Buffer
	cmd := New().Command(testDeps(t, srv, "text", false, &out))
	threadsSub, _, err := cmd.Find([]string{"threads"})
	if err != nil {
		t.Fatal(err)
	}
	if f := threadsSub.Flags().Lookup("thread"); f != nil && !f.Hidden {
		t.Errorf("threads --thread flag should be hidden")
	}
}

func TestNameCachePathRejectsUnsafeProfileNames(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"../evil", "a/b", `a\b`, ".", ".."} {
		deps := &service.Deps{ConfigDir: dir}
		deps.Profile.Name = bad
		if got := nameCachePath(deps); got != "" {
			t.Errorf("nameCachePath(%q) = %q, want empty string", bad, got)
		}
	}
	deps := &service.Deps{ConfigDir: dir}
	deps.Profile.Name = "work-profile_1"
	want := filepath.Join(dir, "cache", "people-work-profile_1.json")
	if got := nameCachePath(deps); got != want {
		t.Errorf("nameCachePath(valid) = %q, want %q", got, want)
	}
}

func TestResolveTextInputBoundsStdinSize(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(strings.Repeat("a", (1<<20)+1)))
	_, err := resolveTextInput(cmd, false, "", nil)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected stdin size limit error, got %v", err)
	}
}

func TestFlagOnlyCommandsRejectPositionalArgs(t *testing.T) {
	srv := chatServer(t)
	cases := [][]string{
		{"messages", "Engineering"},
		{"unread", "Engineering"},
		{"mentions", "Engineering"},
		{"threads", "--space", "Engineering", "extra"},
		{"spaces", "dm"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errBuf bytes.Buffer
			deps := testDeps(t, srv, "text", false, &out)
			deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
				t.Fatalf("NewClient must not be called for unexpected positional args %v", args)
				return nil, nil
			}
			cmd := New().Command(deps)
			cmd.SilenceUsage = true
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(args)
			if err := cmd.ExecuteContext(context.Background()); err == nil {
				t.Fatalf("%v succeeded, want error rejecting positional arg", args)
			}
		})
	}
}

func TestWhitespaceSpaceAndThreadFlagsFailLocally(t *testing.T) {
	srv := chatServer(t)
	cases := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"messages", "--space", "spaces/A", "--thread", "   "}, "thread"},
		{[]string{"messages", "--space", "spaces/A", "--thread", ""}, "thread"},
		{[]string{"messages", "--space", "   "}, "--space"},
		{[]string{"messages", "--space", ""}, "--space"},
		{[]string{"unread", "--space", "   "}, "--space"},
		{[]string{"mentions", "--space", "   "}, "--space"},
		{[]string{"thread", "t1", "--space", "   "}, "--space"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, errBuf bytes.Buffer
			deps := testDeps(t, srv, "text", false, &out)
			deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
				t.Fatalf("NewClient must not be called for whitespace flag %v", tc.args)
				return nil, nil
			}
			cmd := New().Command(deps)
			cmd.SilenceUsage = true
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(tc.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%v: err = %v, want substring %q", tc.args, err, tc.wantErr)
			}
		})
	}
}

func TestDevNullIsNotTreatedAsTerminal(t *testing.T) {
	devNullIn, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNullIn.Close()

	devNullOut, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNullOut.Close()

	if isTerminalReader(devNullIn) {
		t.Fatal("os.DevNull reader must not be treated as a TTY")
	}
	if isTerminal(devNullOut) {
		t.Fatal("os.DevNull writer must not be treated as a TTY")
	}

	srv := chatServer(t)
	var out bytes.Buffer
	deps := testDeps(t, srv, "text", false, &out)
	deps.NewClient = func(context.Context, ...string) (*http.Client, error) {
		t.Fatal("NewClient must not be called when deleting non-interactively with /dev/null")
		return nil, nil
	}
	cmd := New().Command(deps)
	cmd.SilenceUsage = true
	cmd.SetIn(devNullIn)
	cmd.SetOut(&out)
	cmd.SetErr(devNullOut)
	cmd.SetArgs([]string{"delete", "A/t1/m1"})
	err = cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "confirmation required") {
		t.Fatalf("chat delete with /dev/null err = %v, want confirmation required", err)
	}
}

func TestIsTerminalHandlesNilFileAndPipe(t *testing.T) {
	var nilFile *os.File
	if isTerminal(nilFile) {
		t.Fatal("nil *os.File writer must not be treated as a TTY")
	}
	if isTerminalReader(nilFile) {
		t.Fatal("nil *os.File reader must not be treated as a TTY")
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	if isTerminalReader(r) {
		t.Fatal("pipe reader must not be treated as a TTY")
	}
	if isTerminal(w) {
		t.Fatal("pipe writer must not be treated as a TTY")
	}
}

func TestReportSanitizesControlSequencesInErrorsAndWarnings(t *testing.T) {
	var buf bytes.Buffer
	reportSpaceErrors(&buf, []SpaceError{{
		SpaceID:   "spaces/A",
		SpaceName: "Alpha\x1b[31m",
		Err:       errors.New("denied \x1b]52;c;YWJj\x07 here"),
	}})
	reportWarnings(&buf, []string{
		"cannot resolve sender names: \x1b[31mboom\x1b[0m\n         run 'gsvc auth login' to enable sender names",
	})

	out := buf.String()
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("report output contains raw escape/control chars: %q", out)
	}
	if strings.Contains(out, "52;c;") {
		t.Fatalf("report output leaked OSC payload: %q", out)
	}
	if !strings.Contains(out, "warning: Alpha: denied  here\n") {
		t.Errorf("sanitized space error missing expected line:\n%s", out)
	}
	if !strings.Contains(out, "warning: cannot resolve sender names: boom\n         run 'gsvc auth login' to enable sender names\n") {
		t.Errorf("sanitized warning did not preserve multi-line indentation:\n%s", out)
	}
}


