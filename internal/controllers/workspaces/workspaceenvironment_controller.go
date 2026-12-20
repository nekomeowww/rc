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
	"cmp"
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// WorkspaceEnvironmentReconciler reconciles committed Environment home state.
type WorkspaceEnvironmentReconciler struct {
	client.Client

	// APIReader bypasses the informer cache for reads that must not lag behind
	// a client write (such as the pending commit ConfigMap written just before
	// spec.commit is incremented). Falls back to Client when nil.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// RCKubeImage provides the rc-kube that Linux build Pods run.
	RCKubeImage string
	// EnvToolsImage provides the pixi, proto, and CA bundle that Linux build
	// Pods mount. Empty selects the official image of this controller
	// version.
	EnvToolsImage string
	// RunnerImage and WindowsRunnerImage are the runner images of an
	// Environment without spec.image, as for a Workspace without one.
	RunnerImage        string
	WindowsRunnerImage string
	// PodLogs reads the end of a build Pod's log, where `rc-kube env apply`
	// prints an activation too large for its termination log.
	PodLogs PodLogReader
	Config  *managerconfig.Store
	// Clock supplies the current time for editor idle timeouts; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment]
}

// applyResultLogTailLines is how much of the end of a build Pod's log
// PodLogReader reads. `rc-kube env apply` prints its result last, so the tail
// holds it even after the kubelet rotated the log of a long build.
const applyResultLogTailLines = 16

// PodLogReader opens the log of one container of a Pod.
type PodLogReader interface {
	OpenContainerLog(ctx context.Context, namespace, pod, container string) (io.ReadCloser, error)
}

// NewPodLogReader reads the end of container logs through clientset.
func NewPodLogReader(clientset kubernetes.Interface) PodLogReader {
	return clientsetPodLogs{clientset: clientset}
}

type clientsetPodLogs struct {
	clientset kubernetes.Interface
}

func (logs clientsetPodLogs) OpenContainerLog(ctx context.Context, namespace, pod, container string) (io.ReadCloser, error) {
	tail := int64(applyResultLogTailLines)

	stream, err := logs.clientset.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, TailLines: &tail}).Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("open the log of container %s of Pod %s: %w", container, pod, err)
	}

	return stream, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.Workspace{}, environmentReferenceIndex, environmentReferenceNames)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	err = mgr.GetFieldIndexer().IndexField(context.Background(), &workspacesv1alpha1.WorkspaceEnvironment{}, environmentEnvSpecSourceIndex, environmentEnvSpecSourceNames)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(environmentForProcess)).
		// A Workspace that releases a pinned revision lets it be collected.
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(environmentsForWorkspace)).
		// A change to the EnvSpec ConfigMap of spec.envSpec starts a build.
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.environmentsForEnvSpecSource)).
		Named("workspaces-workspaceenvironment").
		Complete(r)
}

func (r *WorkspaceEnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

type environmentContext = reconcilex.Context[*workspacesv1alpha1.WorkspaceEnvironment]

// Share the first target evaluation across the pass, even when a checkpoint
// refreshes the object during a configuration reload.
func withEnvironmentConfig(next reconcilex.ReconcilerFunc[*environmentContext]) reconcilex.ReconcilerFunc[*environmentContext] {
	return func(c *environmentContext) error {
		return next(&environmentContext{
			Context: context.WithValue(c.Context, environmentConfigKey{}, new(environmentResolution)),
			Scope:   c.Scope,
		})
	}
}

func (r *WorkspaceEnvironmentReconciler) getRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceEnvironment] {
	r.runnerOnce.Do(func() {
		r.runner = reconcilex.NewRunner(
			"workspaces-workspaceenvironment",
			r.kube(),
			func() *workspacesv1alpha1.WorkspaceEnvironment {
				return new(workspacesv1alpha1.WorkspaceEnvironment)
			},
			reconcilex.WithClock[*workspacesv1alpha1.WorkspaceEnvironment](reconcilerClock{
				get: func() clock.PassiveClock {
					return r.Clock
				},
			}),
			reconcilex.WithReconciler(reconcilex.Chain(
				r.stepRuntimeCheck,
				r.stepCommit,
				r.stepEditorLifecycle,
				r.stepEnvSpecBuild,
				r.stepActivation,
				r.stepCurrentVolume,
				r.stepFinalizeBound,
				r.stepDraftEditor,
			).WithHooks(withEnvironmentConfig)),
		)
	})

	return r.runner
}

func (r *WorkspaceEnvironmentReconciler) stepRuntimeCheck(ctx *environmentContext) error {
	environment := ctx.Object()
	if reason, message := r.checkEnvironmentRuntime(ctx, environment); reason != "" {
		workspaceobj.ApplyEnvironmentStatus(
			environment,
			environment.Status.CurrentRevision,
			environment.Status.CurrentImage,
			environment.Status.CurrentVolumeClaimName,
			metav1.ConditionFalse,
			reason,
			message,
			nil,
		)

		return reconcilex.Stop()
	}

	return nil
}

func (r *WorkspaceEnvironmentReconciler) stepActivation(ctx *environmentContext) error {
	return r.reconcileEnvironmentActivation(ctx, ctx.Object())
}

