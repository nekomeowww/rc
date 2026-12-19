package workspaces

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func (r *WorkspaceReconciler) recordRuntimeImage(ctx context.Context, key client.ObjectKey, image string) error {
	current := new(workspacesv1alpha1.Workspace)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch Workspace before an image change: %w", err)
	}

	previous := current.Status.RuntimeImage
	current.Status.RuntimeImage = image

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("record Workspace runtime image: %w", err)
	}

	logf.FromContext(ctx).Info("Changed Workspace runtime image", "previous", previous, "image", image)

	return nil
}
