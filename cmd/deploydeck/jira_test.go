package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/secret"
)

// Fixture identity. The token is a made-up value shaped like an Atlassian
// API token; it exists nowhere outside this file.
const (
	jiraTestEmail   = "usuario@example.com"
	jiraTestToken   = "ATATT3xFfGF0fixtureTokenThatIsNotReal_0123456789-abcdefXYZ=1A2B3C4D"
	jiraTestName    = "Nombre Apellido"
	jiraTestProject = "OTACUPYR"
)

// jiraFake is a TLS test server standing in for Jira Cloud. It records the
// path of every request it receives.
type jiraFake struct {
	srv *httptest.Server

	mu            sync.Mutex
	paths         []string
	lastUser      string
	lastPass      string
	myselfStatus  int
	projectStatus int
	// echo selects a hostile behaviour: "raw" answers the identity call with
	// the request's Authorization header as the whole body, "name" answers
	// it with valid JSON whose displayName IS that header.
	echo string
}

func newJiraFake(t *testing.T) *jiraFake {
	t.Helper()
	f := &jiraFake{myselfStatus: http.StatusOK, projectStatus: http.StatusOK}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *jiraFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	myselfStatus, projectStatus, echo := f.myselfStatus, f.projectStatus, f.echo
	f.mu.Unlock()

	user, pass, ok := r.BasicAuth()
	f.mu.Lock()
	f.lastUser, f.lastPass = user, pass
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	switch {
	case r.URL.Path == "/rest/api/3/myself":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(myselfStatus)
		switch echo {
		case "raw":
			_, _ = io.WriteString(w, r.Header.Get("Authorization"))
		case "name":
			_, _ = fmt.Fprintf(w, `{"accountId":"abc","displayName":%q}`, r.Header.Get("Authorization"))
		default:
			_, _ = fmt.Fprintf(w, `{"accountId":"abc","displayName":%q}`, jiraTestName)
		}
	case strings.HasPrefix(r.URL.Path, "/rest/api/3/project/"):
		w.WriteHeader(projectStatus)
		_, _ = io.WriteString(w, r.Header.Get("Authorization"))
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func (f *jiraFake) host() string { return strings.TrimPrefix(f.srv.URL, "https://") }

func (f *jiraFake) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

// writeJiraConfig writes a deploydeck.yaml into a fresh temp dir. An empty
// server omits the whole jira section; an empty project omits that key.
func writeJiraConfig(t *testing.T, server, project string) string {
	t.Helper()
	dir := t.TempDir()
	body := "runs:\n  keepLast: 5\n"
	if server != "" {
		body += "jira:\n  server: " + server + "\n"
		if project != "" {
			body += "  project: " + project + "\n"
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "deploydeck.yaml"), []byte(body), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}
	return dir
}

// failingStore is a credential store with no backend: nothing is found and
// every write fails. With echoValue its Set error quotes the value it was
// asked to store, as a careless backend could.
type failingStore struct{ echoValue bool }

func (failingStore) Get(string, string) (string, error) { return "", secret.ErrNotFound }
func (s failingStore) Set(_, _, value string) error {
	if s.echoValue {
		return fmt.Errorf("backend refused %s", value)
	}
	return errors.New("no credential store available")
}
func (failingStore) Delete(string, string) error { return errors.New("no credential store available") }

// plainJSONEchoStore refuses every write with an error that re-encodes the
// token of the value it was given the way a backend with HTML escaping
// turned off would (`&` and `<` verbatim, `"` and `\` escaped), followed by
// the base64 of e-mail:token.
type plainJSONEchoStore struct{}

func (plainJSONEchoStore) Get(string, string) (string, error) { return "", secret.ErrNotFound }
func (plainJSONEchoStore) Set(_, _, value string) error {
	var entry struct{ Email, Token string }
	if err := json.Unmarshal([]byte(value), &entry); err != nil {
		return errors.New("unexpected value")
	}
	var plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(entry.Token)
	basic := base64.StdEncoding.EncodeToString([]byte(entry.Email + ":" + entry.Token))
	return fmt.Errorf("backend refused %s %s", strings.TrimSpace(plain.String()), basic)
}
func (plainJSONEchoStore) Delete(string, string) error { return secret.ErrNotFound }

// jiraRun is one execution of a jira command core with fully fake
// collaborators.
type jiraRun struct {
	fake    *jiraFake
	dir     string
	store   secret.Store
	env     map[string]string
	in      string
	isTTY   bool
	secret  string
	prompts []string
	// lastIn is the standard-input reader handed to the last command, so a
	// test can prove how much of it was consumed.
	lastIn *strings.Reader

	stdout, stderr bytes.Buffer
}

func newJiraRun(t *testing.T, project string) *jiraRun {
	t.Helper()
	fake := newJiraFake(t)
	return &jiraRun{
		fake:  fake,
		dir:   writeJiraConfig(t, fake.srv.URL, project),
		store: secret.NewMemory(),
		env:   map[string]string{},
	}
}

// setEnvCredentials sets the three environment variables of S4, bound to
// the fake server's host.
func (r *jiraRun) setEnvCredentials(email, token string) {
	r.env[jira.EnvHost] = r.fake.host()
	r.env[jira.EnvEmail] = email
	r.env[jira.EnvToken] = token
}

func (r *jiraRun) deps() jiraDeps {
	r.lastIn = strings.NewReader(r.in)
	return jiraDeps{
		Store:      r.store,
		Getenv:     func(key string) string { return r.env[key] },
		HTTPClient: r.fake.srv.Client(),
		In:         r.lastIn,
		IsTerminal: func() bool { return r.isTTY },
		ReadSecret: func(prompt string) (string, error) {
			r.prompts = append(r.prompts, prompt)
			return r.secret, nil
		},
	}
}

// assertNoLeak fails when the token, or the Basic credential built from it,
// shows up in anything a command produced.
func assertNoLeak(t *testing.T, stdout, stderr string, err error) {
	t.Helper()
	basic := base64.StdEncoding.EncodeToString([]byte(jiraTestEmail + ":" + jiraTestToken))
	outputs := map[string]string{"stdout": stdout, "stderr": stderr}
	if err != nil {
		outputs["error"] = err.Error()
		outputs["error %+v"] = fmt.Sprintf("%+v", err)
		outputs["error %#v"] = fmt.Sprintf("%#v", err)
	}
	for name, text := range outputs {
		if strings.Contains(text, jiraTestToken) {
			t.Errorf("%s contains the token:\n%s", name, text)
		}
		if strings.Contains(text, basic) {
			t.Errorf("%s contains the base64 of email:token:\n%s", name, text)
		}
	}
}

// login runs runJiraLogin and ALWAYS applies the leak assertion, so every
// login test doubles as a leak test for its path.
func (r *jiraRun) login(t *testing.T, opts jiraLoginOptions) error {
	t.Helper()
	err := runJiraLogin(context.Background(), &r.stdout, &r.stderr, r.dir, r.deps(), opts)
	assertNoLeak(t, r.stdout.String(), r.stderr.String(), err)
	return err
}

func (r *jiraRun) status(t *testing.T) error {
	t.Helper()
	err := runJiraStatus(context.Background(), &r.stdout, r.dir, r.deps())
	assertNoLeak(t, r.stdout.String(), r.stderr.String(), err)
	return err
}

func (r *jiraRun) stdinLogin(t *testing.T) error {
	t.Helper()
	r.in = jiraTestToken + "\n"
	return r.login(t, jiraLoginOptions{Email: jiraTestEmail, EmailSet: true, TokenStdin: true})
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", want)
	}
	if err.Error() != want {
		t.Fatalf("error mismatch\n got: %s\nwant: %s", err.Error(), want)
	}
}

func wantText(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s mismatch\n got: %q\nwant: %q", name, got, want)
	}
}

