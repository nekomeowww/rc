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

package runtimedefinition_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testNamespace = "default"
	highPool      = "high"
	sharedKey     = "shared"
	archKey       = "arch"
	zoneKey       = "zone"
	poolKey       = "pool.example.com/name"
	sysboxRC      = "sysbox-runc"
	gvisorRC      = "gvisor"
	unsafeGate    = "docker.allowUnsafeDefaultRuntime"

	brokenWhenMessage = `spec.match.when: Invalid value: "labels[": compile CEL expression: syntax error`
)

type defOption func(*configsv1alpha1.RuntimeDefinition)

func withPriority(p int32) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Spec.Priority = p }
}

func withPod(pod runtimedef.PodRequirements) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Spec.Pod = &pod }
}

func withCapabilities(caps runtimedef.Capabilities) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Spec.Capabilities = &caps }
}

func withWhen(expr string) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Spec.Match.When = expr }
}

func withPolicy(policy configsv1alpha1.RuntimeDefinitionUpdatePolicy) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Spec.UpdatePolicy = policy }
}

func withUID(uid types.UID) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.UID = uid }
}

func withGeneration(generation int64) defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { d.Generation = generation }
}

// rejected marks the definition Accepted=False with brokenWhenMessage, as the
// RuntimeDefinition controller does for an invalid definition. Apply it after
// withGeneration.
func rejected() defOption {
	return func(d *configsv1alpha1.RuntimeDefinition) { k8stest.RejectRuntimeDefinition(d, brokenWhenMessage) }
}

// newDef returns a definition that the RuntimeDefinition controller accepted
// at its current generation, unless an option set Accepted itself.
func newDef(name string, opts ...defOption) configsv1alpha1.RuntimeDefinition {
	def := newUnvalidatedDef(name, opts...)
	if meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted) == nil {
		k8stest.AcceptRuntimeDefinition(&def)
	}

	return def
}

// newUnvalidatedDef returns a definition without an Accepted condition, as
// before the RuntimeDefinition controller first validated it.
func newUnvalidatedDef(name string, opts ...defOption) configsv1alpha1.RuntimeDefinition {
	def := configsv1alpha1.RuntimeDefinition{Name: name, Generation: 1}
	for _, opt := range opts {
		opt(&def)
	}

	return def
}

func workspace(class string) runtimedefinition.Workload {
	return runtimedefinition.Workload{
		Kind:             "Workspace",
		Namespace:        testNamespace,
		Name:             "dev",
		RuntimeClassName: class,
	}
}

func resolve(w runtimedefinition.Workload, defs ...configsv1alpha1.RuntimeDefinition) runtimedefinition.Decision {
	return runtimedefinition.Resolve(runtimedefinition.Input{
		Workload:    w,
		Preset:      runtimedef.ResolveDefault(w.RuntimeClassName),
		Definitions: runtimedefinition.NewDefinitions(defs),
	})
}

func dockerRequest() runtimedefinition.FeatureRequest {
	return runtimedefinition.FeatureRequest{Feature: runtimedef.FeatureDocker, Path: field.NewPath("spec", "docker")}
}

