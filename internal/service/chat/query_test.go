package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chatapi "google.golang.org/api/chat/v1"
	"google.golang.org/api/googleapi"
)

func TestClientSatisfiesAPI(t *testing.T) {
	var _ API = (*Client)(nil)
}

func TestRunFansOutAndOrdersSpacesByRecency(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"},
			{Name: "spaces/B", DisplayName: "Beta", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"},
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			switch parent {
			case "spaces/A":
				return []*chatapi.Message{
					rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "old", "2026-07-20T01:00:00Z"),
				}, nil
			case "spaces/B":
				return []*chatapi.Message{
					rawMsg("spaces/B/messages/t9.t9", "spaces/B/threads/t9", "users/2", "Huy", "new", "2026-07-25T09:00:00Z"),
				}, nil
			}
			return nil, nil
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{Now: fixedTime(t, "2026-07-26T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Spaces) != 2 {
		t.Fatalf("got %d spaces", len(res.Spaces))
	}
	if res.Spaces[0].Space.Name != "Beta" {
		t.Fatalf("most recently active space must come first, got %q", res.Spaces[0].Space.Name)
	}
	if res.Summary.Spaces != 2 || res.Summary.Messages != 2 || res.Summary.Threads != 2 {
		t.Fatalf("summary = %+v", res.Summary)
	}
}

func TestRunAppliesDefaultWindowWhenScanningEverySpace(t *testing.T) {
	now := fixedTime(t, "2026-07-26T00:00:00Z")
	var gotFilter string
	api := &fakeAPI{
		t:      t,
		spaces: []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		messages: func(_ string, o ListOpts) ([]*chatapi.Message, error) {
			gotFilter = o.Filter
			return nil, nil
		},
	}
	if _, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{Now: now}); err != nil {
		t.Fatal(err)
	}
	if want := `create_time > "2026-07-19T00:00:00Z"`; gotFilter != want {
		t.Fatalf("filter = %q, want %q", gotFilter, want)
	}
}

func TestRunSkipsDefaultWindowForSingleSpaceAndForUnread(t *testing.T) {
	now := fixedTime(t, "2026-07-26T00:00:00Z")

	var singleFilter string
	single := &fakeAPI{
		t:        t,
		getSpace: func(name string) (*chatapi.Space, error) { return &chatapi.Space{Name: name}, nil },
		messages: func(_ string, o ListOpts) ([]*chatapi.Message, error) {
			singleFilter = o.Filter
			return nil, nil
		},
	}
	if _, err := NewEngine(single, nullDirectory{}).Run(context.Background(), Query{Space: "spaces/A", Now: now}); err != nil {
		t.Fatal(err)
	}
	if singleFilter != "" {
		t.Fatalf("an explicit --space must not get a default window, got %q", singleFilter)
	}

	var unreadFilter string
	unread := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A"}},
		readState: readStateFor(map[string]string{"spaces/A": "2026-07-01T00:00:00Z"}),
		messages: func(_ string, o ListOpts) ([]*chatapi.Message, error) {
			unreadFilter = o.Filter
			return nil, nil
		},
	}
	if _, err := NewEngine(unread, nullDirectory{}).Run(context.Background(), Query{UnreadOnly: true, Now: now}); err != nil {
		t.Fatal(err)
	}
	if want := `create_time > "2026-07-01T00:00:00Z"`; unreadFilter != want {
		t.Fatalf("--unread must use lastReadTime, not the 7-day default: got %q, want %q", unreadFilter, want)
	}
}

func TestRunUsesPerSpaceReadMarkers(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		readState: readStateFor(map[string]string{
			"spaces/A": "2026-07-20T00:00:00Z",
			"spaces/B": "2026-07-24T00:00:00Z",
		}),
		messages: func(string, ListOpts) ([]*chatapi.Message, error) { return nil, nil },
	}
	if _, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{UnreadOnly: true, Now: fixedTime(t, "2026-07-26T00:00:00Z")}); err != nil {
		t.Fatal(err)
	}
	fa, _ := api.msgFilters.Load("spaces/A")
	fb, _ := api.msgFilters.Load("spaces/B")
	if fa != `create_time > "2026-07-20T00:00:00Z"` || fb != `create_time > "2026-07-24T00:00:00Z"` {
		t.Fatalf("each space needs its own marker; got A=%v B=%v", fa, fb)
	}
}

