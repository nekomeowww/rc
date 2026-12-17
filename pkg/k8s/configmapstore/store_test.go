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
	Image  string       `json:"image,omitempty"`
	Limits sampleLimits `json:"limits,omitempty"`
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

func TestStoreReloadAndRollback(t *testing.T) {
	t.Parallel()

	base := sampleConfig{
		Image: "example.io/runner:v1",
		Limits: sampleLimits{
			MaxWorkers: 4,
		},
	}

	var updates int

	store, err := configmapstore.NewStore(
		base,
		configmapstore.WithInitialYAML[sampleConfig]([]byte("limits:\n  maxWorkers: 8\n"), "rv-1"),
		configmapstore.WithExplicitOverlay(sampleConfig{Image: "example.io/runner:pinned"}),
		configmapstore.WithOnUpdate(func(_, _ *configmapstore.Snapshot[sampleConfig]) {
			updates++
		}),
	)
	require.NoError(t, err)

	snap := store.Current()
	assert.Equal(t, uint64(1), snap.Generation)
	assert.Equal(t, "example.io/runner:pinned", snap.Config.Image)
	assert.Equal(t, 8, snap.Config.Limits.MaxWorkers)
	assert.Equal(t, 0, updates)

	// Invalid reload preserves previous snapshot.
	_, err = store.ReloadFromYAML([]byte("limits:\n  maxWorkers: -1\n"), "rv-2")
	require.Error(t, err)
	assert.Equal(t, uint64(1), store.Current().Generation)
	assert.Equal(t, 8, store.Current().Config.Limits.MaxWorkers)

	// Valid reload advances generation and fires callback.
	next, err := store.ReloadFromYAML([]byte("limits:\n  maxWorkers: 16\n"), "rv-3")
	require.NoError(t, err)
	assert.Equal(t, uint64(2), next.Generation)
	assert.Equal(t, 16, next.Config.Limits.MaxWorkers)
	assert.Equal(t, "example.io/runner:pinned", next.Config.Image)
	assert.Equal(t, 1, updates)
}

func TestReconciler(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	cm := &corev1.ConfigMap{
		Namespace:       "ops",
		Name:            "operator-config",
		ResourceVersion: "10",
		Data: map[string]string{
			"config.yaml": "limits:\n  maxWorkers: 12\n",
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm).Build()

	store, err := configmapstore.NewStore(sampleConfig{
		Image: "example.io/runner:v1",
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
		configmapstore.WithConfigMap[sampleConfig]("ops", "operator-config", "config.yaml"),
		configmapstore.WithOnReload(func(_ context.Context, _ *configmapstore.Snapshot[sampleConfig]) {
			reloaded = true
		}),
		configmapstore.WithOnError[sampleConfig](func(_ context.Context, err error) {
			gotErr = err
		}),
	)

	_, err = rec.Reconcile(context.Background(), ctrl.Request{
		Namespace: "ops",
		Name:      "operator-config",
	})
	require.NoError(t, err)
	assert.True(t, reloaded)
	require.NoError(t, gotErr)
	assert.Equal(t, 12, store.Current().Config.Limits.MaxWorkers)
}