func TestResolveSelection(t *testing.T) {
	t.Parallel()

	t.Run("applies only the selecting definition with the highest priority", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("low", withPriority(10), withPod(runtimedef.PodRequirements{
				NodeSelector: map[string]string{"low-only": "true"},
			})),
			newDef(highPool, withPriority(20), withPod(runtimedef.PodRequirements{
				NodeSelector: map[string]string{poolKey: highPool},
			})),
		)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, &runtimedef.AppliedDefinition{Name: highPool, Generation: 1}, decision.Plan.Applied)
		assert.Equal(t, map[string]string{poolKey: highPool}, decision.Plan.Definition.Pod.NodeSelector)
	})

	t.Run("fills fields the applied definition leaves empty only from the preset", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(sysboxRC),
			newDef("lxcfs-off", withPriority(10), withCapabilities(runtimedef.Capabilities{
				Storage: &runtimedef.StorageCapability{LXCFS: runtimedef.NewToggleCapability(false)},
			})),
			newDef("placement", withPriority(20), withPod(runtimedef.PodRequirements{
				NodeSelector: map[string]string{poolKey: "sysbox"},
			})),
		)

		require.True(t, decision.Resolved(), decision.Rejection)

		preset := runtimedef.ResolveDefault(sysboxRC)
		assert.Equal(t, preset.Capabilities, decision.Plan.Definition.Capabilities, "the lower-priority definition must not leak in")
		assert.Equal(t, ptr.To(false), decision.Plan.Definition.Pod.HostUsers, "hostUsers comes from the sysbox preset")
	})

	t.Run("uses only the preset when no definition selects the workload", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newDef("other", withWhen("hasGPU")))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Nil(t, decision.Plan.Applied)
		assert.Equal(t, configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle, decision.Plan.UpdatePolicy)
		assert.Equal(t, runtimedef.ResolveDefault("").Capabilities, decision.Plan.Definition.Capabilities)
	})

	t.Run("rejects a tie at the highest priority and names the tied definitions", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("beta", withPriority(10)),
			newDef("alpha", withPriority(10)),
			newDef("low", withPriority(1)),
		)

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, decision.Rejection.Reason)
		assert.Contains(t, decision.Rejection.Message, `"alpha", "beta"`)
		assert.NotContains(t, decision.Rejection.Message, `"low"`)
		assert.Nil(t, decision.Plan)
	})

	t.Run("does not reject a tie below the highest priority", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("a", withPriority(1)),
			newDef("b", withPriority(1)),
			newDef("top", withPriority(2)),
		)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, "top", decision.Plan.Applied.Name)
	})

	t.Run("lists an unaccepted definition as skipped and never applies it", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("broken", withPriority(99), rejected()),
			newDef("fallback", withPriority(1)),
		)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, "fallback", decision.Plan.Applied.Name)
		require.Len(t, decision.Skipped, 1)
		assert.Equal(t, "broken", decision.Skipped[0].Name)
		assert.Equal(t, brokenWhenMessage, decision.Skipped[0].Reason)
		assert.Equal(t, decision.Skipped, decision.Runtime().Skipped)
	})

	t.Run("lists every accepted selecting definition as a candidate by priority", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("low", withPriority(1)),
			newDef("top", withPriority(5)),
			newDef("middle-b", withPriority(3)),
			newDef("middle-a", withPriority(3)),
			newDef("broken", withPriority(9), rejected()),
			newDef("gpu-only", withPriority(7), withWhen("hasGPU")),
		)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, []string{"top", "middle-a", "middle-b", "low"}, decision.Candidates)
	})

	t.Run("lists the candidates of a rejected resolution", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""),
			newDef("beta", withPriority(10)),
			newDef("alpha", withPriority(10)),
		)

		require.False(t, decision.Resolved())
		assert.Equal(t, []string{"alpha", "beta"}, decision.Candidates)
	})

	// ROOT CAUSE:
	//
	// NewDefinitions gave every unaccepted definition the static matcher,
	// which ignores match.when, even when the expression compiles and another
	// field (for example a capability union) made the definition invalid. A
	// CPU-only workload then listed a `when: hasGPU` definition as skipped and
	// got a Warning Event, although ADR 0016 limits skipped to the workloads
	// the definition would have matched.
	//
	// An unaccepted definition now uses its when expression when it compiles,
	// and falls back to the static selectors only when it does not.
	t.Run("does not list an unaccepted definition whose valid when expression excludes the workload", func(t *testing.T) {
		t.Parallel()

		invalid := newUnvalidatedDef("gpu", withWhen("hasGPU"))
		k8stest.RejectRuntimeDefinition(&invalid, "spec.capabilities: Invalid value: more than one union member is set")

		cpuOnly := resolve(workspace(""), invalid)
		require.True(t, cpuOnly.Resolved(), cpuOnly.Rejection)
		assert.Empty(t, cpuOnly.Skipped)

		gpu := workspace("")
		gpu.HasGPU = true

		withGPU := resolve(gpu, invalid)
		require.Len(t, withGPU.Skipped, 1)
		assert.Equal(t, "gpu", withGPU.Skipped[0].Name)
	})

	t.Run("does not list an unaccepted definition whose selectors miss the workload", func(t *testing.T) {
		t.Parallel()

		broken := newDef("broken", rejected())
		broken.Spec.Match.Namespaces = []string{"other"}

		decision := resolve(workspace(""), broken)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Empty(t, decision.Skipped)
	})
}

