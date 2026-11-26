// Package secret is DeployDeck's credential-store boundary: the ONLY
// package in the module allowed to import github.com/zalando/go-keyring
// (macOS Keychain, Windows Credential Manager, Linux Secret Service).
// Everything else talks to the Store interface, so tests of other packages
// use NewMemory and never touch the operating system's credential store.
//
// Nothing in this package logs, prints, or formats a secret value into an
// error.
package secret

import "errors"

// ErrNotFound is returned by Get and Delete when the entry does not exist.
var ErrNotFound = errors.New("secret: not found")

// Store keeps one secret value per (service, account) pair.
type Store interface {
	// Get returns the stored value, or ErrNotFound when it is absent.
	Get(service, account string) (string, error)
	// Set stores value, replacing any previous value of the entry.
	Set(service, account, value string) error
	// Delete removes the entry, or returns ErrNotFound when it is absent.
	Delete(service, account string) error
}
