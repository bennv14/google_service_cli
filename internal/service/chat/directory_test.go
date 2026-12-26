package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// peopleServer fakes people.getBatchGet. It answers for every requested
// resourceName present in known, and silently omits the rest — which is
// exactly what the real API does for a person the caller cannot see.
func peopleServer(t *testing.T, known map[string]Person, calls *int32) *peopleDirectory {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/people:batchGet" {
			http.NotFound(w, r)
			return
		}
		if calls != nil {
			atomic.AddInt32(calls, 1)
		}
		var responses []map[string]any
		for _, name := range r.URL.Query()["resourceNames"] {
			p, ok := known[name]
			if !ok {
				continue
			}
			responses = append(responses, map[string]any{
				"requestedResourceName": name,
				"person": map[string]any{
					"names":          []map[string]any{{"displayName": p.Name}},
					"emailAddresses": []map[string]any{{"value": p.Email}},
				},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"responses": responses})
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPeopleDirectoryResolvesNamesAndEmails(t *testing.T) {
	d := peopleServer(t, map[string]Person{
		"people/1": {Name: "Linh Tran", Email: "linh@example.com"},
		"people/2": {Name: "Huy Nguyen", Email: "huy@example.com"},
	}, nil)

	got, err := d.Lookup(context.Background(), []string{"users/1", "users/2"})
	if err != nil {
		t.Fatal(err)
	}
	if got["users/1"].Name != "Linh Tran" || got["users/1"].Email != "linh@example.com" {
		t.Fatalf("users/1 = %+v", got["users/1"])
	}
	if got["users/2"].Name != "Huy Nguyen" {
		t.Fatalf("users/2 = %+v", got["users/2"])
	}
}

// An ID the directory does not know must be absent, not an error: partial
// knowledge is the normal case.
func TestPeopleDirectoryOmitsUnknownIDsWithoutFailing(t *testing.T) {
	d := peopleServer(t, map[string]Person{
		"people/1": {Name: "Linh Tran"},
		"people/2": {Name: "Huy Nguyen"},
	}, nil)

	got, err := d.Lookup(context.Background(), []string{"users/1", "users/2", "users/3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d people, want 2: %+v", len(got), got)
	}
	if _, ok := got["users/3"]; ok {
		t.Fatal("an unresolvable ID must be absent from the map")
	}
}

func TestPeopleDirectorySplitsBatchesAtFifty(t *testing.T) {
	known := map[string]Person{}
	var ids []string
	for i := range 51 {
		id := fmt.Sprintf("users/%d", i+1)
		ids = append(ids, id)
		known["people/"+strings.TrimPrefix(id, "users/")] = Person{Name: id}
	}
	var calls int32
	d := peopleServer(t, known, &calls)

	got, err := d.Lookup(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 51 {
		t.Fatalf("got %d people, want 51", len(got))
	}
	if calls != 2 {
		t.Fatalf("51 IDs must split into 2 requests of at most %d, got %d requests", peopleBatchSize, calls)
	}
}

func TestPeopleDirectoryReturnsErrorWithoutPanicking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":403,"message":"denied"}}`, http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, lookupErr := d.Lookup(context.Background(), []string{"users/1"})
	if lookupErr == nil {
		t.Fatal("expected an error from a 403")
	}
	if len(got) != 0 {
		t.Fatalf("got %+v, want an empty map", got)
	}
}

func TestNullDirectoryResolvesNothing(t *testing.T) {
	got, err := nullDirectory{}.Lookup(context.Background(), []string{"users/1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("nullDirectory returned %+v", got)
	}
}

// The warning has to name the fix, because a token minted before
// directory.readonly was requested is by far the most likely cause.
func TestNameWarningNamesTheFix(t *testing.T) {
	got := nameWarning(errors.New("boom"))
	for _, want := range []string{"cannot resolve sender names", "boom", "gsvc auth login"} {
		if !strings.Contains(got, want) {
			t.Errorf("nameWarning() = %q, want it to mention %q", got, want)
		}
	}
}

func TestNameWarningOmitsRedundantOrMisleadingAuthHint(t *testing.T) {
	disabled := &googleapi.Error{
		Code:    403,
		Message: "People API has not been used in project 123 before or it is disabled.",
	}
	gotDisabled := nameWarning(disabled)
	if strings.Contains(gotDisabled, "gsvc auth login") {
		t.Errorf("nameWarning(disabled API) must not suggest gsvc auth login: %q", gotDisabled)
	}
	if !strings.Contains(gotDisabled, "people.googleapis.com") {
		t.Errorf("nameWarning(disabled API) = %q, want People API enablement link", gotDisabled)
	}

	scopeErr := &googleapi.Error{
		Code:    403,
		Message: "Request had insufficient authentication scopes.",
	}
	gotScope := nameWarning(scopeErr)
	if count := strings.Count(gotScope, "gsvc auth login"); count != 1 {
		t.Errorf("nameWarning(insufficient scope) mentioned gsvc auth login %d times, want 1: %q", count, gotScope)
	}
}

func TestLookupCancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Pre-cancel context

	ids := make([]string, 100)
	for i := range ids {
		ids[i] = fmt.Sprintf("users/%d", i)
	}

	_, lookupErr := d.Lookup(ctx, ids)
	if !errors.Is(lookupErr, context.Canceled) {
		t.Fatalf("Lookup with cancelled context got error %v, want %v", lookupErr, context.Canceled)
	}
}

func TestPeopleDirectoryFiltersNonNumericUserIDs(t *testing.T) {
	var requested []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		requested = append(requested, r.URL.Query()["resourceNames"]...)
		for _, rn := range r.URL.Query()["resourceNames"] {
			if rn == "people/app" || rn == "people/not-numeric" {
				http.Error(w, `{"error":{"code":400,"message":"Invalid resourceName"}}`, http.StatusBadRequest)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responses": []map[string]any{{
				"requestedResourceName": "people/42",
				"person": map[string]any{
					"names": []map[string]any{{"displayName": "Linh Tran"}},
				},
			}},
		})
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := d.Lookup(context.Background(), []string{"users/42", "users/app", "users/not-numeric"})
	if err != nil {
		t.Fatalf("Lookup returned error when non-numeric IDs mixed in: %v", err)
	}
	if got["users/42"].Name != "Linh Tran" {
		t.Fatalf("got[users/42] = %+v, want Linh Tran", got["users/42"])
	}
	if len(requested) != 1 || requested[0] != "people/42" {
		t.Fatalf("requested resourceNames = %v, want [people/42]", requested)
	}

	// Only non-numeric IDs should issue zero HTTP calls.
	before := atomic.LoadInt32(&calls)
	got2, err := d.Lookup(context.Background(), []string{"users/app", "bad"})
	if err != nil {
		t.Fatalf("Lookup(non-numeric only) error: %v", err)
	}
	if len(got2) != 0 {
		t.Fatalf("got2 = %+v, want empty", got2)
	}
	if atomic.LoadInt32(&calls) != before {
		t.Fatalf("expected 0 HTTP calls for non-numeric IDs only")
	}
}