// storedEntry reads the credential-store entry of the fake server.
func (r *jiraRun) storedEntry() (string, error) {
	return r.store.Get("deploydeck-jira", r.fake.host())
}

func (r *jiraRun) wantStoreEmpty(t *testing.T) {
	t.Helper()
	if value, err := r.storedEntry(); !errors.Is(err, secret.ErrNotFound) {
		t.Fatalf("the store must stay empty, got value of %d bytes, err %v", len(value), err)
	}
}

func loginSuccessOutput(server string, withProject bool) string {
	out := "Servidor   " + server + "\n" +
		"Usuario    " + jiraTestName + "\n" +
		"✔ Autenticado\n"
	if withProject {
		out += "✔ Proyecto " + jiraTestProject + " visible\n"
	}
	return out + "Token guardado en el almacén de credenciales del sistema.\n"
}

const storedJSON = `{"email":"` + jiraTestEmail + `","token":"` + jiraTestToken + `"}`

// --- login (S6) --------------------------------------------------------------

func TestJiraLogin_Interactive_PrintsSampleAndStoresEntry(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.isTTY = true
	r.in = "  " + jiraTestEmail + "\n"
	r.secret = jiraTestToken + "\n"

	if err := r.login(t, jiraLoginOptions{}); err != nil {
		t.Fatalf("login: %v", err)
	}

	t.Logf("stdout of a successful login:\n%s", r.stdout.String())
	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, true))
	wantText(t, "stderr", r.stderr.String(), "Email de la cuenta Atlassian: ")
	if len(r.prompts) != 1 || r.prompts[0] != "Token (no se muestra al pegar): " {
		t.Fatalf("token prompts = %q", r.prompts)
	}

	value, err := r.storedEntry()
	if err != nil {
		t.Fatalf("reading the stored entry: %v", err)
	}
	wantText(t, "stored entry", value, storedJSON)

	wantPaths := []string{"/rest/api/3/myself", "/rest/api/3/project/" + jiraTestProject}
	if got := r.fake.requested(); fmt.Sprint(got) != fmt.Sprint(wantPaths) {
		t.Fatalf("requests = %v, want %v (identity first, then project)", got, wantPaths)
	}
}

func TestJiraLogin_EmailFlag_SkipsEmailPrompt(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.isTTY = true
	r.in = "must-not-be-read\n"
	r.secret = jiraTestToken

	if err := r.login(t, jiraLoginOptions{Email: jiraTestEmail, EmailSet: true}); err != nil {
		t.Fatalf("login: %v", err)
	}

	wantText(t, "stderr", r.stderr.String(), "")
	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, true))
	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

func TestJiraLogin_TokenStdin_ReadsFirstLineTrimmed(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.in = "  " + jiraTestToken + " \r\nsecond line that is not the token\n"

	if err := r.login(t, jiraLoginOptions{Email: jiraTestEmail, EmailSet: true, TokenStdin: true}); err != nil {
		t.Fatalf("login: %v", err)
	}

	if len(r.prompts) != 0 {
		t.Fatalf("--token-stdin must not prompt, got %q", r.prompts)
	}
	wantText(t, "stderr", r.stderr.String(), "")
	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, true))
	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

