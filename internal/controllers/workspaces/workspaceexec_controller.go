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
	"maps"
	"path"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	workspaceadmission "github.com/nekomeowww/rc/internal/workspaceadmission"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	processTargetRequeueDelay = 2 * time.Second
	executionFinalizer        = "workspaces.rc.ayaka.io/workspace-exec"
)

type resolvedProcessTarget struct {
	workspace             *workspacesv1alpha1.Workspace
	platform              rcplatform.Runtime
	runtime               processruntime.Target
	podUID                string
	workingDir            string
	defaultDirectory      rcplatform.DefaultDirectory
	environment           map[string]string
	agentProfile          *rcplatform.AgentProfile
	credentials           map[string][]byte
	mounts                []processruntime.CredentialMount
	credentialEnvironment map[string]string
	sshConfigFragments    map[string]string
}

type resolvedCredentialProjection struct {
	mounts             []processruntime.CredentialMount
	environment        map[string]string
	sshConfigFragments map[string]string
}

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
	// Clock supplies the current time for result-window expiry; defaults to clock.RealClock{}.
	Clock clock.PassiveClock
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
	process := new(workspacesv1alpha1.WorkspaceExec)

	err := r.Get(ctx, req.NamespacedName, process)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if result, handled, err := r.handleWorkspaceExecLifecycle(ctx, process); handled {
		return result, err
	}
	// A claimed execution belongs to one runtime incarnation even when its
	// phase fell back to Pending. Resolve loss before target readiness or RPCs.
	// The Pod read here also serves the Stop and Inspect paths below.
	var runtimePod *corev1.Pod

	if process.Status.RuntimePodUID != "" {
		pod, reason, message, err := r.originalRuntimePod(ctx, process)
		if err != nil {
			return ctrl.Result{}, err
		}

		if reason != "" {
			return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, reason, message, 0)
		}

		runtimePod = pod
	}

	if r.Runtime == nil {
		return ctrl.Result{}, errors.New("WorkspaceExec runtime client is not configured")
	}

	desiredState := process.Spec.DesiredState
	if desiredState == "" {
		desiredState = workspacesv1alpha1.WorkspaceExecDesiredStateRunning
	}

	if desiredState == workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
		if process.Status.RuntimePodUID == "" && (process.Status.Phase == "" || process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhasePending) {
			return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseStopped, nil, "StoppedBeforeStart", "Process was stopped before it started", 0)
		}

		target, lost, err := runtimeProcessTarget(process, runtimePod)
		if err != nil {
			return ctrl.Result{}, err
		}

		if lost {
			return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "RuntimeReplaced", "The original runtime Pod no longer exists", 0)
		}

		state, err := r.Runtime.Stop(ctx, target.runtime, process.Name)
		if err != nil {
			if errors.Is(err, processruntime.ErrNotFound) {
				return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessMissing", "rc-kube no longer owns the original process", 0)
			}

			return ctrl.Result{}, fmt.Errorf("stop process through rc-kube: %w", err)
		}

		return ctrl.Result{}, r.applyRuntimeState(ctx, req.NamespacedName, target, state)
	}

	if process.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
		err := r.releaseProcessEnvironment(ctx, process)
		if err != nil {
			return ctrl.Result{}, err
		}

		target, lost, err := runtimeProcessTarget(process, runtimePod)
		if err != nil {
			return ctrl.Result{}, err
		}

		if lost {
			return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "RuntimeReplaced", "The original runtime Pod no longer exists", 0)
		}

		state, err := r.Runtime.Inspect(ctx, target.runtime, process.Name)
		if err != nil {
			if errors.Is(err, processruntime.ErrNotFound) {
				return ctrl.Result{}, r.setTerminalProcessStatus(ctx, req.NamespacedName, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessMissing", "rc-kube no longer owns the original process", 0)
			}

			return ctrl.Result{}, fmt.Errorf("inspect process through rc-kube: %w", err)
		}

		return ctrl.Result{RequeueAfter: processTargetRequeueDelay}, r.applyRuntimeState(ctx, req.NamespacedName, target, state)
	}

	return r.startWorkspaceExec(ctx, process)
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