func TestUnreadExcludesYourOwnMessages(t *testing.T) {
	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		readState: readStateFor(map[string]string{"spaces/A": "2026-07-25T00:00:00Z"}),
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "theirs", "2026-07-25T09:00:00Z"),
				rawMsg("spaces/A/messages/t1.t2", "spaces/A/threads/t1", meUser, "Ben", "mine", "2026-07-25T09:05:00Z"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{UnreadOnly: true, Now: fixedTime(t, "2026-07-26T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Messages != 1 {
		t.Fatalf("your own message must not count as unread: %+v", res.Summary)
	}
	got := res.Spaces[0].Threads[0].Messages[0]
	if got.Text != "theirs" || !got.Unread {
		t.Fatalf("message = %+v", got)
	}
	if res.Spaces[0].Space.UnreadCount != 1 {
		t.Fatalf("UnreadCount = %d", res.Spaces[0].Space.UnreadCount)
	}
}

func TestMentionsMeFiltersClientSide(t *testing.T) {
	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		readState: readStateFor(nil),
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "hi all", "2026-07-25T09:00:00Z"),
				rawMsg("spaces/A/messages/t1.t2", "spaces/A/threads/t1", "users/1", "Linh", "hi ben", "2026-07-25T09:01:00Z", meUser),
				rawMsg("spaces/A/messages/t1.t3", "spaces/A/threads/t1", "users/1", "Linh", "hi huy", "2026-07-25T09:02:00Z", "users/999"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{MentionsMe: true, Now: fixedTime(t, "2026-07-26T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Messages != 1 {
		t.Fatalf("expected 1 message, got %+v", res.Summary)
	}
	m := res.Spaces[0].Threads[0].Messages[0]
	if m.Text != "hi ben" || !m.MentionsMe || len(m.Mentions) != 1 {
		t.Fatalf("message = %+v", m)
	}
}

func TestThreadIsPartialWhenItsHeadIsOutsideTheWindow(t *testing.T) {
	api := &fakeAPI{
		t:      t,
		spaces: []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			return []*chatapi.Message{
				// t1 includes its head (mid == tid); t2 does not.
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "start", "2026-07-25T09:00:00Z"),
				rawMsg("spaces/A/messages/t2.zz", "spaces/A/threads/t2", "users/2", "Huy", "tail", "2026-07-25T10:00:00Z"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{Now: fixedTime(t, "2026-07-26T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ThreadInfo{}
	for _, tg := range res.Spaces[0].Threads {
		byID[tg.Thread.ID] = tg.Thread
	}
	if byID["spaces/A/threads/t1"].Partial {
		t.Error("t1 has its head and must not be partial")
	}
	if !byID["spaces/A/threads/t2"].Partial {
		t.Error("t2 is missing its head and must be partial")
	}
}

func TestOneFailingSpaceDoesNotKillTheCommand(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/BAD", DisplayName: "Broken"},
			{Name: "spaces/OK", DisplayName: "Fine"},
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			if parent == "spaces/BAD" {
				return nil, errors.New("403 forbidden")
			}
			return []*chatapi.Message{
				rawMsg("spaces/OK/messages/t1.t1", "spaces/OK/threads/t1", "users/1", "Linh", "still here", "2026-07-25T00:00:00Z"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{Now: fixedTime(t, "2026-07-26T00:00:00Z")})
	if err != nil {
		t.Fatalf("one bad space must not fail the whole run: %v", err)
	}
	if len(res.Spaces) != 1 || res.Spaces[0].Space.Name != "Fine" {
		t.Fatalf("spaces = %+v", res.Spaces)
	}
	if len(res.Errors) != 1 || res.Errors[0].SpaceID != "spaces/BAD" {
		t.Fatalf("errors = %+v", res.Errors)
	}
}

// A space with a read marker of zero has never been opened, so everything in it
// is unread. The scan still needs a lower bound, or it drags in all history.
func TestUnreadTreatsNeverReadSpaceAsFullyUnreadWithinDefaultWindow(t *testing.T) {
	var gotFilter string
	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		readState: readStateFor(nil), // never read: zero time, no error
		messages: func(_ string, o ListOpts) ([]*chatapi.Message, error) {
			gotFilter = o.Filter
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "hello", "2026-07-25T09:00:00Z"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		UnreadOnly: true, Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `create_time > "2026-07-19T00:00:00Z"`; gotFilter != want {
		t.Fatalf("a space with no read marker must still be bounded: filter = %q, want %q", gotFilter, want)
	}
	if res.Summary.Unread != 1 {
		t.Fatalf("a never-read space has no read messages in it: %+v", res.Summary)
	}
}

// Without a read marker there is no way to tell read from unread, so a failed
// read-state lookup has to be reported rather than silently scanned for nothing.
func TestUnreadReportsSpacesWhoseReadStateFailed(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		readState: func(spaceName string) (string, time.Time, error) {
			if spaceName == "spaces/B" {
				return "", time.Time{}, errors.New("readstate boom")
			}
			return readStateFor(map[string]string{"spaces/A": "2026-07-20T00:00:00Z"})(spaceName)
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			if parent == "spaces/B" {
				t.Error("a space with no usable read marker must not be scanned")
			}
			return nil, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		UnreadOnly: true, Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 1 || res.Errors[0].SpaceID != "spaces/B" {
		t.Fatalf("expected one reported failure for spaces/B, got %+v", res.Errors)
	}
	if !strings.Contains(res.Errors[0].Err.Error(), "readstate boom") {
		t.Fatalf("the underlying error must survive: %v", res.Errors[0].Err)
	}
}

func TestEngineMessageFetchesAndResolvesSingleMessage(t *testing.T) {
	api := &fakeAPI{
		getMessage: func(name string) (*chatapi.Message, error) {
			if name != "spaces/AAAA/messages/t1.m1" {
				return nil, fmt.Errorf("not found: %s", name)
			}
			return &chatapi.Message{
				Name:       "spaces/AAAA/messages/t1.m1",
				CreateTime: "2026-08-19T12:00:00Z",
				Text:       "Single msg test",
				Sender:     &chatapi.User{Name: "users/101", DisplayName: "Short Name", Type: "HUMAN"},
			}, nil
		},
	}
	dir := &fakeDirectory{
		people: map[string]Person{
			"users/101": {Name: "Full Resolved Name", Email: "person@example.com"},
		},
	}

	eng := NewEngine(api, dir)
	sm, err := eng.Message(context.Background(), "spaces/AAAA/messages/t1.m1")
	if err != nil {
		t.Fatalf("Engine.Message error: %v", err)
	}
	if sm.Message.ID != "AAAA/t1/m1" {
		t.Errorf("sm.Message.ID = %q, want AAAA/t1/m1", sm.Message.ID)
	}
	if sm.Message.Sender.Name != "Full Resolved Name" {
		t.Errorf("sender name = %q, want Full Resolved Name", sm.Message.Sender.Name)
	}
	if sm.Message.Sender.Email != "person@example.com" {
		t.Errorf("sender email = %q, want person@example.com", sm.Message.Sender.Email)
	}
}

func TestEngineMessageResolvesUserIDFromSpaceName(t *testing.T) {
	var gotSpace string
	api := &fakeAPI{
		getMessage: func(name string) (*chatapi.Message, error) {
			return &chatapi.Message{
				Name:       name,
				CreateTime: "2026-08-19T12:00:00Z",
				Text:       "Hi @me",
				Sender:     &chatapi.User{Name: "users/42", DisplayName: "Me", Type: "HUMAN"},
				Annotations: []*chatapi.Annotation{{
					Type:        "USER_MENTION",
					UserMention: &chatapi.UserMentionMetadata{User: &chatapi.User{Name: "users/42"}},
				}},
			}, nil
		},
		readState: func(spaceName string) (string, time.Time, error) {
			gotSpace = spaceName
			return "users/42/" + spaceName + "/spaceReadState", time.Time{}, nil
		},
	}

	sm, err := NewEngine(api, nullDirectory{}).Message(context.Background(), "spaces/AAAA/messages/t1.m1")
	if err != nil {
		t.Fatalf("Engine.Message error: %v", err)
	}
	if gotSpace != "spaces/AAAA" {
		t.Fatalf("SpaceReadState space = %q, want %q", gotSpace, "spaces/AAAA")
	}
	if !sm.Message.Sender.IsMe {
		t.Errorf("Sender.IsMe = false, want true")
	}
	if !sm.Message.MentionsMe {
		t.Errorf("MentionsMe = false, want true")
	}
}

func TestEngineRunThreadRequiresSpaceForShortIDAndDerivesSpaceFromFullRefOrURL(t *testing.T) {
	t.Run("bare short thread ID requires --space", func(t *testing.T) {
		api := &fakeAPI{
			t: t,
			spaces: []*chatapi.Space{
				{Name: "spaces/A", DisplayName: "Alpha"},
			},
			messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
				t.Fatalf("unexpected ListMessages(%q) when --space is missing", parent)
				return nil, nil
			},
		}

		_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
			Thread: "t1",
			Now:    fixedTime(t, "2026-07-26T00:00:00Z"),
		})
		if err == nil || !strings.Contains(err.Error(), "--space") {
			t.Fatalf("expected --space required error, got %v", err)
		}
	})

	for _, tc := range []struct {
		name   string
		thread string
	}{
		{"full resource name", "spaces/A/threads/t1"},
		{"chat web URL", "https://chat.google.com/room/A/t1/m9"},
	} {
		t.Run(tc.name+" derives space without 7-day cutoff", func(t *testing.T) {
			var gotSpace, gotFilter string
			api := &fakeAPI{
				t: t,
				getSpace: func(name string) (*chatapi.Space, error) {
					gotSpace = name
					return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
				},
				readState: readStateFor(nil),
				messages: func(parent string, o ListOpts) ([]*chatapi.Message, error) {
					if parent != "spaces/A" {
						t.Fatalf("ListMessages parent = %q, want spaces/A", parent)
					}
					gotFilter = o.Filter
					return []*chatapi.Message{
						rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "old root", "2026-01-01T09:00:00Z"),
					}, nil
				},
			}

			res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
				Thread: tc.thread,
				Now:    fixedTime(t, "2026-07-26T00:00:00Z"),
			})
			if err != nil {
				t.Fatalf("Engine.Run error: %v", err)
			}
			if gotSpace != "spaces/A" {
				t.Fatalf("GetSpace = %q, want spaces/A", gotSpace)
			}
			if want := `thread.name = "spaces/A/threads/t1"`; gotFilter != want {
				t.Fatalf("filter = %q, want %q (must not add 7-day cutoff)", gotFilter, want)
			}
			if res.Summary.Messages != 1 {
				t.Fatalf("Summary.Messages = %d, want 1", res.Summary.Messages)
			}
		})
	}
}

func TestEngineRunThreadResolvesDisplayNameWithoutSevenDayCutoff(t *testing.T) {
	var gotParent, gotFilter string
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		readState: readStateFor(nil),
		messages: func(parent string, o ListOpts) ([]*chatapi.Message, error) {
			gotParent = parent
			gotFilter = o.Filter
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "old thread root", "2026-06-01T09:00:00Z"),
			}, nil
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Space:  "Alpha",
		Thread: "t1",
		Now:    fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	if gotParent != "spaces/A" {
		t.Fatalf("scanned space = %q, want spaces/A", gotParent)
	}
	if want := `thread.name = "spaces/A/threads/t1"`; gotFilter != want {
		t.Fatalf("filter = %q, want %q (must not add 7-day cutoff)", gotFilter, want)
	}
	if res.Summary.Messages != 1 {
		t.Fatalf("Summary.Messages = %d, want 1", res.Summary.Messages)
	}
}

func TestEngineRunThreadSpaceConflict(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			t.Fatalf("unexpected ListMessages(%q) on conflicting space/thread", parent)
			return nil, nil
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Space:  "Alpha",
		Thread: "spaces/B/threads/t1",
		Now:    fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected space/thread conflict error, got %v", err)
	}
}

func TestEngineRunReturnsErrorOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		readState: readStateFor(nil),
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			cancel()
			return nil, context.Canceled
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Run(ctx, Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Engine.Run err = %v, want context.Canceled", err)
	}
}

