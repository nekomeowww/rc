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

package configmapstore_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/configmapstore"
)

type sampleLimits struct {
	MaxWorkers int `json:"maxWorkers,omitempty"`
}

func (l sampleLimits) Validate(fldPath *field.Path) field.ErrorList {
	if l.MaxWorkers < 0 {
		return field.ErrorList{
			field.Invalid(fldPath.Child("maxWorkers"), l.MaxWorkers, "must be non-negative"),
		}
	}

	return nil
}

type sampleConfig struct {
	Image  string            `json:"image,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	Limits sampleLimits      `json:"limits,omitempty"`
}

func (c sampleConfig) Validate() field.ErrorList {
	return configmapstore.ValidateFields(
		nil,
		configmapstore.FieldCheck{
			Name:      "limits",
			Validator: c.Limits,
		},
	)
}

func TestStore(t *testing.T) {
	t.Parallel()

	t.Run("reloads valid YAML, rolls back invalid YAML, and isolates base maps", func(t *testing.T) {
		t.Parallel()

		base := sampleConfig{
			Image: "registry.example.com/runner:v1",
			Labels: map[string]string{
				"tier": "default",
			},
			Limits: sampleLimits{
				MaxWorkers: 4,
			},
		}

		var updates int

		store, err := configmapstore.NewStore(
			base,
			configmapstore.WithInitialYAML[sampleConfig]([]byte("labels:\n  extra: from-yaml\nlimits:\n  maxWorkers: 8\n"), "rv-1"),
			configmapstore.WithExplicitOverlay(sampleConfig{Image: "registry.example.com/runner:pinned"}),
			configmapstore.WithOnUpdate(func(_, _ *configmapstore.Snapshot[sampleConfig]) {
				updates++
			}),
		)
		require.NoError(t, err)

		snap := store.Current()
		assert.Equal(t, uint64(1), snap.Generation)
		assert.Equal(t, "registry.example.com/runner:pinned", snap.Config.Image)
		assert.Equal(t, 8, snap.Config.Limits.MaxWorkers)
		assert.Equal(t, "from-yaml", snap.Config.Labels["extra"])
		assert.Equal(t, 0, updates)

		// Invalid reload must not mutate active snapshot or base maps.
		_, err = store.ReloadFromYAML([]byte("labels:\n  extra: tainted\nlimits:\n  maxWorkers: -1\n"), "rv-2")
		require.Error(t, err)
		assert.Equal(t, uint64(1), store.Current().Generation)
		assert.Equal(t, "from-yaml", store.Current().Config.Labels["extra"])

		// Removing a YAML key must revert cleanly to base without stale map entries.
		next, err := store.ReloadFromYAML([]byte("limits:\n  maxWorkers: 16\n"), "rv-3")
		require.NoError(t, err)
		assert.Equal(t, uint64(2), next.Generation)
		assert.Equal(t, 16, next.Config.Limits.MaxWorkers)
		assert.Equal(t, map[string]string{"tier": "default"}, next.Config.Labels)
		assert.Equal(t, 1, updates)
	})
}

func TestReconciler(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	cm := &corev1.ConfigMap{
		Data: map[string]string{
			"config.yaml": "limits:\n  maxWorkers: 12\n",
		},
	}
	cm.Namespace = "ops"
	cm.Name = "operator-config"
	cm.ResourceVersion = "10"

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm).Build()

	store, err := configmapstore.NewStore(sampleConfig{
		Image: "registry.example.com/runner:v1",
		Limits: sampleLimits{
			MaxWorkers: 2,
		},
	})
	require.NoError(t, err)

	var (
		reloaded bool
		gotErr   error
	)

	rec := configmapstore.NewReconciler(
		fakeClient,
		store,
		"ops",
		"operator-config",
		configmapstore.WithConfigKey[sampleConfig]("config.yaml"),
		configmapstore.WithOnReload(func(_ context.Context, _ *configmapstore.Snapshot[sampleConfig]) {
			reloaded = true
		}),
		configmapstore.WithOnError[sampleConfig](func(_ context.Context, err error) {
			gotErr = err
		}),
	)

	var req ctrl.Request
	req.Namespace = "ops"
	req.Name = "operator-config"

	_, err = rec.Reconcile(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, reloaded)
	require.NoError(t, gotErr)
	assert.Equal(t, 12, store.Current().Config.Limits.MaxWorkers)
}
