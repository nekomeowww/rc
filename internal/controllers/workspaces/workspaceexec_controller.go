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
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	workspaceadmission "github.com/nekomeowww/rc/internal/workspaceadmission"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	processTargetRequeueDelay = 2 * time.Second
	executionFinalizer        = "workspaces.rc.ayaka.io/workspace-exec"
)

// WorkspaceExecReconciler reconciles an at-most-once command with rc-kube.
type WorkspaceExecReconciler struct {
	client.Client

	// APIReader is required. It bypasses the informer cache; SetupWithManager
	// sets it from the manager.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	Runtime   processruntime.Runtime
	// RCKubeImage provides the rc-kube and tini that Linux WorkspaceEnvironment
	// editor Pods run. Empty selects the official image of the controller
	// version.
	RCKubeImage string
	Config      *managerconfig.Store
	// Clock supplies the current time for result-window expiry; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceExec]
}

// workspaceExecWorkers bounds concurrent reconciles. Each running execution
// is inspected through a Pod exec every processTargetRequeueDelay, so one
// worker serialized every start behind every inspection. A key still runs on
// one worker at a time, and admission uses compare-and-swap on the Workspace.
const workspaceExecWorkers = 8

// executionResultWindow keeps a terminal record long enough for its caller to
// read the result. Afterwards the process exists only in its supervisor's
// history.
const executionResultWindow = 10 * time.Minute

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs/finalizers,verbs=update
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces;workspaceenvironments,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials;credentials,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;secrets;configmaps;serviceaccounts;persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec,verbs=create
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch

func (r *WorkspaceExecReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceExecReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceExec{}, executionPodIndex, executionPodNames)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceExec{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.executionsForRuntimePod)).
		WithOptions(controller.Options{MaxConcurrentReconciles: workspaceExecWorkers}).
		Named("workspaces-workspaceexec").
		Complete(r)
}

func (r *WorkspaceExecReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
}

func (r *WorkspaceExecReconciler) getRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceExec] {
	r.runnerOnce.Do(func() {
		r.runner = reconcilex.NewRunner(
			"workspaces-workspaceexec",
			r.kube(),
			func() *workspacesv1alpha1.WorkspaceExec {
				return new(workspacesv1alpha1.WorkspaceExec)
			},
			reconcilex.WithFinalizer(executionFinalizer, r.finalize),
			reconcilex.WithRunnerOptimisticLock[*workspacesv1alpha1.WorkspaceExec](),
			reconcilex.WithClock[*workspacesv1alpha1.WorkspaceExec](reconcilerClock{
				get: func() clock.PassiveClock {
					return r.Clock
				},
			}),
			reconcilex.WithReconciler(r.reconcileExecution),
		)
	})

	return r.runner
}