// startWorkspaceExec claims the runtime identity before sending a start request.
// A fresh API observation fences loss before the RPC, and terminal status is
// never reused as a new execution on replacement compute.
//
// Call stack:
// Reconcile -> startWorkspaceExec -> resolveProcessTarget
//
//	-> claimProcessRuntime -> originalRuntimePod -> Runtime.Start
func (r *WorkspaceExecReconciler) startWorkspaceExec(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (ctrl.Result, error) {
	key := client.ObjectKeyFromObject(process)

	target, reason, message, err := r.resolveProcessTarget(ctx, process)
	if err != nil {
		return ctrl.Result{}, err
	}

	if reason != "" {
		err := r.setProcessCondition(ctx, key, workspacesv1alpha1.WorkspaceExecPhasePending, metav1.ConditionFalse, reason, message)
		if err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{RequeueAfter: processTargetRequeueDelay}, nil
	}

	if process.Status.RuntimePodUID != "" && process.Status.RuntimePodUID != target.podUID {
		return ctrl.Result{}, r.setTerminalProcessStatus(ctx, key, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "RuntimeReplaced", "The original runtime Pod no longer exists", 0)
	}

	return r.startProcess(ctx, key, process, target)
}

// startProcess binds runtime identity and crosses the durable Workspace fence
// before calling the supervisor. Submissions from rcctl and direct API clients
// share this path; a failed admission cannot cause runtime side effects.
func (r *WorkspaceExecReconciler) startProcess(ctx context.Context, key types.NamespacedName, process *workspacesv1alpha1.WorkspaceExec, target *resolvedProcessTarget) (ctrl.Result, error) {
	err := r.claimProcessRuntime(ctx, key, target)
	if err != nil {
		return ctrl.Result{}, err
	}

	request, err := r.processStartRequest(ctx, process, target)
	if err != nil {
		return ctrl.Result{}, err
	}
	// Status writes are not synchronously reflected in the informer cache.
	current := new(workspacesv1alpha1.WorkspaceExec)

	err = r.APIReader.Get(ctx, key, current)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !current.DeletionTimestamp.IsZero() || current.Status.Phase.Terminal() {
		return ctrl.Result{RequeueAfter: time.Millisecond}, nil
	}

	if target.workspace != nil { //nolint:nestif // legacy multi-step branch
		gate := workspaceadmission.Gate{Client: r.Client, Reader: r.APIReader}

		err := gate.Admit(ctx, target.workspace, current)
		if err != nil {
			if errors.Is(err, workspaceadmission.ErrClosed) || errors.Is(err, workspaceadmission.ErrOwnerChanged) || apierrors.IsNotFound(err) {
				return ctrl.Result{}, r.setTerminalProcessStatus(ctx, key, workspacesv1alpha1.WorkspaceExecPhaseFailed, nil, "WorkspaceAdmissionRejected", err.Error(), 0)
			}

			return ctrl.Result{}, err
		}
		// Ownership is a cleanup edge, not permission to start. Direct API clients
		// receive the same controller-owned lifetime only after admission succeeds.
		if !metav1.IsControlledBy(current, target.workspace) {
			err := controllerutil.SetControllerReference(target.workspace, current, r.Scheme)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("set controller reference: %w", err)
			}

			err = r.Update(ctx, current)
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("update: %w", err)
			}
		}
	}

	_, reason, message, err := r.originalRuntimePod(ctx, current)
	if err != nil {
		return ctrl.Result{}, err
	}

	if reason != "" {
		return ctrl.Result{}, r.setTerminalProcessStatus(ctx, key, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, reason, message, 0)
	}

	state, err := r.Runtime.Start(ctx, target.runtime, request)
	if err != nil {
		if errors.Is(err, processruntime.ErrNotFound) {
			return ctrl.Result{}, r.setTerminalProcessStatus(ctx, key, workspacesv1alpha1.WorkspaceExecPhaseLost, nil, "ProcessOwnershipLost", "rc-kube retained the process identity but no longer owns the original process", 0)
		}

		return ctrl.Result{}, fmt.Errorf("start process through rc-kube: %w", err)
	}

	logf.FromContext(ctx).Info("Started process", "name", process.Name, "runtimePod", target.runtime.Pod)

	err = r.applyRuntimeState(ctx, key, target, state)
	if err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: processTargetRequeueDelay}, r.releaseProcessEnvironment(ctx, process)
}