func (r *WorkspaceEnvironmentReconciler) stepCurrentVolume(ctx *environmentContext) error {
	log := logf.FromContext(ctx)
	environment := ctx.Object()

	revision := environment.Status.CurrentRevision
	if revision == 0 {
		revision = 1
	}

	claimName, claim, err := volumeclaim.Resolve(ctx, r.Client, environment, volumeclaim.EnvironmentCurrent, revision, environment.Status.CurrentVolumeClaimName)
	if err != nil {
		if volumeclaim.IsConflict(err) {
			workspaceobj.ApplyEnvironmentStatus(
				environment,
				revision,
				environment.Status.CurrentImage,
				environment.Status.CurrentVolumeClaimName,
				metav1.ConditionFalse,
				workspacesv1alpha1.ReasonVolumeClaimConflict,
				err.Error(),
				workspaceobj.StorageReadyCondition(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error()),
			)

			return reconcilex.Stop()
		}

		return fmt.Errorf("get WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
	}

	committedImage := environment.Status.CurrentImage
	if committedImage == "" {
		committedImage = r.environmentConfig(ctx, environment).RunnerImage().ToValue()
	}

	if claim == nil && environment.Status.CurrentVolumeClaimName != "" {
		// A recorded current PVC holds the committed revision. Recreating it
		// would silently replace committed content with an empty volume.
		message := fmt.Sprintf("Environment current PVC %s is missing; restore it or recreate the Environment", claimName)

		workspaceobj.ApplyEnvironmentStatus(
			environment,
			revision,
			committedImage,
			claimName,
			metav1.ConditionFalse,
			workspacesv1alpha1.ReasonVolumeClaimLost,
			message,
			workspaceobj.StorageReadyCondition(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, message),
		)

		return reconcilex.Stop()
	}

	if claim == nil {
		cfg := r.environmentConfig(ctx, environment)
		claim = workspaceobj.NewEnvironmentClaim(environment, claimName, "", cfg.VolumeMode().ToValue(), cfg.StorageClass().ToValue())

		err := controllerutil.SetControllerReference(environment, claim, r.Scheme)
		if err != nil {
			return fmt.Errorf("set WorkspaceEnvironment owner on PersistentVolumeClaim: %w", err)
		}

		err = r.Create(ctx, claim)
		if err != nil {
			return fmt.Errorf("create WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
		}

		log.Info("Created WorkspaceEnvironment current PersistentVolumeClaim", "name", claim.Name)

		workspaceobj.ApplyEnvironmentStatus(
			environment,
			revision,
			committedImage,
			claim.Name,
			metav1.ConditionFalse,
			"Provisioning",
			"Current volume is provisioning",
			workspaceobj.StorageReadyCondition(metav1.ConditionFalse, "Provisioning", "Current volume is provisioning"),
		)

		return reconcilex.Stop()
	}

	if !workspaceobj.EnvironmentStorageShapeMatches(claim, environment.Spec.Storage) {
		workspaceobj.ApplyEnvironmentStatus(
			environment,
			revision,
			committedImage,
			claim.Name,
			metav1.ConditionFalse,
			"VolumeClaimSpecChanged",
			"Changing committed Environment storage is not supported",
			workspaceobj.StorageReadyCondition(metav1.ConditionFalse, "VolumeClaimSpecChanged", "Changing committed Environment storage is not supported"),
		)

		return reconcilex.Stop()
	}

	if claim.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, claim)
		if failureErr != nil {
			return failureErr
		}

		if failureReason != "" {
			workspaceobj.ApplyEnvironmentStatus(
				environment,
				revision,
				committedImage,
				claim.Name,
				metav1.ConditionFalse,
				failureReason,
				failureMessage,
				workspaceobj.StorageReadyCondition(metav1.ConditionFalse, failureReason, failureMessage),
			)

			return reconcilex.Stop()
		}

		workspaceobj.ApplyEnvironmentStatus(
			environment,
			revision,
			committedImage,
			claim.Name,
			metav1.ConditionFalse,
			"Provisioning",
			"Current volume is provisioning",
			workspaceobj.StorageReadyCondition(metav1.ConditionFalse, "Provisioning", "Current volume is provisioning"),
		)

		return reconcilex.Stop()
	}

	environment.Status.CurrentRevision = revision
	environment.Status.CurrentImage = committedImage
	environment.Status.CurrentVolumeClaimName = claim.Name

	return nil
}

// apiReader returns the uncached API reader when configured, falling back to
// the cached client in unit tests that do not supply one.
func (r *WorkspaceEnvironmentReconciler) apiReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}

	return r.Client
}

// checkEnvironmentRuntime returns the reason and message that keep the
// editor and build Pods of environment from running: a platform rc cannot
// run, or no image. It returns "" when they can run.
func (r *WorkspaceEnvironmentReconciler) checkEnvironmentRuntime(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment) (string, string) {
	_, err := rcplatform.Resolve(rcplatform.Target{OS: environment.Spec.OS, Placement: rcplatform.Placement{
		NodeSelector: environment.Spec.NodeSelector, Tolerations: environment.Spec.Tolerations,
	}})
	if err != nil {
		return workspaceobj.RuntimePlatformCondition(err)
	}

	if r.environmentConfig(ctx, environment).RunnerImage().ToValue() == "" {
		return workspaceobj.ReasonImageRequired, "spec.image is empty and the controller has no runner image for this OS; set spec.image"
	}

	return "", ""
}

