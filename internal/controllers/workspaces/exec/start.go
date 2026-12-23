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

package execctrl

import (
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// startProcess claims the ready target's runtime Pod, crosses the Workspace
// admission fence, confirms the claim against the API server, and starts the
// command through rc-kube. It runs only when TargetReady is healthy.
func (r *WorkspaceExecReconciler) startProcess(pass *execPass) (reconcilex.Observation, error) {
	process := pass.Object()

	target, err := resolveStartTarget(pass, startReaders{
		objects: pass.Kube().Client(),
		secrets: pass.Kube().LiveReader(),
	}, process, pass.target)
	if err != nil {
		return reconcilex.Observation{}, reconcilex.Fail(reasonInvalidStartRequest, err)
	}

	request, err := BuildStartRequest(pass, process, target)
	if err != nil {
		return reconcilex.Observation{}, reconcilex.Fail(reasonInvalidStartRequest, err)
	}

	workspaceobj.ClaimProcessRuntime(process, target)

	// NOTICE: the claim records which Pod incarnation may run this
	// at-most-once command. rc-kube keys a start by UID only inside one Pod,
	// so after a crash between Start and the end of this pass, a replaced Pod
	// would start the command again. Nothing in the cluster records the
	// incarnation once the Pod is gone, so the claim is written ahead.
	err = pass.WriteAhead("runtime claim")
	if err != nil {
		return reconcilex.Observation{}, err
	}

	// NOTICE: uncached read before the irreversible start. A deletion or a
	// terminal outcome written by another pass must stop this one.
	current, err := pass.GetLive[workspacesv1alpha1.WorkspaceExec](pass.Key())
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if current == nil || !current.DeletionTimestamp.IsZero() || current.Status.Phase.Terminal() {
		return observeProcessRunning(pass)
	}

	if target.Workspace != nil {
		rejected, err := r.admitExecution(pass, target.Workspace, current)
		if err != nil || !rejected.IsZero() {
			return rejected, err
		}
	}

	// NOTICE: uncached read before the irreversible start. The claimed Pod
	// may have ended since the cache showed it.
	pod, err := pass.GetLive[corev1.Pod](originalPodKey(process))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if loss := checkOriginalPod(process, pod); loss != nil {
		return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseLost, loss.reason, loss.message), nil
	}

	state, err := r.Runtime.Start(pass, target.Runtime, request)
	if errors.Is(err, processruntime.ErrNotFound) {
		return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseLost, "ProcessOwnershipLost", "rc-kube retained the process identity but no longer owns the original process"), nil
	}

	if err != nil {
		return reconcilex.Observation{}, reconcilex.Fail(reasonStartFailed, fmt.Errorf("start process through rc-kube: %w", err))
	}

	logf.FromContext(pass).Info("Started process", "name", process.Name, "runtimePod", target.Runtime.Pod)

	return applyRuntimeState(pass, target, state), nil
}

// admitExecution crosses the durable Workspace admission fence and then
// makes the Workspace the controller owner of the WorkspaceExec. A closed
// fence ends the execution and returns its observation.
func (r *WorkspaceExecReconciler) admitExecution(pass *execPass, workspace *workspacesv1alpha1.Workspace, current *workspacesv1alpha1.WorkspaceExec) (reconcilex.Observation, error) {
	// TODO: AdmitExecution still takes the deprecated reconcilex.Session.
	// Move it to a plain client when internal/models/workspaces leaves the
	// old model (T3 or T10 of the reconcile redesign).
	err := workspacesmodel.AdmitExecution(reconcilex.NewSession(pass, pass.Kube()), workspace, current)
	if err != nil {
		if errors.Is(err, workspacesmodel.ErrAdmissionClosed) || errors.Is(err, workspacesmodel.ErrAdmissionOwnerChanged) || apierrors.IsNotFound(err) {
			return endProcess(pass, workspacesv1alpha1.WorkspaceExecPhaseFailed, "WorkspaceAdmissionRejected", err.Error()), nil
		}

		return reconcilex.Observation{}, fmt.Errorf("admit execution: %w", err)
	}

	// Ownership is a cleanup edge, not permission to start. Direct API clients
	// receive the same controller-owned lifetime only after admission succeeds.
	if metav1.IsControlledBy(pass.Object(), workspace) {
		return reconcilex.Observation{}, nil
	}

	var ownerErr error

	err = pass.PatchObject(func(process *workspacesv1alpha1.WorkspaceExec) {
		ownerErr = controllerutil.SetControllerReference(workspace, process, pass.Kube().Scheme())
	})
	if err == nil {
		err = ownerErr
	}

	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("set Workspace as controller owner: %w", err)
	}

	return reconcilex.Observation{}, nil
}
