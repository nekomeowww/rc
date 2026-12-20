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
	"crypto/rand"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	warmPoolStateClaimed                     = "claimed"
	warmPoolTemplateHashAnnotation           = "workspaces.rc.ayaka.io/warm-pool-template-hash"
	warmPoolAdoptedTopologyPendingAnnotation = "workspaces.rc.ayaka.io/warm-pool-topology-pending"
	warmPoolTopologyPendingValue             = "pending"
)

// WorkspaceWarmPoolReconciler maintains pre-booted Linux Workspace runtime Pods
// and pre-provisioned PVCs for each WorkspaceWarmPool.
type WorkspaceWarmPoolReconciler struct {
	client.Client

	APIReader          client.Reader
	Scheme             *runtime.Scheme
	Config             *managerconfig.Store
	RolloutMetrics     *managerconfig.RolloutMetrics
	ConfigReloadEvents <-chan event.GenericEvent

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*workspacesv1alpha1.WorkspaceWarmPool]
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/finalizers,verbs=update

// Reconcile converges available warm Pods and their pre-provisioned PVCs to
// spec.replicas, recycling any idle Pods whose template hash is stale.
func (r *WorkspaceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager registers the WorkspaceWarmPoolReconciler with mgr.
func (r *WorkspaceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	if r.Config.Current() == nil {
		return stderrors.New("manager config store must be configured")
	}

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceWarmPool{}).
		Owns(&corev1.Pod{}).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			runtimeDefinitionWatchHandler(r.warmPoolsForRuntimeDefinition),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	if r.ConfigReloadEvents != nil {
		ctrlBuilder = ctrlBuilder.WatchesRawSource(source.Channel(r.ConfigReloadEvents, &handler.EnqueueRequestForObject{}))
	}

	return ctrlBuilder.
		Named("workspaces-warmpool").
		Complete(r)
}

func (r *WorkspaceWarmPoolReconciler) getRunner() *reconcilex.Runner[*workspacesv1alpha1.WorkspaceWarmPool] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(
			r.Client,
			reconcilex.WithLiveReader(r.APIReader),
			reconcilex.WithScheme(r.Scheme),
		)

		r.runner = reconcilex.NewRunner(
			"workspaces-warmpool",
			kube,
			func() *workspacesv1alpha1.WorkspaceWarmPool {
				return new(workspacesv1alpha1.WorkspaceWarmPool)
			},
			reconcilex.WithReconciler(r.reconcilePool),
			reconcilex.WithOnConditionError(func(
				scope *reconcilex.Scope[*workspacesv1alpha1.WorkspaceWarmPool],
				ce *reconcilex.ConditionError,
			) {
				pool := scope.Object()
				pool.Status.ObservedGeneration = pool.Generation
				conditions.Set(&pool.Status.Conditions, pool.Generation, "Ready", metav1.ConditionFalse, ce.Reason, ce.Message)
			}),
		)
	})

	return r.runner
}