type environmentConfigKey struct{}

type environmentResolution struct {
	once   sync.Once
	config managerconfig.ResolvedEnvironmentConfig
}

func environmentConfig(store *managerconfig.Store, fallback managerconfig.RuntimeConfig, env *workspacesv1alpha1.WorkspaceEnvironment) managerconfig.ResolvedEnvironmentConfig {
	if snapshot := store.Current(); snapshot != nil {
		return snapshot.Resolved().ForEnvironment(env)
	}

	snapshot := managerconfig.Snapshot{Config: managerconfig.ManagerConfig{Runtime: fallback}}

	return snapshot.Resolved().ForEnvironment(env)
}

func (r *WorkspaceEnvironmentReconciler) environmentConfig(ctx context.Context, env *workspacesv1alpha1.WorkspaceEnvironment) managerconfig.ResolvedEnvironmentConfig {
	resolution, _ := ctx.Value(environmentConfigKey{}).(*environmentResolution)
	if resolution == nil {
		resolution = new(environmentResolution)
	}

	resolution.once.Do(func() {
		resolution.config = environmentConfig(r.Config, managerconfig.RuntimeConfig{
			RunnerImage:        r.RunnerImage,
			WindowsRunnerImage: r.WindowsRunnerImage,
			RCKubeImage:        r.RCKubeImage,
			EnvToolsImage:      r.EnvToolsImage,
		}, env)
	})

	return resolution.config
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

func (r *WorkspaceEnvironmentReconciler) stepFinalizeBound(ctx *environmentContext) error {
	environment := ctx.Object()
	claim, err := ctx.GetCachedOne[*corev1.PersistentVolumeClaim](types.NamespacedName{
		Name:      environment.Status.CurrentVolumeClaimName,
		Namespace: environment.Namespace,
	})
	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment current PersistentVolumeClaim: %w", err)
	}

	storageCapacity, storageResizeCond, err := r.reconcileEnvironmentStorageExpansion(ctx, environment, claim)
	if err != nil {
		return err
	}

	workspaceobj.ApplyEnvironmentStatus(
		environment,
		environment.Status.CurrentRevision,
		environment.Status.CurrentImage,
		claim.Name,
		metav1.ConditionTrue,
		"EnvironmentReady",
		"Current Environment revision is ready",
		workspaceobj.StorageReadyCondition(
			metav1.ConditionTrue,
			workspacesv1alpha1.ReasonVolumeClaimBound,
			fmt.Sprintf("Environment current PVC %s is bound", claim.Name),
		),
	)
	workspaceobj.ApplyEnvironmentStorageResizeStatus(environment, storageCapacity, storageResizeCond)

	err = r.applySystemImageCondition(ctx, environment)
	if err != nil {
		return err
	}

	_, err = r.collectEnvironmentRevisionsForObject(ctx, environment)

	return err
}

// stepDraftEditor provisions the draft PVC, namespace access RBAC, and editor
// Pod whenever at least one active WorkspaceExec targets this ready Environment.
// Draft status fields (DraftVolumeClaimName, EditorPodName, DraftReady) are
// mutated on ctx.Object() so reconcilex.Scope flushes them in one status write.
func (r *WorkspaceEnvironmentReconciler) stepDraftEditor(ctx *environmentContext) error {
	environment := ctx.Object()

	active, err := workspacemodel.NewExecStore(ctx.Kube()).HasActiveInEnvironment(ctx, environment.Namespace, environment.Name)
	if err != nil {
		return fmt.Errorf("list Environment draft processes: %w", err)
	}

	if !active {
		return nil
	}

	draftName, draft, err := volumeclaim.Resolve(
		ctx,
		r.Client,
		environment,
		volumeclaim.EnvironmentDraft,
		environment.Status.CurrentRevision+1,
		environment.Status.DraftVolumeClaimName,
	)
	if volumeclaim.IsConflict(err) {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
		return nil
	}

	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	cfg := r.environmentConfig(ctx, environment)
	if draft == nil {
		source := environment.Status.CurrentVolumeClaimName

		mode, sourceErr := cloneSourceMode(ctx, ctx.Kube().LiveReader(), environment, source)
		if rej, ok := workspaceobj.AsPlanRejection(sourceErr); ok {
			if rej.Retryable {
				workspaceobj.ApplyEnvironmentDraftCondition(environment, "Provisioning", rej.Message)
				ctx.RequeueAfter(processTargetRequeueDelay)

				return nil
			}

			workspaceobj.ApplyEnvironmentDraftCondition(environment, rej.Reason, rej.Message)

			return nil
		}

		if sourceErr != nil {
			return sourceErr
		}

		draft = workspaceobj.NewEnvironmentClaim(environment, draftName, source, mode.ToValue(), cfg.StorageClass().ToValue())

		err := controllerutil.SetControllerReference(environment, draft, r.Scheme)
		if err != nil {
			return fmt.Errorf("set WorkspaceEnvironment owner on draft PersistentVolumeClaim: %w", err)
		}

		err = r.Create(ctx, draft)
		if err != nil {
			return fmt.Errorf("create WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment draft PersistentVolumeClaim", "name", draft.Name)

		environment.Status.DraftVolumeClaimName = draft.Name
		environment.Status.EditorPodName = ""
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "Provisioning", "Environment draft volume is provisioning")

		return nil
	}

	environment.Status.DraftVolumeClaimName = draft.Name

	if !workspaceobj.EnvironmentClaimMatches(draft, environment.Spec.Storage, environment.Status.CurrentVolumeClaimName) {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "DraftVolumeMismatch", "Environment draft volume does not clone current")
		return nil
	}

	if draft.Status.Phase != corev1.ClaimBound {
		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, draft)
		if failureErr != nil {
			return failureErr
		}

		if failureReason != "" {
			workspaceobj.ApplyEnvironmentDraftCondition(environment, failureReason, failureMessage)
			return nil
		}

		workspaceobj.ApplyEnvironmentDraftCondition(environment, "Provisioning", "Environment draft volume is provisioning")

		return nil
	}

	err = ensureWorkspaceAccess(ctx, r.Client, environment.Namespace)
	if err != nil {
		return err
	}

	return r.reconcileEnvironmentEditor(ctx, environment, draft, cfg)
}

