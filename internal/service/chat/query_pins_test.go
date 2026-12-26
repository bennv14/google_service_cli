package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	chatapi "google.golang.org/api/chat/v1"
	"google.golang.org/api/googleapi"
)

type flushingDirectory struct {
	*fakeDirectory
	flushed atomic.Int32
}

func (f *flushingDirectory) Recall(string) (Person, bool) { return Person{}, false }
func (f *flushingDirectory) Remember(string, Person)      {}
func (f *flushingDirectory) Flush()                       { f.flushed.Add(1) }

func TestPinsSingleAndMultiSpaceWithDeduplication(t *testing.T) {
	var spaceCalls atomic.Int32
	var pinCalls atomic.Int32

	api := &fakeAPI{
		t: t,
		getSpace: func(name string) (*chatapi.Space, error) {
			spaceCalls.Add(1)
			switch name {
			case "spaces/A":
				return &chatapi.Space{Name: "spaces/A", DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			case "spaces/B":
				return &chatapi.Space{Name: "spaces/B", DisplayName: "Beta", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			default:
				return nil, errors.New("unexpected space " + name)
			}
		},
		listPins: func(parent string) ([]*chatapi.MessagePin, error) {
			pinCalls.Add(1)
			switch parent {
			case "spaces/A":
				return []*chatapi.MessagePin{
					{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
					// Duplicate message ref and empty message ref should be ignored.
					{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
					{Name: "spaces/A/messagePins/empty", Message: ""},
				}, nil
			case "spaces/B":
				return []*chatapi.MessagePin{
					{Name: "spaces/B/messagePins/t9.t9", Message: "spaces/B/messages/t9.t9"},
				}, nil
			default:
				return nil, nil
			}
		},
		getMessage: func(name string) (*chatapi.Message, error) {
			switch name {
			case "spaces/A/messages/t1.t1":
				return rawMsg(name, "spaces/A/threads/t1", "users/1", "", "old pin", "2026-07-20T09:00:00Z"), nil
			case "spaces/B/messages/t9.t9":
				return rawMsg(name, "spaces/B/threads/t9", meUser, "", "newest pin", "2026-07-25T10:00:00Z"), nil
			default:
				return nil, errors.New("not found")
			}
		},
	}

	dir := &flushingDirectory{
		fakeDirectory: &fakeDirectory{
			people: map[string]Person{
				"users/1": {Name: "Linh Tran", Email: "linh@example.com"},
				meUser:    {Name: "Ben", Email: "ben@example.com"},
			},
		},
	}

	res, err := NewEngine(api, dir).Pins(context.Background(), PinsQuery{
		Spaces:       []string{"A", "spaces/A", "spaces/B", "B"},
		AccountIndex: "2",
	})
	if err != nil {
		t.Fatalf("Pins error: %v", err)
	}
	if atomic.LoadInt32(&api.listCalls) != 0 {
		t.Fatalf("ListSpaces must never be called, got %d calls", api.listCalls)
	}
	if spaceCalls.Load() != 2 || pinCalls.Load() != 2 {
		t.Fatalf("dedup failed: getSpace=%d listPins=%d, want 2 each", spaceCalls.Load(), pinCalls.Load())
	}
	if len(res.Spaces) != 2 {
		t.Fatalf("len(res.Spaces) = %d, want 2", len(res.Spaces))
	}
	// Beta has the newer pinned message so it comes first.
	if res.Spaces[0].Space.Name != "Beta" || res.Spaces[1].Space.Name != "Alpha" {
		t.Fatalf("space order = [%s, %s], want [Beta, Alpha]", res.Spaces[0].Space.Name, res.Spaces[1].Space.Name)
	}
	if res.Spaces[0].Space.Link != "https://chat.google.com/u/2/app/chat/B" {
		t.Fatalf("AccountIndex did not reach space link: %q", res.Spaces[0].Space.Link)
	}
	if got := res.Spaces[0].Threads[0].Messages[0].Sender; !got.IsMe || got.Name != "Ben" {
		t.Fatalf("caller message sender = %+v, want IsMe=true Name=Ben", got)
	}
	if got := res.Spaces[1].Threads[0].Messages[0].Sender; got.IsMe || got.Name != "Linh Tran" || got.Email != "linh@example.com" {
		t.Fatalf("other sender = %+v, want Linh Tran", got)
	}
	if res.Summary != (Summary{Spaces: 2, Threads: 2, Messages: 2, Pinned: true}) {
		t.Fatalf("Summary = %+v", res.Summary)
	}
	if dir.flushed.Load() != 1 {
		t.Fatalf("directory cache flushed %d times, want 1", dir.flushed.Load())
	}
}

func TestPinsEmptyReturnsZeroMessagesWithPinnedSummary(t *testing.T) {
	api := &fakeAPI{
		t: t,
		getSpace: func(name string) (*chatapi.Space, error) {
			return &chatapi.Space{Name: name, DisplayName: "Quiet", SpaceType: "SPACE"}, nil
		},
		listPins: func(string) ([]*chatapi.MessagePin, error) {
			return nil, nil
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"spaces/Q"}})
	if err != nil {
		t.Fatalf("Pins error: %v", err)
	}
	if len(res.Spaces) != 0 {
		t.Fatalf("len(res.Spaces) = %d, want 0", len(res.Spaces))
	}
	if res.Summary != (Summary{Spaces: 1, Threads: 0, Messages: 0, Pinned: true}) {
		t.Fatalf("Summary = %+v", res.Summary)
	}
}

func TestPinsInvalidSpaceIDFailsFastWithoutAPICalls(t *testing.T) {
	api := &fakeAPI{t: t} // all hooks nil -> any API call fails the test loudly
	for _, spaces := range [][]string{
		nil,
		{"Backend Team"},
		{"linh@example.com"},
		{"spaces/A", "https://chat.google.com/room/B"},
		{"spaces/"},
	} {
		_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: spaces})
		if err == nil {
			t.Errorf("Pins(%v) succeeded, want error", spaces)
		}
		if atomic.LoadInt32(&api.listCalls) != 0 {
			t.Fatalf("ListSpaces was called for %v", spaces)
		}
	}
}

func TestPinsErrorHandlingSinglePartialAndTotalFailure(t *testing.T) {
	t.Run("single space failure returns underlying error directly", func(t *testing.T) {
		wantErr := &googleapi.Error{Code: 404, Message: "Space not found"}
		api := &fakeAPI{
			t: t,
			getSpace: func(string) (*chatapi.Space, error) {
				return nil, wantErr
			},
		}
		_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"spaces/MISSING"}})
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
	})

	t.Run("multi-space partial failure keeps healthy space and populates Errors", func(t *testing.T) {
		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				if name == "spaces/BAD" {
					return nil, &googleapi.Error{Code: 403, Message: "forbidden"}
				}
				return &chatapi.Space{Name: name, DisplayName: "Good", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				return []*chatapi.MessagePin{{Name: "spaces/GOOD/messagePins/t1.t1", Message: "spaces/GOOD/messages/t1.t1"}}, nil
			},
			getMessage: func(name string) (*chatapi.Message, error) {
				return rawMsg(name, "spaces/GOOD/threads/t1", "users/1", "Linh", "still works", "2026-07-25T09:00:00Z"), nil
			},
		}
		res, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"GOOD", "BAD"}})
		if err != nil {
			t.Fatalf("partial failure must not return error: %v", err)
		}
		if len(res.Spaces) != 1 || res.Spaces[0].Space.ID != "spaces/GOOD" {
			t.Fatalf("Spaces = %+v, want only spaces/GOOD", res.Spaces)
		}
		if len(res.Errors) != 1 || res.Errors[0].SpaceID != "spaces/BAD" {
			t.Fatalf("Errors = %+v, want 1 error for spaces/BAD", res.Errors)
		}
		if res.Summary.Spaces != 1 || res.Summary.Messages != 1 || !res.Summary.Pinned {
			t.Fatalf("Summary = %+v", res.Summary)
		}
	})

	t.Run("multi-space total failure returns formatted non-wrapping breakdown", func(t *testing.T) {
		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				if name == "spaces/A" {
					return nil, &googleapi.Error{Code: 404, Message: "not found A"}
				}
				return &chatapi.Space{Name: name, DisplayName: "Beta"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				return nil, &googleapi.Error{Code: 403, Message: "denied B"}
			},
		}
		_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"A", "B"}})
		if err == nil {
			t.Fatal("expected error when all spaces fail")
		}
		msg := err.Error()
		for _, want := range []string{"all spaces failed:", "spaces/A:", "not found:", "spaces/B:", "permission denied"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("error %q missing %q", msg, want)
			}
		}
		// Must NOT wrap a *googleapi.Error so outer gerr.Friendly preserves the full breakdown.
		if _, ok := errors.AsType[*googleapi.Error](err); ok {
			t.Fatalf("multi-space failure error must not wrap *googleapi.Error: %v", err)
		}
	})
}

