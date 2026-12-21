package workspaces

import (
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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

		planA, err := PlanGPU(wsA, cfg)
		require.NoError(t, err)
		require.NotNil(t, planA.DesiredTemplate)
		assert.Empty(t, planA.Resources.Limits, "DRA mode must not emit extended GPU resources")
		require.Len(t, planA.PodClaims, 3)
		require.Len(t, planA.ContainerClaims, 3)

		planB, err := PlanGPU(wsB, cfg)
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
		planZero, err := PlanGPU(wsZero, cfg)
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
		planNil, err := PlanGPU(wsNil, cfg)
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

		_, err := PlanGPU(ws, managerconfig.GPUConfig{Mode: managerconfig.GPUModeDRA})
		rej, ok := stderrors.AsType[*reconcilex.ConditionError](err)
		require.True(t, ok)
		assert.Equal(t, ReasonDRAPlanInvalid, rej.Reason)
	})
}