func (r *WorkspaceEnvironmentReconciler) reconcileEnvironmentEditor(
	ctx *environmentContext,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	draft *corev1.PersistentVolumeClaim,
	cfg managerconfig.ResolvedEnvironmentConfig,
) error {
	editorName := environment.Name + "-editor"
	editor := new(corev1.Pod)
	key := types.NamespacedName{
		Name:      editorName,
		Namespace: environment.Namespace,
	}

	err := r.Get(ctx, key, editor)
	if errors.IsNotFound(err) {
		editor, err = workspaceobj.NewEditorPod(environment, draft.Name, cfg.EditorImage().ToValue(), cfg.RCKubeImage().ToValue())
		if err != nil {
			return fmt.Errorf("build WorkspaceEnvironment editor Pod: %w", err)
		}

		err = controllerutil.SetControllerReference(environment, editor, r.Scheme)
		if err != nil {
			return fmt.Errorf("set WorkspaceEnvironment owner on editor Pod: %w", err)
		}

		err = r.Create(ctx, editor)
		if err != nil {
			return fmt.Errorf("create WorkspaceEnvironment editor Pod: %w", err)
		}

		logf.FromContext(ctx).Info("Created WorkspaceEnvironment editor Pod", "name", editor.Name)

		environment.Status.DraftVolumeClaimName = draft.Name
		environment.Status.EditorPodName = editor.Name
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "Starting", "Environment editor Pod is starting")

		return nil
	}

	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment editor Pod: %w", err)
	}

	if !metav1.IsControlledBy(editor, environment) {
		workspaceobj.ApplyEnvironmentDraftCondition(
			environment,
			"EditorPodConflict",
			fmt.Sprintf("Pod %s is not owned by WorkspaceEnvironment %s", editor.Name, environment.Name),
		)

		return nil
	}

	environment.Status.DraftVolumeClaimName = draft.Name
	environment.Status.EditorPodName = editor.Name

	if !editor.DeletionTimestamp.IsZero() || !conditions.IsPodReady(editor) {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "Starting", "Environment editor Pod is starting")
		return nil
	}

	meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: environment.Generation,
		Reason:             "DraftReady",
		Message:            "Environment draft editor is ready",
	})

	return nil
}

func (r *WorkspaceEnvironmentReconciler) stepEditorLifecycle(ctx *environmentContext) error {
	environment := ctx.Object()
	if environment.Status.EditorPodName == "" {
		return nil
	}

	key := types.NamespacedName{
		Name:      environment.Status.EditorPodName,
		Namespace: environment.Namespace,
	}

	editor, err := ctx.GetCachedOne[*corev1.Pod](key)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get Environment editor Pod: %w", err)
		}

		environment.Status.EditorPodName = ""
		environment.Status.AllocatedResources = nil
		meta.RemoveStatusCondition(&environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionResourcesResizing)
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "EditorStopped", "Environment draft is retained while the editor is stopped")

		return reconcilex.Stop()
	}

	expectedTopology, err := workspaceobj.EnvironmentEditorTopologyHash(environment)
	if err != nil {
		return err
	}

	replaced, err := r.reconcileEditorPodReplacement(ctx, environment, editor, expectedTopology)
	if err != nil {
		return err
	}

	if replaced {
		return reconcilex.Stop()
	}

	allocated, resizeCond, err := reconcileRuntimePodResources(ctx, r.Client, editor, environment.Spec.Resources)
	if err != nil {
		return err
	}

	workspaceobj.ApplyEnvironmentResourceResizeStatus(environment, allocated, resizeCond)

	if environment.Spec.EditorIdleTimeout == nil || environment.Spec.EditorIdleTimeout.Duration == 0 {
		return nil
	}

	processes, err := workspacemodel.NewExecStore(ctx.Kube()).ListCachedManyInEnvironment(ctx, environment.Namespace, environment.Name)
	if err != nil {
		return fmt.Errorf("list Environment editor processes: %w", err)
	}

	lastCompletion := environment.Status.LastExecutionCompletedAt.DeepCopy()

	for index := range processes {
		process := &processes[index]
		if !process.Status.Phase.Terminal() {
			return nil
		}

		if process.Status.CompletedAt != nil && (lastCompletion == nil || process.Status.CompletedAt.After(lastCompletion.Time)) {
			lastCompletion = process.Status.CompletedAt
		}
	}

	if lastCompletion == nil {
		return nil
	}

	deadline := lastCompletion.Add(environment.Spec.EditorIdleTimeout.Duration)
	now := ctx.Now()

	if now.Before(deadline) {
		ctx.RequeueAfter(deadline.Sub(now))
		return nil
	}

	err = r.Delete(ctx, editor)
	if err != nil {
		return fmt.Errorf("delete idle Environment editor Pod: %w", err)
	}

	return reconcilex.Stop()
}

