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

// Package environmentctrl reconciles WorkspaceEnvironment and
// WorkspaceEnvironment retention lifecycles.
package environmentctrl

import (
	"cmp"
	"context"
	stderrors "errors"
	"fmt"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// WorkspaceEnvironmentReconciler reconciles committed Environment home state.
type WorkspaceEnvironmentReconciler struct {
	client.Client

	// APIReader bypasses the informer cache for reads that must not lag behind
	// a client write (such as the pending commit ConfigMap written just before
	// spec.commit is incremented). Falls back to Client when nil.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// PodLogs reads the end of a build Pod's log, where `rc-kube env apply`
	// prints an activation too large for its termination log.
	PodLogs PodLogReader
	// Config is required and supplies hot-reloaded cluster-level defaults.
	Config *managerconfig.Store
	// Clock supplies the current time for editor idle timeouts and build retry
	// backoff; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment]
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceenvironments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceenvironments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceenvironments/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaceexecs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods/resize,verbs=update;patch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Config.Current() == nil {
		return stderrors.New("manager config store must be configured")
	}

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := WorkspaceReferenceIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	err = EnvSpecSourceIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	envSpecMapper := EnvSpecSourceIndex.EnqueueMapper(r.Client, func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceEnvironmentList) }, nil)

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(environmentForExec)).
		// A Workspace that releases a pinned revision lets it be collected.
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(environmentsForWorkspace)).
		// A change to the EnvSpec ConfigMap of spec.envSpec starts a build.
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(envSpecMapper)).
		Named("workspaces-workspaceenvironment").
		Complete(r)
}

func (r *WorkspaceEnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.ensureRunner().Reconcile(ctx, req)
}

type environmentContext = reconcilex.Context[*workspacesv1alpha1.WorkspaceEnvironment]

type environmentConfigKey struct{}

// Share the first target evaluation across the pass, even when a checkpoint
// refreshes the object during a configuration reload.
func (r *WorkspaceEnvironmentReconciler) withEnvironmentConfig(next reconcilex.ReconcilerFunc[*environmentContext]) reconcilex.ReconcilerFunc[*environmentContext] {
	return func(ctx *environmentContext) error {
		snap := r.Config.Current()
		if snap == nil {
			return stderrors.New("manager config store is not configured")
		}

		return next(&environmentContext{
			Context: context.WithValue(ctx.Context, environmentConfigKey{}, snap.Resolved().ForEnvironment(ctx.Object())),
			Scope:   ctx.Scope,
		})
	}
}

func (r *WorkspaceEnvironmentReconciler) environmentConfig(ctx context.Context, env *workspacesv1alpha1.WorkspaceEnvironment) managerconfig.ResolvedEnvironmentConfig {
	if cfg, ok := ctx.Value(environmentConfigKey{}).(managerconfig.ResolvedEnvironmentConfig); ok {
		return cfg
	}

	return r.Config.Current().Resolved().ForEnvironment(env)
}

func (r *WorkspaceEnvironmentReconciler) ensureRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(r.APIReader), reconcilex.WithScheme(r.Scheme))

		r.runner = reconcilex.NewRunner(
			"workspaces-workspaceenvironment",
			kube,
			func() *workspacesv1alpha1.WorkspaceEnvironment { return new(workspacesv1alpha1.WorkspaceEnvironment) },
			reconcilex.WithClock[*workspacesv1alpha1.WorkspaceEnvironment](reconcilex.NewDynamicClock(func() clock.PassiveClock { return r.Clock })),
			reconcilex.WithReconciler(reconcilex.Chain(
				r.stepRuntimeCheck,
				r.stepCommit,
				r.stepEditorLifecycle,
				r.stepEnvSpecBuild,
				r.stepActivation,
				r.stepCurrentVolume,
				r.stepDraftEditor,
			).WithHooks(r.withEnvironmentConfig)),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentReconciler) stepRuntimeCheck(ctx *environmentContext) error {
	env := ctx.Object()

	var reason, message string

	_, err := resolveTargetPlatform(env)
	switch {
	case err != nil:
		reason, message = workspaceobj.RuntimePlatformCondition(err)
	case r.environmentConfig(ctx, env).RunnerImage().ToValue() == "":
		reason = workspaceobj.ReasonImageRequired
		message = "spec.image is empty and the controller has no runner image for this OS; set spec.image"
	default:
		return nil
	}

	workspaceobj.ApplyEnvironmentStatus(env, env.Status.CurrentRevision, env.Status.CurrentImage, env.Status.CurrentVolumeClaimName, metav1.ConditionFalse, reason, message, nil)

	return reconcilex.Stop()
}

func envKey(namespace, name string) types.NamespacedName {
	return types.NamespacedName{Name: name, Namespace: namespace}
}

func setEnvCondition(env *workspacesv1alpha1.WorkspaceEnvironment, condType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&env.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: env.Generation,
		Reason:             reason,
		Message:            message,
	})
}

func recordCurrentRevision(env *workspacesv1alpha1.WorkspaceEnvironment, entry workspacesv1alpha1.EnvironmentRevision, runnerImage string) {
	env.Status.ObservedGeneration = env.Generation
	env.Status.CurrentRevision = entry.Revision
	env.Status.CurrentImage = cmp.Or(entry.Image, runnerImage)
	env.Status.CurrentVolumeClaimName = entry.VolumeClaimName
	workspaceobj.RecordEnvironmentRevision(&env.Status, entry)
	env.Status.Activation = entry.Activation.DeepCopy()
}

func createOwned(ctx *environmentContext, env *workspacesv1alpha1.WorkspaceEnvironment, obj client.Object, kind string) error {
	err := controllerutil.SetControllerReference(env, obj, ctx.Kube().Scheme())
	if err != nil {
		return fmt.Errorf("set WorkspaceEnvironment owner on %s: %w", kind, err)
	}

	err = ctx.Kube().Client().Create(ctx, obj)
	if err != nil {
		return fmt.Errorf("create WorkspaceEnvironment %s: %w", kind, err)
	}

	return nil
}

func environmentsForWorkspace(_ context.Context, object client.Object) []reconcile.Request {
	ws, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	return lo.Map(ExtractWorkspaceReferences(ws), func(name string, _ int) reconcile.Request {
		return reconcile.Request{Name: name, Namespace: ws.Namespace}
	})
}

func environmentForExec(_ context.Context, object client.Object) []reconcile.Request {
	process, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || process == nil ||
		process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment ||
		process.Spec.TargetRef.Name == "" {
		return nil
	}

	return []reconcile.Request{{Namespace: process.Namespace, Name: process.Spec.TargetRef.Name}}
}