// releaseProcessEnvironment deletes the environment Secret once rc-kube owns
// the process. Only the start path reads it, and a Running or terminal
// execution is never started again, so caller values need not outlive the
// start. A Secret the execution does not control may belong to a direct API
// client and is left alone.
func (r *WorkspaceExecReconciler) releaseProcessEnvironment(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) error {
	if process.Spec.EnvSecretRef == nil {
		return nil
	}

	secret := new(corev1.Secret)

	key := types.NamespacedName{Name: process.Spec.EnvSecretRef.Name, Namespace: process.Namespace}

	err := r.Get(ctx, key, secret)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(secret, process) || !secret.DeletionTimestamp.IsZero() {
		return nil
	}

	err = r.Delete(ctx, secret, client.Preconditions{UID: &secret.UID})
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	logf.FromContext(ctx).Info("Deleted process environment Secret", "name", secret.Name)

	return nil
}

func (r *WorkspaceExecReconciler) handleWorkspaceExecLifecycle(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (ctrl.Result, bool, error) {
	if !process.DeletionTimestamp.IsZero() {
		result, err := r.finalizeWorkspaceExec(ctx, process)
		return result, true, err
	}

	added, err := reconcilex.EnsureFinalizer(ctx, r.Client, process, executionFinalizer)
	if err != nil {
		return ctrl.Result{}, true, fmt.Errorf("add WorkspaceExec finalizer: %w", err)
	}

	if added {
		return ctrl.Result{RequeueAfter: time.Millisecond}, true, nil
	}

	if process.Status.Phase.Terminal() {
		err := r.releaseProcessEnvironment(ctx, process)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		err = r.ensureExecutionCompletedAt(ctx, process)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		result, err := r.expireExecution(ctx, process)

		return result, true, err
	}

	return ctrl.Result{}, false, nil
}

func (r *WorkspaceExecReconciler) finalizeWorkspaceExec(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(process, executionFinalizer) {
		return ctrl.Result{}, nil
	}

	owner, err := readExecutionTarget(ctx, r.APIReader, process)
	if err != nil {
		return ctrl.Result{}, err
	}

	if owner != nil && owner.GetDeletionTimestamp().IsZero() && !process.Status.Phase.Terminal() && process.Status.RuntimePodName != "" && process.Status.RuntimePodUID != "" { //nolint:nestif // legacy multi-step branch
		if r.Runtime == nil {
			return ctrl.Result{}, errors.New("WorkspaceExec runtime client is not configured")
		}

		target, lost, err := r.originalProcessTarget(ctx, process)
		if err != nil {
			return ctrl.Result{}, err
		}

		process.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseLost
		if !lost {
			state, err := r.Runtime.Stop(ctx, target.runtime, process.Name)
			if err != nil && !errors.Is(err, processruntime.ErrNotFound) {
				return ctrl.Result{}, fmt.Errorf("stop deleting process through rc-kube: %w", err)
			}

			if err == nil && !runtimePhase(state.Phase, state.ExitCode).Terminal() {
				return ctrl.Result{RequeueAfter: processTargetRequeueDelay}, nil
			}

			if err == nil {
				process.Status.Phase, process.Status.ExitCode = runtimePhase(state.Phase, state.ExitCode), state.ExitCode
			}
		}

		now := metav1.Now()

		process.Status.CompletedAt = &now

		err = r.Status().Update(ctx, process)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update: %w", err)
		}
	}

	err = r.preserveTargetIdleClock(ctx, process)
	if err != nil {
		return ctrl.Result{}, err
	}

	_, err = reconcilex.RemoveFinalizer(ctx, r.Client, process, executionFinalizer)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("remove WorkspaceExec finalizer: %w", err)
	}

	return ctrl.Result{}, nil
}

func (r *WorkspaceExecReconciler) clock() clock.PassiveClock {
	return reconcilex.ClockOrReal(r.Clock)
}

// expireExecution deletes a terminal record once its result window ends. The
// finalizer then preserves the target's idle clock. The supervisor keeps the
// process record and transcript under its own retention.
func (r *WorkspaceExecReconciler) expireExecution(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (ctrl.Result, error) {
	now := r.clock().Now()

	if remaining := process.Status.CompletedAt.Add(executionResultWindow).Sub(now); remaining > 0 {
		return ctrl.Result{RequeueAfter: remaining}, nil
	}

	err := r.Delete(ctx, process, client.Preconditions{UID: &process.UID})
	if client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, fmt.Errorf("delete expired WorkspaceExec: %w", err)
	}

	logf.FromContext(ctx).Info("Deleted finished WorkspaceExec", "name", process.Name)

	return ctrl.Result{}, nil
}

