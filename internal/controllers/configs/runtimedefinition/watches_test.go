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

package runtimedefinitionctrl_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

func TestNamespaceMapper(t *testing.T) {
	t.Parallel()

	pools := []client.Object{
		&workspacesv1alpha1.WorkspaceWarmPool{Name: "a", Namespace: "team-a"},
		&workspacesv1alpha1.WorkspaceWarmPool{Name: "b", Namespace: "team-b"},
		&workspacesv1alpha1.WorkspaceWarmPool{Name: "c", Namespace: "ops"},
	}
	mapper := runtimedefinitionctrl.NamespaceMapper[workspacesv1alpha1.WorkspaceWarmPoolList](k8stest.NewFakeClient(t, pools...))

	definition := func(namespaces ...string) *configsv1alpha1.RuntimeDefinition {
		return &configsv1alpha1.RuntimeDefinition{
			Name: "def",
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{Namespaces: namespaces},
			},
		}
	}
	request := func(namespace, name string) ctrl.Request {
		return ctrl.Request{Namespace: namespace, Name: name}
	}

	for _, tc := range []struct {
		name string
		defs []*configsv1alpha1.RuntimeDefinition
		want []ctrl.Request
	}{
		{
			name: "enqueues the objects in literal namespaces",
			defs: []*configsv1alpha1.RuntimeDefinition{definition("team-a")},
			want: []ctrl.Request{request("team-a", "a")},
		},
		{
			name: "enqueues the objects a glob selects",
			defs: []*configsv1alpha1.RuntimeDefinition{definition("team-*")},
			want: []ctrl.Request{request("team-a", "a"), request("team-b", "b")},
		},
		// ROOT CAUSE:
		//
		// hasGlob looked only for '*', '?', and '['. A pattern with a
		// path.Match escape such as `team\-a` selects team-a during
		// resolution, but the mapper took it for a literal namespace and
		// listed the namespace "team\-a", so no warm pool woke.
		//
		// A backslash now counts as a pattern character.
		{
			name: "enqueues the objects an escaped pattern selects",
			defs: []*configsv1alpha1.RuntimeDefinition{definition(`team\-a`)},
			want: []ctrl.Request{request("team-a", "a")},
		},
		{
			name: "enqueues every object without a namespace selector",
			defs: []*configsv1alpha1.RuntimeDefinition{definition()},
			want: []ctrl.Request{request("team-a", "a"), request("team-b", "b"), request("ops", "c")},
		},
		{
			name: "unions the old and the new definition of an update",
			defs: []*configsv1alpha1.RuntimeDefinition{definition("team-a", "ops"), definition("team-a")},
			want: []ctrl.Request{request("team-a", "a"), request("ops", "c")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.ElementsMatch(t, tc.want, mapper(t.Context(), tc.defs...))
		})
	}
}

func TestResolverInputChanged(t *testing.T) {
	t.Parallel()

	base := func() *configsv1alpha1.RuntimeDefinition {
		return &configsv1alpha1.RuntimeDefinition{Name: "pool", Generation: 1}
	}
	update := func(oldDef, newDef *configsv1alpha1.RuntimeDefinition) bool {
		return runtimedefinitionctrl.ResolverInputChanged().Update(event.UpdateEvent{ObjectOld: oldDef, ObjectNew: newDef})
	}

	t.Run("passes a spec change", func(t *testing.T) {
		t.Parallel()

		changed := base()
		changed.Generation = 2

		assert.True(t, update(base(), changed))
	})

	t.Run("passes a definition becoming accepted", func(t *testing.T) {
		t.Parallel()

		assert.True(t, update(base(), k8stest.AcceptRuntimeDefinition(base())))
	})

	t.Run("passes a definition becoming rejected", func(t *testing.T) {
		t.Parallel()

		assert.True(t, update(k8stest.AcceptRuntimeDefinition(base()), k8stest.RejectRuntimeDefinition(base(), "bad")))
	})

	t.Run("passes a new rejection message, because workloads record it", func(t *testing.T) {
		t.Parallel()

		assert.True(t, update(k8stest.RejectRuntimeDefinition(base(), "old"), k8stest.RejectRuntimeDefinition(base(), "new")))
	})

	t.Run("passes Accepted catching up with the generation", func(t *testing.T) {
		t.Parallel()

		oldDef := k8stest.AcceptRuntimeDefinition(base())
		oldDef.Generation = 2
		newDef := base()
		newDef.Generation = 2
		k8stest.AcceptRuntimeDefinition(newDef)

		assert.True(t, update(oldDef, newDef))
	})

	t.Run("drops a metadata-only change", func(t *testing.T) {
		t.Parallel()

		oldDef := k8stest.AcceptRuntimeDefinition(base())
		newDef := k8stest.AcceptRuntimeDefinition(base())
		newDef.Annotations = map[string]string{"example.com/touched": "now"}

		assert.False(t, update(oldDef, newDef))
	})

	t.Run("drops a change to Ready or the transition time only", func(t *testing.T) {
		t.Parallel()

		oldDef := k8stest.AcceptRuntimeDefinition(base())
		newDef := k8stest.AcceptRuntimeDefinition(base())
		newDef.Status.Conditions[0].LastTransitionTime = metav1.Now()
		newDef.Status.Conditions = append(newDef.Status.Conditions, metav1.Condition{
			Type:   configsv1alpha1.RuntimeDefinitionConditionReady,
			Status: metav1.ConditionTrue,
			Reason: configsv1alpha1.RuntimeDefinitionReasonAccepted,
		})

		assert.False(t, update(oldDef, newDef))
	})

	t.Run("passes create and delete", func(t *testing.T) {
		t.Parallel()

		p := runtimedefinitionctrl.ResolverInputChanged()
		assert.True(t, p.Create(event.CreateEvent{Object: base()}))
		assert.True(t, p.Delete(event.DeleteEvent{Object: base()}))
	})
}
