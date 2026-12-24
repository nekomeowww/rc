package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

func TestWindowsDeferredBootstrapWaitsForRuntimeReadiness(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, claim := ownershipStorage(t)
	worktree.Status.Conditions = nil
	pod := &corev1.Pod{
		Name: ownershipWorkspaceName, Namespace: ownershipNamespace,
		Labels: map[string]string{metadata.LabelWorkspace: ownershipWorkspaceName},
		Spec: corev1.PodSpec{
			OS:      &corev1.PodOS{Name: corev1.Windows},
			Volumes: []corev1.Volume{{Name: "code", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kubeClient := indexedFake(ownershipScheme(t)).WithStatusSubresource(worktree, claim, pod).WithObjects(worktree, claim, pod).Build()
	reconciler := newReconciler(t, kubeClient, kubeClient)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	_, err := reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, worktree))
	require.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionVolumeReady), "a deferred Worktree is mountable before its checkout")

	// Windows has no init-container termination records: readiness is published
	// only after lifecycle actions complete in the supervisor's writable layer.
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), pod))
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	require.NoError(t, kubeClient.Status().Update(ctx, pod))
	_, err = reconciler.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, worktree))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}
