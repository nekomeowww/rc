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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/podvolume"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

const (
	warmPoolNameLabel                        = "workspaces.rc.ayaka.io/warm-pool"
	warmPoolStateLabel                       = "workspaces.rc.ayaka.io/warm-pool-state"
	warmPoolStateAvailable                   = "available"
	warmPoolStateClaimed                     = "claimed"
	warmPoolTemplateHashAnnotation           = "workspaces.rc.ayaka.io/warm-pool-template-hash"
	warmPoolAdoptedTopologyPendingAnnotation = "workspaces.rc.ayaka.io/warm-pool-topology-pending"
	warmPoolTopologyPendingValue             = "pending"
)

type warmPoolRuntimeConfig struct {
	runnerImage             string
	rcKubeImage             string
	lxcfsDir                string
	podLevelResources       bool
	homeVolumeMode          corev1.PersistentVolumeMode
	defaultHomeStorageClass string
	rolloutDecisions        map[string]string
	docker                  DockerConfig
}

// WorkspaceWarmPoolReconciler maintains pre-booted Linux Workspace runtime Pods
// and pre-provisioned PVCs for each WorkspaceWarmPool.
type WorkspaceWarmPoolReconciler struct {
	client.Client

	APIReader         client.Reader
	Scheme            *runtime.Scheme
	RunnerImage       string
	LXCFSDir          string
	PodLevelResources bool
	RCKubeImage       string
	Docker            DockerConfig
	Config            *managerconfig.Store
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/finalizers,verbs=update

// Reconcile converges available warm Pods and their pre-provisioned PVCs to
// spec.replicas, recycling any idle Pods whose template hash is stale.
func (r *WorkspaceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	pool := new(workspacesv1alpha1.WorkspaceWarmPool)

	err := r.Get(ctx, req.NamespacedName, pool)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}

	cfg := r.resolvedConfig(pool)

	templateHash, err := warmPoolTemplateHash(pool, cfg)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("compute warm pool template hash: %w", err)
	}

	podList := new(corev1.PodList)

	err = reader.List(ctx, podList,
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("list warm pool Pods: %w", err)
	}

	activePods := make([]corev1.Pod, 0, len(podList.Items))
	readyCount := int32(0)

	for i := range podList.Items {
		pod := podList.Items[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		// Recycle terminal or stale-template idle Pods without touching claimed Pods.
		if runtimePodTerminal(&pod) || pod.Annotations[warmPoolTemplateHashAnnotation] != templateHash {
			err = r.deleteWarmPodAndPVCs(ctx, pool, &pod)
			if err != nil {
				return ctrl.Result{}, err
			}

			continue
		}

		activePods = append(activePods, pod)
		if podReady(&pod) {
			readyCount++
		}
	}

	desired := max(pool.Spec.Replicas, 0)
	current := int32(len(activePods))

	if current < desired {
		toCreate := desired - current
		for range toCreate {
			err = r.createWarmPod(ctx, pool, cfg, templateHash)
			if err != nil {
				log.Error(err, "Failed to create warm pool Pod", "pool", pool.Name)
				return ctrl.Result{}, err
			}
		}

		current = desired
	} else if current > desired {
		excess := current - desired
		// Prefer deleting non-ready Pods first to preserve ready warm capacity.
		slices.SortFunc(activePods, func(a, b corev1.Pod) int {
			ar, br := podReady(&a), podReady(&b)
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

			err = r.deleteWarmPodAndPVCs(ctx, pool, &pod)
			if err != nil {
				return ctrl.Result{}, err
			}

			if podReady(&pod) && readyCount > 0 {
				readyCount--
			}
		}

		current = desired
	}

	pool.Status.ObservedGeneration = pool.Generation
	pool.Status.TotalReplicas = current
	pool.Status.ReadyReplicas = readyCount

	readyStatus := metav1.ConditionFalse
	readyReason := "Warming"
	readyMessage := fmt.Sprintf("%d/%d warm Pods ready", readyCount, desired)

	if readyCount >= desired {
		readyStatus = metav1.ConditionTrue
		readyReason = "Ready"
	}

	conditions.Set(&pool.Status.Conditions, pool.Generation, "Ready", readyStatus, readyReason, readyMessage)

	err = r.Status().Update(ctx, pool)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update WorkspaceWarmPool status: %w", err)
	}

	return ctrl.Result{}, nil
}

