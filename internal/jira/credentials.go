// Package jira resolves DeployDeck's Jira credentials (environment first,
// then the operating system's credential store) and is the sole net/http
// boundary for Jira Cloud's REST API v3 (jira-auth, HU-022).
//
// The API token is a secret: nothing in this package logs or prints, no
// error it returns contains the token or the Authorization header, and
// Credentials/Client redact the token under every fmt verb.
package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/malavolta/DeployDeck/internal/secret"
)

// KeyringService is the credential-store service name of every DeployDeck
// Jira entry; the entry's account is the Jira server's host.
const KeyringService = "deploydeck-jira"

// EnvEmail/EnvToken are the only environment variables credentials are read
// from. JIRA_API_TOKEN is deliberately NOT read: a stale value of it is what
// once made a check look authenticated when it was not.
const (
	EnvEmail = "DEPLOYDECK_JIRA_EMAIL"
	EnvToken = "DEPLOYDECK_JIRA_TOKEN"
)

// Source says where resolved credentials came from.
type Source int

const (
	// SourceNone means there are no credentials.
	SourceNone Source = iota
	// SourceEnvironment means EnvEmail and EnvToken.
	SourceEnvironment
	// SourceKeyring means the operating system's credential store.
	SourceKeyring
)

// String returns "none", "environment" or "keyring".
func (s Source) String() string {
	switch s {
	case SourceEnvironment:
		return "environment"
	case SourceKeyring:
		return "keyring"
	default:
		return "none"
	}
}

// Credentials are a Jira account e-mail and API token plus where they came
// from. The zero value (Source == SourceNone) means "no credentials".
//
// Token never leaves through formatting or JSON encoding: Format covers
// every fmt verb (also when a Credentials is nested in another value) and
// the json tag keeps it out of encoding/json output.
type Credentials struct {
	Email  string
	Token  string `json:"-"`
	Source Source
}

// String renders the e-mail and source with the token redacted.
func (c Credentials) String() string {
	return "jira.Credentials{Email:" + c.Email + " Token:[redacted] Source:" + c.Source.String() + "}"
}

// GoString is the %#v form; it is redacted exactly like String.
func (c Credentials) GoString() string {
	return c.String()
}

// Format makes EVERY fmt verb print the redacted form. Without it, verbs
// fmt does not route through String/GoString (for example %d or %x) would
// fall back to printing the struct's fields, token included.
func (c Credentials) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, c.String())
}

// storedCredentials is the JSON value of a credential-store entry:
// {"email":"…","token":"…"}.
type storedCredentials struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

var errHostRequired = errors.New("jira: server host is required")

// Resolve returns the credentials to use for the Jira server at host, in
// order: the environment (EnvEmail and EnvToken, only when both are
// non-empty; exactly one of them set is an error), then the credential-store
// entry for host. When neither has any it returns the zero Credentials
// (Source == SourceNone) and a nil error. getenv is os.Getenv in production.
func Resolve(host string, getenv func(string) string, store secret.Store) (Credentials, error) {
	email, token := getenv(EnvEmail), getenv(EnvToken)
	if (email == "") != (token == "") {
		return Credentials{}, fmt.Errorf("jira: set both %s and %s, or neither", EnvEmail, EnvToken)
	}
	if email != "" {
		return Credentials{Email: email, Token: token, Source: SourceEnvironment}, nil
	}

	if host == "" {
		return Credentials{}, errHostRequired
	}

	value, err := store.Get(KeyringService, host)
	if errors.Is(err, secret.ErrNotFound) {
		return Credentials{}, nil
	}
	if err != nil {
		return Credentials{}, fmt.Errorf("jira: reading stored credentials for %s: %w", host, err)
	}

	// The decode error is deliberately dropped, never wrapped: it could
	// quote part of the stored value, which contains the token.
	var stored storedCredentials
	if json.Unmarshal([]byte(value), &stored) != nil || stored.Email == "" || stored.Token == "" {
		return Credentials{}, fmt.Errorf("jira: stored credentials for %s are unreadable; run: deploydeck jira login", host)
	}

	return Credentials{Email: stored.Email, Token: stored.Token, Source: SourceKeyring}, nil
}

// Save writes (or replaces) the credential-store entry for host.
func Save(host string, store secret.Store, email, token string) error {
	if host == "" {
		return errHostRequired
	}
	if email == "" || token == "" {
		return errors.New("jira: email and token are required")
	}

	value, err := json.Marshal(storedCredentials{Email: email, Token: token})
	if err != nil {
		// Not wrapped: an encoding error could quote the value.
		return fmt.Errorf("jira: encoding credentials for %s", host)
	}

	if err := store.Set(KeyringService, host, string(value)); err != nil {
		return fmt.Errorf("jira: saving credentials for %s: %w", host, err)
	}
	return nil
}

// Forget deletes the credential-store entry for host. secret.ErrNotFound
// passes through unchanged when there was none.
func Forget(host string, store secret.Store) error {
	if host == "" {
		return errHostRequired
	}

	err := store.Delete(KeyringService, host)
	if err == nil || errors.Is(err, secret.ErrNotFound) {
		return err
	}
	return fmt.Errorf("jira: deleting stored credentials for %s: %w", host, err)
}
