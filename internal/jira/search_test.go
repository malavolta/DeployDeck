package jira_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/jira"
)

const (
	searchPath   = "/rest/api/3/search/jql"
	versionsPath = "/rest/api/3/project/OTACUPYR/versions"
)

// searchRequest is what the fake Jira saw of one search request.
type searchRequest struct {
	recorded
	Query url.Values
}

// searchLog collects the requests a fake Jira received, in order.
type searchLog struct {
	mu       sync.Mutex
	requests []searchRequest
}

func (l *searchLog) add(r *http.Request) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, searchRequest{recorded: record(r), Query: r.URL.Query()})
	return len(l.requests)
}

func (l *searchLog) all() []searchRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]searchRequest(nil), l.requests...)
}

// jqlKeys returns the keys of a `key in (K1, K2)` JQL, failing the test on
// any other shape.
func jqlKeys(t *testing.T, jql string) []string {
	t.Helper()
	inner, ok := strings.CutPrefix(jql, "key in (")
	if ok {
		inner, ok = strings.CutSuffix(inner, ")")
	}
	if !ok || inner == "" {
		t.Fatalf("jql = %q, want the shape `key in (K1, K2)`", jql)
	}
	return strings.Split(inner, ", ")
}

func numbersUpTo(n int) []int {
	numbers := make([]int, n)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return numbers
}

const emptyLastPage = `{"issues":[],"isLast":true}`

func TestIssues_RequestShapeAndParsing(t *testing.T) {
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		respond(http.StatusOK, `{
			"issues": [
				{"id":"1","key":"OTACUPYR-2320","fields":{
					"summary":"TGSS - Provincia de derivación dinámica para TRAMITA",
					"status":{"name":"COMPLETADO","id":"3"},
					"fixVersions":[{"name":"Release 2026-11-18","released":true},{"name":"Hotfix 2026-11-04"}]}},
				{"id":"2","key":"OTACUPYR-1996","fields":{
					"summary":"Informe Vida Laboral",
					"status":{"name":"EN PROGRESO"},
					"fixVersions":[]}}
			],
			"isLast": true
		}`)(w, r)
	})

	issues, err := client.Issues(context.Background(), "OTACUPYR", []int{2320, 1996, 7})
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 1 {
		t.Fatalf("server received %d requests, want 1", len(requests))
	}
	got := requests[0]
	wantRecorded := recorded{
		Method:      http.MethodGet,
		EscapedPath: searchPath,
		Accept:      "application/json",
		User:        testEmail,
		Pass:        testToken,
		BasicOK:     true,
	}
	if got.recorded != wantRecorded {
		t.Errorf("request = %+v, want %+v", got.recorded, wantRecorded)
	}
	wantQuery := url.Values{
		"jql":        {"key in (OTACUPYR-7, OTACUPYR-1996, OTACUPYR-2320)"},
		"fields":     {"summary,status,fixVersions"},
		"maxResults": {"100"},
	}
	if !reflect.DeepEqual(got.Query, wantQuery) {
		t.Errorf("query = %v, want %v", got.Query, wantQuery)
	}

	want := map[string]jira.Issue{
		"OTACUPYR-2320": {
			Key:         "OTACUPYR-2320",
			Summary:     "TGSS - Provincia de derivación dinámica para TRAMITA",
			Status:      "COMPLETADO",
			FixVersions: []string{"Release 2026-11-18", "Hotfix 2026-11-04"},
		},
		"OTACUPYR-1996": {Key: "OTACUPYR-1996", Summary: "Informe Vida Laboral", Status: "EN PROGRESO"},
	}
	if len(issues) != len(want) {
		t.Fatalf("Issues() returned %d issues (%v), want %d", len(issues), issues, len(want))
	}
	for key, wantIssue := range want {
		gotIssue, ok := issues[key]
		if !ok {
			t.Errorf("Issues()[%q] is missing", key)
			continue
		}
		if gotIssue.Key != wantIssue.Key || gotIssue.Summary != wantIssue.Summary || gotIssue.Status != wantIssue.Status ||
			strings.Join(gotIssue.FixVersions, "|") != strings.Join(wantIssue.FixVersions, "|") {
			t.Errorf("Issues()[%q] = %+v, want %+v", key, gotIssue, wantIssue)
		}
	}
	// A key Jira does not return is "no data": absent, not a zero Issue.
	if _, ok := issues["OTACUPYR-7"]; ok {
		t.Errorf("Issues() has an entry for OTACUPYR-7, which Jira did not return")
	}
}

// A server cannot inject rows: only requested keys are kept.
func TestIssues_UnrequestedKeysAreDropped(t *testing.T) {
	client, _ := newJira(t, respond(http.StatusOK, `{"issues":[
		{"key":"OTACUPYR-1","fields":{"summary":"asked","status":{"name":"X"}}},
		{"key":"OTACUPYR-2","fields":{"summary":"not asked","status":{"name":"X"}}},
		{"key":"OTHER-1","fields":{"summary":"other project","status":{"name":"X"}}},
		{"key":"otacupyr-1","fields":{"summary":"wrong case","status":{"name":"X"}}},
		{"key":"","fields":{"summary":"no key","status":{"name":"X"}}},
		{"fields":{"summary":"no key at all"}}
	],"isLast":true}`))

	issues, err := client.Issues(context.Background(), "OTACUPYR", []int{1})
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	if len(issues) != 1 || issues["OTACUPYR-1"].Summary != "asked" {
		t.Errorf("Issues() = %v, want only OTACUPYR-1", issues)
	}
}

