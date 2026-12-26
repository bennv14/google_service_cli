package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func fixedTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func sampleResult(t *testing.T) Result {
	t.Helper()
	lastRead := fixedTime(t, "2026-07-25T15:45:00Z")
	return Result{
		Spaces: []SpaceGroup{{
			Space: SpaceInfo{
				ID:           "spaces/AAQAbc123XyZ",
				Name:         "Backend Team",
				Type:         "SPACE",
				Threading:    "THREADED_MESSAGES",
				LastReadTime: &lastRead,
				UnreadCount:  1,
				Link:         "https://chat.google.com/u/0/app/chat/AAQAbc123XyZ",
			},
			Threads: []ThreadGroup{{
				Thread: ThreadInfo{
					ID:           "spaces/AAQAbc123XyZ/threads/kR3nP",
					MessageCount: 1,
					LastActivity: fixedTime(t, "2026-07-25T09:12:04Z"),
					Link:         "https://chat.google.com/room/AAQAbc123XyZ/kR3nP/kR3nP",
				},
				Messages: []MessageInfo{{
					ID:           "spaces/AAQAbc123XyZ/messages/kR3nP.kR3nP",
					ThreadID:     "spaces/AAQAbc123XyZ/threads/kR3nP",
					IsThreadHead: true,
					CreateTime:   fixedTime(t, "2026-07-25T09:12:04Z"),
					Sender:       Sender{ID: "users/108812449", Name: "Linh Tran", Type: "HUMAN"},
					Text:         "review PR #221 please,\nit blocks the release",
					Mentions:     []string{"users/114427003"},
					MentionsMe:   true,
					Link:         "https://chat.google.com/room/AAQAbc123XyZ/kR3nP/kR3nP",
				}},
			}},
		}},
		Summary: Summary{Spaces: 12, Messages: 8, Threads: 4, Unread: 4, Window: "2 days"},
	}
}

func TestResultMarshalsAsSpaceArray(t *testing.T) {
	b, err := json.Marshal(sampleResult(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("Result must marshal as a JSON array of spaces: %v (%s)", err, b)
	}
	if len(got) != 1 {
		t.Fatalf("got %d spaces", len(got))
	}
	sp := got[0]["space"].(map[string]any)
	if sp["id"] != "spaces/AAQAbc123XyZ" || sp["unreadCount"].(float64) != 1 {
		t.Fatalf("space = %v", sp)
	}
	msgs := got[0]["threads"].([]any)[0].(map[string]any)["messages"].([]any)
	m := msgs[0].(map[string]any)
	if m["isThreadHead"] != true || m["mentionsMe"] != true {
		t.Fatalf("message = %v", m)
	}
	if _, ok := m["threadId"]; ok {
		t.Fatal("threadId must not appear in JSON; the thread level already carries it")
	}
	// Summary and errors are stderr concerns, so `-o json > out.json` must stay
	// valid JSON: the top level must be an array, not an object exposing those
	// fields as keys (already enforced above by unmarshaling into []map[string]any),
	// and neither field name may appear as a key at all, case-insensitively, in
	// case a fallback to default struct marshaling emits them capitalized.
	lb := strings.ToLower(string(b))
	if strings.Contains(lb, `"summary"`) || strings.Contains(lb, `"errors"`) {
		t.Fatalf("JSON leaked stderr-only fields: %s", b)
	}
}

func TestEmptyResultMarshalsAsEmptyArray(t *testing.T) {
	b, err := json.Marshal(Result{})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Fatalf("empty Result = %s, want []", b)
	}
}

func TestResultTableIsFlatAndSingleLine(t *testing.T) {
	r := sampleResult(t)
	if h := r.Headers(); len(h) != 5 || h[0] != "TIME" || h[4] != "TEXT" {
		t.Fatalf("Headers() = %v", h)
	}
	rows := r.Rows()
	if len(rows) != 1 {
		t.Fatalf("Rows() = %v", rows)
	}
	if rows[0][1] != "Backend Team" || rows[0][2] != "kR3nP" || rows[0][3] != "Linh Tran" {
		t.Fatalf("Rows()[0] = %v", rows[0])
	}
	if strings.Contains(rows[0][4], "\n") {
		t.Fatalf("table cell must be single-line: %q", rows[0][4])
	}
}

