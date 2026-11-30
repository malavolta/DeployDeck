package jira_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/jira"
)

var testCreds = jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceKeyring}

// recorded is what the fake Jira saw of one request.
type recorded struct {
	Method      string
	EscapedPath string
	Accept      string
	User, Pass  string
	BasicOK     bool
}

func record(r *http.Request) recorded {
	user, pass, ok := r.BasicAuth()
	return recorded{
		Method:      r.Method,
		EscapedPath: r.URL.EscapedPath(),
		Accept:      r.Header.Get("Accept"),
		User:        user,
		Pass:        pass,
		BasicOK:     ok,
	}
}

// newJira starts a TLS test server and a Client talking to it through the
// server's own http.Client (which trusts the test certificate).
func newJira(t *testing.T, handler http.HandlerFunc) (*jira.Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)

	client, err := jira.NewClient(server.URL, testCreds, server.Client())
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return client, server
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestNewClient_RejectsAnythingButHTTPSWithAHost(t *testing.T) {
	const want = "jira: server must be an https URL"

	for _, server := range []string{
		"http://x.atlassian.net",
		"https://",
		"https:///rest",
		"x.atlassian.net",
		"ftp://x.atlassian.net",
		"",
		"https://user:pw@x.atlassian.net",
		"https://x.atlassian.net:notaport",
		"https:x.atlassian.net",
	} {
		t.Run(server, func(t *testing.T) {
			client, err := jira.NewClient(server, testCreds, nil)

			if err == nil || err.Error() != want {
				t.Fatalf("NewClient() error = %v, want %q", err, want)
			}
			if client != nil {
				t.Errorf("NewClient() returned a client alongside an error")
			}
		})
	}
}

func TestNewClient_AcceptsHTTPS(t *testing.T) {
	for _, server := range []string{"https://x.atlassian.net", "https://x.atlassian.net/", "https://x.atlassian.net:8443"} {
		client, err := jira.NewClient(server, testCreds, nil)
		if err != nil || client == nil {
			t.Errorf("NewClient(%q) = %v, %v, want a client", server, client, err)
		}
	}
}

func TestNewClient_DoesNotMutateTheCallersHTTPClient(t *testing.T) {
	server := httptest.NewTLSServer(respond(http.StatusOK, `{}`))
	t.Cleanup(server.Close)

	supplied := server.Client()
	transport, timeout, jar := supplied.Transport, supplied.Timeout, supplied.Jar
	if supplied.CheckRedirect != nil {
		t.Fatalf("precondition: test client already has a CheckRedirect")
	}

	if _, err := jira.NewClient(server.URL, testCreds, supplied); err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	if supplied.CheckRedirect != nil {
		t.Errorf("NewClient() set CheckRedirect on the caller's http.Client")
	}
	if supplied.Transport != transport || supplied.Timeout != timeout || supplied.Jar != jar {
		t.Errorf("NewClient() mutated the caller's http.Client")
	}
}

func TestMyself_RequestShapeAndSuccess(t *testing.T) {
	var got recorded
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		got = record(r)
		respond(http.StatusOK, `{"accountId":"5b10ac8d82e05b22cc7d4ef5","displayName":"Nombre Apellido","emailAddress":"usuario@example.com"}`)(w, r)
	})

	user, err := client.Myself(context.Background())
	if err != nil {
		t.Fatalf("Myself() error = %v", err)
	}

	if want := (jira.User{AccountID: "5b10ac8d82e05b22cc7d4ef5", DisplayName: "Nombre Apellido"}); user != want {
		t.Errorf("Myself() = %+v, want %+v", user, want)
	}
	want := recorded{
		Method:      http.MethodGet,
		EscapedPath: "/rest/api/3/myself",
		Accept:      "application/json",
		User:        testEmail,
		Pass:        testToken,
		BasicOK:     true,
	}
	if got != want {
		t.Errorf("request = %+v, want %+v", got, want)
	}
}

func TestMyself_StatusMapping(t *testing.T) {
	tests := []struct {
		status           int
		wantUnauthorized bool
		wantErr          string
	}{
		{status: http.StatusUnauthorized, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusForbidden, wantUnauthorized: true, wantErr: "jira: credentials rejected"},
		{status: http.StatusNotFound, wantErr: "jira: unexpected status 404 from /rest/api/3/myself"},
		{status: http.StatusInternalServerError, wantErr: "jira: unexpected status 500 from /rest/api/3/myself"},
		{status: http.StatusNoContent, wantErr: "jira: unexpected status 204 from /rest/api/3/myself"},
		{status: http.StatusTooManyRequests, wantErr: "jira: unexpected status 429 from /rest/api/3/myself"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			client, _ := newJira(t, respond(tt.status, `{"accountId":"x","displayName":"Must Not Be Used"}`))

			user, err := client.Myself(context.Background())

			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Myself() error = %v, want %q", err, tt.wantErr)
			}
			if got := errors.Is(err, jira.ErrUnauthorized); got != tt.wantUnauthorized {
				t.Errorf("errors.Is(err, ErrUnauthorized) = %v, want %v", got, tt.wantUnauthorized)
			}
			if user != (jira.User{}) {
				t.Errorf("Myself() = %+v, want zero User", user)
			}
		})
	}
}