// SetupWithManager registers the WorkspaceWarmPoolReconciler with mgr.
func (r *WorkspaceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceWarmPool{}).
		Owns(&corev1.Pod{}).
		Named("workspaces-warmpool").
		Complete(r)
}

func (r *WorkspaceWarmPoolReconciler) deleteWarmPodAndPVCs(
	ctx context.Context,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	pod *corev1.Pod,
) error {
	// Guard deletion with ResourceVersion so a concurrently claimed Pod is never
	// deleted out from under its adopting Workspace.
	rv := pod.ResourceVersion

	err := r.Delete(ctx, pod, client.Preconditions{ResourceVersion: &rv})
	if err != nil {
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return nil
		}

		return fmt.Errorf("delete warm Pod %s: %w", pod.Name, err)
	}

	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}

	for _, claimName := range []string{podHomeClaimName(pod), podDockerClaimName(pod)} {
		if claimName == "" {
			continue
		}

		pvc := new(corev1.PersistentVolumeClaim)

		err = reader.Get(ctx, types.NamespacedName{Namespace: pod.Namespace, Name: claimName}, pvc)
		if apierrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return fmt.Errorf("get warm PVC %s before delete: %w", claimName, err)
		}

		if !metav1.IsControlledBy(pvc, pool) {
			continue
		}

		pvcRV := pvc.ResourceVersion

		err = r.Delete(ctx, pvc, client.Preconditions{ResourceVersion: &pvcRV})
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("delete warm PVC %s: %w", claimName, err)
		}
	}

	return nil
}

func (r *WorkspaceWarmPoolReconciler) resolvedConfig(pool *workspacesv1alpha1.WorkspaceWarmPool) warmPoolRuntimeConfig {
	if r.Config == nil {
		return r.staticRuntimeConfig()
	}

	snap := r.Config.Current()
	if snap == nil {
		return r.staticRuntimeConfig()
	}

	cfg := snap.Config

	var (
		homeVolumeMode   corev1.PersistentVolumeMode
		rolloutDecisions map[string]string
		wsDefaults       = cfg.Defaults.Workspace
	)

	if pool != nil {
		evalCtx := warmPoolRolloutEvalContext(
			pool,
			dockerConfigFromManagerConfig(cfg.Docker, cfg.Defaults.Workspace),
			cfg.Defaults.Workspace.RuntimeClassName,
		)
		effective, decisions := cfg.ResolveForWorkspace(evalCtx)
		cfg = effective
		rolloutDecisions = decisions.ActiveDecisions
		wsDefaults = decisions.WorkspaceDefaults

		if decisions.HomeVolumeMode.Value != "" {
			homeVolumeMode = corev1.PersistentVolumeMode(decisions.HomeVolumeMode.Value)
		}
	} else if wsDefaults.Storage != nil && wsDefaults.Storage.VolumeMode != "" {
		homeVolumeMode = corev1.PersistentVolumeMode(wsDefaults.Storage.VolumeMode)
	}

	runnerImage := cfg.Runtime.RunnerImage
	if pool == nil && wsDefaults.Image != "" {
		runnerImage = wsDefaults.Image
	}

	defaultHomeStorageClass := ""
	if wsDefaults.Storage != nil {
		defaultHomeStorageClass = wsDefaults.Storage.StorageClassName
	}

	return warmPoolRuntimeConfig{
		runnerImage:             runnerImage,
		rcKubeImage:             rcKubeImageOrDefault(cfg.Runtime.RCKubeImage),
		lxcfsDir:                cfg.Runtime.LXCFSDir,
		podLevelResources:       cfg.Runtime.PodLevelResources != nil && *cfg.Runtime.PodLevelResources,
		homeVolumeMode:          homeVolumeMode,
		defaultHomeStorageClass: defaultHomeStorageClass,
		rolloutDecisions:        rolloutDecisions,
		docker:                  dockerConfigFromManagerConfig(cfg.Docker, wsDefaults),
	}
}

func (r *WorkspaceWarmPoolReconciler) staticRuntimeConfig() warmPoolRuntimeConfig {
	return warmPoolRuntimeConfig{
		runnerImage:       r.RunnerImage,
		rcKubeImage:       rcKubeImageOrDefault(r.RCKubeImage),
		lxcfsDir:          r.LXCFSDir,
		podLevelResources: r.PodLevelResources,
		docker:            r.Docker,
	}
}