func TestSpaceListView(t *testing.T) {
	sl := SpaceList{Spaces: []SpaceInfo{{
		ID: "spaces/A", Name: "Backend Team", Type: "SPACE",
		Threading: "THREADED_MESSAGES", UnreadCount: 3,
	}}}
	if h := sl.Headers(); len(h) != 6 || h[1] != "NAME" || h[4] != "UNREAD" {
		t.Fatalf("Headers() = %v", h)
	}
	rows := sl.Rows()
	if len(rows) != 1 || rows[0][0] != "spaces/A" || rows[0][4] != "3" {
		t.Fatalf("Rows() = %v", rows)
	}
	b, err := json.Marshal(sl)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "[{") {
		t.Fatalf("SpaceList must marshal as an array: %s", b)
	}
}

func TestSummaryString(t *testing.T) {
	cases := []struct {
		in   Summary
		want string
	}{
		{Summary{Spaces: 12, Messages: 8, Threads: 4, Unread: 4, Window: "2 days"},
			"scanned 12 spaces · 2 days · 8 messages · 4 threads · 4 unread"},
		{Summary{Spaces: 1, Messages: 1, Window: "7 days"},
			"scanned 1 space · 7 days · 1 message"},
		{Summary{Spaces: 3},
			"scanned 3 spaces · 0 messages"},
		{Summary{Spaces: 2, Messages: 5, Threads: 3, Pinned: true},
			"scanned 2 spaces · 5 pinned messages · 3 threads"},
		{Summary{Spaces: 1, Messages: 1, Threads: 1, Pinned: true},
			"scanned 1 space · 1 pinned message · 1 thread"},
		{Summary{Spaces: 1, Messages: 0, Pinned: true},
			"scanned 1 space · 0 pinned messages"},
	}
	for _, c := range cases {
		if got := c.in.String(); got != c.want {
			t.Errorf("Summary.String() = %q, want %q", got, c.want)
		}
	}
}

func TestExcerptAndOneLine(t *testing.T) {
	if got := oneLine("a\nb   c\t d"); got != "a b c d" {
		t.Errorf("oneLine = %q", got)
	}
	if got := excerpt("hello world", 20); got != "hello world" {
		t.Errorf("excerpt = %q", got)
	}
	if got := excerpt("hello world", 5); got != "hello…" {
		t.Errorf("excerpt = %q", got)
	}
	// Truncation counts runes, not bytes.
	if got := excerpt("nghiêm túc lắm", 6); got != "nghiêm…" {
		t.Errorf("excerpt = %q", got)
	}
}

func TestSingleMessageOutput(t *testing.T) {
	tm, _ := time.Parse(time.RFC3339, "2026-08-19T10:30:00Z")
	msg := MessageInfo{
		ID:           "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
		RawName:      "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		IsThreadHead: true,
		CreateTime:   tm,
		Sender:       Sender{ID: "users/123", Name: "Nguyen Van A", Type: "HUMAN"},
		Text:         "Check out proposal",
		Attachments: []AttachmentInfo{
			{
				Name:        "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY/attachments/att1",
				ContentName: "proposal.pdf",
				ContentType: "application/pdf",
				Source:      "UPLOADED_CONTENT",
			},
		},
	}

	sm := SingleMessage{Message: msg}

	// Test TableView Headers and Rows
	headers := sm.Headers()
	if len(headers) != 5 || headers[4] != "ATTACHMENTS" {
		t.Fatalf("unexpected headers: %v", headers)
	}
	rows := sm.Rows()
	if len(rows) != 1 || rows[0][4] != "proposal.pdf" {
		t.Fatalf("unexpected rows: %v", rows)
	}

	// Test JSON marshaling
	data, err := json.Marshal(sm)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["id"] != "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY" {
		t.Errorf("decoded ID = %v", decoded["id"])
	}
	if decoded["text"] != "Check out proposal" {
		t.Errorf("decoded text = %v", decoded["text"])
	}
	atts, ok := decoded["attachments"].([]any)
	if !ok || len(atts) != 1 {
		t.Fatalf("decoded attachments = %v", decoded["attachments"])
	}
}

