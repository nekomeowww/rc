package workspaces

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// moveToDesiredImage moves a blank Workspace that has no runtime Pod to its
// desired image, as ADR 0011 decides. It records status.runtimeImage before
// the controller creates the Pod, so a failed status write cannot leave a Pod
// on an image that the topology hash does not expect. A running Pod keeps its
// image until it stops.
func (r *WorkspaceReconciler) moveToDesiredImage(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	// An empty status.runtimeImage is recorded by the first status write.
	if !resolved.ImageChangePending() || workspace.Status.RuntimeImage == "" {
		return nil
	}
	if workspace.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(reconcilex.NewSession(ctx, r.kube()), workspace)
	if err != nil {
		return fmt.Errorf("get Workspace runtime Pod before an image change: %w", err)
	}
	if pod != nil {
		return nil
	}

	current := new(workspacesv1alpha1.Workspace)

	err = r.Get(ctx, client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return fmt.Errorf("re-fetch Workspace before an image change: %w", err)
	}

	previous := current.Status.RuntimeImage
	current.Status.RuntimeImage = resolved.DesiredImage

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("record Workspace runtime image: %w", err)
	}

	logf.FromContext(ctx).Info("Changed Workspace runtime image", "previous", previous, "image", resolved.DesiredImage)

	resolved.Image = resolved.DesiredImage

	return nil
}