func (r *WorkspaceEnvironmentReconciler) reconcileEditorPodReplacement(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	editor *corev1.Pod,
	expectedTopology string,
) (bool, error) {
	editorTopology := editor.Annotations[workspaceobj.EnvironmentEditorTopologyAnnotation]
	topologyChanged := (editorTopology != "" && editorTopology != expectedTopology) ||
		(editorTopology == "" && environment.Status.ObservedGeneration < environment.Generation)
	replaceForResources := !topologyChanged && workspaceobj.IsPodRebuildRequiredForResourcesChanges(editor, environment.Spec.Resources)

	if !topologyChanged && !replaceForResources {
		return false, nil
	}

	active, err := workspacemodel.NewExecStore(r.kube()).HasActiveInEnvironment(ctx, environment.Namespace, environment.Name)
	if err != nil {
		return false, err
	}

	if active {
		blockedMessage := "Environment editor runtime changed while processes are active"
		if replaceForResources {
			blockedMessage = "Environment editor resources changed while processes are active"
		}

		workspaceobj.ApplyEnvironmentDraftCondition(environment, "RuntimeChangeBlocked", blockedMessage)

		return true, nil
	}

	if editor.DeletionTimestamp == nil {
		err = r.Delete(ctx, editor)
		if err != nil && !errors.IsNotFound(err) {
			return false, fmt.Errorf("replace Environment editor Pod: %w", err)
		}
	}

	replacingMessage := "Environment editor Pod is restarting with updated runtime settings"
	if replaceForResources {
		replacingMessage = "Environment editor Pod is restarting with updated compute resources"
	}

	workspaceobj.ApplyEnvironmentDraftCondition(environment, "ReplacingEditor", replacingMessage)

	return true, nil
}

func (r *WorkspaceEnvironmentReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
}

func (r *WorkspaceEnvironmentReconciler) stepCommit(ctx *environmentContext) error {
	environment := ctx.Object()
	if environment.Spec.Commit <= environment.Status.CommittedRequest {
		return nil
	}

	if environment.Status.DraftVolumeClaimName == "" {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, workspacesv1alpha1.EnvironmentReasonNoDraft, "Environment has no draft to commit")
		return reconcilex.Stop()
	}

	active, err := workspacemodel.NewExecStore(ctx.Kube()).HasActiveInEnvironment(ctx, environment.Namespace, environment.Name)
	if err != nil {
		return fmt.Errorf("list Environment draft processes: %w", err)
	}

	if active {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, workspacesv1alpha1.EnvironmentReasonActiveProcesses, "Environment draft cannot commit while processes are active")
		return reconcilex.Stop()
	}
	// Stopping the editor also resets the edit session: its session file
	// lives in the editor Pod's runtime emptyDir, so the next edit session
	// records into a new file and never proposes commands this commit took.
	if environment.Status.EditorPodName != "" {
		key := types.NamespacedName{
			Name:      environment.Status.EditorPodName,
			Namespace: environment.Namespace,
		}

		editor, err := ctx.GetCachedOne[*corev1.Pod](key)
		if err != nil {
			if !errors.IsNotFound(err) {
				return fmt.Errorf("get Environment editor Pod before commit: %w", err)
			}
		} else {
			err := r.Delete(ctx, editor)
			if err != nil {
				return fmt.Errorf("delete Environment editor Pod before commit: %w", err)
			}

			workspaceobj.ApplyEnvironmentDraftCondition(environment, "StoppingEditor", "Environment editor Pod is stopping before commit")

			return reconcilex.Stop()
		}
	}

	draftKey := types.NamespacedName{
		Name:      environment.Status.DraftVolumeClaimName,
		Namespace: environment.Namespace,
	}

	draft, err := ctx.GetCachedOne[*corev1.PersistentVolumeClaim](draftKey)
	if err != nil {
		if errors.IsNotFound(err) {
			workspaceobj.ApplyEnvironmentDraftCondition(environment, workspacesv1alpha1.EnvironmentReasonDraftMissing, "Environment draft volume does not exist")
			return reconcilex.Stop()
		}

		return fmt.Errorf("get Environment draft PersistentVolumeClaim: %w", err)
	}

	err = volumeclaim.CheckOwner(draft, environment)
	if err != nil {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "VolumeClaimConflict", err.Error())
		return reconcilex.Stop()
	}

	if draft.Status.Phase != corev1.ClaimBound {
		workspaceobj.ApplyEnvironmentDraftCondition(environment, "DraftNotReady", "Environment draft volume is not bound")
		return reconcilex.Stop()
	}

	revision := environment.Status.CurrentRevision + 1

	pending, content, capturedImage, accepted, err := r.resolveCommitContent(ctx, ctx.Scope, draft.Name, revision)
	if err != nil {
		return err
	}

	if !accepted {
		return reconcilex.Stop()
	}

	current := ctx.Object()
	workspaceobj.EnsureCurrentEnvironmentRevision(current)
	revision = current.Status.CurrentRevision + 1

	content.Image = capturedImage

	entry, err := r.createEnvironmentRevision(ctx, current, revision, draft.Name, content)
	if err != nil {
		return err
	}

	entry.Image = capturedImage
	// Delete the pending commit ConfigMap before updating CommittedRequest so
	// a delete failure or crash cannot permanently strand it. If the
	// subsequent status update fails, the next reconcile recovers content
	// from the already-persisted revision ConfigMap above.
	if pending != nil {
		err := r.Delete(ctx, pending)
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete pending commit ConfigMap: %w", err)
		}
	}

	current.Status.ObservedGeneration = current.Generation
	current.Status.CurrentRevision = revision
	current.Status.CurrentImage = cmp.Or(entry.Image, r.environmentConfig(ctx, current).RunnerImage().ToValue())
	current.Status.CurrentVolumeClaimName = draft.Name
	current.Status.DraftVolumeClaimName = ""
	current.Status.EditorPodName = ""
	current.Status.CommittedRequest = current.Spec.Commit
	workspaceobj.RecordEnvironmentRevision(&current.Status, entry)
	current.Status.Activation = entry.Activation.DeepCopy()
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionReady,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: current.Generation,
		Reason:             "EnvironmentReady",
		Message:            "Committed Environment revision is ready",
	})
	meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady,
		Status:             metav1.ConditionFalse,
		ObservedGeneration: current.Generation,
		Reason:             "Committed",
		Message:            "Environment draft was promoted",
	})

	err = ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("promote Environment draft: %w", err)
	}

	logf.FromContext(ctx).Info("Promoted WorkspaceEnvironment draft", "revision", revision, "envSpecDigest", entry.EnvSpecDigest)

	// The previous current PVC stays as the volume of its revision until
	// garbage collection removes the revision.
	_, err = r.collectEnvironmentRevisionsForObject(ctx, ctx.Object())
	if err != nil {
		return err
	}

	return reconcilex.Stop()
}