func TestPeopleDirectoryDeduplicatesIDs(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names := r.URL.Query()["resourceNames"]
		seen := map[string]bool{}
		for _, rn := range names {
			if seen[rn] {
				http.Error(w, `{"error":{"code":400,"message":"Duplicate resourceName"}}`, http.StatusBadRequest)
				return
			}
			seen[rn] = true
		}
		requested = append(requested, names...)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responses": []map[string]any{{
				"requestedResourceName": "people/42",
				"person": map[string]any{
					"names": []map[string]any{{"displayName": "Linh Tran"}},
				},
			}},
		})
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := d.Lookup(context.Background(), []string{"users/42", "users/42", "users/42"})
	if err != nil {
		t.Fatalf("Lookup with duplicate IDs failed: %v", err)
	}
	if got["users/42"].Name != "Linh Tran" {
		t.Fatalf("got[users/42] = %+v, want Linh Tran", got["users/42"])
	}
	if len(requested) != 1 || requested[0] != "people/42" {
		t.Fatalf("requested resourceNames = %v, want [people/42]", requested)
	}
}

func TestPeopleDirectoryShortCircuitsOnGlobalError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, `{"error":{"code":429,"message":"Too Many Requests"}}`, http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	// 12 batches of 50 IDs (600 unique numeric IDs).
	ids := make([]string, peopleBatchSize*12)
	for i := range ids {
		ids[i] = fmt.Sprintf("users/%d", i+1)
	}

	_, lookupErr := d.Lookup(context.Background(), ids)
	if lookupErr == nil {
		t.Fatal("expected error on 429, got nil")
	}
	if errors.Is(lookupErr, context.Canceled) {
		t.Fatalf("Lookup returned context.Canceled instead of the 429 API error: %v", lookupErr)
	}
	if got := calls.Load(); got > maxConcurrentBatches+1 {
		t.Fatalf("batchGet called %d times across 12 batches on 429; expected short-circuit", got)
	}
}

func TestNameWarningOmitsAuthHintOnRateLimitAndServerError(t *testing.T) {
	for _, err := range []error{
		&googleapi.Error{Code: 429, Message: "Too Many Requests"},
		&googleapi.Error{Code: 503, Message: "Service Unavailable"},
	} {
		got := nameWarning(err)
		if strings.Contains(got, "gsvc auth login") {
			t.Errorf("nameWarning(%v) must not suggest gsvc auth login: %q", err, got)
		}
	}
}

func TestPeopleDirectoryPrefersPrimaryNameAndEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responses": []map[string]any{{
				"requestedResourceName": "people/7",
				"person": map[string]any{
					"names": []map[string]any{
						{"displayName": "Secondary Alias"},
						{"displayName": "Primary Name", "metadata": map[string]any{"primary": true}},
					},
					"emailAddresses": []map[string]any{
						{"value": "alias@example.com"},
						{"value": "primary@example.com", "metadata": map[string]any{"primary": true}},
					},
				},
			}},
		})
	}))
	t.Cleanup(srv.Close)

	d, err := newPeopleDirectory(context.Background(), srv.Client(),
		option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := d.Lookup(context.Background(), []string{"users/7"})
	if err != nil {
		t.Fatal(err)
	}
	if got["users/7"].Name != "Primary Name" || got["users/7"].Email != "primary@example.com" {
		t.Fatalf("got[users/7] = %+v, want Primary Name / primary@example.com", got["users/7"])
	}
}
