package repositories

import (
	"context"
	"testing"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
)

func TestWindowsDeferredBootstrapWaitsForRuntimeReadiness(t *testing.T) {
	t.Parallel()

	const workspaceName = ownershipWorkspaceName

	scheme := ownershipScheme(t)
	_, worktree, claim := ownershipStorage(t)
	worktree.Status.Conditions = nil
	pod := &corev1.Pod{Name: workspaceName, Namespace: "test", Labels: map[string]string{"workspaces.rc.ayaka.io/workspace": workspaceName}, Spec: corev1.PodSpec{OS: &corev1.PodOS{Name: corev1.Windows}, Volumes: []corev1.Volume{{Name: "code", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(worktree, pod).WithObjects(worktree, pod, claim).Build()
	reconciler := &WorktreeReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme}
	ctx := context.Background()
	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	require.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
	// Windows has no init-container termination records: readiness is published
	// only after lifecycle actions complete in the supervisor's writable layer.
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), pod))
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	require.NoError(t, kubeClient.Status().Update(ctx, pod))
	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	require.True(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
}