func TestJiraLogin_InputErrors(t *testing.T) {
	tests := []struct {
		name  string
		opts  jiraLoginOptions
		isTTY bool
		in    string
		token string
		want  string
	}{
		{
			name: "--token-stdin without --email",
			opts: jiraLoginOptions{TokenStdin: true},
			in:   jiraTestToken + "\n",
			want: "jira login: --token-stdin requires --email",
		},
		{
			name: "stdin not a terminal without --token-stdin",
			opts: jiraLoginOptions{Email: jiraTestEmail, EmailSet: true},
			in:   jiraTestToken + "\n",
			want: "jira login: standard input is not a terminal; use --token-stdin",
		},
		{
			name:  "empty e-mail typed",
			isTTY: true,
			in:    "   \n",
			token: jiraTestToken,
			want:  "jira login: email is required",
		},
		{
			name: "empty --email",
			opts: jiraLoginOptions{Email: "", EmailSet: true, TokenStdin: true},
			in:   jiraTestToken + "\n",
			want: "jira login: email is required",
		},
		{
			name:  "empty token typed",
			opts:  jiraLoginOptions{Email: jiraTestEmail, EmailSet: true},
			isTTY: true,
			token: "  ",
			want:  "jira login: token is required",
		},
		{
			name: "empty token on stdin",
			opts: jiraLoginOptions{Email: jiraTestEmail, EmailSet: true, TokenStdin: true},
			in:   "\n" + jiraTestToken + "\n",
			want: "jira login: token is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newJiraRun(t, jiraTestProject)
			r.isTTY, r.in, r.secret = tt.isTTY, tt.in, tt.token

			wantErr(t, r.login(t, tt.opts), tt.want)

			wantText(t, "stdout", r.stdout.String(), "")
			r.wantStoreEmpty(t)
			if got := r.fake.requested(); len(got) != 0 {
				t.Fatalf("no request may be sent before the input checks pass, got %v", got)
			}
		})
	}
}

func TestJiraLogin_ServerNotConfigured(t *testing.T) {
	r := newJiraRun(t, "")
	r.dir = writeJiraConfig(t, "", "")
	r.in = jiraTestToken + "\n"

	// The flags are invalid too: the config check comes first.
	err := r.login(t, jiraLoginOptions{TokenStdin: true})

	wantErr(t, err, "jira login: jira.server is not configured in deploydeck.yaml")
	wantText(t, "stdout", r.stdout.String(), "")
	wantText(t, "stderr", r.stderr.String(), "")
}

func TestJiraLogin_Rejected_SavesNothing(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := newJiraRun(t, jiraTestProject)
			r.fake.myselfStatus = status

			err := r.stdinLogin(t)

			wantErr(t, err, "jira login: Jira rejected the credentials (check the e-mail and that the token is a classic API token)")
			wantText(t, "stdout", r.stdout.String(), "")
			wantText(t, "stderr", r.stderr.String(), "")
			r.wantStoreEmpty(t)
		})
	}
}

func TestJiraLogin_ProjectNotVisible_SavesNothing(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.fake.projectStatus = http.StatusNotFound

	err := r.stdinLogin(t)

	wantErr(t, err, "jira login: authenticated, but project OTACUPYR is not visible to this account")
	wantText(t, "stdout", r.stdout.String(), "")
	wantText(t, "stderr", r.stderr.String(), "")
	r.wantStoreEmpty(t)
}

func TestJiraLogin_NoProject_OmitsProjectLineAndRequest(t *testing.T) {
	r := newJiraRun(t, "")

	if err := r.stdinLogin(t); err != nil {
		t.Fatalf("login: %v", err)
	}

	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, false))
	if got := r.fake.requested(); len(got) != 1 || got[0] != "/rest/api/3/myself" {
		t.Fatalf("only the identity request is expected, got %v", got)
	}
	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

func TestJiraLogin_ReplacesPreviousEntry(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	if err := jira.Save(r.fake.host(), r.store, "anterior@example.com", "old-token-value"); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	if err := r.stdinLogin(t); err != nil {
		t.Fatalf("login: %v", err)
	}

	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

func TestJiraLogin_UsesTypedCredentials_NotStoreNorEnvironment(t *testing.T) {
	r := newJiraRun(t, "")
	if err := jira.Save(r.fake.host(), r.store, "anterior@example.com", "old-token-value"); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	r.setEnvCredentials("entorno@example.com", "env-token-value")

	if err := r.stdinLogin(t); err != nil {
		t.Fatalf("login: %v", err)
	}

	r.fake.mu.Lock()
	gotUser, gotPass := r.fake.lastUser, r.fake.lastPass
	r.fake.mu.Unlock()
	if gotUser != jiraTestEmail || gotPass != jiraTestToken {
		t.Fatalf("login must authenticate with what was just typed, got user %q", gotUser)
	}
}

func TestJiraLogin_StoreFails_ErrorHintAndNoSuccessLine(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.store = failingStore{}

	err := r.stdinLogin(t)

	wantErr(t, err, "jira login: saving the token: no credential store available")
	wantText(t, "stderr", r.stderr.String(),
		"Sin almacén de credenciales disponible: usar DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL y DEPLOYDECK_JIRA_TOKEN.\n")
	wantText(t, "stdout", r.stdout.String(), "")
}

func TestJiraLogin_UnexpectedStatus_ReturnsClientMessage(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.fake.myselfStatus = http.StatusInternalServerError

	err := r.stdinLogin(t)

	wantErr(t, err, "jira login: jira: unexpected status 500 from /rest/api/3/myself")
	wantText(t, "stdout", r.stdout.String(), "")
	r.wantStoreEmpty(t)
}

func TestJiraLogin_ServerDown_ReturnsPrefixedError(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.fake.srv.Close()

	err := r.stdinLogin(t)

	if err == nil || !strings.HasPrefix(err.Error(), "jira login: jira: requesting /rest/api/3/myself: ") {
		t.Fatalf("expected a prefixed transport error, got %v", err)
	}
	wantText(t, "stdout", r.stdout.String(), "")
	r.wantStoreEmpty(t)
}

// TestJiraLogin_NoLeak_HostileCollaborators covers the leak paths the other
// login tests (which all run the same assertion through jiraRun.login) do
// not: a server echoing the Authorization header and a store whose error
// quotes the value it was asked to keep.
func TestJiraLogin_NoLeak_HostileCollaborators(t *testing.T) {
	t.Run("server echoes Authorization as the raw body", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.echo = "raw"

		err := r.stdinLogin(t)

		wantErr(t, err, "jira login: jira: malformed response from /rest/api/3/myself")
		r.wantStoreEmpty(t)
	})

	t.Run("server echoes Authorization as the display name", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.echo = "name"

		if err := r.stdinLogin(t); err != nil {
			t.Fatalf("login: %v", err)
		}
		if !strings.Contains(r.stdout.String(), "Usuario    Basic [redacted]\n") {
			t.Fatalf("the echoed credential must be redacted on stdout:\n%s", r.stdout.String())
		}
	})

	t.Run("server echoes Authorization on error statuses", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError, http.StatusFound} {
			r := newJiraRun(t, jiraTestProject)
			r.fake.myselfStatus, r.fake.echo = status, "raw"
			if err := r.stdinLogin(t); err == nil {
				t.Fatalf("status %d: expected an error", status)
			}
			r.wantStoreEmpty(t)
		}
	})

	t.Run("project endpoint echoes Authorization with an unexpected status", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.projectStatus = http.StatusBadGateway

		err := r.stdinLogin(t)

		wantErr(t, err, "jira login: jira: unexpected status 502 from /rest/api/3/project/OTACUPYR")
		r.wantStoreEmpty(t)
	})

	t.Run("store error quotes the value", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.store = failingStore{echoValue: true}

		err := r.stdinLogin(t)

		wantErr(t, err, `jira login: saving the token: backend refused {"email":"usuario@example.com","token":"[redacted]"}`)
		wantText(t, "stdout", r.stdout.String(), "")
	})
}

