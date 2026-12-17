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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// DeviceWarmPoolReconciler maintains pre-booted, optionally paused standby
// Device Pods and 1:1 writable state PVCs for sub-second claim by new Devices.
type DeviceWarmPoolReconciler struct {
	client.Client

	Scheme          *runtime.Scheme
	LifecycleClient LifecycleClient
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/finalizers,verbs=update

// Reconcile maintains spec.replicas unclaimed warm Pods matching the current
// DeviceDefinition digest and rolls over stale standby Pods.
func (r *DeviceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var pool devicesv1alpha1.DeviceWarmPool

	err := r.Get(ctx, req.NamespacedName, &pool)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get DeviceWarmPool %s: %w", req.NamespacedName, err)
	}

	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	pool.Status.ObservedGeneration = pool.Generation

	var def devicesv1alpha1.DeviceDefinition

	err = r.Get(ctx, types.NamespacedName{Name: pool.Spec.DefinitionRef.Name}, &def)
	if err != nil {
		if apierrors.IsNotFound(err) {
			conditions.Set(
				&pool.Status.Conditions,
				pool.Generation,
				devicesv1alpha1.DeviceConditionReady,
				metav1.ConditionFalse,
				reasonDefinitionNotFound,
				fmt.Sprintf("DeviceDefinition %q not found", pool.Spec.DefinitionRef.Name),
			)

			updateErr := r.Status().Update(ctx, &pool)
			if updateErr != nil {
				return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool status %s: %w", req.NamespacedName, updateErr)
			}

			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get DeviceDefinition %s: %w", pool.Spec.DefinitionRef.Name, err)
	}

	plan, err := planDeviceRuntime(planInput{
		Definition:         &def,
		RuntimeDef:         runtimedef.ResolveDefault(ptr.Deref(pool.Spec.RuntimeClassName, ptr.Deref(def.Spec.Defaults.RuntimeClassName, ""))),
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
		reason := reasonInvalidDriverConfig
		if pErr, ok := errors.AsType[*planError](err); ok {
			reason = pErr.Reason
		}

		conditions.Set(&pool.Status.Conditions, pool.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, reason, err.Error())

		updateErr := r.Status().Update(ctx, &pool)
		if updateErr != nil {
			return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool status %s: %w", req.NamespacedName, updateErr)
		}

		return ctrl.Result{}, nil
	}

	var podList corev1.PodList

	err = r.List(ctx, &podList,
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			labelWarmPoolName:  pool.Name,
			labelWarmPoolState: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("list warm pool pods: %w", err)
	}

	var active []corev1.Pod
	for i := range podList.Items {
		pod := podList.Items[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		// Roll over stale unclaimed standby Pods whose canonical pool-key digest drifted.
		if pod.Annotations[annotationPoolKeyDigest] != plan.PoolKeyDigest {
			logger.Info("Rolling over stale warm Pod", "pool", pool.Name, "pod", pod.Name)
			err := r.deleteWarmReplica(ctx, &pod)
			if err != nil {
				return ctrl.Result{}, err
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
		err := r.deleteWarmReplica(ctx, &victim)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	// Scale up missing warm replicas.
	pauseWhenReady := ptr.Deref(pool.Spec.PauseWhenReady, true)
	for int32(len(active)) < desired {
		created, err := r.createWarmReplica(ctx, &pool, plan, pauseWhenReady)
		if err != nil {
			return ctrl.Result{}, err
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

	conditions.Set(&pool.Status.Conditions, pool.Generation, devicesv1alpha1.DeviceConditionReady, status, reason, message)

	err = r.Status().Update(ctx, &pool)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool status %s: %w", req.NamespacedName, err)
	}

	return ctrl.Result{}, nil
}

// SetupWithManager registers DeviceWarmPoolReconciler with the manager.
func (r *DeviceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceWarmPool{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Named("devicewarmpool").
		Complete(r)
}

func (r *DeviceWarmPoolReconciler) createWarmReplica(
	ctx context.Context,
	pool *devicesv1alpha1.DeviceWarmPool,
	plan *deviceRuntimePlan,
	pauseWhenReady bool,
) (*corev1.Pod, error) {
	suffixBytes := make([]byte, 4)
	_, err := rand.Read(suffixBytes)
	if err != nil {
		return nil, fmt.Errorf("generate warm replica suffix: %w", err)
	}

	suffix := hex.EncodeToString(suffixBytes)
	baseName := k8sutils.FormatDNS1123WithSuffix("rc-dwp-"+pool.Name, "-"+suffix)
	pvcName := baseName + "-state"
	tokenSecretName := baseName + "-internal-token"

	labels := map[string]string{
		labelWarmPoolName:     pool.Name,
		labelWarmPoolState:    warmPoolStateAvailable,
		labelDeviceDefinition: plan.DefinitionName,
	}

	tokenRaw := make([]byte, 24)
	_, err = rand.Read(tokenRaw)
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
			internalTokenSecretKey: []byte(hex.EncodeToString(tokenRaw)),
		},
	}

	err = controllerutil.SetControllerReference(pool, sec, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set warm Secret owner reference: %w", err)
	}

	err = r.Create(ctx, sec)
	if err != nil {
		return nil, fmt.Errorf("create warm Secret %s: %w", sec.Name, err)
	}

	pvc := buildDevicePVC(pool.Namespace, pvcName, plan, labels)

	err = controllerutil.SetControllerReference(pool, pvc, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set warm PVC owner reference: %w", err)
	}

	err = r.Create(ctx, pvc)
	if err != nil {
		return nil, fmt.Errorf("create warm PVC %s: %w", pvc.Name, err)
	}

	pod := buildDevicePod(
		pool.Namespace,
		baseName,
		pvcName,
		tokenSecretName,
		plan,
		labels,
		map[string]string{
			annotationWarmPoolPVC:   pvcName,
			annotationPoolKeyDigest: plan.PoolKeyDigest,
		},
		pauseWhenReady,
	)

	err = controllerutil.SetControllerReference(pool, pod, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set warm Pod owner reference: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create warm Pod %s: %w", pod.Name, err)
	}

	return pod, nil
}

func (r *DeviceWarmPoolReconciler) deleteWarmReplica(ctx context.Context, pod *corev1.Pod) error {
	err := r.Delete(ctx, pod)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete warm Pod %s: %w", pod.Name, err)
	}

	if pvcName := pod.Annotations[annotationWarmPoolPVC]; pvcName != "" {
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      pvcName,
				Namespace: pod.Namespace,
			},
		}

		err = r.Delete(ctx, pvc)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete warm PVC %s: %w", pvcName, err)
		}
	}

	return nil
}
