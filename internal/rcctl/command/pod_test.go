package command

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const testResourceClaimFlag = "--resource-claim"

func parseRuntimePodFlags(t *testing.T, arguments ...string) *RuntimePodOptions {
	t.Helper()

	flags := pflag.NewFlagSet("runtime-pod", pflag.ContinueOnError)
	options := new(RuntimePodOptions)
	options.AddFlags(flags)
	require.NoError(t, flags.Parse(arguments))

	return options
}

func TestRuntimePodOptions(t *testing.T) {
	t.Parallel()

	t.Run("builds metadata, priority, runtimeClass, and resourceClaims", func(t *testing.T) {
		t.Parallel()

		assertions := assert.New(t)
		options := parseRuntimePodFlags(t,
			"--pod-label=example.com/tenant=team-a",
			"--pod-label=billing=enabled",
			"--pod-annotation", "karpenter.sh/do-not-disrupt=true",
			"--pod-annotation", "example.com/note=a,b=c",
			"--priority-class", "workspace-high",
			"--runtime-class", "sysbox-runc",
			testResourceClaimFlag, "gpu=e2e-vgpu-4g",
			testResourceClaimFlag, "name=extra-gpu,template=vgpu-8g",
			testResourceClaimFlag, "name=shared-nic,claim=existing-nic-claim",
		)

		resolved, err := options.Resolve()

		require.NoError(t, err)
		assertions.Equal("workspace-high", resolved.PriorityClassName)
		assertions.Equal(ptr.To("sysbox-runc"), resolved.RuntimeClassName)
		assertions.Equal(&workspacesv1alpha1.WorkspacePodMetadata{
			Labels: map[string]string{
				"example.com/tenant": "team-a",
				"billing":            "enabled",
			},
			Annotations: map[string]string{
				"karpenter.sh/do-not-disrupt": "true",
				"example.com/note":            "a,b=c",
			},
		}, resolved.PodMetadata, "repeat each flag and keep commas inside annotation values")
		assertions.Equal([]corev1.PodResourceClaim{
			{
				Name:                      "gpu",
				ResourceClaimTemplateName: ptr.To("e2e-vgpu-4g"),
			},
			{
				Name:                      "extra-gpu",
				ResourceClaimTemplateName: ptr.To("vgpu-8g"),
			},
			{
				Name:              "shared-nic",
				ResourceClaimName: ptr.To("existing-nic-claim"),
			},
		}, resolved.ResourceClaims)
	})

	t.Run("omits empty metadata, runtimeClass, and resourceClaims", func(t *testing.T) {
		t.Parallel()

		resolved, err := parseRuntimePodFlags(t).Resolve()

		require.NoError(t, err)
		assert.Nil(t, resolved.PodMetadata, "omit podMetadata without flags")
		assert.Empty(t, resolved.PriorityClassName)
		assert.Nil(t, resolved.RuntimeClassName)
		assert.Nil(t, resolved.ResourceClaims)
	})

	t.Run("identifies the flag on a claim parse error", func(t *testing.T) {
		t.Parallel()

		_, err := parseRuntimePodFlags(t, testResourceClaimFlag, "gpu=t1", testResourceClaimFlag, "name=gpu,claim=c1").Resolve()
		require.ErrorContains(t, err, testResourceClaimFlag)
		require.ErrorContains(t, err, "gpu")
	})

	t.Run("rejects invalid values", func(t *testing.T) {
		t.Parallel()

		for name, arguments := range map[string][]string{
			"missing value separator": {"--pod-label=tenant"},
			"reserved label":          {"--pod-label=workspaces.rc.ayaka.io/workspace=other"},
			"reserved annotation":     {"--pod-annotation", "rc.ayaka.io/repository=other"},
			"duplicate key":           {"--pod-label=tenant=a", "--pod-label=tenant=b"},
			"invalid label value":     {"--pod-label=tenant=team a"},
			"invalid annotation key":  {"--pod-annotation", "not a key=value"},
			"invalid priority class":  {"--priority-class", "Workspace_High"},
			"invalid runtime class":   {"--runtime-class", "Sysbox_Runc"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := parseRuntimePodFlags(t, arguments...).Resolve()
				require.Error(t, err)
			})
		}
	})
}
