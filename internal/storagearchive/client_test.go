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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubClient struct {
	id int
}

func (s *stubClient) MintScopedCredentials(context.Context, string, string, string, time.Duration) (*Credentials, error) {
	return &Credentials{AccessKeyID: "stub"}, nil
}

func (s *stubClient) DeletePrefix(context.Context, string, string, string) error {
	return nil
}

func TestReactiveClient(t *testing.T) {
	t.Parallel()

	t.Run("caches client for same fingerprint and rebuilds on transport change", func(t *testing.T) {
		t.Parallel()

		var builds atomic.Int32

		rc := NewReactiveClient(func(_ context.Context, cfg Config) (Client, error) {
			if cfg.AccessRoleARN == "" {
				return nil, nil
			}

			return &stubClient{id: int(builds.Add(1))}, nil
		})

		cfgA := Config{
			DefaultRegion: testRegion,
			AccessRoleARN: "arn:aws:iam::123456789012:role/archive-a",
		}
		cfgB := Config{
			DefaultRegion: "us-east-1",
			AccessRoleARN: "arn:aws:iam::123456789012:role/archive-a",
		}

		c1, err := rc.ResolveClient(t.Context(), cfgA)
		require.NoError(t, err)
		require.NotNil(t, c1)

		c2, err := rc.ResolveClient(t.Context(), cfgA)
		require.NoError(t, err)
		assert.Same(t, c1, c2)
		assert.Equal(t, int32(1), builds.Load())

		c3, err := rc.ResolveClient(t.Context(), cfgB)
		require.NoError(t, err)
		require.NotNil(t, c3)
		assert.NotSame(t, c1, c3)
		assert.Equal(t, int32(2), builds.Load())

		cNil, err := rc.ResolveClient(t.Context(), Config{})
		require.NoError(t, err)
		assert.Nil(t, cNil)
	})

	t.Run("reuses initial client and is safe under concurrent access", func(t *testing.T) {
		t.Parallel()

		initial := &stubClient{id: 42}
		cfg := Config{
			DefaultRegion: testRegion,
			AccessRoleARN: "arn:aws:iam::123456789012:role/archive",
		}

		var builds atomic.Int32

		rc := NewReactiveClient(
			func(_ context.Context, _ Config) (Client, error) {
				return &stubClient{id: int(builds.Add(1))}, nil
			},
			WithInitialClient(cfg, initial),
		)

		var wg sync.WaitGroup

		results := make([]Client, 16)
		errs := make([]error, 16)

		for idx := range 16 {
			wg.Go(func() {
				results[idx], errs[idx] = rc.ResolveClient(t.Context(), cfg)
			})
		}

		wg.Wait()

		for idx := range 16 {
			require.NoError(t, errs[idx])
			assert.Same(t, initial, results[idx])
		}

		assert.Equal(t, int32(0), builds.Load())
	})
}
