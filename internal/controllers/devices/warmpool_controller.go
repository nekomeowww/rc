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
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/deviceproto"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

const (
	labelWarmPool      = "rc.ayaka.io/device-warm-pool"
	labelWarmState     = "rc.ayaka.io/device-warm-state"
	warmStateAvailable = "available"
	warmStateClaimed   = "claimed"
	warmSlotIDBytes    = 3
)

// DeviceWarmPoolReconciler maintains pre-booted, paused Device Pods ready for
// sub-second claim and resume by newly created Devices.
type DeviceWarmPoolReconciler struct {
	client.Client

	Scheme       *runtime.Scheme
	Drivers      *DriverRegistry
	GPUResources GPUResourceNames
	RCKubeImage  string
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;secrets,verbs=get;list;watch;create;update;patch;delete

func (r *DeviceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var pool devicesv1alpha1.DeviceWarmPool

	err := r.Get(ctx, req.NamespacedName, &pool)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	pool.Status.ObservedGeneration = pool.Generation

	var def devicesv1alpha1.DeviceDefinition

	err = r.Get(ctx, types.NamespacedName{Name: pool.Spec.DefinitionRef.Name}, &def)
	if err != nil {
		if apierrors.IsNotFound(err) {
			conditions.Set(&pool.Status.Conditions, pool.Generation,
				devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "DefinitionNotFound",
				fmt.Sprintf("DeviceDefinition %q was not found", pool.Spec.DefinitionRef.Name))

			updateErr := r.Status().Update(ctx, &pool)
			if updateErr != nil {
				return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool status: %w", updateErr)
			}

			return ctrl.Result{RequeueAfter: defaultRequeueAfter}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get DeviceDefinition %q: %w", pool.Spec.DefinitionRef.Name, err)
	}

	drivers := r.Drivers
	if drivers == nil {
		drivers = NewDefaultDriverRegistry()
	}

	planner, ok := drivers.Lookup(def.Spec.Driver)
	if !ok {
		conditions.Set(&pool.Status.Conditions, pool.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "UnsupportedDriver",
			fmt.Sprintf("Device driver %q is not registered", def.Spec.Driver))

		updateErr := r.Status().Update(ctx, &pool)
		if updateErr != nil {
			return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool status: %w", updateErr)
		}

		return ctrl.Result{}, nil
	}

	availablePods, err := r.listAvailablePods(ctx, &pool)
	if err != nil {
		return ctrl.Result{}, err
	}

	desired := max(pool.Spec.Replicas, 0)
	current := int32(len(availablePods))

	if current < desired {
		created, createErr := r.createWarmSlot(ctx, &pool, &def, planner)
		if createErr != nil {
			return ctrl.Result{}, createErr
		}

		log.Info("Created warm Device Pod", "pool", pool.Name, "pod", created.Name)
		availablePods = append(availablePods, *created)
	} else if current > desired {
		err = r.trimExcessPods(ctx, &pool, availablePods, int(current-desired))
		if err != nil {
			return ctrl.Result{}, err
		}

		availablePods = availablePods[current-desired:]
	}

	var readyCount int32

	for i := range availablePods {
		if conditions.IsPodReady(&availablePods[i]) {
			readyCount++
		}
	}

	pool.Status.TotalReplicas = int32(len(availablePods))
	pool.Status.ReadyReplicas = readyCount

	if readyCount >= desired {
		conditions.Set(&pool.Status.Conditions, pool.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready",
			fmt.Sprintf("%d/%d warm Device Pods ready for instant claim", readyCount, desired))
	} else {
		conditions.Set(&pool.Status.Conditions, pool.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Warming",
			fmt.Sprintf("%d/%d warm Device Pods ready", readyCount, desired))
	}

	err = r.Status().Update(ctx, &pool)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update DeviceWarmPool %s/%s status: %w", pool.Namespace, pool.Name, err)
	}

	if int32(len(availablePods)) < desired {
		return ctrl.Result{RequeueAfter: suspendRequeueAfter}, nil
	}

	return ctrl.Result{}, nil
}

// SetupWithManager registers the DeviceWarmPoolReconciler with the controller-runtime Manager.
func (r *DeviceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	err := ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceWarmPool{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Named("devicewarmpool").
		Complete(r)
	if err != nil {
		return fmt.Errorf("setup devicewarmpool controller: %w", err)
	}

	return nil
}

func (r *DeviceWarmPoolReconciler) listAvailablePods(ctx context.Context, pool *devicesv1alpha1.DeviceWarmPool) ([]corev1.Pod, error) {
	var podList corev1.PodList

	err := r.List(ctx, &podList,
		client.InNamespace(pool.Namespace),
		client.MatchingLabels{
			labelWarmPool:  pool.Name,
			labelWarmState: warmStateAvailable,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list warm Pods for pool %s/%s: %w", pool.Namespace, pool.Name, err)
	}

	active := make([]corev1.Pod, 0, len(podList.Items))
	for i := range podList.Items {
		pod := podList.Items[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		active = append(active, pod)
	}

	return active, nil
}

func (r *DeviceWarmPoolReconciler) createWarmSlot(
	ctx context.Context,
	pool *devicesv1alpha1.DeviceWarmPool,
	def *devicesv1alpha1.DeviceDefinition,
	planner DriverPlanner,
) (*corev1.Pod, error) {
	suffix, err := randomHex(warmSlotIDBytes)
	if err != nil {
		return nil, fmt.Errorf("generate warm slot suffix: %w", err)
	}

	slotName := fmt.Sprintf("%s-warm-%s", pool.Name, suffix)
	pvcName := deviceStatePVCPrefix + slotName + deviceStatePVCSuffix
	secretName := slotName + deviceTokenSecretSuffix

	tokenValue, err := randomHex(accessTokenRandomBytes)
	if err != nil {
		return nil, fmt.Errorf("generate warm slot access token: %w", err)
	}

	secret := &corev1.Secret{
		Name:      secretName,
		Namespace: pool.Namespace,
		Labels: map[string]string{
			labelManagedBy: controllerManagerTag,
			labelWarmPool:  pool.Name,
			labelWarmState: warmStateAvailable,
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			deviceproto.AccessTokenSecretKey: []byte(tokenValue),
		},
	}

	err = controllerutil.SetControllerReference(pool, secret, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set owner reference on warm Secret %s: %w", secretName, err)
	}

	err = r.Create(ctx, secret)
	if err != nil {
		return nil, fmt.Errorf("create warm Secret %s: %w", secretName, err)
	}

	size := resource.MustParse(defaultDeviceStateSize)
	if def.Spec.Defaults.StorageSize != nil && !def.Spec.Defaults.StorageSize.IsZero() {
		size = *def.Spec.Defaults.StorageSize
	}

	if pool.Spec.Storage != nil && pool.Spec.Storage.Size != nil && !pool.Spec.Storage.Size.IsZero() {
		size = *pool.Spec.Storage.Size
	}

	storageClass := def.Spec.Defaults.StorageClassName
	if pool.Spec.Storage != nil && pool.Spec.Storage.StorageClassName != nil {
		storageClass = pool.Spec.Storage.StorageClassName
	}

	volumeMode := def.Spec.Defaults.VolumeMode
	if pool.Spec.Storage != nil && pool.Spec.Storage.VolumeMode != nil {
		volumeMode = pool.Spec.Storage.VolumeMode
	}

	pvc := &corev1.PersistentVolumeClaim{
		Name:      pvcName,
		Namespace: pool.Namespace,
		Labels: map[string]string{
			labelManagedBy: controllerManagerTag,
			labelWarmPool:  pool.Name,
			labelWarmState: warmStateAvailable,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			StorageClassName: storageClass,
			VolumeMode:       volumeMode,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: size,
				},
			},
		},
	}

	err = controllerutil.SetControllerReference(pool, pvc, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set owner reference on warm PVC %s: %w", pvcName, err)
	}

	err = r.Create(ctx, pvc)
	if err != nil {
		return nil, fmt.Errorf("create warm PVC %s: %w", pvcName, err)
	}

	templateDevice := &devicesv1alpha1.Device{
		Name:      slotName,
		Namespace: pool.Namespace,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef:      pool.Spec.DefinitionRef,
			Image:              pool.Spec.Image,
			Fidelity:           pool.Spec.Fidelity,
			Resources:          pool.Spec.Resources,
			GPU:                pool.Spec.GPU,
			Storage:            pool.Spec.Storage,
			NodeSelector:       pool.Spec.NodeSelector,
			Tolerations:        pool.Spec.Tolerations,
			ServiceAccountName: pool.Spec.ServiceAccountName,
			ImagePullSecrets:   pool.Spec.ImagePullSecrets,
		},
	}

	pod, err := planner.PlanPod(PodPlanInput{
		Device:          templateDevice,
		Definition:      def,
		StatePVCName:    pvcName,
		TokenSecretName: secretName,
		RCKubeImage:     r.RCKubeImage,
		GPUResources:    r.GPUResources,
	})
	if err != nil {
		return nil, err
	}

	pod.Labels[labelWarmPool] = pool.Name
	pod.Labels[labelWarmState] = warmStateAvailable
	delete(pod.Labels, labelDeviceName)

	pauseWhenReady := true
	if pool.Spec.PauseWhenReady != nil {
		pauseWhenReady = *pool.Spec.PauseWhenReady
	}

	if pauseWhenReady && len(pod.Spec.Containers) > 0 {
		pod.Spec.Containers[0].Env = append(pod.Spec.Containers[0].Env, corev1.EnvVar{
			Name:  "RC_DEVICE_PAUSE_WHEN_READY",
			Value: "true",
		})
	}

	err = controllerutil.SetControllerReference(pool, pod, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set owner reference on warm Pod %s: %w", pod.Name, err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create warm Pod %s: %w", pod.Name, err)
	}

	return pod, nil
}