// originalRuntimePod reads the claimed runtime Pod directly. It uses
// authoritative Pod identity and terminal state rather than Workspace Ready; a
// Pod exit is not the exit code of its child processes. A non-empty reason
// reports loss: RuntimeReplaced when the original Pod identity is gone, or
// RuntimeTerminated with the returned Pod when it reached a terminal state.
func (r *WorkspaceExecReconciler) originalRuntimePod(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*corev1.Pod, string, string, error) {
	pod := new(corev1.Pod)
	key := client.ObjectKey{Namespace: process.Namespace, Name: process.Status.RuntimePodName}

	err := r.APIReader.Get(ctx, key, pod)
	if apierrors.IsNotFound(err) || (err == nil && string(pod.UID) != process.Status.RuntimePodUID) {
		return nil, "RuntimeReplaced", "The original runtime Pod no longer exists", nil
	}

	if err != nil {
		return nil, "", "", fmt.Errorf("get original process runtime Pod: %w", err)
	}

	if conditions.IsPodTerminal(pod) {
		return pod, "RuntimeTerminated", runtimePodDiagnosis(pod), nil
	}

	return pod, "", "", nil
}

func (r *WorkspaceExecReconciler) originalProcessTarget(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*resolvedProcessTarget, bool, error) {
	if process.Status.RuntimePodName == "" || process.Status.RuntimePodUID == "" {
		return nil, true, nil
	}

	pod, reason, _, err := r.originalRuntimePod(ctx, process)
	if err != nil {
		return nil, false, err
	}

	if reason != "" {
		return nil, true, nil
	}

	return runtimeProcessTarget(process, pod)
}

// runtimeProcessTarget addresses the original runtime Pod returned by
// originalRuntimePod. A nil Pod means the original runtime is lost.
func runtimeProcessTarget(process *workspacesv1alpha1.WorkspaceExec, pod *corev1.Pod) (*resolvedProcessTarget, bool, error) {
	if pod == nil {
		return nil, true, nil
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return nil, false, fmt.Errorf("resolve original process runtime platform: %w", err)
	}

	return &resolvedProcessTarget{
		platform: platform, runtime: platform.ProcessTarget(process.Namespace, pod.Name, runtimeContainerName), podUID: string(pod.UID),
	}, false, nil
}