//nolint:gocyclo,nestif // Keep execution identity, start and termination effects in a single entry.
func (r *WorkspaceExecReconciler) reconcileExecution(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceExec]) error {
	process := ctx.Object()

	if process.Status.Phase.Terminal() {
		err := r.releaseProcessEnvironment(ctx, ctx.Kube(), process)
		if err != nil {
			return err
		}

		// Start a full result window on first observation of a legacy
		// terminal record. Creation time does not establish completion.
		if process.Status.CompletedAt == nil {
			stamp := metav1.NewTime(ctx.Now())
			process.Status.CompletedAt = &stamp
			err := ctx.Checkpoint()
			if err != nil {
				return err
			}

			process = ctx.Object()
		}

		// The finalizer preserves the target idle clock. The supervisor
		// retains its own process record and transcript independently.
		err = reconcilex.AwaitUntil(process.Status.CompletedAt.Add(executionResultWindow), ctx.Now())
		if err != nil {
			return err
		}

		_, err = ctx.Kube().DeleteIfExists(ctx, process, client.Preconditions{UID: &process.UID})
		if err != nil {
			return fmt.Errorf("delete expired WorkspaceExec: %w", err)
		}

		logf.FromContext(ctx).Info("Deleted finished WorkspaceExec", "name", process.Name)

		return nil
	}
	// A claimed execution belongs to one runtime incarnation even when its
	// phase fell back to Pending. Resolve loss before target readiness or RPCs.
	// The Pod read here also serves the Stop and Inspect paths below.
	var runtimePod *corev1.Pod

	if process.Status.RuntimePodUID != "" {
		pod, reason, message, err := r.originalRuntimePod(ctx, ctx.Kube(), process)
		if err != nil {
			return err
		}

		if reason != "" {
			workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, reason, message, 0)
			return nil
		}

		runtimePod = pod
	}

	if r.Runtime == nil {
		return errors.New("WorkspaceExec runtime client is not configured")
	}

	desiredState := process.Spec.DesiredState
	if desiredState == "" {
		desiredState = workspacesv1alpha1.WorkspaceExecDesiredStateRunning
	}

	stopping := desiredState == workspacesv1alpha1.WorkspaceExecDesiredStateStopped
	running := process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning

	if stopping && process.Status.RuntimePodUID == "" && (process.Status.Phase == "" || process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhasePending) {
		workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseStopped, nil, "StoppedBeforeStart", "Process was stopped before it started", 0)
		return nil
	}

	if running && !stopping {
		err := r.releaseProcessEnvironment(ctx, ctx.Kube(), process)
		if err != nil {
			return err
		}
	}

	var (
		target *workspaceobj.ResolvedProcessTarget
		state  processruntime.State
		err    error
	)

	if stopping || running {
		var lost bool

		target, lost, err = workspaceobj.RuntimeProcessTarget(process, runtimePod)
		if err != nil {
			return err
		}

		if lost {
			workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "RuntimeReplaced", "The original runtime Pod no longer exists", 0)
			return nil
		}

		if stopping {
			state, err = r.Runtime.Stop(ctx, target.Runtime, process.Name)
		} else {
			state, err = r.Runtime.Inspect(ctx, target.Runtime, process.Name)
		}
		if err != nil {
			if errors.Is(err, processruntime.ErrNotFound) {
				workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessMissing", "rc-kube no longer owns the original process", 0)
				return nil
			}

			if !stopping {
				return fmt.Errorf("inspect process through rc-kube: %w", err)
			}

			return fmt.Errorf("stop process through rc-kube: %w", err)
		}
	} else {
		key := client.ObjectKey{Namespace: process.Namespace, Name: process.Spec.TargetRef.Name}
		switch process.Spec.TargetRef.Kind {
		case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
			workspace := new(workspacesv1alpha1.Workspace)

			err := r.Get(ctx, key, workspace)
			if err != nil {
				if apierrors.IsNotFound(err) {
					workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, "TargetNotFound", "Target Workspace does not exist")
					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}

				return fmt.Errorf("get target Workspace: %w", err)
			}

			if !meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) || workspace.Status.RuntimePodName == "" {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target Workspace is not ready")
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			pod := new(corev1.Pod)

			podKey := types.NamespacedName{Name: workspace.Status.RuntimePodName, Namespace: workspace.Namespace}

			err = r.Get(ctx, podKey, pod)
			if err != nil {
				if apierrors.IsNotFound(err) {
					workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target Workspace runtime Pod does not exist")
					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}

				return fmt.Errorf("get target Workspace runtime Pod: %w", err)
			}

			if conditions.IsPodTerminal(pod) || !pod.DeletionTimestamp.IsZero() {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target Workspace runtime Pod has stopped")
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			workingDirectory := process.Spec.WorkingDirectory
			if workingDirectory == "" {
				workingDirectory = workspace.Spec.DefaultWorkingDirectory
			}

			environment, err := r.resolveWorkspaceEnvironmentVariables(ctx, workspace, process)
			if err != nil {
				return err
			}

			agentProfile, credentialFiles, err := r.resolveProcessCredentials(ctx, workspace, process)
			if err != nil {
				return err
			}

			platform, err := rcplatform.FromPod(pod)
			if err != nil {
				return fmt.Errorf("resolve Workspace runtime platform: %w", err)
			}

			target = &workspaceobj.ResolvedProcessTarget{
				Workspace:        workspace,
				Platform:         platform,
				Runtime:          platform.ProcessTarget(process.Namespace, pod.Name, workspaceobj.RuntimeContainerName),
				PodUID:           string(pod.UID),
				WorkingDir:       workingDirectory,
				DefaultDirectory: rcplatform.WorkspaceDirectory,
				Environment:      environment,
				AgentProfile:     agentProfile,
				Credentials:      credentialFiles,
			}
		case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
			environment := new(workspacesv1alpha1.WorkspaceEnvironment)

			err := r.Get(ctx, key, environment)
			if err != nil {
				if apierrors.IsNotFound(err) {
					workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, "TargetNotFound", "Target WorkspaceEnvironment does not exist")
					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}

				return fmt.Errorf("get target WorkspaceEnvironment: %w", err)
			}

			if !conditions.ReadyAtGeneration(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady, environment.Generation, environment.Status.ObservedGeneration) || environment.Status.CurrentVolumeClaimName == "" {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target WorkspaceEnvironment current revision is not ready")
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			_, platformErr := rcplatform.Resolve(rcplatform.Target{
				OS: environment.Spec.OS,
				Placement: rcplatform.Placement{
					NodeSelector: environment.Spec.NodeSelector,
					Tolerations:  environment.Spec.Tolerations,
				},
			})
			if platformErr != nil {
				reason, message := workspaceobj.RuntimePlatformCondition(platformErr)
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reason, message)

				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			draftName, draft, err := volumeclaim.Resolve(ctx, r.Client, environment, volumeclaim.EnvironmentDraft, environment.Status.CurrentRevision+1, environment.Status.DraftVolumeClaimName)
			if volumeclaim.IsConflict(err) {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, "VolumeClaimConflict", err.Error())
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			if err != nil {
				return fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
			}

			cfg := environmentConfig(r.Config, managerconfig.RuntimeConfig{RCKubeImage: r.RCKubeImage}, environment)
			if draft == nil {
				source := environment.Status.CurrentVolumeClaimName
				claim, sourceErr := workspacemodel.GetCloneSource(ctx, ctx.Kube().LiveReader(), environment, source)
				if rej, ok := workspaceobj.AsPlanRejection(sourceErr); ok {
					if rej.Retryable {
						workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, rej.Message)
						return reconcilex.RequeueAfter(processTargetRequeueDelay)
					}

					workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, rej.Reason, rej.Message)

					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}
				if sourceErr != nil {
					return sourceErr
				}

				mode := ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem)
				draft = workspaceobj.NewEnvironmentClaim(environment, draftName, source, mode, cfg.StorageClass().ToValue())

				err := controllerutil.SetControllerReference(environment, draft, r.Scheme)
				if err != nil {
					return fmt.Errorf("set WorkspaceEnvironment owner on draft PersistentVolumeClaim: %w", err)
				}

				err = r.Create(ctx, draft)
				if err != nil {
					return fmt.Errorf("create WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
				}

				err = r.setEnvironmentDraftStatus(ctx, key, draft.Name, "", metav1.ConditionFalse, "Provisioning", "Environment draft volume is provisioning")
				if err != nil {
					return err
				}

				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target WorkspaceEnvironment draft is provisioning")

				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			if !workspaceobj.EnvironmentClaimMatches(draft, environment.Spec.Storage, environment.Status.CurrentVolumeClaimName) {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, "DraftVolumeMismatch", "Environment draft volume does not clone current")
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			if draft.Status.Phase != corev1.ClaimBound {
				failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, draft)
				if failureErr != nil {
					return failureErr
				} else if failureReason != "" {
					workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, failureReason, failureMessage)
					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}

				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target WorkspaceEnvironment draft is provisioning")

				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			access := workspacemodel.WorkspaceAccessStore{Client: r.Client}
			err = access.ApplyServiceAccount(ctx, environment.Namespace)
			if err != nil {
				return err
			}

			err = access.ApplyRole(ctx, environment.Namespace)
			if err != nil {
				return err
			}

			err = access.ApplyRoleBinding(ctx, environment.Namespace)
			if apierrors.IsInvalid(err) {
				// RoleBinding.roleRef is immutable. Recreate a binding that points elsewhere.
				err = access.DeleteRoleBinding(ctx, environment.Namespace)
				if err != nil {
					return err
				}

				err = access.CreateRoleBinding(ctx, environment.Namespace)
			}
			if err != nil {
				return err
			}

			editorName := environment.Name + "-editor"
			editor := new(corev1.Pod)
			editorKey := types.NamespacedName{Name: editorName, Namespace: environment.Namespace}

			err = r.Get(ctx, editorKey, editor)
			if apierrors.IsNotFound(err) {
				editor, err = workspaceobj.NewEditorPod(environment, draft.Name, cfg.EditorImage().ToValue(), cfg.RCKubeImage().ToValue())
				if err != nil {
					return fmt.Errorf("build WorkspaceEnvironment editor Pod: %w", err)
				}

				err := controllerutil.SetControllerReference(environment, editor, r.Scheme)
				if err != nil {
					return fmt.Errorf("set WorkspaceEnvironment owner on editor Pod: %w", err)
				}

				err = r.Create(ctx, editor)
				if err != nil {
					return fmt.Errorf("create WorkspaceEnvironment editor Pod: %w", err)
				}

				err = r.setEnvironmentDraftStatus(ctx, key, draft.Name, editor.Name, metav1.ConditionFalse, "Starting", "Environment editor Pod is starting")
				if err != nil {
					return err
				}

				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target WorkspaceEnvironment editor is starting")

				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			if err != nil {
				return fmt.Errorf("get WorkspaceEnvironment editor Pod: %w", err)
			}

			if !conditions.IsPodReady(editor) {
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reasonTargetNotReady, "Target WorkspaceEnvironment editor is starting")
				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			err = r.setEnvironmentDraftStatus(ctx, key, draft.Name, editor.Name, metav1.ConditionTrue, "DraftReady", "Environment draft editor is ready")
			if err != nil {
				return err
			}

			// An editor Pod created before rc-kube was injected runs the rc-kube of
			// its image, so the process target comes from the Pod itself.
			platform, platformErr := rcplatform.FromPod(editor)
			if platformErr != nil {
				reason, message := workspaceobj.RuntimePlatformCondition(platformErr)
				workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reason, message)

				return reconcilex.RequeueAfter(processTargetRequeueDelay)
			}

			environmentVariables, err := r.resolveProcessOnlyEnvironment(ctx, process)
			if err != nil {
				return err
			}

			agentProfile, credentialFiles, err := r.resolveEnvironmentProcessCredentials(ctx, environment, process)
			if err != nil {
				return err
			}

			target = &workspaceobj.ResolvedProcessTarget{
				Platform:         platform,
				Runtime:          platform.ProcessTarget(environment.Namespace, editor.Name, workspaceobj.RuntimeContainerName),
				PodUID:           string(editor.UID),
				WorkingDir:       process.Spec.WorkingDirectory,
				DefaultDirectory: rcplatform.HomeDirectory,
				Environment:      environmentVariables,
				AgentProfile:     agentProfile,
				Credentials:      credentialFiles,
			}
		default:
			workspaceobj.SetProcessCondition(process, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, "InvalidTarget", "process target kind is not supported")
			return reconcilex.RequeueAfter(processTargetRequeueDelay)
		}

		projection, err := r.resolveCredentialProjections(ctx, process.Namespace, process.Spec.CredentialRefs)
		if err != nil {
			return err
		}

		target.Mounts = projection.Mounts
		target.CredentialEnvironment = projection.Environment
		target.SSHConfigFragments = projection.SSHConfigFragments

		if process.Status.RuntimePodUID != "" && process.Status.RuntimePodUID != target.PodUID {
			workspaceobj.SetTerminalProcessStatus(process, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "RuntimeReplaced", "The original runtime Pod no longer exists", 0)
			return nil
		}

		// Persist the runtime incarnation before admission or Start. A lost
		// response can only be retried with this execution UID on this Pod.
		workspaceobj.ClaimProcessRuntime(process, target)

		err = ctx.Checkpoint()
		if err != nil {
			return fmt.Errorf("persist WorkspaceExec runtime claim: %w", err)
		}

		request, err := processStartRequest(ctx, process, target)
		if err != nil {
			return err
		}
		// Status writes are not synchronously reflected in the informer cache.
		err = ctx.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceExec {
			return new(workspacesv1alpha1.WorkspaceExec)
		})
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		current := ctx.Object()
		if !current.DeletionTimestamp.IsZero() || current.Status.Phase.Terminal() {
			return reconcilex.NextLoop()
		}

		if target.Workspace != nil {
			gate := workspaceadmission.Gate{
				Client: r.Client,
				Reader: ctx.Kube().LiveReader(),
			}

			err := gate.Admit(ctx, target.Workspace, current)
			if err != nil {
				if errors.Is(err, workspaceadmission.ErrClosed) || errors.Is(err, workspaceadmission.ErrOwnerChanged) || apierrors.IsNotFound(err) {
					workspaceobj.SetTerminalProcessStatus(current, workspacesv1alpha1.WorkspaceExecPhaseFailed, nil, "WorkspaceAdmissionRejected", err.Error(), 0)
					return nil
				}

				return err
			}
			// Ownership is a cleanup edge, not permission to start. Direct API clients
			// receive the same controller-owned lifetime only after admission succeeds.
			if !metav1.IsControlledBy(current, target.Workspace) {
				err := controllerutil.SetControllerReference(target.Workspace, current, r.Scheme)
				if err != nil {
					return fmt.Errorf("set controller reference: %w", err)
				}

				err = ctx.Checkpoint()
				if err != nil {
					return fmt.Errorf("update: %w", err)
				}

				current = ctx.Object()
			}
		}

		_, reason, message, err := r.originalRuntimePod(ctx, ctx.Kube(), current)
		if err != nil {
			return err
		}

		if reason != "" {
			workspaceobj.SetTerminalProcessStatus(current, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, reason, message, 0)
			return nil
		}

		state, err = r.Runtime.Start(ctx, target.Runtime, request)
		if err != nil {
			if errors.Is(err, processruntime.ErrNotFound) {
				workspaceobj.SetTerminalProcessStatus(current, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessOwnershipLost", "rc-kube retained the process identity but no longer owns the original process", 0)
				return nil
			}

			return fmt.Errorf("start process through rc-kube: %w", err)
		}

		logf.FromContext(ctx).Info("Started process", "name", current.Name, "runtimePod", target.Runtime.Pod)
	}
	// A late RPC response cannot reopen a terminal execution.
	err = ctx.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceExec { return new(workspacesv1alpha1.WorkspaceExec) })
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before status update: %w", err)
	}

	workspaceobj.ApplyRuntimeState(ctx.Object(), target, state)
	if stopping {
		return nil
	}
	if !running {
		err := ctx.Checkpoint()
		if err != nil {
			return err
		}

		err = r.releaseProcessEnvironment(ctx, ctx.Kube(), ctx.Object())
		if err != nil {
			return err
		}
	}

	return reconcilex.RequeueAfter(processTargetRequeueDelay)
}

