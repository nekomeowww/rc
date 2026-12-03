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
	"fmt"
	"path"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	reasonSetupReady        = "SetupReady"
	reasonInvalidSetupSpec  = "InvalidSetupSpec"
	reasonInvalidSetupImage = "InvalidSetupImage"
	reasonInvalidSubPath    = "InvalidSetupSubPath"
)

// NOTICE: Setup images must be digest references. Runtime Pods mount them
// with PullIfNotPresent, and the Workspace topology hash covers the image
// reference, so only a new reference replaces runtime Pods; a tag could
// change what a node serves without either noticing.
var ociDigestImagePattern = regexp.MustCompile(`^.+@sha256:[a-f0-9]{64}$`)

// WorkspaceSetupReconciler reconciles a WorkspaceSetup object.
type WorkspaceSetupReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetups,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetups/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacesetups/finalizers,verbs=update

// Reconcile validates the WorkspaceSetup spec and publishes its Ready status.
func (r *WorkspaceSetupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	setup := new(workspacesv1alpha1.WorkspaceSetup)
	if err := r.Get(ctx, req.NamespacedName, setup); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	before := setup.DeepCopy()
	setup.Status.ObservedGeneration = setup.Generation

	if reason, message := validateWorkspaceSetupSpec(setup); reason != "" {
		setup.Status.ResolvedRevision = 0
		setup.Status.ResolvedImage = ""
		setup.Status.ResolvedMountPath = ""
		meta.SetStatusCondition(&setup.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceSetupConditionReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: setup.Generation,
			Reason:             reason,
			Message:            message,
		})
	} else {
		setup.Status.ResolvedRevision = setup.Spec.EffectiveRevision()
		setup.Status.ResolvedImage = setup.Spec.Image
		setup.Status.ResolvedMountPath = path.Clean(setup.Spec.EffectiveMountPath(setup.Name))
		meta.SetStatusCondition(&setup.Status.Conditions, metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceSetupConditionReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: setup.Generation,
			Reason:             reasonSetupReady,
			Message:            fmt.Sprintf("WorkspaceSetup %s revision %d is ready", setup.Name, setup.Status.ResolvedRevision),
		})
	}

	if apiequality.Semantic.DeepEqual(before.Status, setup.Status) {
		return ctrl.Result{}, nil
	}
	if err := r.Status().Update(ctx, setup); err != nil {
		return ctrl.Result{}, fmt.Errorf("update WorkspaceSetup status: %w", err)
	}
	log.Info("Updated WorkspaceSetup status", "name", setup.Name, "revision", setup.Status.ResolvedRevision)

	return ctrl.Result{}, nil
}

// validateWorkspaceSetupSpec performs fail-closed validation of a
// WorkspaceSetup specification independent of admission CEL.
func validateWorkspaceSetupSpec(setup *workspacesv1alpha1.WorkspaceSetup) (string, string) {
	if !ociDigestImagePattern.MatchString(setup.Spec.Image) {
		return reasonInvalidSetupImage, fmt.Sprintf("WorkspaceSetup %s image must be an immutable OCI digest reference (@sha256:...)", setup.Name)
	}
	if setup.Spec.Revision < 0 {
		return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s revision must be at least 1", setup.Name)
	}
	switch setup.Spec.EffectiveOS() {
	case corev1.Linux, corev1.Windows, "darwin":
	default:
		return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s platform.os %q is unsupported", setup.Name, setup.Spec.Platform.OS)
	}
	switch setup.Spec.Platform.Arch {
	case "", "amd64", "arm64":
	default:
		return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s platform.arch %q is unsupported", setup.Name, setup.Spec.Platform.Arch)
	}
	switch setup.Spec.Platform.Libc {
	case "", "glibc", "musl":
	default:
		return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s platform.libc %q is unsupported", setup.Name, setup.Spec.Platform.Libc)
	}

	mountPath := setup.Spec.EffectiveMountPath(setup.Name)
	if !isValidAbsoluteSetupPath(mountPath) {
		return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s mountPath %q must be an absolute path without '..'", setup.Name, mountPath)
	}
	if setup.Spec.SubPath != "" && !isValidRelativeSubPath(setup.Spec.SubPath) {
		return reasonInvalidSubPath, fmt.Sprintf("WorkspaceSetup %s subPath %q must be a clean relative directory path without leading '/' or '..'", setup.Name, setup.Spec.SubPath)
	}
	if setup.Spec.Activation != nil {
		for _, entry := range setup.Spec.Activation.PathPrepend {
			if strings.TrimSpace(entry) == "" {
				return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s activation.pathPrepend entries must not be empty", setup.Name)
			}
		}
		for key := range setup.Spec.Activation.Env {
			if key == "" || strings.ContainsAny(key, "=\x00") {
				return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s activation.env key %q is invalid", setup.Name, key)
			}
		}
		if setup.Spec.Activation.JupyterPath != "" && !isValidAbsoluteSetupPath(setup.Spec.Activation.JupyterPath) {
			return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s activation.jupyterPath %q must be an absolute path without '..'", setup.Name, setup.Spec.Activation.JupyterPath)
		}
		if setup.Spec.Activation.ShellHookPath != "" && !isValidAbsoluteSetupPath(setup.Spec.Activation.ShellHookPath) {
			return reasonInvalidSetupSpec, fmt.Sprintf("WorkspaceSetup %s activation.shellHookPath %q must be an absolute path without '..'", setup.Name, setup.Spec.Activation.ShellHookPath)
		}
	}

	return "", ""
}

func isValidAbsoluteSetupPath(value string) bool {
	if value == "" || !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == ".." {
			return false
		}
	}

	return path.Clean(value) != "/"
}

func isValidRelativeSubPath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == ".." {
			return false
		}
	}
	clean := path.Clean(value)

	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../") && !strings.HasPrefix(clean, "/")
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceSetupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceSetup{}).
		Named("workspaces-workspacesetup").
		Complete(r)
}
