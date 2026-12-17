package fixtures

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

type Store interface {
	Put(key string, val []byte) error
}

type taskExecutor struct {
	store  Store
	prefix string
}

func (e *taskExecutor) run(key string, val []byte) error {
	return e.store.Put(e.prefix+key, val)
}

type OrderService struct {
	store  Store
	prefix string
	Now    func() time.Time // alint-expect: test-only exported function hook with nil-fallback getter
}

func (s *OrderService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// alint-expect: per-call wrapper reconstruction from receiver fields
func (s *OrderService) executor() *taskExecutor {
	return &taskExecutor{
		store:  s.store,
		prefix: s.prefix,
	}
}

// alint-expect: ad-hoc private parameter-bag struct with no methods or tags
type syncBundle struct {
	id       string
	payload  []byte
	attempt  int
	deadline time.Time
}

func (s *OrderService) Sync(id string, payload []byte) error {
	b := syncBundle{
		id:       id,
		payload:  payload,
		attempt:  1,
		deadline: s.now().Add(time.Minute),
	}
	if err := s.validateBundle(b); err != nil {
		return err
	}
	return s.commitBundle(b)
}

func (s *OrderService) validateBundle(b syncBundle) error {
	if b.id == "" || b.deadline.IsZero() {
		return errors.New("invalid sync input")
	}
	return nil
}

func (s *OrderService) commitBundle(b syncBundle) error {
	return s.executor().run(b.id, b.payload)
}

type OrderSummary struct {
	ID        string
	Status    string
	ItemCount int
	UpdatedAt time.Time
}

// alint-expect: fallible helper returns non-trivial struct by value on error
func loadSummary(path string) (OrderSummary, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) { // alint-expect: unguarded error classification before `if err != nil`
		return OrderSummary{}, nil
	}
	if err != nil {
		return OrderSummary{}, err
	}
	return OrderSummary{
		ID:     path,
		Status: string(data),
	}, nil
}

// alint-expect: exported one-line pass-through wrapper
func CleanPath(p string) string {
	return filepath.Clean(p)
}