func (r *WorkspaceExecReconciler) resolveProcessTarget(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec) (*resolvedProcessTarget, string, string, error) {
	switch process.Spec.TargetRef.Kind {
	case workspacesv1alpha1.WorkspaceExecTargetWorkspace:
		workspace := new(workspacesv1alpha1.Workspace)

		key := types.NamespacedName{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}

		err := r.Get(ctx, key, workspace)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil, "TargetNotFound", "Target Workspace does not exist", nil
			}

			return nil, "", "", fmt.Errorf("get target Workspace: %w", err)
		}

		if !meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) || workspace.Status.RuntimePodName == "" {
			return nil, reasonTargetNotReady, "Target Workspace is not ready", nil
		}

		pod := new(corev1.Pod)

		podKey := types.NamespacedName{Name: workspace.Status.RuntimePodName, Namespace: workspace.Namespace}

		err = r.Get(ctx, podKey, pod)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil, reasonTargetNotReady, "Target Workspace runtime Pod does not exist", nil
			}

			return nil, "", "", fmt.Errorf("get target Workspace runtime Pod: %w", err)
		}

		if conditions.IsPodTerminal(pod) || !pod.DeletionTimestamp.IsZero() {
			return nil, reasonTargetNotReady, "Target Workspace runtime Pod has stopped", nil
		}

		workingDirectory := process.Spec.WorkingDirectory
		if workingDirectory == "" {
			workingDirectory = workspace.Spec.DefaultWorkingDirectory
		}

		environment, err := r.resolveWorkspaceEnvironmentVariables(ctx, workspace, process)
		if err != nil {
			return nil, "", "", err
		}

		agentProfile, credentialFiles, err := r.resolveProcessCredentials(ctx, workspace, process)
		if err != nil {
			return nil, "", "", err
		}

		credentialProjection, err := r.resolveCredentialProjections(ctx, process.Namespace, process.Spec.CredentialRefs)
		if err != nil {
			return nil, "", "", err
		}

		platform, err := rcplatform.FromPod(pod)
		if err != nil {
			return nil, "", "", fmt.Errorf("resolve Workspace runtime platform: %w", err)
		}

		return &resolvedProcessTarget{
			workspace: workspace,
			platform:  platform, runtime: platform.ProcessTarget(process.Namespace, pod.Name, runtimeContainerName),
			podUID: string(pod.UID), workingDir: workingDirectory, defaultDirectory: rcplatform.WorkspaceDirectory, environment: environment,
			agentProfile: agentProfile, credentials: credentialFiles, mounts: credentialProjection.mounts, credentialEnvironment: credentialProjection.environment,
			sshConfigFragments: credentialProjection.sshConfigFragments,
		}, "", "", nil
	case workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment:
		return r.resolveEnvironmentProcessTarget(ctx, process)
	default:
		return nil, "InvalidTarget", "process target kind is not supported", nil
	}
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

	if variable.ValueFrom.SecretKeyRef != nil {
		selector := variable.ValueFrom.SecretKeyRef

		secret := new(corev1.Secret)

		err := r.Get(ctx, types.NamespacedName{Name: selector.Name, Namespace: namespace}, secret)
		if err != nil {
			return "", fmt.Errorf("get: %w", err)
		}

		value, ok := secret.Data[selector.Key]
		if !ok {
			return "", fmt.Errorf("secret %s has no key %s", selector.Name, selector.Key)
		}

		return string(value), nil
	}

	if variable.ValueFrom.ConfigMapKeyRef != nil {
		selector := variable.ValueFrom.ConfigMapKeyRef

		configMap := new(corev1.ConfigMap)

		err := r.Get(ctx, types.NamespacedName{Name: selector.Name, Namespace: namespace}, configMap)
		if err != nil {
			return "", fmt.Errorf("get: %w", err)
		}

		value, ok := configMap.Data[selector.Key]
		if !ok {
			return "", fmt.Errorf("config map %s has no key %s", selector.Name, selector.Key)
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
		if !containsReference(workspace.Spec.AgentCredentialRefs, agentCredentialRef.Name) {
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

		secret := new(corev1.Secret)

		secretKey := types.NamespacedName{Name: agentCredential.Spec.SecretKeyRef.Name, Namespace: workspace.Namespace}

		err = r.Get(ctx, secretKey, secret)
		if err != nil {
			return nil, nil, fmt.Errorf("get AgentCredential Secret: %w", err)
		}

		data, ok := secret.Data[agentCredential.Spec.SecretKeyRef.Key]
		if !ok {
			return nil, nil, fmt.Errorf("agent credential Secret %s has no key %s", secret.Name, agentCredential.Spec.SecretKeyRef.Key)
		}

		credentialFiles["agent/auth.json"] = append([]byte(nil), data...)
	}

	for _, reference := range process.Spec.CredentialRefs {
		if !containsReference(workspace.Spec.CredentialRefs, reference.Name) {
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

func containsReference(references []workspacesv1alpha1.LocalReference, name string) bool {
	for _, reference := range references {
		if reference.Name == name {
			return true
		}
	}

	return false
}

func (r *WorkspaceExecReconciler) resolveGenericCredential(ctx context.Context, namespace string, name string) (map[string][]byte, error) {
	credential := new(configsv1alpha1.Credential)

	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, credential)
	if err != nil {
		return nil, fmt.Errorf("get Credential %s: %w", name, err)
	}

	files := make(map[string][]byte)
	read := func(reference configsv1alpha1.SecretKeyReference) ([]byte, error) {
		secret := new(corev1.Secret)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: namespace}, secret)
		if err != nil {
			return nil, fmt.Errorf("get: %w", err)
		}

		data, ok := secret.Data[reference.Key]
		if !ok {
			return nil, fmt.Errorf("secret %s has no key %s", secret.Name, reference.Key)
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

func (r *WorkspaceExecReconciler) resolveCredentialProjections(ctx context.Context, namespace string, references []workspacesv1alpha1.LocalReference) (resolvedCredentialProjection, error) {
	projection := resolvedCredentialProjection{
		mounts: make([]processruntime.CredentialMount, 0), environment: make(map[string]string), sshConfigFragments: make(map[string]string),
	}
	targets := make(map[string]string)

	for _, reference := range references {
		credential := new(configsv1alpha1.Credential)

		err := r.Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: namespace}, credential)
		if err != nil {
			return resolvedCredentialProjection{}, fmt.Errorf("get Credential %s projection: %w", reference.Name, err)
		}

		if credential.Spec.Type == configsv1alpha1.CredentialTypeSSHPrivateKey && credential.Spec.SSHPrivateKey != nil && credential.Spec.SSHPrivateKey.Config != "" {
			projection.sshConfigFragments[reference.Name] = credential.Spec.SSHPrivateKey.Config
		}

		if credential.Spec.Type != configsv1alpha1.CredentialTypeProcess {
			continue
		}

		if credential.Spec.Process == nil {
			return resolvedCredentialProjection{}, fmt.Errorf("process Credential %s has no process configuration", reference.Name)
		}

		for index, file := range credential.Spec.Process.Files {
			mountPath := file.MountPath
			if owner, exists := targets[mountPath]; exists {
				return resolvedCredentialProjection{}, fmt.Errorf("credentials %s and %s project to the same path %s", owner, reference.Name, mountPath)
			}

			targets[mountPath] = reference.Name
			projection.mounts = append(projection.mounts, processruntime.CredentialMount{
				Source: path.Join("credentials", reference.Name, "files", strconv.Itoa(index)), Target: mountPath,
			})
		}

		for _, variable := range credential.Spec.Process.Envs {
			if previous, exists := projection.environment[variable.Name]; exists && previous != variable.Value {
				return resolvedCredentialProjection{}, fmt.Errorf("selected Credentials define conflicting values for environment variable %s", variable.Name)
			}

			projection.environment[variable.Name] = variable.Value
		}
	}

	return projection, nil
}

func (r *WorkspaceExecReconciler) processStartRequest(ctx context.Context, process *workspacesv1alpha1.WorkspaceExec, target *resolvedProcessTarget) (processruntime.StartRequest, error) {
	environment := make(map[string]string, len(target.environment)+3)
	maps.Copy(environment, target.credentialEnvironment)
	maps.Copy(environment, target.environment)

	if target.agentProfile != nil {
		if _, exists := environment["RC_AGENT_HOME"]; exists {
			logf.FromContext(ctx).Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "RC_AGENT_HOME")
		}

		if process.Spec.AgentType == agentTypeCodex {
			if _, exists := environment["CODEX_HOME"]; exists {
				logf.FromContext(ctx).Info("WorkspaceExec environment overrides automatic Agent home", "name", process.Name, "variable", "CODEX_HOME")
			}
		}
	}

	select {
	case <-ctx.Done():
		return processruntime.StartRequest{}, fmt.Errorf("prepare start request: %w", ctx.Err())
	default:
	}

	return target.platform.Process(rcplatform.ProcessIntent{
		ID: process.Name, UID: string(process.UID), Command: process.Spec.Command,
		WorkingDirectory: target.workingDir, DefaultDirectory: target.defaultDirectory,
		TTY: process.Spec.TTY, Stdin: process.Spec.Stdin, Environment: environment, AgentProfile: target.agentProfile,
		CredentialFiles: target.credentials, CredentialMounts: target.mounts,
		ExposeCredentials: len(process.Spec.CredentialRefs) > 0, SSHConfigFragments: target.sshConfigFragments,
	}), nil
}

func (r *WorkspaceExecReconciler) claimProcessRuntime(ctx context.Context, key types.NamespacedName, target *resolvedProcessTarget) error {
	current := new(workspacesv1alpha1.WorkspaceExec)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before runtime claim: %w", err)
	}

	if current.Status.Phase.Terminal() || (current.Status.RuntimePodUID != "" && current.Status.RuntimePodUID != target.podUID) {
		return errors.New("WorkspaceExec runtime claim changed before start")
	}

	current.Status.TranscriptPath = path.Join(".rc", "processes", current.Name, "transcript.log")
	current.Status.ObservedGeneration = current.Generation
	current.Status.Phase = workspacesv1alpha1.WorkspaceExecPhaseStarting
	current.Status.RuntimePodName = target.runtime.Pod
	current.Status.RuntimePodUID = target.podUID
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceExecConditionReady, Status: metav1.ConditionFalse,
		ObservedGeneration: current.Generation, Reason: reasonStarting, Message: "rc-kube is starting the command",
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("persist WorkspaceExec runtime claim: %w", err)
	}

	return nil
}

