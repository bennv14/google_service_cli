package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	chatapi "google.golang.org/api/chat/v1"
	"google.golang.org/api/googleapi"

	"github.com/bennv14/google_service_cli/internal/gerr"
)

// API is the slice of the Chat API the query engine needs. *Client implements
// it; tests supply a fake so the engine can be exercised without a network.
type API interface {
	ListSpaces(ctx context.Context) ([]*chatapi.Space, error)
	GetSpace(ctx context.Context, name string) (*chatapi.Space, error)
	FindDirectMessage(ctx context.Context, userRef string) (*chatapi.Space, error)
	ListMessages(ctx context.Context, parent string, o ListOpts) ([]*chatapi.Message, error)
	ListMessagePins(ctx context.Context, parent string) ([]*chatapi.MessagePin, error)
	SpaceReadState(ctx context.Context, spaceName string) (string, time.Time, error)
	LatestMessages(ctx context.Context, parent string, n int) ([]*chatapi.Message, error)
	// GetMessage fetches one message by name. It exists for thread titles: a
	// thread's opening message is often outside the scanned window, and there
	// is no other way to read it.
	GetMessage(ctx context.Context, name string) (*chatapi.Message, error)
}

var _ API = (*Client)(nil)

// Engine runs queries against the Chat API. One Engine serves one command
// invocation; nothing it caches in memory outlives that.
type Engine struct {
	api API
	dir Directory

	meMu   sync.Mutex
	meID   string // "users/123456789", resolved lazily
	meDone bool

	warnMu sync.Mutex
	warns  []string
}

// NewEngine returns an Engine backed by api, naming people through dir.
// A nil dir defaults to nullDirectory so callers never need to guard dir.
func NewEngine(api API, dir Directory) *Engine {
	if dir == nil {
		dir = nullDirectory{}
	}
	return &Engine{api: api, dir: dir}
}

// warn records a non-fatal problem for the command to print, ignoring repeats
// so one broken scope cannot produce one line per space.
func (e *Engine) warn(msg string) {
	e.warnMu.Lock()
	defer e.warnMu.Unlock()
	if slices.Contains(e.warns, msg) {
		return
	}
	e.warns = append(e.warns, msg)
}

func (e *Engine) warnings() []string {
	e.warnMu.Lock()
	defer e.warnMu.Unlock()
	return slices.Clone(e.warns)
}

// saveNames persists whatever the directory learned this run. Only the caching
// decorator has anything to save; a plain directory does not implement this.
func (e *Engine) saveNames() {
	if c, ok := e.dir.(nameCache); ok {
		c.Flush()
	}
}

const (
	// defaultScanWindow bounds a scan of every space when the user gave no
	// --since, so one stray command cannot pull down all history everywhere.
	defaultScanWindow = 7 * 24 * time.Hour
	// maxConcurrentSpaces caps the fan-out; more than this invites 429s.
	maxConcurrentSpaces = 8
	// partialSlack is how close to the window's edge a thread's earliest
	// message must sit before we call the thread partial, in the fallback path
	// where message names do not follow the {tid}.{mid} convention.
	partialSlack = time.Minute
)

// Query is one read request. Zero values mean "unbounded" throughout.
type Query struct {
	Space        string // "" scans every space the user belongs to
	Thread       string // "spaces/X/threads/Y"; the API allows only one
	Since, Until time.Time
	UnreadOnly   bool
	MentionsMe   bool
	SpaceTypes   []string  // --type values: space | dm | group
	Limit        int       // max messages in the merged result; 0 = unlimited
	ThreadLimit  int       // max threads in the merged result; 0 = unlimited
	AccountIndex string    // browser account index used in space links
	Now          time.Time // injected by tests; zero means time.Now()
	Progress     io.Writer // progress ticks for expensive scans; nil = quiet

	// skipThreadTitles suppresses the head-message fetch for output that has no
	// thread header to put a title in: `chat spaces --unread` prints one line
	// per space, `--group flat` and `--output table` one line per message. All
	// three would otherwise spend a request per partial thread on a label they
	// discard. It is unexported because it is not a user's choice but a
	// consequence of the output they picked — see showsThreadTitles in cmd.go.
	skipThreadTitles bool
}