func TestEngineRunMentionsFallsBackWhenFirstSpaceReadStateFails(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/BAD", DisplayName: "Broken"},
			{Name: "spaces/OK", DisplayName: "Healthy"},
		},
		readState: func(spaceName string) (string, time.Time, error) {
			if spaceName == "spaces/BAD" {
				return "", time.Time{}, errors.New("403 forbidden")
			}
			return meUser + "/" + spaceName + "/spaceReadState", time.Time{}, nil
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			if parent == "spaces/BAD" {
				return nil, errors.New("403 forbidden")
			}
			return []*chatapi.Message{
				rawMsg("spaces/OK/messages/t1.t1", "spaces/OK/threads/t1", "users/1", "Linh", "ping @me", "2026-07-25T09:00:00Z", meUser),
			}, nil
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		MentionsMe: true,
		Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatalf("Engine.Run should fall back to spaces[1] for userID, got err: %v", err)
	}
	if res.Summary.Messages != 1 {
		t.Fatalf("Summary.Messages = %d, want 1", res.Summary.Messages)
	}
	if len(res.Errors) != 1 || res.Errors[0].SpaceID != "spaces/BAD" {
		t.Fatalf("expected spaces/BAD error recorded, got %+v", res.Errors)
	}
}

func TestParseUserID(t *testing.T) {
	cases := []struct {
		in     string
		wantID string
		wantOK bool
	}{
		{"users/123456789/spaces/A/spaceReadState", "users/123456789", true},
		{"users/me/spaces/A/spaceReadState", "", false},
		{"users/", "", false},
		{"spaces/A", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		id, ok := parseUserID(c.in)
		if id != c.wantID || ok != c.wantOK {
			t.Errorf("parseUserID(%q) = (%q, %v), want (%q, %v)", c.in, id, ok, c.wantID, c.wantOK)
		}
	}
}

func TestUserIDFromSpacesStopsImmediatelyOnGlobalErrors(t *testing.T) {
	globalErrs := []struct {
		name string
		err  error
	}{
		{"403 insufficient scopes", &googleapi.Error{Code: 403, Message: "Request had insufficient authentication scopes."}},
		{"403 api disabled", &googleapi.Error{Code: 403, Message: "Google Chat API has not been used in project 123 before or it is disabled."}},
		{"401 unauthorized", &googleapi.Error{Code: 401, Message: "Unauthorized"}},
		{"429 rate limited", &googleapi.Error{Code: 429, Message: "Too Many Requests"}},
		{"500 server error", &googleapi.Error{Code: 500, Message: "Internal Error"}},
	}

	spaces := make([]*chatapi.Space, 20)
	for i := range spaces {
		spaces[i] = &chatapi.Space{Name: fmt.Sprintf("spaces/S%d", i)}
	}

	for _, tc := range globalErrs {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			api := &fakeAPI{
				t: t,
				readState: func(string) (string, time.Time, error) {
					calls++
					return "", time.Time{}, tc.err
				},
			}
			_, err := NewEngine(api, nullDirectory{}).userIDFromSpaces(context.Background(), spaces)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if calls != 1 {
				t.Fatalf("SpaceReadState called %d times on %s, want 1", calls, tc.name)
			}
		})
	}
}