func warmPoolRolloutEvalContext(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	dockerCfg DockerConfig,
	defaultRuntimeClass string,
) managerconfig.EvalContext {
	var runtimeClass string

	switch {
	case warmPoolDockerEnabled(pool, dockerCfg) && dockerCfg.RuntimeClass != "":
		runtimeClass = dockerCfg.RuntimeClass
	case pool.Spec.RuntimeClassName != nil && *pool.Spec.RuntimeClassName != "":
		runtimeClass = *pool.Spec.RuntimeClassName
	default:
		runtimeClass = defaultRuntimeClass
	}

	return managerconfig.EvalContext{
		Namespace:    pool.Namespace,
		Name:         pool.Name,
		UID:          string(pool.UID),
		RuntimeClass: runtimeClass,
		Labels:       pool.Labels,
		Annotations:  pool.Annotations,
	}
}

func warmPoolHomeVolumeMode(pool *workspacesv1alpha1.WorkspaceWarmPool, cfg warmPoolRuntimeConfig) corev1.PersistentVolumeMode {
	if pool.Spec.Storage.VolumeMode != nil {
		return *pool.Spec.Storage.VolumeMode
	}

	if cfg.homeVolumeMode != "" {
		return cfg.homeVolumeMode
	}

	return corev1.PersistentVolumeFilesystem
}

func warmPoolHomeStorageClass(pool *workspacesv1alpha1.WorkspaceWarmPool, cfg warmPoolRuntimeConfig) string {
	if pool.Spec.Storage.StorageClassName != "" {
		return pool.Spec.Storage.StorageClassName
	}

	return cfg.defaultHomeStorageClass
}

func (r *WorkspaceWarmPoolReconciler) createWarmPod(
	ctx context.Context,
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	cfg warmPoolRuntimeConfig,
	templateHash string,
) error {
	image := pool.Spec.Image
	if image == "" {
		image = cfg.runnerImage
	}

	if image == "" {
		return fmt.Errorf("warm pool %s has no image configured", pool.Name)
	}

	dockerEnabled := warmPoolDockerEnabled(pool, cfg.docker)
	if dockerEnabled && !cfg.docker.IsEnabled() {
		return fmt.Errorf("warm pool %s requested docker but cluster docker is disabled", pool.Name)
	}

	// NOTICE: 8 hex chars (32 bits) keeps warm Pod names short while avoiding
	// collisions at normal pool churn rates.
	podName := pool.Name + "-" + randomSuffix(8)
	homeClaimName := podName + "-home"

	dockerPodCfg, dockerPVC, runtimeClassName, nodeSelector, tolerations, effectiveLXCFS := buildWarmPoolDockerPlan(
		pool,
		podName,
		cfg.lxcfsDir,
		cfg.docker,
		dockerEnabled,
	)

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS: corev1.Linux,
		Placement: rcplatform.Placement{
			NodeSelector:     nodeSelector,
			Tolerations:      tolerations,
			RuntimeClassName: runtimeClassName,
		},
	})
	if err != nil {
		return fmt.Errorf("resolve warm pool platform: %w", err)
	}

	homeBlockVolume := warmPoolHomeVolumeMode(pool, cfg) == corev1.PersistentVolumeBlock

	podAnnotations := map[string]string{
		warmPoolTemplateHashAnnotation: templateHash,
	}
	if encoded := marshalRolloutDecisions(cfg.rolloutDecisions); encoded != "" {
		podAnnotations[workspaceRolloutsAnnotation] = encoded
	}

	// TODO: Warm Pods do not pre-bind SPIFFE/DataPlane identities or
	// TranscriptScope because the adopting Workspace name and UID are unknown
	// at pre-warm time. Workspaces with spec.dataPlane fall back to cold start
	// until dynamic identity binding is implemented.
	pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      podName,
			Namespace: pool.Namespace,
			Labels: map[string]string{
				warmPoolNameLabel:  pool.Name,
				warmPoolStateLabel: warmPoolStateAvailable,
			},
			Annotations: podAnnotations,
		},
		Image:             image,
		HomeClaim:         homeClaimName,
		HomeBlockVolume:   homeBlockVolume,
		Resources:         pool.Spec.Resources,
		PodLevelResources: cfg.podLevelResources,
		LXCFSDir:          effectiveLXCFS,
		RCKubeImage:       cfg.rcKubeImage,
		Docker:            dockerPodCfg,
	})
	if err != nil {
		return fmt.Errorf("build warm pool Pod: %w", err)
	}

	homePVC := buildWarmHomePVC(pool, homeClaimName, cfg)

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

