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

package storagearchive

import (
	"context"
	"sync"
	"time"

	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

// Credentials are short-lived AWS STS or static S3 credentials scoped to a
// single Workspace archive prefix.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
}

// Client abstracts credential minting and object-prefix cleanup so the
// Workspace controller stays cloud-agnostic and testable.
type Client interface {
	MintScopedCredentials(ctx context.Context, bucket, region, prefix string, sessionDuration time.Duration) (*Credentials, error)
	DeletePrefix(ctx context.Context, bucket, region, prefix string) error
}

// AWSClient adapts pkg/aws.S3ArchiveClient to Client.
type AWSClient struct {
	client *pkgaws.S3ArchiveClient
}

// NewAWSClient initializes an S3 archive client via pkg/aws functional options.
func NewAWSClient(ctx context.Context, opts ...pkgaws.S3ArchiveClientOption) (*AWSClient, error) {
	client, err := pkgaws.NewS3ArchiveClient(ctx, opts...)
	if err != nil {
		return nil, err
	}

	return &AWSClient{client: client}, nil
}

// MintScopedCredentials mints prefix-scoped S3 credentials via pkg/aws.
func (c *AWSClient) MintScopedCredentials(ctx context.Context, bucket, _, prefix string, sessionDuration time.Duration) (*Credentials, error) {
	creds, err := c.client.MintScopedCredentials(ctx, bucket, prefix, sessionDuration)
	if err != nil {
		return nil, err
	}

	return &Credentials{
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		SessionToken:    creds.SessionToken,
		Expiration:      creds.Expiration,
	}, nil
}

// DeletePrefix deletes every S3 object under the Workspace's archive prefix.
func (c *AWSClient) DeletePrefix(ctx context.Context, bucket, region, prefix string) error {
	return c.client.DeletePrefix(ctx, bucket, region, prefix)
}

type clientFingerprint struct {
	region          string
	endpoint        string
	accessRoleARN   string
	sessionDuration time.Duration
	staticAccessKey string
	staticSecretKey string
}

func fingerprintForConfig(cfg Config) clientFingerprint {
	return clientFingerprint{
		region:          cfg.DefaultRegion,
		endpoint:        cfg.Endpoint,
		accessRoleARN:   cfg.AccessRoleARN,
		sessionDuration: cfg.SessionDuration,
		staticAccessKey: cfg.StaticAccessKeyID,
		staticSecretKey: cfg.StaticSecretAccessKey,
	}
}

// ReactiveClientOption configures a ReactiveClient.
type ReactiveClientOption func(*ReactiveClient)

// WithClientFactory overrides how ReactiveClient constructs a Client for a
// Config. Intended for unit tests and custom providers.
func WithClientFactory(factory func(context.Context, Config) (Client, error)) ReactiveClientOption {
	return func(r *ReactiveClient) {
		if factory != nil {
			r.factory = factory
		}
	}
}

// WithInitialClient pre-populates ReactiveClient with a Client already built
// for cfg so the first ResolveClient call with an identical transport
// fingerprint reuses it without rebuilding.
func WithInitialClient(cfg Config, c Client) ReactiveClientOption {
	return func(r *ReactiveClient) {
		if c != nil {
			r.initialized = true
			r.fingerprint = fingerprintForConfig(cfg)
			r.client = c
		}
	}
}

// ReactiveClient caches a Client keyed by its transport/auth Config
// fingerprint and transparently rebuilds it when hot-reloaded configuration
// changes region, endpoint, role ARN, session duration, or static credentials.
type ReactiveClient struct {
	mu          sync.RWMutex
	factory     func(context.Context, Config) (Client, error)
	initialized bool
	fingerprint clientFingerprint
	client      Client
}

// NewReactiveClient constructs a ReactiveClient that builds Clients via
// Config.NewClient unless overridden with WithClientFactory.
func NewReactiveClient(opts ...ReactiveClientOption) *ReactiveClient {
	rc := &ReactiveClient{
		factory: func(ctx context.Context, cfg Config) (Client, error) {
			return cfg.NewClient(ctx)
		},
	}

	for _, opt := range opts {
		if opt != nil {
			opt(rc)
		}
	}

	return rc
}

// ResolveClient returns a Client matching cfg's transport and credential
// settings, rebuilding and caching a new Client whenever those settings change.
// It returns (nil, nil) when cfg configures no archive credential source.
func (r *ReactiveClient) ResolveClient(ctx context.Context, cfg Config) (Client, error) {
	fingerprint := fingerprintForConfig(cfg)

	r.mu.RLock()
	if r.initialized && r.fingerprint == fingerprint {
		cached := r.client
		r.mu.RUnlock()

		return cached, nil
	}

	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.initialized && r.fingerprint == fingerprint {
		return r.client, nil
	}

	built, err := r.factory(ctx, cfg)
	if err != nil {
		return nil, err
	}

	r.client = built
	r.fingerprint = fingerprint
	r.initialized = true

	return built, nil
}
