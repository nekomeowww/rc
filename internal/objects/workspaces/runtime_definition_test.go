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

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func requireBlocked(t *testing.T, err error) *conditions.BlockedError {
	t.Helper()

	condErr, ok := stderrors.AsType[*conditions.BlockedError](err)
	require.True(t, ok, "expected *conditions.BlockedError, got %T (%v)", err, err)

	return condErr
}

const (
	blockOnlyClass         = "custom-block-only"
	sandboxClass           = "gvisor"
	testKataRuntimeClass   = "kata-clh-runtime-rs"
	testSysboxRuntimeClass = "sysbox-runc"
	testSysboxGlob         = "sysbox-*"
)

func TestPlanRuntimeDefinition(t *testing.T) {
	t.Parallel()

	t.Run("plans sysbox unprivileged DinD with hostUsers=false and Filesystem Docker fallback", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			Docker: &DockerConfig{
				RuntimeClass:      testKataRuntimeClass,
				StorageVolumeMode: DockerStorageVolumeModeBlock,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "sysbox-runc", plan.RuntimeClassName)
		require.NotNil(t, plan.HostUsers)
		assert.False(t, *plan.HostUsers)
		assert.Equal(t, runtimedef.DockerModeUnprivileged, plan.DockerMode)
		assert.False(t, plan.UseBlockDocker, "sysbox must fall back to Filesystem Docker volume even when global mode is block")
		assert.False(t, plan.UseLXCFS)
	})

	// Decision R1 of the Pod Modules design: the manager config settings the
	// Feature renderers write into the Pod Manifest are plan fingerprint
	// inputs, so the resolver applies the update policy to a change of them.
	t.Run("changes the runtime fingerprint with each manager config setting of the Pod Manifest", func(t *testing.T) {
		t.Parallel()

		base := func() runtimeDefinitionInput {
			return runtimeDefinitionInput{
				OS:               corev1.Linux,
				EvalContext:      managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
				Docker:           &DockerConfig{RuntimeClass: testSysboxRuntimeClass},
				DataPlaneEnabled: true,
				DataPlane: managerconfig.DataPlaneConfig{
					GatewaySPIFFEID: "spiffe://example.com/ns/rc-system/sa/rc-gateway",
				},
			}
		}

		fingerprint := func(t *testing.T, in runtimeDefinitionInput) string {
			t.Helper()

			plan, err := PlanRuntimeDefinition(in)
			require.NoError(t, err)

			return plan.RuntimeFingerprint()
		}

		want := fingerprint(t, base())

		for _, tc := range []struct {
			name   string
			mutate func(in *runtimeDefinitionInput)
		}{
			{name: "docker lazy", mutate: func(in *runtimeDefinitionInput) { in.Docker.Lazy = true }},
			{name: "docker registry mirror", mutate: func(in *runtimeDefinitionInput) { in.Docker.RegistryMirror = "https://mirror.example.com" }},
			{name: "docker storage volume mode", mutate: func(in *runtimeDefinitionInput) { in.Docker.StorageVolumeMode = DockerStorageVolumeModeBlock }},
			{
				name: "Data Plane gateway SPIFFE ID",
				mutate: func(in *runtimeDefinitionInput) {
					in.DataPlane.GatewaySPIFFEID = "spiffe://example.com/ns/rc-system/sa/other"
				},
			},
			{name: "Data Plane SPIFFE socket directory", mutate: func(in *runtimeDefinitionInput) { in.DataPlane.SPIFFESocketDir = "/run/spiffe" }},
			{name: "Data Plane PodCertificate signer", mutate: func(in *runtimeDefinitionInput) { in.DataPlane.PodCertificateSigner = "example.com/signer" }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				in := base()
				tc.mutate(&in)
				assert.NotEqual(t, want, fingerprint(t, in))
			})
		}
	})

	t.Run("rejects sysbox when actual home PVC is Block", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: "sysbox-runc"},
			HomeVolume:  homeVolumeInput{Existing: cfval.Of(corev1.PersistentVolumeBlock, cfval.SourceObserved)},
		})
		assert.Nil(t, plan)
		rej := requireBlocked(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Block")
	})

	t.Run("falls back to first supported mode when RuntimeDefinition only supports Block", func(t *testing.T) {
		t.Parallel()

		blockOnlyDef := configsv1alpha1.RuntimeDefinition{
			Name: blockOnlyClass,
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					RuntimeClasses: []string{blockOnlyClass},
				},
				Capabilities: &runtimedef.Capabilities{
					Storage: &runtimedef.StorageCapability{
						Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock),
					},
				},
			},
		}

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions(blockOnlyDef),
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceDefault)},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Equal(t, corev1.PersistentVolumeBlock, plan.HomeVolume.Effective)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.HomeVolume.Requested.ToValue())

		_, err = PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: blockOnlyClass},
			HomeVolume:         homeVolumeInput{Requested: cfval.Of(corev1.PersistentVolumeFilesystem, cfval.SourceExplicit)},
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions(blockOnlyDef),
		})
		rej := requireBlocked(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "volumeMode=Filesystem")
		assert.Contains(t, rej.Message, "use Block")
	})

	t.Run("rejects gvisor with DinD and accepts gvisor nvproxy with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass},
			Docker:      new(DockerConfig),
			GPU:         gpu,
		})
		rej := requireBlocked(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: sandboxClass, HasGPU: true},
			GPU:         gpu,
		})
		require.NoError(t, err)
		assert.NotNil(t, plan.Definition.Capabilities.Resources.GPU.NVProxy)
	})

	t.Run("rejects kata with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		gpu := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: "gpu.example.com",
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:          corev1.Linux,
			EvalContext: managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass, HasGPU: true},
			GPU:         gpu,
		})
		rej := requireBlocked(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Contains(t, rej.Message, "VFIO")
	})

	t.Run("rejects unsafe default runtime DinD unless explicitly allowed", func(t *testing.T) {
		t.Parallel()

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:     corev1.Linux,
			Docker: new(DockerConfig),
		})
		rej := requireBlocked(t, err)
		assert.Equal(t, runtimedefinition.ReasonFeatureGateRefused, rej.Reason)
		assert.Contains(t, rej.Message, "docker.allowUnsafeDefaultRuntime")

		_, err = PlanRuntimeDefinition(runtimeDefinitionInput{
			OS: corev1.Linux,
			Docker: &DockerConfig{
				AllowUnsafeDefaultRuntime: true,
			},
		})
		require.NoError(t, err)
	})

	t.Run("applies CEL when rule and Pod affinity overlay on matching GPU workspace", func(t *testing.T) {
		t.Parallel()

		affinity := &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "gpu.example.com/pool",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"sysbox"},
								},
							},
						},
					},
				},
			},
		}

		runtimeDefs := []configsv1alpha1.RuntimeDefinition{
			{
				Name: "sysbox-gpu-affinity",
				Spec: configsv1alpha1.RuntimeDefinitionSpec{
					Priority: 10,
					Match: configsv1alpha1.RuntimeDefinitionMatch{
						RuntimeClasses: []string{testSysboxGlob},
						When:           "hasGPU",
					},
					Pod: &runtimedef.PodRequirements{
						Affinity: affinity,
					},
					Capabilities: &runtimedef.Capabilities{
						Resources: &runtimedef.ResourcesCapability{
							CPU: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
							Memory: &runtimedef.ResourceResizeCapability{
								ResizeBehavior: &runtimedef.ResourceResizeBehavior{InPlace: &runtimedef.ResourceResizeBehaviorInPlace{}},
							},
						},
					},
				},
			},
		}

		withGPU, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass, HasGPU: true},
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions(runtimeDefs...),
		})
		require.NoError(t, err)
		assert.Equal(t, affinity, withGPU.Placement.Affinity)
		assert.True(t, withGPU.Definition.SupportsInPlaceResize())

		withoutGPU, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:                 corev1.Linux,
			EvalContext:        managerconfig.EvalContext{RuntimeClass: testSysboxRuntimeClass},
			RuntimeDefinitions: k8stest.AcceptRuntimeDefinitions(runtimeDefs...),
		})
		require.NoError(t, err)
		assert.Nil(t, withoutGPU.Placement.Affinity)
		assert.False(t, withoutGPU.Definition.SupportsInPlaceResize())
	})
	t.Run("rejects DataPlane on Kata without podCertificateSigner", func(t *testing.T) {
		t.Parallel()

		_, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:               corev1.Linux,
			EvalContext:      managerconfig.EvalContext{RuntimeClass: testKataRuntimeClass},
			DataPlaneEnabled: true,
		})
		rej := requireBlocked(t, err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
		assert.Equal(t, `spec.dataPlane: dataPlane needs mode CSI, but RuntimeClass "kata-clh-runtime-rs" provides PodCertificate`, rej.Message)
	})

	t.Run("filters RuntimeDefinition watch namespaces via glob patterns", func(t *testing.T) {
		t.Parallel()

		def := &configsv1alpha1.RuntimeDefinition{
			Spec: configsv1alpha1.RuntimeDefinitionSpec{
				Match: configsv1alpha1.RuntimeDefinitionMatch{
					Namespaces: []string{"team-*"},
				},
			},
		}
		assert.True(t, runtimeDefinitionMatchesNamespace(def, "team-ai"))
		assert.False(t, runtimeDefinitionMatchesNamespace(def, "default"))
		assert.True(t, runtimeDefinitionMatchesNamespace(nil, "default"))
	})

	// ROOT CAUSE:
	//
	// planRuntimeDefinition previously resolved Linux RuntimeDefinitions and
	// copied def.Pod.HostUsers before checking in.OS != corev1.Linux.
	// A non-Linux Workspace (Windows or Darwin) with a Linux defaultRuntimeClassName
	// such as sysbox-runc inherited HostUsers=false onto its Pod spec.
	//
	// Returning early for non-Linux OS preserves only explicit placement fields
	// and leaves HostUsers nil.
	t.Run("non-Linux workspace does not inherit HostUsers from Linux RuntimeDefinition", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanRuntimeDefinition(runtimeDefinitionInput{
			OS:           corev1.Windows,
			NodeSelector: map[string]string{"node-pool": "win"},
			Tolerations:  []corev1.Toleration{{Key: "os", Value: string(corev1.Windows), Operator: corev1.TolerationOpEqual}},
		})
		require.NoError(t, err)
		require.NotNil(t, plan)
		assert.Nil(t, plan.HostUsers)
		assert.Empty(t, plan.RuntimeClassName)
		assert.Nil(t, plan.Placement.RuntimeClassName)
		assert.Equal(t, map[string]string{"node-pool": "win"}, plan.Placement.NodeSelector)
		require.Len(t, plan.Placement.Tolerations, 1)
	})

	// ROOT CAUSE:
	//
	// ResolveRuntimePlan set UseHotMounts from the runtime's HotMount
	// capability alone, and every built-in preset declares it. So every Linux
	// Workspace and warm Pod got the inline CSI volumes of the hot-mount bus,
	// and on a cluster without rc-node kubelet could not find the CSI driver
	// and left every Pod in ContainerCreating.
	//
	// The plan now also needs the manager config switch runtime.hotMounts,
	// which the Helm chart turns on together with rc-node.
	t.Run("uses hot mounts only when the manager config turns them on", func(t *testing.T) {
		t.Parallel()

		for _, runtimeClass := range []string{"", testSysboxRuntimeClass, sandboxClass, testKataRuntimeClass} {
			in := runtimeDefinitionInput{
				OS:          corev1.Linux,
				EvalContext: managerconfig.EvalContext{RuntimeClass: runtimeClass},
			}

			off, err := PlanRuntimeDefinition(in)
			require.NoError(t, err)
			assert.True(t, off.Definition.HotMountSupported(), "the %q preset supports hot mounts", runtimeClass)
			assert.False(t, off.UseHotMounts, "no bus without rc-node on %q", runtimeClass)

			in.HotMounts = true
			on, err := PlanRuntimeDefinition(in)
			require.NoError(t, err)
			assert.True(t, on.UseHotMounts, "the bus with rc-node on %q", runtimeClass)
			assert.Equal(t, off.RuntimeFingerprint(), on.RuntimeFingerprint(), "the switch does not change the Resolved Runtime of %q", runtimeClass)
		}
	})
}