func TestDeleteResultViews(t *testing.T) {
	dr := DeleteResult{
		ID:      "A/t1/m1",
		Name:    "spaces/A/messages/t1.m1",
		Deleted: true,
	}

	b, err := json.Marshal(dr)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != "A/t1/m1" || got["name"] != "spaces/A/messages/t1.m1" || got["deleted"] != true {
		t.Fatalf("JSON = %v", got)
	}

	if h := dr.Headers(); len(h) != 2 || h[0] != "ID" || h[1] != "STATUS" {
		t.Fatalf("Headers = %v", h)
	}
	rows := dr.Rows()
	if len(rows) != 1 || rows[0][0] != "A/t1/m1" || rows[0][1] != "deleted" {
		t.Fatalf("Rows = %v", rows)
	}

	var buf strings.Builder
	if err := dr.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "Deleted message A/t1/m1\n" {
		t.Fatalf("Text = %q, want %q", buf.String(), "Deleted message A/t1/m1\n")
	}
}

func TestReactionResultViews(t *testing.T) {
	added := ReactionResult{
		Action:    "added",
		Emoji:     "👍",
		MessageID: "A/t1/m1",
		Name:      "spaces/A/messages/t1.m1/reactions/r1",
	}

	b, err := json.Marshal(added)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["action"] != "added" || got["emoji"] != "👍" || got["messageId"] != "A/t1/m1" || got["name"] != "spaces/A/messages/t1.m1/reactions/r1" {
		t.Fatalf("JSON = %v", got)
	}

	if h := added.Headers(); len(h) != 3 || h[0] != "ACTION" || h[1] != "EMOJI" || h[2] != "MESSAGE" {
		t.Fatalf("Headers = %v", h)
	}
	rows := added.Rows()
	if len(rows) != 1 || rows[0][0] != "added" || rows[0][1] != "👍" || rows[0][2] != "A/t1/m1" {
		t.Fatalf("Rows = %v", rows)
	}

	var buf strings.Builder
	if err := added.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "Added 👍 reaction to A/t1/m1\n" {
		t.Fatalf("added Text = %q", buf.String())
	}

	removed := ReactionResult{
		Action:    "removed",
		Emoji:     "👍",
		MessageID: "A/t1/m1",
		Name:      "spaces/A/messages/t1.m1/reactions/r1",
	}
	buf.Reset()
	if err := removed.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "Removed 👍 reaction from A/t1/m1\n" {
		t.Fatalf("removed Text = %q", buf.String())
	}
}

func TestPinResultViews(t *testing.T) {
	pinned := PinResult{
		Action:    "pinned",
		MessageID: "AAAA/t1/m1",
		Name:      "spaces/AAAA/messagePins/t1.m1",
	}

	b, err := json.Marshal(pinned)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["action"] != "pinned" || got["messageId"] != "AAAA/t1/m1" || got["name"] != "spaces/AAAA/messagePins/t1.m1" {
		t.Fatalf("JSON = %v", got)
	}

	if h := pinned.Headers(); len(h) != 2 || h[0] != "ACTION" || h[1] != "MESSAGE" {
		t.Fatalf("Headers = %v", h)
	}
	rows := pinned.Rows()
	if len(rows) != 1 || rows[0][0] != "pinned" || rows[0][1] != "AAAA/t1/m1" {
		t.Fatalf("Rows = %v", rows)
	}

	unpinned := PinResult{
		Action:    "unpinned",
		MessageID: "AAAA/t1/m1",
		Name:      "spaces/AAAA/messagePins/t1.m1",
	}
	uRows := unpinned.Rows()
	if len(uRows) != 1 || uRows[0][0] != "unpinned" || uRows[0][1] != "AAAA/t1/m1" {
		t.Fatalf("unpinned Rows = %v", uRows)
	}
}