func TestResolveScheduling(t *testing.T) {
	t.Parallel()

	gpuAffinity := &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{{
					Key:      poolKey,
					Operator: corev1.NodeSelectorOpIn,
					Values:   []string{"gpu"},
				}},
			}},
		},
	}}

	t.Run("joins nodeSelector keys from both sides", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Scheduling.NodeSelector = map[string]string{zoneKey: "a", poolKey: sharedKey}

		decision := resolve(w, newDef("pool", withPod(runtimedef.PodRequirements{
			NodeSelector: map[string]string{poolKey: sharedKey, archKey: "amd64"},
		})))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, map[string]string{zoneKey: "a", poolKey: sharedKey, archKey: "amd64"}, decision.Plan.Definition.Pod.NodeSelector)
	})

	t.Run("rejects the same nodeSelector key with different values", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Scheduling.NodeSelector = map[string]string{poolKey: "workspace"}

		decision := resolve(w, newDef("pool", withPod(runtimedef.PodRequirements{
			NodeSelector: map[string]string{poolKey: "definition"},
		})))

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonSchedulingConflict, decision.Rejection.Reason)
		assert.Equal(t, "spec.nodeSelector[pool.example.com/name]", decision.Rejection.Path.String())
		assert.Equal(t, `spec.nodeSelector[pool.example.com/name]: Workspace sets "workspace" and RuntimeDefinition "pool" sets "definition"`, decision.Rejection.String())
	})

	t.Run("joins tolerations and removes duplicates", func(t *testing.T) {
		t.Parallel()

		shared := corev1.Toleration{Key: sharedKey, Operator: corev1.TolerationOpExists, TolerationSeconds: ptr.To[int64](30)}
		own := corev1.Toleration{Key: "own", Operator: corev1.TolerationOpExists}
		defOnly := corev1.Toleration{Key: "def", Operator: corev1.TolerationOpExists}

		w := workspace("")
		w.Scheduling.Tolerations = []corev1.Toleration{own, *shared.DeepCopy()}

		decision := resolve(w, newDef("pool", withPod(runtimedef.PodRequirements{
			Tolerations: []corev1.Toleration{defOnly, shared},
		})))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, []corev1.Toleration{defOnly, shared, own}, decision.Plan.Definition.Pod.Tolerations)
	})

	t.Run("gives affinity to the only side that sets it", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newDef("gpu", withPod(runtimedef.PodRequirements{Affinity: gpuAffinity})))
		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, gpuAffinity, decision.Plan.Definition.Pod.Affinity)

		w := workspace("")
		w.Scheduling.Affinity = gpuAffinity
		decision = resolve(w)
		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, gpuAffinity, decision.Plan.Definition.Pod.Affinity)
	})

	t.Run("rejects affinity set on both sides", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Scheduling.Affinity = gpuAffinity

		decision := resolve(w, newDef("gpu", withPod(runtimedef.PodRequirements{Affinity: gpuAffinity})))

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonSchedulingConflict, decision.Rejection.Reason)
		assert.Equal(t, "spec.affinity", decision.Rejection.Path.String())
	})

	t.Run("accepts equal hostUsers on both sides", func(t *testing.T) {
		t.Parallel()

		w := workspace(sysboxRC)
		w.Scheduling.HostUsers = ptr.To(false)

		decision := resolve(w)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, ptr.To(false), decision.Plan.Definition.Pod.HostUsers)
	})

	t.Run("rejects different hostUsers on both sides", func(t *testing.T) {
		t.Parallel()

		w := workspace(sysboxRC)
		w.Scheduling.HostUsers = ptr.To(true)

		decision := resolve(w)

		require.False(t, decision.Resolved())
		assert.Equal(t, "spec.hostUsers", decision.Rejection.Path.String())
		assert.Contains(t, decision.Rejection.Message, `the built-in preset for RuntimeClass "sysbox-runc" sets false`)
	})

	t.Run("reports conflicts at the workload's own scheduling path", func(t *testing.T) {
		t.Parallel()

		device := runtimedefinition.Workload{
			Kind:             "Device",
			Namespace:        testNamespace,
			Name:             "phone",
			RuntimeClassName: sysboxRC,
			Scheduling:       runtimedef.PodRequirements{HostUsers: ptr.To(true)},
			SchedulingPath:   field.NewPath("spec", "pod"),
		}

		decision := resolve(device)

		require.False(t, decision.Resolved())
		assert.Equal(t, "spec.pod.hostUsers", decision.Rejection.Path.String())
		assert.Contains(t, decision.Rejection.Message, "Device sets true")
	})
}

