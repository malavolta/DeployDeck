package jira_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/secret"
)

const (
	testHost  = "acme.atlassian.net"
	testEmail = "usuario@example.com"
	testToken = "ATATT3xFfGF0-sup3r-s3cr3t-t0k3n"
)

func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// failingStore fails every operation with err; it proves which branches
// never reach the credential store.
type failingStore struct{ err error }

func (f failingStore) Get(string, string) (string, error) { return "", f.err }
func (f failingStore) Set(string, string, string) error   { return f.err }
func (f failingStore) Delete(string, string) error        { return f.err }

func TestConstants(t *testing.T) {
	if jira.KeyringService != "deploydeck-jira" {
		t.Errorf("KeyringService = %q", jira.KeyringService)
	}
	if jira.EnvHost != "DEPLOYDECK_JIRA_HOST" {
		t.Errorf("EnvHost = %q", jira.EnvHost)
	}
	if jira.EnvEmail != "DEPLOYDECK_JIRA_EMAIL" {
		t.Errorf("EnvEmail = %q", jira.EnvEmail)
	}
	if jira.EnvToken != "DEPLOYDECK_JIRA_TOKEN" {
		t.Errorf("EnvToken = %q", jira.EnvToken)
	}
}

func TestSource_String(t *testing.T) {
	for source, want := range map[jira.Source]string{
		jira.SourceNone:        "none",
		jira.SourceEnvironment: "environment",
		jira.SourceKeyring:     "keyring",
	} {
		if got := source.String(); got != want {
			t.Errorf("Source(%d).String() = %q, want %q", int(source), got, want)
		}
	}
}

// envCreds is a complete S4 environment bound to host.
func envCreds(host string) map[string]string {
	return map[string]string{jira.EnvHost: host, jira.EnvEmail: testEmail, jira.EnvToken: testToken}
}

func TestResolve_EnvironmentWhenAllSetAndHostMatches(t *testing.T) {
	want := jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceEnvironment}

	for name, tt := range map[string]struct{ envHost, host string }{
		"same host":                 {envHost: testHost, host: testHost},
		"upper-case variable":       {envHost: "ACME.Atlassian.NET", host: testHost},
		"upper-case configured":     {envHost: testHost, host: "ACME.ATLASSIAN.NET"},
		"with a port":               {envHost: "jira.example.com:8443", host: "jira.example.com:8443"},
		"with a port, other casing": {envHost: "Jira.Example.com:8443", host: "jira.example.com:8443"},
	} {
		t.Run(name, func(t *testing.T) {
			// A store that always fails proves the environment branch never reads it.
			got, err := jira.Resolve(tt.host, env(envCreds(tt.envHost)), failingStore{err: errors.New("must not be called")})
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			if got != want {
				t.Errorf("Resolve() = %v, want %v", got, want)
			}
		})
	}
}

func TestResolve_EnvironmentWinsOverStore(t *testing.T) {
	store := secret.NewMemory()
	if err := jira.Save(testHost, store, "stored@example.com", "stored-token"); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	got, err := jira.Resolve(testHost, env(envCreds(testHost)), store)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	want := jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceEnvironment}
	if got != want {
		t.Errorf("Resolve() = %v, want %v", got, want)
	}
}

func TestResolve_PartialEnvironmentIsAnError(t *testing.T) {
	const want = "jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none"

	for name, vars := range map[string]map[string]string{
		"only host":       {jira.EnvHost: testHost},
		"only email":      {jira.EnvEmail: testEmail},
		"only token":      {jira.EnvToken: testToken},
		"email and token": {jira.EnvEmail: testEmail, jira.EnvToken: testToken},
		"host and token":  {jira.EnvHost: testHost, jira.EnvToken: testToken},
		"host and email":  {jira.EnvHost: testHost, jira.EnvEmail: testEmail},
	} {
		t.Run(name, func(t *testing.T) {
			// Even with a usable stored entry, a half-set environment is an error.
			store := secret.NewMemory()
			if err := jira.Save(testHost, store, "stored@example.com", "stored-token"); err != nil {
				t.Fatalf("Save() error = %v", err)
			}

			got, err := jira.Resolve(testHost, env(vars), store)

			if err == nil || err.Error() != want {
				t.Fatalf("Resolve() error = %v, want %q", err, want)
			}
			if got != (jira.Credentials{}) {
				t.Errorf("Resolve() = %v, want zero Credentials", got)
			}
		})
	}
}