func (r *WorkspaceWarmPoolReconciler) reconcilePool(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceWarmPool]) error {
	log := logf.FromContext(ctx)
	pool := ctx.Object()
	kube := ctx.Kube()

	cfg, err := r.resolveManagerConfig(ctx, pool)
	if err != nil {
		return err
	}

	runtimeDefs, err := listRuntimeDefinitions(ctx, kube.Client())
	if err != nil {
		return err
	}

	rtPlan, rej := workspaceobj.PlanRuntimeDefinition(cfg.RuntimeInput(runtimeDefs))

	var templateHash string
	if rej == nil {
		templateHash, err = workspaceobj.WarmPoolTemplateHash(pool, cfg, rtPlan)
		if err != nil {
			return fmt.Errorf("compute warm pool template hash: %w", err)
		}
	}

	availablePods, err := warmpods.FindManyAvailableLiveIn(ctx, pool)
	if err != nil {
		return fmt.Errorf("list warm pool Pods: %w", err)
	}

	activePods := make([]corev1.Pod, 0, len(availablePods))
	readyCount := int32(0)

	for i := range availablePods {
		pod := availablePods[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		// Recycle terminal or stale-template idle Pods without touching claimed Pods.
		// When planning fails, keep healthy idle Pods unless scale-down removes them.
		if conditions.IsPodTerminal(&pod) || (rej == nil && pod.Annotations[warmPoolTemplateHashAnnotation] != templateHash) {
			err = r.deleteWarmPodAndClaims(ctx, pool, &pod)
			if err != nil {
				return err
			}

			continue
		}

		activePods = append(activePods, pod)
		if conditions.IsPodReady(&pod) {
			readyCount++
		}
	}

	desired := max(pool.Spec.Replicas, 0)
	current := int32(len(activePods))

	if rej == nil && current < desired {
		toCreate := desired - current
		for range toCreate {
			err = r.createWarmPod(ctx, pool, cfg, templateHash, rtPlan)
			if err != nil {
				log.Error(err, "Failed to create warm pool Pod", "pool", pool.Name)
				return err
			}
		}

		current = desired
	} else if current > desired {
		excess := current - desired
		// Prefer deleting non-ready Pods first to preserve ready warm capacity.
		slices.SortFunc(activePods, func(a, b corev1.Pod) int {
			ar, br := conditions.IsPodReady(&a), conditions.IsPodReady(&b)
			if ar == br {
				return 0
			}

			if !ar && br {
				return -1
			}

			return 1
		})

		for i := range excess {
			pod := activePods[i]

			err = r.deleteWarmPodAndClaims(ctx, pool, &pod)
			if err != nil {
				return err
			}

			if conditions.IsPodReady(&pod) && readyCount > 0 {
				readyCount--
			}
		}

		current = desired
	}

	pool.Status.ObservedGeneration = pool.Generation
	pool.Status.TotalReplicas = current
	pool.Status.ReadyReplicas = readyCount

	if rej != nil {
		return reconcilex.Reject(rej.Reason, rej.Message)
	}

	readyStatus := metav1.ConditionFalse
	readyReason := "Warming"
	readyMessage := fmt.Sprintf("%d/%d warm Pods ready", readyCount, desired)

	if readyCount >= desired {
		readyStatus = metav1.ConditionTrue
		readyReason = "Ready"
	}

	conditions.Set(&pool.Status.Conditions, pool.Generation, "Ready", readyStatus, readyReason, readyMessage)

	return nil
}

func (r *WorkspaceWarmPoolReconciler) warmPoolsForRuntimeDefinition(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []reconcile.Request {
	var list workspacesv1alpha1.WorkspaceWarmPoolList

	err := r.List(ctx, &list)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list WorkspaceWarmPools for RuntimeDefinition watch")
		return nil
	}

	return lo.FilterMap(list.Items, func(pool workspacesv1alpha1.WorkspaceWarmPool, _ int) (reconcile.Request, bool) {
		if !workspaceobj.RuntimeDefinitionMatchesAnyNamespace(pool.Namespace, defs...) {
			return reconcile.Request{}, false
		}

		return reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(&pool),
		}, true
	})
}

func (r *WorkspaceWarmPoolReconciler) resolveManagerConfig(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) (workspaceobj.ReconciledManagerConfig, error) {
	snap := r.Config.Current()
	if snap == nil {
		return workspaceobj.ReconciledManagerConfig{}, stderrors.New("manager config store is not configured")
	}

	target := snap.Resolved().ForWarmPool(pool)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return workspaceobj.ReconcileHomeConfig(target, storagearchive.Config{}), nil
}