func TestPlanHomeVolume(t *testing.T) {
	t.Parallel()

	volume := runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock)
	def := &runtimedef.Definition{
		Capabilities: &runtimedef.Capabilities{
			Storage: &runtimedef.StorageCapability{Volume: volume},
		},
	}
	plan, err := planHomeVolume(homeVolumeInput{}, "block-only", def)
	require.NoError(t, err)
	assert.Equal(t, corev1.PersistentVolumeFilesystem, plan.Requested.ToValue())
	assert.Equal(t, corev1.PersistentVolumeBlock, plan.Effective)

	_, err = planHomeVolume(homeVolumeInput{
		RestoreFrom: cfval.Inherited(corev1.PersistentVolumeFilesystem),
	}, blockOnlyClass, def)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, requireBlocked(t, err).Reason)

	_, err = planHomeVolume(homeVolumeInput{
		Requested:   cfval.Explicit(corev1.PersistentVolumeFilesystem),
		RestoreFrom: cfval.Inherited(corev1.PersistentVolumeBlock),
	}, blockOnlyClass, def)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, requireBlocked(t, err).Reason)

	volume.Modes = nil
	_, err = planHomeVolume(homeVolumeInput{}, "no-volumes", def)
	rejection := requireBlocked(t, err)
	assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rejection.Reason)
}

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
	Resolution       runtimeGoldenResolution           `json:"resolution"`
	RuntimeClassName string                            `json:"runtimeClassName,omitempty"`
	Definition       runtimedef.Definition             `json:"definition"`
	Placement        runtimeGoldenPlacement            `json:"placement"`
	HostUsers        *bool                             `json:"hostUsers,omitempty"`
	UseLXCFS         bool                              `json:"useLxcfs"`
	LXCFSDir         string                            `json:"lxcfsDir,omitempty"`
	HomeVolume       runtimeGoldenHomeVolume           `json:"homeVolume"`
	UseBlockDocker   bool                              `json:"useBlockDocker"`
	DockerMode       runtimedef.DockerMode             `json:"dockerMode,omitempty"`
	Docker           *podspec.WorkspaceDockerPodConfig `json:"docker,omitempty"`
	ResourcePlan     runtimeGoldenResourcePlan         `json:"resourcePlan"`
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

			assertManifestMatchesFeatures(t, plan.Resolution.Runtime, pod)
		})
	}

	assert.NotZero(t, cases, "testdata/runtime must contain golden cases")
}

