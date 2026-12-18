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

package devices

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

var warmPoolDefinitionRefIndex = reconcilex.FieldIndex[*devicesv1alpha1.DeviceWarmPool]{
	Field: "spec.definitionRef.name",
	NewObj: func() *devicesv1alpha1.DeviceWarmPool {
		return new(devicesv1alpha1.DeviceWarmPool)
	},
	Extract: func(pool *devicesv1alpha1.DeviceWarmPool) []string {
		if pool.Spec.DefinitionRef.Name == "" {
			return nil
		}

		return []string{pool.Spec.DefinitionRef.Name}
	},
}

// DeviceWarmPoolReconciler maintains pre-booted, optionally paused standby
// Device Pods and 1:1 writable state PVCs for sub-second claim by new Devices.
type DeviceWarmPoolReconciler struct {
	client.Client

	APIReader   client.Reader
	Scheme      *runtime.Scheme
	Recorder    events.EventRecorder
	Config      *managerconfig.Store
	RCKubeImage string

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*devicesv1alpha1.DeviceWarmPool]
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/finalizers,verbs=update
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete

// Reconcile maintains spec.replicas unclaimed warm Pods matching the current
// DeviceDefinition digest and rolls over stale or terminal standby Pods.
func (r *DeviceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.getRunner().Reconcile(ctx, req)
}