func (r *WorkspaceWarmPoolReconciler) createWarmPod(
	ctx context.Context,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	cfg workspaceobj.ReconciledManagerConfig,
	templateHash string,
	rtPlan *workspaceobj.PlannedRuntimeDefinition,
) error {
	image := cfg.RunnerImage().ToValue()

	if image == "" {
		return fmt.Errorf("warm pool %s has no image configured", pool.Name)
	}

	dockerEnabled := cfg.DockerEnabled().ToValue()
	if dockerEnabled && !cfg.Docker.IsEnabled() && !rtPlan.AllowsDockerWithoutFlag() {
		return fmt.Errorf("warm pool %s requested docker but cluster docker is disabled", pool.Name)
	}

	// NOTICE: 8 hex chars (32 bits) keeps warm Pod names short while avoiding
	// collisions at normal pool churn rates.
	podName := pool.Name + "-" + randomSuffix(8)
	homeClaimName := podName + "-home"

	dockerPodCfg, dockerPVC := workspaceobj.BuildWarmPoolDockerResources(pool, podName, cfg.Docker, dockerEnabled, rtPlan)

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS:        corev1.Linux,
		Placement: rtPlan.Placement,
	})
	if err != nil {
		return fmt.Errorf("resolve warm pool platform: %w", err)
	}

	effectiveLXCFS := ""
	if rtPlan.UseLXCFS {
		effectiveLXCFS = cfg.Effective.Runtime.LXCFSDir
	}

	podAnnotations := map[string]string{
		warmPoolTemplateHashAnnotation: templateHash,
	}
	cfg.AnnotateRollouts(podAnnotations)

	// TODO: Warm Pods do not pre-bind SPIFFE/DataPlane identities or
	// TranscriptScope because the adopting Workspace name and UID are unknown
	// at pre-warm time. Workspaces with spec.dataPlane fall back to cold start
	// until dynamic identity binding is implemented.
	pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      podName,
			Namespace: pool.Namespace,
			Labels: map[string]string{
				workspaceobj.WarmPoolNameLabel:        pool.Name,
				workspaceobj.WarmPoolStateLabel:       workspaceobj.WarmPoolStateAvailable,
				workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
			},
			Annotations: podAnnotations,
		},
		Image:             image,
		HomeClaim:         homeClaimName,
		HomeBlockVolume:   rtPlan.HomeVolume.Effective == corev1.PersistentVolumeBlock,
		Resources:         pool.Spec.Resources,
		PodLevelResources: cfg.PodLevelResources(),
		HostUsers:         rtPlan.HostUsers,
		LXCFSDir:          effectiveLXCFS,
		RCKubeImage:       cfg.RCKubeImage().ToValue(),
		Docker:            dockerPodCfg,
	})
	if err != nil {
		return fmt.Errorf("build warm pool Pod: %w", err)
	}

	homePVC := workspaceobj.BuildWarmHomePVC(pool, homeClaimName, cfg.HomeStorageClass().ToPtr(), rtPlan.HomeVolume.Effective)

	err = controllerutil.SetControllerReference(pool, homePVC, r.Scheme)
	if err != nil {
		return fmt.Errorf("set WarmPool owner on home PVC: %w", err)
	}

	err = r.Create(ctx, homePVC)
	if err != nil {
		return fmt.Errorf("create warm home PVC %s: %w", homeClaimName, err)
	}

	if dockerPVC != nil {
		err = controllerutil.SetControllerReference(pool, dockerPVC, r.Scheme)
		if err != nil {
			_ = r.Delete(ctx, homePVC)
			return fmt.Errorf("set WarmPool owner on docker PVC: %w", err)
		}

		err = r.Create(ctx, dockerPVC)
		if err != nil {
			_ = r.Delete(ctx, homePVC)
			return fmt.Errorf("create warm docker PVC %s: %w", dockerPVC.Name, err)
		}
	}

	err = controllerutil.SetControllerReference(pool, pod, r.Scheme)
	if err != nil {
		_ = r.Delete(ctx, homePVC)
		if dockerPVC != nil {
			_ = r.Delete(ctx, dockerPVC)
		}

		return fmt.Errorf("set WarmPool owner on warm Pod: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		_ = r.Delete(ctx, homePVC)
		if dockerPVC != nil {
			_ = r.Delete(ctx, dockerPVC)
		}

		return fmt.Errorf("create warm pool Pod %s: %w", podName, err)
	}

	logf.FromContext(ctx).Info("Created warm pool Pod", "pool", pool.Name, "pod", podName, "homePVC", homeClaimName)

	return nil
}

func (r *WorkspaceWarmPoolReconciler) deleteWarmPodAndClaims(
	ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceWarmPool],
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	pod *corev1.Pod,
) error {
	deleted, err := warmpods.DeleteWithRV(ctx, pod)
	if err != nil || !deleted {
		return err
	}

	// TODO: replace direct PVC teardown with homeclaims.DeleteWithRV /
	// dockerclaims.DeleteWithRV once those model packages land.
	for _, claimName := range []string{
		warmpods.HomeClaimName(pod),
		warmpods.DockerClaimName(pod),
	} {
		if claimName == "" {
			continue
		}

		pvc, err := ctx.Kube().GetOne[*corev1.PersistentVolumeClaim](ctx, types.NamespacedName{
			Namespace: pod.Namespace,
			Name:      claimName,
		})
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}

			return fmt.Errorf("get warm PVC %s before delete: %w", claimName, err)
		}

		if !metav1.IsControlledBy(pvc, pool) {
			continue
		}

		pvcRV := pvc.ResourceVersion

		_, err = ctx.Kube().DeleteOne(ctx, pvc, client.Preconditions{ResourceVersion: &pvcRV})
		if err != nil && !apierrors.IsConflict(err) {
			return fmt.Errorf("delete warm PVC %s: %w", claimName, err)
		}
	}

	return nil
}

func randomSuffix(n int) string {
	buf := make([]byte, (n+1)/2)
	_, _ = rand.Read(buf)

	return hex.EncodeToString(buf)[:n]
}