// Run executes the query. A failure that affects a single space is collected
// into Result.Errors and does not fail the run; only a failure that makes the
// whole query impossible is returned as an error.
func (e *Engine) Run(ctx context.Context, q Query) (Result, error) {
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}

	q.Thread = strings.TrimSpace(q.Thread)
	if q.Thread != "" && q.Space == "" {
		threadSpace, threadName, err := resolveThreadRef(q.Thread, "")
		if err != nil {
			return Result{}, err
		}
		q.Space = threadSpace
		q.Thread = threadName
	}

	spaces, err := e.selectSpaces(ctx, q)
	if err != nil {
		return Result{}, err
	}
	if q.Thread != "" && len(spaces) > 0 {
		threadSpace, threadName, err := resolveThreadRef(q.Thread, spaces[0].Name)
		if err != nil {
			return Result{}, err
		}
		if threadSpace != spaces[0].Name {
			return Result{}, fmt.Errorf("--thread space %s conflicts with --space %s", threadSpace, spaces[0].Name)
		}
		q.Thread = threadName
	}

	// Scanning every space with no lower bound would drag in all history, so
	// default to a week. --unread gets no global default because each space's
	// own lastReadTime is a better lower bound, however far back it sits; see
	// spaceWindow, which falls back to the same default per space when a space
	// has no marker to start from.
	since := q.Since
	if q.Space == "" && since.IsZero() && !q.UnreadOnly {
		since = defaultWindowStart(now, q.Until)
	}

	// A read marker is what makes "unread" meaningful, so --unread drops the
	// spaces whose marker could not be fetched and reports them, rather than
	// scanning them with no lower bound and then discarding every message.
	candidateCount := len(spaces)
	readAt := map[string]time.Time{}
	var readErrs []SpaceError
	if q.UnreadOnly {
		var globalErr error
		readAt, readErrs, globalErr = e.readStates(ctx, spaces)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if globalErr != nil {
			return Result{}, globalErr
		}
		spaces = withReadMarker(spaces, readAt)
	}
	var meID string
	if len(spaces) > 0 {
		id, err := e.userIDFromSpaces(ctx, spaces)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			if q.UnreadOnly || q.MentionsMe {
				return Result{}, fmt.Errorf("cannot determine your own user ID, "+
					"which --unread and --mention-me need: %w", err)
			}
		} else {
			meID = id
		}
	}

	scans, spaceErrs, globalErr := e.scanSpaces(ctx, spaces, q, since, now, readAt, meID)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if globalErr != nil {
		return Result{}, globalErr
	}
	spaceErrs = append(readErrs, spaceErrs...)
	if candidateCount > 0 && len(scans) == 0 && len(spaceErrs) > 0 {
		if q.Space != "" && len(spaceErrs) == 1 {
			return Result{}, spaceErrs[0].Err
		}
		return Result{}, formatAllSpacesFailedError(spaceErrs)
	}
	scans = applyLimit(scans, q.Limit)
	e.resolveNames(ctx, scans)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	groups := group(scans, q, since, e.dir)
	groups = applyThreadLimit(groups, q.ThreadLimit)
	// After the thread limit, so threads that were cut cost nothing; before
	// saveNames, so the names learned from head senders are persisted.
	if !q.skipThreadTitles {
		e.resolveThreadTitles(ctx, groups)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}
	recount(groups)
	e.saveNames()

	window := windowLabel(since, q.Until, now)
	if q.UnreadOnly && since.IsZero() && q.Until.IsZero() {
		window = "since last read"
	}

	res := Result{
		Spaces:   groups,
		Errors:   spaceErrs,
		Warnings: e.warnings(),
		Summary:  Summary{Spaces: len(scans), Window: window},
	}
	for _, g := range groups {
		res.Summary.Threads += len(g.Threads)
		for _, tg := range g.Threads {
			res.Summary.Messages += len(tg.Messages)
			for _, m := range tg.Messages {
				if m.Unread {
					res.Summary.Unread++
				}
			}
		}
	}
	return res, nil
}

