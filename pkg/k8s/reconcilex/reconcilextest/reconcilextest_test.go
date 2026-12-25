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

package reconcilextest_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex/reconcilextest"
)

// copyHandler copies the data of the ConfigMap named source into the
// reconciled ConfigMap's Secret. It stands for a phase Handler under test.
type copyHandler struct {
	source string
}

func (h copyHandler) Act(p *reconcilex.Pass[*corev1.ConfigMap]) (reconcilex.Observation, error) {
	source, err := p.Get[corev1.ConfigMap](client.ObjectKey{Namespace: p.Object().Namespace, Name: h.source})
	if err != nil || source == nil {
		return reconcilex.Observation{}, err
	}

	return reconcilex.Observation{}, p.Create(&corev1.Secret{
		Namespace:  p.Object().Namespace,
		Name:       p.Object().Name,
		StringData: source.Data,
	})
}

const (
	dataKey   = "key"
	dataValue = "value"
)

func newConfigMap(name string, data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Namespace:  "default",
		Name:       name,
		Generation: 2,
		Data:       data,
	}
}

func TestNewPass(t *testing.T) {
	t.Parallel()

	t.Run("runs a handler step over obj and objs", func(t *testing.T) {
		t.Parallel()

		obj := newConfigMap("target", nil)
		pass := reconcilextest.NewPass(t, obj, newConfigMap("source", map[string]string{dataKey: dataValue}))

		assert.Same(t, obj, pass.Object())
		assert.Equal(t, int64(2), pass.Generation())

		_, err := copyHandler{source: "source"}.Act(pass)
		require.NoError(t, err)

		secret, err := pass.Get[corev1.Secret](pass.Key())
		require.NoError(t, err)
		require.NotNil(t, secret, "the pass reads the Secret the handler created")
	})
}

func TestNewPassFromClient(t *testing.T) {
	t.Parallel()

	t.Run("reads and writes through the client and the given clock", func(t *testing.T) {
		t.Parallel()

		obj := newConfigMap("target", nil)
		c := fake.NewClientBuilder().
			WithScheme(scheme.Scheme).
			WithObjects(obj.DeepCopy(), newConfigMap("source", map[string]string{dataKey: dataValue})).
			Build()
		start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

		pass := reconcilextest.NewPassFromClient(t, c, obj, reconcilex.WithClock(clocktesting.NewFakePassiveClock(start)))
		assert.Equal(t, start, pass.Now())

		_, err := copyHandler{source: "source"}.Act(pass)
		require.NoError(t, err)

		var secret corev1.Secret
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), &secret))
		assert.Equal(t, map[string]string{dataKey: dataValue}, secret.StringData)
	})
}