func TestUserIDFromSpacesCapsPerSpaceFallbackProbes(t *testing.T) {
	spaces := make([]*chatapi.Space, 20)
	for i := range spaces {
		spaces[i] = &chatapi.Space{Name: fmt.Sprintf("spaces/S%d", i)}
	}
	calls := 0
	api := &fakeAPI{
		t: t,
		readState: func(string) (string, time.Time, error) {
			calls++
			return "", time.Time{}, &googleapi.Error{Code: 403, Message: "Forbidden"}
		},
	}

	_, err := NewEngine(api, nullDirectory{}).userIDFromSpaces(context.Background(), spaces)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if calls > 10 {
		t.Fatalf("SpaceReadState called %d times across 20 failing spaces, want bounded cap <= 10", calls)
	}
}

type cancelOnLookupDir struct {
	cancel context.CancelFunc
}

func (d cancelOnLookupDir) Lookup(ctx context.Context, _ []string) (map[string]Person, error) {
	if d.cancel != nil {
		d.cancel()
	}
	return nil, context.Canceled
}

func TestEngineRunReturnsErrorWhenCancelledInResolveNames(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}},
		readState: readStateFor(nil),
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "", "hello", "2026-07-25T09:00:00Z"),
			}, nil
		},
	}

	_, err := NewEngine(api, cancelOnLookupDir{cancel: cancel}).Run(ctx, Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Engine.Run err = %v, want context.Canceled", err)
	}
}

