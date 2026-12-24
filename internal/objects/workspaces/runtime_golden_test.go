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
	"bufio"
	"bytes"
	stderrors "errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

var updateRuntimeGolden = flag.Bool("update", false, "Rewrite the golden files under testdata/runtime")

const runtimeGoldenDir = "testdata/runtime"

// runtimeGoldenObserved holds the cluster facts a case observes before
// planning. Every field is optional.
type runtimeGoldenObserved struct {
	// HomeClaim is an existing Home PVC whose volumeMode constrains planning.
	HomeClaim *corev1.PersistentVolumeClaim `json:"homeClaim,omitempty"`
}

type runtimeGoldenError struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type runtimeGoldenPlacement struct {
	RuntimeClassName *string             `json:"runtimeClassName,omitempty"`
	NodeSelector     map[string]string   `json:"nodeSelector,omitempty"`
	Tolerations      []corev1.Toleration `json:"tolerations,omitempty"`
	Affinity         *corev1.Affinity    `json:"affinity,omitempty"`
}

type runtimeGoldenHomeVolume struct {
	Requested       corev1.PersistentVolumeMode `json:"requested"`
	RequestedSource string                      `json:"requestedSource"`
	Effective       corev1.PersistentVolumeMode `json:"effective"`
}

// runtimeGoldenResourcePlan is the container resource and DRA claim plan.
type runtimeGoldenResourcePlan struct {
	Resources       corev1.ResourceRequirements           `json:"resources"`
	PodClaims       []corev1.PodResourceClaim             `json:"podClaims,omitempty"`
	ContainerClaims []corev1.ResourceClaim                `json:"containerClaims,omitempty"`
	ClaimsHash      string                                `json:"claimsHash,omitempty"`
	DesiredTemplate *resourcev1.ResourceClaimTemplateSpec `json:"desiredTemplate,omitempty"`
}

// runtimeGoldenPlan is either the rejection that planning returned or the
// resolved plan, so a rejected case does not print zero-valued plan fields.
type runtimeGoldenPlan struct {
	*runtimeGoldenResolved

	Error *runtimeGoldenError `json:"error,omitempty"`
}

// runtimeGoldenResolution is the resolver's decision: what the controller does
// with the Workspace Pod and the Resolved Runtime it records.
type runtimeGoldenResolution struct {
	Action  runtimedefinition.Action    `json:"action"`
	Runtime *runtimedef.ResolvedRuntime `json:"runtime"`
}

// runtimeGoldenResolved is the stable projection of PlannedRuntimeDefinition
// and the ResolvedWorkspace fields that runtime resolution decides.
type runtimeGoldenResolved struct {
	Resolution         runtimeGoldenResolution              `json:"resolution"`
	RuntimeClassName   string                               `json:"runtimeClassName,omitempty"`
	Definition         runtimedef.Definition                `json:"definition"`
	Placement          runtimeGoldenPlacement               `json:"placement"`
	HostUsers          *bool                                `json:"hostUsers,omitempty"`
	UseLXCFS           bool                                 `json:"useLxcfs"`
	LXCFSDir           string                               `json:"lxcfsDir,omitempty"`
	HomeVolume         runtimeGoldenHomeVolume              `json:"homeVolume"`
	UseBlockDocker     bool                                 `json:"useBlockDocker"`
	DockerUnprivileged bool                                 `json:"dockerUnprivileged"`
	Docker             *rcplatform.WorkspaceDockerPodConfig `json:"docker,omitempty"`
	ResourcePlan       runtimeGoldenResourcePlan            `json:"resourcePlan"`
}

var runtimeGoldenSources = map[cfval.Source]string{
	cfval.SourceUnset:     "Unset",
	cfval.SourceBuiltin:   "Builtin",
	cfval.SourceDefault:   "Default",
	cfval.SourceRollout:   "Rollout",
	cfval.SourceExplicit:  "Explicit",
	cfval.SourceInherited: "Inherited",
	cfval.SourceObserved:  "Observed",
}

