package cloud

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
			if !strings.HasPrefix(name, "gca-") || !legacyMachineName.MatchString(name) {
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
			if !strings.HasPrefix(string(k), "attempt:") {
				names = append(names, string(k))
			}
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

// reserve commits a possible billable create and its recovery name together.
// A crash immediately before Create conservatively spends one attempt.
func (s *dispatcherState) reserve(name string, id int64, attempt int) error {
	if s.db == nil {
		return nil
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(s.scope)
		if err := b.Put([]byte(name), []byte{1}); err != nil {
			return err
		}
		return b.Put(attemptKey(id), []byte{byte(attempt)})
	})
}

func attemptKey(id int64) []byte { return []byte(fmt.Sprintf("attempt:%d", id)) }

func (s *dispatcherState) attempts() (map[int64]int, error) {
	result := map[int64]int{}
	if s.db == nil {
		return result, nil
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(s.scope).ForEach(func(k, v []byte) error {
			key, ok := strings.CutPrefix(string(k), "attempt:")
			if !ok {
				return nil
			}
			id, err := strconv.ParseInt(key, 10, 64)
			if err != nil || len(v) != 1 || v[0] == 0 || v[0] > githubAttempts {
				return fmt.Errorf("invalid attempt record %q", k)
			}
			result[id] = int(v[0])
			return nil
		})
	})
	return result, err
}

func (s *dispatcherState) forget(id int64) error {
	if s.db == nil {
		return nil
	}
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(s.scope).Delete(attemptKey(id)) })
}
