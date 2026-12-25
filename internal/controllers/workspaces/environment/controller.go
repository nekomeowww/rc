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

// Package environmentctrl reconciles WorkspaceEnvironments: their revisions,
// builds, commits, draft editor, and history retention.
//
// Start reading at the condition set and the phase table below. Each phase
// lives in the file named after its condition, or after the housekeeping it
// does.
package environmentctrl

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	controllerName  = "workspaces-workspaceenvironment"
	environmentKind = "WorkspaceEnvironment"

	condReady                  = workspacesv1alpha1.WorkspaceEnvironmentConditionReady
	condRuntimeResolved        = workspacesv1alpha1.WorkspaceEnvironmentConditionRuntimeResolved
	condRevisionReady          = workspacesv1alpha1.WorkspaceEnvironmentConditionRevisionReady
	condStorageReady           = workspacesv1alpha1.WorkspaceEnvironmentConditionStorageReady
	condBuilt                  = workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt
	condCommitted              = workspacesv1alpha1.WorkspaceEnvironmentConditionCommitted
	condSystemChangesNeedImage = workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage
	condDraftReady             = workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady

	// reasonEnvironmentReady is the reason of Ready=True.
	reasonEnvironmentReady = "EnvironmentReady"
)

// environmentConditions is the condition vocabulary of a WorkspaceEnvironment. Ready is
// derived: it is True when the current revision can be cloned.
//
// NOTICE: StorageResizing and ResourcesResizing are retained, not declared.
// Their True means a resize is in progress and their False means it was
// refused, so neither status is healthy, and they are present only during a
// resize. The housekeeping phases ResizeStorage and ResizeEditor report them
// as status fields.
var environmentConditions = &reconcilex.ConditionSet{
	Ready:       condReady,
	ReadyReason: reasonEnvironmentReady,
	Types: []*reconcilex.ConditionType{
		{Name: condRuntimeResolved, CountsTowardReady: true},
		{Name: condRevisionReady, CountsTowardReady: true},
		{Name: condStorageReady, CountsTowardReady: true},
		{Name: condBuilt},
		{Name: condCommitted},
		// True is the warning: Workspaces refuse the current revision.
		{Name: condSystemChangesNeedImage, Polarity: reconcilex.FalseIsHealthy},
		{Name: condDraftReady},
	},
	Retained: []string{
		workspacesv1alpha1.WorkspaceEnvironmentConditionStorageResizing,
		workspacesv1alpha1.WorkspaceEnvironmentConditionResourcesResizing,
	},
}