func buildWarmHomePVC(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	homeClaimName string,
	cfg warmPoolRuntimeConfig,
) *corev1.PersistentVolumeClaim {
	accessModes := pool.Spec.Storage.AccessModesOrDefault()
	volumeMode := warmPoolHomeVolumeMode(pool, cfg)

	var storageClassName *string
	if storageClass := warmPoolHomeStorageClass(pool, cfg); storageClass != "" {
		storageClassName = &storageClass
	}

	return &corev1.PersistentVolumeClaim{
		Name:      homeClaimName,
		Namespace: pool.Namespace,
		Labels: map[string]string{
			warmPoolNameLabel:  pool.Name,
			warmPoolStateLabel: warmPoolStateAvailable,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      accessModes,
			StorageClassName: storageClassName,
			VolumeMode:       &volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: pool.Spec.Storage.Size,
				},
			},
		},
	}
}

func buildWarmPoolDockerPlan(
	pool *workspacesv1alpha1.WorkspaceWarmPool,
	podName, lxcfsDir string,
	dockerCfg DockerConfig,
	dockerEnabled bool,
) (
	*rcplatform.WorkspaceDockerPodConfig,
	*corev1.PersistentVolumeClaim,
	*string,
	map[string]string,
	[]corev1.Toleration,
	string,
) {
	if !dockerEnabled {
		return nil, nil, pool.Spec.RuntimeClassName, nil, nil, lxcfsDir
	}

	dockerPodCfg := &rcplatform.WorkspaceDockerPodConfig{
		Image:          dockerCfg.EffectiveDinDImage(),
		RegistryMirror: dockerCfg.RegistryMirror,
		Lazy:           dockerCfg.Lazy,
	}

	runtimeClassName := pool.Spec.RuntimeClassName

	if dockerCfg.RuntimeClass != "" {
		rcName := dockerCfg.RuntimeClass
		runtimeClassName = &rcName
	}

	var dockerPVC *corev1.PersistentVolumeClaim

	if dockerCfg.StorageClass != "" {
		dockerClaimName := podName + "-docker"
		dockerSC := dockerCfg.StorageClass

		var volumeMode *corev1.PersistentVolumeMode

		if dockerCfg.UseBlockVolume() {
			mode := corev1.PersistentVolumeBlock
			volumeMode = &mode
		}

		dockerPVC = &corev1.PersistentVolumeClaim{
			Name:      dockerClaimName,
			Namespace: pool.Namespace,
			Labels: map[string]string{
				warmPoolNameLabel:  pool.Name,
				warmPoolStateLabel: warmPoolStateAvailable,
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: &dockerSC,
				VolumeMode:       volumeMode,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: dockerCfg.EffectiveDefaultStorage(),
					},
				},
			},
		}
		dockerPodCfg.DataClaimName = dockerClaimName
		dockerPodCfg.BlockVolume = dockerCfg.UseBlockVolume()
	}

	return dockerPodCfg, dockerPVC, runtimeClassName, dockerCfg.NodeSelector, dockerCfg.Tolerations, ""
}

