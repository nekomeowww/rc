package workspacemodel

import (
	"context"
	"slices"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
)

// PodSources holds validated references and commands for one Workspace revision.
// Mounts also supplies the live Worktree identities needed for admission.
type PodSources struct {
	Mounts       PodMounts
	Dependencies workspaceobj.PodDependencies
}

// ResolvePodSources checks the references in dependency order without writing
// resources. A failed lookup never exposes a partial mount or credential set.
func (s *RuntimePodStore) ResolvePodSources(ctx context.Context, ws *workspacesv1alpha1.Workspace, plan *workspaceobj.RuntimePlan) (*PodSources, error) {
	environments, err := plan.EnvironmentMounts(ws)
	if err != nil {
		return nil, err
	}

	err = workspaceobj.PlanMountConstraints(ws.Spec.Mounts, plan.Runtime.OS(), plan.LXCFSDir)
	if err != nil {
		return nil, err
	}

	query := MountQuery{
		Reader:      s.kube.Client(),
		LiveReader:  s.kube.LiveReader(),
		Image:       plan.Image,
		Namespace:   ws.Namespace,
		Runtime:     plan.Runtime,
		RunnerImage: plan.ManagerConfig.HotMountImage,
	}
	mounts, err := query.ResolvePodMounts(ctx, &ws.Spec)
	if err != nil {
		return nil, err
	}

	credentials, err := ResolvePodCredentials(ctx, s.kube.Client(), ws, plan.Runtime)
	if err != nil {
		return nil, err
	}

	initializers, beforeStop, err := workspaceobj.PlanLifecycle(ws.Spec.Lifecycle, plan.Image)
	if err != nil {
		return nil, err
	}

	var needyImage string
	if ws.Spec.Needy != nil && ws.Spec.Needy.Executor != nil {
		needyImage = plan.ManagerConfig.Effective.Needy.Image
		if needyImage == "" {
			return nil, workspaceobj.PermanentRejection("NeedyNotConfigured", "The manager has no needy image (--needy-image)")
		}
	}

	services, env, reason, message := workspaceobj.CompileWorkspaceServices(ws)
	if reason != "" {
		return nil, workspaceobj.PermanentRejection(reason, message)
	}

	err = CheckServiceReferences(ctx, s.kube.Client(), ws.Namespace, env)
	if err != nil {
		return nil, err
	}

	// Replay environments and initialize mounts before running user commands.
	account, automount := workspaceobj.PlanServiceAccount(ws, plan.Runtime.OS())

	return &PodSources{
		Mounts: mounts,
		Dependencies: workspaceobj.PodDependencies{
			ActivationFile:        environments.ActivationFile,
			Volumes:               slices.Concat(environments.Volumes, mounts.Volumes, credentials.Volumes),
			VolumeMounts:          slices.Concat(environments.VolumeMounts, mounts.VolumeMounts, credentials.Mounts),
			Initializers:          slices.Concat(environments.Initializers, mounts.Initializers, initializers),
			StaticWorktreeMounts:  mounts.StaticWorktreeMounts,
			WriteClaims:           mounts.WriteClaims,
			CredentialMounts:      credentials.Mounts,
			CredentialEnvironment: credentials.Environment,
			BeforeStop:            beforeStop,
			Services:              services,
			ServiceEnvironment:    env,
			NeedyImage:            needyImage,
			ServiceAccount:        account,
			AutomountSAToken:      automount,
		},
	}, nil
}