// S6: with --token-stdin at a terminal the token is read with echo off,
// through the hidden reader, and the echoing line reader is left untouched.
func TestJiraLogin_TokenStdin_AtATerminal_ReadsHidden(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.isTTY = true
	r.in = "must-not-be-read\n"
	r.secret = "  " + jiraTestToken + " \n"

	if err := r.login(t, jiraLoginOptions{Email: jiraTestEmail, EmailSet: true, TokenStdin: true}); err != nil {
		t.Fatalf("login: %v", err)
	}

	if len(r.prompts) != 1 || r.prompts[0] != "Token (no se muestra al pegar): " {
		t.Fatalf("the token must be read through the hidden reader once, prompts = %q", r.prompts)
	}
	if r.lastIn.Len() != len(r.in) {
		t.Fatalf("the echoing reader was consumed: %d of %d bytes left", r.lastIn.Len(), len(r.in))
	}
	wantText(t, "stderr", r.stderr.String(), "")
	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, true))
	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

// S6: a failed login leaves a previous entry byte-identical.
func TestJiraLogin_Failure_KeepsPreviousEntry(t *testing.T) {
	const prev = `{"email":"old@example.com","token":"OLDTOKEN"}`
	for name, set := range map[string]func(*jiraFake){
		"401":        func(f *jiraFake) { f.myselfStatus = 401 },
		"500":        func(f *jiraFake) { f.myselfStatus = 500 },
		"302":        func(f *jiraFake) { f.myselfStatus = 302 },
		"project404": func(f *jiraFake) { f.projectStatus = 404 },
		"project500": func(f *jiraFake) { f.projectStatus = 500 },
		"malformed":  func(f *jiraFake) { f.echo = "raw" },
	} {
		r := newJiraRun(t, jiraTestProject)
		_ = r.store.Set("deploydeck-jira", r.fake.host(), prev)
		set(r.fake)
		if err := r.stdinLogin(t); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
		if got, _ := r.storedEntry(); got != prev {
			t.Fatalf("%s: previous entry changed", name)
		}
		wantText(t, "stdout", r.stdout.String(), "")
	}
}

