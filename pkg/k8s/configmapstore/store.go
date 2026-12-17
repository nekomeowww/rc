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

// Package configmapstore provides a generic, lock-free hot-reloading ConfigMap
// store, validation interfaces, struct merging helpers, and a controller-runtime
// ConfigMap reconciler reusable across Kubernetes operators.
package configmapstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	"dario.cat/mergo"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"
)

// Validator is implemented by top-level operator configuration structs.
type Validator interface {
	Validate() field.ErrorList
}

// FieldValidator is implemented by nested configuration structs so each member
// validates its own invariants under its field.Path.
type FieldValidator interface {
	Validate(fldPath *field.Path) field.ErrorList
}

// FieldCheck pairs a child field name with its FieldValidator for ValidateFields.
type FieldCheck struct {
	Name      string
	Validator FieldValidator
}

// ValidateFields runs each non-nil FieldValidator under its child path and
// aggregates all resulting field errors.
func ValidateFields(parent *field.Path, checks ...FieldCheck) field.ErrorList {
	var errs field.ErrorList

	for _, check := range checks {
		if check.Validator == nil {
			continue
		}

		var child *field.Path
		if parent == nil {
			child = field.NewPath(check.Name)
		} else {
			child = parent.Child(check.Name)
		}

		errs = append(errs, check.Validator.Validate(child)...)
	}

	return errs
}

// DeepCopyStruct returns a deep copy of in via JSON round-trip so nested maps,
// slices, and pointer fields are not aliased across merges or reloads.
func DeepCopyStruct[T any](in T) (T, error) {
	var out T

	raw, err := json.Marshal(in)
	if err != nil {
		return out, fmt.Errorf("marshal config for deep copy: %w", err)
	}

	err = json.Unmarshal(raw, &out)
	if err != nil {
		return out, fmt.Errorf("unmarshal config for deep copy: %w", err)
	}

	return out, nil
}

// MergeStruct overlays non-zero fields from src onto dst using dario.cat/mergo.
func MergeStruct[T any](dst *T, src T) error {
	err := mergo.Merge(dst, src, mergo.WithOverride)
	if err != nil {
		return fmt.Errorf("merge config struct: %w", err)
	}

	return nil
}

// DecodeStrictYAML decodes YAML into T using strict field checking.
// Empty or whitespace-only input returns the zero value of T without error.
func DecodeStrictYAML[T any](raw []byte) (T, error) {
	var cfg T
	if len(bytes.TrimSpace(raw)) == 0 {
		return cfg, nil
	}

	err := yaml.UnmarshalStrict(raw, &cfg)
	if err != nil {
		return cfg, fmt.Errorf("decode strict YAML: %w", err)
	}

	return cfg, nil
}

// Snapshot is an immutable, validated view of the active configuration.
type Snapshot[T any] struct {
	Generation      uint64
	ResourceVersion string
	Config          T
}

// StoreOption configures a Store constructed by NewStore.
type StoreOption[T any] func(*storeOptions[T])

type storeOptions[T any] struct {
	explicitOverlay *T
	initialYAML     []byte
	initialRV       string
	decode          func([]byte) (T, error)
	clone           func(T) (T, error)
	merge           func(base, overlay T) (T, error)
	prepare         func(*T) error
	onUpdate        func(prev, next *Snapshot[T])
}

// WithExplicitOverlay sets a highest-precedence overlay applied after YAML
// (precedence: base < YAML < explicitOverlay).
func WithExplicitOverlay[T any](overlay T) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.explicitOverlay = &overlay
	}
}

// WithInitialYAML seeds the Store with initial YAML bytes and resource version.
func WithInitialYAML[T any](raw []byte, resourceVersion string) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.initialYAML = bytes.Clone(raw)
		o.initialRV = resourceVersion
	}
}

// WithDecoder overrides the YAML decoder (defaults to DecodeStrictYAML).
func WithDecoder[T any](fn func([]byte) (T, error)) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.decode = fn
	}
}

// WithCloner overrides how base and overlays are deep-copied before merging
// (defaults to DeepCopyStruct).
func WithCloner[T any](fn func(T) (T, error)) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.clone = fn
	}
}

// WithMerger overrides how overlays are merged onto base (defaults to MergeStruct).
func WithMerger[T any](fn func(base, overlay T) (T, error)) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.merge = fn
	}
}

