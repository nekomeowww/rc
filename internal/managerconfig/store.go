/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package managerconfig

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/nekomeowww/rc/pkg/cfval"
)

// Snapshot is an immutable, validated view of the effective manager configuration.
type Snapshot struct {
	sources           map[string][]Origin
	Generation        uint64
	ResourceVersion   string
	Config            ManagerConfig
	RuntimeConfigHash string
	RolloutsHash      string
}

// Store holds the active ManagerConfig Snapshot and supports lock-free reads
// alongside serialized, validated hot reloads.
type Store struct {
	mu              sync.Mutex
	base            ManagerConfig
	environment     ManagerConfig
	explicitOverlay ManagerConfig
	current         atomic.Pointer[Snapshot]
	onUpdate        func(prev, next *Snapshot)
}

// Option configures startup inputs for a Store.
type Option func(*Store)

// WithEnvironment supplies the supported environment overrides below explicit flags.
func WithEnvironment(env ManagerConfig) Option {
	return func(s *Store) { s.environment = cloneConfig(env) }
}

// NewStore builds a Store with precedence defaults < document < environment < explicit flags.
// It fails fast if initialYAML or the resolved configuration is invalid.
func NewStore(explicitOverlay ManagerConfig, initialYAML []byte, initialRV string, opts ...Option) (*Store, error) {
	store := &Store{
		base:            DefaultConfig(),
		explicitOverlay: cloneConfig(explicitOverlay),
	}

	for _, opt := range opts {
		opt(store)
	}

	_, err := store.ReloadFromYAML(initialYAML, initialRV)
	if err != nil {
		return nil, err
	}

	return store, nil
}

// NewStaticStore builds an initialized Store holding a single immutable
// Snapshot of cfg merged over DefaultConfig(), without YAML decoding or
// ConfigMap watching.
func NewStaticStore(cfg ManagerConfig) *Store {
	store := &Store{base: DefaultConfig(), explicitOverlay: cloneConfig(cfg)}
	next := store.resolve(ManagerConfig{})
	_ = compileDefaults(&next.Config.Defaults)
	_ = next.Config.Rollouts.compile()
	next.Generation = 1
	store.current.Store(next)

	return store
}

// SetOnUpdate registers a callback invoked after every successful reload.
func (s *Store) SetOnUpdate(fn func(prev, next *Snapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.onUpdate = fn
}

// Current returns the active immutable Snapshot without locking, or nil for a static caller without a Store.
func (s *Store) Current() *Snapshot {
	if s == nil {
		return nil
	}

	return s.current.Load()
}

// ReloadFromYAML decodes the document, applies the startup inputs,
// validates the result, and atomically swaps the active Snapshot.
// On error, the previous Snapshot remains active untouched.
func (s *Store) ReloadFromYAML(raw []byte, resourceVersion string) (*Snapshot, error) {
	fromYAML, err := DecodeYAML(raw)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()

	next := s.resolve(fromYAML)
	merged := &next.Config

	if errs := merged.Validate(); len(errs) > 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("invalid manager config: %w", errs.ToAggregate())
	}

	compileErr := compileDefaults(&merged.Defaults)
	if compileErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("compile defaults CEL expressions: %w", compileErr)
	}

	compileErr = merged.Rollouts.compile()
	if compileErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("compile rollout CEL expressions: %w", compileErr)
	}

	prev := s.current.Load()
	// needy has no protocol compatibility promise. Replacing daemon or runner
	// settings while Actors run can lose their run records; restart the manager
	// to change this namespace-wide contract. Other configuration still reloads.
	if prev != nil && !reflect.DeepEqual(prev.Config.Needy, merged.Needy) {
		s.mu.Unlock()
		return nil, errors.New("needy configuration changes require a manager restart")
	}

	var gen uint64 = 1
	if prev != nil {
		gen = prev.Generation + 1
	}

	next.Generation = gen
	next.ResourceVersion = resourceVersion
	s.current.Store(next)
	onUpdate := s.onUpdate
	s.mu.Unlock()

	if prev != nil && onUpdate != nil {
		onUpdate(prev, next)
	}

	return next, nil
}

func (s *Store) resolve(document ManagerConfig) *Snapshot {
	layers := cfval.Layers[Origin, *ManagerConfig]{
		{Source: Builtin, Data: &s.base},
		{Source: Document, Data: &document},
		{Source: Environment, Data: &s.environment},
		{Source: Explicit, Data: &s.explicitOverlay},
	}

	next := &Snapshot{sources: make(map[string][]Origin)}
	for _, layer := range layers {
		o := overlay{origin: layer.Source, sources: next.sources}
		o.apply(&next.Config, *layer.Data)
	}

	next.RuntimeConfigHash = next.Config.RuntimeConfigHash()
	next.RolloutsHash = next.Config.RolloutsHash()

	return next
}