const maxAllSpacesFailedLines = 10

// formatAllSpacesFailedError builds a combined error when every candidate
// space in a multi-space query failed, capping output for large accounts.
func formatAllSpacesFailedError(spaceErrs []SpaceError) error {
	var b strings.Builder
	b.WriteString("all spaces failed:")
	shown := min(len(spaceErrs), maxAllSpacesFailedLines)
	for _, se := range spaceErrs[:shown] {
		fmt.Fprintf(&b, "\n  %s: %v", sanitizeInline(se.SpaceID), gerr.Friendly(se.Err))
	}
	if rem := len(spaceErrs) - shown; rem > 0 {
		fmt.Fprintf(&b, "\n  ... and %d more spaces", rem)
	}
	return errors.New(b.String())
}

// readStates fetches every space's read marker in parallel. Presence in the
// returned map is the signal that a marker was fetched at all: a space that is
// present with a zero time has simply never been read, which is a different
// thing from a space whose read state could not be fetched — that one comes
// back as a SpaceError instead. Global auth/scope/rate-limit errors
// short-circuit immediately so broken credentials do not trigger an N-request
// storm, while transient per-space 5xx or timeouts remain per-space errors.
func (e *Engine) readStates(ctx context.Context, spaces []*chatapi.Space) (map[string]time.Time, []SpaceError, error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := make(map[string]time.Time, len(spaces))
	errs := make([]*SpaceError, len(spaces))
	var mu sync.Mutex
	var globalErr error
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentSpaces)
launch:
	for i, sp := range spaces {
		select {
		case sem <- struct{}{}:
		case <-rctx.Done():
			break launch
		}
		wg.Add(1)
		go func(i int, sp *chatapi.Space) {
			defer wg.Done()
			defer func() { <-sem }()
			if rctx.Err() != nil {
				return
			}
			name, ts, err := e.api.SpaceReadState(rctx, sp.Name)
			if err != nil {
				if isGlobalAPIError(err) && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
					mu.Lock()
					if globalErr == nil {
						globalErr = err
					}
					mu.Unlock()
					cancel()
					return
				}
				if rctx.Err() != nil && isContextErr(err) {
					return
				}
				errs[i] = &SpaceError{SpaceID: sp.Name, SpaceName: sp.DisplayName, Err: err}
				return
			}
			e.rememberMe(name)
			mu.Lock()
			out[sp.Name] = ts
			mu.Unlock()
		}(i, sp)
	}
	wg.Wait()

	if globalErr != nil {
		return nil, nil, globalErr
	}

	var failed []SpaceError
	for _, se := range errs {
		if se != nil {
			failed = append(failed, *se)
		}
	}
	return out, failed, nil
}

// withReadMarker keeps only the spaces whose read marker was fetched.
func withReadMarker(spaces []*chatapi.Space, readAt map[string]time.Time) []*chatapi.Space {
	out := make([]*chatapi.Space, 0, len(spaces))
	for _, sp := range spaces {
		if _, ok := readAt[sp.Name]; ok {
			out = append(out, sp)
		}
	}
	return out
}

func parseUserID(readStateName string) (string, bool) {
	rest, ok := strings.CutPrefix(readStateName, "users/")
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	if id == "" || id == "me" {
		return "", false
	}
	return "users/" + id, true
}

func (e *Engine) rememberMe(readStateName string) {
	id, ok := parseUserID(readStateName)
	if !ok {
		return
	}
	e.meMu.Lock()
	defer e.meMu.Unlock()
	if !e.meDone {
		e.meID, e.meDone = id, true
	}
}