// WithPrepare registers a hook called after validation and before publishing
// the new Snapshot (for example, compiling CEL programs).
func WithPrepare[T any](fn func(*T) error) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.prepare = fn
	}
}

// WithOnUpdate registers a callback invoked after every subsequent successful reload.
func WithOnUpdate[T any](fn func(prev, next *Snapshot[T])) StoreOption[T] {
	return func(o *storeOptions[T]) {
		o.onUpdate = fn
	}
}

// Store holds the active validated Snapshot[T] for lock-free concurrent reads
// and serialized, transactional hot reloads.
type Store[T any] struct {
	mu              sync.Mutex
	base            T
	explicitOverlay *T
	decode          func([]byte) (T, error)
	merge           func(base, overlay T) (T, error)
	prepare         func(*T) error
	onUpdate        func(prev, next *Snapshot[T])
	current         atomic.Pointer[Snapshot[T]]
}

// NewStore builds a Store seeded with base and any configured initial YAML and
// explicit overlay. It returns an error if decoding, merging, validation, or
// preparation fails.
func NewStore[T any](base T, opts ...StoreOption[T]) (*Store[T], error) {
	cfg := storeOptions[T]{
		decode: DecodeStrictYAML[T],
		clone:  DeepCopyStruct[T],
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.merge == nil {
		cloner := cfg.clone
		cfg.merge = func(dst, overlay T) (T, error) {
			out, err := cloner(dst)
			if err != nil {
				return out, err
			}

			overlayCopy, err := cloner(overlay)
			if err != nil {
				return out, err
			}

			err = MergeStruct(&out, overlayCopy)

			return out, err
		}
	}

	baseCopy, err := cfg.clone(base)
	if err != nil {
		return nil, fmt.Errorf("clone base config: %w", err)
	}

	var overlayCopy *T
	if cfg.explicitOverlay != nil {
		cloned, cloneErr := cfg.clone(*cfg.explicitOverlay)
		if cloneErr != nil {
			return nil, fmt.Errorf("clone explicit overlay: %w", cloneErr)
		}

		overlayCopy = &cloned
	}

	store := &Store[T]{
		base:            baseCopy,
		explicitOverlay: overlayCopy,
		decode:          cfg.decode,
		merge:           cfg.merge,
		prepare:         cfg.prepare,
		onUpdate:        cfg.onUpdate,
	}

	_, err = store.ReloadFromYAML(cfg.initialYAML, cfg.initialRV)
	if err != nil {
		return nil, err
	}

	return store, nil
}

// Current returns the active immutable Snapshot without locking.
func (s *Store[T]) Current() *Snapshot[T] {
	return s.current.Load()
}

// ReloadFromYAML decodes raw YAML, merges base < YAML < explicitOverlay,
// validates when T implements Validator, runs any prepare hook, and atomically
// swaps the active Snapshot. On error, the previous Snapshot remains active.
func (s *Store[T]) ReloadFromYAML(raw []byte, resourceVersion string) (*Snapshot[T], error) {
	fromYAML, err := s.decode(raw)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()

	merged, err := s.merge(s.base, fromYAML)
	if err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("merge YAML config: %w", err)
	}

	if s.explicitOverlay != nil {
		merged, err = s.merge(merged, *s.explicitOverlay)
		if err != nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("merge explicit overlay: %w", err)
		}
	}

	if validator, ok := any(merged).(Validator); ok {
		if errs := validator.Validate(); len(errs) > 0 {
			s.mu.Unlock()
			return nil, fmt.Errorf("invalid config: %w", errs.ToAggregate())
		}
	} else if validator, ok := any(&merged).(Validator); ok {
		if errs := validator.Validate(); len(errs) > 0 {
			s.mu.Unlock()
			return nil, fmt.Errorf("invalid config: %w", errs.ToAggregate())
		}
	}

	if s.prepare != nil {
		err = s.prepare(&merged)
		if err != nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("prepare config: %w", err)
		}
	}

	prev := s.current.Load()

	var gen uint64 = 1
	if prev != nil {
		gen = prev.Generation + 1
	}

	next := &Snapshot[T]{
		Generation:      gen,
		ResourceVersion: resourceVersion,
		Config:          merged,
	}

	s.current.Store(next)
	onUpdate := s.onUpdate
	s.mu.Unlock()

	if prev != nil && onUpdate != nil {
		onUpdate(prev, next)
	}

	return next, nil
}
