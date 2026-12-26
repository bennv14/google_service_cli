package chat

import "testing"

func TestSplitMessageName(t *testing.T) {
	cases := []struct {
		in            string
		sid, tid, mid string
		ok            bool
	}{
		{"spaces/AAQAlS_sfCg/messages/qeQhBvDA5Os.yr7GQKDADuw", "AAQAlS_sfCg", "qeQhBvDA5Os", "yr7GQKDADuw", true},
		{"spaces/AAQAlS_sfCg/messages/qeQhBvDA5Os.qeQhBvDA5Os", "AAQAlS_sfCg", "qeQhBvDA5Os", "qeQhBvDA5Os", true},
		{"spaces/AAQA/messages/no-dot", "", "", "", false},
		{"spaces/AAQA/threads/qeQh", "", "", "", false},
		{"", "", "", "", false},
	}
	for _, c := range cases {
		sid, tid, mid, ok := splitMessageName(c.in)
		if sid != c.sid || tid != c.tid || mid != c.mid || ok != c.ok {
			t.Errorf("splitMessageName(%q) = (%q,%q,%q,%v), want (%q,%q,%q,%v)",
				c.in, sid, tid, mid, ok, c.sid, c.tid, c.mid, c.ok)
		}
	}
}

func TestSplitSpaceAndThreadName(t *testing.T) {
	if sid, ok := splitSpaceName("spaces/AAQAbc123XyZ"); sid != "AAQAbc123XyZ" || !ok {
		t.Errorf("splitSpaceName = (%q,%v)", sid, ok)
	}
	if _, ok := splitSpaceName("users/123"); ok {
		t.Error("splitSpaceName accepted a non-space name")
	}
	sid, tid, ok := splitThreadName("spaces/AAQAbc123XyZ/threads/kR3nP")
	if sid != "AAQAbc123XyZ" || tid != "kR3nP" || !ok {
		t.Errorf("splitThreadName = (%q,%q,%v)", sid, tid, ok)
	}
	if _, _, ok := splitThreadName("spaces/AAQAbc123XyZ"); ok {
		t.Error("splitThreadName accepted a space name")
	}
}