func (r *DeviceWarmPoolReconciler) trimExcessPods(ctx context.Context, pool *devicesv1alpha1.DeviceWarmPool, pods []corev1.Pod, excess int) error {
	// Prefer deleting unready Pods before discarding already-booted warm Pods.
	slices.SortFunc(pods, func(a, b corev1.Pod) int {
		aReady := conditions.IsPodReady(&a)
		bReady := conditions.IsPodReady(&b)

		if aReady != bReady {
			if !aReady {
				return -1
			}

			return 1
		}

		if a.CreationTimestamp.After(b.CreationTimestamp.Time) {
			return -1
		}

		if b.CreationTimestamp.After(a.CreationTimestamp.Time) {
			return 1
		}

		return 0
	})

	for i := range excess {
		pod := &pods[i]
		// A concurrent claim changes the Pod version. Do not delete that Pod or
		// its mounted resources when the conditional deletion fails.
		rv := pod.ResourceVersion

		err := r.Delete(ctx, pod, client.Preconditions{ResourceVersion: &rv})
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			continue
		}

		if err != nil {
			return fmt.Errorf("delete excess warm Pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}

		for _, vol := range pod.Spec.Volumes {
			var (
				obj  client.Object
				name string
			)

			switch {
			case vol.Name == deviceStateVolumeName && vol.PersistentVolumeClaim != nil:
				name = vol.PersistentVolumeClaim.ClaimName
				obj = &corev1.PersistentVolumeClaim{}
			case vol.Name == deviceTokenVolumeName && vol.Secret != nil:
				name = vol.Secret.SecretName
				obj = &corev1.Secret{}
			default:
				continue
			}

			err = r.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: name}, obj)
			if apierrors.IsNotFound(err) {
				continue
			}

			if err != nil {
				return fmt.Errorf("get excess warm resource %s: %w", name, err)
			}

			if !metav1.IsControlledBy(obj, pool) {
				continue
			}

			resourceRV := obj.GetResourceVersion()

			err = r.Delete(ctx, obj, client.Preconditions{ResourceVersion: &resourceRV})
			if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				return fmt.Errorf("delete excess warm resource %s: %w", name, err)
			}
		}
	}

	return nil
}

func randomHex(numBytes int) (string, error) {
	raw := make([]byte, numBytes)

	_, err := rand.Read(raw)
	if err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}

	return hex.EncodeToString(raw), nil
}