// releaseProcessEnvironment deletes the environment Secret once rc-kube owns
// the process. Only the start path reads it, and a Running or terminal
// execution is never started again, so caller values need not outlive the
// start. A Secret the execution does not control may belong to a direct API
// client and is left alone.
func (r *WorkspaceExecReconciler) releaseProcessEnvironment(ctx context.Context, kube *reconcilex.Kube, process *workspacesv1alpha1.WorkspaceExec) error {
	if process.Spec.EnvSecretRef == nil {
		return nil
	}

	secret := new(corev1.Secret)

	key := types.NamespacedName{
		Name:      process.Spec.EnvSecretRef.Name,
		Namespace: process.Namespace,
	}

	err := kube.GetCached(ctx, key, secret)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(secret, process) || !secret.DeletionTimestamp.IsZero() {
		return nil
	}

	deleted, err := kube.DeleteIfExists(ctx, secret, client.Preconditions{UID: &secret.UID})
	if err != nil {
		return err
	}

	if deleted {
		logf.FromContext(ctx).Info("Deleted process environment Secret", "name", secret.Name)
	}

	return nil
}

func (r *WorkspaceExecReconciler) finalize(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceExec],
) error {
	process := scope.Object()

	owner, err := readExecutionTarget(ctx, scope.Kube().LiveReader(), process)
	if err != nil {
		return err
	}

	if owner != nil && owner.GetDeletionTimestamp().IsZero() && !process.Status.Phase.Terminal() && process.Status.RuntimePodName != "" && process.Status.RuntimePodUID != "" { //nolint:nestif // legacy multi-step branch
		if r.Runtime == nil {
			return errors.New("WorkspaceExec runtime client is not configured")
		}

		target, lost, err := r.originalProcessTarget(ctx, scope.Kube(), process)
		if err != nil {
			return err
		}

		nextPhase := workspacesv1alpha1.WorkspaceExecPhaseLost

		var exitCode *int32
		if !lost {
			state, err := r.Runtime.Stop(ctx, target.Runtime, process.Name)
			if err != nil {
				if !errors.Is(err, processruntime.ErrNotFound) {
					return fmt.Errorf("stop deleting process through rc-kube: %w", err)
				}
			} else {
				phase := workspaceobj.RuntimePhase(state.Phase, state.ExitCode)
				if !phase.Terminal() {
					return reconcilex.RequeueAfter(processTargetRequeueDelay)
				}

				nextPhase = phase
				exitCode = state.ExitCode
			}
		}

		now := metav1.Now()
		process.Status.Phase = nextPhase
		process.Status.ExitCode = exitCode
		process.Status.CompletedAt = &now
	}

	// Commit the monotonic target timestamp before dropping the finalizer.
	if process.Status.CompletedAt == nil {
		return nil
	}

	target, err := readExecutionTarget(ctx, scope.Kube().LiveReader(), process)
	if err != nil || target == nil {
		return err
	}

	if !target.GetDeletionTimestamp().IsZero() {
		return nil
	}

	var last **metav1.Time

	switch target := target.(type) {
	case *workspacesv1alpha1.Workspace:
		last = &target.Status.LastExecutionCompletedAt
	case *workspacesv1alpha1.WorkspaceEnvironment:
		last = &target.Status.LastExecutionCompletedAt
	default:
		return nil
	}

	if *last != nil && !process.Status.CompletedAt.After((*last).Time) {
		return nil
	}

	*last = process.Status.CompletedAt.DeepCopy()

	wrapErr := r.Status().Update(ctx, target)
	if wrapErr != nil {
		return fmt.Errorf("update: %w", wrapErr)
	}

	return nil
}

