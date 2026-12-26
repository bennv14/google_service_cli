package chat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	peopleapi "google.golang.org/api/people/v1"

	"github.com/bennv14/google_service_cli/internal/gerr"
)

// Person is a Chat principal resolved to something a human can read.
type Person struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"` // empty for a space
}

// Directory resolves Chat resource names into people. An ID it cannot resolve
// is absent from the result rather than an error: partial knowledge is the
// normal case, and a name we failed to learn must never fail a read command.
type Directory interface {
	Lookup(ctx context.Context, ids []string) (map[string]Person, error)
}

// nullDirectory resolves nothing. It exists so tests can pin down the degenerate
// case — raw IDs everywhere — as safe rather than broken. Production never
// selects it: whether the stored token carries directory.readonly cannot be
// known without asking, so the real directory is always built and a refusal is
// handled as a warning at call time.
type nullDirectory struct{}

func (nullDirectory) Lookup(context.Context, []string) (map[string]Person, error) {
	return nil, nil
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// nameWarning phrases a directory failure for the user. When gerr.Friendly
// already supplies a specific remediation (API disabled or missing OAuth
// scopes), that remediation stands on its own; otherwise it suggests re-logging
// in because a token minted before directory.readonly was requested is the most
// common cause.
func nameWarning(err error) string {
	friendly := gerr.Friendly(err)
	if gerr.IsAPINotEnabled(err) || gerr.IsInsufficientScope(err) {
		return fmt.Sprintf("cannot resolve sender names: %v", friendly)
	}
	if ge, ok := errors.AsType[*googleapi.Error](err); ok && (ge.Code == http.StatusTooManyRequests || ge.Code >= 500) {
		return fmt.Sprintf("cannot resolve sender names: %v", friendly)
	}
	return fmt.Sprintf("cannot resolve sender names: %v\n         "+
		"run 'gsvc auth login' to enable sender names", friendly)
}

const (
	// peopleBatchSize is well under the API's 200-name maximum because the names
	// travel in the query string, where 200 × ~32 characters overruns what is
	// safe for a URL. 50 is the size verified against the real API.
	peopleBatchSize = 50
	// maxConcurrentBatches caps the fan-out for the same reason
	// maxConcurrentSpaces does: more than this invites 429s.
	maxConcurrentBatches = 4
	// personFields is the smallest mask that answers "who is this?".
	personFields = "names,emailAddresses"
)

// peopleDirectory resolves Chat user IDs through the People API. The Chat API
// documents that the {user} in users/{user} is the same person ID the People
// API uses, so translating between the two is nothing but a prefix swap.
type peopleDirectory struct{ svc *peopleapi.Service }

// newPeopleDirectory builds a People client on an already-authenticated
// transport. Extra options are used by tests (option.WithEndpoint, …).
func newPeopleDirectory(ctx context.Context, hc *http.Client, opts ...option.ClientOption) (*peopleDirectory, error) {
	all := append([]option.ClientOption{option.WithHTTPClient(hc)}, opts...)
	svc, err := peopleapi.NewService(ctx, all...)
	if err != nil {
		return nil, err
	}
	return &peopleDirectory{svc: svc}, nil
}

// Lookup resolves ids in parallel batches. Non-numeric or non-user IDs (such as
// "users/app" for bots) are skipped because People API rejects the entire batch
// if any resourceName is invalid. A batch that fails leaves its people
// unresolved and records the error; the batches that succeeded are still
// returned, because half a screen of names beats none.
func (d *peopleDirectory) Lookup(ctx context.Context, ids []string) (map[string]Person, error) {
	seen := make(map[string]bool, len(ids))
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if isPeopleUserID(id) && !seen[id] {
			seen[id] = true
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return nil, nil
	}
	ids = valid

	bctx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := make(map[string]Person, len(ids))
	var mu sync.Mutex
	var firstErr error
	var globalErr error
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentBatches)

launch:
	for start := 0; start < len(ids); start += peopleBatchSize {
		end := min(start+peopleBatchSize, len(ids))
		select {
		case sem <- struct{}{}:
		case <-bctx.Done():
			break launch
		}
		wg.Add(1)
		go func(batch []string) {
			defer wg.Done()
			defer func() { <-sem }()
			if bctx.Err() != nil {
				return
			}

			people, err := d.batch(bctx, batch)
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
				if bctx.Err() != nil && isContextErr(err) {
					return
				}
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			maps.Copy(out, people)
			mu.Unlock()
		}(ids[start:end])
	}
	wg.Wait()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if globalErr != nil {
		return out, globalErr
	}
	return out, firstErr
}

// batch resolves one request's worth of IDs. The response is keyed by the name
// we asked for, not the one that came back: the two differ when a contact and a
// profile are linked, and only the former matches the message's sender.
func (d *peopleDirectory) batch(ctx context.Context, ids []string) (map[string]Person, error) {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, toPeopleName(id))
	}
	res, err := d.svc.People.GetBatchGet().Context(ctx).
		ResourceNames(names...).
		PersonFields(personFields).
		Do()
	if err != nil {
		return nil, err
	}
	out := make(map[string]Person, len(res.Responses))
	for _, r := range res.Responses {
		if r == nil || r.Person == nil || r.RequestedResourceName == "" {
			continue
		}
		name := displayName(r.Person)
		if name == "" {
			continue // a person with no name resolves nothing; leave the raw ID
		}
		out[toChatID(r.RequestedResourceName)] = Person{Name: name, Email: primaryEmail(r.Person)}
	}
	return out, nil
}

// isPeopleUserID reports whether chatID has the numeric "users/{digits}" shape
// accepted by Google People API's people.getBatchGet endpoint.
func isPeopleUserID(chatID string) bool {
	rest, ok := strings.CutPrefix(chatID, "users/")
	return ok && isASCIIAllDigits(rest)
}

// toPeopleName turns a Chat "users/{id}" into a People "people/{id}".
func toPeopleName(chatID string) string {
	return "people/" + strings.TrimPrefix(chatID, "users/")
}

// toChatID is toPeopleName's inverse. Note this is a plain function, not the
// Engine.userID method that answers "who am I".
func toChatID(peopleName string) string {
	return "users/" + strings.TrimPrefix(peopleName, "people/")
}

func displayName(p *peopleapi.Person) string {
	var fallback string
	for _, n := range p.Names {
		if n == nil || n.DisplayName == "" {
			continue
		}
		if n.Metadata != nil && n.Metadata.Primary {
			return n.DisplayName
		}
		if fallback == "" {
			fallback = n.DisplayName
		}
	}
	return fallback
}

func primaryEmail(p *peopleapi.Person) string {
	var fallback string
	for _, e := range p.EmailAddresses {
		if e == nil || e.Value == "" {
			continue
		}
		if e.Metadata != nil && e.Metadata.Primary {
			return e.Value
		}
		if fallback == "" {
			fallback = e.Value
		}
	}
	return fallback
}