// S4: credentials bound to one host are never handed out for another, and
// the store entry of the configured host is not used as a fallback either.
func TestResolve_EnvironmentHostMismatchIsAnError(t *testing.T) {
	for name, tt := range map[string]struct{ envHost, host, want string }{
		"another host": {
			envHost: testHost, host: "evil.example.com",
			want: `jira: DEPLOYDECK_JIRA_HOST is "acme.atlassian.net" but jira.server is "evil.example.com"; refusing to send the credentials`,
		},
		"same name, another port": {
			envHost: testHost, host: testHost + ":8443",
			want: `jira: DEPLOYDECK_JIRA_HOST is "acme.atlassian.net" but jira.server is "acme.atlassian.net:8443"; refusing to send the credentials`,
		},
		"a suffix of the configured host": {
			envHost: "atlassian.net", host: testHost,
			want: `jira: DEPLOYDECK_JIRA_HOST is "atlassian.net" but jira.server is "acme.atlassian.net"; refusing to send the credentials`,
		},
		"a URL instead of a host": {
			envHost: "https://" + testHost, host: testHost,
			want: `jira: DEPLOYDECK_JIRA_HOST is "https://acme.atlassian.net" but jira.server is "acme.atlassian.net"; refusing to send the credentials`,
		},
		"no configured host": {
			envHost: testHost, host: "",
			want: `jira: DEPLOYDECK_JIRA_HOST is "acme.atlassian.net" but jira.server is ""; refusing to send the credentials`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := secret.NewMemory()
			if tt.host != "" {
				if err := jira.Save(tt.host, store, "stored@example.com", "stored-token"); err != nil {
					t.Fatalf("Save() error = %v", err)
				}
			}

			got, err := jira.Resolve(tt.host, env(envCreds(tt.envHost)), store)

			if err == nil || err.Error() != tt.want {
				t.Fatalf("Resolve() error = %v, want %q", err, tt.want)
			}
			if got != (jira.Credentials{}) {
				t.Errorf("Resolve() returned credentials alongside the error")
			}
			for _, secretText := range []string{testEmail, testToken} {
				if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), secretText) {
					t.Errorf("Resolve() error contains %q", secretText)
				}
			}
		})
	}
}

func TestResolve_JiraAPITokenIsNotRead(t *testing.T) {
	asked := map[string]bool{}
	getenv := func(key string) string {
		asked[key] = true
		if key == "JIRA_API_TOKEN" {
			return "stale"
		}
		return ""
	}

	got, err := jira.Resolve(testHost, getenv, secret.NewMemory())
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got != (jira.Credentials{}) {
		t.Errorf("Resolve() = %v, want zero Credentials", got)
	}
	if asked["JIRA_API_TOKEN"] {
		t.Errorf("Resolve() read JIRA_API_TOKEN")
	}
	if len(asked) != 3 || !asked[jira.EnvHost] || !asked[jira.EnvEmail] || !asked[jira.EnvToken] {
		t.Errorf("Resolve() read environment variables %v, want only %s, %s and %s", asked, jira.EnvHost, jira.EnvEmail, jira.EnvToken)
	}
}

func TestResolve_KeyringEntry(t *testing.T) {
	store := secret.NewMemory()
	if err := jira.Save(testHost, store, testEmail, testToken); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	got, err := jira.Resolve(testHost, env(nil), store)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	want := jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceKeyring}
	if got != want {
		t.Errorf("Resolve() = %v, want %v", got, want)
	}

	// The entry belongs to its host only.
	other, err := jira.Resolve("other.atlassian.net", env(nil), store)
	if err != nil || other != (jira.Credentials{}) {
		t.Errorf("Resolve(other host) = %v, %v, want zero Credentials, nil", other, err)
	}
}

func TestResolve_NoCredentialsIsNotAnError(t *testing.T) {
	got, err := jira.Resolve(testHost, env(nil), secret.NewMemory())
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got != (jira.Credentials{}) {
		t.Errorf("Resolve() = %v, want zero Credentials", got)
	}
	if got.Source != jira.SourceNone {
		t.Errorf("Source = %v, want SourceNone", got.Source)
	}
}

