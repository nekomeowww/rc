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
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/workspacemodel"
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
	RunnerImage        string
	LXCFSDir           string
	PodLevelResources  bool
	RCKubeImage        string
	Docker             workspaceobj.DockerConfig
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

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceWarmPool{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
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

//nolint:gocyclo,nestif // Keep capacity decisions and ordered Pod and volume writes visible together.
func (r *WorkspaceWarmPoolReconciler) reconcilePool(ctx *reconcilex.Context[*workspacesv1alpha1.WorkspaceWarmPool]) error {
	log := logf.FromContext(ctx)
	pool := ctx.Object()
	kube := ctx.Kube()

	cfg := r.resolveManagerConfig(ctx, pool)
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

	warmPoolStore := workspacemodel.NewWarmPoolStore(kube)

	availablePods, err := warmPoolStore.ListManyAvailableIn(ctx, pool)
	if err != nil {
		return fmt.Errorf("list warm pool Pods: %w", err)
	}

	var retiring []corev1.Pod

	activePods := make([]corev1.Pod, 0, len(availablePods))
	readyCount := int32(0)

	for i := range availablePods {
		pod := availablePods[i]
		if !metav1.IsControlledBy(&pod, pool) || !pod.DeletionTimestamp.IsZero() {
			continue
		}

		// Recycle terminal or stale-template idle Pods without touching claimed Pods.
		// When planning fails, keep healthy idle Pods unless scale-down removes them.
		if conditions.IsPodTerminal(&pod) || (rej == nil && pod.Annotations[warmPoolTemplateHashAnnotation] != templateHash) {
			retiring = append(retiring, pod)
			continue
		}

		activePods = append(activePods, pod)
		if conditions.IsPodReady(&pod) {
			readyCount++
		}
	}

	desired := max(pool.Spec.Replicas, 0)
	current := int32(len(activePods))

	if current > desired {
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

		retiring = append(retiring, activePods[:excess]...)
		for i := range excess {
			if conditions.IsPodReady(&activePods[i]) {
				readyCount--
			}
		}

		activePods = activePods[excess:]
		current = desired
	}
	// Adoption updates the Pod before transferring volumes. A conflict
	// invalidates this count and must stop all further scale-down.
	for i := range retiring {
		pod := &retiring[i]
		err = r.Delete(ctx, pod, client.Preconditions{ResourceVersion: &pod.ResourceVersion})
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete warm Pod %s: %w", pod.Name, err)
		}
	}
	// A failed create or delete may have reached the API. Check for
	// consumers after listing claims, including a Pod already adopted by
	// a Workspace whose PVC transfer has not finished yet.
	claims, err := kube.ListMany[*corev1.PersistentVolumeClaimList](ctx, client.InNamespace(pool.Namespace), client.MatchingLabels{
		workspaceobj.WarmPoolNameLabel:  pool.Name,
		workspaceobj.WarmPoolStateLabel: workspaceobj.WarmPoolStateAvailable,
	})
	if err != nil {
		return fmt.Errorf("list warm claims: %w", err)
	}
	// Most passes only observe intact idle pairs. A live namespace
	// list is necessary only for claims outside those pairs.
	referenced := make(map[string]bool)
	for i := range activePods {
		referenced[workspaceobj.PodHomeClaimName(&activePods[i])] = true
		referenced[workspaceobj.PodDockerClaimName(&activePods[i])] = true
	}

	unused := lo.Filter(claims.Items, func(pvc corev1.PersistentVolumeClaim, _ int) bool {
		return !referenced[pvc.Name] && pvc.DeletionTimestamp.IsZero() && metav1.IsControlledBy(&pvc, pool)
	})
	if len(unused) > 0 {
		consumers, err := kube.ListMany[*corev1.PodList](ctx, client.InNamespace(pool.Namespace))
		if err != nil {
			return fmt.Errorf("list warm volume consumers: %w", err)
		}

		inUse := make(map[string]bool)
		for i := range consumers.Items {
			for _, volume := range consumers.Items[i].Spec.Volumes {
				if volume.PersistentVolumeClaim != nil {
					inUse[volume.PersistentVolumeClaim.ClaimName] = true
				}
			}
		}

		for i := range unused {
			pvc := &unused[i]
			if inUse[pvc.Name] {
				continue
			}

			err = r.Delete(ctx, pvc, client.Preconditions{ResourceVersion: &pvc.ResourceVersion})
			if client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("delete unused warm PVC %s: %w", pvc.Name, err)
			}
		}
	}
	if rej == nil && current < desired {
		toCreate := desired - current
		image := cfg.RunnerImage().ToValue()

		if image == "" {
			return fmt.Errorf("warm pool %s has no image configured", pool.Name)
		}

		dockerEnabled := cfg.DockerEnabled().ToValue()
		if dockerEnabled && !cfg.Docker.IsEnabled() && !rtPlan.AllowsDockerWithoutFlag() {
			return fmt.Errorf("warm pool %s requested docker but cluster docker is disabled", pool.Name)
		}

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

		for range toCreate {
			// NOTICE: 8 hex chars (32 bits) keeps warm Pod names short while avoiding
			// collisions at normal pool churn rates.
			podName := pool.Name + "-" + randomSuffix(8)
			homeClaimName := podName + "-home"

			dockerPodCfg, dockerPVC := workspaceobj.BuildWarmPoolDockerResources(pool, podName, cfg.Docker, dockerEnabled, rtPlan)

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

			err = controllerutil.SetControllerReference(pool, pod, r.Scheme)
			if err != nil {
				return fmt.Errorf("set WarmPool owner on warm Pod: %w", err)
			}

			err = r.Create(ctx, homePVC)
			if err != nil {
				return fmt.Errorf("create warm home PVC %s: %w", homeClaimName, err)
			}

			if dockerPVC != nil {
				err = controllerutil.SetControllerReference(pool, dockerPVC, r.Scheme)
				if err != nil {
					return fmt.Errorf("set WarmPool owner on docker PVC: %w", err)
				}

				err = r.Create(ctx, dockerPVC)
				if err != nil {
					return fmt.Errorf("create warm docker PVC %s: %w", dockerPVC.Name, err)
				}
			}

			err = r.Create(ctx, pod)
			if err != nil {
				return fmt.Errorf("create warm pool Pod %s: %w", podName, err)
			}

			log.Info("Created warm pool Pod", "pool", pool.Name, "pod", podName, "homePVC", homeClaimName)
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

func randomSuffix(n int) string {
	buf := make([]byte, (n+1)/2)
	_, _ = rand.Read(buf)

	return hex.EncodeToString(buf)[:n]
}

func (r *WorkspaceWarmPoolReconciler) resolveManagerConfig(ctx context.Context, pool *workspacesv1alpha1.WorkspaceWarmPool) workspaceobj.ReconciledManagerConfig {
	snap := r.Config.Current()
	if snap == nil {
		target := r.Docker.StaticConfig(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{
			PodLevelResources: new(r.PodLevelResources),
			RunnerImage:       r.RunnerImage,
			RCKubeImage:       r.RCKubeImage,
			LXCFSDir:          r.LXCFSDir,
		}}).ForWarmPool(pool)

		return workspaceobj.ReconciledManagerConfig{
			ResolvedHomeConfig: target,
			Docker:             r.Docker.WithDefaults(),
		}
	}

	target := snap.Resolved().ForWarmPool(pool)
	target.Rollouts.RecordMetrics(ctx, r.RolloutMetrics)

	return workspaceobj.ReconcileHomeConfig(target, storagearchive.Config{})
}
