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

package workspaces

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

const codeMountName = "code"

func testWorktreeMount(name string) HotWorktreeMount {
	return HotWorktreeMount{
		Name:      name,
		Worktree:  name,
		Path:      name,
		ClaimName: name + "-pvc",
	}
}

func testVolume(claim string) string { return "vol-" + claim }

// attached returns the condition rc-node writes for an attached mount.
func attached(mount hotmount.Mount) corev1.PodCondition {
	return corev1.PodCondition{
		Type:   corev1.PodConditionType(mount.ConditionType()),
		Status: corev1.ConditionTrue,
		Reason: hotmount.ReasonAttached,
	}
}

func reported(mount hotmount.Mount, reason string) corev1.PodCondition {
	return corev1.PodCondition{
		Type:   corev1.PodConditionType(mount.ConditionType()),
		Status: corev1.ConditionFalse,
		Reason: reason,
	}
}

func TestHotMountCarrierName(t *testing.T) {
	t.Parallel()

	t.Run("does not depend on the claim order", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, HotMountCarrierName("ws", []string{"a", "b"}), HotMountCarrierName("ws", []string{"b", "a"}))
		assert.NotEqual(t, HotMountCarrierName("ws", []string{"a"}), HotMountCarrierName("ws", []string{"a", "b"}))
		assert.True(t, strings.HasPrefix(HotMountCarrierName("ws", []string{"a"}), "ws-hot-"))
	})

	t.Run("shortens a long Workspace name to a DNS label", func(t *testing.T) {
		t.Parallel()

		name := HotMountCarrierName(strings.Repeat("w", 60)+"-x", []string{"a"})
		assert.LessOrEqual(t, len(name), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(name))
	})
}

func TestPlanHotMountCarriers(t *testing.T) {
	t.Parallel()

	t.Run("shares one carrier and dedicates one per ReadWriteOncePod claim", func(t *testing.T) {
		t.Parallel()

		carriers := PlanHotMountCarriers("ws", []string{"b", "single", "a", "a"}, set.Of("single"))
		require.Len(t, carriers, 2)

		byClaims := make(map[string]HotMountCarrier, len(carriers))
		for _, carrier := range carriers {
			byClaims[strings.Join(carrier.Claims, ",")] = carrier
		}

		assert.Equal(t, HotMountCarrierName("ws", []string{"a", "b"}), byClaims["a,b"].Name)
		assert.Equal(t, HotMountCarrierName("ws", []string{"single"}), byClaims["single"].Name)
	})

	t.Run("plans nothing without claims", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, PlanHotMountCarriers("ws", nil, nil))
	})
}

