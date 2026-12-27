package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/gotd/td/session"
)

// Each process uses one session file, shared by multiple Telegram clients.
// Serialize logout with every writer. A reconnect from an old client must
// neither recreate the deleted session nor pick up a later user's session.
var sessionFile struct {
	sync.Mutex
	generation uint64
}

type privateSessionStorage struct {
	path       string
	generation uint64
}

func removeSavedSession(path string) error {
	sessionFile.Lock()
	defer sessionFile.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("auth: remove session.json: %w", err)
	}
	sessionFile.generation++
	return nil
}

var _ session.Storage = (*privateSessionStorage)(nil)

func (s *privateSessionStorage) LoadSession(_ context.Context) ([]byte, error) {
	sessionFile.Lock()
	defer sessionFile.Unlock()
	if s.generation != sessionFile.generation {
		return nil, session.ErrNotFound
	}

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, session.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read session: %w", err)
	}
	return data, nil
}

func (s *privateSessionStorage) StoreSession(_ context.Context, data []byte) error {
	sessionFile.Lock()
	defer sessionFile.Unlock()
	if s.generation != sessionFile.generation {
		return errors.New("Telegram session closed")
	}

	return writePrivateFile(s.path, data)
}