func processStartRequest(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, target *workspaceobj.ResolvedProcessTarget) (processruntime.StartRequest, error) {
	intent := workspaceobj.NewProcessIntent(process, target)

	if target.AgentProfile != nil {
		if _, exists := intent.Environment["RC_AGENT_HOME"]; exists {
			logf.FromContext(ctx).Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "RC_AGENT_HOME")
		}

		if process.Spec.AgentType == workspaceobj.AgentTypeCodex {
			if _, exists := intent.Environment["CODEX_HOME"]; exists {
				logf.FromContext(ctx).Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "CODEX_HOME")
			}
		}
	}

	select {
	case <-ctx.Done():
		return processruntime.StartRequest{}, fmt.Errorf("prepare start request: %w", ctx.Err())
	default:
	}

	return target.Platform.Process(intent), nil
}

// originalRuntimePod reads the claimed runtime Pod directly. It uses
// authoritative Pod identity and terminal state rather than Workspace Ready; a
// Pod exit is not the exit code of its child processes. A non-empty reason
// reports loss: RuntimeReplaced when the original Pod identity is gone, or
// RuntimeTerminated with the returned Pod when it reached a terminal state.
func (r *WorkspaceExecReconciler) originalRuntimePod(ctx context.Context, kube *reconcilex.Kube, process *workspacesv1alpha1.WorkspaceExec) (*corev1.Pod, string, string, error) {
	pod := new(corev1.Pod)
	key := client.ObjectKey{
		Namespace: process.Namespace,
		Name:      process.Status.RuntimePodName,
	}

	err := kube.GetLive(ctx, key, pod)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "RuntimeReplaced", "The original runtime Pod no longer exists", nil
		}

		return nil, "", "", fmt.Errorf("get original process runtime Pod: %w", err)
	}

	if string(pod.UID) != process.Status.RuntimePodUID {
		return nil, "RuntimeReplaced", "The original runtime Pod no longer exists", nil
	}

	if conditions.IsPodTerminal(pod) {
		return pod, "RuntimeTerminated", workspaceobj.RuntimePodDiagnosis(pod), nil
	}

	return pod, "", "", nil
}

