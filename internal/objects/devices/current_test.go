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

package devices

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestNewCurrent(t *testing.T) {
	t.Parallel()

	recorded := &runtimedef.ResolvedRuntime{
		Definition:  &runtimedef.AppliedDefinition{Name: "old", Generation: 1},
		Fingerprint: "abc",
	}
	defs := []configsv1alpha1.RuntimeDefinition{
		{Name: "old"},
	}

	t.Run("passes the recorded runtime while its definition exists", func(t *testing.T) {
		t.Parallel()

		current, deleted := NewCurrent(false, recorded, defs)
		assert.Equal(t, recorded, current.Recorded)
		assert.Empty(t, deleted)
	})

	t.Run("keeps the recorded runtime of a Device with a Pod when its definition was deleted", func(t *testing.T) {
		t.Parallel()

		current, deleted := NewCurrent(true, recorded, nil)
		assert.True(t, current.HasPod)
		assert.Equal(t, recorded, current.Recorded)
		assert.Empty(t, deleted)
	})

	t.Run("resolves fresh without a Pod when the recorded definition was deleted", func(t *testing.T) {
		t.Parallel()

		current, deleted := NewCurrent(false, recorded, nil)
		assert.Nil(t, current.Recorded)
		assert.Equal(t, "old", deleted)
	})
	t.Run("resolves fresh without a Pod when the recorded definition was created again under the same name", func(t *testing.T) {
		t.Parallel()

		recreated := []configsv1alpha1.RuntimeDefinition{
			{ObjectMeta: metav1.ObjectMeta{Name: "old", UID: "uid-recreated"}},
		}

		current, deleted := NewCurrent(false, recorded, recreated)
		assert.Nil(t, current.Recorded)
		assert.Equal(t, "old", deleted)
	})
}