// newPhases builds the pass of a WorkspaceEnvironment, top to bottom.
// history may be nil; see the reconciler field of the same name.
func newPhases(history workspaceobj.HistoryPruner) ([]*reconcilex.Phase[*environmentPass], error) {
	built, err := NewBuiltPhase()(NewBuiltPhaseParams{})
	if err != nil {
		return nil, err
	}

	committed, err := NewCommittedPhase()(NewCommittedPhaseParams{})
	if err != nil {
		return nil, err
	}

	revisionReady, err := NewRevisionReadyPhase()(NewRevisionReadyPhaseParams{})
	if err != nil {
		return nil, err
	}

	storageReady, err := NewStorageReadyPhase()(NewStorageReadyPhaseParams{})
	if err != nil {
		return nil, err
	}

	draftReady, err := NewDraftReadyPhase()(NewDraftReadyPhaseParams{})
	if err != nil {
		return nil, err
	}

	pruneHistory, err := NewPruneHistoryPhase()(NewPruneHistoryPhaseParams{History: history})
	if err != nil {
		return nil, err
	}

	return []*reconcilex.Phase[*environmentPass]{
		// execution_clock.go: the idle clock, status.lastExecutionCompletedAt.
		// It runs first so a pass that fails later still records it.
		{Name: "ExecutionClock", Handler: reconcilex.ActFunc[*environmentPass](recordExecutionClock)},
		// runtime_resolved.go: OS, placement, and image.
		{Owns: condRuntimeResolved, Handler: reconcilex.ObserveFunc[*environmentPass](observeRuntimeResolved)},
		// built.go: replays spec.envSpec in the build Pod and promotes the
		// result into a revision. Owns status.build (except during a commit
		// capture), the build PVC, and the build ConfigMap.
		{Owns: condBuilt, Needs: []string{condRuntimeResolved}, Handler: built},
		// committed.go: promotes the draft into a revision on spec.commit,
		// capturing its system part first when the Environment distributes an
		// image. Owns status.committedRequest, clears status.draftVolumeClaimName
		// and status.editorPodName on promotion, and status.build during a
		// capture.
		{Owns: condCommitted, Needs: []string{condRuntimeResolved}, Handler: committed},
		// revision_ready.go: an EnvSpec Environment has a built revision; records
		// an activation-only revision when spec activation fields change.
		{Owns: condRevisionReady, Handler: revisionReady},
		// storage_ready.go: the current PVC. Owns status.currentRevision,
		// status.currentImage, and status.currentVolumeClaimName for the blank
		// revision.
		{Owns: condStorageReady, Needs: []string{condRuntimeResolved}, Handler: storageReady},
		// system_changes_need_image.go: warns that Workspaces refuse the current
		// revision.
		{Owns: condSystemChangesNeedImage, Handler: reconcilex.ObserveFunc[*environmentPass](observeSystemChangesNeedImage)},
		// draft_ready.go: the draft PVC, Workspace access, and the editor Pod for
		// active processes. Owns status.draftVolumeClaimName and
		// status.editorPodName.
		{Owns: condDraftReady, Needs: []string{condStorageReady}, Handler: draftReady},
		// resize_storage.go: expands the current and draft PVCs. Owns
		// status.storageCapacity and the StorageResizing condition.
		{Name: "ResizeStorage", Needs: []string{condStorageReady}, Handler: reconcilex.ActFunc[*environmentPass](resizeStorage)},
		// resize_editor.go: resizes the editor Pod in place. Owns
		// status.allocatedResources and the ResourcesResizing condition.
		{Name: "ResizeEditor", Handler: reconcilex.ActFunc[*environmentPass](resizeEditor)},
		// stop_idle_editor.go: stops the editor after spec.editorIdleTimeout.
		{Name: "StopIdleEditor", Handler: reconcilex.ActFunc[*environmentPass](stopIdleEditor)},
		// prune_revisions.go: collects unpinned revisions beyond the newest
		// three. Owns status.revisions removals.
		{Name: "PruneRevisions", Handler: reconcilex.ActFunc[*environmentPass](pruneRevisions)},
		// prune_history.go: applies spec.executionRetention to the editor's
		// supervisor.
		{Name: "PruneHistory", Handler: pruneHistory},
	}, nil
}