func TestPinsConsolidatedWarningWhenSomeMessagesUnreadable(t *testing.T) {
	api := &fakeAPI{
		t: t,
		getSpace: func(name string) (*chatapi.Space, error) {
			return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
		},
		listPins: func(string) ([]*chatapi.MessagePin, error) {
			return []*chatapi.MessagePin{
				{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
				{Name: "spaces/A/messagePins/t2.t2", Message: "spaces/A/messages/t2.t2"},
				{Name: "spaces/A/messagePins/t3.t3", Message: "spaces/A/messages/t3.t3"},
			}, nil
		},
		getMessage: func(name string) (*chatapi.Message, error) {
			if name == "spaces/A/messages/t1.t1" {
				return rawMsg(name, "spaces/A/threads/t1", "users/1", "Linh", "readable", "2026-07-25T09:00:00Z"), nil
			}
			return nil, &googleapi.Error{Code: 404, Message: "deleted"}
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"A"}})
	if err != nil {
		t.Fatalf("Pins error: %v", err)
	}
	if len(res.Spaces) != 1 || res.Summary.Messages != 1 {
		t.Fatalf("expected 1 readable message, got spaces=%+v summary=%+v", res.Spaces, res.Summary)
	}
	wantWarn := "2 pinned messages: could not be read"
	if len(res.Warnings) != 1 || res.Warnings[0] != wantWarn {
		t.Fatalf("Warnings = %v, want [%q]", res.Warnings, wantWarn)
	}
}

