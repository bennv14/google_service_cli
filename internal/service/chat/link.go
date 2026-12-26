// Package chat implements the Google Chat service commands and API client.
//
// Only this file knows how Chat resource names map to browser URLs. Two shapes
// were verified with Chat UI's "Copy link":
//
//	space   https://chat.google.com/u/0/app/chat/AAQAU1dQC8k
//	message https://chat.google.com/room/AAQAlS_sfCg/qeQhBvDA5Os/yr7GQKDADuw
//
// Compare the message URL against the resource names it came from:
//
//	thread.name  = spaces/AAQAlS_sfCg/threads/qeQhBvDA5Os
//	message.name = spaces/AAQAlS_sfCg/messages/qeQhBvDA5Os.yr7GQKDADuw
//
// The final segment of message.name is {threadID}.{messageID} and the dot
// becomes a slash in the URL — which also gives us the thread-head rule: the
// first message of a thread has messageID == threadID.
//
// None of this is an API contract. If Google changes it, this file is the only
// one that has to change, and JSON output still carries raw IDs at all three
// levels so nothing is lost.
package chat

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

const chatBaseURL = "https://chat.google.com"

// splitSpaceName splits "spaces/{sid}".
func splitSpaceName(name string) (sid string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 2 || parts[0] != "spaces" || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

// splitThreadName splits "spaces/{sid}/threads/{tid}".
func splitThreadName(name string) (sid, tid string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "spaces" || parts[2] != "threads" || parts[1] == "" || parts[3] == "" {
		return "", "", false
	}
	return parts[1], parts[3], true
}

// splitMessageName splits "spaces/{sid}/messages/{tid}.{mid}". A message name
// whose last segment has no dot does not match the observed convention and is
// reported as unparseable rather than guessed at.
func splitMessageName(name string) (sid, tid, mid string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "spaces" || parts[2] != "messages" || parts[1] == "" {
		return "", "", "", false
	}
	t, m, found := strings.Cut(parts[3], ".")
	if !found || t == "" || m == "" {
		return "", "", "", false
	}
	return parts[1], t, m, true
}

// isThreadHead reports whether a message is the first message of its thread.
// known reports whether messageName parsed as a message name at all; head is
// meaningful only when known is true. This two-value contract exists so a
// caller cannot conflate "genuinely a reply" with "name didn't parse" — see
// partial-thread detection in query.go.
func isThreadHead(messageName string) (head, known bool) {
	_, tid, mid, ok := splitMessageName(messageName)
	if !ok {
		return false, false
	}
	return tid == mid, true
}

// spaceLink returns a browser URL for a space. A spaceUri handed back by the
// API is trusted when it points at Chat; otherwise the verified /u/{idx}/
// pattern is used. accountIndex is the browser's signed-in-account index and
// defaults to "0" — it cannot be discovered from the API because it is browser
// state, not account state.
func spaceLink(spaceName, spaceURI, accountIndex string) string {
	if strings.HasPrefix(spaceURI, chatBaseURL+"/") {
		return spaceURI
	}
	sid, ok := splitSpaceName(spaceName)
	if !ok {
		return ""
	}
	if !isASCIIAllDigits(accountIndex) {
		accountIndex = "0"
	}
	return chatBaseURL + "/u/" + accountIndex + "/app/chat/" + sid
}

// threadLink returns a URL for a thread. Chat has no thread URL and no "copy
// thread link" action; opening a thread is opening its first message, whose
// messageID equals the threadID.
func threadLink(threadName string) string {
	sid, tid, ok := splitThreadName(threadName)
	if !ok {
		return ""
	}
	return chatBaseURL + "/room/" + sid + "/" + tid + "/" + tid
}

// messageLink returns a URL for a message, or "" if its name does not match the
// observed {tid}.{mid} convention.
func messageLink(messageName string) string {
	sid, tid, mid, ok := splitMessageName(messageName)
	if !ok {
		return ""
	}
	return chatBaseURL + "/room/" + sid + "/" + tid + "/" + mid
}

// shortID returns the last path segment of a resource name, for compact display.
func shortID(resourceName string) string {
	if i := strings.LastIndex(resourceName, "/"); i >= 0 {
		return resourceName[i+1:]
	}
	return resourceName
}

// formatMessageID converts "spaces/{sid}/messages/{tid}.{mid}" into "{sid}/{tid}/{mid}".
// If unparseable, it returns the original string.
func formatMessageID(resourceName string) string {
	sid, tid, mid, ok := splitMessageName(resourceName)
	if !ok {
		return resourceName
	}
	return sid + "/" + tid + "/" + mid
}

// qualifyMessage normalizes various input forms into a canonical resource name
// "spaces/{sid}/messages/{tid}.{mid}".
//
// Supported input forms:
// 1. "AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY" -> "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY"
// 2. "https://chat.google.com/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY" -> "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY"
// 3. "spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY" -> as-is
// 4. "t-uT1uhCWAg.emH4eHFJkeY" or "t-uT1uhCWAg/emH4eHFJkeY" with spaceFlag="AAAA9GOspFY"
func qualifyMessage(ref, spaceFlag string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("message ID cannot be empty")
	}

	var normalizedSpace string
	if spaceFlag != "" {
		s, err := qualifySpaceID(spaceFlag)
		if err != nil {
			return "", err
		}
		normalizedSpace = s
	}

	buildAndCheck := func(sid, tid, mid string) (string, error) {
		if !isValidSpaceIDSegment(sid) || !isValidSpaceIDSegment(tid) || !isValidSpaceIDSegment(mid) ||
			strings.Contains(tid, ".") || strings.Contains(mid, ".") {
			return "", fmt.Errorf("invalid message ID %q", ref)
		}
		msgSpace := "spaces/" + sid
		if normalizedSpace != "" && msgSpace != normalizedSpace {
			return "", fmt.Errorf("message target space %s conflicts with --space %s", msgSpace, normalizedSpace)
		}
		return fmt.Sprintf("spaces/%s/messages/%s.%s", sid, tid, mid), nil
	}

	// 1. Full resource name: spaces/{sid}/messages/{tid}.{mid}
	if strings.HasPrefix(ref, "spaces/") {
		if sid, tid, mid, ok := splitMessageName(ref); ok {
			return buildAndCheck(sid, tid, mid)
		}
		return "", fmt.Errorf("invalid message resource name %q: expected format spaces/{spaceId}/messages/{threadId}.{messageId}", ref)
	}

	// 2. Web URL: https://chat.google.com/...
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		sid, tid, mid, hasMid, err := parseChatURL(ref)
		if err != nil {
			return "", fmt.Errorf("invalid chat message URL %q: %w", ref, err)
		}
		if !hasMid {
			return "", fmt.Errorf("invalid chat message URL %q: expected path containing /(room|dm)/{spaceId}/{threadId}/{messageId}", ref)
		}
		return buildAndCheck(sid, tid, mid)
	}

	// 3. 3-segment format: sid/tid/mid
	parts := strings.Split(ref, "/")
	if len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != "" {
		return buildAndCheck(parts[0], parts[1], parts[2])
	}

	// 4. Short form with space flag
	if normalizedSpace != "" {
		sid, _ := splitSpaceName(normalizedSpace)

		// Could be "tid.mid" (no slashes) or "tid/mid"
		if !strings.Contains(ref, "/") && strings.Contains(ref, ".") {
			t, m, found := strings.Cut(ref, ".")
			if found && t != "" && m != "" && !strings.Contains(m, ".") {
				return buildAndCheck(sid, t, m)
			}
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" && !strings.Contains(parts[0], ".") && !strings.Contains(parts[1], ".") {
			return buildAndCheck(sid, parts[0], parts[1])
		}
	}

	return "", fmt.Errorf("invalid message ID %q: expected format spaceId/threadId/messageId, URL, spaces/{spaceId}/messages/{threadId}.{messageId}, or threadId.messageId with --space", ref)
}