// WorkspaceEnvironmentReconciler reconciles WorkspaceEnvironments.
type WorkspaceEnvironmentReconciler struct {
	client.Client

	// APIReader bypasses the informer cache. The controller reads through it
	// only right before promoting a commit. Defaults to the manager's.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// PodLogs reads the end of a build Pod's log, where `rc-kube env apply`
	// prints an activation too large for its termination log.
	PodLogs PodLogReader
	// History prunes the editor supervisor's finished process records. Nil
	// disables history retention.
	History workspaceobj.HistoryPruner
	// Config is required and supplies hot-reloaded cluster-level defaults.
	Config *managerconfig.Store
	// Clock supplies the current time for editor idle timeouts and build
	// retry backoff; defaults to clock.RealClock{}.
	Clock clock.PassiveClock

	buildOnce sync.Once
	buildErr  error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks      reconcilex.Option
	reconciler *reconcilex.Reconciler[*workspacesv1alpha1.WorkspaceEnvironment]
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

// SetupWithManager builds the phase table and registers the controller with
// the Manager. A malformed table fails here.
func (r *WorkspaceEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := r.build()
	if err != nil {
		return err
	}

	err = WorkspaceReferenceIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	err = EnvSpecSourceIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	err = ChildNameIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("index field: %w", err)
	}

	newEnvironmentList := func() client.ObjectList { return new(workspacesv1alpha1.WorkspaceEnvironmentList) }
	envSpecMapper := EnvSpecSourceIndex.EnqueueMapper(r.Client, newEnvironmentList, nil)
	childNameMapper := ChildNameIndex.EnqueueMapper(r.Client, newEnvironmentList, nil)

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceEnvironment{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.ConfigMap{}).
		// Processes start the editor, block a commit, and end the idle clock.
		Watches(&workspacesv1alpha1.WorkspaceExec{}, handler.EnqueueRequestsFromMapFunc(environmentForExec)).
		// A Workspace that releases a pinned revision lets it be collected.
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(environmentsForWorkspace)).
		// A change to the EnvSpec ConfigMap of spec.envSpec starts a build.
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(envSpecMapper)).
		// A provisioner that fails reports it in a Warning Event and leaves
		// the PVC unchanged; StorageReady and DraftReady read the Event.
		Watches(&corev1.Event{}, handler.EnqueueRequestsFromMapFunc(r.environmentForClaimEvent), builder.WithPredicates(claimWarningEvents())).
		// Deleting a foreign Pod or PVC that takes a child's name ends a
		// BuildPodConflict, EditorPodConflict, or VolumeClaimConflict. Owns
		// maps only children the Environment controls.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(childNameMapper), builder.WithPredicates(childNameDeletes())).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(childNameMapper), builder.WithPredicates(childNameDeletes())).
		Named(controllerName).
		Complete(r)
}

// Reconcile runs one pass of the phase table over the named Environment.
func (r *WorkspaceEnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return r.reconciler.Reconcile(ctx, req)
}

// build makes the Reconciler once, so its expectations and stale-read guard
// live as long as the controller. Tests that do not run a manager build it
// on their first Reconcile.
func (r *WorkspaceEnvironmentReconciler) build() error {
	r.buildOnce.Do(func() {
		if r.Config == nil || r.Config.Current() == nil {
			r.buildErr = stderrors.New("manager config store must be configured")
			return
		}

		live := r.APIReader
		if live == nil {
			live = r.Client
		}

		phases, err := newPhases(r.History)
		if err != nil {
			r.buildErr = err
			return
		}

		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(live), reconcilex.WithScheme(r.Scheme))
		r.reconciler, r.buildErr = reconcilex.New(controllerName, kube, reconcilex.NewController[*workspacesv1alpha1.WorkspaceEnvironment, *environmentPass](
			environmentConditions,
			func(env *workspacesv1alpha1.WorkspaceEnvironment) *[]metav1.Condition { return &env.Status.Conditions },
			r.newPass,
			phases,
			reconcilex.WithObservedGeneration(func(env *workspacesv1alpha1.WorkspaceEnvironment) *int64 { return &env.Status.ObservedGeneration }),
		), reconcilex.WithClock(r.Clock), r.hooks)
	})

	return r.buildErr
}

// environmentPass is the state the phases of one environmentPass share: the reconciled
// Environment and what several phases observe, read from the cache once.
type environmentPass struct {
	*reconcilex.Pass[*workspacesv1alpha1.WorkspaceEnvironment]

	cfg managerconfig.ResolvedEnvironmentConfig
	// podLogs is the reconciler's PodLogs as the pass started, or nil.
	// NOTICE: it is read per pass, not held by BuiltPhase, because PodLogs
	// is an exported field that callers, the integration tests among them,
	// replace after the first Reconcile built the phase table.
	podLogs PodLogReader
	// platform is the resolved runtime platform; it is the zero value when
	// platformErr says why the OS and placement do not resolve.
	platform    podspec.Runtime
	platformErr error
	// execs are the WorkspaceExecs that target this Environment.
	execs []workspacesv1alpha1.WorkspaceExec
	// editor is the editor Pod, or nil.
	editor *corev1.Pod
	// buildPod is the build or capture Pod, or nil.
	buildPod *corev1.Pod
	// persistedRevision is status.currentRevision as the pass read it, before
	// any phase promoted a revision in memory.
	persistedRevision int64
}