func TestResolve_UnreadableStoredValue(t *testing.T) {
	const want = "jira: stored credentials for acme.atlassian.net are unreadable; run: deploydeck jira login"

	for name, stored := range map[string]string{
		"not json":      "plain-" + testToken,
		"missing token": `{"email":"usuario@example.com"}`,
		"missing email": `{"token":"` + testToken + `"}`,
		"empty object":  `{}`,
		"empty fields":  `{"email":"","token":""}`,
		"wrong types":   `{"email":1,"token":["` + testToken + `"]}`,
		"empty":         "",
	} {
		t.Run(name, func(t *testing.T) {
			store := secret.NewMemory()
			if err := store.Set(jira.KeyringService, testHost, stored); err != nil {
				t.Fatalf("Set() error = %v", err)
			}

			got, err := jira.Resolve(testHost, env(nil), store)

			if err == nil || err.Error() != want {
				t.Fatalf("Resolve() error = %v, want %q", err, want)
			}
			if got != (jira.Credentials{}) {
				t.Errorf("Resolve() returned non-zero Credentials alongside an error")
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("Resolve() error echoes the stored value")
			}
		})
	}
}

func TestResolve_StoreFailureIsWrapped(t *testing.T) {
	cause := errors.New("keychain locked")

	got, err := jira.Resolve(testHost, env(nil), failingStore{err: cause})

	const want = "jira: reading stored credentials for acme.atlassian.net: keychain locked"
	if err == nil || err.Error() != want {
		t.Fatalf("Resolve() error = %v, want %q", err, want)
	}
	if !errors.Is(err, cause) {
		t.Errorf("Resolve() error does not wrap its cause")
	}
	if got != (jira.Credentials{}) {
		t.Errorf("Resolve() = %v, want zero Credentials", got)
	}
}

func TestResolve_EmptyHostWithoutEnvironment(t *testing.T) {
	got, err := jira.Resolve("", env(nil), secret.NewMemory())

	if err == nil || err.Error() != "jira: server host is required" {
		t.Fatalf("Resolve() error = %v, want %q", err, "jira: server host is required")
	}
	if got != (jira.Credentials{}) {
		t.Errorf("Resolve() = %v, want zero Credentials", got)
	}
}

func TestSave_WritesTheS3Entry(t *testing.T) {
	store := secret.NewMemory()

	if err := jira.Save(testHost, store, testEmail, testToken); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	got, err := store.Get("deploydeck-jira", "acme.atlassian.net")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	want := `{"email":"usuario@example.com","token":"ATATT3xFfGF0-sup3r-s3cr3t-t0k3n"}`
	if got != want {
		t.Errorf("stored value = %q, want %q", got, want)
	}
}

func TestSave_ReplacesAPreviousEntry(t *testing.T) {
	store := secret.NewMemory()
	if err := jira.Save(testHost, store, "old@example.com", "old-token"); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := jira.Save(testHost, store, testEmail, testToken); err != nil {
		t.Fatalf("second Save() error = %v", err)
	}

	got, err := jira.Resolve(testHost, env(nil), store)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	want := jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceKeyring}
	if got != want {
		t.Errorf("Resolve() = %v, want %v", got, want)
	}
}

func TestSave_RejectsIncompleteInputAndStoresNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		host, email, token, want string
	}{
		"empty host":  {host: "", email: testEmail, token: testToken, want: "jira: server host is required"},
		"empty email": {host: testHost, email: "", token: testToken, want: "jira: email and token are required"},
		"empty token": {host: testHost, email: testEmail, token: "", want: "jira: email and token are required"},
	} {
		t.Run(name, func(t *testing.T) {
			store := secret.NewMemory()

			err := jira.Save(tt.host, store, tt.email, tt.token)

			if err == nil || err.Error() != tt.want {
				t.Fatalf("Save() error = %v, want %q", err, tt.want)
			}
			if _, getErr := store.Get(jira.KeyringService, tt.host); !errors.Is(getErr, secret.ErrNotFound) {
				t.Errorf("Save() stored an entry despite failing (Get error = %v)", getErr)
			}
		})
	}
}