// qualifySpaceID validates and normalizes an explicit space ID reference into
// "spaces/{id}". It accepts either "spaces/{id}" or a bare "{id}" and rejects
// empty values, whitespace, emails, URLs, query/fragment delimiters, and
// multi-segment paths.
func qualifySpaceID(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", fmt.Errorf("invalid space ID %q: expected \"spaces/<id>\" or a bare space ID", ref)
	}
	sid := trimmed
	if strings.HasPrefix(trimmed, "spaces/") {
		s, ok := splitSpaceName(trimmed)
		if !ok {
			return "", fmt.Errorf("invalid space ID %q: expected \"spaces/<id>\" or a bare space ID", ref)
		}
		sid = s
	}
	if !isValidSpaceIDSegment(sid) {
		return "", fmt.Errorf("invalid space ID %q: expected \"spaces/<id>\" or a bare space ID", ref)
	}
	return "spaces/" + sid, nil
}

func isValidSpaceIDSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/@?#:\\%") {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isValidThreadIDSegment(s string) bool {
	return isValidSpaceIDSegment(s) && !strings.Contains(s, ".")
}

// isValidMessageIDSegment reports whether seg is either a valid non-dotted
// client-assigned message ID or a valid "{tid}.{mid}" pair with exactly one dot.
func isValidMessageIDSegment(seg string) bool {
	if !strings.Contains(seg, ".") {
		return isValidSpaceIDSegment(seg)
	}
	t, m, ok := strings.Cut(seg, ".")
	if !ok || t == "" || m == "" || strings.Contains(m, ".") {
		return false
	}
	return isValidSpaceIDSegment(t) && isValidSpaceIDSegment(m)
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseChatURL parses an HTTPS chat.google.com room or dm URL using the raw
// escaped path so percent-encoded slashes (%2F) cannot split segments.
// Accepted path shapes:
//
//	/(room|dm)/{sid}/{tid}[/{mid}]
//	/u/{digits}/(room|dm)/{sid}/{tid}[/{mid}]
func parseChatURL(ref string) (sid, tid, mid string, hasMid bool, err error) {
	u, err := url.Parse(ref)
	if err != nil {
		return "", "", "", false, err
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", "", "", false, errors.New("expected https scheme")
	}
	if u.User != nil || !strings.EqualFold(u.Host, "chat.google.com") {
		return "", "", "", false, errors.New("expected host chat.google.com")
	}
	escaped := strings.TrimPrefix(u.EscapedPath(), "/")
	escaped = strings.TrimSuffix(escaped, "/")
	if escaped == "" {
		return "", "", "", false, errors.New("expected path containing /(room|dm)/{spaceId}/{threadId}")
	}
	parts := strings.Split(escaped, "/")
	var tail []string
	switch {
	case len(parts) >= 1 && (parts[0] == "room" || parts[0] == "dm"):
		tail = parts[1:]
	case len(parts) >= 3 && parts[0] == "u" && isASCIIAllDigits(parts[1]) && (parts[2] == "room" || parts[2] == "dm"):
		tail = parts[3:]
	default:
		return "", "", "", false, errors.New("expected path /(room|dm)/... or /u/{index}/(room|dm)/...")
	}
	if len(tail) != 2 && len(tail) != 3 {
		return "", "", "", false, errors.New("expected /(room|dm)/{spaceId}/{threadId}[/{messageId}]")
	}
	sid, tid = tail[0], tail[1]
	if !isValidSpaceIDSegment(sid) || !isValidThreadIDSegment(tid) {
		return "", "", "", false, errors.New("invalid space or thread ID segment")
	}
	if len(tail) == 3 {
		mid = tail[2]
		if !isValidThreadIDSegment(mid) {
			return "", "", "", false, errors.New("invalid message ID segment")
		}
		hasMid = true
	}
	return sid, tid, mid, hasMid, nil
}

// resolveThreadRef resolves a thread URL, canonical thread resource name, or
// short thread ID (paired with resolvedSpace) into canonical space and thread
// resource names.
func resolveThreadRef(ref, resolvedSpace string) (spaceName, threadName string, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", errors.New("thread reference cannot be empty")
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		sid, tid, _, _, err := parseChatURL(ref)
		if err != nil {
			return "", "", fmt.Errorf("invalid chat thread URL %q: %w", ref, err)
		}
		return "spaces/" + sid, "spaces/" + sid + "/threads/" + tid, nil
	}
	if strings.HasPrefix(ref, "spaces/") {
		sid, tid, ok := splitThreadName(ref)
		if !ok || !isValidSpaceIDSegment(sid) || !isValidThreadIDSegment(tid) {
			return "", "", fmt.Errorf("invalid thread resource name %q: expected format spaces/{spaceId}/threads/{threadId}", ref)
		}
		return "spaces/" + sid, ref, nil
	}
	if strings.Contains(ref, "/") || !isValidThreadIDSegment(ref) {
		return "", "", fmt.Errorf("invalid thread ID %q: expected spaces/{spaceId}/threads/{threadId}, URL, or short thread ID with --space", ref)
	}
	sid, ok := splitSpaceName(resolvedSpace)
	if !ok {
		return "", "", errors.New("--space is required when --thread is a short thread ID")
	}
	return resolvedSpace, "spaces/" + sid + "/threads/" + ref, nil
}

// splitPinName splits "spaces/{sid}/messagePins/{mid}".
func splitPinName(name string) (sid, mid string, ok bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "spaces" || parts[2] != "messagePins" || parts[1] == "" || parts[3] == "" {
		return "", "", false
	}
	return parts[1], parts[3], true
}

// pinNameFromMessage converts "spaces/{sid}/messages/{mid}" into
// "spaces/{sid}/messagePins/{mid}". Works for both "{tid}.{mid}" and non-dotted
// client-assigned message IDs.
func pinNameFromMessage(msgName string) (string, bool) {
	parts := strings.Split(msgName, "/")
	if len(parts) != 4 || parts[0] != "spaces" || parts[1] == "" || parts[2] != "messages" || parts[3] == "" {
		return "", false
	}
	return "spaces/" + parts[1] + "/messagePins/" + parts[3], true
}

// messageNameFromPin converts "spaces/{sid}/messagePins/{mid}" into
// "spaces/{sid}/messages/{mid}".
func messageNameFromPin(pinName string) (string, bool) {
	sid, mid, ok := splitPinName(pinName)
	if !ok {
		return "", false
	}
	return "spaces/" + sid + "/messages/" + mid, true
}