func TestMyself_MalformedBody(t *testing.T) {
	for name, body := range map[string]string{
		"not json":   "<html>login</html>",
		"empty":      "",
		"wrong type": `{"accountId":123,"displayName":["x"]}`,
		// S5: a 200 is only an identity when it carries an accountId.
		"empty object":        `{}`,
		"null":                `null`,
		"no accountId":        `{"displayName":"x"}`,
		"empty accountId":     `{"accountId":"","displayName":"x"}`,
		"null accountId":      `{"accountId":null,"displayName":"x"}`,
		"array, not object":   `[]`,
		"accountId elsewhere": `{"user":{"accountId":"abc"},"displayName":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := newJira(t, respond(http.StatusOK, body))

			user, err := client.Myself(context.Background())

			const want = "jira: malformed response from /rest/api/3/myself"
			if err == nil || err.Error() != want {
				t.Fatalf("Myself() error = %v, want %q", err, want)
			}
			if user != (jira.User{}) {
				t.Errorf("Myself() = %+v, want zero User", user)
			}
		})
	}
}

func TestProjectVisible_RequestShapeAndSuccess(t *testing.T) {
	var got recorded
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		got = record(r)
		respond(http.StatusOK, `{"key":"OTACUPYR"}`)(w, r)
	})

	visible, err := client.ProjectVisible(context.Background(), "OTACUPYR")
	if err != nil {
		t.Fatalf("ProjectVisible() error = %v", err)
	}

	if !visible {
		t.Errorf("ProjectVisible() = false, want true")
	}
	want := recorded{
		Method:      http.MethodGet,
		EscapedPath: "/rest/api/3/project/OTACUPYR",
		Accept:      "application/json",
		User:        testEmail,
		Pass:        testToken,
		BasicOK:     true,
	}
	if got != want {
		t.Errorf("request = %+v, want %+v", got, want)
	}
}

func TestProjectVisible_StatusMapping(t *testing.T) {
	tests := []struct {
		status  int
		want    bool
		wantErr string
	}{
		{status: http.StatusOK, want: true},
		{status: http.StatusNotFound, want: false},
		{status: http.StatusUnauthorized, wantErr: "jira: unexpected status 401 from /rest/api/3/project/OTACUPYR"},
		{status: http.StatusForbidden, wantErr: "jira: unexpected status 403 from /rest/api/3/project/OTACUPYR"},
		{status: http.StatusInternalServerError, wantErr: "jira: unexpected status 500 from /rest/api/3/project/OTACUPYR"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			client, _ := newJira(t, respond(tt.status, `{}`))

			visible, err := client.ProjectVisible(context.Background(), "OTACUPYR")

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ProjectVisible() error = %v, want nil", err)
				}
			} else if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("ProjectVisible() error = %v, want %q", err, tt.wantErr)
			}
			if visible != tt.want {
				t.Errorf("ProjectVisible() = %v, want %v", visible, tt.want)
			}
		})
	}
}

// S5: the client itself refuses anything that is not a project key, so a
// key can never reshape the request path, and sends no request for it.
func TestProjectVisible_InvalidKeySendsNothing(t *testing.T) {
	var hits atomic.Int64
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond(http.StatusOK, `[]`)(w, r)
	})

	for _, key := range []string{
		"", ".", "..", "a/b", "A/B", "A?x", "K?x=1", "K#f", "A B", "../myself", "otacupyr", "Otacupyr",
		"A", "1ABC", "_AB", "AB-1", "ABC\n", "ABC%2F", "ÁB", "AB/",
	} {
		visible, err := client.ProjectVisible(context.Background(), key)

		if err == nil || err.Error() != "jira: invalid project key" {
			t.Errorf("ProjectVisible(%q) error = %v, want %q", key, err, "jira: invalid project key")
		}
		if visible {
			t.Errorf("ProjectVisible(%q) = true, want false", key)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("server received %d requests, want 0", hits.Load())
	}
}

// Keys of the S2 shape are sent verbatim as the last path segment.
func TestProjectVisible_ValidKeysAreRequested(t *testing.T) {
	var paths []string
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath()+"|"+r.URL.RawQuery)
		respond(http.StatusNotFound, `{}`)(w, r)
	})

	for _, key := range []string{"AB", "AB_1", "OTACUPYR"} {
		if _, err := client.ProjectVisible(context.Background(), key); err != nil {
			t.Fatalf("ProjectVisible(%q) error = %v", key, err)
		}
	}

	want := []string{"/rest/api/3/project/AB|", "/rest/api/3/project/AB_1|", "/rest/api/3/project/OTACUPYR|"}
	if strings.Join(paths, "\n") != strings.Join(want, "\n") {
		t.Errorf("request paths =\n%s\nwant\n%s", strings.Join(paths, "\n"), strings.Join(want, "\n"))
	}
}

func TestClient_DoesNotFollowRedirects(t *testing.T) {
	var landingHits, apiHits atomic.Int64
	var landingSawAuth atomic.Bool
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landing" {
			landingHits.Add(1)
			if r.Header.Get("Authorization") != "" {
				landingSawAuth.Store(true)
			}
			respond(http.StatusOK, `{"accountId":"evil","displayName":"Redirect Target"}`)(w, r)
			return
		}
		apiHits.Add(1)
		http.Redirect(w, r, "/landing", http.StatusFound)
	})

	user, err := client.Myself(context.Background())

	const want = "jira: unexpected status 302 from /rest/api/3/myself"
	if err == nil || err.Error() != want {
		t.Fatalf("Myself() error = %v, want %q", err, want)
	}
	if user != (jira.User{}) {
		t.Errorf("Myself() = %+v, want zero User", user)
	}

	visible, err := client.ProjectVisible(context.Background(), "OTACUPYR")
	const wantProject = "jira: unexpected status 302 from /rest/api/3/project/OTACUPYR"
	if err == nil || err.Error() != wantProject {
		t.Fatalf("ProjectVisible() error = %v, want %q", err, wantProject)
	}
	if visible {
		t.Errorf("ProjectVisible() = true, want false")
	}

	if apiHits.Load() != 2 {
		t.Errorf("API received %d requests, want 2", apiHits.Load())
	}
	if landingHits.Load() != 0 || landingSawAuth.Load() {
		t.Errorf("redirect target received %d requests, want 0", landingHits.Load())
	}
}

func TestClient_OversizedBodyIsTruncatedNotBuffered(t *testing.T) {
	// A syntactically valid 2 MiB JSON document: reading it whole would
	// succeed, so the pinned failure proves the 1 MiB cap is what stops it.
	const padding = 2 << 20
	body := `{"accountId":"a","displayName":"` + strings.Repeat("x", padding) + `"}`
	client, _ := newJira(t, respond(http.StatusOK, body))

	done := make(chan struct{})
	var user jira.User
	var err error
	go func() {
		defer close(done)
		user, err = client.Myself(context.Background())
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Myself() hung on an oversized body")
	}

	const want = "jira: malformed response from /rest/api/3/myself"
	if err == nil || err.Error() != want {
		t.Fatalf("Myself() error = %v, want %q", err, want)
	}
	if user != (jira.User{}) {
		t.Errorf("Myself() returned a non-zero User from a truncated body")
	}
}

func TestClient_BodyJustUnderTheLimitIsRead(t *testing.T) {
	prefix, suffix := `{"accountId":"a","displayName":"`, `"}`
	name := strings.Repeat("x", (1<<20)-len(prefix)-len(suffix))
	client, _ := newJira(t, respond(http.StatusOK, prefix+name+suffix))

	user, err := client.Myself(context.Background())
	if err != nil {
		t.Fatalf("Myself() error = %v", err)
	}
	if user.DisplayName != name {
		t.Errorf("Myself() display name has %d bytes, want %d", len(user.DisplayName), len(name))
	}
}

func TestClient_ContextCancellationReturnsPromptly(t *testing.T) {
	release := make(chan struct{})
	client, _ := newJira(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	_, err := client.Myself(ctx)
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Myself() error = %v, want context.Canceled", err)
	}
	if !strings.HasPrefix(err.Error(), "jira: requesting /rest/api/3/myself: ") {
		t.Errorf("Myself() error = %q, want prefix %q", err.Error(), "jira: requesting /rest/api/3/myself: ")
	}
	if elapsed > 5*time.Second {
		t.Errorf("Myself() took %v after cancellation", elapsed)
	}
}

func TestClient_TransportFailureIsWrappedWithThePath(t *testing.T) {
	client, server := newJira(t, respond(http.StatusOK, `{}`))
	server.Close()

	_, err := client.Myself(context.Background())

	if err == nil || !strings.HasPrefix(err.Error(), "jira: requesting /rest/api/3/myself: ") {
		t.Fatalf("Myself() error = %v, want prefix %q", err, "jira: requesting /rest/api/3/myself: ")
	}
	if errors.Is(err, jira.ErrUnauthorized) {
		t.Errorf("a transport failure must not look like rejected credentials")
	}

	visible, err := client.ProjectVisible(context.Background(), "OTACUPYR")
	if err == nil || !strings.HasPrefix(err.Error(), "jira: requesting /rest/api/3/project/OTACUPYR: ") {
		t.Fatalf("ProjectVisible() error = %v, want prefix %q", err, "jira: requesting /rest/api/3/project/OTACUPYR: ")
	}
	if visible {
		t.Errorf("ProjectVisible() = true on a transport failure")
	}
}

// S5: no error returned by the client contains the token, the Authorization
// header, or the Basic payload — even when the server reflects them back.
func TestClient_NoErrorLeaksTheCredentials(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte(testEmail + ":" + testToken))
	forbidden := []string{testToken, "Authorization", "authorization", basic, base64.URLEncoding.EncodeToString([]byte(testEmail + ":" + testToken))}

	// reflect answers with the request's own Authorization header in the
	// body and in a response header: the worst case for an error message.
	reflect := func(status int, format string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			w.Header().Set("X-Reflected", auth)
			w.Header().Set("Location", "/landing?auth="+basic)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, format, auth, testToken)
		}
	}

	type scenario struct {
		name string
		errs func(t *testing.T) []error
	}
	both := func(client *jira.Client, ctx context.Context) []error {
		_, errMyself := client.Myself(ctx)
		_, errProject := client.ProjectVisible(ctx, "OTACUPYR")
		return []error{errMyself, errProject}
	}

	scenarios := []scenario{
		{name: "unauthorized", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusUnauthorized, `{"errorMessages":["Authorization %s failed for %s"]}`))
			return both(client, context.Background())
		}},
		{name: "forbidden", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusForbidden, `{"errorMessages":["Authorization %s failed for %s"]}`))
			return both(client, context.Background())
		}},
		{name: "unexpected status", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusInternalServerError, `Authorization: %s token %s`))
			return both(client, context.Background())
		}},
		{name: "redirect", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusFound, `Authorization: %s token %s`))
			return both(client, context.Background())
		}},
		{name: "malformed json", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusOK, `Authorization: %s token %s`))
			_, err := client.Myself(context.Background())
			return []error{err}
		}},
		{name: "json of the wrong type", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusOK, `{"accountId":["Authorization %s"],"displayName":{"t":"%s"}}`))
			_, err := client.Myself(context.Background())
			return []error{err}
		}},
		{name: "transport failure", errs: func(t *testing.T) []error {
			client, server := newJira(t, reflect(http.StatusOK, `%s %s`))
			server.Close()
			return both(client, context.Background())
		}},
		{name: "context cancelled", errs: func(t *testing.T) []error {
			client, _ := newJira(t, reflect(http.StatusOK, `%s %s`))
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
			server := httptest.NewTLSServer(reflect(http.StatusOK, `%s %s`))
			t.Cleanup(server.Close)
			// nil http.Client: the default one does not trust the test CA.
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
				// Every way an error is usually rendered, including its chain.
				rendered := []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)}
				for unwrapped := errors.Unwrap(err); unwrapped != nil; unwrapped = errors.Unwrap(unwrapped) {
					rendered = append(rendered, unwrapped.Error(), fmt.Sprintf("%#v", unwrapped))
				}
				for _, text := range rendered {
					for _, secret := range forbidden {
						if strings.Contains(text, secret) {
							t.Errorf("call %d: error leaks %q: %s", i, secret, text)
						}
					}
				}
			}
		})
	}
}

func TestClient_FormattingDoesNotLeakTheToken(t *testing.T) {
	client, err := jira.NewClient("https://giss.atlassian.net", testCreds, nil)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	basic := base64.StdEncoding.EncodeToString([]byte(testEmail + ":" + testToken))

	for _, verb := range []string{"%v", "%+v", "%s", "%#v", "%q", "%d", "%x"} {
		for name, value := range map[string]any{"pointer": client, "value": *client} {
			got := fmt.Sprintf(verb, value)
			if strings.Contains(got, testToken) || strings.Contains(got, basic) || strings.Contains(got, fmt.Sprintf("%x", testToken)) {
				t.Errorf("Sprintf(%q, %s) leaks the token: %s", verb, name, got)
			}
		}
	}
	if got, want := fmt.Sprintf("%v", client), "jira.Client{https://giss.atlassian.net}"; got != want {
		t.Errorf("Sprintf(%%v) = %q, want %q", got, want)
	}
}