func (r *WorkspaceEnvironmentReconciler) newPass(base *reconcilex.Pass[*workspacesv1alpha1.WorkspaceEnvironment]) (*environmentPass, error) {
	snap := r.Config.Current()
	if snap == nil {
		return nil, stderrors.New("manager config store is not configured")
	}

	env := base.Object()
	pass := &environmentPass{
		Pass:              base,
		cfg:               snap.Resolved().ForEnvironment(env),
		podLogs:           r.PodLogs,
		persistedRevision: env.Status.CurrentRevision,
	}
	pass.platform, pass.platformErr = podspec.Resolve(podspec.Target{
		OS: env.Spec.OS,
		Placement: podspec.Placement{
			NodeSelector: env.Spec.NodeSelector,
			Tolerations:  env.Spec.Tolerations,
		},
	})

	execs, err := base.List[workspacesv1alpha1.WorkspaceExecList](client.InNamespace(env.Namespace), client.MatchingFields{workspaceexecs.TargetIndex: env.Name})
	if err != nil {
		return nil, err
	}

	pass.execs = lo.Filter(execs.Items, func(process workspacesv1alpha1.WorkspaceExec, _ int) bool {
		return process.Spec.TargetRef.Kind == workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment && process.Spec.TargetRef.Name == env.Name
	})

	pass.editor, err = base.Get[corev1.Pod](pass.key(environmenteditor.Name(env)))
	if err != nil {
		return nil, err
	}

	pass.buildPod, err = base.Get[corev1.Pod](pass.key(workspaceobj.EnvironmentBuildName(env.Name)))
	if err != nil {
		return nil, err
	}

	return pass, nil
}

func (pass *environmentPass) key(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: pass.Object().Namespace, Name: name}
}

// commitPending reports whether spec.commit asks for a commit that status
// has not acknowledged. While it does, the commit owns the draft, the
// editor, and the build Pod, and the next revision number.
func (pass *environmentPass) commitPending() bool {
	env := pass.Object()
	return env.Spec.Commit > env.Status.CommittedRequest
}

// activeExecs reports whether a WorkspaceExec targeting the Environment is
// not finished.
func (pass *environmentPass) activeExecs() bool {
	return workspaceexecs.HasActive(pass.execs)
}

// ownedEditor returns the editor Pod when this Environment controls it.
func (pass *environmentPass) ownedEditor() *corev1.Pod {
	if pass.editor == nil || !metav1.IsControlledBy(pass.editor, pass.Object()) {
		return nil
	}

	return pass.editor
}

// keep reports the condition condType as status has it, for a phase that
// does not act in this pass, or fallback when status has none.
func (pass *environmentPass) keep(condType string, fallback reconcilex.Observation) reconcilex.Observation {
	cond := meta.FindStatusCondition(pass.Object().Status.Conditions, condType)
	if cond == nil {
		return fallback
	}

	switch cond.Status {
	case metav1.ConditionTrue:
		return reconcilex.Healthy(cond.Reason, "%s", cond.Message)
	case metav1.ConditionFalse:
		return reconcilex.Unhealthy(cond.Reason, "%s", cond.Message)
	default:
		return reconcilex.Unknown(cond.Reason, "%s", cond.Message)
	}
}

