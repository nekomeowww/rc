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

package metav1x

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func TestNewControllerOwnerRef(t *testing.T) {
	t.Parallel()

	owner := &corev1.Pod{
		Name: "demo",
		UID:  types.UID("uid-123"),
	}
	gvk := schema.GroupVersionKind{
		Group:   "workspaces.rc.ayaka.io",
		Version: "v1alpha1",
		Kind:    "Workspace",
	}

	ref := NewControllerOwnerRef(owner, gvk)
	assert.Equal(t, "workspaces.rc.ayaka.io/v1alpha1", ref.APIVersion)
	assert.Equal(t, "Workspace", ref.Kind)
	assert.Equal(t, "demo", ref.Name)
	assert.Equal(t, types.UID("uid-123"), ref.UID)
	require.NotNil(t, ref.Controller)
	assert.True(t, *ref.Controller)
	require.NotNil(t, ref.BlockOwnerDeletion)
	assert.True(t, *ref.BlockOwnerDeletion)
}

func TestMergeStringMapAndConditions(t *testing.T) {
	t.Parallel()
	assert.Nil(t, MergeStringMap(nil, map[string]string{}))

	merged := MergeStringMap(
		map[string]string{"a": "1", "b": "2"},
		map[string]string{"b": "20", "c": "3"},
	)
	assert.Equal(t, map[string]string{"a": "1", "b": "20", "c": "3"}, merged)

	var list []metav1.Condition
	SetCondition(&list, 1, "Ready", metav1.ConditionTrue, "Ready", "ready")
	found := FindCondition(list, "Ready")
	require.NotNil(t, found)
	assert.Equal(t, metav1.ConditionTrue, found.Status)
}