func TestResolveFeatures(t *testing.T) {
	t.Parallel()

	t.Run("enables the mode the runtime provides", func(t *testing.T) {
		t.Parallel()

		w := workspace(sysboxRC)
		w.Features = []runtimedefinition.FeatureRequest{dockerRequest()}

		decision := resolve(w)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: "Unprivileged"}}, decision.Plan.Features)
		mode, ok := decision.Plan.FeatureMode(runtimedef.FeatureDocker)
		assert.True(t, ok)
		assert.Equal(t, "Unprivileged", mode)
	})

	t.Run("rejects a Feature the runtime does not support", func(t *testing.T) {
		t.Parallel()

		w := workspace(gvisorRC)
		w.Features = []runtimedefinition.FeatureRequest{dockerRequest()}

		decision := resolve(w)

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonIncompatibleCapabilities, decision.Rejection.Reason)
		assert.Equal(t, `spec.docker: RuntimeClass "gvisor" does not support Docker-in-Docker`, decision.Rejection.String())
	})

	t.Run("rejects a mode a Feature Gate refuses and names the gate", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Features = []runtimedefinition.FeatureRequest{dockerRequest()}

		decision := runtimedefinition.Resolve(runtimedefinition.Input{
			Workload: w,
			Preset:   runtimedef.ResolveDefault(""),
			Gates: []runtimedefinition.Gate{{
				Name:    unsafeGate,
				Feature: runtimedef.FeatureDocker,
				Mode:    string(runtimedef.DockerModeUnsafePrivileged),
				Allowed: false,
			}},
		})

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonFeatureGateRefused, decision.Rejection.Reason)
		assert.Equal(t, "spec.docker", decision.Rejection.Path.String())
		assert.Contains(t, decision.Rejection.Message, unsafeGate)
	})

	t.Run("records the gates an enabled Feature consulted", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Features = []runtimedefinition.FeatureRequest{dockerRequest()}

		decision := runtimedefinition.Resolve(runtimedefinition.Input{
			Workload: w,
			Preset:   runtimedef.ResolveDefault(""),
			Gates: []runtimedefinition.Gate{
				{Name: unsafeGate, Feature: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnsafePrivileged), Allowed: true},
				{Name: "gpu.example", Feature: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeVFIO), Allowed: false},
			},
		})

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, []string{unsafeGate}, decision.Plan.FeatureGates)
		assert.Equal(t, []string{unsafeGate}, decision.Runtime().FeatureGates)
	})

	t.Run("never downgrades to a mode the workload did not ask for", func(t *testing.T) {
		t.Parallel()

		w := workspace("kata-qemu")
		w.Features = []runtimedefinition.FeatureRequest{{
			Feature: runtimedef.FeatureGPU,
			Modes:   []string{string(runtimedef.GPUModeHostDevice), string(runtimedef.GPUModeNVProxy)},
			Path:    field.NewPath("spec", "gpu"),
		}}

		decision := resolve(w)

		require.False(t, decision.Resolved())
		assert.Equal(t, runtimedefinition.ReasonIncompatibleCapabilities, decision.Rejection.Reason)
		assert.Equal(t, `spec.gpu: gpu needs mode HostDevice or NVProxy, but RuntimeClass "kata-qemu" provides VFIO`, decision.Rejection.String())
	})

	t.Run("lets a Device request fewer Features than a Workspace", func(t *testing.T) {
		t.Parallel()

		device := runtimedefinition.Workload{Kind: "Device", Namespace: testNamespace, Name: "phone", RuntimeClassName: gvisorRC}

		decision := resolve(device)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Empty(t, decision.Plan.Features)
	})
}