// userID returns the caller's own user ID, resolved once per command.
func (e *Engine) userID(ctx context.Context, anySpace string) (string, error) {
	e.meMu.Lock()
	done, id := e.meDone, e.meID
	e.meMu.Unlock()
	if done {
		return id, nil
	}

	name, _, err := e.api.SpaceReadState(ctx, anySpace)
	if err != nil {
		return "", err
	}
	e.rememberMe(name)

	e.meMu.Lock()
	defer e.meMu.Unlock()
	if !e.meDone {
		return "", fmt.Errorf("the Chat API did not resolve users/me to a numeric ID (got %q)", name)
	}
	return e.meID, nil
}

// maxUserIDFallbackSpaces bounds sequential SpaceReadState fallback probes so
// workspaces where read-state fails across every space cannot stall the CLI.
const maxUserIDFallbackSpaces = 8

// isGlobalAPIError reports auth, scope, API-disabled, or rate-limit errors that
// apply to the whole session rather than one resource, so fan-out loops should
// abort immediately rather than firing an N-request storm.
func isGlobalAPIError(err error) bool {
	if gerr.IsAPINotEnabled(err) || gerr.IsInsufficientScope(err) {
		return true
	}
	if ge, ok := errors.AsType[*googleapi.Error](err); ok {
		return ge.Code == http.StatusUnauthorized ||
			ge.Code == http.StatusTooManyRequests
	}
	return false
}

// isGlobalReadStateError reports errors that apply to the whole session or
// service rather than a single space, so probing more spaces cannot help.
func isGlobalReadStateError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if isGlobalAPIError(err) {
		return true
	}
	if ge, ok := errors.AsType[*googleapi.Error](err); ok {
		return ge.Code >= 500
	}
	return false
}

// userIDFromSpaces probes spaces in order until one SpaceReadState call
// resolves the caller's numeric user ID, so one inaccessible space does not
// break workspace-wide queries. Global auth/scope/rate-limit errors abort
// immediately, and per-space retries are capped at maxUserIDFallbackSpaces.
func (e *Engine) userIDFromSpaces(ctx context.Context, spaces []*chatapi.Space) (string, error) {
	if len(spaces) == 0 {
		return "", errors.New("no spaces available to determine user ID")
	}
	var lastErr error
	limit := min(len(spaces), maxUserIDFallbackSpaces)
	for _, sp := range spaces[:limit] {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		id, err := e.userID(ctx, sp.Name)
		if err == nil {
			return id, nil
		}
		lastErr = err
		if isGlobalReadStateError(err) {
			return "", err
		}
	}
	return "", lastErr
}

// spaceScan is one space's slice of the fan-out.
type spaceScan struct {
	space    *chatapi.Space
	lastRead time.Time
	msgs     []MessageInfo
}

