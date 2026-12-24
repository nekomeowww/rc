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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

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