func TestPlanHotMounts(t *testing.T) {
	t.Parallel()

	code := testWorktreeMount(codeMountName)
	docs := testWorktreeMount("docs")

	current := func(mounts ...HotWorktreeMount) []hotmount.Mount {
		wire := make([]hotmount.Mount, 0, len(mounts))
		for _, mount := range mounts {
			wire = append(wire, mount.ToWire())
		}

		return wire
	}

	t.Run("adds planned mounts that point at their carrier and volume", func(t *testing.T) {
		t.Parallel()

		plan := PlanHotMounts(HotMountInput{WorkspaceName: "ws", Planned: []HotWorktreeMount{docs, code}, CarrierVolume: testVolume})

		require.Len(t, plan.Desired.Mounts, 2)
		assert.Equal(t, codeMountName, plan.Desired.Mounts[0].Name, "mounts are sorted by name")
		require.Len(t, plan.Carriers, 1)

		for _, mount := range plan.Desired.Mounts {
			assert.Equal(t, plan.Carriers[0].Name, mount.Carrier)
			assert.Equal(t, testVolume(mount.ClaimName), mount.Volume)
		}

		require.NotNil(t, plan.Blocked)
		assert.Equal(t, ReasonMounting, plan.Blocked.Reason)
	})

	t.Run("is ready when every planned mount is attached", func(t *testing.T) {
		t.Parallel()

		wire := current(code)
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Planned:       []HotWorktreeMount{code},
			Current:       wire,
			Conditions:    []corev1.PodCondition{attached(wire[0])},
			CarrierVolume: testVolume,
		})

		assert.Nil(t, plan.Blocked)
	})

	t.Run("keeps an attached mount while processes are active", func(t *testing.T) {
		t.Parallel()

		wire := current(code)
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Current:       wire,
			Conditions:    []corev1.PodCondition{attached(wire[0])},
			Active:        true,
			CarrierVolume: testVolume,
		})

		require.Len(t, plan.Desired.Mounts, 1)
		assert.False(t, plan.Desired.Mounts[0].Detach)
		require.NotNil(t, plan.Blocked)
		assert.Equal(t, ReasonHotUnmountBlocked, plan.Blocked.Reason)
		assert.Equal(t, []string{"code-pvc"}, plan.Carriers[0].Claims, "the carrier keeps the claim")
	})

	t.Run("detaches a mount that never attached while processes are active", func(t *testing.T) {
		t.Parallel()

		wire := current(code)
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Current:       wire,
			Conditions:    []corev1.PodCondition{reported(wire[0], hotmount.ReasonFailed)},
			Active:        true,
			CarrierVolume: testVolume,
		})

		require.Len(t, plan.Desired.Mounts, 1)
		assert.True(t, plan.Desired.Mounts[0].Detach)
	})

	t.Run("drops a released mount and its claim", func(t *testing.T) {
		t.Parallel()

		wire := current(code, docs)
		wire[0].Detach = true
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Planned:       []HotWorktreeMount{docs},
			Current:       wire,
			Conditions:    []corev1.PodCondition{reported(wire[0], hotmount.ReasonReleased), attached(wire[1])},
			CarrierVolume: testVolume,
		})

		require.Len(t, plan.Desired.Mounts, 1)
		assert.Equal(t, "docs", plan.Desired.Mounts[0].Name)
		require.Len(t, plan.Carriers, 1)
		assert.Equal(t, []string{"docs-pvc"}, plan.Carriers[0].Claims)
		assert.Nil(t, plan.Blocked)
	})

	t.Run("reports a busy mount with its holders", func(t *testing.T) {
		t.Parallel()

		wire := current(code)
		wire[0].Detach = true
		busy := reported(wire[0], hotmount.ReasonBusy)
		busy.Message = "virtiofsd holds the file system"
		plan := PlanHotMounts(HotMountInput{WorkspaceName: "ws", Current: wire, Conditions: []corev1.PodCondition{busy}, CarrierVolume: testVolume})

		require.NotNil(t, plan.Blocked)
		assert.Equal(t, ReasonHotUnmountBlocked, plan.Blocked.Reason)
		assert.Contains(t, plan.Blocked.Message, "virtiofsd holds the file system")
	})

	t.Run("prefers a failed mount over one that attaches", func(t *testing.T) {
		t.Parallel()

		wire := current(code, docs)
		failed := reported(wire[0], hotmount.ReasonFailed)
		failed.Message = "symlink in path"
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Planned:       []HotWorktreeMount{code, docs},
			Current:       wire,
			Conditions:    []corev1.PodCondition{failed},
			CarrierVolume: testVolume,
		})

		require.NotNil(t, plan.Blocked)
		assert.Equal(t, ReasonHotMountFailed, plan.Blocked.Reason)
		assert.Contains(t, plan.Blocked.Message, "symlink in path")
	})

	t.Run("holds a mount back while the mount at its path detaches", func(t *testing.T) {
		t.Parallel()

		moved := docs
		moved.Path = "code/docs"
		wire := current(code)
		plan := PlanHotMounts(HotMountInput{
			WorkspaceName: "ws",
			Planned:       []HotWorktreeMount{moved},
			Current:       wire,
			Conditions:    []corev1.PodCondition{attached(wire[0])},
			CarrierVolume: testVolume,
		})

		require.Len(t, plan.Desired.Mounts, 1)
		assert.Equal(t, codeMountName, plan.Desired.Mounts[0].Name)
		assert.True(t, plan.Desired.Mounts[0].Detach)
		_, err := hotmount.Encode(plan.Desired)
		assert.NoError(t, err, "the planned annotation is always valid")
	})
}

func TestObserveHotMounts(t *testing.T) {
	t.Parallel()

	code := testWorktreeMount(codeMountName)
	wire := code.ToWire()
	wire.Carrier, wire.Volume = "ws-hot-1", "vol"
	encoded, err := hotmount.Encode(hotmount.Desired{Mounts: []hotmount.Mount{wire}})
	require.NoError(t, err)

	pod := func(conditions ...corev1.PodCondition) *corev1.Pod {
		return &corev1.Pod{
			Annotations: map[string]string{
				hotmount.DesiredAnnotation: encoded,
			},
			Status: corev1.PodStatus{Conditions: conditions},
		}
	}

	t.Run("reports attached mounts from the Pod conditions", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, ObserveHotMounts(pod(attached(wire)), []HotWorktreeMount{code}, false))

		blocked := ObserveHotMounts(pod(), []HotWorktreeMount{code}, false)
		require.NotNil(t, blocked)
		assert.Equal(t, ReasonMounting, blocked.Reason)
	})

	t.Run("waits for a runtime Pod", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, ObserveHotMounts(nil, nil, false))
		assert.Equal(t, ReasonStarting, ObserveHotMounts(nil, []HotWorktreeMount{code}, false).Reason)
	})

	t.Run("matches spec mount names without a plan", func(t *testing.T) {
		t.Parallel()

		assert.True(t, ObserveHotMountsByName(pod(attached(wire)), []string{codeMountName}))
		assert.False(t, ObserveHotMountsByName(pod(), []string{codeMountName}))
		assert.False(t, ObserveHotMountsByName(pod(attached(wire)), []string{codeMountName, "docs"}))
		assert.False(t, ObserveHotMountsByName(nil, []string{codeMountName}))
	})
}