// assertManifestMatchesFeatures checks section 7 of the Pod Modules design on
// a rendered Pod: the Pod Manifest of the runtime container has exactly one
// entry per Feature of status.runtime.features, in the Feature's mode, and
// records the Resolved Runtime fingerprint; a docker Feature renders a Docker
// sidecar with the same manifest; and the GPU entry asks for a CDI spec only
// when the GPU reaches the sidecar through a DRA claim.
func assertManifestMatchesFeatures(t *testing.T, runtime *runtimedef.ResolvedRuntime, pod *corev1.Pod) {
	t.Helper()

	var (
		features    []runtimedef.EnabledFeature
		fingerprint string
	)

	if runtime != nil {
		features, fingerprint = runtime.Features, runtime.Fingerprint
	}

	manifest, err := podspec.DecodeManifest(pod, podmanifest.RuntimeContainerName)
	require.NoError(t, err)
	assert.Equal(t, features, manifest.EnabledFeatures(), "manifest entries and status.runtime.features must match one to one")
	assert.Equal(t, fingerprint, manifest.Fingerprint)

	sidecar, hasSidecar := lo.Find(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == podspec.DockerContainerName })
	require.Equal(t, manifest.Docker != nil, hasSidecar, "a docker Feature and a Docker sidecar must come together")

	if !hasSidecar {
		return
	}

	sidecarManifest, err := podspec.DecodeManifest(pod, podspec.DockerContainerName)
	require.NoError(t, err)
	assert.Equal(t, manifest, sidecarManifest, "every rc-kube container gets the same Pod Manifest")

	if manifest.GPU != nil {
		assert.Equal(t, len(sidecar.Resources.Claims) > 0, manifest.GPU.DockerCDI,
			"the GPU entry asks for a CDI spec exactly when a claim reaches the sidecar")
	}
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

	cfg := ReconcileHomeConfig(target, archiveobj.Config{})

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
	resolved.ServiceAccount, resolved.AutomountSAToken = PlanServiceAccount(ws, resolved.Runtime, cfg.AutomountServiceAccountToken())

	if cfg.DockerEnabled().ToValue() {
		defaultSize := cfg.Docker.DefaultStorage.DeepCopy()
		resolved.Docker = NewDockerPodConfig(cfg.Docker)
		resolved.Docker.EphemeralStorage = &defaultSize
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
		UseBlockDocker: rtPlan.UseBlockDocker,
		DockerMode:     rtPlan.DockerMode,
		Docker:         resolved.Docker,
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

			decision, ok, err := ReconcileHomeConfig(target, archiveobj.Config{}).DecideRuntimeDefinition(ws, defs)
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