func (r *WorkspaceExecReconciler) originalProcessTarget(ctx context.Context, kube *reconcilex.Kube, process *workspacesv1alpha1.WorkspaceExec) (*workspaceobj.ResolvedProcessTarget, bool, error) {
	if process.Status.RuntimePodName == "" || process.Status.RuntimePodUID == "" {
		return nil, true, nil
	}

	pod, reason, _, err := r.originalRuntimePod(ctx, kube, process)
	if err != nil {
		return nil, false, err
	}

	if reason != "" {
		return nil, true, nil
	}

	return workspaceobj.RuntimeProcessTarget(process, pod)
}

func (r *WorkspaceExecReconciler) resolveWorkspaceEnvironmentVariables(ctx context.Context, workspace *workspacesv1alpha1.Workspace, process *workspacesv1alpha1.WorkspaceExec) (map[string]string, error) {
	values := make(map[string]string, len(workspace.Spec.Env)+len(process.Spec.Env)+2)

	for _, variable := range workspace.Spec.Env {
		value, err := r.resolveEnvVar(ctx, workspace.Namespace, variable)
		if err != nil {
			return nil, fmt.Errorf("resolve Workspace environment variable %s: %w", variable.Name, err)
		}

		values[variable.Name] = value
	}

	if process.Spec.EnvSecretRef != nil {
		secret := new(corev1.Secret)

		key := types.NamespacedName{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace}

		err := r.Get(ctx, key, secret)
		if err != nil {
			return nil, fmt.Errorf("get process environment Secret: %w", err)
		}

		for _, variable := range process.Spec.Env {
			secretKey := variable.Key
			if secretKey == "" {
				secretKey = variable.Name
			}

			value, ok := secret.Data[secretKey]
			if !ok {
				return nil, fmt.Errorf("process environment Secret %s has no key %s", secret.Name, secretKey)
			}

			values[variable.Name] = string(value)
		}
	}

	return values, nil
}