// scanSpaces fans messages.list out across spaces, bounded to
// maxConcurrentSpaces. Each space gets its own filter, because --unread folds
// that space's own lastReadTime into the lower bound. Global auth/scope/429
// errors short-circuit immediately so broken credentials do not trigger an
// N-request storm.
func (e *Engine) scanSpaces(ctx context.Context, spaces []*chatapi.Space, q Query,
	since, now time.Time, readAt map[string]time.Time, meID string) ([]spaceScan, []SpaceError, error) {

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()

	scans := make([]spaceScan, len(spaces))
	failed := make([]*SpaceError, len(spaces))

	var wg sync.WaitGroup
	var progMu sync.Mutex
	var globalMu sync.Mutex
	var globalErr error
	done := 0
	sem := make(chan struct{}, maxConcurrentSpaces)

launch:
	for i, sp := range spaces {
		select {
		case sem <- struct{}{}:
		case <-sctx.Done():
			break launch
		}
		wg.Add(1)
		go func(i int, sp *chatapi.Space) {
			defer wg.Done()
			defer func() { <-sem }()
			if sctx.Err() != nil {
				return
			}

			lastRead, known := readAt[sp.Name]
			spaceSince := spaceWindow(q, since, now, lastRead)
			if !q.Until.IsZero() && !spaceSince.IsZero() && !spaceSince.Before(q.Until) {
				// No message can satisfy create_time > spaceSince AND create_time < Until.
				scans[i] = spaceScan{space: sp, lastRead: lastRead}
			} else {
				raw, err := e.api.ListMessages(sctx, sp.Name, ListOpts{
					Filter: buildMessageFilter(spaceSince, q.Until, q.Thread),
					Keep:   q.keepFunc(lastRead, known, meID),
					Limit:  q.Limit,
				})
				if err != nil {
					if isGlobalAPIError(err) && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
						globalMu.Lock()
						if globalErr == nil {
							globalErr = err
						}
						globalMu.Unlock()
						cancel()
						return
					}
					failed[i] = &SpaceError{SpaceID: sp.Name, SpaceName: sp.DisplayName, Err: err}
				} else {
					scans[i] = spaceScan{
						space:    sp,
						lastRead: lastRead,
						msgs:     convert(raw, lastRead, known, meID, q),
					}
				}
			}
			if q.Progress != nil {
				progMu.Lock()
				done++
				fmt.Fprintf(q.Progress, "\rscanning spaces %d/%d", done, len(spaces))
				progMu.Unlock()
			}
		}(i, sp)
	}
	wg.Wait()
	if q.Progress != nil && len(spaces) > 0 {
		fmt.Fprintln(q.Progress)
	}
	if globalErr != nil {
		return nil, nil, globalErr
	}

	var errs []SpaceError
	out := make([]spaceScan, 0, len(spaces))
	for i := range spaces {
		if failed[i] != nil {
			errs = append(errs, *failed[i])
			continue
		}
		if scans[i].space != nil {
			out = append(out, scans[i])
		}
	}
	return out, errs, nil
}

// defaultWindowStart anchors the 7-day default scan window to min(now, until)
// so passing --until in the past without --since never builds an inverted range.
func defaultWindowStart(now, until time.Time) time.Time {
	anchor := now
	if !until.IsZero() && until.Before(anchor) {
		anchor = until
	}
	return anchor.Add(-defaultScanWindow)
}

// spaceWindow is one space's lower time bound. --unread starts from that
// space's own read marker; a space that has never been read has no marker to
// start from, so it falls back to the default window rather than all history.
func spaceWindow(q Query, since, now, lastRead time.Time) time.Time {
	if !q.UnreadOnly {
		return since
	}
	switch {
	case lastRead.After(since):
		return lastRead
	case lastRead.IsZero() && since.IsZero():
		return defaultWindowStart(now, q.Until)
	}
	return since
}

// Message fetches a single message by canonical resource name, converts it to
// MessageInfo, and resolves the author's display name and email.
func (e *Engine) Message(ctx context.Context, name string) (SingleMessage, error) {
	m, err := e.api.GetMessage(ctx, name)
	if err != nil {
		return SingleMessage{}, err
	}
	var meID string
	if spaceName, ok := spaceFromMessageName(name); ok {
		meID, _ = e.userID(ctx, spaceName)
		if ctx.Err() != nil {
			return SingleMessage{}, ctx.Err()
		}
	}
	mi, ok := messageInfo(m, time.Time{}, false, meID)
	if !ok {
		return SingleMessage{}, fmt.Errorf("malformed message create time in message %s", name)
	}

	if e.dir != nil && mi.Sender.ID != "" && mi.Sender.Type != "BOT" {
		resolved, err := e.dir.Lookup(ctx, []string{mi.Sender.ID})
		if ctx.Err() != nil {
			return SingleMessage{}, ctx.Err()
		}
		if err != nil && !isContextErr(err) {
			e.warn(nameWarning(err))
		}
		if p, ok := resolved[mi.Sender.ID]; ok {
			if p.Name != "" {
				mi.Sender.Name = p.Name
			}
			if p.Email != "" {
				mi.Sender.Email = p.Email
			}
		}
	}
	e.saveNames()

	return SingleMessage{
		Message:  mi,
		Warnings: e.warnings(),
	}, nil
}