// resolveCommitContent reads the EnvSpec for an in-flight commit directly from
// the API server (avoiding informer cache lag on a pending commit ConfigMap
// written just before spec.commit was incremented). Without a pending
// ConfigMap, it recovers an unrecorded revision ConfigMap from an interrupted
// promotion if present, or inherits the previous revision's EnvSpec.
func (r *WorkspaceEnvironmentReconciler) resolveCommitContent(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceEnvironment],
	draft string,
	revision int64,
) (*corev1.ConfigMap, workspaceobj.EnvironmentRevisionContent, string, bool, error) {
	current := scope.Object()
	pending := &corev1.ConfigMap{
		Name:      workspacesv1alpha1.EnvironmentPendingCommitName(current.Name),
		Namespace: current.Namespace,
	}

	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(pending), pending)
	if err == nil {
		content, capturedImage, accepted, err := r.acceptPendingCommit(ctx, scope, draft, pending)
		return pending, content, capturedImage, accepted, err
	}

	if !errors.IsNotFound(err) {
		return nil, workspaceobj.EnvironmentRevisionContent{}, "", false, fmt.Errorf("get pending commit ConfigMap: %w", err)
	}

	existingRev := new(corev1.ConfigMap)

	revErr := r.apiReader().Get(ctx, types.NamespacedName{
		Name:      workspaceobj.EnvironmentRevisionConfigMapName(current.Name, revision),
		Namespace: current.Namespace,
	}, existingRev)
	if revErr != nil {
		if !errors.IsNotFound(revErr) {
			return nil, workspaceobj.EnvironmentRevisionContent{}, "", false, fmt.Errorf("get existing revision ConfigMap: %w", revErr)
		}
	} else if metav1.IsControlledBy(existingRev, current) {
		// An earlier promotion already persisted the revision ConfigMap
		// and deleted the pending commit ConfigMap before status was updated.
		content, err := workspaceobj.DecodeEnvironmentRevisionContent(existingRev)
		return nil, content, existingRev.Annotations[environmentRevisionImageAnnotation], err == nil, err
	}

	previous := workspaceobj.FindEnvironmentRevision(current.Status, current.Status.CurrentRevision)

	content, err := r.fetchEnvironmentRevisionContent(ctx, current.Namespace, previous)
	if err != nil {
		return nil, workspaceobj.EnvironmentRevisionContent{}, "", false, err
	}

	var capturedImage string
	if previous != nil {
		capturedImage = previous.Image
	}

	return nil, content, capturedImage, true, nil
}