// A store whose error quotes the JSON value it was given shows the token in
// its JSON-ESCAPED form, which differs from the raw token as soon as it has
// a character JSON escapes. Both encodings of that form are covered: the
// default one (HTML-safe, what jira.Save produces) and the plain one.
func TestJiraLogin_NoLeak_StoreErrorQuotesJSONEscapedToken(t *testing.T) {
	const token = `AT&T<x>"q"\end`

	for name, tc := range map[string]struct {
		store   secret.Store
		escaped string
		want    string
	}{
		"html-safe JSON": {
			store:   failingStore{echoValue: true},
			escaped: `AT\u0026T\u003cx\u003e\"q\"\\end`,
			want:    `jira login: saving the token: backend refused {"email":"usuario@example.com","token":"[redacted]"}`,
		},
		"plain JSON": {
			store:   plainJSONEchoStore{},
			escaped: `AT&T<x>\"q\"\\end`,
			want:    `jira login: saving the token: backend refused "[redacted]" [redacted]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newJiraRun(t, jiraTestProject)
			r.store = tc.store
			r.in = token + "\n"

			err := runJiraLogin(context.Background(), &r.stdout, &r.stderr, r.dir, r.deps(),
				jiraLoginOptions{Email: jiraTestEmail, EmailSet: true, TokenStdin: true})

			wantErr(t, err, tc.want)
			basic := base64.StdEncoding.EncodeToString([]byte(jiraTestEmail + ":" + token))
			for where, text := range map[string]string{
				"error":     err.Error(),
				"error %#v": fmt.Sprintf("%#v", err),
				"stdout":    r.stdout.String(),
				"stderr":    r.stderr.String(),
			} {
				for _, form := range []string{token, tc.escaped, basic} {
					if strings.Contains(text, form) {
						t.Errorf("%s contains the token (as %q):\n%s", where, form, text)
					}
				}
			}
			wantText(t, "stdout", r.stdout.String(), "")
		})
	}
}

// The redactor covers every form a secret takes inside a JSON string, also
// for a token that ends in a character JSON escapes.
func TestJiraRedactor_JSONEscapedForms(t *testing.T) {
	const email = "usuario@example.com"

	for _, token := range []string{`plain-token`, `ends-with-quote"`, `a\b`, `<&>`, "tab\there"} {
		redact := newJiraRedactor(email, token)
		quoted, err := json.Marshal(map[string]string{"email": email, "token": token})
		if err != nil {
			t.Fatal(err)
		}

		got := redact.text("backend refused " + string(quoted) + " and " + token)

		wantText(t, "redacted text for "+token, got, `backend refused {"email":"usuario@example.com","token":"[redacted]"} and [redacted]`)
	}

	// No token, nothing to redact: text passes through unchanged.
	wantText(t, "empty token", newJiraRedactor(email, "").text(`{"token":""}`), `{"token":""}`)
}

// S5b: the three commands validate the jira section right after loading the
// config: nothing is asked, requested or stored with an invalid one.
func TestJiraCommands_RejectInvalidJiraConfig(t *testing.T) {
	for _, tc := range []struct{ suffix, project, want string }{
		{"/evil/path?x=1", "OTACUPYR", "must be an https URL with a host and no path, query or credentials"},
		{"", "otacupyr", `config: jira.project "otacupyr" must look like a Jira project key (for example OTACUPYR)`},
		{"", `".."`, `config: jira.project ".." must look like a Jira project key (for example OTACUPYR)`},
	} {
		r := newJiraRun(t, "")
		body := "runs:\n  keepLast: 5\njira:\n  server: " + r.fake.srv.URL + tc.suffix + "\n  project: " + tc.project + "\n"
		if err := os.WriteFile(filepath.Join(r.dir, "deploydeck.yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		err := r.stdinLogin(t)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("login with %q/%q: err = %v, want it to contain %q", tc.suffix, tc.project, err, tc.want)
		}
		if !strings.HasPrefix(err.Error(), "jira login: config: jira.") {
			t.Fatalf("login with %q/%q: err = %v, want the command prefix", tc.suffix, tc.project, err)
		}
		r.wantStoreEmpty(t)
		if len(r.fake.requested()) != 0 {
			t.Fatalf("no request may be sent with an invalid config, got %v", r.fake.requested())
		}
		wantText(t, "login stdout", r.stdout.String(), "")
		wantText(t, "login stderr", r.stderr.String(), "")

		// An interactive login is refused before any prompt.
		r.isTTY, r.in, r.secret = true, jiraTestEmail+"\n", jiraTestToken
		err = r.login(t, jiraLoginOptions{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("interactive login with %q/%q: err = %v, want it to contain %q", tc.suffix, tc.project, err, tc.want)
		}
		if len(r.prompts) != 0 || r.stderr.Len() != 0 || r.lastIn.Len() != len(r.in) {
			t.Fatalf("interactive login with %q/%q prompted or read input before validating", tc.suffix, tc.project)
		}

		// status: usable credentials are stored, yet nothing is resolved or sent.
		if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
			t.Fatalf("seeding: %v", err)
		}
		err = r.status(t)
		if err == nil || !strings.HasPrefix(err.Error(), "jira status: config: jira.") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("status with %q/%q: err = %v, want it to contain %q", tc.suffix, tc.project, err, tc.want)
		}
		wantText(t, "status stdout", r.stdout.String(), "")
		if len(r.fake.requested()) != 0 {
			t.Fatalf("status sent %v with an invalid config", r.fake.requested())
		}

		// logout: the entry is left alone.
		err = runJiraLogout(&r.stdout, r.dir, r.deps())
		if err == nil || !strings.HasPrefix(err.Error(), "jira logout: config: jira.") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("logout with %q/%q: err = %v, want it to contain %q", tc.suffix, tc.project, err, tc.want)
		}
		wantText(t, "logout stdout", r.stdout.String(), "")
		if got, _ := r.storedEntry(); got != storedJSON {
			t.Fatalf("logout with an invalid config changed the stored entry")
		}
	}
}

// S5b: a section with only `project` is invalid (S2), and says so with the
// S2 text instead of the "not configured" one.
func TestJiraCommands_ProjectWithoutServer(t *testing.T) {
	r := newJiraRun(t, "")
	body := "runs:\n  keepLast: 5\njira:\n  project: OTACUPYR\n"
	if err := os.WriteFile(filepath.Join(r.dir, "deploydeck.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	wantErr(t, r.stdinLogin(t), "jira login: config: jira.server is required when jira is configured")
	wantErr(t, r.status(t), "jira status: config: jira.server is required when jira is configured")
	wantErr(t, runJiraLogout(&r.stdout, r.dir, r.deps()), "jira logout: config: jira.server is required when jira is configured")
	wantText(t, "stdout", r.stdout.String(), "")
}

// --- logout (S7) -------------------------------------------------------------

func TestJiraLogout_EntryPresent_DeletesIt(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	if err := runJiraLogout(&r.stdout, r.dir, r.deps()); err != nil {
		t.Fatalf("logout: %v", err)
	}

	wantText(t, "stdout", r.stdout.String(), "Token de Jira eliminado del almacén de credenciales.\n")
	r.wantStoreEmpty(t)
	if got := r.fake.requested(); len(got) != 0 {
		t.Fatalf("logout must not talk to Jira, got %v", got)
	}
}

func TestJiraLogout_EntryAbsent_ExitsZero(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)

	if err := runJiraLogout(&r.stdout, r.dir, r.deps()); err != nil {
		t.Fatalf("logout with no entry must succeed, got %v", err)
	}

	wantText(t, "stdout", r.stdout.String(), "No había token de Jira guardado.\n")
}

func TestJiraLogout_ServerNotConfigured(t *testing.T) {
	r := newJiraRun(t, "")
	r.dir = writeJiraConfig(t, "", "")

	err := runJiraLogout(&r.stdout, r.dir, r.deps())

	wantErr(t, err, "jira logout: jira.server is not configured in deploydeck.yaml")
	wantText(t, "stdout", r.stdout.String(), "")
}

func TestJiraLogout_StoreFails_ReturnsPrefixedError(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.store = failingStore{}

	err := runJiraLogout(&r.stdout, r.dir, r.deps())

	wantErr(t, err, "jira logout: jira: deleting stored credentials for "+r.fake.host()+": no credential store available")
	wantText(t, "stdout", r.stdout.String(), "")
}

// --- status (S8) -------------------------------------------------------------

func TestJiraStatus_KeyringSource(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	if err := r.status(t); err != nil {
		t.Fatalf("status: %v", err)
	}

	t.Logf("stdout of status:\n%s", r.stdout.String())
	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  almacén del sistema (usuario@example.com)\n"+
			"✔ Autenticado como Nombre Apellido\n"+
			"✔ Proyecto OTACUPYR visible\n")
	value, _ := r.storedEntry()
	wantText(t, "stored entry (status is read-only)", value, storedJSON)
}