func (r *WorkspaceExecReconciler) resolveEnvVar(ctx context.Context, namespace string, variable corev1.EnvVar) (string, error) {
	if variable.ValueFrom == nil {
		return variable.Value, nil
	}

	kube := r.kube()

	if variable.ValueFrom.SecretKeyRef != nil {
		value, _, err := kube.ReadSecretKey(ctx, namespace, variable.ValueFrom.SecretKeyRef)
		if err != nil {
			return "", err
		}

		return string(value), nil
	}

	if variable.ValueFrom.ConfigMapKeyRef != nil {
		value, _, err := kube.ReadConfigMapKey(ctx, namespace, variable.ValueFrom.ConfigMapKeyRef)
		if err != nil {
			return "", err
		}

		return value, nil
	}

	return "", errors.New("fieldRef and resourceFieldRef are not supported for process environment")
}

func (r *WorkspaceExecReconciler) resolveProcessCredentials(ctx context.Context, workspace *workspacesv1alpha1.Workspace, process *workspacesv1alpha1.WorkspaceExec) (*rcplatform.AgentProfile, map[string][]byte, error) {
	credentialFiles := make(map[string][]byte)

	agentCredentialRef := process.Spec.AgentCredentialRef
	if agentCredentialRef == nil && process.Spec.AgentType != "" && len(workspace.Spec.AgentCredentialRefs) > 0 {
		for index := range workspace.Spec.AgentCredentialRefs {
			reference := &workspace.Spec.AgentCredentialRefs[index]
			credential := new(configsv1alpha1.AgentCredential)

			key := types.NamespacedName{Name: reference.Name, Namespace: workspace.Namespace}

			err := r.Get(ctx, key, credential)
			if err != nil {
				return nil, nil, fmt.Errorf("get AgentCredential: %w", err)
			}

			if string(credential.Spec.Agent) == process.Spec.AgentType {
				agentCredentialRef = reference
				break
			}
		}
	}

	var agentProfile *rcplatform.AgentProfile

	if process.Spec.AgentType != "" {
		credentialName := defaultCredentialName
		if agentCredentialRef != nil {
			credentialName = agentCredentialRef.Name
		}

		agentProfile = &rcplatform.AgentProfile{Type: process.Spec.AgentType, Credential: credentialName}
	}

	if agentCredentialRef != nil {
		if !workspaceobj.ContainsReference(workspace.Spec.AgentCredentialRefs, agentCredentialRef.Name) {
			return nil, nil, fmt.Errorf("agent credential %s is not referenced by Workspace %s", agentCredentialRef.Name, workspace.Name)
		}

		agentCredential := new(configsv1alpha1.AgentCredential)

		key := types.NamespacedName{Name: agentCredentialRef.Name, Namespace: workspace.Namespace}

		err := r.Get(ctx, key, agentCredential)
		if err != nil {
			return nil, nil, fmt.Errorf("get AgentCredential: %w", err)
		}

		if process.Spec.AgentType != "" && string(agentCredential.Spec.Agent) != process.Spec.AgentType {
			return nil, nil, fmt.Errorf("agent credential %s has agent type %s, not %s", agentCredential.Name, agentCredential.Spec.Agent, process.Spec.AgentType)
		}

		data, _, err := r.kube().ReadSecretKey(ctx, workspace.Namespace, &corev1.SecretKeySelector{
			Name: agentCredential.Spec.SecretKeyRef.Name,
			Key:  agentCredential.Spec.SecretKeyRef.Key,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("read AgentCredential Secret: %w", err)
		}

		credentialFiles["agent/auth.json"] = append([]byte(nil), data...)
	}

	for _, reference := range process.Spec.CredentialRefs {
		if !workspaceobj.ContainsReference(workspace.Spec.CredentialRefs, reference.Name) {
			return nil, nil, fmt.Errorf("credential %s is not referenced by Workspace %s", reference.Name, workspace.Name)
		}

		files, err := r.resolveGenericCredential(ctx, workspace.Namespace, reference.Name)
		if err != nil {
			return nil, nil, err
		}

		for name, data := range files {
			credentialFiles[path.Join("credentials", reference.Name, name)] = data
		}
	}

	return agentProfile, credentialFiles, nil
}

func (r *WorkspaceExecReconciler) resolveGenericCredential(ctx context.Context, namespace string, name string) (map[string][]byte, error) {
	credential := new(configsv1alpha1.Credential)

	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, credential)
	if err != nil {
		return nil, fmt.Errorf("get Credential %s: %w", name, err)
	}

	kube := r.kube()
	files := make(map[string][]byte)
	read := func(reference configsv1alpha1.SecretKeyReference) ([]byte, error) {
		data, _, err := kube.ReadSecretKey(ctx, namespace, &corev1.SecretKeySelector{
			Name: reference.Name,
			Key:  reference.Key,
		})
		if err != nil {
			return nil, err
		}

		return append([]byte(nil), data...), nil
	}

	switch credential.Spec.Type {
	case configsv1alpha1.CredentialTypeSSHPrivateKey:
		files["id"], err = read(credential.Spec.SSHPrivateKey.PrivateKeyRef)
		if err == nil {
			files["known_hosts"], err = read(credential.Spec.SSHPrivateKey.KnownHostsRef)
		}
	case configsv1alpha1.CredentialTypeHTTPBasicAuth:
		files["username"] = []byte(credential.Spec.HTTPBasicAuth.Username)
		files["password"], err = read(credential.Spec.HTTPBasicAuth.PasswordRef)
	case configsv1alpha1.CredentialTypeHTTPBearerToken:
		files["token"], err = read(credential.Spec.HTTPBearerToken.TokenRef)
	case configsv1alpha1.CredentialTypeHTTPHeaders:
		for _, header := range credential.Spec.HTTPHeaders.Headers {
			files[header.Name], err = read(header.ValueRef)
			if err != nil {
				break
			}
		}
	case configsv1alpha1.CredentialTypeProcess:
		if credential.Spec.Process == nil {
			return nil, fmt.Errorf("process Credential %s has no process configuration", credential.Name)
		}

		for index, file := range credential.Spec.Process.Files {
			files[path.Join("files", strconv.Itoa(index))], err = read(file.DataRef)
			if err != nil {
				break
			}
		}
	default:
		return nil, fmt.Errorf("credential %s has unsupported type %s", credential.Name, credential.Spec.Type)
	}

	if err != nil {
		return nil, fmt.Errorf("read Credential %s secret data: %w", credential.Name, err)
	}

	return files, nil
}