func TestEngineRunReturnsErrorWhenCancelledInResolveThreadTitles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}},
		readState: readStateFor(nil),
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			// Reply only (not thread head), so resolveThreadTitles fetches the head.
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.m2", "spaces/A/threads/t1", "users/1", "Alice", "reply", "2026-07-25T09:00:00Z"),
			}, nil
		},
		getMessage: func(string) (*chatapi.Message, error) {
			cancel()
			return nil, context.Canceled
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Run(ctx, Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Engine.Run err = %v, want context.Canceled", err)
	}
}

func TestEngineMessageReturnsErrorWhenCancelledInDirectoryLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	api := &fakeAPI{
		t:         t,
		readState: readStateFor(nil),
		getMessage: func(name string) (*chatapi.Message, error) {
			return rawMsg(name, "spaces/A/threads/t1", "users/1", "", "hello", "2026-07-25T09:00:00Z"), nil
		},
	}

	_, err := NewEngine(api, cancelOnLookupDir{cancel: cancel}).Message(ctx, "spaces/A/messages/t1.t1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Engine.Message err = %v, want context.Canceled", err)
	}
}

func TestEngineRunFailsWhenSingleExplicitSpaceFails(t *testing.T) {
	wantErr := &googleapi.Error{Code: 403, Message: "Forbidden"}

	t.Run("ListMessages failure on single --space", func(t *testing.T) {
		api := &fakeAPI{
			t:        t,
			getSpace: func(name string) (*chatapi.Space, error) { return &chatapi.Space{Name: name, DisplayName: "Alpha"}, nil },
			messages: func(string, ListOpts) ([]*chatapi.Message, error) { return nil, wantErr },
		}
		_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
			Space: "spaces/A",
			Now:   fixedTime(t, "2026-07-26T00:00:00Z"),
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("Engine.Run err = %v, want %v", err, wantErr)
		}
	})

	t.Run("SpaceReadState failure on single --space --unread", func(t *testing.T) {
		api := &fakeAPI{
			t:         t,
			getSpace:  func(name string) (*chatapi.Space, error) { return &chatapi.Space{Name: name, DisplayName: "Alpha"}, nil },
			readState: func(string) (string, time.Time, error) { return "", time.Time{}, wantErr },
		}
		_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
			Space:      "spaces/A",
			UnreadOnly: true,
			Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("Engine.Run err = %v, want %v", err, wantErr)
		}
	})
}