func TestResolveFingerprint(t *testing.T) {
	t.Parallel()

	placement := runtimedef.PodRequirements{NodeSelector: map[string]string{poolKey: "a", zoneKey: "b", archKey: "c"}}

	t.Run("is stable across resolutions of the same inputs", func(t *testing.T) {
		t.Parallel()

		first := resolve(workspace(""), newDef("pool", withPod(placement)))
		second := resolve(workspace(""), newDef("pool", withPod(placement)))

		require.True(t, first.Resolved(), first.Rejection)
		assert.Len(t, first.Plan.Fingerprint, 64)
		assert.Equal(t, first.Plan.Fingerprint, second.Plan.Fingerprint)
	})

	t.Run("ignores the definition name, generation, and update policy", func(t *testing.T) {
		t.Parallel()

		first := resolve(workspace(""), newDef("pool", withPod(placement)))
		second := resolve(workspace(""), newDef("renamed", withPod(placement), withGeneration(7), withPolicy(configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)))

		assert.Equal(t, first.Plan.Fingerprint, second.Plan.Fingerprint)
	})

	t.Run("changes when the plan changes", func(t *testing.T) {
		t.Parallel()

		first := resolve(workspace(""), newDef("pool", withPod(placement)))
		changed := resolve(workspace(""), newDef("pool", withPod(runtimedef.PodRequirements{NodeSelector: map[string]string{poolKey: "other"}})))

		assert.NotEqual(t, first.Plan.Fingerprint, changed.Plan.Fingerprint)
	})

}