func TestPinsLimitKeepsNewestAcrossSpaces(t *testing.T) {
	api := &fakeAPI{
		t: t,
		getSpace: func(name string) (*chatapi.Space, error) {
			return &chatapi.Space{Name: name, DisplayName: name, SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
		},
		listPins: func(parent string) ([]*chatapi.MessagePin, error) {
			if parent == "spaces/A" {
				return []*chatapi.MessagePin{
					{Message: "spaces/A/messages/t1.t1"},
					{Message: "spaces/A/messages/t2.t2"},
				}, nil
			}
			return []*chatapi.MessagePin{
				{Message: "spaces/B/messages/t3.t3"},
			}, nil
		},
		getMessage: func(name string) (*chatapi.Message, error) {
			switch name {
			case "spaces/A/messages/t1.t1":
				return rawMsg(name, "spaces/A/threads/t1", "users/1", "Linh", "oldest", "2026-07-20T09:00:00Z"), nil
			case "spaces/A/messages/t2.t2":
				return rawMsg(name, "spaces/A/threads/t2", "users/1", "Linh", "newest", "2026-07-25T12:00:00Z"), nil
			case "spaces/B/messages/t3.t3":
				return rawMsg(name, "spaces/B/threads/t3", "users/2", "Huy", "middle", "2026-07-23T09:00:00Z"), nil
			default:
				return nil, errors.New("unexpected")
			}
		},
	}

	res, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{
		Spaces: []string{"A", "B"},
		Limit:  2,
	})
	if err != nil {
		t.Fatalf("Pins error: %v", err)
	}
	if res.Summary.Messages != 2 || res.Summary.Spaces != 2 {
		t.Fatalf("Summary = %+v, want Spaces=2 Messages=2", res.Summary)
	}
	var texts []string
	for _, sg := range res.Spaces {
		for _, tg := range sg.Threads {
			for _, m := range tg.Messages {
				texts = append(texts, m.Text)
			}
		}
	}
	slices.Sort(texts)
	if !slices.Equal(texts, []string{"middle", "newest"}) {
		t.Fatalf("kept texts = %v, want [middle newest]", texts)
	}
}

