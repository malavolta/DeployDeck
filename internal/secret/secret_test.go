package secret_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/malavolta/DeployDeck/internal/secret"
)

// storeContract is the behavior every Store must have. It never touches the
// real operating-system credential store: callers pass the memory store or
// the keyring store AFTER keyring.MockInit().
func storeContract(t *testing.T, store secret.Store) {
	t.Helper()

	if _, err := store.Get("svc", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Fatalf("Get() on empty store error = %v, want ErrNotFound", err)
	}
	if err := store.Delete("svc", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Fatalf("Delete() on empty store error = %v, want ErrNotFound", err)
	}

	if err := store.Set("svc", "acct", "first"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if got, err := store.Get("svc", "acct"); err != nil || got != "first" {
		t.Fatalf("Get() = %q, %v, want %q, nil", got, err, "first")
	}

	if err := store.Set("svc", "acct", "second"); err != nil {
		t.Fatalf("Set() overwrite error = %v", err)
	}
	if got, err := store.Get("svc", "acct"); err != nil || got != "second" {
		t.Fatalf("Get() after overwrite = %q, %v, want %q, nil", got, err, "second")
	}

	// Entries are keyed by BOTH service and account.
	if _, err := store.Get("svc", "other"); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("Get() other account error = %v, want ErrNotFound", err)
	}
	if _, err := store.Get("other", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("Get() other service error = %v, want ErrNotFound", err)
	}

	if err := store.Delete("svc", "acct"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Get("svc", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("Get() after Delete error = %v, want ErrNotFound", err)
	}
	if err := store.Delete("svc", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("second Delete() error = %v, want ErrNotFound", err)
	}
}

func TestMemory_Contract(t *testing.T) {
	storeContract(t, secret.NewMemory())
}

func TestMemory_StoresAreIndependent(t *testing.T) {
	a, b := secret.NewMemory(), secret.NewMemory()
	if err := a.Set("svc", "acct", "v"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if _, err := b.Get("svc", "acct"); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("second store Get() error = %v, want ErrNotFound", err)
	}
}

func TestKeyring_Contract(t *testing.T) {
	keyring.MockInit()

	storeContract(t, secret.NewKeyring())
}

func TestKeyring_WritesThroughToTheLibrary(t *testing.T) {
	keyring.MockInit()

	if err := secret.NewKeyring().Set("svc", "acct", "v"); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	got, err := keyring.Get("svc", "acct")
	if err != nil || got != "v" {
		t.Errorf("keyring.Get() = %q, %v, want %q, nil", got, err, "v")
	}
}

func TestKeyring_NotFoundIsMappedNotWrapped(t *testing.T) {
	keyring.MockInit()
	store := secret.NewKeyring()

	_, err := store.Get("svc", "missing")
	if err != secret.ErrNotFound {
		t.Errorf("Get() error = %v, want exactly secret.ErrNotFound", err)
	}
	if err := store.Delete("svc", "missing"); err != secret.ErrNotFound {
		t.Errorf("Delete() error = %v, want exactly secret.ErrNotFound", err)
	}
}

func TestKeyring_OtherErrorsAreWrappedWithoutTheValue(t *testing.T) {
	cause := errors.New("no credential store on this machine")
	keyring.MockInitWithError(cause)
	t.Cleanup(keyring.MockInit)
	store := secret.NewKeyring()

	const value = "s3cr3t-value"

	_, getErr := store.Get("svc", "acct")
	setErr := store.Set("svc", "acct", value)
	delErr := store.Delete("svc", "acct")

	for _, tt := range []struct {
		op   string
		err  error
		want string
	}{
		{op: "Get", err: getErr, want: "secret: reading the credential store: no credential store on this machine"},
		{op: "Set", err: setErr, want: "secret: writing to the credential store: no credential store on this machine"},
		{op: "Delete", err: delErr, want: "secret: deleting from the credential store: no credential store on this machine"},
	} {
		if tt.err == nil {
			t.Errorf("%s() error = nil, want %q", tt.op, tt.want)
			continue
		}
		if tt.err.Error() != tt.want {
			t.Errorf("%s() error = %q, want %q", tt.op, tt.err.Error(), tt.want)
		}
		if !errors.Is(tt.err, cause) {
			t.Errorf("%s() error does not wrap its cause", tt.op)
		}
		if errors.Is(tt.err, secret.ErrNotFound) {
			t.Errorf("%s() error must not be ErrNotFound", tt.op)
		}
		if strings.Contains(tt.err.Error(), value) {
			t.Errorf("%s() error leaks the secret value", tt.op)
		}
	}
}
