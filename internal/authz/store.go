package authz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Store holds the current policy and reloads it when the file changes.
//
// Reloads are atomic: a request sees either the old or the new policy, never
// a mix. If a changed file fails to parse or validate, the previous policy
// stays in force and the error is logged, so a bad edit can't open access or
// lock everyone out.
type Store struct {
	file   string
	logger *slog.Logger

	current atomic.Pointer[Policy]

	mu   sync.Mutex // serializes Reload
	hash [sha256.Size]byte
}

// NewStore loads the policy from file. It fails if the initial load fails.
func NewStore(file string, logger *slog.Logger) (*Store, error) {
	s := &Store{file: file, logger: logger}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Policy returns the policy currently in force.
func (s *Store) Policy() *Policy { return s.current.Load() }

// File returns the path the policy is loaded from.
func (s *Store) File() string { return s.file }

// Reload re-reads the policy file. It reports whether the policy changed.
// On error the current policy is kept.
func (s *Store) Reload() (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, err := os.ReadFile(s.file)
	if err != nil {
		return false, fmt.Errorf("read policy: %w", err)
	}
	h := sha256.Sum256(b)
	if s.current.Load() != nil && bytes.Equal(h[:], s.hash[:]) {
		return false, nil
	}
	p, err := ParsePolicy(b)
	if err != nil {
		return false, fmt.Errorf("policy %s: %w", s.file, err)
	}
	s.current.Store(p)
	s.hash = h
	return true, nil
}

// Watch polls the policy file every interval until ctx is done, reloading it
// when its content changes. Polling (rather than inotify) works reliably with
// Kubernetes ConfigMap volumes, which update files by swapping a symlink.
func (s *Store) Watch(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			changed, err := s.Reload()
			switch {
			case err != nil:
				s.logger.Error("policy reload failed; keeping previous policy", "file", s.file, "error", err)
			case changed:
				p := s.Policy()
				s.logger.Info("policy reloaded", "file", s.file, "roles", len(p.Roles), "bindings", len(p.Bindings))
			}
		}
	}
}