const (
	// ReferenceIndexField indexes Workspaces by the WorkspaceEnvironments they
	// list in spec.environments or pin in status.environments.
	ReferenceIndexField = "workspaces.rc.ayaka.io/environment-references"

	envSpecSourceIndexField = "workspaces.rc.ayaka.io/envspec-configmap"

	childNameIndexField = "workspaces.rc.ayaka.io/environment-child-names"

	// applyResultLogTailLines is how much of the end of a build Pod's log
	// PodLogReader reads. `rc-kube env apply` prints its result last, so the
	// tail holds it even after the kubelet rotated the log of a long build.
	applyResultLogTailLines = 16
)

// WorkspaceReferenceIndex indexes Workspaces by the WorkspaceEnvironments they
// reference or pin.
var WorkspaceReferenceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.Workspace]{
	Field:   ReferenceIndexField,
	Extract: ExtractWorkspaceReferences,
}

// EnvSpecSourceIndex indexes WorkspaceEnvironments by their EnvSpec ConfigMap.
var EnvSpecSourceIndex = reconcilex.FieldIndex[*workspacesv1alpha1.WorkspaceEnvironment]{
	Field:   envSpecSourceIndexField,
	Extract: extractEnvSpecSources,
}

// ChildNameIndex indexes WorkspaceEnvironments by the names of the Pods and
// PVCs they create or record: a foreign object with one of these names
// blocks the Environment until it is deleted.
var ChildNameIndex = reconcilex.FieldIndex[*workspacesv1alpha1.WorkspaceEnvironment]{
	Field:   childNameIndexField,
	Extract: extractChildNames,
}

func extractChildNames(env *workspacesv1alpha1.WorkspaceEnvironment) []string {
	if env == nil {
		return nil
	}

	next := env.Status.CurrentRevision + 1

	return lo.Uniq(lo.Compact([]string{
		workspaceobj.EnvironmentBuildName(env.Name),
		environmenteditor.Name(env),
		env.Status.CurrentVolumeClaimName,
		env.Status.DraftVolumeClaimName,
		volumeclaim.Name(volumeclaim.EnvironmentCurrent, env.Name, max(env.Status.CurrentRevision, 1)),
		volumeclaim.Name(volumeclaim.EnvironmentDraft, env.Name, next),
		volumeclaim.Name(volumeclaim.EnvironmentBuild, env.Name, next),
	}))
}

// childNameDeletes passes every deletion to the child-name index, which
// wakes each WorkspaceEnvironment the deleted name blocked.
//
// NOTICE: deletions of objects that an Environment controls pass too. Owns
// wakes only their owner, and a child name that another Environment's
// object holds blocks a different Environment. The owner may be enqueued
// twice; the workqueue merges the requests.
func childNameDeletes() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		UpdateFunc:  func(event.UpdateEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
	}
}

// claimWarningEvents passes the Warning Events about a PVC.
func claimWarningEvents() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		ev, ok := obj.(*corev1.Event)

		return ok && ev.Type == corev1.EventTypeWarning && ev.InvolvedObject.Kind == "PersistentVolumeClaim"
	})
}

// environmentForClaimEvent wakes the WorkspaceEnvironment that controls the
// PVC an Event is about.
func (r *WorkspaceEnvironmentReconciler) environmentForClaimEvent(ctx context.Context, obj client.Object) []reconcile.Request {
	ev, ok := obj.(*corev1.Event)
	if !ok {
		return nil
	}

	claim := new(corev1.PersistentVolumeClaim)

	err := r.Get(ctx, client.ObjectKey{Namespace: ev.InvolvedObject.Namespace, Name: ev.InvolvedObject.Name}, claim)
	if err != nil {
		return nil
	}

	owner := metav1.GetControllerOf(claim)
	if owner == nil || owner.Kind != environmentKind || owner.APIVersion != workspacesv1alpha1.GroupVersion.String() {
		return nil
	}

	return []reconcile.Request{{Namespace: claim.Namespace, Name: owner.Name}}
}