func TestJiraStatus_EnvironmentSource_WinsOverStore(t *testing.T) {
	r := newJiraRun(t, "")
	if err := jira.Save(r.fake.host(), r.store, "anterior@example.com", "old-token-value"); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	r.setEnvCredentials(jiraTestEmail, jiraTestToken)

	if err := r.status(t); err != nil {
		t.Fatalf("status: %v", err)
	}

	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  variables de entorno (usuario@example.com)\n"+
			"✔ Autenticado como Nombre Apellido\n")
	if got := r.fake.requested(); len(got) != 1 {
		t.Fatalf("no project request is expected without jira.project, got %v", got)
	}
}

func TestJiraStatus_NoCredentials(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)

	err := r.status(t)

	wantErr(t, err, "jira status: no credentials")
	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  ninguna — ejecutar: deploydeck jira login\n")
	if got := r.fake.requested(); len(got) != 0 {
		t.Fatalf("no request is expected without credentials, got %v", got)
	}
}

func TestJiraStatus_Rejected(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.fake.myselfStatus = http.StatusUnauthorized
	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	err := r.status(t)

	wantErr(t, err, "jira status: credentials rejected")
	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  almacén del sistema (usuario@example.com)\n"+
			"✗ Jira rechaza las credenciales\n")
}

func TestJiraStatus_ProjectNotVisible(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.fake.projectStatus = http.StatusNotFound
	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	err := r.status(t)

	wantErr(t, err, "jira status: project not visible")
	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  almacén del sistema (usuario@example.com)\n"+
			"✔ Autenticado como Nombre Apellido\n"+
			"✗ Proyecto OTACUPYR no visible\n")
}

func TestJiraStatus_PartialEnvironment(t *testing.T) {
	const want = "jira status: jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none"

	for name, keys := range map[string][]string{
		"only host":       {jira.EnvHost},
		"only email":      {jira.EnvEmail},
		"only token":      {jira.EnvToken},
		"email and token": {jira.EnvEmail, jira.EnvToken},
		"host and token":  {jira.EnvHost, jira.EnvToken},
		"host and email":  {jira.EnvHost, jira.EnvEmail},
	} {
		t.Run(name, func(t *testing.T) {
			r := newJiraRun(t, jiraTestProject)
			// A usable stored entry must not rescue a half-set environment.
			if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
				t.Fatalf("seeding: %v", err)
			}
			for _, key := range keys {
				r.env[key] = jiraTestToken // the worst case: every value set is the token
			}

			err := r.status(t)

			wantErr(t, err, want)
			wantText(t, "stdout", r.stdout.String(), "")
			if got := r.fake.requested(); len(got) != 0 {
				t.Fatalf("no request may be sent with a half-set environment, got %v", got)
			}
		})
	}
}

// S4: environment credentials bound to another host are never sent, neither
// to the configured server nor anywhere else.
func TestJiraStatus_EnvironmentHostMismatch_SendsNothing(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	if err := jira.Save(r.fake.host(), r.store, "anterior@example.com", "old-token-value"); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	r.setEnvCredentials(jiraTestEmail, jiraTestToken)
	r.env[jira.EnvHost] = "giss.atlassian.net"

	err := r.status(t)

	wantErr(t, err, `jira status: jira: DEPLOYDECK_JIRA_HOST is "giss.atlassian.net" but jira.server is "`+r.fake.host()+`"; refusing to send the credentials`)
	if strings.Contains(err.Error(), jiraTestEmail) {
		t.Fatalf("the error names the e-mail: %v", err)
	}
	wantText(t, "stdout", r.stdout.String(), "")
	if got := r.fake.requested(); len(got) != 0 {
		t.Fatalf("no request may be sent when the host differs, got %v", got)
	}
}

// S5/S8: status never asks for the project, nor prints a check mark, when identity failed.
func TestJiraStatus_IdentityFailure_NeverChecksProject(t *testing.T) {
	for _, st := range []int{401, 403, 404, 500, 302, 204} {
		r := newJiraRun(t, jiraTestProject)
		r.setEnvCredentials(jiraTestEmail, jiraTestToken)
		r.fake.myselfStatus = st
		if err := r.status(t); err == nil {
			t.Fatalf("%d: expected an error", st)
		}
		if got := r.fake.requested(); len(got) != 1 || got[0] != "/rest/api/3/myself" {
			t.Fatalf("%d: requests = %v", st, got)
		}
		if strings.Contains(r.stdout.String(), "✔") {
			t.Fatalf("%d: stdout claims success:\n%s", st, r.stdout.String())
		}
	}
}

func TestJiraStatus_ServerNotConfigured(t *testing.T) {
	r := newJiraRun(t, "")
	r.dir = writeJiraConfig(t, "", "")

	err := r.status(t)

	wantErr(t, err, "jira status: jira.server is not configured in deploydeck.yaml")
	wantText(t, "stdout", r.stdout.String(), "")
}

