package secret

import (
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

// keyringStore is the Store backed by the operating system's credential
// store through go-keyring.
type keyringStore struct{}

// NewKeyring returns the Store backed by the operating system's credential
// store.
func NewKeyring() Store {
	return keyringStore{}
}

func (keyringStore) Get(service, account string) (string, error) {
	value, err := keyring.Get(service, account)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("secret: reading the credential store: %w", err)
	}
	return value, nil
}

func (keyringStore) Set(service, account, value string) error {
	if err := keyring.Set(service, account, value); err != nil {
		return fmt.Errorf("secret: writing to the credential store: %w", err)
	}
	return nil
}

func (keyringStore) Delete(service, account string) error {
	if err := keyring.Delete(service, account); err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("secret: deleting from the credential store: %w", err)
	}
	return nil
}