// ExtractWorkspaceReferences extracts the unique WorkspaceEnvironment names
// listed in spec.environments or pinned in status.environments.
func ExtractWorkspaceReferences(ws *workspacesv1alpha1.Workspace) []string {
	if ws == nil {
		return nil
	}

	names := make([]string, 0, len(ws.Spec.Environments)+len(ws.Status.Environments))
	for _, entry := range ws.Spec.Environments {
		names = append(names, entry.Name)
	}

	for _, pin := range ws.Status.Environments {
		names = append(names, pin.Name)
	}

	return lo.Uniq(names)
}

func extractEnvSpecSources(env *workspacesv1alpha1.WorkspaceEnvironment) []string {
	if env == nil || env.Spec.EnvSpec == nil {
		return nil
	}

	return []string{env.Spec.EnvSpec.ConfigMapRef.Name}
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

// PodLogReader opens the log of one container of a Pod.
type PodLogReader interface {
	OpenContainerLog(ctx context.Context, namespace, pod, container string) (io.ReadCloser, error)
}

// NewPodLogReader reads the tail of container logs through clientset.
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

// deleteOwned deletes the child named name when this Environment controls
// it and it is not already being deleted.
func deleteOwned[U any, P reconcilex.Object[U]](pass *environmentPass, name string) error {
	obj, err := pass.Get[U, P](pass.key(name))
	if err != nil || obj == nil {
		return err
	}

	if !metav1.IsControlledBy(obj, pass.Object()) || !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}

	return pass.Delete(obj)
}

// createRevision creates the ConfigMap of revision, which lives on
// volumeClaimName and holds content, and returns its status.revisions entry.
// An earlier promotion that crashed before status recorded it may have left
// a ConfigMap of the same number; it is reused when it stores the same
// content and replaced otherwise.
func createRevision(pass *environmentPass, revision int64, volumeClaimName string, content workspaceobj.EnvironmentRevisionContent) (workspacesv1alpha1.EnvironmentRevision, error) {
	entry, desired, err := environmentrevision.Render(pass.Object(), revision, volumeClaimName, content)
	if err != nil || desired == nil {
		return entry, err
	}

	existing, err := pass.Get[corev1.ConfigMap](client.ObjectKeyFromObject(desired))
	if err != nil {
		return entry, err
	}

	switch {
	case existing == nil:
	case !metav1.IsControlledBy(existing, pass.Object()):
		return entry, fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, pass.Object().Name)
	case environmentrevision.SameContent(existing, desired):
		return entry, nil
	default:
		err = pass.Delete(existing)
		if err != nil {
			return entry, fmt.Errorf("delete stale revision ConfigMap: %w", err)
		}
	}

	err = pass.Create(desired)
	if err != nil {
		return entry, fmt.Errorf("create revision ConfigMap: %w", err)
	}

	return entry, nil
}

// readRevisionContent reads the content of entry from its ConfigMap. A
// revision without an EnvSpec has empty content.
func readRevisionContent(pass *environmentPass, entry *workspacesv1alpha1.EnvironmentRevision) (workspaceobj.EnvironmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return workspaceobj.EnvironmentRevisionContent{}, nil
	}

	configMap, err := pass.Get[corev1.ConfigMap](pass.key(entry.EnvSpecRef.Name))
	if err != nil {
		return workspaceobj.EnvironmentRevisionContent{}, err
	}

	if configMap == nil {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("ConfigMap %s of revision %d does not exist", entry.EnvSpecRef.Name, entry.Revision)
	}

	if !metav1.IsControlledBy(configMap, pass.Object()) {
		return workspaceobj.EnvironmentRevisionContent{}, fmt.Errorf("ConfigMap %s of revision %d is not owned by WorkspaceEnvironment %s", configMap.Name, entry.Revision, pass.Object().Name)
	}

	return workspaceobj.DecodeEnvironmentRevisionContent(configMap)
}