func warmPoolTemplateHash(pool *workspacesv1alpha1.WorkspaceWarmPool, cfg warmPoolRuntimeConfig) (string, error) {
	image := pool.Spec.Image
	if image == "" {
		image = cfg.runnerImage
	}

	dockerEnabled := warmPoolDockerEnabled(pool, cfg.docker)

	payload := struct {
		Image             string
		Storage           workspacesv1alpha1.PersistentStorageSpec
		HomeVolumeMode    corev1.PersistentVolumeMode
		HomeStorageClass  string
		Resources         corev1.ResourceRequirements
		PodLevelResources bool
		LXCFSDir          string
		RuntimeClassName  *string
		DockerEnabled     bool
		DockerImage       string
		DockerRC          string
		DockerSC          string
		DockerStorage     string
		DockerBlock       bool
		DockerLazy        bool
		DockerMirror      string
	}{
		Image:             image,
		Storage:           pool.Spec.Storage,
		HomeVolumeMode:    warmPoolHomeVolumeMode(pool, cfg),
		HomeStorageClass:  warmPoolHomeStorageClass(pool, cfg),
		Resources:         pool.Spec.Resources,
		PodLevelResources: cfg.podLevelResources,
		LXCFSDir:          cfg.lxcfsDir,
		RuntimeClassName:  pool.Spec.RuntimeClassName,
		DockerEnabled:     dockerEnabled,
	}

	if dockerEnabled {
		defaultStorage := cfg.docker.EffectiveDefaultStorage()
		payload.LXCFSDir = ""
		payload.DockerImage = cfg.docker.EffectiveDinDImage()
		payload.DockerRC = cfg.docker.RuntimeClass
		payload.DockerSC = cfg.docker.StorageClass
		payload.DockerStorage = defaultStorage.String()
		payload.DockerBlock = cfg.docker.UseBlockVolume()
		payload.DockerLazy = cfg.docker.Lazy
		payload.DockerMirror = cfg.docker.RegistryMirror
	}

	raw, err := json.Marshal(payload) //nolint:musttag // internal deterministic template digest
	if err != nil {
		return "", fmt.Errorf("marshal warm pool template digest: %w", err)
	}

	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:8]), nil
}

func workspaceRuntimePodKey(workspace *workspacesv1alpha1.Workspace) types.NamespacedName {
	name := workspace.Status.RuntimePodName
	if name == "" {
		name = workspace.Name
	}

	return types.NamespacedName{Namespace: workspace.Namespace, Name: name}
}

func podVolumeClaimName(pod *corev1.Pod, volumeName string) string {
	for _, volume := range pod.Spec.Volumes {
		if volume.Name == volumeName && volume.PersistentVolumeClaim != nil {
			return volume.PersistentVolumeClaim.ClaimName
		}
	}

	return ""
}

func podHomeClaimName(pod *corev1.Pod) string {
	return podVolumeClaimName(pod, rcplatform.HomeVolumeName)
}

func podDockerClaimName(pod *corev1.Pod) string {
	return podVolumeClaimName(pod, rcplatform.DockerDataVolumeName)
}

func randomSuffix(n int) string {
	buf := make([]byte, (n+1)/2)
	_, _ = rand.Read(buf)

	return hex.EncodeToString(buf)[:n]
}

func warmPoolDockerEnabled(pool *workspacesv1alpha1.WorkspaceWarmPool, dockerCfg DockerConfig) bool {
	if pool.Spec.Docker != nil {
		return pool.Spec.Docker.Enabled
	}

	return dockerCfg.DefaultEnabled
}

func workspaceWarmPoolName(workspace *workspacesv1alpha1.Workspace, defaultWarmPool string) string {
	if workspace.Spec.WarmPoolRef != nil && workspace.Spec.WarmPoolRef.Name != "" {
		return workspace.Spec.WarmPoolRef.Name
	}

	return defaultWarmPool
}

// workspaceEligibleForWarmPool reports whether workspace uses only fields
// compatible with pre-warmed Pods; Workspaces needing custom init, DataPlane,
// Environments, Credentials, Services, persistent Docker volumes, or custom
// scheduling fall back to cold start.
func workspaceEligibleForWarmPool(workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace, defaultWarmPool string) bool {
	if workspaceWarmPoolName(workspace, defaultWarmPool) == "" {
		return false
	}

	if workspace.Status.RuntimePodName != "" || workspace.Status.HomeVolumeClaimName != "" {
		return false
	}

	if planDesiredState(workspace.Spec) != workspacesv1alpha1.WorkspaceDesiredStateRunning {
		return false
	}

	if resolved.runtime.OS() != corev1.Linux {
		return false
	}

	if workspace.Spec.DataPlane != nil && workspace.Spec.DataPlane.Enabled {
		return false
	}

	if workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil {
		return false
	}

	if len(workspace.Spec.Environments) > 0 || len(workspace.Spec.Services) > 0 ||
		len(workspace.Spec.ConfigMapRefs) > 0 || len(workspace.Spec.SecretRefs) > 0 ||
		len(workspace.Spec.CredentialRefs) > 0 || len(workspace.Spec.AgentCredentialRefs) > 0 ||
		len(workspace.Spec.Mounts) > 0 || workspace.Spec.Needy != nil {
		return false
	}

	if workspace.Spec.GPU != nil || workspace.Spec.ServiceAccountName != "" ||
		workspace.Spec.PriorityClassName != "" || len(workspace.Spec.NodeSelector) > 0 ||
		len(workspace.Spec.Tolerations) > 0 || workspace.Spec.Affinity != nil {
		return false
	}

	return true
}

