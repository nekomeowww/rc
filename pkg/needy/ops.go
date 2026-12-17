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

package needy

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	defaultCallTimeout   = 30 * time.Second
	defaultCreateTimeout = 20 * time.Minute
	defaultStopGrace     = 10 * time.Second
)

// ClientOption configures a Client wrapping a Daemon.
type ClientOption func(*Client)

// WithCallTimeout sets the per-RPC timeout for quick daemon calls.
func WithCallTimeout(d time.Duration) ClientOption {
	return func(c *Client) {
		if d > 0 {
			c.callTimeout = d
		}
	}
}

// WithCreateTimeout sets the timeout for CreateRun, which may wait for a
// runner to connect and prepare an image.
func WithCreateTimeout(d time.Duration) ClientOption {
	return func(c *Client) {
		if d > 0 {
			c.createTimeout = d
		}
	}
}

// WithStopGrace sets the grace duration passed to StopRun.
func WithStopGrace(d time.Duration) ClientOption {
	return func(c *Client) {
		if d > 0 {
			c.stopGrace = d
		}
	}
}

// Client wraps a raw Daemon with per-call timeouts and idempotent high-level
// operations (EnsureRun, MintFreshCredential, StopRunIfPresent,
// RevokeCredentialIfPresent).
type Client struct {
	raw           Daemon
	callTimeout   time.Duration
	createTimeout time.Duration
	stopGrace     time.Duration
}

// NewClient wraps daemon with default timeouts and high-level operations.
func NewClient(daemon Daemon, opts ...ClientOption) *Client {
	client := &Client{
		raw:           daemon,
		callTimeout:   defaultCallTimeout,
		createTimeout: defaultCreateTimeout,
		stopGrace:     defaultStopGrace,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(client)
		}
	}

	return client
}

// CallTimeout returns the configured per-RPC timeout for quick daemon calls.
func (c *Client) CallTimeout() time.Duration {
	return c.callTimeout
}

// CreateTimeout returns the configured timeout for CreateRun.
func (c *Client) CreateTimeout() time.Duration {
	return c.createTimeout
}

// Close closes the underlying Daemon connection.
func (c *Client) Close() error {
	err := c.raw.Close()
	if err != nil {
		return fmt.Errorf("close daemon client: %w", err)
	}

	return nil
}

// IsActorRunnerConnected reports whether runner has connected with actor
// capabilities.
func (c *Client) IsActorRunnerConnected(ctx context.Context, runner string) (bool, error) {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	online, err := c.raw.IsActorRunnerConnected(callCtx, runner)
	if err != nil {
		return false, fmt.Errorf("check actor runner connected %s: %w", runner, err)
	}

	return online, nil
}

// IsExecutorRunnerConnected reports whether runner has connected with native
// executor capabilities.
func (c *Client) IsExecutorRunnerConnected(ctx context.Context, runner string) (bool, error) {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	online, err := c.raw.IsExecutorRunnerConnected(callCtx, runner)
	if err != nil {
		return false, fmt.Errorf("check executor runner connected %s: %w", runner, err)
	}

	return online, nil
}

// CheckPlacement validates that profileYAML places the actor and executors off
// the daemon Pod.
func (c *Client) CheckPlacement(ctx context.Context, profileYAML string) error {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	err := c.raw.CheckPlacement(callCtx, profileYAML)
	if err != nil {
		return fmt.Errorf("check placement: %w", err)
	}

	return nil
}

// MintFreshCredential revokes any stale credential held under runner (ignoring
// ErrNotFound) and mints a fresh credential valid for ttl.
func (c *Client) MintFreshCredential(ctx context.Context, runner string, ttl time.Duration) (string, error) {
	// A credential minted before a crash, but never stored, still holds the
	// name; revoking it first lets the name be minted again.
	revokeCtx, cancelRevoke := c.callCtx(ctx)
	err := ignoreNotFound(c.raw.RevokeRunnerCredential(revokeCtx, runner))

	cancelRevoke()

	if err != nil {
		return "", fmt.Errorf("revoke stale runner credential %s: %w", runner, err)
	}

	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	credential, err := c.raw.MintRunnerCredential(callCtx, runner, ttl)
	if err != nil {
		return "", fmt.Errorf("mint runner credential %s: %w", runner, err)
	}

	return credential, nil
}

// RevokeCredentialIfPresent revokes runner's credential and ignores ErrNotFound.
func (c *Client) RevokeCredentialIfPresent(ctx context.Context, runner string) error {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	err := ignoreNotFound(c.raw.RevokeRunnerCredential(callCtx, runner))
	if err != nil {
		return fmt.Errorf("revoke runner credential %s: %w", runner, err)
	}

	return nil
}

// GetRun fetches a run by ID or name.
func (c *Client) GetRun(ctx context.Context, idOrName string) (*Run, error) {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	run, err := c.raw.GetRun(callCtx, idOrName)
	if err != nil {
		return nil, fmt.Errorf("get run %s: %w", idOrName, err)
	}

	return &run, nil
}

// EnsureRun looks up an existing run by spec.Name and creates it when missing.
func (c *Client) EnsureRun(ctx context.Context, spec RunSpec) (*Run, error) {
	lookupCtx, cancelLookup := c.callCtx(ctx)
	run, err := c.raw.GetRun(lookupCtx, spec.Name)

	cancelLookup()

	if err == nil {
		return &run, nil
	}

	if !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("lookup run %s: %w", spec.Name, err)
	}

	createCtx, cancelCreate := context.WithTimeout(ctx, c.createTimeout)
	defer cancelCreate()

	run, err = c.raw.CreateRun(createCtx, spec)
	if err != nil {
		return nil, fmt.Errorf("create run %s: %w", spec.Name, err)
	}

	return &run, nil
}

// StopRunIfPresent stops runID with the configured grace period and ignores
// ErrNotFound.
func (c *Client) StopRunIfPresent(ctx context.Context, runID string) error {
	callCtx, cancel := c.callCtx(ctx)
	defer cancel()

	err := ignoreNotFound(c.raw.StopRun(callCtx, runID, c.stopGrace))
	if err != nil {
		return fmt.Errorf("stop run %s: %w", runID, err)
	}

	return nil
}

func (c *Client) callCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.callTimeout)
}

func ignoreNotFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}

	return err
}