func (r *WorkspaceExecReconciler) applyRuntimeState(ctx context.Context, key types.NamespacedName, target *resolvedProcessTarget, state processruntime.State) error {
	phase := runtimePhase(state.Phase, state.ExitCode)
	if phase.Terminal() {
		return r.setTerminalProcessStatus(ctx, key, phase, state.ExitCode, state.Reason, runtimeMessage(phase), state.AttachedClients)
	}

	current := new(workspacesv1alpha1.WorkspaceExec)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before status update: %w", err)
	}

	if current.Status.Phase.Terminal() {
		return nil
	}

	now := metav1.Now()
	current.Status.ObservedGeneration = current.Generation
	current.Status.Phase = phase
	current.Status.RuntimePodName = target.runtime.Pod

	current.Status.RuntimePodUID = target.podUID

	if current.Status.StartedAt == nil && phase == workspacesv1alpha1.WorkspaceExecPhaseRunning {
		current.Status.StartedAt = &now
	}

	current.Status.AttachedClients = state.AttachedClients
	current.Status.TranscriptPath = path.Join(".rc", "processes", current.Name, "transcript.log")
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceExecConditionReady, Status: metav1.ConditionTrue,
		ObservedGeneration: current.Generation, Reason: "ProcessRunning", Message: "rc-kube owns the running process",
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update running WorkspaceExec status: %w", err)
	}

	return nil
}