func TestEngineRunFailsWhenAllSpacesFail(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			return nil, fmt.Errorf("boom %s", parent)
		},
	}
	_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err == nil || !strings.Contains(err.Error(), "all spaces failed") {
		t.Fatalf("Engine.Run err = %v, want 'all spaces failed'", err)
	}
	if !strings.Contains(err.Error(), "spaces/A") || !strings.Contains(err.Error(), "spaces/B") {
		t.Fatalf("combined error should list failed spaces, got: %v", err)
	}
}

func TestReadStatesShortCircuitsOnGlobalError(t *testing.T) {
	scopeErr := &googleapi.Error{
		Code:    403,
		Message: "Request had insufficient authentication scopes.",
	}
	spaces := make([]*chatapi.Space, 40)
	for i := range spaces {
		spaces[i] = &chatapi.Space{Name: fmt.Sprintf("spaces/S%d", i)}
	}
	var calls atomic.Int32
	api := &fakeAPI{
		t:      t,
		spaces: spaces,
		readState: func(string) (string, time.Time, error) {
			calls.Add(1)
			return "", time.Time{}, scopeErr
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		UnreadOnly: true,
		Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if !errors.Is(err, scopeErr) {
		t.Fatalf("Engine.Run err = %v, want %v", err, scopeErr)
	}
	if got := calls.Load(); got > maxConcurrentSpaces+1 {
		t.Fatalf("SpaceReadState called %d times across 40 spaces on global scope error; expected short-circuit", got)
	}
}

func TestUserIDFromSpacesEmptySliceReturnsError(t *testing.T) {
	_, err := NewEngine(&fakeAPI{t: t}, nullDirectory{}).userIDFromSpaces(context.Background(), nil)
	if err == nil {
		t.Fatal("userIDFromSpaces(nil) returned nil error, want non-nil error")
	}
}

func TestUnreadWithoutSinceLabelsWindowSinceLastRead(t *testing.T) {
	api := &fakeAPI{
		t:         t,
		spaces:    []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		readState: readStateFor(map[string]string{"spaces/A": "2026-07-20T00:00:00Z"}),
		messages:  func(string, ListOpts) ([]*chatapi.Message, error) { return nil, nil },
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		UnreadOnly: true,
		Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Window != "since last read" {
		t.Fatalf("Summary.Window = %q, want %q", res.Summary.Window, "since last read")
	}
}

func TestScanSpacesProgressPrintsNothingWhenZeroSpaces(t *testing.T) {
	var prog strings.Builder
	api := &fakeAPI{t: t}
	_, _, _ = NewEngine(api, nullDirectory{}).scanSpaces(context.Background(), nil, Query{Progress: &prog}, time.Time{}, time.Now(), nil, "")
	if prog.Len() != 0 {
		t.Fatalf("expected no progress output for 0 spaces, got %q", prog.String())
	}
}

func TestEngineRunUntilWithoutSinceAnchorsDefaultWindow(t *testing.T) {
	var gotFilter string
	api := &fakeAPI{
		t:      t,
		spaces: []*chatapi.Space{{Name: "spaces/A", DisplayName: "Alpha"}},
		messages: func(_ string, o ListOpts) ([]*chatapi.Message, error) {
			gotFilter = o.Filter
			return nil, nil
		},
	}
	until := fixedTime(t, "2026-07-01T00:00:00Z")
	now := fixedTime(t, "2026-07-26T00:00:00Z")
	_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Until: until,
		Now:   now,
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	wantSince := `create_time > "2026-06-24T00:00:00Z"`
	wantUntil := `create_time < "2026-07-01T00:00:00Z"`
	if !strings.Contains(gotFilter, wantSince) || !strings.Contains(gotFilter, wantUntil) {
		t.Fatalf("filter = %q, want both %q and %q", gotFilter, wantSince, wantUntil)
	}
}

func TestEngineRunUnreadUntilSkipsInvertedSpacesAndAnchorsNeverRead(t *testing.T) {
	var called sync.Map
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/LATER", DisplayName: "Later"},
			{Name: "spaces/EARLIER", DisplayName: "Earlier"},
			{Name: "spaces/NEVER", DisplayName: "NeverRead"},
		},
		readState: readStateFor(map[string]string{
			"spaces/LATER":   "2026-07-25T00:00:00Z", // >= until: must skip ListMessages
			"spaces/EARLIER": "2026-07-10T00:00:00Z", // < until: normal window
			// spaces/NEVER has zero lastRead: must anchor 7d before until (2026-07-13)
		}),
		messages: func(parent string, o ListOpts) ([]*chatapi.Message, error) {
			called.Store(parent, o.Filter)
			return nil, nil
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		UnreadOnly: true,
		Until:      fixedTime(t, "2026-07-20T00:00:00Z"),
		Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	if _, ok := called.Load("spaces/LATER"); ok {
		t.Fatalf("ListMessages should not be called for space with lastRead >= until")
	}
	if f, ok := called.Load("spaces/EARLIER"); !ok || !strings.Contains(f.(string), `create_time > "2026-07-10T00:00:00Z"`) || !strings.Contains(f.(string), `create_time < "2026-07-20T00:00:00Z"`) {
		t.Fatalf("spaces/EARLIER filter = %v, want 2026-07-10..2026-07-20", f)
	}
	if f, ok := called.Load("spaces/NEVER"); !ok || !strings.Contains(f.(string), `create_time > "2026-07-13T00:00:00Z"`) || !strings.Contains(f.(string), `create_time < "2026-07-20T00:00:00Z"`) {
		t.Fatalf("spaces/NEVER filter = %v, want anchored 2026-07-13..2026-07-20", f)
	}
	if res.Summary.Spaces != 3 {
		t.Fatalf("Summary.Spaces = %d, want 3", res.Summary.Spaces)
	}
}

func TestNewEngineNilDirectoryDoesNotPanic(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"},
			{Name: "spaces/DM1", SpaceType: "DIRECT_MESSAGE"},
		},
		getSpace: func(name string) (*chatapi.Space, error) {
			return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
		},
		listPins: func(string) ([]*chatapi.MessagePin, error) {
			return []*chatapi.MessagePin{{Name: "spaces/A/messagePins/t1.m2", Message: "spaces/A/messages/t1.m2"}}, nil
		},
		getMessage: func(name string) (*chatapi.Message, error) {
			return rawMsg(name, "spaces/A/threads/t1", "users/1", "", "hello", "2026-07-25T09:00:00Z"), nil
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			if parent == "spaces/A" {
				return []*chatapi.Message{
					rawMsg("spaces/A/messages/t1.m2", "spaces/A/threads/t1", "users/1", "", "reply", "2026-07-25T09:05:00Z"),
				}, nil
			}
			return nil, nil
		},
		latest: func(string, int) ([]*chatapi.Message, error) {
			return []*chatapi.Message{
				rawMsg("spaces/DM1/messages/t1.m1", "spaces/DM1/threads/t1", "users/2", "", "hi", "2026-07-25T09:00:00Z"),
			}, nil
		},
	}

	e := NewEngine(api, nil)
	if _, err := e.Run(context.Background(), Query{Now: fixedTime(t, "2026-07-26T00:00:00Z")}); err != nil {
		t.Fatalf("Run with nil dir error: %v", err)
	}
	if _, err := e.Spaces(context.Background(), Query{Now: fixedTime(t, "2026-07-26T00:00:00Z")}); err != nil {
		t.Fatalf("Spaces with nil dir error: %v", err)
	}
	if _, err := e.Pins(context.Background(), PinsQuery{Spaces: []string{"A"}}); err != nil {
		t.Fatalf("Pins with nil dir error: %v", err)
	}
}

func TestEngineRunSummarySpacesCountsOnlySuccessfulScans(t *testing.T) {
	api := &fakeAPI{
		t: t,
		spaces: []*chatapi.Space{
			{Name: "spaces/A", DisplayName: "Alpha"},
			{Name: "spaces/B", DisplayName: "Beta"},
		},
		messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
			if parent == "spaces/B" {
				return nil, &googleapi.Error{Code: 403, Message: "Forbidden"}
			}
			return []*chatapi.Message{
				rawMsg("spaces/A/messages/t1.t1", "spaces/A/threads/t1", "users/1", "Linh", "hi", "2026-07-25T09:00:00Z"),
			}, nil
		},
	}
	res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	if res.Summary.Spaces != 1 {
		t.Fatalf("Summary.Spaces = %d, want 1 (only successfully scanned spaces)", res.Summary.Spaces)
	}
	if len(res.Errors) != 1 {
		t.Fatalf("len(Errors) = %d, want 1", len(res.Errors))
	}
}

