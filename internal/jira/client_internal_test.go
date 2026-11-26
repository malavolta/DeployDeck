package jira

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

// These assertions need the unexported http.Client the Client really uses;
// behavior is covered through the public interface in client_test.go.

func TestNewClient_DefaultHTTPClientHasTimeoutAndRefusesRedirects(t *testing.T) {
	client, err := NewClient("https://x.atlassian.net", Credentials{Email: "e", Token: "t"}, nil)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	if client.http.Timeout != 15*time.Second {
		t.Errorf("Timeout = %v, want 15s", client.http.Timeout)
	}
	if client.http.CheckRedirect == nil {
		t.Fatalf("CheckRedirect is nil: redirects would be followed")
	}
	if got := client.http.CheckRedirect(nil, nil); !errors.Is(got, http.ErrUseLastResponse) {
		t.Errorf("CheckRedirect() = %v, want http.ErrUseLastResponse", got)
	}
}

func TestNewClient_SuppliedHTTPClientIsCopiedAndHardened(t *testing.T) {
	followAll := func(*http.Request, []*http.Request) error { return nil }
	tests := []struct {
		name        string
		supplied    *http.Client
		wantTimeout time.Duration
	}{
		{name: "no timeout gets the 15s default", supplied: &http.Client{CheckRedirect: followAll}, wantTimeout: 15 * time.Second},
		{name: "caller's timeout is kept", supplied: &http.Client{Timeout: 3 * time.Second, CheckRedirect: followAll}, wantTimeout: 3 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.supplied.Timeout

			client, err := NewClient("https://x.atlassian.net", Credentials{Email: "e", Token: "t"}, tt.supplied)
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}

			if client.http == tt.supplied {
				t.Fatalf("Client uses the caller's http.Client instead of a copy")
			}
			if client.http.Timeout != tt.wantTimeout {
				t.Errorf("Timeout = %v, want %v", client.http.Timeout, tt.wantTimeout)
			}
			if got := client.http.CheckRedirect(nil, nil); !errors.Is(got, http.ErrUseLastResponse) {
				t.Errorf("CheckRedirect() = %v, want http.ErrUseLastResponse", got)
			}
			// The caller's own client still follows redirects and keeps its timeout.
			if got := tt.supplied.CheckRedirect(nil, nil); got != nil {
				t.Errorf("caller's CheckRedirect() = %v, want nil (unchanged)", got)
			}
			if tt.supplied.Timeout != before {
				t.Errorf("caller's Timeout = %v, want %v (unchanged)", tt.supplied.Timeout, before)
			}
		})
	}
}