func runtimePhase(phase string, exitCode *int32) workspacesv1alpha1.WorkspaceExecPhase {
	switch strings.ToLower(phase) {
	case "running":
		return workspacesv1alpha1.WorkspaceExecPhaseRunning
	case "stopped":
		return workspacesv1alpha1.WorkspaceExecPhaseStopped
	case "exited", "succeeded", "failed":
		if exitCode != nil && *exitCode == 0 {
			return workspacesv1alpha1.WorkspaceExecPhaseSucceeded
		}

		return workspacesv1alpha1.WorkspaceExecPhaseFailed
	default:
		return workspacesv1alpha1.WorkspaceExecPhaseStarting
	}
}

func runtimeMessage(phase workspacesv1alpha1.WorkspaceExecPhase) string {
	switch phase {
	case workspacesv1alpha1.WorkspaceExecPhaseSucceeded:
		return "Process exited successfully"
	case workspacesv1alpha1.WorkspaceExecPhaseFailed:
		return "Process exited with a non-zero status"
	case workspacesv1alpha1.WorkspaceExecPhaseStopped:
		return "Process was stopped"
	default:
		return "Process reached a terminal state"
	}
}

func (r *WorkspaceExecReconciler) setProcessCondition(ctx context.Context, key types.NamespacedName, phase workspacesv1alpha1.WorkspaceExecPhase, status metav1.ConditionStatus, reason string, message string) error {
	current := new(workspacesv1alpha1.WorkspaceExec)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before status update: %w", err)
	}

	current.Status.ObservedGeneration = current.Generation
	current.Status.Phase = phase
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceExecConditionReady, Status: status,
		ObservedGeneration: current.Generation, Reason: reason, Message: message,
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update WorkspaceExec status: %w", err)
	}

	return nil
}

func (r *WorkspaceExecReconciler) setTerminalProcessStatus(ctx context.Context, key types.NamespacedName, phase workspacesv1alpha1.WorkspaceExecPhase, exitCode *int32, reason string, message string, attachedClients int32) error {
	current := new(workspacesv1alpha1.WorkspaceExec)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceExec before terminal status update: %w", err)
	}

	if current.Status.Phase.Terminal() {
		return nil
	}

	now := metav1.Now()
	current.Status.ObservedGeneration = current.Generation
	current.Status.Phase = phase
	current.Status.CompletedAt = &now
	current.Status.ExitCode = exitCode
	current.Status.TerminationReason = reason
	current.Status.AttachedClients = attachedClients
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type: workspacesv1alpha1.WorkspaceExecConditionReady, Status: metav1.ConditionFalse,
		ObservedGeneration: current.Generation, Reason: string(phase), Message: message,
	})

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update terminal WorkspaceExec status: %w", err)
	}

	return nil
}

func (r *WorkspaceExecReconciler) executionsForRuntimePod(ctx context.Context, object client.Object) []reconcile.Request {
	labels := object.GetLabels()
	if labels[workspaceManagedByLabel] == "" && labels[environmentManagedByLabel] == "" {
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