func TestIssues_BatchesOfAtMost100Keys(t *testing.T) {
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		// Answer with the first key of the batch, so merging is observable.
		first := strings.TrimSuffix(strings.Fields(strings.TrimPrefix(r.URL.Query().Get("jql"), "key in ("))[0], ",")
		first = strings.TrimSuffix(first, ")")
		respond(http.StatusOK, `{"issues":[{"key":"`+first+`","fields":{"status":{"name":"S"}}}],"isLast":true}`)(w, r)
	})

	issues, err := client.Issues(context.Background(), "OTACUPYR", numbersUpTo(250))
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 3 {
		t.Fatalf("server received %d requests, want 3", len(requests))
	}
	next := 1
	for i, wantCount := range []int{100, 100, 50} {
		keys := jqlKeys(t, requests[i].Query.Get("jql"))
		if len(keys) != wantCount {
			t.Errorf("request %d carries %d keys, want %d", i, len(keys), wantCount)
		}
		for _, key := range keys {
			if want := fmt.Sprintf("OTACUPYR-%d", next); key != want {
				t.Fatalf("request %d: key = %q, want %q (ascending, no gaps)", i, key, want)
			}
			next++
		}
		if requests[i].Query.Has("nextPageToken") {
			t.Errorf("request %d carries a nextPageToken, want none on a first page", i)
		}
	}
	for _, key := range []string{"OTACUPYR-1", "OTACUPYR-101", "OTACUPYR-201"} {
		if _, ok := issues[key]; !ok {
			t.Errorf("Issues() lacks %s: batches were not merged", key)
		}
	}
	if len(issues) != 3 {
		t.Errorf("Issues() returned %d issues, want 3", len(issues))
	}
}

func TestIssues_ExactlyOneHundredKeysIsOneRequest(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, emptyLastPage)(w, r)
	})

	if _, err := client.Issues(context.Background(), "OTACUPYR", numbersUpTo(100)); err != nil {
		t.Fatalf("Issues() error = %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("server received %d requests, want 1", hits.Load())
	}
}

func TestIssues_FollowsNextPageToken(t *testing.T) {
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		switch r.URL.Query().Get("nextPageToken") {
		case "":
			respond(http.StatusOK, `{"issues":[{"key":"AB-1","fields":{"summary":"one","status":{"name":"S1"}}}],"nextPageToken":"tok en/2&x=1","isLast":false}`)(w, r)
		case "tok en/2&x=1":
			respond(http.StatusOK, `{"issues":[{"key":"AB-2","fields":{"summary":"two","status":{"name":"S2"}}}],"isLast":true}`)(w, r)
		default:
			respond(http.StatusBadRequest, `{}`)(w, r)
		}
	})

	issues, err := client.Issues(context.Background(), "AB", []int{1, 2})
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 2 {
		t.Fatalf("server received %d requests, want 2", len(requests))
	}
	if requests[0].Query.Has("nextPageToken") {
		t.Errorf("first request carries nextPageToken %q", requests[0].Query.Get("nextPageToken"))
	}
	wantSecond := url.Values{
		"jql":           {"key in (AB-1, AB-2)"},
		"fields":        {"summary,status,fixVersions"},
		"maxResults":    {"100"},
		"nextPageToken": {"tok en/2&x=1"},
	}
	if !reflect.DeepEqual(requests[1].Query, wantSecond) {
		t.Errorf("second query = %v, want %v", requests[1].Query, wantSecond)
	}
	if len(issues) != 2 || issues["AB-1"].Summary != "one" || issues["AB-2"].Summary != "two" {
		t.Errorf("Issues() = %v, want both pages merged", issues)
	}
}

// TestIssues_HostileNextPageTokenIsEncoded: a token shaped like more query
// parameters stays one encoded value; it cannot replace the JQL, raise
// maxResults or cut the query with a fragment.
func TestIssues_HostileNextPageTokenIsEncoded(t *testing.T) {
	const hostile = "x&jql=project=SECRET&maxResults=9999#f"
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		if log.add(r) == 1 {
			respond(http.StatusOK, `{"issues":[],"nextPageToken":"`+hostile+`","isLast":false}`)(w, r)
			return
		}
		respond(http.StatusOK, emptyLastPage)(w, r)
	})

	if _, err := client.Issues(context.Background(), "AB", []int{1, 2}); err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 2 {
		t.Fatalf("server received %d requests, want 2", len(requests))
	}
	want := url.Values{
		"jql":           {"key in (AB-1, AB-2)"},
		"fields":        {"summary,status,fixVersions"},
		"maxResults":    {"100"},
		"nextPageToken": {hostile},
	}
	if !reflect.DeepEqual(requests[1].Query, want) {
		t.Errorf("follow-up query = %v, want %v", requests[1].Query, want)
	}
	if got := requests[1].Query["jql"]; len(got) != 1 || got[0] != requests[0].Query.Get("jql") {
		t.Errorf("follow-up jql = %q, want exactly the original %q", got, requests[0].Query.Get("jql"))
	}
}