// acceptPendingCommit reads the EnvSpec that a commit carries in pending and
// prepares current to record it: it rejects an EnvSpec that cannot be
// honored, captures the system part of a Home environment that captures,
// and writes the EnvSpec back to spec.envSpec. It reports false while the
// commit waits for the capture or after DraftReady rejected it, and leaves
// scope refreshed otherwise, with the captured image.
func (r *WorkspaceEnvironmentReconciler) acceptPendingCommit(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceEnvironment],
	draft string,
	pending *corev1.ConfigMap,
) (workspaceobj.EnvironmentRevisionContent, string, bool, error) {
	current := scope.Object()

	content, err := workspaceobj.DecodeEnvironmentRevisionContent(pending)
	if err != nil {
		workspaceobj.ApplyEnvironmentDraftCondition(current, workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit, err.Error())
		return content, "", false, nil
	}

	if reason, message := workspaceobj.CheckEnvSpec(current, content.Spec); reason != "" {
		workspaceobj.ApplyEnvironmentDraftCondition(current, reason, "The EnvSpec cannot be committed: "+message)
		return content, "", false, nil
	}
	// A Home environment that captures gets an image for the system part
	// before the revision becomes current, as a build would.
	var capturedImage string
	if workspaceobj.EnvironmentCaptures(current) && current.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix && workspaceobj.ChangesSystem(content.Spec) {
		capturedImage, err = r.captureCommittedSystem(ctx, current, draft, content)
		if err != nil {
			return content, "", false, err
		}

		refreshErr := scope.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceEnvironment {
			return new(workspacesv1alpha1.WorkspaceEnvironment)
		})
		if refreshErr != nil {
			return content, "", false, fmt.Errorf("re-fetch WorkspaceEnvironment after capturing its system part: %w", refreshErr)
		}

		if capturedImage == "" {
			return content, "", false, nil
		}

		current = scope.Object()
	}
	// The source of spec.envSpec gets the committed EnvSpec first, so a
	// later reconcile never replays the EnvSpec the draft replaced.
	err = r.writeBackEnvSpec(ctx, current, content.EnvSpec)
	if err != nil {
		if conflict, ok := stderrors.AsType[*envSpecConflictError](err); ok {
			workspaceobj.ApplyEnvironmentDraftCondition(current, workspacesv1alpha1.EnvironmentReasonEnvSpecConflict, conflict.Error())
			return content, "", false, nil
		}

		return content, "", false, err
	}

	err = scope.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceEnvironment {
		return new(workspacesv1alpha1.WorkspaceEnvironment)
	})
	if err != nil {
		return content, "", false, fmt.Errorf("re-fetch WorkspaceEnvironment after writing its EnvSpec: %w", err)
	}

	return content, capturedImage, true, nil
}

// envSpecConflictError reports that the ConfigMap a commit would create to
// hold its EnvSpec exists and belongs to something else.
type envSpecConflictError struct {
	configMap string
}

func (e *envSpecConflictError) Error() string {
	return fmt.Sprintf("ConfigMap %s exists and is not owned by the Environment, so the committed EnvSpec is not written to it; "+
		"rename or delete it, or point spec.envSpec at it to use it", e.configMap)
}

// writeBackEnvSpec writes envSpec, which a commit accepted, into the
// ConfigMap that spec.envSpec selects. Without spec.envSpec it writes the
// owned ConfigMap EnvironmentEnvSpecName and selects it in spec.envSpec; a
// ConfigMap of that name that the environment does not own is an
// *envSpecConflictError.
func (r *WorkspaceEnvironmentReconciler) writeBackEnvSpec(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, envSpec []byte) error {
	reference := corev1.ConfigMapKeySelector{
		Name: workspacesv1alpha1.EnvironmentEnvSpecName(environment.Name),
		Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
	}
	if environment.Spec.EnvSpec != nil {
		reference = environment.Spec.EnvSpec.ConfigMapRef
	}

	configMap := &corev1.ConfigMap{Name: reference.Name, Namespace: environment.Namespace}

	if environment.Spec.EnvSpec == nil {
		existing := new(corev1.ConfigMap)

		err := r.Get(ctx, client.ObjectKeyFromObject(configMap), existing)
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("get ConfigMap %s: %w", reference.Name, err)
		}

		if err == nil && !metav1.IsControlledBy(existing, environment) {
			return &envSpecConflictError{configMap: reference.Name}
		}
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, configMap, func() error {
		if configMap.Data == nil {
			configMap.Data = make(map[string]string)
		}

		delete(configMap.BinaryData, reference.Key)

		configMap.Data[reference.Key] = string(envSpec)
		if configMap.CreationTimestamp.IsZero() {
			return controllerutil.SetControllerReference(environment, configMap, r.Scheme)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("write the committed EnvSpec to ConfigMap %s: %w", reference.Name, err)
	}

	if environment.Spec.EnvSpec != nil {
		return nil
	}

	updated := new(workspacesv1alpha1.WorkspaceEnvironment)

	err = r.Get(ctx, client.ObjectKeyFromObject(environment), updated)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before selecting its EnvSpec: %w", err)
	}

	updated.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: reference}

	err = r.Update(ctx, updated)
	if err != nil {
		return fmt.Errorf("select the committed EnvSpec ConfigMap: %w", err)
	}

	logf.FromContext(ctx).Info("Selected the committed EnvSpec ConfigMap", "configMap", reference.Name)

	return nil
}

func (r *WorkspaceEnvironmentReconciler) setEnvironmentDraftCondition(ctx context.Context, key types.NamespacedName, reason string, message string) error {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, current)
	if err != nil {
		return fmt.Errorf("re-fetch WorkspaceEnvironment before draft condition update: %w", err)
	}

	workspaceobj.ApplyEnvironmentDraftCondition(current, reason, message)

	err = r.Status().Update(ctx, current)
	if err != nil {
		return fmt.Errorf("update WorkspaceEnvironment draft condition: %w", err)
	}

	return nil
}