func (r *WorkspaceExecReconciler) resolveCredentialProjections(ctx context.Context, namespace string, references []workspacesv1alpha1.LocalReference) (workspaceobj.ResolvedCredentialProjection, error) {
	projection := workspaceobj.ResolvedCredentialProjection{
		Mounts: make([]processruntime.CredentialMount, 0), Environment: make(map[string]string), SSHConfigFragments: make(map[string]string),
	}
	targets := make(map[string]string)

	for _, reference := range references {
		credential := new(configsv1alpha1.Credential)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: namespace}, credential)
		if err != nil {
			return workspaceobj.ResolvedCredentialProjection{}, fmt.Errorf("get Credential %s projection: %w", reference.Name, err)
		}

		if credential.Spec.Type == configsv1alpha1.CredentialTypeSSHPrivateKey && credential.Spec.SSHPrivateKey != nil && credential.Spec.SSHPrivateKey.Config != "" {
			projection.SSHConfigFragments[reference.Name] = credential.Spec.SSHPrivateKey.Config
		}

		if credential.Spec.Type != configsv1alpha1.CredentialTypeProcess {
			continue
		}

		if credential.Spec.Process == nil {
			return workspaceobj.ResolvedCredentialProjection{}, fmt.Errorf("process Credential %s has no process configuration", reference.Name)
		}

		for index, file := range credential.Spec.Process.Files {
			mountPath := file.MountPath
			if owner, exists := targets[mountPath]; exists {
				return workspaceobj.ResolvedCredentialProjection{}, fmt.Errorf("credentials %s and %s project to the same path %s", owner, reference.Name, mountPath)
			}

			targets[mountPath] = reference.Name
			projection.Mounts = append(projection.Mounts, processruntime.CredentialMount{
				Source: path.Join("credentials", reference.Name, "files", strconv.Itoa(index)), Target: mountPath,
			})
		}

		for _, variable := range credential.Spec.Process.Envs {
			if previous, exists := projection.Environment[variable.Name]; exists && previous != variable.Value {
				return workspaceobj.ResolvedCredentialProjection{}, fmt.Errorf("selected Credentials define conflicting values for environment variable %s", variable.Name)
			}

			projection.Environment[variable.Name] = variable.Value
		}
	}

	return projection, nil
}

func (r *WorkspaceExecReconciler) executionsForRuntimePod(ctx context.Context, object client.Object) []reconcile.Request {
	labels := object.GetLabels()
	if labels[workspaceobj.WorkspaceManagedByLabel] == "" && labels[workspaceobj.EnvironmentManagedByLabel] == "" {
		return nil
	}

	processes := new(workspacesv1alpha1.WorkspaceExecList)

	err := r.List(ctx, processes, client.InNamespace(object.GetNamespace()), client.MatchingFields{executionPodIndex: object.GetName()})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list WorkspaceExecs for runtime Pod", "pod", object.GetName())
		return nil
	}

	requests := make([]reconcile.Request, 0)

	for index := range processes.Items {
		process := &processes.Items[index]
		if process.Status.Phase.Terminal() || process.Status.RuntimePodName != object.GetName() {
			continue
		}

		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
	}

	return requests
}