// TestRuntimeResolutionGolden pins how a Workspace, manager config,
// RuntimeDefinitions, built-in presets, and observed facts resolve into a
// runtime plan and a Workspace Pod. Each directory under testdata/runtime is
// one case; run `go test -run TestRuntimeResolutionGolden -update` to rewrite
// plan.yaml and pod.yaml after an intended change.
//
// The pass mirrors the pure steps the Workspace controller runs for a blank
// Workspace before it creates the runtime Pod: PlanPlatform,
// PlanBlankWorkspace, ResolveRuntime, the ApplyObservedHome volume mode,
// PlanServiceAccount, the no-StorageClass branch of SyncDocker, and
// BuildRuntimePod. A case's workspace.yaml status (podName and runtime)
// is what the resolver's change-safety rules read as the current state.
func TestRuntimeResolutionGolden(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(runtimeGoldenDir)
	require.NoError(t, err)

	cases := 0

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		cases++
		dir := filepath.Join(runtimeGoldenDir, entry.Name())

		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()

			plan, pod := resolveRuntimeGoldenCase(t, dir)

			planYAML, err := yaml.Marshal(plan)
			require.NoError(t, err)
			assertRuntimeGolden(t, filepath.Join(dir, "plan.yaml"), planYAML)

			podPath := filepath.Join(dir, "pod.yaml")
			if pod == nil {
				_, err := os.Stat(podPath)
				assert.ErrorIs(t, err, os.ErrNotExist, "a rejected case must not keep a pod.yaml")

				return
			}

			podYAML, err := yaml.Marshal(pod)
			require.NoError(t, err)
			assertRuntimeGolden(t, podPath, podYAML)
		})
	}

	assert.NotZero(t, cases, "testdata/runtime must contain golden cases")
}

func assertRuntimeGolden(t *testing.T, path string, actual []byte) {
	t.Helper()

	if *updateRuntimeGolden {
		require.NoError(t, os.WriteFile(path, actual, 0o644))
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden file; run with -update")
	assert.Equal(t, string(want), string(actual), "golden mismatch for %s; run with -update after an intended change", path)
}

func resolveRuntimeGoldenCase(t *testing.T, dir string) (*runtimeGoldenPlan, *corev1.Pod) {
	t.Helper()

	ws := new(workspacesv1alpha1.Workspace)
	require.NoError(t, yaml.UnmarshalStrict(readRuntimeGoldenFile(t, dir, "workspace.yaml", true), ws))

	observed := new(runtimeGoldenObserved)
	require.NoError(t, yaml.UnmarshalStrict(readRuntimeGoldenFile(t, dir, "observed.yaml", false), observed))

	defs := decodeRuntimeGoldenDefinitions(t, readRuntimeGoldenFile(t, dir, "definitions.yaml", false))

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, readRuntimeGoldenFile(t, dir, "manager-config.yaml", true), "golden")
	require.NoError(t, err)

	target, err := store.ResolveForWorkspace(t.Context(), ws, nil)
	require.NoError(t, err)

	cfg := ReconcileHomeConfig(target, storagearchive.Config{})

	resolved, err := PlanPlatform(ws, cfg)
	if err != nil {
		return runtimeGoldenRejection(t, err), nil
	}

	require.NoError(t, PlanBlankWorkspace(ws, resolved))

	err = resolved.ResolveRuntime(ws, observed.HomeClaim, defs, ws.Status.PodName != "")
	if err != nil {
		return runtimeGoldenRejection(t, err), nil
	}

	rtPlan := resolved.RuntimeDef
	resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Name, 0)
	resolved.HomeBlockVolume = rtPlan.HomeVolume.Effective == corev1.PersistentVolumeBlock
	resolved.ServiceAccount, resolved.AutomountSAToken = PlanServiceAccount(ws, resolved.Runtime)

	if cfg.DockerEnabled().ToValue() {
		defaultSize := cfg.Docker.DefaultStorage.DeepCopy()
		resolved.Docker = &rcplatform.WorkspaceDockerPodConfig{
			Image:            cfg.Docker.DinDImage,
			RegistryMirror:   cfg.Docker.RegistryMirror,
			Lazy:             cfg.Docker.Lazy,
			Unprivileged:     rtPlan.DockerUnprivileged,
			EphemeralStorage: &defaultSize,
		}
	}

	pod, err := BuildRuntimePod(ws, resolved)
	require.NoError(t, err)

	plan := &runtimeGoldenResolved{
		Resolution: runtimeGoldenResolution{
			Action:  rtPlan.Resolution.Action,
			Runtime: rtPlan.Resolution.Runtime(),
		},
		RuntimeClassName: rtPlan.RuntimeClassName,
		Definition:       rtPlan.Definition,
		Placement: runtimeGoldenPlacement{
			RuntimeClassName: rtPlan.Placement.RuntimeClassName,
			NodeSelector:     rtPlan.Placement.NodeSelector,
			Tolerations:      rtPlan.Placement.Tolerations,
			Affinity:         rtPlan.Placement.Affinity,
		},
		HostUsers: rtPlan.HostUsers,
		UseLXCFS:  rtPlan.UseLXCFS,
		LXCFSDir:  resolved.LXCFSDir,
		HomeVolume: runtimeGoldenHomeVolume{
			Requested:       rtPlan.HomeVolume.Requested.ToValue(),
			RequestedSource: runtimeGoldenSources[rtPlan.HomeVolume.Requested.Source()],
			Effective:       rtPlan.HomeVolume.Effective,
		},
		UseBlockDocker:     rtPlan.UseBlockDocker,
		DockerUnprivileged: rtPlan.DockerUnprivileged,
		Docker:             resolved.Docker,
		ResourcePlan: runtimeGoldenResourcePlan{
			Resources:       resolved.GPUPlan.Resources,
			PodClaims:       resolved.GPUPlan.PodClaims,
			ContainerClaims: resolved.GPUPlan.ContainerClaims,
			ClaimsHash:      resolved.GPUPlan.ClaimsHash,
		},
	}
	if tmpl := resolved.GPUPlan.DesiredTemplate; tmpl != nil {
		plan.ResourcePlan.DesiredTemplate = &tmpl.Spec
	}

	return &runtimeGoldenPlan{runtimeGoldenResolved: plan}, pod
}