// A page ends the batch when isLast is true OR it has no nextPageToken.
func TestIssues_PageEndConditions(t *testing.T) {
	for name, body := range map[string]string{
		"isLast with a token":      `{"issues":[],"nextPageToken":"more","isLast":true}`,
		"no token, isLast false":   `{"issues":[],"isLast":false}`,
		"no token, isLast missing": `{"issues":[]}`,
		"empty token":              `{"issues":[],"nextPageToken":"","isLast":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int64
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				respond(http.StatusOK, body)(w, r)
			})

			issues, err := client.Issues(context.Background(), "AB", []int{1})
			if err != nil {
				t.Fatalf("Issues() error = %v", err)
			}
			if len(issues) != 0 {
				t.Errorf("Issues() = %v, want empty", issues)
			}
			if hits.Load() != 1 {
				t.Errorf("server received %d requests, want 1", hits.Load())
			}
		})
	}
}

func TestIssues_StopsAfter50PagesOfANeverEndingSearch(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, `{"issues":[{"key":"AB-1","fields":{"status":{"name":"S"}}}],"nextPageToken":"again","isLast":false}`)(w, r)
	})

	issues, err := client.Issues(context.Background(), "AB", []int{1})

	const want = "jira: search did not finish after 50 pages"
	if err == nil || err.Error() != want {
		t.Fatalf("Issues() error = %v, want %q", err, want)
	}
	if issues != nil {
		t.Errorf("Issues() = %v alongside an error, want nil", issues)
	}
	if hits.Load() != 50 {
		t.Errorf("server received %d requests, want 50", hits.Load())
	}
}

// Exactly 50 pages that do end are fine: the guard is for the 51st.
func TestIssues_FiftyPagesThatEndAreAccepted(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 50 {
			respond(http.StatusOK, emptyLastPage)(w, r)
			return
		}
		respond(http.StatusOK, `{"issues":[],"nextPageToken":"again","isLast":false}`)(w, r)
	})

	if _, err := client.Issues(context.Background(), "AB", []int{1}); err != nil {
		t.Fatalf("Issues() error = %v", err)
	}
	if hits.Load() != 50 {
		t.Errorf("server received %d requests, want 50", hits.Load())
	}
}

func TestIssues_DuplicatesAndNonPositiveNumbers(t *testing.T) {
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		respond(http.StatusOK, `{"issues":[
			{"key":"AB-0","fields":{"summary":"never asked","status":{"name":"S"}}},
			{"key":"AB--4","fields":{"summary":"never asked","status":{"name":"S"}}},
			{"key":"AB-3","fields":{"summary":"three","status":{"name":"S"}}}
		],"isLast":true}`)(w, r)
	})

	issues, err := client.Issues(context.Background(), "AB", []int{9, 3, 0, -4, 3, 9, 12, 3})
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 1 {
		t.Fatalf("server received %d requests, want 1", len(requests))
	}
	if got, want := requests[0].Query.Get("jql"), "key in (AB-3, AB-9, AB-12)"; got != want {
		t.Errorf("jql = %q, want %q", got, want)
	}
	if len(issues) != 1 || issues["AB-3"].Summary != "three" {
		t.Errorf("Issues() = %v, want only AB-3", issues)
	}
}

func TestIssues_NothingToAskSendsNoRequest(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, emptyLastPage)(w, r)
	})

	for name, numbers := range map[string][]int{"nil": nil, "empty": {}, "all invalid": {0, -1, -250}} {
		issues, err := client.Issues(context.Background(), "OTACUPYR", numbers)
		if err != nil {
			t.Errorf("%s: Issues() error = %v", name, err)
		}
		if issues == nil || len(issues) != 0 {
			t.Errorf("%s: Issues() = %#v, want an empty non-nil map", name, issues)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("server received %d requests, want 0", hits.Load())
	}
}

var invalidProjectKeys = []string{
	"", ".", "..", "a/b", "A/B", "A?x", "K?x=1", "K#f", "A B", "../myself", "otacupyr", "Otacupyr",
	"A", "1ABC", "_AB", "AB-1", "ABC\n", "ABC%2F", "ÁB", "AB/",
	"AB) OR key in (SECRET", "AB, X", "AB\"", "AB'",
}

func TestIssues_InvalidProjectKeySendsNothing(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, emptyLastPage)(w, r)
	})

	for _, key := range invalidProjectKeys {
		for _, numbers := range [][]int{{1, 2}, nil} {
			issues, err := client.Issues(context.Background(), key, numbers)

			if err == nil || err.Error() != "jira: invalid project key" {
				t.Errorf("Issues(%q, %v) error = %v, want %q", key, numbers, err, "jira: invalid project key")
			}
			if issues != nil {
				t.Errorf("Issues(%q, %v) = %v, want nil", key, numbers, issues)
			}
		}
	}
	if hits.Load() != 0 {
		t.Errorf("server received %d requests, want 0", hits.Load())
	}
}

func TestIssues_StatusMapping(t *testing.T) {
	tests := []struct {
		status           int
		wantUnauthorized bool
		wantErr          string
	}{
		{status: http.StatusUnauthorized, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusForbidden, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusBadRequest, wantErr: "jira: unexpected status 400 from /rest/api/3/search/jql"},
		{status: http.StatusNotFound, wantErr: "jira: unexpected status 404 from /rest/api/3/search/jql"},
		{status: http.StatusTooManyRequests, wantErr: "jira: unexpected status 429 from /rest/api/3/search/jql"},
		{status: http.StatusInternalServerError, wantErr: "jira: unexpected status 500 from /rest/api/3/search/jql"},
		{status: http.StatusFound, wantErr: "jira: unexpected status 302 from /rest/api/3/search/jql"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			var hits atomic.Int64
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Location", "/landing")
				respond(tt.status, `{"issues":[{"key":"AB-1","fields":{"summary":"Must Not Be Used"}}],"isLast":true}`)(w, r)
			})

			issues, err := client.Issues(context.Background(), "AB", numbersUpTo(250))

			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Issues() error = %v, want %q", err, tt.wantErr)
			}
			if got := errors.Is(err, jira.ErrUnauthorized); got != tt.wantUnauthorized {
				t.Errorf("errors.Is(err, ErrUnauthorized) = %v, want %v", got, tt.wantUnauthorized)
			}
			if issues != nil {
				t.Errorf("Issues() = %v alongside an error, want nil", issues)
			}
			// The first failure ends the call: later batches are not sent.
			if hits.Load() != 1 {
				t.Errorf("server received %d requests, want 1", hits.Load())
			}
		})
	}
}

// A failure on a later page discards what earlier pages returned.
func TestIssues_FailureOnALaterPageReturnsNoIssues(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			respond(http.StatusOK, `{"issues":[{"key":"AB-1","fields":{"status":{"name":"S"}}}],"nextPageToken":"p2","isLast":false}`)(w, r)
			return
		}
		respond(http.StatusInternalServerError, `{}`)(w, r)
	})

	issues, err := client.Issues(context.Background(), "AB", []int{1, 2})

	const want = "jira: unexpected status 500 from /rest/api/3/search/jql"
	if err == nil || err.Error() != want {
		t.Fatalf("Issues() error = %v, want %q", err, want)
	}
	if issues != nil {
		t.Errorf("Issues() = %v alongside an error, want nil", issues)
	}
}

func TestIssues_MalformedBody(t *testing.T) {
	for name, body := range map[string]string{
		"not json":             "<html>login</html>",
		"empty":                "",
		"null":                 `null`,
		"array, not object":    `[]`,
		"empty object":         `{}`,
		"null issues":          `{"issues":null,"isLast":true}`,
		"issues of wrong type": `{"issues":{"key":"AB-1"},"isLast":true}`,
		"key of wrong type":    `{"issues":[{"key":1}],"isLast":true}`,
		"status of wrong type": `{"issues":[{"key":"AB-1","fields":{"status":"DONE"}}],"isLast":true}`,
		"token of wrong type":  `{"issues":[],"nextPageToken":7}`,
		"truncated":            `{"issues":[{"key":"AB-1","fields":{"summary":"x"`,
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := newJira(t, respond(http.StatusOK, body))

			issues, err := client.Issues(context.Background(), "AB", []int{1})

			const want = "jira: malformed response from /rest/api/3/search/jql"
			if err == nil || err.Error() != want {
				t.Fatalf("Issues() error = %v, want %q", err, want)
			}
			if issues != nil {
				t.Errorf("Issues() = %v alongside an error, want nil", issues)
			}
		})
	}
}

// Fields Jira may leave out or null do not make an issue malformed.
func TestIssues_MissingFieldsAreEmpty(t *testing.T) {
	client, _ := newJira(t, respond(http.StatusOK, `{"issues":[
		{"key":"AB-1"},
		{"key":"AB-2","fields":{"summary":null,"status":null,"fixVersions":null}}
	],"isLast":true}`))

	issues, err := client.Issues(context.Background(), "AB", []int{1, 2})
	if err != nil {
		t.Fatalf("Issues() error = %v", err)
	}

	for _, key := range []string{"AB-1", "AB-2"} {
		issue, ok := issues[key]
		if !ok || issue.Key != key || issue.Summary != "" || issue.Status != "" || len(issue.FixVersions) != 0 {
			t.Errorf("Issues()[%q] = %+v (present %v), want only the key", key, issue, ok)
		}
	}
}

func TestIssues_OversizedBodyIsTruncatedNotBuffered(t *testing.T) {
	// Valid JSON of 2 MiB: only the 1 MiB cap makes it fail.
	body := `{"issues":[{"key":"AB-1","fields":{"summary":"` + strings.Repeat("x", 2<<20) + `"}}],"isLast":true}`
	client, _ := newJira(t, respond(http.StatusOK, body))

	issues, err := client.Issues(context.Background(), "AB", []int{1})

	const want = "jira: malformed response from /rest/api/3/search/jql"
	if err == nil || err.Error() != want {
		t.Fatalf("Issues() error = %v, want %q", err, want)
	}
	if issues != nil {
		t.Errorf("Issues() returned issues from a truncated body")
	}
}

func TestIssues_ContextCancellationReturnsPromptly(t *testing.T) {
	release := make(chan struct{})
	client, server := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	issues, err := client.Issues(ctx, "AB", []int{1})
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Issues() error = %v, want context.Canceled", err)
	}
	if want := "jira: requesting /rest/api/3/search/jql: context canceled"; err.Error() != want {
		t.Errorf("Issues() error = %q, want %q", err.Error(), want)
	}
	assertNoRequestDetails(t, err, server.URL)
	if issues != nil {
		t.Errorf("Issues() = %v alongside an error, want nil", issues)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Issues() took %v after cancellation", elapsed)
	}
}

func TestIssues_TransportFailureNamesThePathOnly(t *testing.T) {
	client, server := newJira(t, respond(http.StatusOK, emptyLastPage))
	serverURL := server.URL
	server.Close()

	_, err := client.Issues(context.Background(), "AB", []int{1})

	if err == nil || !strings.HasPrefix(err.Error(), "jira: requesting /rest/api/3/search/jql: ") {
		t.Fatalf("Issues() error = %v, want prefix %q", err, "jira: requesting /rest/api/3/search/jql: ")
	}
	if errors.Is(err, jira.ErrUnauthorized) {
		t.Errorf("a transport failure must not look like rejected credentials")
	}
	assertNoRequestDetails(t, err, serverURL)
}

func TestVersions_RequestShapeAndParsing(t *testing.T) {
	var log searchLog
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		respond(http.StatusOK, `[
			{"id":"1","name":"Release 2026-10-21","released":true,"archived":false,"releaseDate":"2026-10-21"},
			{"id":"2","name":"Old","released":true,"archived":true,"releaseDate":"2025-01-02"},
			{"id":"3","name":"Release 2026-12-16","released":false,"archived":false},
			{"id":"4","name":"Bare"}
		]`)(w, r)
	})

	versions, err := client.Versions(context.Background(), "OTACUPYR")
	if err != nil {
		t.Fatalf("Versions() error = %v", err)
	}

	requests := log.all()
	if len(requests) != 1 {
		t.Fatalf("server received %d requests, want 1", len(requests))
	}
	wantRecorded := recorded{
		Method:      http.MethodGet,
		EscapedPath: versionsPath,
		Accept:      "application/json",
		User:        testEmail,
		Pass:        testToken,
		BasicOK:     true,
	}
	if requests[0].recorded != wantRecorded {
		t.Errorf("request = %+v, want %+v", requests[0].recorded, wantRecorded)
	}
	if len(requests[0].Query) != 0 {
		t.Errorf("query = %v, want none", requests[0].Query)
	}

	want := []jira.Version{
		{Name: "Release 2026-10-21", Released: true, ReleaseDate: "2026-10-21"},
		{Name: "Old", Released: true, Archived: true, ReleaseDate: "2025-01-02"},
		{Name: "Release 2026-12-16"},
		{Name: "Bare"},
	}
	if !reflect.DeepEqual(versions, want) {
		t.Errorf("Versions() = %+v, want %+v", versions, want)
	}
}

func TestVersions_EmptyListIsNotAnError(t *testing.T) {
	client, _ := newJira(t, respond(http.StatusOK, `[]`))

	versions, err := client.Versions(context.Background(), "OTACUPYR")
	if err != nil {
		t.Fatalf("Versions() error = %v", err)
	}
	if len(versions) != 0 {
		t.Errorf("Versions() = %+v, want none", versions)
	}
}

func TestVersions_StatusMapping(t *testing.T) {
	tests := []struct {
		status           int
		wantUnauthorized bool
		wantErr          string
	}{
		{status: http.StatusUnauthorized, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusForbidden, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusNotFound, wantErr: "jira: unexpected status 404 from /rest/api/3/project/OTACUPYR/versions"},
		{status: http.StatusInternalServerError, wantErr: "jira: unexpected status 500 from /rest/api/3/project/OTACUPYR/versions"},
		{status: http.StatusFound, wantErr: "jira: unexpected status 302 from /rest/api/3/project/OTACUPYR/versions"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "/landing")
				respond(tt.status, `[{"name":"Must Not Be Used"}]`)(w, r)
			})

			versions, err := client.Versions(context.Background(), "OTACUPYR")

			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Versions() error = %v, want %q", err, tt.wantErr)
			}
			if got := errors.Is(err, jira.ErrUnauthorized); got != tt.wantUnauthorized {
				t.Errorf("errors.Is(err, ErrUnauthorized) = %v, want %v", got, tt.wantUnauthorized)
			}
			if versions != nil {
				t.Errorf("Versions() = %+v alongside an error, want nil", versions)
			}
		})
	}
}

func TestVersions_MalformedBody(t *testing.T) {
	for name, body := range map[string]string{
		"not json":           "<html>login</html>",
		"empty":              "",
		"null":               `null`,
		"object, not array":  `{"values":[]}`,
		"name of wrong type": `[{"name":7}]`,
		"flag of wrong type": `[{"name":"x","released":"yes"}]`,
		"element not object": `["Release 1"]`,
		"truncated":          `[{"name":"Release 1"`,
		"oversized, cut off": `[{"name":"` + strings.Repeat("x", 2<<20) + `"}]`,
		"date of wrong type": `[{"name":"x","releaseDate":20261216}]`,
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := newJira(t, respond(http.StatusOK, body))

			versions, err := client.Versions(context.Background(), "OTACUPYR")

			const want = "jira: malformed response from /rest/api/3/project/OTACUPYR/versions"
			if err == nil || err.Error() != want {
				t.Fatalf("Versions() error = %v, want %q", err, want)
			}
			if versions != nil {
				t.Errorf("Versions() = %+v alongside an error, want nil", versions)
			}
		})
	}
}

func TestVersions_InvalidProjectKeySendsNothing(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, `[]`)(w, r)
	})

	for _, key := range invalidProjectKeys {
		versions, err := client.Versions(context.Background(), key)

		if err == nil || err.Error() != "jira: invalid project key" {
			t.Errorf("Versions(%q) error = %v, want %q", key, err, "jira: invalid project key")
		}
		if versions != nil {
			t.Errorf("Versions(%q) = %+v, want nil", key, versions)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("server received %d requests, want 0", hits.Load())
	}
}

func TestVersions_ContextCancellation(t *testing.T) {
	client, _ := newJira(t, respond(http.StatusOK, `[]`))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	versions, err := client.Versions(ctx, "OTACUPYR")

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Versions() error = %v, want context.Canceled", err)
	}
	if want := "jira: requesting /rest/api/3/project/OTACUPYR/versions: context canceled"; err.Error() != want {
		t.Errorf("Versions() error = %q, want %q", err.Error(), want)
	}
	if versions != nil {
		t.Errorf("Versions() = %+v alongside an error, want nil", versions)
	}
}

func day(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 0, 0, 0, 0, time.UTC)
}

func TestPickNextRelease(t *testing.T) {
	const pattern = "Release *"
	today := time.Date(2026, time.November, 26, 15, 30, 0, 0, time.UTC)

	realData := []jira.Version{
		{Name: "Release 2026-10-21", Released: true, ReleaseDate: "2026-10-21"},
		{Name: "Hotfix 2026-11-04", Released: true, ReleaseDate: "2026-11-04"},
		{Name: "Release 2026-11-18", Released: true, ReleaseDate: "2026-11-18"},
		{Name: "Release 2026-12-16"},
	}

	tests := []struct {
		name     string
		versions []jira.Version
		pattern  string
		wantOK   bool
		wantName string
		wantDate time.Time // zero means unknown
	}{
		{name: "real data: date parsed from the name", versions: realData, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "unreleased version not matching the pattern is ignored",
			versions: append([]jira.Version{{Name: "Hotfix 2026-12-01"}}, realData...), pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "only a non-matching unreleased version", versions: []jira.Version{{Name: "Hotfix 2026-12-01"}}, pattern: pattern},
		{name: "archived is ignored",
			versions: []jira.Version{{Name: "Release 2026-12-02", Archived: true}, {Name: "Release 2026-12-16"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "released is ignored even when in the future",
			versions: []jira.Version{{Name: "Release 2026-12-02", Released: true}}, pattern: pattern},
		{name: "two future candidates: the earliest, whatever the order",
			versions: []jira.Version{{Name: "Release 2027-01-13"}, {Name: "Release 2026-12-16"}, {Name: "Release 2026-12-30"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "same date: the first in input order",
			versions: []jira.Version{{Name: "Release 2026-12-16 b"}, {Name: "Release 2026-12-16 a"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16 b", wantDate: day(2026, 12, 16)},
		{name: "a candidate dated today is chosen",
			versions: []jira.Version{{Name: "Release 2026-12-16"}, {Name: "Release 2026-11-26"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-11-26", wantDate: day(2026, 11, 26)},
		{name: "a candidate dated yesterday is not chosen",
			versions: []jira.Version{{Name: "Release 2026-11-25"}}, pattern: pattern},
		{name: "yesterday is skipped for a later one",
			versions: []jira.Version{{Name: "Release 2026-11-25"}, {Name: "Release 2026-12-16"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "only dateless candidates: the first in order, no date",
			versions: []jira.Version{{Name: "Release Navidad"}, {Name: "Release Verano"}}, pattern: pattern,
			wantOK: true, wantName: "Release Navidad"},
		{name: "a dated future candidate beats an earlier dateless one",
			versions: []jira.Version{{Name: "Release Navidad"}, {Name: "Release 2026-12-16"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "past dated and dateless: the dateless one, never the past one",
			versions: []jira.Version{{Name: "Release 2026-11-01"}, {Name: "Release Navidad"}}, pattern: pattern,
			wantOK: true, wantName: "Release Navidad"},
		{name: "no versions", versions: nil, pattern: pattern},
		{name: "releaseDate wins over the name",
			versions: []jira.Version{{Name: "Release 2026-12-16", ReleaseDate: "2026-12-18"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 18)},
		{name: "a past releaseDate wins over a future date in the name",
			versions: []jira.Version{{Name: "Release 2026-12-16", ReleaseDate: "2026-11-01"}}, pattern: pattern},
		{name: "an unusable releaseDate falls back to the name",
			versions: []jira.Version{{Name: "Release 2026-12-16", ReleaseDate: "16/12/2026"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-12-16", wantDate: day(2026, 12, 16)},
		{name: "invalid glob matches nothing", versions: realData, pattern: "Release [a-"},
		{name: "an impossible date in the name counts as dateless",
			versions: []jira.Version{{Name: "Release 2026-13-45"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-13-45"},
		{name: "the first date in the name that is a real date",
			versions: []jira.Version{{Name: "Release 2026-13-45 2026-12-16 2027-01-01"}}, pattern: pattern,
			wantOK: true, wantName: "Release 2026-13-45 2026-12-16 2027-01-01", wantDate: day(2026, 12, 16)},
		{name: "another pattern",
			versions: append([]jira.Version{{Name: "Hotfix 2026-12-01"}}, realData...), pattern: "Hotfix *",
			wantOK: true, wantName: "Hotfix 2026-12-01", wantDate: day(2026, 12, 1)},
		{name: "the glob covers the whole name",
			versions: []jira.Version{{Name: "Pre Release 2026-12-16"}}, pattern: pattern},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := append([]jira.Version(nil), tt.versions...)

			next, ok := jira.PickNextRelease(tt.versions, tt.pattern, today)

			if ok != tt.wantOK {
				t.Fatalf("PickNextRelease() ok = %v (next %+v), want %v", ok, next, tt.wantOK)
			}
			if next.Name != tt.wantName {
				t.Errorf("PickNextRelease() name = %q, want %q", next.Name, tt.wantName)
			}
			if tt.wantDate.IsZero() != next.Date.IsZero() || !next.Date.Equal(tt.wantDate) {
				t.Errorf("PickNextRelease() date = %v, want %v", next.Date, tt.wantDate)
			}
			if !reflect.DeepEqual(tt.versions, before) {
				t.Errorf("PickNextRelease() changed its input")
			}
		})
	}
}

// Dates are calendar dates in today's location; the time of day is ignored.
func TestPickNextRelease_ComparesCalendarDatesInTodaysLocation(t *testing.T) {
	madrid := time.FixedZone("CET", 3600)
	versions := []jira.Version{{Name: "Release 2026-11-26"}}

	for name, today := range map[string]time.Time{
		"last second of the day":  time.Date(2026, time.November, 26, 23, 59, 59, 0, madrid),
		"first second of the day": time.Date(2026, time.November, 26, 0, 0, 1, 0, madrid),
	} {
		next, ok := jira.PickNextRelease(versions, "Release *", today)
		if !ok || next.Name != "Release 2026-11-26" {
			t.Errorf("%s: PickNextRelease() = %+v, %v, want today's release", name, next, ok)
		}
		if y, m, d := next.Date.Date(); y != 2026 || m != time.November || d != 26 {
			t.Errorf("%s: date = %v, want 2026-11-26", name, next.Date)
		}
	}

	// 00:30 on the 27th in Madrid is still the 26th in UTC: the location of
	// today decides, so the release of the 26th is already past.
	if next, ok := jira.PickNextRelease(versions, "Release *", time.Date(2026, time.November, 27, 0, 30, 0, 0, madrid)); ok {
		t.Errorf("PickNextRelease() = %+v, want none the day after", next)
	}
}

// assertNoRequestDetails fails when err shows the query string, the URL or
// the requested keys. (A dial error may still name the host and port: that
// is the network address, not the request.)
func assertNoRequestDetails(t *testing.T, err error, serverURL string) {
	t.Helper()
	for _, text := range renderings(err) {
		for _, detail := range []string{"?", "jql=", "key in", "key+in", "maxResults", "https://", serverURL, "AB-1", "OTACUPYR-7"} {
			if strings.Contains(text, detail) {
				t.Errorf("error shows request detail %q: %s", detail, text)
			}
		}
	}
}

// renderings is every way an error is usually rendered, including its chain.
func renderings(err error) []string {
	rendered := []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)}
	for unwrapped := errors.Unwrap(err); unwrapped != nil; unwrapped = errors.Unwrap(unwrapped) {
		rendered = append(rendered, unwrapped.Error(), fmt.Sprintf("%#v", unwrapped))
	}
	return rendered
}

// The no-leak guarantee of TestClient_NoErrorLeaksTheCredentials, for Issues
// and Versions on every failure path — even when the server reflects the
// Authorization header back.
func TestSearch_NoErrorLeaksTheCredentials(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte(testEmail + ":" + testToken))
	forbidden := []string{testToken, "Authorization", "authorization", basic, base64.URLEncoding.EncodeToString([]byte(testEmail + ":" + testToken))}

	reflectAuth := func(status int, format string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			w.Header().Set("X-Reflected", auth)
			w.Header().Set("Location", "/landing?auth="+basic)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, format, auth, testToken)
		}
	}
	quoted := func(s string) string {
		encoded, _ := json.Marshal(s)
		return string(encoded)
	}

	both := func(client *jira.Client, ctx context.Context) []error {
		_, errIssues := client.Issues(ctx, "OTACUPYR", []int{7})
		_, errVersions := client.Versions(ctx, "OTACUPYR")
		return []error{errIssues, errVersions}
	}
	fixed := func(status int, format string) func(t *testing.T) []error {
		return func(t *testing.T) []error {
			client, _ := newJira(t, reflectAuth(status, format))
			return both(client, context.Background())
		}
	}

	scenarios := []struct {
		name string
		errs func(t *testing.T) []error
	}{
		{name: "unauthorized", errs: fixed(http.StatusUnauthorized, `{"errorMessages":["Authorization %s failed for %s"]}`)},
		{name: "forbidden", errs: fixed(http.StatusForbidden, `{"errorMessages":["Authorization %s failed for %s"]}`)},
		{name: "not found", errs: fixed(http.StatusNotFound, `Authorization: %s token %s`)},
		{name: "unexpected status", errs: fixed(http.StatusInternalServerError, `Authorization: %s token %s`)},
		{name: "redirect", errs: fixed(http.StatusFound, `Authorization: %s token %s`)},
		{name: "malformed json", errs: fixed(http.StatusOK, `Authorization: %s token %s`)},
		{name: "json of the wrong type", errs: fixed(http.StatusOK, `{"issues":"Authorization %s","nextPageToken":{"t":"%s"}}`)},
		{name: "json with the wrong element type", errs: fixed(http.StatusOK, `[{"name":["Authorization %s"],"key":{"t":"%s"}}]`)},
		{name: "never-ending search", errs: func(t *testing.T) []error {
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				auth := r.Header.Get("Authorization")
				respond(http.StatusOK, `{"issues":[{"key":"OTACUPYR-7","fields":{"summary":`+quoted("Authorization "+auth+" "+testToken)+`}}],"nextPageToken":`+quoted(auth)+`,"isLast":false}`)(w, r)
			})
			_, err := client.Issues(context.Background(), "OTACUPYR", []int{7})
			return []error{err}
		}},
		{name: "failure on a later page", errs: func(t *testing.T) []error {
			var hits atomic.Int64
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					respond(http.StatusOK, `{"issues":[],"nextPageToken":`+quoted(r.Header.Get("Authorization"))+`,"isLast":false}`)(w, r)
					return
				}
				reflectAuth(http.StatusInternalServerError, `Authorization: %s token %s`)(w, r)
			})
			_, err := client.Issues(context.Background(), "OTACUPYR", []int{7})
			return []error{err}
		}},
		{name: "invalid project key", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflectAuth(http.StatusOK, `%s %s`))
			_, errIssues := client.Issues(context.Background(), testToken, []int{7})
			_, errVersions := client.Versions(context.Background(), "Authorization")
			return []error{errIssues, errVersions}
		}},
		{name: "transport failure", errs: func(t *testing.T) []error {
			client, server := newJira(t, reflectAuth(http.StatusOK, `%s %s`))
			server.Close()
			return both(client, context.Background())
		}},
		{name: "context cancelled", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflectAuth(http.StatusOK, `%s %s`))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return both(client, ctx)
		}},
		{name: "context deadline", errs: func(t *testing.T) []error {
			release := make(chan struct{})
			client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-release:
				}
			})
			t.Cleanup(func() { close(release) })
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			t.Cleanup(cancel)
			return both(client, ctx)
		}},
		{name: "untrusted certificate", errs: func(t *testing.T) []error {
			server := httptest.NewTLSServer(reflectAuth(http.StatusOK, `%s %s`))
			t.Cleanup(server.Close)
			client, err := jira.NewClient(server.URL, testCreds, nil)
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			return both(client, context.Background())
		}},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			for i, err := range sc.errs(t) {
				if err == nil {
					t.Errorf("call %d: error = nil, the scenario must fail", i)
					continue
				}
				for _, text := range renderings(err) {
					for _, secret := range forbidden {
						if strings.Contains(text, secret) {
							t.Errorf("call %d: error leaks %q: %s", i, secret, text)
						}
					}
					// Nor the request itself: no query string, no URL.
					for _, detail := range []string{"?", "jql=", "key in", "key+in", "https://", "OTACUPYR-7"} {
						if strings.Contains(text, detail) {
							t.Errorf("call %d: error shows request detail %q: %s", i, detail, text)
						}
					}
				}
			}
		})
	}
}