func podHasBlockHomeVolume(pod *corev1.Pod) bool {
	mountHomeName := podvolume.BlockMount{Name: rcplatform.HomeVolumeName}.ContainerName()

	return slices.ContainsFunc(pod.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == mountHomeName
	})
}

func warmPodMatchesWorkspace(
	candidate *corev1.Pod,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	desiredResources corev1.ResourceRequirements,
	dockerCfg DockerConfig,
	homeVolumeMode corev1.PersistentVolumeMode,
) bool {
	if len(candidate.Spec.Containers) == 0 {
		return false
	}

	if resolved.image != "" && candidate.Spec.Containers[0].Image != resolved.image {
		return false
	}

	wantDocker := workspaceDockerEnabled(workspace, dockerCfg)
	hasDocker := slices.ContainsFunc(candidate.Spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == rcplatform.DockerContainerName
	})

	if wantDocker != hasDocker {
		return false
	}

	wantVolumeMode := resolved.storage.VolumeModeOrDefault()
	if resolved.storage.VolumeMode == nil && homeVolumeMode != "" {
		wantVolumeMode = homeVolumeMode
	}

	if (wantVolumeMode == corev1.PersistentVolumeBlock) != podHasBlockHomeVolume(candidate) {
		return false
	}

	// QoS class is immutable in Kubernetes; never adopt a Pod whose QoS class
	// would cause in-place pods/resize to fail permanently.
	wantQoS := podresize.ComputeContainerQoS(desiredResources)
	podQoS := candidate.Status.QOSClass

	if podQoS == "" && candidate.Spec.Resources != nil {
		podQoS = podresize.ComputeContainerQoS(*candidate.Spec.Resources)
	}

	if podQoS == "" {
		podQoS = podresize.ComputeContainerQoS(candidate.Spec.Containers[0].Resources)
	}

	if wantQoS != podQoS {
		return false
	}

	// MicroVM runtimes (such as Kata Containers) cannot resize vCPU/memory
	// in place and would immediately destroy and rebuild a mismatched Pod.
	if rcplatform.RuntimeClassRequiresPodRebuildForResize(candidate.Spec.RuntimeClassName) {
		if plan, ok := planPodResourceResize(candidate, desiredResources); ok && plan.needsResize {
			return false
		}
	}

	return true
}

