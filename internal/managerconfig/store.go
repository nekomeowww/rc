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
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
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
	return func(s *Store) { s.environment = cloneManagerConfig(env) }
}

// NewStore builds a Store with precedence defaults < document < environment < explicit flags.
// It fails fast if initialYAML or the resolved configuration is invalid.
func NewStore(explicitOverlay ManagerConfig, initialYAML []byte, initialRV string, opts ...Option) (*Store, error) {
	store := &Store{
		base:            DefaultConfig(),
		explicitOverlay: cloneManagerConfig(explicitOverlay),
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

// ResolveForWorkspace resolves defaults and rollouts for ws against the active
// Snapshot and records rollout evaluation metrics when metrics is non-nil.
func (s *Store) ResolveForWorkspace(
	ctx context.Context,
	ws *workspacesv1alpha1.Workspace,
	metrics *RolloutMetrics,
) (*ResolvedHomeConfig, error) {
	snap := s.Current()
	if snap == nil {
		return nil, errors.New("manager config store is not configured")
	}

	target := snap.Resolved().ForWorkspace(ws)
	target.Rollouts.RecordMetrics(ctx, metrics)

	return target, nil
}

// ResolveForWarmPool resolves defaults and rollouts for pool against the active
// Snapshot and records rollout evaluation metrics when metrics is non-nil.
func (s *Store) ResolveForWarmPool(
	ctx context.Context,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	metrics *RolloutMetrics,
) (*ResolvedHomeConfig, error) {
	snap := s.Current()
	if snap == nil {
		return nil, errors.New("manager config store is not configured")
	}

	target := snap.Resolved().ForWarmPool(pool)
	target.Rollouts.RecordMetrics(ctx, metrics)

	return target, nil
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

	next, err := s.resolve(fromYAML)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}

	prev := s.current.Load()
	// needy has no protocol compatibility promise. Replacing daemon or runner
	// settings while Actors run can lose their run records; restart the manager
	// to change this namespace-wide contract. Other configuration still reloads.
	if prev != nil && !reflect.DeepEqual(prev.Config.Needy, next.Config.Needy) {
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

func (s *Store) resolve(document ManagerConfig) (*Snapshot, error) {
	next := &Snapshot{sources: make(map[string][]Origin)}
	layers := cfval.Cascade(
		cfval.From(Builtin, s.base),
		cfval.From(Document, document),
		cfval.From(Environment, s.environment),
		cfval.From(Explicit, s.explicitOverlay),
	)
	next.Config = resolveManagerConfig(layers.WithSources(next.sources))

	if errs := next.Config.Validate(); len(errs) > 0 {
		return nil, fmt.Errorf("invalid manager config: %w", errs.ToAggregate())
	}

	err := compileDefaults(&next.Config.Defaults)
	if err != nil {
		return nil, fmt.Errorf("compile defaults CEL expressions: %w", err)
	}

	err = next.Config.Rollouts.compile()
	if err != nil {
		return nil, fmt.Errorf("compile rollout CEL expressions: %w", err)
	}

	next.RuntimeConfigHash = next.Config.RuntimeConfigHash()
	next.RolloutsHash = next.Config.RolloutsHash()

	return next, nil
}