func TestResolveChangeSafety(t *testing.T) {
	t.Parallel()

	placement := func(value string) defOption {
		return withPod(runtimedef.PodRequirements{NodeSelector: map[string]string{poolKey: value}})
	}

	// record resolves defs once and returns what a workload would have
	// recorded in status.runtime.
	record := func(t *testing.T, defs ...configsv1alpha1.RuntimeDefinition) *runtimedef.ResolvedRuntime {
		t.Helper()

		decision := resolve(workspace(""), defs...)
		require.True(t, decision.Resolved(), decision.Rejection)

		return decision.Runtime()
	}

	resolveWith := func(current runtimedefinition.Current, defs ...configsv1alpha1.RuntimeDefinition) runtimedefinition.Decision {
		return runtimedefinition.Resolve(runtimedefinition.Input{
			Workload:    workspace(""),
			Preset:      runtimedef.ResolveDefault(""),
			Definitions: runtimedefinition.NewDefinitions(defs),
			Current:     current,
		})
	}

	t.Run("creates a Pod when the workload has none", func(t *testing.T) {
		t.Parallel()

		decision := resolveWith(runtimedefinition.Current{}, newDef("pool", placement("a")))
		assert.Equal(t, runtimedefinition.ActionCreate, decision.Action)
	})

	t.Run("adopts the first fingerprint of a running Pod without making it Outdated", func(t *testing.T) {
		t.Parallel()

		decision := resolveWith(runtimedefinition.Current{HasPod: true}, newDef("pool", placement("a")))

		assert.Equal(t, runtimedefinition.ActionAdopt, decision.Action)
		assert.False(t, decision.Outdated())
		assert.NotEmpty(t, decision.Runtime().Fingerprint)
	})

	t.Run("keeps a Pod whose plan did not change", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("pool", placement("a")))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded}, newDef("pool", placement("a"), withGeneration(2)))

		assert.Equal(t, runtimedefinition.ActionKeep, decision.Action)
	})

	t.Run("replaces an idle Pod when the applied definition advances under ReplaceWhenIdle", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("pool", placement("a")))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded}, newDef("pool", placement("b"), withGeneration(2)))

		assert.Equal(t, runtimedefinition.ActionReplaceWhenIdle, decision.Action)
		assert.True(t, decision.Outdated())
	})

	t.Run("pins the Pod when the applied definition advances under Pin", func(t *testing.T) {
		t.Parallel()

		pin := withPolicy(configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)
		recorded := record(t, newDef("pool", placement("a"), pin))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded}, newDef("pool", placement("b"), pin))

		assert.Equal(t, runtimedefinition.ActionPin, decision.Action)
		assert.True(t, decision.Outdated())
	})

	t.Run("applies the update policy when a setting outside the definition changes", func(t *testing.T) {
		t.Parallel()

		type settings struct{ Lazy bool }

		for policy, want := range map[configsv1alpha1.RuntimeDefinitionUpdatePolicy]runtimedefinition.Action{
			configsv1alpha1.RuntimeDefinitionUpdatePolicyPin:             runtimedefinition.ActionPin,
			configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle: runtimedefinition.ActionReplaceWhenIdle,
		} {
			def := newDef("pool", placement("a"), withPolicy(policy))
			resolveSettings := func(current runtimedefinition.Current, settings any) runtimedefinition.Decision {
				return runtimedefinition.Resolve(runtimedefinition.Input{
					Workload:    workspace(""),
					Preset:      runtimedef.ResolveDefault(""),
					Definitions: runtimedefinition.NewDefinitions([]configsv1alpha1.RuntimeDefinition{def}),
					Current:     current,
					Settings:    settings,
				})
			}

			recorded := resolveSettings(runtimedefinition.Current{}, settings{Lazy: false}).Runtime()
			current := runtimedefinition.Current{HasPod: true, Recorded: recorded}

			assert.Equal(t, runtimedefinition.ActionKeep, resolveSettings(current, settings{Lazy: false}).Action, policy)

			decision := resolveSettings(current, settings{Lazy: true})
			assert.Equal(t, want, decision.Action, policy)
			assert.True(t, decision.Outdated(), policy)
		}
	})

	t.Run("pins when the winner changes and either side pins", func(t *testing.T) {
		t.Parallel()

		pin := withPolicy(configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)

		oldPins := record(t, newDef("old", withPriority(1), placement("a"), pin))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: oldPins},
			newDef("old", withPriority(1), placement("a"), pin),
			newDef("new", withPriority(2), placement("b")),
		)
		assert.Equal(t, runtimedefinition.ActionPin, decision.Action, "the old definition pins")

		oldReplaces := record(t, newDef("old", withPriority(1), placement("a")))
		decision = resolveWith(runtimedefinition.Current{HasPod: true, Recorded: oldReplaces},
			newDef("old", withPriority(1), placement("a")),
			newDef("new", withPriority(2), placement("b"), pin),
		)
		assert.Equal(t, runtimedefinition.ActionPin, decision.Action, "the new definition pins")

		decision = resolveWith(runtimedefinition.Current{HasPod: true, Recorded: oldReplaces},
			newDef("old", withPriority(1), placement("a")),
			newDef("new", withPriority(2), placement("b")),
		)
		assert.Equal(t, runtimedefinition.ActionReplaceWhenIdle, decision.Action, "neither side pins")
	})

	t.Run("does not fall back when the applied definition is deleted", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("applied", withPriority(2), placement("a")))
		next := newDef("next", withPriority(1), placement("b"))

		running := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded}, next)
		assert.Equal(t, runtimedefinition.ActionHold, running.Action)
		assert.Equal(t, runtimedefinition.ReasonAppliedDefinitionUnavailable, running.Rejection.Reason)
		assert.Contains(t, running.Rejection.Message, `"applied" was deleted`)
		assert.Nil(t, running.Runtime(), "the recorded runtime is kept")

		stopped := resolveWith(runtimedefinition.Current{Recorded: recorded}, next)
		assert.Equal(t, runtimedefinition.ActionBlock, stopped.Action)
	})

	// ROOT CAUSE:
	//
	// checkNoFallback found the recorded applied definition by name only, and
	// status.runtime recorded no UID. A definition deleted and created again
	// under the same name (with weaker capabilities or other placement) was
	// taken for the original, so a running Pod became Outdated and was
	// replaced instead of held (ADR 0016: a deleted applied definition never
	// changes a running Pod).
	//
	// The applied definition now records its UID, and a definition with the
	// same name but another UID counts as deleted.
	t.Run("does not fall back when the applied definition is deleted and created again under the same name", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("sandbox", withUID("uid-original"), withGeneration(3), placement("a")))
		require.Equal(t, types.UID("uid-original"), recorded.Definition.UID)

		recreated := newDef("sandbox", withUID("uid-recreated"), placement("b"))

		running := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded}, recreated)
		assert.Equal(t, runtimedefinition.ActionHold, running.Action)
		require.NotNil(t, running.Rejection)
		assert.Equal(t, runtimedefinition.ReasonAppliedDefinitionUnavailable, running.Rejection.Reason)
		assert.Contains(t, running.Rejection.Message, `"sandbox" was deleted`)
	})

	t.Run("does not fall back when the applied definition is no longer accepted", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("applied", withPriority(2), placement("a")))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded},
			newDef("applied", withPriority(2), placement("a"), rejected()),
			newDef("next", withPriority(1), placement("b")),
		)

		assert.Equal(t, runtimedefinition.ActionHold, decision.Action)
		assert.Equal(t, runtimedefinition.ReasonAppliedDefinitionUnavailable, decision.Rejection.Reason)
		assert.Contains(t, decision.Rejection.Message, "not accepted")
	})

	t.Run("holds a running Pod when a tie appears", func(t *testing.T) {
		t.Parallel()

		recorded := record(t, newDef("applied", withPriority(2), placement("a")))
		decision := resolveWith(runtimedefinition.Current{HasPod: true, Recorded: recorded},
			newDef("applied", withPriority(2), placement("a")),
			newDef("rival", withPriority(2), placement("b")),
		)

		assert.Equal(t, runtimedefinition.ActionHold, decision.Action)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, decision.Rejection.Reason)
	})

	t.Run("holds a running Pod when a Feature Gate now refuses its request", func(t *testing.T) {
		t.Parallel()

		w := workspace("")
		w.Features = []runtimedefinition.FeatureRequest{dockerRequest()}
		gate := runtimedefinition.Gate{Name: unsafeGate, Feature: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnsafePrivileged), Allowed: true}

		allowed := runtimedefinition.Resolve(runtimedefinition.Input{Workload: w, Preset: runtimedef.ResolveDefault(""), Gates: []runtimedefinition.Gate{gate}})
		require.True(t, allowed.Resolved(), allowed.Rejection)

		gate.Allowed = false
		refused := runtimedefinition.Resolve(runtimedefinition.Input{
			Workload: w,
			Preset:   runtimedef.ResolveDefault(""),
			Gates:    []runtimedefinition.Gate{gate},
			Current:  runtimedefinition.Current{HasPod: true, Recorded: allowed.Runtime()},
		})

		assert.Equal(t, runtimedefinition.ActionHold, refused.Action)
		assert.Equal(t, runtimedefinition.ReasonFeatureGateRefused, refused.Rejection.Reason)
	})
}
