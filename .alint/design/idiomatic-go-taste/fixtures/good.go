package fixtures

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type GoodStore interface {
	Put(key string, val []byte) error
}

type goodExecutor struct {
	store  GoodStore
	prefix string
}

func (e *goodExecutor) run(key string, val []byte) error {
	return e.store.Put(e.prefix+key, val)
}

// Plain exported config struct: should not be reported.
type ServiceConfig struct {
	Prefix  string
	Timeout time.Duration
}

// Serialization struct with tags: should not be reported.
type wireEvent struct {
	ID      string `json:"id"`
	Payload []byte `json:"payload"`
}

// Small 2-field value result struct: returning by value is idiomatic.
type SyncResult struct {
	Requeue bool
	After   time.Duration
}

type GoodOrderSummary struct {
	ID        string
	Status    string
	ItemCount int
	UpdatedAt time.Time
}

func (s *GoodOrderSummary) IsComplete() bool {
	return s.Status == "done"
}

type Option func(*GoodOrderService)

func WithClock(fn func() time.Time) Option {
	return func(s *GoodOrderService) {
		if fn != nil {
			s.now = fn
		}
	}
}

type GoodOrderService struct {
	exec *goodExecutor
	now  func() time.Time
}

func NewGoodOrderService(store GoodStore, cfg ServiceConfig, opts ...Option) *GoodOrderService {
	s := &GoodOrderService{
		exec: &goodExecutor{
			store:  store,
			prefix: cfg.Prefix,
		},
		now: time.Now,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Per-call builder incorporating call-specific arguments: should not be reported.
func (s *GoodOrderService) newEvent(id string, payload []byte) wireEvent {
	return wireEvent{
		ID:      id,
		Payload: payload,
	}
}

func (s *GoodOrderService) Sync(id string, payload []byte) (SyncResult, error) {
	deadline := s.now().Add(time.Minute)
	if id == "" || deadline.IsZero() {
		return SyncResult{}, errors.New("invalid sync input")
	}
	ev := s.newEvent(id, payload)
	if err := s.exec.run(ev.ID, ev.Payload); err != nil {
		return SyncResult{}, err
	}
	return SyncResult{Requeue: false}, nil
}

func loadGoodSummary(path string) (*GoodOrderSummary, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read summary %q: %w", path, err)
	}
	return &GoodOrderSummary{
		ID:     path,
		Status: string(data),
	}, nil
}

// Adds validation and error context: not a one-line pass-through.
func NormalizePath(p string) (string, error) {
	if p == "" {
		return "", errors.New("path must not be empty")
	}
	return filepath.Clean(p), nil
}

// Deprecated: use filepath.Clean directly.
func LegacyCleanPath(p string) string {
	return filepath.Clean(p)
}
