package secret

import "sync"

type memoryKey struct{ service, account string }

// memoryStore is an in-process Store; nothing leaves the process.
type memoryStore struct {
	mu      sync.Mutex
	entries map[memoryKey]string
}

// NewMemory returns an empty in-memory Store, for tests of other packages.
func NewMemory() Store {
	return &memoryStore{entries: map[memoryKey]string{}}
}

func (m *memoryStore) Get(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	value, ok := m.entries[memoryKey{service, account}]
	if !ok {
		return "", ErrNotFound
	}
	return value, nil
}

func (m *memoryStore) Set(service, account, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.entries[memoryKey{service, account}] = value
	return nil
}

func (m *memoryStore) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := memoryKey{service, account}
	if _, ok := m.entries[key]; !ok {
		return ErrNotFound
	}
	delete(m.entries, key)
	return nil
}
