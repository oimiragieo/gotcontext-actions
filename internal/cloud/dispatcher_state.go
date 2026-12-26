package cloud

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type dispatcherState struct {
	db    *bolt.DB
	scope []byte
}

func (g *GitHubRunner) openState() (*dispatcherState, error) {
	s := &dispatcherState{}
	if g.StateFile == "" {
		return s, nil
	}
	if err := os.MkdirAll(filepath.Dir(g.StateFile), 0700); err != nil {
		return nil, err
	}
	// Keep one writer for the whole dispatcher lifetime, including recovery.
	db, err := bolt.Open(g.StateFile+".db", 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	s.db = db
	s.scope = []byte(strings.ToLower(g.Repo) + "\x00" + g.Kind + "\x00" + g.StateScope)
	if err := s.initialize(g.StateFile); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

func (s *dispatcherState) initialize(file string) error {
	legacy, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(s.scope)
		if err != nil {
			return err
		}
		for _, name := range strings.Fields(string(legacy)) {
			if !strings.HasPrefix(name, "gca-") || !runID.MatchString(name) {
				return fmt.Errorf("invalid legacy machine name %q", name)
			}
			if err := b.Put([]byte(name), []byte{1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || len(legacy) == 0 {
		return err
	}
	// Clear only after durable import. Re-import after a crash is idempotent.
	return os.Truncate(file, 0)
}

func (s *dispatcherState) close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *dispatcherState) tracked() ([]string, error) {
	if s.db == nil {
		return nil, nil
	}
	var names []string
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(s.scope).ForEach(func(k, _ []byte) error {
			names = append(names, string(k))
			return nil
		})
	})
	return names, err
}

func (s *dispatcherState) track(name string, exists bool) error {
	if s.db == nil {
		return nil
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(s.scope)
		if exists {
			return b.Put([]byte(name), []byte{1})
		}
		return b.Delete([]byte(name))
	})
}
