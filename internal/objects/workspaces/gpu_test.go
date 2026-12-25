package workspaces

import (
	stderrors "errors"
	"testing"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestWorkspaceResourcesRoundsGPUMemoryUpToMebibytes(t *testing.T) {
	t.Parallel()

	spec := workspacesv1alpha1.WorkspaceSpec{GPU: &workspacesv1alpha1.WorkspaceGPU{Memory: new(resource.MustParse("2G"))}}

	defaults := DefaultGPUResourceNames()
	resources := ResolveResources(spec, defaults)

	// 2G is 2,000,000,000 bytes, 1907.35 MiB.
	assert.Equal(t, "1908", new(resources.Limits[defaults.Memory]).String())
	assert.NotContains(t, resources.Limits, defaults.Count, "request only the GPU fields that are set")
}

const (
	testDRADeviceClass = "gpu.example.com"
	testDRANamespace   = "dra-ns"
)

func TestPlanWorkspaceGPU(t *testing.T) {
	t.Parallel()

	t.Run("synthesizes DRA template, merges user claims, and produces order-independent hash", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		wsA := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra",
			UID:       types.UID("uid-a"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &mem,
					Cores:  ptr.To(int32(25)),
				},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: "nic-a", ResourceClaimName: ptr.To("claim-a")},
					{Name: "nic-b", ResourceClaimName: ptr.To("claim-b")},
				},
			},
		}

		wsB := wsA.DeepCopy()
		wsB.Spec.ResourceClaims = []corev1.PodResourceClaim{
			{Name: "nic-b", ResourceClaimName: ptr.To("claim-b")},
			{Name: "nic-a", ResourceClaimName: ptr.To("claim-a")},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		planA, err := PlanGPU(wsA, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)
		require.NotNil(t, planA.DesiredTemplate)
		assert.Empty(t, planA.Resources.Limits, "DRA mode must not emit extended GPU resources")
		require.Len(t, planA.PodClaims, 3)
		require.Len(t, planA.ContainerClaims, 3)

		planB, err := PlanGPU(wsB, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)
		assert.Equal(t, planA.ClaimsHash, planB.ClaimsHash, "claims hash must be order-independent")
	})

	t.Run("emits cores 0 in DRA mode for best-effort SM sharing and omits cores when nil", func(t *testing.T) {
		t.Parallel()

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		wsZero := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra-zero-cores",
			UID:       types.UID("uid-zero-cores"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
					Cores: ptr.To(int32(0)),
				},
			},
		}
		planZero, err := PlanGPU(wsZero, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)
		require.NotNil(t, planZero.DesiredTemplate)
		reqZero := planZero.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, reqZero.Capacity)
		coresQty, exists := reqZero.Capacity.Requests["cores"]
		require.True(t, exists, "cores=0 must emit cores capacity entry in DRA mode")
		assert.Equal(t, "0", coresQty.String())

		wsNil := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra-nil-cores",
			UID:       types.UID("uid-nil-cores"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
				},
			},
		}
		planNil, err := PlanGPU(wsNil, runtimedef.GPUModeHostDevice, cfg)
		require.NoError(t, err)
		require.NotNil(t, planNil.DesiredTemplate)
		reqNil := planNil.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly
		assert.Nil(t, reqNil.Capacity, "nil cores must omit capacity when memory is also unset")
	})

	t.Run("rejects missing deviceClassName when gpu.mode is DRA", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-no-class", UID: types.UID("uid-nc"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		_, err := PlanGPU(ws, runtimedef.GPUModeHostDevice, managerconfig.GPUConfig{Mode: managerconfig.GPUModeDRA})
		rej, ok := stderrors.AsType[*conditions.BlockedError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonDRAPlanInvalid, rej.Reason)
	})
}

// ROOT CAUSE:
//
// PlanGPU chose DRA claims or extended resources from manager config
// gpu.mode alone and never read the GPU mode the resolver decided
// (status.runtime.features). The GPU request accepts HostDevice or NVProxy
// for a host-device DRA driver, VFIO for a VFIO DRA driver, and any mode for
// device-plugin GPUs, and the resolver takes the mode the runtime provides.
// A plan whose decided mode the configured GPU path cannot serve, for
// example VFIO under a host-device DRA driver, still rendered that driver's
// claim, so the Pod ran another GPU mode than the one in status.
//
// PlanGPU now takes the decided mode. Each mode keeps today's rendering
// (decision R8), and a mode the configured GPU path cannot serve is a
// blocking condition instead of a claim for another mode.
// Reference: docs/ai/references/workspaces/2026-12-25-pod-modules-design.md
// (section 1, slice M1, and decision R8).
func TestPlanGPUDecidedMode(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{
		Namespace: testDRANamespace,
		Name:      "ws-gpu-mode",
		UID:       types.UID("uid-gpu-mode"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
		},
	}
	hostDeviceDRA := managerconfig.GPUConfig{
		Mode: managerconfig.GPUModeDRA,
		DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
	}
	vfioDRA := managerconfig.GPUConfig{
		Mode: managerconfig.GPUModeDRA,
		DRA: &managerconfig.GPUDRAConfig{
			DeviceClassName: testDRADeviceClass,
			DriverType:      managerconfig.DRADriverTypeVFIO,
		},
	}

	t.Run("rejects a VFIO plan that the host-device DRA driver cannot serve", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanGPU(workspace, runtimedef.GPUModeVFIO, hostDeviceDRA)

		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "expected a blocking condition, got %v", err)
		assert.Equal(t, ReasonGPUModeUnserved, rej.Reason)
		assert.Nil(t, plan.DesiredTemplate, "no claim is rendered for another GPU mode")
	})

	t.Run("rejects a HostDevice plan that the VFIO DRA driver cannot serve", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanGPU(workspace, runtimedef.GPUModeHostDevice, vfioDRA)

		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "expected a blocking condition, got %v", err)
		assert.Equal(t, ReasonGPUModeUnserved, rej.Reason)
		assert.Nil(t, plan.DesiredTemplate)
	})

	t.Run("rejects a disabled GPU mode", func(t *testing.T) {
		t.Parallel()

		_, err := PlanGPU(workspace, runtimedef.GPUModeDisabled, managerconfig.GPUConfig{})

		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "expected a blocking condition, got %v", err)
		assert.Equal(t, ReasonGPUModeUnserved, rej.Reason)
	})

	t.Run("renders the VFIO DRA claim for a VFIO plan", func(t *testing.T) {
		t.Parallel()

		plan, err := PlanGPU(workspace, runtimedef.GPUModeVFIO, vfioDRA)
		require.NoError(t, err)
		require.NotNil(t, plan.DesiredTemplate)
		assert.Equal(t, testDRADeviceClass, plan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)
	})
}