// SetupWithManager registers DeviceWarmPoolReconciler with the manager.
func (r *DeviceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := warmPoolDefinitionRefIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("register DeviceWarmPool definitionRef index: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceWarmPool{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Owns(&resourcev1.ResourceClaimTemplate{}).
		Watches(
			&devicesv1alpha1.DeviceDefinition{},
			handler.EnqueueRequestsFromMapFunc(
				warmPoolDefinitionRefIndex.EnqueueMapper(
					mgr.GetClient(),
					func() client.ObjectList {
						return new(devicesv1alpha1.DeviceWarmPoolList)
					},
					nil,
				),
			),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Named("devicewarmpool").
		Complete(r)
}

func (r *DeviceWarmPoolReconciler) getRunner() *reconcilex.Runner[*devicesv1alpha1.DeviceWarmPool] {
	r.runnerOnce.Do(func() {
		kube := reconcilex.NewKube(
			r.Client,
			reconcilex.WithLiveReader(r.APIReader),
			reconcilex.WithScheme(r.Scheme),
		)

		r.runner = reconcilex.NewRunner(
			"devicewarmpool",
			kube,
			func() *devicesv1alpha1.DeviceWarmPool {
				return new(devicesv1alpha1.DeviceWarmPool)
			},
			reconcilex.WithEventRecorder[*devicesv1alpha1.DeviceWarmPool](r.Recorder),
			reconcilex.WithSteps(
				reconcilex.StepFunc("reconcile-pool", r.reconcilePool),
			),
			reconcilex.WithOnConditionError(func(
				scope *reconcilex.Scope[*devicesv1alpha1.DeviceWarmPool],
				ce *reconcilex.ConditionError,
			) {
				pool := scope.Object()
				pool.Status.ObservedGeneration = scope.Generation()
				conditions.Set(
					&pool.Status.Conditions,
					scope.Generation(),
					devicesv1alpha1.DeviceConditionReady,
					metav1.ConditionFalse,
					ce.Reason,
					ce.Message,
				)
			}),
		)
	})

	return r.runner
}

func (r *DeviceWarmPoolReconciler) reconcilePool(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.DeviceWarmPool],
) error {
	logger := log.FromContext(ctx)
	pool := scope.Object()
	kube := scope.Kube()
	store := newWarmPoolStore(kube)

	pool.Status.ObservedGeneration = scope.Generation()

	def, err := kube.GetCachedOne[*devicesv1alpha1.DeviceDefinition](ctx, types.NamespacedName{
		Name: pool.Spec.DefinitionRef.Name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return reconcilex.PermanentRejection(
				reasonDefinitionNotFound,
				fmt.Sprintf("DeviceDefinition %q not found", pool.Spec.DefinitionRef.Name),
			)
		}

		return fmt.Errorf("get DeviceDefinition %s: %w", pool.Spec.DefinitionRef.Name, err)
	}

	var gpuCfg *managerconfig.GPUConfig

	rcKubeImage := r.RCKubeImage

	if r.Config != nil {
		if snap := r.Config.Current(); snap != nil {
			gpuCfg = &snap.Config.GPU
			if snap.Config.Runtime.RCKubeImage != "" {
				rcKubeImage = snap.Config.Runtime.RCKubeImage
			}
		}
	}

	ownerRef := metav1.NewControllerRef(pool, devicesv1alpha1.SchemeGroupVersion.WithKind("DeviceWarmPool"))

	plan, err := planDeviceRuntime(planInput{
		Definition:     def,
		RuntimeDef:     runtimedef.ResolveDefault(ptr.Deref(pool.Spec.RuntimeClassName, ptr.Deref(def.Spec.Defaults.RuntimeClassName, ""))),
		GPUConfig:      gpuCfg,
		RCKubeImage:    rcKubeImage,
		OwnerNamespace: pool.Namespace,
		OwnerName:      pool.Name,
		OwnerRef:       ownerRef,
		OwnerLabels: map[string]string{
			labelWarmPoolName: pool.Name,
		},
		Image:              pool.Spec.Image,
		RuntimeClassName:   pool.Spec.RuntimeClassName,
		DriverOverride:     pool.Spec.DriverOverride,
		Resources:          pool.Spec.Resources,
		GPU:                pool.Spec.GPU,
		Storage:            pool.Spec.Storage,
		Pod:                pool.Spec.Pod,
		ServiceAccountName: pool.Spec.ServiceAccountName,
		ImagePullSecrets:   pool.Spec.ImagePullSecrets,
	})
	if err != nil {
		return err
	}

	if plan.DesiredGPUTemplate != nil {
		err = ensureGPUTemplate(ctx, kube, pool, plan.DesiredGPUTemplate)
		if err != nil {
			return err
		}
	}

	pods, err := store.listAvailableIn(ctx, pool)
	if err != nil {
		return err
	}

	var active []corev1.Pod
	for i := range pods {
		pod := pods[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		if conditions.IsPodTerminal(&pod) {
			logger.Info("Recycling terminal warm Pod", "pool", pool.Name, "pod", pod.Name, "phase", pod.Status.Phase)

			err = store.deleteReplica(ctx, pool, &pod)
			if err != nil {
				return err
			}

			continue
		}

		// Roll over stale unclaimed standby Pods whose canonical pool-key digest drifted.
		if pod.Annotations[annotationPoolKeyDigest] != plan.PoolKeyDigest {
			logger.Info("Rolling over stale warm Pod", "pool", pool.Name, "pod", pod.Name)

			err = store.deleteReplica(ctx, pool, &pod)
			if err != nil {
				return err
			}

			continue
		}

		active = append(active, pod)
	}

	slices.SortFunc(active, func(a, b corev1.Pod) int {
		if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return cmp.Compare(a.Name, b.Name)
		}

		if a.CreationTimestamp.Before(&b.CreationTimestamp) {
			return -1
		}

		return 1
	})

	desired := max(pool.Spec.Replicas, 0)

	// Scale down surplus warm replicas (newest first).
	for int32(len(active)) > desired {
		victim := active[len(active)-1]
		active = active[:len(active)-1]

		err = store.deleteReplica(ctx, pool, &victim)
		if err != nil {
			return err
		}
	}

	// Scale up missing warm replicas.
	pauseWhenReady := ptr.Deref(pool.Spec.PauseWhenReady, true)
	for int32(len(active)) < desired {
		created, err := r.createWarmReplica(ctx, scope, plan, pauseWhenReady)
		if err != nil {
			return err
		}

		active = append(active, *created)
	}

	var readyCount int32
	for i := range active {
		if conditions.IsPodReady(&active[i]) {
			readyCount++
		}
	}

	pool.Status.TotalReplicas = int32(len(active))
	pool.Status.ReadyReplicas = readyCount

	status := metav1.ConditionTrue
	reason := "Ready"
	message := fmt.Sprintf("%d/%d warm replicas ready", readyCount, desired)

	if readyCount < desired {
		status = metav1.ConditionFalse
		reason = "Warming"
	}

	conditions.Set(&pool.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, status, reason, message)

	return nil
}

func (r *DeviceWarmPoolReconciler) createWarmReplica(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.DeviceWarmPool],
	plan *deviceRuntimePlan,
	pauseWhenReady bool,
) (*corev1.Pod, error) {
	pool := scope.Object()
	kube := scope.Kube()

	suffix, err := generateRandomHex(4)
	if err != nil {
		return nil, fmt.Errorf("generate warm replica suffix: %w", err)
	}

	podName := warmReplicaPodName(pool.Name, suffix)
	pvcName := warmReplicaPVCName(pool.Name, suffix)
	tokenSecretName := warmReplicaTokenSecretName(pool.Name, suffix)

	labels := map[string]string{
		labelWarmPoolName:     pool.Name,
		labelWarmPoolState:    warmPoolStateAvailable,
		labelDeviceDefinition: plan.DefinitionName,
	}

	token, err := generateRandomHex(24)
	if err != nil {
		return nil, fmt.Errorf("generate internal token: %w", err)
	}

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      tokenSecretName,
			Namespace: pool.Namespace,
			Labels:    labels,
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			internalTokenSecretKey: []byte(token),
		},
	}

	err = controllerutil.SetControllerReference(pool, sec, kube.Scheme())
	if err != nil {
		return nil, fmt.Errorf("set warm Secret owner reference: %w", err)
	}

	err = kube.Client().Create(ctx, sec)
	if err != nil {
		return nil, fmt.Errorf("create warm Secret %s: %w", sec.Name, err)
	}

	pvc := buildDevicePVC(pool.Namespace, pvcName, plan, labels)

	err = controllerutil.SetControllerReference(pool, pvc, kube.Scheme())
	if err != nil {
		return nil, fmt.Errorf("set warm PVC owner reference: %w", err)
	}

	err = kube.Client().Create(ctx, pvc)
	if err != nil {
		return nil, fmt.Errorf("create warm PVC %s: %w", pvc.Name, err)
	}

	pod, err := buildDevicePod(
		pool.Namespace,
		podName,
		pvcName,
		tokenSecretName,
		"",
		plan,
		labels,
		map[string]string{
			annotationWarmPoolPVC:                 pvcName,
			annotationWarmPoolInternalTokenSecret: tokenSecretName,
			annotationPoolKeyDigest:               plan.PoolKeyDigest,
		},
		pauseWhenReady,
	)
	if err != nil {
		return nil, err
	}

	err = controllerutil.SetControllerReference(pool, pod, kube.Scheme())
	if err != nil {
		return nil, fmt.Errorf("set warm Pod owner reference: %w", err)
	}

	err = kube.Client().Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create warm Pod %s: %w", pod.Name, err)
	}

	return pod, nil
}
