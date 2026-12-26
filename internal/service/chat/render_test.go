package chat

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func at(t *testing.T, hhmm string) time.Time {
	t.Helper()
	ts, err := time.ParseInLocation("2006-01-02 15:04", "2026-07-25 "+hhmm, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func threadedResult(t *testing.T) Result {
	t.Helper()
	return Result{
		Spaces: []SpaceGroup{{
			Space: SpaceInfo{
				ID: "spaces/A", Name: "Alpha", Type: "SPACE",
				Threading: "THREADED_MESSAGES", UnreadCount: 1,
				Link: "https://chat.google.com/u/0/app/chat/A",
			},
			Threads: []ThreadGroup{
				{
					Thread: ThreadInfo{
						ID: "spaces/A/threads/t1", MessageCount: 2,
						LastActivity: at(t, "09:20"),
						Link:         "https://chat.google.com/room/A/t1/t1",
					},
					Messages: []MessageInfo{
						{ID: "spaces/A/messages/t1.t1", IsThreadHead: true, CreateTime: at(t, "09:12"),
							Sender: Sender{Name: "Linh"}, Text: "hello"},
						{ID: "spaces/A/messages/t1.t2", CreateTime: at(t, "09:20"),
							Sender: Sender{Name: "Ben", IsMe: true}, Text: "ok"},
					},
				},
				{
					Thread: ThreadInfo{
						ID: "spaces/A/threads/t2", Partial: true, MessageCount: 1,
						LastActivity: at(t, "15:40"),
						Link:         "https://chat.google.com/room/A/t2/t2",
					},
					Messages: []MessageInfo{
						{ID: "spaces/A/messages/t2.zz", CreateTime: at(t, "15:40"),
							Sender: Sender{Name: "Huy"}, Text: "down", Unread: true},
					},
				},
			},
		}},
	}
}

func TestTextRendersThreadedTree(t *testing.T) {
	var buf bytes.Buffer
	if err := threadedResult(t).Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"◆ Alpha                                                 2 threads · 1 unread\n" +
		"│\n" +
		"├─▸ Linh · \"hello\"                                                    2 msgs\n" +
		"│  │\n" +
		"│  ├ 09:12  Linh\n" +
		"│  │        hello\n" +
		"│  └ 09:20  Ben\n" +
		"│           ok\n" +
		"│\n" +
		"└─▸ Huy · \"down\"                                             1 msg · partial\n" +
		"   │\n" +
		"   └ 15:40  Huy                                                     ● unread\n" +
		"            down\n"
	if buf.String() != want {
		t.Fatalf("text output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
}

func TestTextHasNoEscapesWhenColorIsOff(t *testing.T) {
	var buf bytes.Buffer
	if err := threadedResult(t).Text(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(buf.String(), '\x1b') {
		t.Fatalf("colour must be off by default:\n%q", buf.String())
	}
}

func TestTextColorAndHyperlinksAreOptIn(t *testing.T) {
	r := threadedResult(t)
	r.Opts = RenderOpts{Color: true, Hyperlinks: true}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "\x1b[1;36m") {
		t.Error("space name should be bold+colour")
	}
	if !strings.Contains(out, "\x1b]8;;https://chat.google.com/u/0/app/chat/A\x1b\\") {
		t.Error("space name should be an OSC 8 hyperlink")
	}
	// The bare URL must not take up a line unless --links asked for it.
	if strings.Contains(out, "\n  https://") {
		t.Error("URLs should not be printed on their own line without --links")
	}
}

func TestTextShowLinksPrintsURLs(t *testing.T) {
	r := threadedResult(t)
	r.Opts = RenderOpts{ShowLinks: true}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"https://chat.google.com/u/0/app/chat/A",
		"https://chat.google.com/room/A/t1/t1",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("--links output missing %q:\n%s", want, buf.String())
		}
	}
}

func TestTextFlattensUnthreadedSpaces(t *testing.T) {
	r := Result{Spaces: []SpaceGroup{{
		Space: SpaceInfo{
			ID: "spaces/DM", Name: "Linh Tran", Type: "DIRECT_MESSAGE",
			Threading: "UNTHREADED_MESSAGES", UnreadCount: 1,
		},
		Threads: []ThreadGroup{
			{
				Thread:   ThreadInfo{ID: "spaces/DM/threads/t1", MessageCount: 1, LastActivity: at(t, "09:12")},
				Messages: []MessageInfo{{CreateTime: at(t, "09:12"), Sender: Sender{Name: "Linh Tran"}, Text: "hi there", Unread: true}},
			},
			{
				Thread:   ThreadInfo{ID: "spaces/DM/threads/t2", MessageCount: 1, LastActivity: at(t, "09:20")},
				Messages: []MessageInfo{{CreateTime: at(t, "09:20"), Sender: Sender{Name: "Ben", IsMe: true}, Text: "ok"}},
			},
		},
	}}}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"◆ Linh Tran                                                2 msgs · 1 unread\n" +
		"│\n" +
		"├ 09:12  Linh Tran                                                  ● unread\n" +
		"│        hi there\n" +
		"└ 09:20  Ben\n" +
		"         ok\n"
	if buf.String() != want {
		t.Fatalf("DM output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
	if strings.Contains(buf.String(), "▸") {
		t.Error("an unthreaded space must not show a thread level")
	}
}

func TestTextGroupFlatIsOneLinePerMessage(t *testing.T) {
	r := threadedResult(t)
	r.Opts = RenderOpts{Group: "flat"}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"  2026-07-25 09:12  Alpha/t1  Linh: hello\n" +
		"  2026-07-25 09:20  Alpha/t1  Ben: ok\n" +
		"● 2026-07-25 15:40  Alpha/t2  Huy: down\n"
	if buf.String() != want {
		t.Fatalf("flat output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
}

func TestTextGroupThreadDropsTheSpaceHeader(t *testing.T) {
	r := threadedResult(t)
	r.Opts = RenderOpts{Group: "thread"}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "◆") {
		t.Fatalf("--group thread must not print space headers:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "├─▸ ") {
		t.Fatalf("--group thread must still print threads:\n%s", buf.String())
	}
}

func TestTextWrapsLongMessages(t *testing.T) {
	r := threadedResult(t)
	r.Spaces[0].Threads[0].Messages[0].Text = strings.Repeat("word ", 30)
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(buf.String(), "\n") {
		if len([]rune(line)) > lineWidth {
			t.Fatalf("line exceeds %d columns: %q", lineWidth, line)
		}
	}
}

func TestSpaceListText(t *testing.T) {
	sl := SpaceList{Spaces: []SpaceInfo{
		{ID: "spaces/A", Name: "Alpha", Type: "SPACE", UnreadCount: 3},
		{ID: "spaces/DM", Name: "Linh Tran", Type: "DIRECT_MESSAGE"},
	}}
	var buf bytes.Buffer
	if err := sl.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"◆ Alpha                                                     space · 3 unread\n" +
		"◆ Linh Tran                                                               dm\n"
	if buf.String() != want {
		t.Fatalf("spaces output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
}

func TestEmptyResultRendersNothing(t *testing.T) {
	var buf bytes.Buffer
	if err := (Result{}).Text(&buf); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("empty result should print nothing, got %q", buf.String())
	}
}

// TestTextThreadedSpaceWithNoThreadsHasNoDanglingConnector covers a threaded
// space whose Threads list is empty: the header must not leave a "│"
// connector pointing at nothing.
func TestTextThreadedSpaceWithNoThreadsHasNoDanglingConnector(t *testing.T) {
	r := Result{Spaces: []SpaceGroup{{
		Space: SpaceInfo{
			ID: "spaces/A", Name: "Alpha", Type: "SPACE",
			Threading: "THREADED_MESSAGES",
			Link:      "https://chat.google.com/u/0/app/chat/A",
		},
		Threads: nil,
	}}}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "◆ Alpha                                                            0 threads\n"
	if buf.String() != want {
		t.Fatalf("empty-threads output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
	if strings.Contains(buf.String(), "│") {
		t.Fatalf("a space with no threads must not print a dangling connector:\n%q", buf.String())
	}
}

// TestTextThreadWithNoMessagesHasNoDanglingConnector covers a thread whose
// Messages list is empty: the thread line must not leave a "│" connector
// pointing at nothing beneath it.
func TestTextThreadWithNoMessagesHasNoDanglingConnector(t *testing.T) {
	r := Result{Spaces: []SpaceGroup{{
		Space: SpaceInfo{
			ID: "spaces/A", Name: "Alpha", Type: "SPACE",
			Threading: "THREADED_MESSAGES",
			Link:      "https://chat.google.com/u/0/app/chat/A",
		},
		Threads: []ThreadGroup{
			{
				Thread: ThreadInfo{
					ID:   "spaces/A/threads/t1",
					Link: "https://chat.google.com/room/A/t1/t1",
				},
				Messages: nil,
			},
		},
	}}}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"◆ Alpha                                                             1 thread\n" +
		"│\n" +
		"└─▸ t1                                                                0 msgs\n"
	if buf.String() != want {
		t.Fatalf("empty-messages output mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
	if strings.Contains(buf.String(), "   │") {
		t.Fatalf("a thread with no messages must not print a dangling connector:\n%q", buf.String())
	}
}

func TestThreadLabelPrefersTheTitle(t *testing.T) {
	// The only message in hand is a mid-thread reply. Labelling with it would
	// credit Huy with starting a thread Linh started.
	tg := ThreadGroup{
		Thread: ThreadInfo{
			ID:    "spaces/A/threads/t2",
			Title: "Friday deploy plan", HeadSender: "Linh Tran", headKnown: true, Partial: true,
		},
		Messages: []MessageInfo{
			{ID: "spaces/A/messages/t2.zz", CreateTime: at(t, "15:40"),
				Sender: Sender{Name: "Huy"}, Text: "down"},
		},
	}
	want := `Linh Tran · "Friday deploy plan"`
	if got := threadLabel(tg); got != want {
		t.Fatalf("threadLabel = %q, want %q", got, want)
	}
}

func TestThreadLabelWithoutATitleIsUnchanged(t *testing.T) {
	tg := ThreadGroup{
		Thread: ThreadInfo{ID: "spaces/A/threads/t2"},
		Messages: []MessageInfo{
			{ID: "spaces/A/messages/t2.zz", CreateTime: at(t, "15:40"),
				Sender: Sender{Name: "Huy"}, Text: "down"},
		},
	}
	want := `Huy · "down"`
	if got := threadLabel(tg); got != want {
		t.Fatalf("threadLabel = %q, want %q", got, want)
	}
}

func TestThreadLabelWithNoSenderIsJustTheQuote(t *testing.T) {
	tg := ThreadGroup{Thread: ThreadInfo{
		ID: "spaces/A/threads/t2", Title: "Friday deploy plan", headKnown: true,
	}}
	want := `"Friday deploy plan"`
	if got := threadLabel(tg); got != want {
		t.Fatalf("threadLabel = %q, want %q", got, want)
	}
}

func TestThreadLabelTruncatesALongTitle(t *testing.T) {
	// The title is stored verbatim; truncation is the renderer's business.
	long := strings.Repeat("a", excerptWidth+10)
	tg := ThreadGroup{Thread: ThreadInfo{
		ID: "spaces/A/threads/t2", Title: long, HeadSender: "Linh Tran", headKnown: true,
	}}
	want := `Linh Tran · "` + strings.Repeat("a", excerptWidth) + `…"`
	if got := threadLabel(tg); got != want {
		t.Fatalf("threadLabel = %q, want %q", got, want)
	}
}

func TestThreadLabelCollapsesAMultiLineTitle(t *testing.T) {
	tg := ThreadGroup{Thread: ThreadInfo{
		ID: "spaces/A/threads/t2", Title: "Friday\n  deploy\tplan", HeadSender: "Linh Tran",
		headKnown: true,
	}}
	want := `Linh Tran · "Friday deploy plan"`
	if got := threadLabel(tg); got != want {
		t.Fatalf("threadLabel = %q, want %q", got, want)
	}
}

func TestTextTreeShowsTheThreadTitle(t *testing.T) {
	r := threadedResult(t)
	r.Spaces[0].Threads[1].Thread.Title = "Friday deploy plan"
	r.Spaces[0].Threads[1].Thread.HeadSender = "Linh Tran"
	r.Spaces[0].Threads[1].Thread.headKnown = true

	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `Linh Tran · "Friday deploy plan"`) {
		t.Fatalf("the thread header does not carry the title:\n%s", buf.String())
	}
}

func TestRenderMessagesWithAttachments(t *testing.T) {
	var buf bytes.Buffer
	msgs := []MessageInfo{
		{
			CreateTime: at(t, "10:30"),
			Sender:     Sender{Name: "Nguyen Van A"},
			Text:       "Check out proposal.",
			Attachments: []AttachmentInfo{
				{ContentName: "proposal.pdf", ContentType: "application/pdf"},
				{ContentName: "arch.png", ContentType: "image/png", DownloadURI: "https://chat.google.com/download/arch.png"},
			},
		},
	}

	renderMessages(&buf, msgs, "", RenderOpts{})
	want := "" +
		"└ 10:30  Nguyen Van A\n" +
		"         Check out proposal.\n" +
		"         📎 proposal.pdf (application/pdf)\n" +
		"         📎 arch.png (image/png)\n"
	if buf.String() != want {
		t.Fatalf("renderMessages mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}

	// Test with ShowLinks = true
	buf.Reset()
	renderMessages(&buf, msgs, "", RenderOpts{ShowLinks: true})
	if !strings.Contains(buf.String(), "https://chat.google.com/download/arch.png") {
		t.Fatalf("ShowLinks did not print attachment download URI:\n%s", buf.String())
	}
}

func TestSingleMessageText(t *testing.T) {
	sm := SingleMessage{
		Message: MessageInfo{
			CreateTime: at(t, "14:15"),
			Sender:     Sender{Name: "Linh Tran"},
			Text:       "Single message text output",
			Attachments: []AttachmentInfo{
				{ContentName: "doc.docx", ContentType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
			},
		},
	}

	var buf bytes.Buffer
	if err := sm.Text(&buf); err != nil {
		t.Fatal(err)
	}
	want := "" +
		"└ 14:15  Linh Tran\n" +
		"         Single message text output\n" +
		"         📎 doc.docx (application/vnd.openxmlformats-officedocument.wordprocessingml.document)\n"
	if buf.String() != want {
		t.Fatalf("SingleMessage.Text mismatch\n--- got ---\n%s\n--- want ---\n%s", buf.String(), want)
	}
}

func TestPinResultText(t *testing.T) {
	pinned := PinResult{
		Action:    "pinned",
		MessageID: "AAAA/t1/m1",
		Name:      "spaces/AAAA/messagePins/t1.m1",
	}
	var buf bytes.Buffer
	if err := pinned.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "Pinned message AAAA/t1/m1\n"; got != want {
		t.Fatalf("pinned Text = %q, want %q", got, want)
	}

	unpinned := PinResult{
		Action:    "unpinned",
		MessageID: "AAAA/t1/m1",
		Name:      "spaces/AAAA/messagePins/t1.m1",
	}
	buf.Reset()
	if err := unpinned.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "Unpinned message AAAA/t1/m1\n"; got != want {
		t.Fatalf("unpinned Text = %q, want %q", got, want)
	}
}

func TestSpaceListTextShowLinks(t *testing.T) {
	sl := SpaceList{
		Spaces: []SpaceInfo{
			{ID: "spaces/A", Name: "Alpha", Type: "SPACE", Link: "https://chat.google.com/u/0/app/chat/A"},
			{ID: "spaces/DM", Name: "Linh Tran", Type: "DIRECT_MESSAGE", Link: "https://chat.google.com/u/0/app/chat/DM"},
		},
		Opts: RenderOpts{ShowLinks: true},
	}
	var buf bytes.Buffer
	if err := sl.Text(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  https://chat.google.com/u/0/app/chat/A\n",
		"  https://chat.google.com/u/0/app/chat/DM\n",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("SpaceList --links missing %q:\n%s", want, buf.String())
		}
	}
}

func TestTextGroupFlatShowLinks(t *testing.T) {
	r := threadedResult(t)
	r.Spaces[0].Threads[0].Messages[0].Link = "https://chat.google.com/room/A/t1/t1"
	r.Opts = RenderOpts{Group: "flat", ShowLinks: true}

	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "https://chat.google.com/room/A/t1/t1") {
		t.Fatalf("flat --links output missing message URL:\n%s", buf.String())
	}
}

func TestNewRenderOptsDisablesHyperlinksWhenShowLinksSet(t *testing.T) {
	withLinks := newRenderOpts(true, "", true)
	if withLinks.Hyperlinks {
		t.Errorf("Hyperlinks = true when ShowLinks is set, want false")
	}
	if !withLinks.ShowLinks || !withLinks.Color {
		t.Errorf("unexpected opts: %+v", withLinks)
	}

	withoutLinks := newRenderOpts(true, "", false)
	if !withoutLinks.Hyperlinks || withoutLinks.ShowLinks || !withoutLinks.Color {
		t.Errorf("unexpected opts without --links: %+v", withoutLinks)
	}
}

func TestRenderSanitizesTerminalEscapeSequences(t *testing.T) {
	r := Result{
		Spaces: []SpaceGroup{{
			Space: SpaceInfo{
				ID:        "spaces/A",
				Name:      "Alpha\x1b[31mEvil\x1b[0m",
				Type:      "SPACE",
				Threading: "THREADED_MESSAGES",
				Link:      "https://chat.google.com/u/0/app/chat/A\x1b\\\x1b]52;c;YWJj\x07",
			},
			Threads: []ThreadGroup{{
				Thread: ThreadInfo{
					ID:         "spaces/A/threads/t1",
					Title:      "Title \x1b]52;c;cHdu\x07 safe",
					HeadSender: "Alice\x1b[2J",
					headKnown:  true,
					Link:       "https://chat.google.com/room/A/t1/t1",
				},
				Messages: []MessageInfo{{
					ID:         "A/t1/m1",
					CreateTime: at(t, "09:12"),
					Sender:     Sender{Name: "Bob\x1b[31mSpoof\x1b[0m"},
					Text:       "hello \x1b[31mred\x1b[0m \x1b]52;c;YWJj\x07 world\rspoof",
					Attachments: []AttachmentInfo{{
						ContentName: "doc\x1b[31m.pdf",
						ContentType: "application/pdf\x07",
						DownloadURI: "https://chat.google.com/dl\x1b[31m",
					}},
					Link: "https://chat.google.com/room/A/t1/m1",
				}},
			}},
		}},
		Opts: RenderOpts{ShowLinks: true},
	}

	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.ContainsAny(out, "\x1b\x07\r") {
		t.Fatalf("rendered text contains raw terminal control characters:\n%q", out)
	}
	if strings.Contains(out, "52;c;") {
		t.Fatalf("rendered text leaked OSC 52 payload:\n%q", out)
	}
	for _, want := range []string{"AlphaEvil", "Alice", "Title safe", "BobSpoof", "hello red worldspoof", "doc.pdf"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected sanitized content %q in output:\n%s", want, out)
		}
	}

	// Verify hyper() strips escape sequences from remote SpaceUri so it cannot
	// break out of OSC 8 or inject OSC 52.
	opts := RenderOpts{Hyperlinks: true}
	h := opts.hyper("https://chat.google.com/a\x1b\\\x1b]52;c;YWJj\x07", "label")
	wantHyper := "\x1b]8;;https://chat.google.com/a\x1b\\label\x1b]8;;\x1b\\"
	if h != wantHyper {
		t.Fatalf("hyper() = %q, want %q", h, wantHyper)
	}

	// Verify empty-messages threadLabel and unknown spaceTypeLabel also sanitize.
	if got := threadLabel(ThreadGroup{Thread: ThreadInfo{ID: "spaces/A/threads/t1\x1b[31m"}}); got != "t1" {
		t.Errorf("threadLabel(empty msgs) = %q, want %q", got, "t1")
	}
	if got := spaceTypeLabel("CUSTOM\x1b]52;c;YWJj\x07_TYPE"); got != "custom_type" {
		t.Errorf("spaceTypeLabel(unknown) = %q, want %q", got, "custom_type")
	}
}

func TestSanitizeTerminalStripsBidiControls(t *testing.T) {
	raw := "invoice\u202egnp.exe\u202c\u2066iso\u2069\u200e\u200f\u061c"
	if got := sanitizeInline(raw); got != "invoicegnp.exeiso" {
		t.Fatalf("sanitizeInline() = %q, want %q", got, "invoicegnp.exeiso")
	}
	if got := sanitizeBody(raw); got != "invoicegnp.exeiso" {
		t.Fatalf("sanitizeBody() = %q, want %q", got, "invoicegnp.exeiso")
	}
	if got := sanitizeURL("https://chat.google.com/\u202eroom/A"); got != "https://chat.google.com/room/A" {
		t.Fatalf("sanitizeURL() = %q, want %q", got, "https://chat.google.com/room/A")
	}
}

func TestWithSenderDropsWhitespaceAndControlOnlyHalves(t *testing.T) {
	cases := []struct {
		sender, text, want string
	}{
		{"Alice", "\n\t", "Alice"},
		{"Alice", "   ", "Alice"},
		{"Alice", "\x1b[31m \n\x1b[0m", "Alice"},
		{"   \t", "hello", `"hello"`},
		{"\x1b[31m  \x1b[0m", "hello", `"hello"`},
		{"   ", "\n\t", ""},
		{"", "\n", ""},
	}
	for _, c := range cases {
		if got := withSender(c.sender, c.text); got != c.want {
			t.Errorf("withSender(%q, %q) = %q, want %q", c.sender, c.text, got, c.want)
		}
	}
	if got := orShortID(withSender("   ", "\n\t"), "spaces/A/threads/t1"); got != "t1" {
		t.Errorf("orShortID(whitespace-only) = %q, want %q", got, "t1")
	}
}

func TestRenderAttachmentWhitespaceNameFallsBackToShortID(t *testing.T) {
	r := Result{
		Spaces: []SpaceGroup{{
			Space: SpaceInfo{ID: "spaces/A", Name: "Alpha", Type: "SPACE", Threading: "THREADED_MESSAGES"},
			Threads: []ThreadGroup{{
				Thread: ThreadInfo{ID: "spaces/A/threads/t1", headKnown: true},
				Messages: []MessageInfo{{
					ID:         "A/t1/m1",
					CreateTime: at(t, "09:12"),
					Sender:     Sender{Name: "Alice"},
					Attachments: []AttachmentInfo{{
						Name:        "spaces/A/messages/t1.m1/attachments/att99",
						ContentName: "\x1b[31m \n\x1b[0m",
					}},
				}},
			}},
		}},
	}
	var buf bytes.Buffer
	if err := r.Text(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "📎 att99\n") {
		t.Fatalf("expected attachment fallback to short ID att99, got:\n%s", buf.String())
	}
}
