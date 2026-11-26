package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// requestTimeout bounds a whole request (connect, headers and body) when
// the http.Client in use has no timeout of its own.
const requestTimeout = 15 * time.Second

// maxResponseBodyBytes bounds how much of a response is read, so a hostile
// or huge response cannot exhaust memory (mirrors internal/ai's client).
const maxResponseBodyBytes = 1 << 20 // 1 MiB

const (
	myselfPath  = "/rest/api/3/myself"
	projectPath = "/rest/api/3/project/"
)

// projectKeyPattern is the shape of a Jira project key, the same one the
// config validation enforces (config: jira.project). The client checks it
// again so that no caller can reshape the request path with a key. Go's `$`
// (without the m flag) matches only at the very end of the text.
var projectKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// ErrUnauthorized means Jira rejected the credentials (401 or 403 from the
// identity call).
var ErrUnauthorized = errors.New("jira: credentials rejected")

// User is the Jira account the credentials belong to.
type User struct {
	AccountID   string
	DisplayName string
}

// Client talks to one Jira Cloud site over https with HTTP Basic auth
// (e-mail and API token). It never follows redirects, so the credentials
// are only ever sent to the configured host.
type Client struct {
	baseURL string // "https://host[:port]", no trailing slash
	email   string
	token   string
	http    *http.Client
}

// NewClient returns a Client for server, which must be an https URL with a
// host (anything else is rejected, so credentials can never travel in clear
// text). Only the scheme and host of server are used.
//
// When httpClient is nil a client with a 15-second timeout is built.
// Otherwise httpClient is COPIED (the caller's value is never mutated) and
// the copy gets the 15-second timeout when it has none. Either way the
// client in use refuses to follow redirects.
func NewClient(server string, creds Credentials, httpClient *http.Client) (*Client, error) {
	parsed, err := url.Parse(server)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		// err is deliberately dropped: url.Parse errors quote their input,
		// and a mistyped server could carry user info.
		return nil, errors.New("jira: server must be an https URL")
	}

	var hardened http.Client
	if httpClient != nil {
		hardened = *httpClient
	}
	if hardened.Timeout == 0 {
		hardened.Timeout = requestTimeout
	}
	hardened.CheckRedirect = refuseRedirect

	return &Client{
		baseURL: "https://" + parsed.Host,
		email:   creds.Email,
		token:   creds.Token,
		http:    &hardened,
	}, nil
}

// refuseRedirect makes the http.Client hand back the 3xx response itself,
// which the callers then report as an unexpected status.
func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// String names the server only; the credentials are never rendered.
func (c Client) String() string {
	return "jira.Client{" + c.baseURL + "}"
}

// GoString is the %#v form; it is redacted exactly like String.
func (c Client) GoString() string {
	return c.String()
}

// Format makes EVERY fmt verb print the redacted form: Client's fields are
// unexported, so without it fmt would print the token field as is.
func (c Client) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, c.String())
}

// Myself checks the credentials' identity with GET /rest/api/3/myself:
// 200 with a non-empty accountId is the authenticated account, 401 or 403
// is ErrUnauthorized, anything else is an error naming the status. A 200
// without an accountId (`{}`, `null`, a login page) is a malformed response,
// never an identity.
func (c *Client) Myself(ctx context.Context) (User, error) {
	status, body, err := c.get(ctx, myselfPath)
	if err != nil {
		return User{}, err
	}

	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return User{}, ErrUnauthorized
	default:
		return User{}, unexpectedStatus(status, myselfPath)
	}

	var decoded struct {
		AccountID   string `json:"accountId"`
		DisplayName string `json:"displayName"`
	}
	if json.Unmarshal(body, &decoded) != nil || decoded.AccountID == "" {
		// The decode error is dropped, never wrapped: it describes the
		// response body, which a hostile server controls.
		return User{}, fmt.Errorf("jira: malformed response from %s", myselfPath)
	}

	return User{AccountID: decoded.AccountID, DisplayName: decoded.DisplayName}, nil
}

// ProjectVisible reports whether the account can see project key, with
// GET /rest/api/3/project/<key>: 200 is visible, 404 is not visible,
// anything else is an error naming the status. A key that is not shaped
// like a project key is refused with a fixed message (the key is not quoted)
// and no request is sent.
func (c *Client) ProjectVisible(ctx context.Context, key string) (bool, error) {
	if !projectKeyPattern.MatchString(key) {
		return false, errors.New("jira: invalid project key")
	}
	path := projectPath + url.PathEscape(key)

	status, _, err := c.get(ctx, path)
	if err != nil {
		return false, err
	}

	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, unexpectedStatus(status, path)
	}
}

// unexpectedStatus names the path only: never the full URL, never headers.
func unexpectedStatus(status int, path string) error {
	return fmt.Errorf("jira: unexpected status %d from %s", status, path)
}

// get sends an authenticated GET for path (already escaped), without a
// query string. See getQuery.
func (c *Client) get(ctx context.Context, path string) (int, []byte, error) {
	return c.getQuery(ctx, path, "")
}

// getQuery sends an authenticated GET for path (already escaped) plus
// rawQuery (already encoded, "" for none) and returns the status with at
// most maxResponseBodyBytes of the body. The body is read only for a 200,
// the one status whose body a caller uses. Its own error texts name the
// path only, never the query.
func (c *Client) getQuery(ctx context.Context, path, rawQuery string) (int, []byte, error) {
	target := c.baseURL + path
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("jira: building request for %s: %w", path, err)
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")

	// A transport error is a *url.Error: it names the method and URL (which
	// has no user info) and its cause, never the request headers.
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("jira: requesting %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return 0, nil, fmt.Errorf("jira: reading response from %s: %w", path, err)
	}
	return resp.StatusCode, body, nil
}