func TestPinsThreadTitleFetchAndSkipThreadTitles(t *testing.T) {
	makeAPI := func(t *testing.T) *fakeAPI {
		return &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				// Pinned mid-thread reply (t2.m9) — thread head is t2.t2.
				return []*chatapi.MessagePin{
					{Name: "spaces/A/messagePins/t2.m9", Message: "spaces/A/messages/t2.m9"},
				}, nil
			},
			getMessage: func(name string) (*chatapi.Message, error) {
				switch name {
				case "spaces/A/messages/t2.m9":
					return rawMsg(name, "spaces/A/threads/t2", "users/2", "", "pinned reply", "2026-07-25T10:00:00Z"), nil
				case "spaces/A/messages/t2.t2":
					return rawMsg(name, "spaces/A/threads/t2", "users/1", "", "Launch checklist", "2026-07-25T09:00:00Z"), nil
				default:
					return nil, errors.New("unexpected GetMessage " + name)
				}
			},
		}
	}

	dir := &fakeDirectory{
		people: map[string]Person{
			"users/1": {Name: "Linh Tran"},
			"users/2": {Name: "Huy Nguyen"},
		},
	}

	t.Run("fetches thread title for pinned mid-thread reply", func(t *testing.T) {
		api := makeAPI(t)
		res, err := NewEngine(api, dir).Pins(context.Background(), PinsQuery{Spaces: []string{"A"}})
		if err != nil {
			t.Fatalf("Pins error: %v", err)
		}
		th := res.Spaces[0].Threads[0].Thread
		if !th.Partial || th.Title != "Launch checklist" || th.HeadSender != "Linh Tran" {
			t.Fatalf("thread = %+v, want Partial=true Title='Launch checklist' HeadSender='Linh Tran'", th)
		}
		if !slices.Contains(api.getMessageNames(), "spaces/A/messages/t2.t2") {
			t.Fatalf("expected head message fetch, got %v", api.getMessageNames())
		}
	})

	t.Run("skipThreadTitles suppresses opening message fetch", func(t *testing.T) {
		api := makeAPI(t)
		res, err := NewEngine(api, dir).Pins(context.Background(), PinsQuery{
			Spaces:           []string{"A"},
			skipThreadTitles: true,
		})
		if err != nil {
			t.Fatalf("Pins error: %v", err)
		}
		th := res.Spaces[0].Threads[0].Thread
		if th.Title != "" {
			t.Fatalf("Title = %q, want empty when skipThreadTitles is true", th.Title)
		}
		if slices.Contains(api.getMessageNames(), "spaces/A/messages/t2.t2") {
			t.Fatalf("unexpected head message fetch when skipThreadTitles is true: %v", api.getMessageNames())
		}
	})
}