func TestScanSpacesShortCircuitsOnGlobalError(t *testing.T) {
	scopeErr := &googleapi.Error{
		Code:    403,
		Message: "Request had insufficient authentication scopes.",
	}
	spaces := make([]*chatapi.Space, 40)
	for i := range spaces {
		spaces[i] = &chatapi.Space{Name: fmt.Sprintf("spaces/S%d", i)}
	}
	var calls atomic.Int32
	api := &fakeAPI{
		t:      t,
		spaces: spaces,
		messages: func(string, ListOpts) ([]*chatapi.Message, error) {
			calls.Add(1)
			return nil, scopeErr
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
		Now: fixedTime(t, "2026-07-26T00:00:00Z"),
	})
	if !errors.Is(err, scopeErr) {
		t.Fatalf("Engine.Run err = %v, want %v", err, scopeErr)
	}
	if got := calls.Load(); got > maxConcurrentSpaces+1 {
		t.Fatalf("ListMessages called %d times across 40 spaces on global scope error; expected short-circuit", got)
	}
}

func TestReadStatesDoesNotAbortAllSpacesOnSingleSpaceServerError(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"500 internal error", &googleapi.Error{Code: 500, Message: "Internal Error"}},
		{"503 unavailable", &googleapi.Error{Code: 503, Message: "Service Unavailable"}},
		{"per-request deadline exceeded", context.DeadlineExceeded},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAPI{
				t: t,
				spaces: []*chatapi.Space{
					{Name: "spaces/FAIL", DisplayName: "Broken"},
					{Name: "spaces/OK", DisplayName: "Healthy"},
				},
				readState: func(spaceName string) (string, time.Time, error) {
					if spaceName == "spaces/FAIL" {
						return "", time.Time{}, tc.err
					}
					return "users/114427003/spaces/OK/spaceReadState", fixedTime(t, "2026-07-25T08:00:00Z"), nil
				},
				messages: func(parent string, _ ListOpts) ([]*chatapi.Message, error) {
					if parent != "spaces/OK" {
						t.Errorf("unexpected ListMessages(%q)", parent)
						return nil, nil
					}
					return []*chatapi.Message{
						rawMsg("spaces/OK/messages/t1.t1", "spaces/OK/threads/t1", "users/2", "Linh", "unread msg", "2026-07-25T09:00:00Z"),
					}, nil
				},
			}

			res, err := NewEngine(api, nullDirectory{}).Run(context.Background(), Query{
				UnreadOnly: true,
				Now:        fixedTime(t, "2026-07-26T00:00:00Z"),
			})
			if err != nil {
				t.Fatalf("Engine.Run(UnreadOnly) aborted on single-space %s: %v", tc.name, err)
			}
			if len(res.Spaces) != 1 || res.Spaces[0].Space.ID != "spaces/OK" {
				t.Fatalf("Spaces = %+v, want healthy spaces/OK", res.Spaces)
			}
			if len(res.Errors) != 1 || res.Errors[0].SpaceID != "spaces/FAIL" {
				t.Fatalf("Errors = %+v, want 1 SpaceError for spaces/FAIL", res.Errors)
			}
		})
	}
}
