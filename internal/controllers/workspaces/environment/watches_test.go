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

package environmentctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestChildNameDeletes(t *testing.T) {
	t.Parallel()

	controlled := func(kind string) *corev1.PersistentVolumeClaim {
		isController := true

		return &corev1.PersistentVolumeClaim{
			Name:      "shared-name",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: workspacesv1alpha1.GroupVersion.String(),
				Kind:       kind,
				Name:       "other",
				UID:        "other-uid",
				Controller: &isController,
			}}}
	}

	// ROOT CAUSE:
	//
	// The child-name watch passed only deletions of objects no
	// WorkspaceEnvironment controls. When an object that another
	// Environment controls held a child name, the blocked Environment
	// reported a conflict, and the deletion of that object woke only its
	// owner, so the blocked Environment never retried.
	//
	// The watch now passes every deletion to the child-name index.
	t.Run("passes the deletion of an object another Environment controls", func(t *testing.T) {
		t.Parallel()

		assert.True(t, childNameDeletes().Delete(event.DeleteEvent{Object: controlled(environmentKind)}))
	})

	t.Run("passes the deletion of an object no Environment controls", func(t *testing.T) {
		t.Parallel()

		assert.True(t, childNameDeletes().Delete(event.DeleteEvent{Object: new(corev1.Pod)}))
	})

	t.Run("drops creates and updates", func(t *testing.T) {
		t.Parallel()

		obj := controlled(environmentKind)
		assert.False(t, childNameDeletes().Create(event.CreateEvent{Object: obj}))
		assert.False(t, childNameDeletes().Update(event.UpdateEvent{ObjectOld: obj, ObjectNew: obj}))
	})
}
