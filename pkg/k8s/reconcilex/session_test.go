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

package reconcilex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Compile-time check that *reconcilex.Context[T] satisfies Session directly.
var _ reconcilex.Session = (*reconcilex.Context[*corev1.Pod])(nil)

func TestSession(t *testing.T) {
	t.Parallel()

	t.Run("NewSession exposes the context and Kube", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		kube := reconcilex.NewKube(fake.NewClientBuilder().WithScheme(scheme).Build())
		s := reconcilex.NewSession(t.Context(), kube)

		assert.Equal(t, kube, s.Kube())
		assert.NoError(t, s.Err())
	})
}