func TestJiraStatus_UnexpectedStatusAndHostileEcho_NoLeak(t *testing.T) {
	t.Run("unexpected status", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.myselfStatus = http.StatusServiceUnavailable
		r.setEnvCredentials(jiraTestEmail, jiraTestToken)

		wantErr(t, r.status(t), "jira status: jira: unexpected status 503 from /rest/api/3/myself")
	})

	t.Run("server echoes Authorization as the display name", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.echo = "name"
		r.setEnvCredentials(jiraTestEmail, jiraTestToken)

		if err := r.status(t); err != nil {
			t.Fatalf("status: %v", err)
		}
		if !strings.Contains(r.stdout.String(), "✔ Autenticado como Basic [redacted]\n") {
			t.Fatalf("the echoed credential must be redacted on stdout:\n%s", r.stdout.String())
		}
	})

	t.Run("server echoes Authorization as the raw body", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.echo = "raw"
		r.setEnvCredentials(jiraTestEmail, jiraTestToken)

		wantErr(t, r.status(t), "jira status: jira: malformed response from /rest/api/3/myself")
	})
}

// --- the cobra commands ------------------------------------------------------

// executeJira runs the registered command tree in r.dir with r's fakes
// injected through Deps, the way main() injects the real ones.
func (r *jiraRun) executeJira(t *testing.T, args ...string) error {
	t.Helper()
	t.Chdir(r.dir)

	root := newRootCmd(Deps{Jira: r.deps})
	root.SetOut(&r.stdout)
	root.SetErr(&r.stderr)
	root.SetArgs(args)
	err := root.Execute()
	assertNoLeak(t, r.stdout.String(), r.stderr.String(), err)
	return err
}

func TestJiraCmd_Registered(t *testing.T) {
	root := newRootCmd(Deps{})
	for _, name := range []string{"login", "logout", "status"} {
		cmd, _, err := root.Find([]string{"jira", name})
		if err != nil {
			t.Fatalf("expected root to register `jira %s`, got: %v", name, err)
		}
		if cmd.Name() != name {
			t.Fatalf("expected the %s subcommand, got %q", name, cmd.Name())
		}
	}
}

// TestJiraCmd_LoginTakesNoTokenArgument pins S6's "there is no flag that
// takes the token as an argument".
func TestJiraCmd_LoginTakesNoTokenArgument(t *testing.T) {
	login, _, err := newRootCmd(Deps{}).Find([]string{"jira", "login"})
	if err != nil {
		t.Fatalf("finding jira login: %v", err)
	}

	if login.Flags().Lookup("token") != nil {
		t.Fatal("jira login must not have a --token flag")
	}
	usages := login.Flags().FlagUsages()
	if strings.Count(usages, "--") != 2 || !strings.Contains(usages, "--email") || !strings.Contains(usages, "--token-stdin") {
		t.Fatalf("jira login flags must be exactly --email and --token-stdin, got:\n%s", usages)
	}

	// A token pasted on the command line anyway is refused, and never
	// echoed back (executeJira runs the leak assertion on all of these).
	t.Run("positional argument", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		err := r.executeJira(t, "jira", "login", "--email", jiraTestEmail, jiraTestToken)
		wantErr(t, err, "jira login: takes no arguments (the token is never passed on the command line; use the prompt or --token-stdin)")
		r.wantStoreEmpty(t)
	})
	for _, args := range [][]string{
		{"--token", jiraTestToken},
		{"--token=" + jiraTestToken},
		{"--token-stdin=" + jiraTestToken},
	} {
		t.Run(strings.SplitN(args[0], "=", 2)[0]+" with a value", func(t *testing.T) {
			r := newJiraRun(t, jiraTestProject)
			full := append([]string{"jira", "login", "--email", jiraTestEmail}, args...)
			err := r.executeJira(t, full...)
			wantErr(t, err, "jira login: invalid flags (the token is never passed on the command line); see: deploydeck jira login --help")
			r.wantStoreEmpty(t)
			wantText(t, "stdout", r.stdout.String(), "")
		})
	}
	for _, name := range []string{"logout", "status"} {
		r := newJiraRun(t, jiraTestProject)
		wantErr(t, r.executeJira(t, "jira", name, jiraTestToken), "jira "+name+": takes no arguments")
	}
}

// TestJiraCmd_LoginHelp_DocumentsTheFlags proves the fixed flag-error
// message did not swallow --help, and that the help names both flags.
func TestJiraCmd_LoginHelp_DocumentsTheFlags(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)

	if err := r.executeJira(t, "jira", "login", "--help"); err != nil {
		t.Fatalf("jira login --help: %v", err)
	}

	for _, want := range []string{"--email", "--token-stdin", "never taken from the command line"} {
		if !strings.Contains(r.stdout.String(), want) {
			t.Errorf("help does not mention %q:\n%s", want, r.stdout.String())
		}
	}
	r.wantStoreEmpty(t)
}

func TestJiraCmd_Login_TokenStdin_EndToEnd(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	r.in = jiraTestToken + "\n"

	if err := r.executeJira(t, "jira", "login", "--email", jiraTestEmail, "--token-stdin"); err != nil {
		t.Fatalf("jira login: %v", err)
	}

	wantText(t, "stdout", r.stdout.String(), loginSuccessOutput(r.fake.srv.URL, true))
	wantText(t, "stderr", r.stderr.String(), "")
	value, _ := r.storedEntry()
	wantText(t, "stored entry", value, storedJSON)
}

