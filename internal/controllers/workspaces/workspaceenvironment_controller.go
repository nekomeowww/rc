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
	"slices"
	"strconv"
	"time"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/report"
	"k8s.io/apimachinery/pkg/api/equality"

	stderrors "errors"
	"fmt"
	"io"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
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
			reconcilex.WithLiveFetch[*workspacesv1alpha1.WorkspaceEnvironment](),
			reconcilex.WithReconciler(r.reconcile),
		)
	})

	return r.runner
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
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch

//nolint:gocyclo,nestif // Keep commit, replay, storage and collection writes visible in execution order.
func (r *WorkspaceEnvironmentReconciler) reconcile(ctx *environmentContext) error {
	environment := ctx.Object()
	log := logf.FromContext(ctx)
	cfg := environmentConfig(r.Config, managerconfig.RuntimeConfig{
		RunnerImage:        r.RunnerImage,
		WindowsRunnerImage: r.WindowsRunnerImage,
		RCKubeImage:        r.RCKubeImage,
		EnvToolsImage:      r.EnvToolsImage,
	}, environment)

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS: environment.Spec.OS,
		Placement: rcplatform.Placement{
			NodeSelector: environment.Spec.NodeSelector,
			Tolerations:  environment.Spec.Tolerations,
		},
	})

	var reason, message string
	if err != nil {
		reason, message = workspaceobj.RuntimePlatformCondition(err)
	} else if cfg.RunnerImage().ToValue() == "" {
		reason, message = workspaceobj.ReasonImageRequired, "spec.image is empty and the controller has no runner image for this OS; set spec.image"
	}
	if reason != "" {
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

	// Commit owns the draft until publication. A pending request takes
	// precedence over editor maintenance and replay of the EnvSpec source.
	switch {
	case environment.Spec.Commit > environment.Status.CommittedRequest:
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

			editor, err := ctx.GetOne[*corev1.Pod](key)
			if err == nil && !metav1.IsControlledBy(editor, environment) {
				return fmt.Errorf("editor Pod %s is not owned by WorkspaceEnvironment %s", editor.Name, environment.Name)
			}
			if err != nil {
				if !errors.IsNotFound(err) {
					return fmt.Errorf("get Environment editor Pod before commit: %w", err)
				}
			} else {
				err := r.Delete(ctx, editor, client.Preconditions{UID: &editor.UID})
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

		draft, err := ctx.GetOne[*corev1.PersistentVolumeClaim](draftKey)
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

		current := environment

		var (
			content       workspaceobj.EnvironmentRevisionContent
			capturedImage string
		)
		// The pending ConfigMap can be newer than the cached commit request.
		pending := &corev1.ConfigMap{
			Name:      workspacesv1alpha1.EnvironmentPendingCommitName(current.Name),
			Namespace: current.Namespace,
		}

		err = r.apiReader().Get(ctx, client.ObjectKeyFromObject(pending), pending)
		if err == nil {
			content, err = workspaceobj.DecodeEnvironmentRevisionContent(pending)
			if err != nil {
				workspaceobj.ApplyEnvironmentDraftCondition(current, workspacesv1alpha1.EnvironmentReasonInvalidPendingCommit, err.Error())
				return reconcilex.Stop()
			}

			if reason, message := workspaceobj.CheckEnvSpec(current, content.Spec); reason != "" {
				workspaceobj.ApplyEnvironmentDraftCondition(current, reason, "The EnvSpec cannot be committed: "+message)
				return reconcilex.Stop()
			}
			// A Home environment that captures gets an image for the system part
			// before the revision becomes current, as a build would.
			if workspaceobj.EnvironmentCaptures(current) && current.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix && workspaceobj.ChangesSystem(content.Spec) {
				key := client.ObjectKeyFromObject(environment)
				request := strconv.FormatInt(environment.Spec.Commit, 10)
				digest := content.Digest()
				pod := new(corev1.Pod)

				err := r.apiReader().Get(ctx, types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}, pod)
				if err == nil && !metav1.IsControlledBy(pod, environment) {
					return fmt.Errorf("build Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, environment.Name)
				}

				switch {
				case err == nil && (pod.Annotations[environmentCommitAnnotation] != request || pod.Annotations[environmentBuildDigestAnnotation] != digest):
					// The kept Pod of an earlier build or capture makes room.
					err := client.IgnoreNotFound(r.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}))
					if err != nil {
						return fmt.Errorf("delete outdated build Pod: %w", err)
					}

					staleClaim, err := r.unpublishedBuildClaim(ctx, environment, pod)
					if err != nil {
						return err
					} else if staleClaim != nil {
						err = client.IgnoreNotFound(r.Delete(ctx, staleClaim, client.Preconditions{UID: &staleClaim.UID}))
						if err != nil {
							return err
						}
					}

					return r.setEnvironmentDraftCondition(ctx, key, reasonCapturingSystem, "Replacing the earlier build Pod before capturing the system part")
				case errors.IsNotFound(err):
					apply, build := workspaceobj.NewEnvironmentBuildConfigs(environment, content.Spec, platform)
					// The draft already holds everything but the system part.
					apply.EnvSpec = &envspec.EnvSpec{
						SchemaVersion: content.Spec.SchemaVersion,
						Platform:      content.Spec.Platform,
						Base:          content.Spec.Base,
					}

					err = r.writeEnvironmentBuildConfigMap(ctx, environment, apply, build)
					if err != nil {
						return err
					}

					pod, err = r.createEnvironmentBuildPod(ctx, environment, platform, cfg, build, draft.Name, map[string]string{
						environmentBuildDigestAnnotation: digest,
						environmentCommitAnnotation:      request,
					})
					if err != nil {
						return err
					}

					logf.FromContext(ctx).Info("Created WorkspaceEnvironment capture Pod for a commit", "name", pod.Name, "commit", request)
				case err != nil:
					return fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
				}

				build := &workspacesv1alpha1.EnvironmentBuildStatus{
					PodName:       pod.Name,
					BuildKey:      digest,
					EnvSpecDigest: digest,
					Phase:         workspacesv1alpha1.EnvironmentBuildPhasePending,
				}
				switch pod.Status.Phase {
				case corev1.PodSucceeded:
					result, err := workspaceobj.DecodeEnvironmentBuildResult(pod)
					if err == nil && (result.Capture == nil || result.Capture.ResolvedEnv == nil || result.Capture.ResolvedEnv.Image == "") {
						err = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
					}

					if err != nil {
						return r.setEnvironmentDraftCondition(ctx, key, reasonCaptureFailed, "The capture of the system part failed: "+err.Error())
					}

					result.ApplyStatus(build)

					build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded

					err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionTrue, reasonBuildSucceeded, "Captured the system part of commit "+request)
					if err != nil {
						return err
					}

					capturedImage = result.Capture.ResolvedEnv.Image
				case corev1.PodFailed:
					result, _ := workspaceobj.DecodeEnvironmentBuildResult(pod)
					result.ApplyStatus(build)
					build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

					message := "The capture of the system part failed in Pod " + pod.Name
					if detail := cmp.Or(result.FailedStepMessage(), result.ErrorMessage()); detail != "" {
						message += ": " + detail
					}

					err := r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, message)
					if err != nil {
						return err
					}

					return r.setEnvironmentDraftCondition(ctx, key, reasonCaptureFailed, message+"; commit again to retry")

				default:
					if pod.Status.Phase == corev1.PodRunning {
						build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
					}

					err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuilding, "Capturing the system part of commit "+request+" in Pod "+pod.Name)
					if err != nil {
						return err
					}

					return r.setEnvironmentDraftCondition(ctx, key, reasonCapturingSystem, "Capturing the system part into an image in Pod "+pod.Name+" before the revision becomes current")

				}
			}
			// The source of spec.envSpec gets the committed EnvSpec first, so a
			// later reconcile never replays the EnvSpec the draft replaced.
			reference := corev1.ConfigMapKeySelector{
				Name: workspacesv1alpha1.EnvironmentEnvSpecName(environment.Name),
				Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
			}
			if environment.Spec.EnvSpec != nil {
				reference = environment.Spec.EnvSpec.ConfigMapRef
			}

			err = r.writeBackEnvSpec(ctx, current, reference, content.EnvSpec)
			if err != nil {
				if conflict, ok := stderrors.AsType[*envSpecConflictError](err); ok {
					workspaceobj.ApplyEnvironmentDraftCondition(current, workspacesv1alpha1.EnvironmentReasonEnvSpecConflict, conflict.Error())
					return reconcilex.Stop()
				}

				return err
			}
			if current.Spec.EnvSpec == nil {
				updated := new(workspacesv1alpha1.WorkspaceEnvironment)

				err = r.apiReader().Get(ctx, client.ObjectKeyFromObject(environment), updated)
				if err != nil {
					return fmt.Errorf("re-fetch WorkspaceEnvironment before selecting its EnvSpec: %w", err)
				}

				// Never attach this request's source to a replacement or a newer commit.
				if updated.UID != environment.UID || updated.Generation != environment.Generation || updated.Spec.Commit != environment.Spec.Commit || !updated.DeletionTimestamp.IsZero() {
					return reconcilex.RequeueAfter(workspaceDependencyRequeue)
				}

				updated.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{ConfigMapRef: reference}

				err = r.Update(ctx, updated)
				if err != nil {
					return fmt.Errorf("select the committed EnvSpec ConfigMap: %w", err)
				}

				current = updated

				logf.FromContext(ctx).Info("Selected the committed EnvSpec ConfigMap", "configMap", reference.Name)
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

			fresh := ctx.Object()
			if fresh.UID != current.UID || fresh.Generation != current.Generation || fresh.Spec.Commit != environment.Spec.Commit ||
				fresh.Status.CurrentRevision != environment.Status.CurrentRevision || fresh.Status.DraftVolumeClaimName != draft.Name || !fresh.DeletionTimestamp.IsZero() {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}

			current = fresh
		} else {
			pending = nil
			if !errors.IsNotFound(err) {
				return fmt.Errorf("get pending commit ConfigMap: %w", err)
			}

			existingRev := new(corev1.ConfigMap)

			revErr := r.apiReader().Get(ctx, types.NamespacedName{
				Name:      workspaceobj.EnvironmentRevisionConfigMapName(current.Name, revision),
				Namespace: current.Namespace,
			}, existingRev)

			if revErr != nil && !errors.IsNotFound(revErr) {
				return fmt.Errorf("get existing revision ConfigMap: %w", revErr)
			}
			if revErr == nil && metav1.IsControlledBy(existingRev, current) {
				// An earlier promotion already persisted the revision ConfigMap
				// and deleted the pending commit ConfigMap before status was updated.
				content, err = workspaceobj.DecodeEnvironmentRevisionContent(existingRev)

				capturedImage = existingRev.Annotations[environmentRevisionImageAnnotation]
			} else {
				previous := workspaceobj.FindEnvironmentRevision(current.Status, current.Status.CurrentRevision)

				content, err = r.fetchEnvironmentRevisionContent(ctx, current.Namespace, previous)
				if previous != nil {
					capturedImage = previous.Image
				}
			}
			if err != nil {
				return err
			}
		}

		workspaceobj.EnsureCurrentEnvironmentRevision(current)
		revision = current.Status.CurrentRevision + 1

		content.Image = capturedImage

		entry, desiredRevision, err := r.newEnvironmentRevision(current, revision, draft.Name, content)
		if err != nil {
			return err
		}
		if desiredRevision != nil {
			existing, err := r.revisionConfigMap(ctx, current, desiredRevision)
			if err != nil {
				return err
			}
			if existing != nil && !existing.DeletionTimestamp.IsZero() {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}
			if existing != nil && !sameRevisionContent(existing, desiredRevision) {
				// Replace stale immutable content left before the status checkpoint.
				err = r.Delete(ctx, existing, client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion})
				if client.IgnoreNotFound(err) != nil {
					return fmt.Errorf("delete stale revision ConfigMap: %w", err)
				}

				existing = nil
			}
			if existing == nil {
				err = r.Create(ctx, desiredRevision)
				if errors.IsAlreadyExists(err) {
					return reconcilex.RequeueAfter(workspaceDependencyRequeue)
				}
				if err != nil {
					return fmt.Errorf("create revision ConfigMap: %w", err)
				}
			}
		}

		entry.Image = capturedImage
		// Delete the pending commit ConfigMap before updating CommittedRequest so
		// a delete failure or crash cannot permanently strand it. If the
		// subsequent status update fails, the next reconcile recovers content
		// from the already-persisted revision ConfigMap above.
		if pending != nil {
			err := r.Delete(ctx, pending, client.Preconditions{UID: &pending.UID, ResourceVersion: &pending.ResourceVersion})
			if client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("delete pending commit ConfigMap: %w", err)
			}
		}

		current.Status.ObservedGeneration = current.Generation
		current.Status.CurrentRevision = revision
		current.Status.CurrentImage = cfg.RunnerImage().ToValue()
		current.Status.CurrentVolumeClaimName = draft.Name
		current.Status.DraftVolumeClaimName = ""
		current.Status.EditorPodName = ""
		current.Status.CommittedRequest = environment.Spec.Commit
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

		environment = ctx.Object()
	default:
		revisionBeforeBuild := environment.Status.CurrentRevision
		if environment.Status.EditorPodName != "" {
			key := types.NamespacedName{
				Name:      environment.Status.EditorPodName,
				Namespace: environment.Namespace,
			}

			editor, err := ctx.GetOne[*corev1.Pod](key)
			if err == nil && !metav1.IsControlledBy(editor, environment) {
				return fmt.Errorf("editor Pod %s is not owned by WorkspaceEnvironment %s", editor.Name, environment.Name)
			}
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

			editorTopology := editor.Annotations[workspaceobj.EnvironmentEditorTopologyAnnotation]
			topologyChanged := (editorTopology != "" && editorTopology != expectedTopology) ||
				(editorTopology == "" && environment.Status.ObservedGeneration < environment.Generation)
			replaceForResources := !topologyChanged && workspaceobj.IsPodRebuildRequiredForResourcesChanges(editor, environment.Spec.Resources)

			if topologyChanged || replaceForResources {
				active, err := workspacemodel.NewExecStore(ctx.Kube()).HasActiveInEnvironment(ctx, environment.Namespace, environment.Name)
				if err != nil {
					return err
				}

				if active {
					blockedMessage := "Environment editor runtime changed while processes are active"
					if replaceForResources {
						blockedMessage = "Environment editor resources changed while processes are active"
					}

					workspaceobj.ApplyEnvironmentDraftCondition(environment, "RuntimeChangeBlocked", blockedMessage)

					return reconcilex.Stop()
				}

				if editor.DeletionTimestamp == nil {
					err = r.Delete(ctx, editor, client.Preconditions{UID: &editor.UID})
					if err != nil && !errors.IsNotFound(err) {
						return fmt.Errorf("replace Environment editor Pod: %w", err)
					}
				}

				replacingMessage := "Environment editor Pod is restarting with updated runtime settings"
				if replaceForResources {
					replacingMessage = "Environment editor Pod is restarting with updated compute resources"
				}

				workspaceobj.ApplyEnvironmentDraftCondition(environment, "ReplacingEditor", replacingMessage)

				return reconcilex.Stop()
			}

			allocated, resizeCond, err := reconcileRuntimePodResources(ctx, r.Client, editor, environment.Spec.Resources)
			if err != nil {
				return err
			}

			workspaceobj.ApplyEnvironmentResourceResizeStatus(environment, allocated, resizeCond)

			if environment.Spec.EditorIdleTimeout != nil && environment.Spec.EditorIdleTimeout.Duration != 0 {
				processes, err := workspacemodel.NewExecStore(ctx.Kube()).ListCachedManyInEnvironment(ctx, environment.Namespace, environment.Name)
				if err != nil {
					return fmt.Errorf("list Environment editor processes: %w", err)
				}

				lastCompletion := environment.Status.LastExecutionCompletedAt.DeepCopy()

				for index := range processes {
					process := &processes[index]
					if !process.Status.Phase.Terminal() {
						lastCompletion = nil
						break
					}

					if process.Status.CompletedAt != nil && (lastCompletion == nil || process.Status.CompletedAt.After(lastCompletion.Time)) {
						lastCompletion = process.Status.CompletedAt
					}
				}

				if lastCompletion != nil {
					deadline := lastCompletion.Add(environment.Spec.EditorIdleTimeout.Duration)
					now := ctx.Now()

					if now.Before(deadline) {
						ctx.RequeueAfter(deadline.Sub(now))
					} else {
						err = r.Delete(ctx, editor, client.Preconditions{UID: &editor.UID})
						if err != nil {
							return fmt.Errorf("delete idle Environment editor Pod: %w", err)
						}

						return reconcilex.Stop()
					}
				}
			}
		}

		if environment.Spec.EnvSpec != nil {
			err = ctx.Checkpoint()
			if err != nil {
				return err
			}

			key := ctx.Key()
			reference := environment.Spec.EnvSpec.ConfigMapRef
			source := new(corev1.ConfigMap)

			err = r.apiReader().Get(ctx, types.NamespacedName{Name: reference.Name, Namespace: environment.Namespace}, source)
			if err != nil && !errors.IsNotFound(err) {
				return fmt.Errorf("get EnvSpec ConfigMap: %w", err)
			}

			data := lo.CoalesceOrEmpty(source.Data[reference.Key], string(source.BinaryData[reference.Key]))
			content := workspaceobj.EnvironmentRevisionContent{EnvSpec: []byte(data)}

			digest := content.Digest()

			current := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)
			// Even when a build waits or fails, an existing revision still needs
			// normal activation, storage maintenance and history collection.
		replay:
			switch {
			case data == "":
				message := fmt.Sprintf("ConfigMap %s has no key %s", reference.Name, reference.Key)
				err = r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionFalse, reasonEnvSpecNotFound, message)
				if err != nil {
					return err
				}

				break replay

			case current != nil && current.EnvSpecDigest == digest:
				err = r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionTrue, reasonEnvSpecCurrent, "The current revision has this EnvSpec")
				if err != nil {
					return err
				}

				break replay

			default:
				spec, err := envspec.ParseYAML(content.EnvSpec)
				if err != nil {
					build := &workspacesv1alpha1.EnvironmentBuildStatus{
						Phase:         workspacesv1alpha1.EnvironmentBuildPhaseFailed,
						BuildKey:      digest,
						EnvSpecDigest: digest,
						Request:       environment.Spec.BuildRequest,
					}
					err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonInvalidEnvSpec, err.Error())
					if err != nil {
						return err
					}

					break replay
				}

				content.Spec = spec
				if reason, message := workspaceobj.CheckEnvSpec(environment, spec); reason != "" {
					build := &workspacesv1alpha1.EnvironmentBuildStatus{
						Phase:         workspacesv1alpha1.EnvironmentBuildPhaseFailed,
						BuildKey:      digest,
						EnvSpecDigest: digest,
						Request:       environment.Spec.BuildRequest,
					}
					err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, "The EnvSpec cannot be built: "+message)
					if err != nil {
						return err
					}

					break replay
				}

				if environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix {
					spec, err = workspaceobj.PlacePrefixEnvSpec(environment.Name, spec)
					if err != nil {
						build := &workspacesv1alpha1.EnvironmentBuildStatus{
							Phase:         workspacesv1alpha1.EnvironmentBuildPhaseFailed,
							BuildKey:      digest,
							EnvSpecDigest: digest,
							Request:       environment.Spec.BuildRequest,
						}
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonOverlayOutsidePrefix, "The EnvSpec cannot be built: "+err.Error())
						if err != nil {
							return err
						}

						break replay
					}

					err = spec.Validate()
					if err != nil {
						build := &workspacesv1alpha1.EnvironmentBuildStatus{
							Phase:         workspacesv1alpha1.EnvironmentBuildPhaseFailed,
							BuildKey:      digest,
							EnvSpecDigest: digest,
							Request:       environment.Spec.BuildRequest,
						}
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonInvalidEnvSpec, err.Error())
						if err != nil {
							return err
						}

						break replay
					}
				}

				pod := new(corev1.Pod)
				podKey := types.NamespacedName{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}

				err = r.apiReader().Get(ctx, podKey, pod)
				if err == nil && !metav1.IsControlledBy(pod, environment) {
					return fmt.Errorf("build Pod %s is not owned by WorkspaceEnvironment %s", pod.Name, environment.Name)
				}
				if err != nil && !errors.IsNotFound(err) {
					return fmt.Errorf("get WorkspaceEnvironment build Pod: %w", err)
				}

				replace := err == nil && pod.Annotations[environmentBuildDigestAnnotation] != digest
				if errors.IsNotFound(err) {
					attempt := workspaceobj.NextEnvironmentBuildAttempt(environment, digest)
					// A replay starts from blank storage, so the revision holds what the
					// EnvSpec makes and nothing an earlier revision left behind.
					claimName := volumeclaim.Name(volumeclaim.EnvironmentBuild, environment.Name, environment.Status.CurrentRevision+1)
					claim := new(corev1.PersistentVolumeClaim)

					err = r.Get(ctx, types.NamespacedName{Name: claimName, Namespace: environment.Namespace}, claim)
					if err == nil {
						// What an interrupted build left must not leak into this one. The
						// claim of a recorded revision is never reused, as revisions only
						// take numbers above the current one.
						err = volumeclaim.CheckOwner(claim, environment)
						if err != nil {
							err = r.setEnvironmentBuildStatus(ctx, key, nil, metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
							if err != nil {
								return err
							}

							break replay
						}

						err = r.Delete(ctx, claim, client.Preconditions{UID: &claim.UID})
						if client.IgnoreNotFound(err) != nil {
							return fmt.Errorf("delete stale build PersistentVolumeClaim: %w", err)
						}

						break replay
					}

					if !errors.IsNotFound(err) {
						return fmt.Errorf("get build PersistentVolumeClaim: %w", err)
					}

					claim = workspaceobj.NewEnvironmentClaim(environment, claimName, "", cfg.VolumeMode().ToValue(), cfg.StorageClass().ToValue())

					claim.Annotations = map[string]string{environmentBuildDigestAnnotation: digest}

					err = controllerutil.SetControllerReference(environment, claim, r.Scheme)
					if err != nil {
						return fmt.Errorf("set WorkspaceEnvironment owner on build PersistentVolumeClaim: %w", err)
					}

					err = r.Create(ctx, claim)
					if err != nil {
						return fmt.Errorf("create build PersistentVolumeClaim: %w", err)
					}

					apply, build := workspaceobj.NewEnvironmentBuildConfigs(environment, spec, platform)

					err = r.writeEnvironmentBuildConfigMap(ctx, environment, apply, build)
					if err != nil {
						return err
					}

					pod, err = r.createEnvironmentBuildPod(ctx, environment, platform, cfg, build, claimName, map[string]string{
						environmentBuildDigestAnnotation:               digest,
						environmentBuildClaimAnnotation:                claimName,
						workspaceobj.EnvironmentBuildRequestAnnotation: strconv.FormatInt(environment.Spec.BuildRequest, 10),
						workspaceobj.EnvironmentBuildAttemptAnnotation: strconv.FormatInt(int64(attempt), 10),
					})
					if err != nil {
						return err
					}

					log.Info("Created WorkspaceEnvironment build Pod", "name", pod.Name, "envSpecDigest", digest, "capture", build != nil)

					status := &workspacesv1alpha1.EnvironmentBuildStatus{
						Phase:         workspacesv1alpha1.EnvironmentBuildPhasePending,
						PodName:       pod.Name,
						BuildKey:      digest,
						EnvSpecDigest: digest,
						Request:       environment.Spec.BuildRequest,
						Attempt:       attempt,
					}

					err = r.setEnvironmentBuildStatus(ctx, key, status, metav1.ConditionFalse, reasonBuilding, workspaceobj.BuildingMessage(environment, pod.Name))
					if err != nil {
						return err
					}

					break replay
				}

				build := environment.Status.Build.DeepCopy()
				if build == nil || build.PodName != pod.Name {
					build = &workspacesv1alpha1.EnvironmentBuildStatus{
						PodName:       pod.Name,
						BuildKey:      digest,
						EnvSpecDigest: digest,
					}
				}

				build.Request, build.Attempt = workspaceobj.EnvironmentBuildPodRequest(pod), workspaceobj.EnvironmentBuildPodAttempt(pod)

				switch {
				case replace:
					// The EnvSpec changed under a build; the next reconcile starts over
					// once the Pod is gone.

				case pod.Status.Phase == corev1.PodFailed && build.Request < environment.Spec.BuildRequest:
					// A retry of the same EnvSpec replaces the failed build.
					retry := &workspacesv1alpha1.EnvironmentBuildStatus{
						Phase:         workspacesv1alpha1.EnvironmentBuildPhasePending,
						BuildKey:      digest,
						EnvSpecDigest: digest,
						Request:       environment.Spec.BuildRequest,
						Attempt:       1,
					}

					message := fmt.Sprintf("Retrying the failed build of this EnvSpec for build request %d", environment.Spec.BuildRequest)

					err := r.setEnvironmentBuildStatus(ctx, key, retry, metav1.ConditionFalse, reasonBuilding, message)
					if err != nil {
						return err
					}

					replace = true
				case pod.Status.Phase == corev1.PodSucceeded:
					result, resultErr := workspaceobj.DecodeEnvironmentBuildResult(pod)
					if resultErr == nil && result.Apply == nil {
						resultErr = fmt.Errorf("the %s container wrote no result", rcplatform.BuildApplyContainerName)
					}

					if resultErr == nil && workspaceobj.EnvironmentBuildPodCaptures(pod) && (result.Capture == nil || result.Capture.ResolvedEnv == nil || result.Capture.ResolvedEnv.Image == "") {
						resultErr = fmt.Errorf("the %s container reported no image", rcplatform.BuildPublishContainerName)
					}

					if resultErr != nil {
						build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, resultErr.Error())
						if err != nil {
							return err
						}

						break replay
					}

					if result.ActivationInLog {
						activation, err := r.readApplyActivation(ctx, pod)
						if err != nil {
							build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed

							message := fmt.Sprintf("Pod %s built the EnvSpec, but its activation, too large for a termination log, could not be read from the end of the %s container's log: %v",
								pod.Name, rcplatform.BuildApplyContainerName, err)

							statusErr := r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, message)
							if statusErr != nil {
								return statusErr
							}

							return fmt.Errorf("read the activation of build Pod %s: %w", pod.Name, err)
						}

						result.Apply.Activation = activation
					}

					result.ApplyStatus(build)
					build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
					content.Activation = workspaceobj.NewEnvironmentActivation(result.Apply.Activation)

					current := new(workspacesv1alpha1.WorkspaceEnvironment)

					err = r.apiReader().Get(ctx, key, current)
					if err != nil {
						return fmt.Errorf("re-fetch WorkspaceEnvironment before build promotion: %w", err)
					}

					// A completed build may only advance the same Environment
					// and revision that provided its input.
					if current.UID != environment.UID || current.Generation != environment.Generation || !current.DeletionTimestamp.IsZero() ||
						current.Spec.BuildRequest != environment.Spec.BuildRequest || current.Status.CurrentRevision != environment.Status.CurrentRevision {
						return reconcilex.RequeueAfter(workspaceDependencyRequeue)
					}

					workspaceobj.EnsureCurrentEnvironmentRevision(current)
					revision := current.Status.CurrentRevision + 1

					entry, desiredRevision, err := r.newEnvironmentRevision(current, revision, pod.Annotations[environmentBuildClaimAnnotation], content)
					if err != nil {
						return err
					}
					if desiredRevision != nil {
						existing, err := r.revisionConfigMap(ctx, current, desiredRevision)
						if err != nil {
							return err
						}
						if existing != nil && !existing.DeletionTimestamp.IsZero() {
							return reconcilex.RequeueAfter(workspaceDependencyRequeue)
						}
						if existing != nil && !sameRevisionContent(existing, desiredRevision) {
							// Replace stale immutable content left before the status checkpoint.
							err = r.Delete(ctx, existing, client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion})
							if client.IgnoreNotFound(err) != nil {
								return fmt.Errorf("delete stale revision ConfigMap: %w", err)
							}

							existing = nil
						}
						if existing == nil {
							err = r.Create(ctx, desiredRevision)
							if errors.IsAlreadyExists(err) {
								return reconcilex.RequeueAfter(workspaceDependencyRequeue)
							}
							if err != nil {
								return fmt.Errorf("create revision ConfigMap: %w", err)
							}
						}
					}

					if result.Capture != nil && result.Capture.ResolvedEnv != nil {
						entry.Image = result.Capture.ResolvedEnv.Image
					}

					current.Status.ObservedGeneration = current.Generation
					current.Status.CurrentRevision = revision
					current.Status.CurrentImage = cfg.RunnerImage().ToValue()
					current.Status.CurrentVolumeClaimName = entry.VolumeClaimName
					workspaceobj.RecordEnvironmentRevision(&current.Status, entry)
					current.Status.Activation = entry.Activation.DeepCopy()
					current.Status.Build = build
					meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
						Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt,
						Status:             metav1.ConditionTrue,
						ObservedGeneration: current.Generation,
						Reason:             reasonBuildSucceeded,
						Message:            fmt.Sprintf("Revision %d was built from the EnvSpec", revision),
					})

					err = r.Status().Update(ctx, current)
					if err != nil {
						return fmt.Errorf("record built WorkspaceEnvironment revision: %w", err)
					}

					logf.FromContext(ctx).Info("Recorded built WorkspaceEnvironment revision", "revision", revision, "envSpecDigest", entry.EnvSpecDigest, "image", entry.Image)

					// The finished build Pod stays, so its logs can be read, until the
					// next build replaces it.
					configMap := &corev1.ConfigMap{Name: workspaceobj.EnvironmentBuildName(environment.Name), Namespace: environment.Namespace}

					err = r.deleteOwned(ctx, current, configMap)
					if err != nil {
						return fmt.Errorf("delete build ConfigMap: %w", err)
					}

				case pod.Status.Phase == corev1.PodFailed:
					result, decodeErr := workspaceobj.DecodeEnvironmentBuildResult(pod)
					if decodeErr != nil {
						logf.FromContext(ctx).Error(decodeErr, "Could not read the build Pod's result", "pod", pod.Name)
					}

					result.ApplyStatus(build)
					build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseFailed
					message := "The build Pod failed"
					reason := reasonBuildFailed

					switch {
					case result.Apply != nil && result.Apply.FailureReason == report.ApplyFailureReasonEmptyPrefix:
						reason = reasonEmptyPrefix
						message = "The build succeeded but " + result.Apply.Error + "; a Prefix environment keeps everything under its directory, see RC_ENV_PREFIX"
					case result.FailedStepMessage() != "":
						message = result.FailedStepMessage()
					case build.FailedStep != "":
						message = fmt.Sprintf("Step %s failed; see the logs of Pod %s", build.FailedStep, pod.Name)
					case result.ErrorMessage() != "":
						message += ": " + result.ErrorMessage()
					}

					if reason != reasonBuildFailed || !result.Transient() {
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reason, message)
						if err != nil {
							return err
						}

						break replay
					}

					attempt := workspaceobj.EnvironmentBuildPodAttempt(pod)
					if attempt >= maxEnvironmentBuildAttempts {
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, fmt.Sprintf(
							"%s; it looked transient but failed after %d attempts; rcctl env build %s --retry builds it again", message, attempt, environment.Name))
						if err != nil {
							return err
						}

						break replay
					}

					wait := workspaceobj.EnvironmentBuildRetryDelay(attempt) - time.Since(workspaceobj.EnvironmentBuildPodFinishedAt(pod))
					if wait > 0 {
						ctx.RequeueAfter(wait)
						err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuildFailed, fmt.Sprintf(
							"%s; this looks transient, so the build is retried automatically in %s (attempt %d of %d)",
							message, wait.Round(time.Second), attempt+1, maxEnvironmentBuildAttempts))
						if err != nil {
							return err
						}

						break replay
					}

					retry := &workspacesv1alpha1.EnvironmentBuildStatus{
						Phase:         workspacesv1alpha1.EnvironmentBuildPhasePending,
						BuildKey:      build.BuildKey,
						EnvSpecDigest: build.EnvSpecDigest,
						Request:       build.Request,
						Attempt:       attempt + 1,
					}

					err := r.setEnvironmentBuildStatus(ctx, key, retry, metav1.ConditionFalse, reasonBuilding, fmt.Sprintf(
						"%s; this looks transient, so the build is retried automatically (attempt %d of %d)", message, attempt+1, maxEnvironmentBuildAttempts))
					if err != nil {
						return err
					}

					replace = true
				default:
					if pod.Status.Phase == corev1.PodRunning {
						build.Phase = workspacesv1alpha1.EnvironmentBuildPhaseRunning
					} else {
						build.Phase = workspacesv1alpha1.EnvironmentBuildPhasePending
					}

					err = r.setEnvironmentBuildStatus(ctx, key, build, metav1.ConditionFalse, reasonBuilding, workspaceobj.BuildingMessage(environment, pod.Name))
					if err != nil {
						return err
					}

					break replay

				}
				if replace {
					err := client.IgnoreNotFound(r.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}))
					if err != nil {
						return fmt.Errorf("delete outdated build Pod: %w", err)
					}

					staleClaim, err := r.unpublishedBuildClaim(ctx, environment, pod)
					if err != nil {
						return err
					} else if staleClaim != nil {
						err = client.IgnoreNotFound(r.Delete(ctx, staleClaim, client.Preconditions{UID: &staleClaim.UID}))
						if err != nil {
							return err
						}
					}
				}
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
		}
		// Activation changes keep the current volume and image. Pinned
		// Workspaces continue to use the old activation.
		current := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)

		if current != nil && current.VolumeClaimName != "" {
			content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, current)
			if err != nil {
				return err
			}

			if !equality.Semantic.DeepEqual(workspaceobj.ComposeEnvironmentActivation(content.Activation, content.Spec, environment.Spec), current.Activation) {
				revision := environment.Status.CurrentRevision + 1

				entry, desiredRevision, err := r.newEnvironmentRevision(environment, revision, current.VolumeClaimName, content)
				if err != nil {
					return err
				}
				if desiredRevision != nil {
					existing, err := r.revisionConfigMap(ctx, environment, desiredRevision)
					if err != nil {
						return err
					}
					if existing != nil && !existing.DeletionTimestamp.IsZero() {
						return reconcilex.RequeueAfter(workspaceDependencyRequeue)
					}
					if existing != nil && !sameRevisionContent(existing, desiredRevision) {
						// Replace stale immutable content left before the status checkpoint.
						err = r.Delete(ctx, existing, client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion})
						if client.IgnoreNotFound(err) != nil {
							return fmt.Errorf("delete stale revision ConfigMap: %w", err)
						}

						existing = nil
					}
					if existing == nil {
						err = r.Create(ctx, desiredRevision)
						if errors.IsAlreadyExists(err) {
							return reconcilex.RequeueAfter(workspaceDependencyRequeue)
						}
						if err != nil {
							return fmt.Errorf("create revision ConfigMap: %w", err)
						}
					}
				}

				entry.Image = current.Image
				environment.Status.CurrentRevision = revision
				workspaceobj.RecordEnvironmentRevision(&environment.Status, entry)

				environment.Status.Activation = entry.Activation.DeepCopy()

				logf.FromContext(ctx).Info("Recorded WorkspaceEnvironment activation revision", "revision", revision, "volumeClaim", entry.VolumeClaimName)
			}
		}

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
			committedImage = cfg.RunnerImage().ToValue()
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
			reason, message, err := persistentVolumeClaimFailure(ctx, r.Client, claim)
			if err != nil {
				return err
			}
			if reason == "" {
				reason = "Provisioning"
				message = "Current volume is provisioning"
			}

			workspaceobj.ApplyEnvironmentStatus(environment, revision, committedImage, claim.Name, metav1.ConditionFalse, reason, message, workspaceobj.StorageReadyCondition(metav1.ConditionFalse, reason, message))
			// Publication releases the previous revision even while the
			// newly built volume waits for its first bind.
			if revisionBeforeBuild == environment.Status.CurrentRevision {
				return reconcilex.Stop()
			}

			break
		}

		environment.Status.CurrentRevision = revision
		environment.Status.CurrentImage = committedImage
		environment.Status.CurrentVolumeClaimName = claim.Name

		storageCapacity, storageResizeCond, err := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, environment.Spec.Storage.Size)
		if err != nil {
			return err
		}

		if environment.Status.DraftVolumeClaimName != "" {
			draft := new(corev1.PersistentVolumeClaim)

			draftKey := types.NamespacedName{Name: environment.Status.DraftVolumeClaimName, Namespace: environment.Namespace}

			err = r.Get(ctx, draftKey, draft)

			if err != nil && !errors.IsNotFound(err) {
				return fmt.Errorf("get WorkspaceEnvironment draft PersistentVolumeClaim: %w", err)
			}

			if err == nil && draft.Status.Phase == corev1.ClaimBound {
				_, _, err := reconcilePersistentVolumeClaimSize(ctx, r.Client, draft, environment.Spec.Storage.Size)
				if err != nil {
					return err
				}
			}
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

		// applySystemImageCondition reports SystemChangesNeedImage: True when
		// the current revision's EnvSpec changes the system of a Linux Home
		// environment and the revision has no captured image that carries those
		// changes, which Workspaces then refuse.
		entry := workspaceobj.FindEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)

		content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, entry)
		if err != nil {
			return err
		}

		var spec *envspec.EnvSpec
		if len(content.EnvSpec) > 0 {
			spec, err = envspec.ParseYAML(content.EnvSpec)
			if err != nil {
				return err
			}
		}

		condition := metav1.Condition{
			Type:               workspacesv1alpha1.WorkspaceEnvironmentConditionSystemChangesNeedImage,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: environment.Generation,
			Reason:             "NoUncapturedSystemChanges",
			Message:            "Workspaces can use the current revision: it changes no system files that an image would have to carry",
		}
		linux := environment.Spec.OS == "" || environment.Spec.OS == corev1.Linux

		home := environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix
		if linux && home && workspaceobj.ChangesSystem(spec) && entry.Image == "" {
			condition.Status = metav1.ConditionTrue
			condition.Reason = "SystemNotCaptured"
			condition.Message = "The current revision changes the system (system packages or layers) but has no captured image, and Workspaces cannot use system changes without one, so they refuse this revision; " +
				"set spec.distribution.image so the next commit or build captures the system part into an image, or remove the system part from the EnvSpec"
		}

		meta.SetStatusCondition(&environment.Status.Conditions, condition)

	}
	// Only a live Workspace list can confirm that no consumer pins a
	// candidate. Keep records until all their owned content is cleaned up.
	revisions := slices.SortedFunc(slices.Values(environment.Status.Revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
	// The blank revision holds nothing a later revision lacks, so it is
	// collected as soon as it is not current, unless a Workspace pins it.
	candidates := lo.Filter(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, index int) bool {
		return (index >= environmentRevisionsKept || workspaceobj.IsBlankEnvironmentRevision(entry)) && entry.Revision != environment.Status.CurrentRevision
	})
	if len(candidates) == 0 {
		return nil
	}

	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err = r.apiReader().List(ctx, workspaces, client.InNamespace(environment.Namespace))
	if err != nil {
		return fmt.Errorf("list Workspaces of WorkspaceEnvironment: %w", err)
	}

	pinned := make(map[int64]bool)

	for _, workspace := range workspaces.Items {
		for _, pin := range workspace.Status.Environments {
			if pin.Name == environment.Name {
				pinned[pin.Revision] = true
			}
		}
	}

	collected := lo.Filter(candidates, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool { return !pinned[entry.Revision] })
	if len(collected) == 0 {
		return nil
	}

	kept := lo.Reject(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return lo.ContainsBy(collected, func(collected workspacesv1alpha1.EnvironmentRevision) bool {
			return collected.Revision == entry.Revision
		})
	})
	keptClaims := lo.Map(kept, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) string { return entry.VolumeClaimName })
	keptClaims = append(keptClaims, environment.Status.CurrentVolumeClaimName, environment.Status.DraftVolumeClaimName)

	for _, entry := range collected {
		var objects []client.Object
		if entry.EnvSpecRef != nil {
			objects = append(objects, &corev1.ConfigMap{Name: entry.EnvSpecRef.Name, Namespace: environment.Namespace})
		}
		if entry.VolumeClaimName != "" && !lo.Contains(keptClaims, entry.VolumeClaimName) {
			objects = append(objects, &corev1.PersistentVolumeClaim{Name: entry.VolumeClaimName, Namespace: environment.Namespace})
		}

		for _, obj := range objects {
			key := client.ObjectKeyFromObject(obj)
			err := r.apiReader().Get(ctx, key, obj)
			if errors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("get revision %d %T: %w", entry.Revision, obj, err)
			}
			if !metav1.IsControlledBy(obj, environment) {
				continue
			}
			if obj.GetDeletionTimestamp().IsZero() {
				uid := obj.GetUID()
				err = r.Delete(ctx, obj, client.Preconditions{UID: &uid})
				if client.IgnoreNotFound(err) != nil {
					return fmt.Errorf("delete revision %d %T: %w", entry.Revision, obj, err)
				}
			}
			// DELETE can leave the object terminating behind another finalizer.
			// Only a live read can retire this revision's cleanup record.
			err = r.apiReader().Get(ctx, key, obj)
			if errors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("verify revision %d %T deletion: %w", entry.Revision, obj, err)
			}
			if metav1.IsControlledBy(obj, environment) {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}
		}
	}

	environment.Status.Revisions = kept

	logf.FromContext(ctx).Info("Collected WorkspaceEnvironment revisions", "revisions", lo.Map(collected, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 { return entry.Revision }))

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
func environmentConfig(store *managerconfig.Store, fallback managerconfig.RuntimeConfig, env *workspacesv1alpha1.WorkspaceEnvironment) managerconfig.ResolvedEnvironmentConfig {
	if snapshot := store.Current(); snapshot != nil {
		return snapshot.Resolved().ForEnvironment(env)
	}

	snapshot := managerconfig.Snapshot{Config: managerconfig.ManagerConfig{Runtime: fallback}}

	return snapshot.Resolved().ForEnvironment(env)
}

func (r *WorkspaceEnvironmentReconciler) kube() *reconcilex.Kube {
	return reconcilex.NewKube(
		r.Client,
		reconcilex.WithLiveReader(r.APIReader),
		reconcilex.WithScheme(r.Scheme),
	)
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

func (r *WorkspaceEnvironmentReconciler) writeBackEnvSpec(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, reference corev1.ConfigMapKeySelector, envSpec []byte) error {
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

	return nil
}
func (r *WorkspaceEnvironmentReconciler) setEnvironmentDraftCondition(ctx context.Context, key types.NamespacedName, reason string, message string) error {
	current := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.apiReader().Get(ctx, key, current)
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