func (r *WorkspaceEnvironmentReconciler) reconcileEnvironmentStorageExpansion(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	claim *corev1.PersistentVolumeClaim,
) (*resource.Quantity, *metav1.Condition, error) {
	storageCapacity, storageResizeCond, err := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, environment.Spec.Storage.Size)
	if err != nil {
		return nil, nil, err
	}

	if environment.Status.DraftVolumeClaimName == "" {
		return storageCapacity, storageResizeCond, nil
	}

	draft := new(corev1.PersistentVolumeClaim)

	draftKey := types.NamespacedName{Name: environment.Status.DraftVolumeClaimName, Namespace: environment.Namespace}

	err = r.Get(ctx, draftKey, draft)
	if err != nil {
		if errors.IsNotFound(err) {
			return storageCapacity, storageResizeCond, nil
		}

		return nil, nil, fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
	}

	if draft.Status.Phase == corev1.ClaimBound {
		_, _, err := reconcilePersistentVolumeClaimSize(ctx, r.Client, draft, environment.Spec.Storage.Size)
		if err != nil {
			return nil, nil, err
		}
	}

	return storageCapacity, storageResizeCond, nil
}

func environmentsForWorkspace(_ context.Context, object client.Object) []reconcile.Request {
	return lo.Map(environmentReferenceNames(object), func(name string, _ int) reconcile.Request {
		return reconcile.Request{Name: name, Namespace: object.GetNamespace()}
	})
}

func (r *WorkspaceEnvironmentReconciler) environmentsForEnvSpecSource(ctx context.Context, object client.Object) []reconcile.Request {
	environments := new(workspacesv1alpha1.WorkspaceEnvironmentList)

	err := r.List(ctx, environments, client.InNamespace(object.GetNamespace()), client.MatchingFields{environmentEnvSpecSourceIndex: object.GetName()})
	if err != nil {
		logf.FromContext(ctx).Error(err, "Could not list WorkspaceEnvironments for EnvSpec ConfigMap", "configMap", object.GetName())
		return nil
	}

	return lo.Map(environments.Items, func(environment workspacesv1alpha1.WorkspaceEnvironment, _ int) reconcile.Request {
		return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&environment)}
	})
}

func environmentForProcess(_ context.Context, object client.Object) []reconcile.Request {
	process, ok := object.(*workspacesv1alpha1.WorkspaceExec)
	if !ok || process.Spec.TargetRef.Kind != workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment {
		return nil
	}

	return []reconcile.Request{{Name: process.Spec.TargetRef.Name, Namespace: process.Namespace}}
}

// stepEnvSpecBuild builds the EnvSpec of environment and reports Ready for an
// Environment its EnvSpec has not built yet: one without a revision, or with
// only the blank one.
func (r *WorkspaceEnvironmentReconciler) stepEnvSpecBuild(ctx *environmentContext) error {
	environment := ctx.Object()
	if environment.Spec.EnvSpec == nil {
		return nil
	}

	err := ctx.Checkpoint()
	if err != nil {
		return err
	}

	retryAfter, err := r.reconcileEnvironmentBuild(ctx, ctx.Key())
	ctx.RequeueAfter(retryAfter)

	if err != nil {
		return err
	}

	err = ctx.RefreshLive(ctx, func() *workspacesv1alpha1.WorkspaceEnvironment {
		return new(workspacesv1alpha1.WorkspaceEnvironment)
	})
	if err != nil {
		if errors.IsNotFound(err) {
			return reconcilex.Stop()
		}

		return err
	}

	environment = ctx.Object()
	// An Environment defined by an EnvSpec starts from its first build,
	// not from a blank volume. Until the next build starts, Ready repeats
	// why the first one failed.
	built := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)

	failed := built != nil && built.Status == metav1.ConditionFalse && built.Reason != reasonBuilding
	if environment.Status.CurrentVolumeClaimName == "" {
		if failed {
			workspaceobj.ApplyEnvironmentStatus(environment, 0, "", "", metav1.ConditionFalse, built.Reason, built.Message, nil)
			return reconcilex.Stop()
		}

		workspaceobj.ApplyEnvironmentStatus(
			environment,
			0,
			"",
			"",
			metav1.ConditionFalse,
			workspacesv1alpha1.EnvironmentReasonAwaitingBuild,
			"The first revision is being built from the EnvSpec",
			nil,
		)

		return reconcilex.Stop()
	}
	// The blank revision of an Environment created without an EnvSpec is
	// not what its EnvSpec declares, so it is not Ready until a build
	// succeeds.
	if workspaceobj.CurrentRevisionIsBlank(environment.Status) {
		status := environment.Status
		if failed {
			workspaceobj.ApplyEnvironmentStatus(
				environment,
				status.CurrentRevision,
				status.CurrentImage,
				status.CurrentVolumeClaimName,
				metav1.ConditionFalse,
				built.Reason,
				built.Message,
				nil,
			)

			return reconcilex.Stop()
		}

		workspaceobj.ApplyEnvironmentStatus(
			environment,
			status.CurrentRevision,
			status.CurrentImage,
			status.CurrentVolumeClaimName,
			metav1.ConditionFalse,
			workspacesv1alpha1.EnvironmentReasonAwaitingBuild,
			"The first revision of the EnvSpec is being built; the current revision is the blank one",
			nil,
		)

		return reconcilex.Stop()
	}

	return nil
}