func TestIsThreadHead(t *testing.T) {
	cases := []struct {
		in        string
		wantHead  bool
		wantKnown bool
	}{
		{"spaces/S/messages/kR3nP.kR3nP", true, true},
		{"spaces/S/messages/kR3nP.zzzz", false, true},
		{"spaces/S/messages/nodot", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		head, known := isThreadHead(c.in)
		if head != c.wantHead || known != c.wantKnown {
			t.Errorf("isThreadHead(%q) = (%v,%v), want (%v,%v)", c.in, head, known, c.wantHead, c.wantKnown)
		}
	}
}

func TestMessageAndThreadLink(t *testing.T) {
	const msg = "spaces/AAQAlS_sfCg/messages/qeQhBvDA5Os.yr7GQKDADuw"
	if got, want := messageLink(msg), "https://chat.google.com/room/AAQAlS_sfCg/qeQhBvDA5Os/yr7GQKDADuw"; got != want {
		t.Errorf("messageLink = %q, want %q", got, want)
	}
	if got := messageLink("spaces/S/messages/nodot"); got != "" {
		t.Errorf("messageLink on unparseable name = %q, want empty", got)
	}
	if got, want := threadLink("spaces/AAQAlS_sfCg/threads/qeQhBvDA5Os"), "https://chat.google.com/room/AAQAlS_sfCg/qeQhBvDA5Os/qeQhBvDA5Os"; got != want {
		t.Errorf("threadLink = %q, want %q", got, want)
	}
	if got := threadLink("nonsense"); got != "" {
		t.Errorf("threadLink on unparseable name = %q, want empty", got)
	}
}

func TestSpaceLink(t *testing.T) {
	cases := []struct {
		name, uri, idx, want string
	}{
		{"spaces/AAQAU1dQC8k", "", "", "https://chat.google.com/u/0/app/chat/AAQAU1dQC8k"},
		{"spaces/AAQAU1dQC8k", "", "1", "https://chat.google.com/u/1/app/chat/AAQAU1dQC8k"},
		// A recognisable spaceUri from the API wins over anything we build.
		{"spaces/AAQAU1dQC8k", "https://chat.google.com/room/AAQAU1dQC8k", "1", "https://chat.google.com/room/AAQAU1dQC8k"},
		// An unrecognisable spaceUri is ignored.
		{"spaces/AAQAU1dQC8k", "https://evil.example/x", "0", "https://chat.google.com/u/0/app/chat/AAQAU1dQC8k"},
		{"garbage", "", "0", ""},
	}
	for _, c := range cases {
		if got := spaceLink(c.name, c.uri, c.idx); got != c.want {
			t.Errorf("spaceLink(%q,%q,%q) = %q, want %q", c.name, c.uri, c.idx, got, c.want)
		}
	}
}

func TestShortID(t *testing.T) {
	if got := shortID("spaces/AAQA/threads/kR3nP"); got != "kR3nP" {
		t.Errorf("shortID = %q", got)
	}
	if got := shortID("kR3nP"); got != "kR3nP" {
		t.Errorf("shortID = %q", got)
	}
	if got := shortID(""); got != "" {
		t.Errorf("shortID = %q", got)
	}
}

func TestFormatMessageID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
			want: "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
		},
		{
			in:   "spaces/A/messages/t1.t1",
			want: "A/t1/t1",
		},
		{
			in:   "invalid-name",
			want: "invalid-name",
		},
		{
			in:   "",
			want: "",
		},
	}
	for _, c := range cases {
		if got := formatMessageID(c.in); got != c.want {
			t.Errorf("formatMessageID(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestQualifyMessage(t *testing.T) {
	cases := []struct {
		name      string
		ref       string
		space     string
		want      string
		wantError bool
	}{
		{
			name: "3-segment ID",
			ref:  "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name: "chat.google.com web room URL",
			ref:  "https://chat.google.com/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name: "chat.google.com web u/0 URL",
			ref:  "https://chat.google.com/u/0/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name: "chat.google.com web dm URL",
			ref:  "https://chat.google.com/dm/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name: "chat.google.com web u/1 dm URL",
			ref:  "https://chat.google.com/u/1/dm/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name:      "URL with percent-encoded slash in space segment rejected",
			ref:       "https://chat.google.com/room/A%2FB/t1/m1",
			wantError: true,
		},
		{
			name:      "URL with percent-encoded slash in thread segment rejected",
			ref:       "https://chat.google.com/room/A/t1%2Ft2/m1",
			wantError: true,
		},
		{
			name:      "URL with percent-encoded traversal in message segment rejected",
			ref:       "https://chat.google.com/room/A/t1/m1%2F..",
			wantError: true,
		},
		{
			name:      "URL with extra trailing segment rejected",
			ref:       "https://chat.google.com/room/A/t1/m1/extra",
			wantError: true,
		},
		{
			name:      "URL with non-Chat host rejected",
			ref:       "https://evil.example/room/A/t1/m1",
			wantError: true,
		},
		{
			name:      "URL with http scheme rejected",
			ref:       "http://chat.google.com/room/A/t1/m1",
			wantError: true,
		},
		{
			name:      "URL with arbitrary prefix rejected",
			ref:       "https://chat.google.com/foo/room/A/t1/m1",
			wantError: true,
		},
		{
			name:      "URL with non-numeric account index rejected",
			ref:       "https://chat.google.com/u/abc/room/A/t1/m1",
			wantError: true,
		},
		{
			name:      "URL with empty path segment rejected",
			ref:       "https://chat.google.com/room//t1/m1",
			wantError: true,
		},
		{
			name: "canonical resource name",
			ref:  "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
			want: "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name:  "short dotted ID with space flag",
			ref:   "t-uT1uhCWAg.emH4eHFJkeY",
			space: "AAAA9GOspFY",
			want:  "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name:  "short slashed ID with spaces/ prefix in space flag",
			ref:   "t-uT1uhCWAg/emH4eHFJkeY",
			space: "spaces/AAAA9GOspFY",
			want:  "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name:  "3-segment ID with matching bare space flag",
			ref:   "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			space: "AAAA9GOspFY",
			want:  "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
		},
		{
			name:      "3-segment ID with conflicting space flag",
			ref:       "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			space:     "BBBB1234xyz",
			wantError: true,
		},
		{
			name:      "canonical name with conflicting space flag",
			ref:       "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY",
			space:     "spaces/BBBB1234xyz",
			wantError: true,
		},
		{
			name:      "URL with conflicting space flag",
			ref:       "https://chat.google.com/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY",
			space:     "BBBB1234xyz",
			wantError: true,
		},
		{
			name:      "short ref mixing slash and dot rejected",
			ref:       "t1/m1.extra",
			space:     "AAAA9GOspFY",
			wantError: true,
		},
		{
			name:      "3-segment ID with extra dot in mid rejected",
			ref:       "AAAA9GOspFY/t1/m1.extra",
			wantError: true,
		},
		{
			name:      "URL with extra dot in mid rejected",
			ref:       "https://chat.google.com/room/AAAA9GOspFY/t1/m1.extra",
			wantError: true,
		},
		{
			name:      "canonical name with extra dot in mid rejected",
			ref:       "spaces/AAAA9GOspFY/messages/t1.m1.extra",
			wantError: true,
		},
		{
			name:      "path traversal segment in 3-segment ID rejected",
			ref:       "../t1/m1",
			wantError: true,
		},
		{
			name:      "query delimiter in 3-segment ID rejected",
			ref:       "AAAA9GOspFY/t1?x=1/m1",
			wantError: true,
		},
		{
			name:      "invalid space flag with short ID rejected",
			ref:       "t1.m1",
			space:     "../evil",
			wantError: true,
		},
		{
			name:      "short ID without space flag",
			ref:       "t-uT1uhCWAg.emH4eHFJkeY",
			wantError: true,
		},
		{
			name:      "empty ref",
			ref:       "",
			wantError: true,
		},
		{
			name:      "invalid garbage ref",
			ref:       "not/a/valid/message/reference/path",
			wantError: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := qualifyMessage(c.ref, c.space)
			if c.wantError {
				if err == nil {
					t.Fatalf("qualifyMessage(%q, %q) succeeded, want error", c.ref, c.space)
				}
				return
			}
			if err != nil {
				t.Fatalf("qualifyMessage(%q, %q) error: %v", c.ref, c.space, err)
			}
			if got != c.want {
				t.Errorf("qualifyMessage(%q, %q) = %q, want %q", c.ref, c.space, got, c.want)
			}
		})
	}
}

func TestQualifySpaceID(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		want      string
		wantError bool
	}{
		{name: "full resource name", in: "spaces/AAAA9GOspFY", want: "spaces/AAAA9GOspFY"},
		{name: "bare space ID", in: "AAAA9GOspFY", want: "spaces/AAAA9GOspFY"},
		{name: "trimmed bare ID", in: "  AAQAlS_sfCg  ", want: "spaces/AAQAlS_sfCg"},
		{name: "trimmed full resource name", in: "\tspaces/AAQAlS_sfCg\n", want: "spaces/AAQAlS_sfCg"},
		{name: "empty", in: "", wantError: true},
		{name: "whitespace only", in: "   ", wantError: true},
		{name: "bare spaces prefix", in: "spaces/", wantError: true},
		{name: "display name with space", in: "Backend Team", wantError: true},
		{name: "spaces prefix with internal whitespace", in: "spaces/Backend Team", wantError: true},
		{name: "DM email", in: "linh@example.com", wantError: true},
		{name: "spaces prefix with email", in: "spaces/linh@example.com", wantError: true},
		{name: "https URL", in: "https://chat.google.com/room/AAAA9GOspFY", wantError: true},
		{name: "http URL", in: "http://chat.google.com/room/AAAA9GOspFY", wantError: true},
		{name: "extra slash under spaces", in: "spaces/AAAA/messages/t1.m1", wantError: true},
		{name: "extra slash in bare ID", in: "AAAA/BBBB", wantError: true},
		{name: "query string character", in: "AAAA?foo=1", wantError: true},
		{name: "fragment character", in: "AAAA#top", wantError: true},
		{name: "single dot", in: ".", wantError: true},
		{name: "double dot", in: "..", wantError: true},
		{name: "spaces prefix with single dot", in: "spaces/.", wantError: true},
		{name: "spaces prefix with double dot", in: "spaces/..", wantError: true},
		{name: "percent encoding", in: "AAAA%2F..", wantError: true},
		{name: "null control byte", in: "AAAA\x00", wantError: true},
		{name: "ANSI escape control char", in: "AAAA\x1b[31m", wantError: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := qualifySpaceID(c.in)
			if c.wantError {
				if err == nil {
					t.Fatalf("qualifySpaceID(%q) = %q, want error", c.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("qualifySpaceID(%q) unexpected error: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("qualifySpaceID(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestPinResourceNameHelpers(t *testing.T) {
	t.Run("splitPinName", func(t *testing.T) {
		cases := []struct {
			in       string
			sid, mid string
			ok       bool
		}{
			{"spaces/AAAA/messagePins/t1.m1", "AAAA", "t1.m1", true},
			{"spaces/AAAA/messagePins/client-custom-id", "AAAA", "client-custom-id", true},
			{"spaces/AAAA/messages/t1.m1", "", "", false},
			{"spaces/AAAA/messagePins/", "", "", false},
			{"spaces//messagePins/t1.m1", "", "", false},
			{"spaces/AAAA/messagePins/t1/m1", "", "", false},
			{"", "", "", false},
		}
		for _, c := range cases {
			sid, mid, ok := splitPinName(c.in)
			if sid != c.sid || mid != c.mid || ok != c.ok {
				t.Errorf("splitPinName(%q) = (%q,%q,%v), want (%q,%q,%v)",
					c.in, sid, mid, ok, c.sid, c.mid, c.ok)
			}
		}
	})

	t.Run("pinNameFromMessage", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
			ok   bool
		}{
			{"spaces/AAAA/messages/t1.m1", "spaces/AAAA/messagePins/t1.m1", true},
			{"spaces/AAAA/messages/client-id", "spaces/AAAA/messagePins/client-id", true},
			{"spaces/AAAA/threads/t1", "", false},
			{"spaces/AAAA/messages/", "", false},
			{"spaces//messages/t1.m1", "", false},
			{"AAAA/t1/m1", "", false},
			{"", "", false},
		}
		for _, c := range cases {
			got, ok := pinNameFromMessage(c.in)
			if got != c.want || ok != c.ok {
				t.Errorf("pinNameFromMessage(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
			}
		}
	})

	t.Run("messageNameFromPin", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
			ok   bool
		}{
			{"spaces/AAAA/messagePins/t1.m1", "spaces/AAAA/messages/t1.m1", true},
			{"spaces/AAAA/messagePins/client-id", "spaces/AAAA/messages/client-id", true},
			{"spaces/AAAA/messages/t1.m1", "", false},
			{"spaces/AAAA/messagePins/", "", false},
			{"", "", false},
		}
		for _, c := range cases {
			got, ok := messageNameFromPin(c.in)
			if got != c.want || ok != c.ok {
				t.Errorf("messageNameFromPin(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
			}
		}
	})
}

func TestResolveThreadRef(t *testing.T) {
	cases := []struct {
		name          string
		ref           string
		resolvedSpace string
		wantSpace     string
		wantThread    string
		wantError     bool
	}{
		{
			name:       "room thread URL",
			ref:        "https://chat.google.com/room/A/t1",
			wantSpace:  "spaces/A",
			wantThread: "spaces/A/threads/t1",
		},
		{
			name:       "room message URL extracts thread",
			ref:        "https://chat.google.com/room/A/t1/m1",
			wantSpace:  "spaces/A",
			wantThread: "spaces/A/threads/t1",
		},
		{
			name:       "u/0 room URL",
			ref:        "https://chat.google.com/u/0/room/A/t1",
			wantSpace:  "spaces/A",
			wantThread: "spaces/A/threads/t1",
		},
		{
			name:       "dm thread URL",
			ref:        "https://chat.google.com/dm/A/t1",
			wantSpace:  "spaces/A",
			wantThread: "spaces/A/threads/t1",
		},
		{
			name:       "u/2 dm message URL",
			ref:        "https://chat.google.com/u/2/dm/A/t1/m1",
			wantSpace:  "spaces/A",
			wantThread: "spaces/A/threads/t1",
		},
		{
			name:      "URL with percent-encoded slash in space rejected",
			ref:       "https://chat.google.com/room/A%2FB/t1",
			wantError: true,
		},
		{
			name:      "URL with percent-encoded traversal in thread rejected",
			ref:       "https://chat.google.com/room/A/t1%2F..",
			wantError: true,
		},
		{
			name:      "URL with extra trailing segment rejected",
			ref:       "https://chat.google.com/room/A/t1/m1/extra",
			wantError: true,
		},
		{
			name:      "URL with invalid message segment rejected",
			ref:       "https://chat.google.com/room/A/t1/m1.extra",
			wantError: true,
		},
		{
			name:      "URL with non-Chat host rejected",
			ref:       "https://evil.example/room/A/t1",
			wantError: true,
		},
		{
			name:      "URL with http scheme rejected",
			ref:       "http://chat.google.com/room/A/t1",
			wantError: true,
		},
		{
			name:      "URL with arbitrary prefix rejected",
			ref:       "https://chat.google.com/foo/room/A/t1",
			wantError: true,
		},
		{
			name:      "URL with dotted thread ID rejected",
			ref:       "https://chat.google.com/room/A/t1.bad",
			wantError: true,
		},
		{
			name:      "resource name with dotted thread ID rejected",
			ref:       "spaces/A/threads/t1.bad",
			wantError: true,
		},
		{
			name:          "short dotted thread ID rejected",
			ref:           "t1.bad",
			resolvedSpace: "spaces/A",
			wantError:     true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotSpace, gotThread, err := resolveThreadRef(c.ref, c.resolvedSpace)
			if c.wantError {
				if err == nil {
					t.Fatalf("resolveThreadRef(%q, %q) = (%q, %q), want error", c.ref, c.resolvedSpace, gotSpace, gotThread)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveThreadRef(%q, %q) error: %v", c.ref, c.resolvedSpace, err)
			}
			if gotSpace != c.wantSpace || gotThread != c.wantThread {
				t.Errorf("resolveThreadRef(%q, %q) = (%q, %q), want (%q, %q)", c.ref, c.resolvedSpace, gotSpace, gotThread, c.wantSpace, c.wantThread)
			}
		})
	}
}

func TestSpaceLinkRejectsNonNumericAccountIndex(t *testing.T) {
	cases := []struct {
		idx  string
		want string
	}{
		{"", "https://chat.google.com/u/0/app/chat/AAAA"},
		{"2", "https://chat.google.com/u/2/app/chat/AAAA"},
		{"0/../evil", "https://chat.google.com/u/0/app/chat/AAAA"},
		{"abc", "https://chat.google.com/u/0/app/chat/AAAA"},
		{" 1 ", "https://chat.google.com/u/0/app/chat/AAAA"},
	}
	for _, c := range cases {
		if got := spaceLink("spaces/AAAA", "", c.idx); got != c.want {
			t.Errorf("spaceLink(accountIndex=%q) = %q, want %q", c.idx, got, c.want)
		}
	}
}