func runtimeGoldenRejection(t *testing.T, err error) *runtimeGoldenPlan {
	t.Helper()

	if blocker, ok := conditions.AsBlockedError(err); ok {
		return &runtimeGoldenPlan{
			Error: &runtimeGoldenError{
				Reason:  blocker.Reason,
				Message: blocker.Message,
			},
		}
	}

	condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
	require.True(t, ok, "planning failed with a non-condition error: %v", err)

	return &runtimeGoldenPlan{
		Error: &runtimeGoldenError{
			Reason:  condErr.Reason,
			Message: condErr.Message,
		},
	}
}

func readRuntimeGoldenFile(t *testing.T, dir, name string, required bool) []byte {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, name))
	if !required && stderrors.Is(err, os.ErrNotExist) {
		return nil
	}

	require.NoError(t, err)

	return raw
}

func decodeRuntimeGoldenDefinitions(t *testing.T, raw []byte) []configsv1alpha1.RuntimeDefinition {
	t.Helper()

	var defs []configsv1alpha1.RuntimeDefinition

	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
	for {
		doc, err := reader.Read()
		if stderrors.Is(err, io.EOF) {
			return defs
		}

		require.NoError(t, err)

		def := new(configsv1alpha1.RuntimeDefinition)
		require.NoError(t, yaml.UnmarshalStrict(doc, def))

		if def.Name != "" {
			defs = append(defs, *def)
		}
	}
}

// TestDecideRuntimeDefinitionGolden checks that DecideRuntimeDefinition, which
// rcctl doctor calls, reaches the same decision as the controller path on every
// golden case: the same rejection, or the same action and Resolved Runtime.
// Cases that fail for a reason outside the resolver (for example the home
// volume) have no resolver decision to compare.
func TestDecideRuntimeDefinitionGolden(t *testing.T) {
	t.Parallel()

	resolverReasons := []string{
		runtimedefinition.ReasonDefinitionTie,
		runtimedefinition.ReasonSchedulingConflict,
		runtimedefinition.ReasonIncompatibleCapabilities,
		runtimedefinition.ReasonFeatureGateRefused,
		runtimedefinition.ReasonAppliedDefinitionUnavailable,
	}

	entries, err := os.ReadDir(runtimeGoldenDir)
	require.NoError(t, err)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		dir := filepath.Join(runtimeGoldenDir, entry.Name())

		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()

			plan, _ := resolveRuntimeGoldenCase(t, dir)

			ws := new(workspacesv1alpha1.Workspace)
			require.NoError(t, yaml.UnmarshalStrict(readRuntimeGoldenFile(t, dir, "workspace.yaml", true), ws))

			defs := decodeRuntimeGoldenDefinitions(t, readRuntimeGoldenFile(t, dir, "definitions.yaml", false))

			store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, readRuntimeGoldenFile(t, dir, "manager-config.yaml", true), "golden")
			require.NoError(t, err)

			target, err := store.ResolveForWorkspace(t.Context(), ws, nil)
			require.NoError(t, err)

			decision, ok, err := ReconcileHomeConfig(target, storagearchive.Config{}).DecideRuntimeDefinition(ws, defs)
			require.NoError(t, err)
			require.True(t, ok, "every golden case runs on Linux")

			switch {
			case plan.Error != nil && slices.Contains(resolverReasons, plan.Error.Reason):
				require.NotNil(t, decision.Rejection)
				assert.Equal(t, plan.Error.Reason, decision.Rejection.Reason)
				assert.Equal(t, plan.Error.Message, decision.Rejection.String())
			case plan.Error != nil:
				t.Skipf("planning failed outside the resolver: %s", plan.Error.Reason)
			default:
				require.Nil(t, decision.Rejection)
				assert.Equal(t, plan.Resolution.Action, decision.Action)
				assert.Equal(t, plan.Resolution.Runtime, decision.Runtime())
			}
		})
	}
}
