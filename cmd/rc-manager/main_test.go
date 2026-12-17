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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

type stubManager struct {
	ctrl.Manager

	client client.Client
	scheme *runtime.Scheme
}

func (m *stubManager) GetClient() client.Client {
	return m.client
}

func (m *stubManager) GetAPIReader() client.Reader {
	return m.client
}

func (m *stubManager) GetScheme() *runtime.Scheme {
	return m.scheme
}

func (m *stubManager) GetEventRecorder(_ string) recorder.EventRecorder {
	return events.NewFakeRecorder(16)
}

func TestBuildControllerRegistrations(t *testing.T) {
	t.Parallel()

	t.Run("registers unique controller names without duplicates", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

		regs := buildControllerRegistrations(controllerRegistrationDeps{
			mgr: &stubManager{
				client: fakeClient,
				scheme: scheme,
			},
			cfgRuntime: managerConfigRuntime{
				watchConfigMap: true,
			},
		})
		require.NotEmpty(t, regs)

		seen := make(map[string]int, len(regs))
		for _, reg := range regs {
			assert.NotEmpty(t, reg.Name)
			assert.NotNil(t, reg.Setup)
			seen[reg.Name]++
		}

		for name, count := range seen {
			assert.Equalf(t, 1, count, "controller registration %q appeared %d times", name, count)
		}

		assert.Equal(t, 1, seen["devices-devicedefinition"])
		assert.Equal(t, 1, seen["devices-device"])
		assert.Equal(t, 1, seen["devices-warmpool"])
	})
}