func TestSave_StoreFailureIsWrappedWithoutTheToken(t *testing.T) {
	cause := errors.New("keychain locked")

	err := jira.Save(testHost, failingStore{err: cause}, testEmail, testToken)

	const want = "jira: saving credentials for acme.atlassian.net: keychain locked"
	if err == nil || err.Error() != want {
		t.Fatalf("Save() error = %v, want %q", err, want)
	}
	if !errors.Is(err, cause) {
		t.Errorf("Save() error does not wrap its cause")
	}
}

func TestForget_DeletesTheEntry(t *testing.T) {
	store := secret.NewMemory()
	if err := jira.Save(testHost, store, testEmail, testToken); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	if err := jira.Forget(testHost, store); err != nil {
		t.Fatalf("Forget() error = %v", err)
	}

	if _, err := store.Get(jira.KeyringService, testHost); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("entry still present after Forget (Get error = %v)", err)
	}
	got, err := jira.Resolve(testHost, env(nil), store)
	if err != nil || got != (jira.Credentials{}) {
		t.Errorf("Resolve() after Forget = %v, %v, want zero Credentials, nil", got, err)
	}
}

func TestForget_MissingEntryPassesErrNotFoundThrough(t *testing.T) {
	err := jira.Forget(testHost, secret.NewMemory())

	if err != secret.ErrNotFound {
		t.Errorf("Forget() error = %v, want exactly secret.ErrNotFound", err)
	}
}

func TestForget_OtherFailuresAreWrapped(t *testing.T) {
	cause := errors.New("keychain locked")

	err := jira.Forget(testHost, failingStore{err: cause})

	const want = "jira: deleting stored credentials for acme.atlassian.net: keychain locked"
	if err == nil || err.Error() != want {
		t.Fatalf("Forget() error = %v, want %q", err, want)
	}
	if !errors.Is(err, cause) {
		t.Errorf("Forget() error does not wrap its cause")
	}
}

func TestForget_EmptyHost(t *testing.T) {
	err := jira.Forget("", secret.NewMemory())

	if err == nil || err.Error() != "jira: server host is required" {
		t.Errorf("Forget() error = %v, want %q", err, "jira: server host is required")
	}
}

func TestCredentials_FormattingRedactsTheToken(t *testing.T) {
	creds := jira.Credentials{Email: testEmail, Token: testToken, Source: jira.SourceKeyring}
	type wrapper struct {
		Creds jira.Credentials
		Ptr   *jira.Credentials
	}

	const want = "jira.Credentials{Email:usuario@example.com Token:[redacted] Source:keyring}"

	for _, verb := range []string{"%v", "%+v", "%s", "%#v", "%q", "%d", "%x", "%X"} {
		for name, value := range map[string]any{
			"value":   creds,
			"pointer": &creds,
			"nested":  wrapper{Creds: creds, Ptr: &creds},
			"slice":   []jira.Credentials{creds},
		} {
			got := fmt.Sprintf(verb, value)
			if strings.Contains(got, testToken) {
				t.Errorf("Sprintf(%q, %s) leaks the token: %s", verb, name, got)
			}
			if strings.Contains(strings.ToLower(got), fmt.Sprintf("%x", testToken)) {
				t.Errorf("Sprintf(%q, %s) leaks the hex-encoded token: %s", verb, name, got)
			}
		}
	}

	for _, verb := range []string{"%v", "%+v", "%s", "%#v"} {
		if got := fmt.Sprintf(verb, creds); got != want {
			t.Errorf("Sprintf(%q) = %q, want %q", verb, got, want)
		}
	}
	if got := creds.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if got := creds.GoString(); got != want {
		t.Errorf("GoString() = %q, want %q", got, want)
	}
	if got := fmt.Sprint(errors.New("x"), creds); strings.Contains(got, testToken) {
		t.Errorf("Sprint leaks the token: %s", got)
	}
}

func TestCredentials_ZeroValueFormatting(t *testing.T) {
	const want = "jira.Credentials{Email: Token:[redacted] Source:none}"
	if got := fmt.Sprintf("%v", jira.Credentials{}); got != want {
		t.Errorf("Sprintf(%%v) = %q, want %q", got, want)
	}
}