func TestJiraCmd_Login_FlagErrors(t *testing.T) {
	t.Run("--token-stdin without --email", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.in = jiraTestToken + "\n"

		wantErr(t, r.executeJira(t, "jira", "login", "--token-stdin"), "jira login: --token-stdin requires --email")
		r.wantStoreEmpty(t)
	})

	t.Run("an explicitly empty --email is not prompted for", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.in = jiraTestToken + "\n"

		wantErr(t, r.executeJira(t, "jira", "login", "--email", "", "--token-stdin"), "jira login: email is required")
		r.wantStoreEmpty(t)
	})

	t.Run("failure reaches the caller as a plain error (exit 1)", func(t *testing.T) {
		r := newJiraRun(t, jiraTestProject)
		r.fake.myselfStatus = http.StatusUnauthorized
		r.in = jiraTestToken + "\n"

		err := r.executeJira(t, "jira", "login", "--email", jiraTestEmail, "--token-stdin")
		if code := exitCodeFor(err); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		wantText(t, "stdout", r.stdout.String(), "")
	})
}

func TestJiraCmd_LogoutAndStatus_EndToEnd(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}

	if err := r.executeJira(t, "jira", "status"); err != nil {
		t.Fatalf("jira status: %v", err)
	}
	wantText(t, "stdout", r.stdout.String(),
		"Servidor      "+r.fake.srv.URL+"\n"+
			"Credenciales  almacén del sistema (usuario@example.com)\n"+
			"✔ Autenticado como Nombre Apellido\n"+
			"✔ Proyecto OTACUPYR visible\n")

	r.stdout.Reset()
	if err := r.executeJira(t, "jira", "logout"); err != nil {
		t.Fatalf("jira logout: %v", err)
	}
	wantText(t, "stdout", r.stdout.String(), "Token de Jira eliminado del almacén de credenciales.\n")

	r.stdout.Reset()
	err := r.executeJira(t, "jira", "status")
	wantErr(t, err, "jira status: no credentials")
	if code := exitCodeFor(err); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

// TestJiraCmd_NoInjectedDeps_NeverReachesTheKeychain proves the commands
// have no built-in fallback to the real credential store: only main() wires
// it, so a command tree built by a test cannot touch the keychain.
func TestJiraCmd_NoInjectedDeps_NeverReachesTheKeychain(t *testing.T) {
	dir := writeJiraConfig(t, "https://jira.invalid", jiraTestProject)
	t.Chdir(dir)

	for _, args := range [][]string{
		{"jira", "login", "--email", jiraTestEmail, "--token-stdin"},
		{"jira", "logout"},
		{"jira", "status"},
	} {
		var out bytes.Buffer
		root := newRootCmd(Deps{})
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetIn(strings.NewReader(""))
		root.SetArgs(args)

		wantErr(t, root.Execute(), "jira: no dependencies configured")
	}
}

// --- doctor wiring (S9) ------------------------------------------------------

// TestComposeJiraConnect_BacksTheDoctorCheck drives prereq.Checker.CheckJira
// through the real composition (credential resolution + REST client) with a
// memory store and the fake server.
func TestComposeJiraConnect_BacksTheDoctorCheck(t *testing.T) {
	r := newJiraRun(t, jiraTestProject)
	cfg, err := config.Load(r.dir)
	if err != nil {
		t.Fatalf("loading config: %v", err)
	}
	checker := &prereq.Checker{
		Config: cfg,
		Jira:   composeJiraConnect(r.deps().Getenv, r.store, r.fake.srv.Client()),
	}

	check, err := checker.CheckJira(context.Background())
	if err != nil {
		t.Fatalf("CheckJira: %v", err)
	}
	if check.Status != prereq.StatusWarning || check.Detail != "no Jira credentials; run: deploydeck jira login" {
		t.Fatalf("without credentials: %+v", check)
	}

	if err := jira.Save(r.fake.host(), r.store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	check, err = checker.CheckJira(context.Background())
	if err != nil {
		t.Fatalf("CheckJira: %v", err)
	}
	if check.Status != prereq.StatusOK || check.Detail != "authenticated (keyring), project OTACUPYR visible" {
		t.Fatalf("with stored credentials: %+v", check)
	}
	assertNoLeak(t, check.Detail, check.FixCommand, nil)

	// S4 + S9: ambient credentials bound to another host are not sent; the
	// doctor reports them as a credentials problem, not as an unreachable Jira.
	r.setEnvCredentials(jiraTestEmail, jiraTestToken)
	r.env[jira.EnvHost] = "giss.atlassian.net"
	before := len(r.fake.requested())
	check, err = checker.CheckJira(context.Background())
	if err != nil {
		t.Fatalf("CheckJira: %v", err)
	}
	wantDetail := `Jira credentials problem: jira: DEPLOYDECK_JIRA_HOST is "giss.atlassian.net" but jira.server is "` + r.fake.host() + `"; refusing to send the credentials`
	if check.Status != prereq.StatusWarning || check.Detail != wantDetail {
		t.Fatalf("with credentials for another host: %+v", check)
	}
	if got := len(r.fake.requested()); got != before {
		t.Fatalf("the doctor check sent %d request(s) with credentials bound to another host", got-before)
	}
	assertNoLeak(t, check.Detail, check.FixCommand, nil)
	if strings.Contains(check.Detail, jiraTestEmail) {
		t.Fatalf("the detail names the e-mail: %s", check.Detail)
	}
}

// TestDefaultChecker_JiraWiredOnlyWhenConfigured mirrors the AI wiring
// tests: with no jira section defaultChecker leaves Checker.Jira nil, so a
// doctor run in a project without Jira holds no path to the keychain.
func TestDefaultChecker_JiraWiredOnlyWhenConfigured(t *testing.T) {
	checker, err := defaultChecker(writeJiraConfig(t, "", ""))
	if err != nil {
		t.Fatalf("defaultChecker: %v", err)
	}
	if checker.Jira != nil {
		t.Fatal("Checker.Jira must be nil when jira is not configured")
	}

	// Construction only: the connector is never invoked here.
	checker, err = defaultChecker(writeJiraConfig(t, "https://jira.invalid", ""))
	if err != nil {
		t.Fatalf("defaultChecker: %v", err)
	}
	if checker.Jira == nil {
		t.Fatal("Checker.Jira must be wired when jira.server is configured")
	}
}