func TestPinsContextCancellationReturnsError(t *testing.T) {
	t.Run("cancelled during fetchSpacesAndPins after one space succeeds", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				if name == "spaces/B" {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			},
			listPins: func(parent string) ([]*chatapi.MessagePin, error) {
				if parent == "spaces/A" {
					cancel()
					return []*chatapi.MessagePin{
						{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
					}, nil
				}
				return nil, ctx.Err()
			},
		}

		_, err := NewEngine(api, nullDirectory{}).Pins(ctx, PinsQuery{Spaces: []string{"A", "B"}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if got := api.getMessageCalls(); got != 0 {
			t.Fatalf("expected no GetMessage calls after fetchSpacesAndPins cancellation, got %d", got)
		}
	})

	t.Run("cancelled during hydratePinnedMessages", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				return []*chatapi.MessagePin{
					{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
					{Name: "spaces/A/messagePins/t2.t2", Message: "spaces/A/messages/t2.t2"},
				}, nil
			},
			getMessage: func(name string) (*chatapi.Message, error) {
				if name == "spaces/A/messages/t1.t1" {
					cancel()
					return rawMsg(name, "spaces/A/threads/t1", "users/1", "Linh", "first", "2026-07-25T09:00:00Z"), nil
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}

		_, err := NewEngine(api, nullDirectory{}).Pins(ctx, PinsQuery{Spaces: []string{"A"}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("cancelled during resolveNames", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				return []*chatapi.MessagePin{
					{Name: "spaces/A/messagePins/t1.t1", Message: "spaces/A/messages/t1.t1"},
				}, nil
			},
			getMessage: func(name string) (*chatapi.Message, error) {
				return rawMsg(name, "spaces/A/threads/t1", "users/1", "", "pinned", "2026-07-25T09:00:00Z"), nil
			},
		}

		_, err := NewEngine(api, cancelOnLookupDir{cancel: cancel}).Pins(ctx, PinsQuery{Spaces: []string{"A"}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestEnginePinsShortCircuitsAndReturnsGlobalErrorOnHydrate(t *testing.T) {
	scopeErr := &googleapi.Error{
		Code:    403,
		Message: "Request had insufficient authentication scopes.",
	}
	pins := make([]*chatapi.MessagePin, 30)
	for i := range pins {
		pins[i] = &chatapi.MessagePin{
			Name:    fmt.Sprintf("spaces/A/messagePins/t%d.t%d", i, i),
			Message: fmt.Sprintf("spaces/A/messages/t%d.t%d", i, i),
		}
	}
	api := &fakeAPI{
		t: t,
		getSpace: func(name string) (*chatapi.Space, error) {
			return &chatapi.Space{Name: name, DisplayName: "Alpha", SpaceType: "SPACE", SpaceThreadingState: "THREADED_MESSAGES"}, nil
		},
		listPins: func(string) ([]*chatapi.MessagePin, error) {
			return pins, nil
		},
		getMessage: func(string) (*chatapi.Message, error) {
			return nil, scopeErr
		},
	}

	_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: []string{"A"}})
	if !errors.Is(err, scopeErr) {
		t.Fatalf("Engine.Pins err = %v, want %v", err, scopeErr)
	}
	if got := api.getMessageCalls(); got > maxConcurrentSpaces+1 {
		t.Fatalf("GetMessage called %d times across 30 pins on global scope error; expected short-circuit", got)
	}
}

func TestEnginePinsShortCircuitsAndReturnsGlobalErrorOnFetchSpacesAndPins(t *testing.T) {
	spaceIDs := make([]string, 30)
	for i := range spaceIDs {
		spaceIDs[i] = fmt.Sprintf("S%d", i)
	}

	t.Run("GetSpace global error", func(t *testing.T) {
		scopeErr := &googleapi.Error{
			Code:    403,
			Message: "Request had insufficient authentication scopes.",
		}
		var spaceCalls, pinCalls atomic.Int32
		api := &fakeAPI{
			t: t,
			getSpace: func(string) (*chatapi.Space, error) {
				spaceCalls.Add(1)
				return nil, scopeErr
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				pinCalls.Add(1)
				return nil, nil
			},
		}

		_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: spaceIDs})
		if !errors.Is(err, scopeErr) {
			t.Fatalf("Engine.Pins err = %v, want %v", err, scopeErr)
		}
		if got := spaceCalls.Load(); got > maxConcurrentSpaces+1 {
			t.Fatalf("GetSpace called %d times across 30 spaces on global scope error; expected short-circuit", got)
		}
		if got := pinCalls.Load(); got != 0 {
			t.Fatalf("ListMessagePins called %d times, want 0", got)
		}
	})

	t.Run("ListMessagePins global error", func(t *testing.T) {
		rateErr := &googleapi.Error{Code: 429, Message: "Too Many Requests"}
		var pinCalls atomic.Int32
		api := &fakeAPI{
			t: t,
			getSpace: func(name string) (*chatapi.Space, error) {
				return &chatapi.Space{Name: name, DisplayName: name, SpaceType: "SPACE"}, nil
			},
			listPins: func(string) ([]*chatapi.MessagePin, error) {
				pinCalls.Add(1)
				return nil, rateErr
			},
		}

		_, err := NewEngine(api, nullDirectory{}).Pins(context.Background(), PinsQuery{Spaces: spaceIDs})
		if !errors.Is(err, rateErr) {
			t.Fatalf("Engine.Pins err = %v, want %v", err, rateErr)
		}
		if got := pinCalls.Load(); got > maxConcurrentSpaces+1 {
			t.Fatalf("ListMessagePins called %d times across 30 spaces on 429; expected short-circuit", got)
		}
	})
}