// tryClaimWarmPoolPod atomically adopts a Ready, compatible Pod (and its Home
// and optional Docker PVCs) from workspace.Spec.WarmPoolRef. It is idempotent
// across partial failures (for example, if Pod adoption succeeded but status
// persistence failed on the previous attempt).
func (r *WorkspaceReconciler) tryClaimWarmPoolPod(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (bool, error) {
	mgrCfg := r.managerConfig(ctx)

	poolName := workspaceWarmPoolName(workspace, mgrCfg.defaultWarmPool)
	if !workspaceEligibleForWarmPool(workspace, resolved, mgrCfg.defaultWarmPool) {
		return false, nil
	}

	// Idempotency: if a previous attempt already adopted a warm Pod for this
	// Workspace before Status().Update succeeded, finish binding that Pod
	// rather than claiming a second one.
	existing, err := r.findAlreadyClaimedWarmPod(ctx, workspace)
	if err != nil {
		return false, err
	}

	if existing != nil {
		return r.finalizeWarmPodClaim(ctx, workspace, existing)
	}

	desiredResources := workspaceResources(workspace.Spec, resolved.gpuResources)

	candidates := new(corev1.PodList)

	err = r.APIReader.List(ctx, candidates,
		client.InNamespace(workspace.Namespace),
		client.MatchingLabels{
			warmPoolNameLabel:  poolName,
			warmPoolStateLabel: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return false, fmt.Errorf("list warm pool Pods for claim: %w", err)
	}

	for i := range candidates.Items {
		candidate := candidates.Items[i]
		if !candidate.DeletionTimestamp.IsZero() || !podReady(&candidate) {
			continue
		}

		if !warmPodMatchesWorkspace(&candidate, workspace, resolved, desiredResources, mgrCfg.docker, mgrCfg.homeVolumeMode) {
			continue
		}

		if podHomeClaimName(&candidate) == "" {
			continue
		}

		candidate.OwnerReferences = nil

		err = controllerutil.SetControllerReference(workspace, &candidate, r.Scheme)
		if err != nil {
			return false, fmt.Errorf("set Workspace owner on warm Pod %s: %w", candidate.Name, err)
		}

		if candidate.Labels == nil {
			candidate.Labels = map[string]string{}
		}

		candidate.Labels[workspaceManagedByLabel] = workspace.Name
		candidate.Labels[warmPoolStateLabel] = warmPoolStateClaimed

		if candidate.Annotations == nil {
			candidate.Annotations = map[string]string{}
		}

		candidate.Annotations[warmPoolAdoptedTopologyPendingAnnotation] = warmPoolTopologyPendingValue

		err = r.Update(ctx, &candidate)
		if err != nil {
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				continue
			}

			return false, fmt.Errorf("adopt warm Pod %s: %w", candidate.Name, err)
		}

		return r.finalizeWarmPodClaim(ctx, workspace, &candidate)
	}

	return false, nil
}

func (r *WorkspaceReconciler) findAlreadyClaimedWarmPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	claimed := new(corev1.PodList)

	err := r.APIReader.List(ctx, claimed,
		client.InNamespace(workspace.Namespace),
		client.MatchingLabels{
			workspaceManagedByLabel: workspace.Name,
			warmPoolStateLabel:      warmPoolStateClaimed,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list claimed warm Pods for Workspace %s: %w", workspace.Name, err)
	}

	for i := range claimed.Items {
		pod := &claimed.Items[i]
		if pod.DeletionTimestamp.IsZero() && metav1.IsControlledBy(pod, workspace) {
			return pod, nil
		}
	}

	return nil, nil
}

func (r *WorkspaceReconciler) finalizeWarmPodClaim(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	candidate *corev1.Pod,
) (bool, error) {
	homePVCName := podHomeClaimName(candidate)
	if homePVCName == "" {
		return false, fmt.Errorf("adopted warm Pod %s has no home PVC", candidate.Name)
	}

	for _, pvcName := range []string{homePVCName, podDockerClaimName(candidate)} {
		if pvcName == "" {
			continue
		}

		pvc := new(corev1.PersistentVolumeClaim)

		err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: workspace.Namespace, Name: pvcName}, pvc)
		if err != nil {
			return false, fmt.Errorf("get warm PVC %s during claim: %w", pvcName, err)
		}

		if !metav1.IsControlledBy(pvc, workspace) {
			pvc.OwnerReferences = nil

			err = controllerutil.SetControllerReference(workspace, pvc, r.Scheme)
			if err != nil {
				return false, fmt.Errorf("set Workspace owner on warm PVC %s: %w", pvcName, err)
			}

			if pvc.Labels == nil {
				pvc.Labels = map[string]string{}
			}

			pvc.Labels[workspaceManagedByLabel] = workspace.Name
			pvc.Labels[warmPoolStateLabel] = warmPoolStateClaimed

			err = r.Update(ctx, pvc)
			if err != nil {
				return false, fmt.Errorf("transfer ownership of warm PVC %s: %w", pvcName, err)
			}
		}
	}

	current := new(workspacesv1alpha1.Workspace)

	err := r.Get(ctx, client.ObjectKeyFromObject(workspace), current)
	if err != nil {
		return false, fmt.Errorf("re-fetch Workspace after warm Pod claim: %w", err)
	}

	current.Status.RuntimePodName = candidate.Name
	current.Status.HomeVolumeClaimName = homePVCName

	if current.Status.RuntimeImage == "" && len(candidate.Spec.Containers) > 0 {
		current.Status.RuntimeImage = candidate.Spec.Containers[0].Image
	}

	err = r.Status().Update(ctx, current)
	if err != nil {
		return false, fmt.Errorf("record claimed warm Pod on Workspace status: %w", err)
	}

	logf.FromContext(ctx).Info("Claimed warm pool Pod for Workspace",
		"workspace", workspace.Name,
		"pool", candidate.Labels[warmPoolNameLabel],
		"pod", candidate.Name,
		"homePVC", homePVCName)

	return true, nil
}