func TestTableViewRowsSanitizeTerminalControls(t *testing.T) {
	tm := time.Date(2026, 7, 25, 9, 12, 0, 0, time.UTC)

	assertCleanRows := func(t *testing.T, name string, rows [][]string) {
		t.Helper()
		for ri, row := range rows {
			for ci, cell := range row {
				if strings.ContainsAny(cell, "\x1b\x07\x08\r\n\t\x00") {
					t.Errorf("%s rows[%d][%d] contains control/tab/newline chars: %q", name, ri, ci, cell)
				}
				if strings.Contains(cell, "52;c;") {
					t.Errorf("%s rows[%d][%d] leaked OSC payload: %q", name, ri, ci, cell)
				}
			}
		}
	}

	res := Result{
		Spaces: []SpaceGroup{{
			Space: SpaceInfo{Name: "Alpha\x1b[31m\tBad\nName"},
			Threads: []ThreadGroup{{
				Thread: ThreadInfo{ID: "spaces/A/threads/t1\x1b]52;c;YWJj\x07"},
				Messages: []MessageInfo{{
					CreateTime: tm,
					Sender:     Sender{Name: "Bob\t\x1b[31mEvil\x1b[0m"},
					Text:       "hello \x1b]52;c;YWJj\x07 \x1b[31mred\x1b[0m\rspoof",
				}},
			}},
		}},
	}
	resRows := res.Rows()
	assertCleanRows(t, "Result", resRows)
	if resRows[0][1] != "Alpha Bad Name" {
		t.Errorf("Result space cell = %q, want %q", resRows[0][1], "Alpha Bad Name")
	}
	if resRows[0][3] != "Bob Evil" {
		t.Errorf("Result sender cell = %q, want %q", resRows[0][3], "Bob Evil")
	}
	if resRows[0][4] != "hello redspoof" {
		t.Errorf("Result text cell = %q, want %q", resRows[0][4], "hello redspoof")
	}

	sl := SpaceList{
		Spaces: []SpaceInfo{{
			ID:        "spaces/A\x1b[31m",
			Name:      "Eng\t\x1b]52;c;YWJj\x07Team",
			Type:      "SPACE\x07",
			Threading: "THREADED\n",
			Link:      "https://chat.google.com/u/0/app/chat/A\x1b\\\x1b]52;c;YWJj\x07\t",
		}},
	}
	slRows := sl.Rows()
	assertCleanRows(t, "SpaceList", slRows)
	if slRows[0][5] != "https://chat.google.com/u/0/app/chat/A" {
		t.Errorf("SpaceList link cell = %q, want clean URL", slRows[0][5])
	}

	sm := SingleMessage{
		Message: MessageInfo{
			ID:         "A/t1/m1\x1b[31m",
			CreateTime: tm,
			Sender:     Sender{Name: "Alice\t\x1b[31m"},
			Text:       "body\x1b]52;c;YWJj\x07",
			Attachments: []AttachmentInfo{
				{ContentName: "report\t\x1b[31m.pdf"},
				{Name: "spaces/A/messages/m/attachments/att\x07"},
			},
		},
	}
	smRows := sm.Rows()
	assertCleanRows(t, "SingleMessage", smRows)
	if smRows[0][4] != "report .pdf, att" {
		t.Errorf("SingleMessage attachments cell = %q, want %q", smRows[0][4], "report .pdf, att")
	}

	dr := DeleteResult{ID: "A/t1/m1\x1b[31m\t", Deleted: true}
	assertCleanRows(t, "DeleteResult", dr.Rows())

	rr := ReactionResult{Action: "added\x07", Emoji: "👍\x1b[31m", MessageID: "A/t1/m1\n"}
	assertCleanRows(t, "ReactionResult", rr.Rows())

	pr := PinResult{Action: "pinned\x07", MessageID: "A/t1/m1\x1b[31m"}
	assertCleanRows(t, "PinResult", pr.Rows())
}
