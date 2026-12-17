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
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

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
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	idlePollInterval = 30 * time.Second
)

// DeviceReconciler reconciles Device resources, managing PVC, Pod, Service,
// Secrets, DeviceWarmPool adoption, Workspace attachment Secrets, and internal
// lifecycle coordination.
type DeviceReconciler struct {
	client.Client

	Scheme          *runtime.Scheme
	LifecycleClient LifecycleClient
	Now             func() time.Time
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/finalizers,verbs=update
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;services;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile drives a Device toward its desired state.
func (r *DeviceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var dev devicesv1alpha1.Device

	err := r.Get(ctx, req.NamespacedName, &dev)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("get Device %s: %w", req.NamespacedName, err)
	}

	if !dev.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	dev.Status.ObservedGeneration = dev.Generation

	existingPod, err := r.findActivePod(ctx, &dev)
	if err != nil {
		return ctrl.Result{}, err
	}

	def, handled, err := r.resolveDefinition(ctx, &dev, existingPod)
	if err != nil || handled {
		return ctrl.Result{}, err
	}

	plan, handled, err := r.planRuntime(ctx, &dev, def)
	if err != nil || handled {
		return ctrl.Result{}, err
	}

	dev.Status.Platform = plan.Platform
	dev.Status.DriverKind = plan.DriverKind
	dev.Status.Model = plan.Model

	desiredState := dev.Spec.DesiredState
	if desiredState == "" {
		desiredState = devicesv1alpha1.DeviceDesiredStateRunning
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStateSuspended {
		return r.reconcileSuspended(ctx, &dev, existingPod)
	}

	return r.reconcileActive(ctx, &dev, def, plan, existingPod, desiredState)
}

// SetupWithManager registers DeviceReconciler with the manager.
func (r *DeviceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.Device{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Named("device").
		Complete(r)
}

func (r *DeviceReconciler) resolveDefinition(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	existingPod *corev1.Pod,
) (*devicesv1alpha1.DeviceDefinition, bool, error) {
	var def devicesv1alpha1.DeviceDefinition

	err := r.Get(ctx, types.NamespacedName{Name: dev.Spec.DefinitionRef.Name}, &def)
	if err == nil {
		conditions.Set(
			&dev.Status.Conditions,
			dev.Generation,
			devicesv1alpha1.DeviceConditionDefinitionResolved,
			metav1.ConditionTrue,
			"Resolved",
			"DeviceDefinition resolved",
		)

		return &def, false, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, false, fmt.Errorf("get DeviceDefinition %s: %w", dev.Spec.DefinitionRef.Name, err)
	}

	msg := fmt.Sprintf("DeviceDefinition %q not found", dev.Spec.DefinitionRef.Name)
	conditions.Set(
		&dev.Status.Conditions,
		dev.Generation,
		devicesv1alpha1.DeviceConditionDefinitionResolved,
		metav1.ConditionFalse,
		reasonDefinitionNotFound,
		msg,
	)

	// Preserve already-running Pods if the DeviceDefinition is deleted.
	if existingPod == nil {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
		conditions.Set(
			&dev.Status.Conditions,
			dev.Generation,
			devicesv1alpha1.DeviceConditionReady,
			metav1.ConditionFalse,
			reasonDefinitionNotFound,
			msg,
		)
	}

	updateErr := r.Status().Update(ctx, dev)
	if updateErr != nil {
		return nil, false, fmt.Errorf("update Device status %s: %w", dev.Name, updateErr)
	}

	return nil, true, nil
}

func (r *DeviceReconciler) planRuntime(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
) (*deviceRuntimePlan, bool, error) {
	plan, err := planDeviceRuntime(planInput{
		Definition:         def,
		RuntimeDef:         runtimedef.ResolveDefault(ptr.Deref(dev.Spec.RuntimeClassName, ptr.Deref(def.Spec.Defaults.RuntimeClassName, ""))),
		Image:              dev.Spec.Image,
		RuntimeClassName:   dev.Spec.RuntimeClassName,
		DriverOverride:     dev.Spec.DriverOverride,
		Resources:          dev.Spec.Resources,
		GPU:                dev.Spec.GPU,
		ResourceClaims:     dev.Spec.ResourceClaims,
		Storage:            dev.Spec.Storage,
		Pod:                dev.Spec.Pod,
		ServiceAccountName: dev.Spec.ServiceAccountName,
		ImagePullSecrets:   dev.Spec.ImagePullSecrets,
		Env:                dev.Spec.Env,
		EnvFrom:            dev.Spec.EnvFrom,
		Sidecars:           dev.Spec.Sidecars,
		Endpoints:          dev.Spec.Endpoints,
	})
	if err == nil {
		return plan, false, nil
	}

	reason := reasonInvalidDriverConfig
	if pErr, ok := errors.AsType[*planError](err); ok {
		reason = pErr.Reason
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
	conditions.Set(
		&dev.Status.Conditions,
		dev.Generation,
		devicesv1alpha1.DeviceConditionReady,
		metav1.ConditionFalse,
		reason,
		err.Error(),
	)

	updateErr := r.Status().Update(ctx, dev)
	if updateErr != nil {
		return nil, false, fmt.Errorf("update Device status %s: %w", dev.Name, updateErr)
	}

	return nil, true, nil
}

func (r *DeviceReconciler) reconcileActive(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
	plan *deviceRuntimePlan,
	existingPod *corev1.Pod,
	desiredState devicesv1alpha1.DeviceDesiredState,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	accessToken, err := r.ensureSecretToken(ctx, dev, deviceTokenSecretName(dev.Name), deviceTokenSecretKey)
	if err != nil {
		return ctrl.Result{}, err
	}

	internalToken, err := r.ensureSecretToken(ctx, dev, deviceInternalTokenSecretName(dev.Name), internalTokenSecretKey)
	if err != nil {
		return ctrl.Result{}, err
	}

	dev.Status.AccessTokenSecretName = deviceTokenSecretName(dev.Name)

	pod, err := r.ensureActivePod(ctx, dev, plan, existingPod, internalToken)
	if err != nil {
		return ctrl.Result{}, err
	}

	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionTrue, "Ready", "State PVC ready")

	err = r.ensureService(ctx, dev, plan.Endpoints)
	if err != nil {
		return ctrl.Result{}, err
	}

	dev.Status.ServiceName = deviceServiceName(dev.Name)
	dev.Status.RuntimePodName = pod.Name
	dev.Status.RuntimePodIP = pod.Status.PodIP

	podReady := conditions.IsPodReady(pod)
	dev.Status.Endpoints = buildEndpointStatuses(dev, plan.Endpoints, podReady)

	err = r.reconcileWorkspaceAttachments(ctx, dev, accessToken)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !podReady {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
		conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "PodNotReady", "Waiting for Device Pod to become Ready")
		conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "PodNotReady", "Waiting for Device Pod endpoints")
		conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "PodNotReady", "Waiting for Device Pod to become Ready")

		err = r.Status().Update(ctx, dev)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update Device status %s: %w", dev.Name, err)
		}

		return ctrl.Result{}, nil
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStatePaused {
		return r.reconcilePaused(ctx, dev, pod, internalToken)
	}

	if dev.Status.Phase == devicesv1alpha1.DevicePhasePaused && pod.Status.PodIP != "" {
		err = r.lifecycleClient().Resume(ctx, pod.Status.PodIP, DefaultInternalLifecyclePort, internalToken)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("resume Device %s: %w", dev.Name, err)
		}
	}

	now := r.now()
	if dev.Status.RunningSince == nil {
		t := metav1.NewTime(now)
		dev.Status.RunningSince = &t
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhaseRunning
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Running", "Device runtime is Ready")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionTrue, "Ready", "Device endpoints are Ready")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready", "Device is Ready")

	requeueAfter, suspended, err := r.checkIdleTimeout(ctx, dev, def, pod, internalToken, now)
	if err != nil {
		return ctrl.Result{}, err
	}

	if suspended {
		logger.Info("Suspending idle Device", "name", dev.Name)

		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	err = r.Status().Update(ctx, dev)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update Device status %s: %w", dev.Name, err)
	}

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

func (r *DeviceReconciler) ensureActivePod(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	plan *deviceRuntimePlan,
	existingPod *corev1.Pod,
	internalToken string,
) (*corev1.Pod, error) {
	if existingPod != nil {
		return existingPod, nil
	}

	logger := log.FromContext(ctx)

	adoptedPod, adoptedPVC, adoptErr := r.tryAdoptWarmPod(ctx, dev, plan, internalToken)
	if adoptErr != nil {
		logger.Info("Skipping DeviceWarmPool adoption, falling back to cold boot", "device", dev.Name, "error", adoptErr.Error())
	}

	if adoptedPod != nil {
		dev.Status.StateVolumeClaimName = adoptedPVC

		return adoptedPod, nil
	}

	pvcName := dev.Status.StateVolumeClaimName
	if pvcName == "" {
		pvcName = deviceStatePVCName(dev.Name)
	}

	err := r.ensurePVC(ctx, dev, pvcName, plan)
	if err != nil {
		return nil, err
	}

	dev.Status.StateVolumeClaimName = pvcName

	return r.createColdPod(ctx, dev, pvcName, plan)
}

func (r *DeviceReconciler) reconcilePaused(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	pod *corev1.Pod,
	internalToken string,
) (ctrl.Result, error) {
	if dev.Status.Phase != devicesv1alpha1.DevicePhasePaused && pod.Status.PodIP != "" {
		err := r.lifecycleClient().Pause(ctx, pod.Status.PodIP, DefaultInternalLifecyclePort, internalToken)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("pause Device %s: %w", dev.Name, err)
		}
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhasePaused
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Paused", "Device is paused at ~0% CPU")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Paused", "Device is paused")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Paused", "Device is paused")

	err := r.Status().Update(ctx, dev)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update Device status %s: %w", dev.Name, err)
	}

	return ctrl.Result{}, nil
}

func (r *DeviceReconciler) checkIdleTimeout(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
	pod *corev1.Pod,
	internalToken string,
	now time.Time,
) (time.Duration, bool, error) {
	idleTimeout := effectiveIdleTimeout(def, dev)
	if idleTimeout <= 0 || pod.Status.PodIP == "" {
		return 0, false, nil
	}

	statusResp, statusErr := r.lifecycleClient().GetStatus(ctx, pod.Status.PodIP, DefaultInternalLifecyclePort, internalToken)
	if statusErr != nil {
		log.FromContext(ctx).Info("Could not query Device activity; will retry", "device", dev.Name, "error", statusErr.Error())

		return idlePollInterval, false, nil
	}

	if statusResp == nil {
		return idlePollInterval, false, nil
	}

	if statusResp.GetLastActivityTime() != nil {
		t := metav1.NewTime(statusResp.GetLastActivityTime().AsTime())
		dev.Status.LastActivityTime = &t
	}

	lastActive := dev.Status.RunningSince.Time
	if dev.Status.LastActivityTime != nil && dev.Status.LastActivityTime.After(lastActive) {
		lastActive = dev.Status.LastActivityTime.Time
	}

	if statusResp.GetActiveStreams() == 0 && now.Sub(lastActive) >= idleTimeout {
		dev.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended

		err := r.Update(ctx, dev)
		if err != nil {
			return 0, false, fmt.Errorf("suspend idle Device %s: %w", dev.Name, err)
		}

		return 0, true, nil
	}

	return idlePollInterval, false, nil
}

func (r *DeviceReconciler) reconcileSuspended(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	existingPod *corev1.Pod,
) (ctrl.Result, error) {
	if existingPod != nil {
		if existingPod.Status.PodIP != "" && conditions.IsPodReady(existingPod) {
			internalToken, _ := r.readSecretToken(ctx, dev.Namespace, deviceInternalTokenSecretName(dev.Name), internalTokenSecretKey)
			_ = r.lifecycleClient().Stop(ctx, existingPod.Status.PodIP, DefaultInternalLifecyclePort, internalToken, false)
		}

		err := r.Delete(ctx, existingPod)
		if err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("delete Device Pod %s: %w", existingPod.Name, err)
		}
	}

	now := metav1.NewTime(r.now())
	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspended
	dev.Status.RuntimePodName = ""
	dev.Status.RuntimePodIP = ""
	dev.Status.RunningSince = nil
	dev.Status.SuspendedAt = &now
	dev.Status.Endpoints = nil
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, dev.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspended", "Device is suspended")

	err := r.Status().Update(ctx, dev)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update suspended Device status %s: %w", dev.Name, err)
	}

	return ctrl.Result{}, nil
}

func (r *DeviceReconciler) tryAdoptWarmPod(
	ctx context.Context,
	dev *devicesv1alpha1.Device,
	plan *deviceRuntimePlan,
	internalToken string,
) (*corev1.Pod, string, error) {
	if dev.Spec.WarmPoolName == "" {
		return nil, "", nil
	}

	// Spec §4.4 invariant: Devices resuming an existing PVC or overriding
	// resourceClaims, sidecars, or pod MUST bypass DeviceWarmPool.
	if dev.Status.StateVolumeClaimName != "" ||
		len(dev.Spec.ResourceClaims) > 0 ||
		len(dev.Spec.Sidecars) > 0 ||
		dev.Spec.Pod != nil {
		return nil, "", nil
	}

	var podList corev1.PodList

	err := r.List(ctx, &podList,
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{
			labelWarmPoolName:  dev.Spec.WarmPoolName,
			labelWarmPoolState: warmPoolStateAvailable,
		},
	)
	if err != nil {
		return nil, "", fmt.Errorf("list warm pool pods: %w", err)
	}

	slices.SortFunc(podList.Items, func(a, b corev1.Pod) int {
		if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return cmp.Compare(a.Name, b.Name)
		}

		if a.CreationTimestamp.Before(&b.CreationTimestamp) {
			return -1
		}

		return 1
	})

	for i := range podList.Items {
		candidate := &podList.Items[i]
		if !candidate.DeletionTimestamp.IsZero() || !conditions.IsPodReady(candidate) {
			continue
		}

		if candidate.Annotations[annotationPoolKeyDigest] != plan.PoolKeyDigest {
			continue
		}

		pvcName := candidate.Annotations[annotationWarmPoolPVC]
		if pvcName == "" {
			continue
		}

		candidate.Labels[labelWarmPoolState] = warmPoolStateClaimed
		candidate.Labels[labelDeviceName] = dev.Name
		candidate.OwnerReferences = nil

		err := controllerutil.SetControllerReference(dev, candidate, r.Scheme)
		if err != nil {
			return nil, "", fmt.Errorf("set Pod owner reference: %w", err)
		}

		err = r.Update(ctx, candidate)
		if err != nil {
			if apierrors.IsConflict(err) {
				continue
			}

			return nil, "", fmt.Errorf("claim warm Pod %s: %w", candidate.Name, err)
		}

		var pvc corev1.PersistentVolumeClaim

		err = r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: pvcName}, &pvc)
		if err != nil {
			return nil, "", fmt.Errorf("get warm PVC %s: %w", pvcName, err)
		}

		if pvc.Labels == nil {
			pvc.Labels = make(map[string]string)
		}

		pvc.Labels[labelWarmPoolState] = warmPoolStateClaimed
		pvc.Labels[labelDeviceName] = dev.Name
		pvc.OwnerReferences = nil

		err = controllerutil.SetControllerReference(dev, &pvc, r.Scheme)
		if err != nil {
			return nil, "", fmt.Errorf("set PVC owner reference: %w", err)
		}

		err = r.Update(ctx, &pvc)
		if err != nil {
			return nil, "", fmt.Errorf("transfer warm PVC %s: %w", pvc.Name, err)
		}

		if candidate.Status.PodIP != "" {
			_ = r.lifecycleClient().Resume(ctx, candidate.Status.PodIP, DefaultInternalLifecyclePort, internalToken)
		}

		return candidate, pvcName, nil
	}

	return nil, "", nil
}

func (r *DeviceReconciler) findActivePod(ctx context.Context, dev *devicesv1alpha1.Device) (*corev1.Pod, error) {
	if dev.Status.RuntimePodName != "" {
		var pod corev1.Pod

		err := r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: dev.Status.RuntimePodName}, &pod)
		if err == nil {
			if pod.DeletionTimestamp.IsZero() {
				return &pod, nil
			}
		} else if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get Device Pod %s: %w", dev.Status.RuntimePodName, err)
		}
	}

	var podList corev1.PodList

	err := r.List(ctx, &podList,
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{labelDeviceName: dev.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list Device Pods: %w", err)
	}

	for i := range podList.Items {
		if podList.Items[i].DeletionTimestamp.IsZero() {
			return &podList.Items[i], nil
		}
	}

	return nil, nil
}

func (r *DeviceReconciler) ensurePVC(ctx context.Context, dev *devicesv1alpha1.Device, pvcName string, plan *deviceRuntimePlan) error {
	var existing corev1.PersistentVolumeClaim

	err := r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: pvcName}, &existing)
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get Device PVC %s: %w", pvcName, err)
	}

	pvc := buildDevicePVC(dev.Namespace, pvcName, plan, map[string]string{
		labelDeviceName:       dev.Name,
		labelDeviceDefinition: plan.DefinitionName,
	})
	err = controllerutil.SetControllerReference(dev, pvc, r.Scheme)
	if err != nil {
		return fmt.Errorf("set PVC owner reference: %w", err)
	}

	err = r.Create(ctx, pvc)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create Device PVC %s: %w", pvcName, err)
	}

	return nil
}

func (r *DeviceReconciler) createColdPod(ctx context.Context, dev *devicesv1alpha1.Device, pvcName string, plan *deviceRuntimePlan) (*corev1.Pod, error) {
	podName := k8sutils.FormatDNS1123WithSuffix("rc-device-"+dev.Name, "")
	pod := buildDevicePod(
		dev.Namespace,
		podName,
		pvcName,
		deviceInternalTokenSecretName(dev.Name),
		plan,
		map[string]string{
			labelDeviceName:       dev.Name,
			labelDeviceDefinition: plan.DefinitionName,
		},
		map[string]string{
			annotationPoolKeyDigest: plan.PoolKeyDigest,
		},
		false,
	)
	err := controllerutil.SetControllerReference(dev, pod, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set Pod owner reference: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create Device Pod %s: %w", pod.Name, err)
	}

	return pod, nil
}

func (r *DeviceReconciler) ensureService(ctx context.Context, dev *devicesv1alpha1.Device, endpoints []devicedef.EndpointSpec) error {
	desired := buildDeviceService(dev, endpoints)
	err := controllerutil.SetControllerReference(dev, desired, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Service owner reference: %w", err)
	}

	var existing corev1.Service

	err = r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: desired.Name}, &existing)
	if apierrors.IsNotFound(err) {
		createErr := r.Create(ctx, desired)
		if createErr != nil {
			return fmt.Errorf("create Device Service %s: %w", desired.Name, createErr)
		}

		return nil
	}

	if err != nil {
		return fmt.Errorf("get Device Service %s: %w", desired.Name, err)
	}

	existing.Spec.Ports = desired.Spec.Ports
	existing.Spec.Selector = desired.Spec.Selector

	err = r.Update(ctx, &existing)
	if err != nil {
		return fmt.Errorf("update Device Service %s: %w", existing.Name, err)
	}

	return nil
}

func (r *DeviceReconciler) ensureSecretToken(ctx context.Context, dev *devicesv1alpha1.Device, secretName, key string) (string, error) {
	var existing corev1.Secret

	err := r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: secretName}, &existing)
	if err == nil {
		if tok := strings.TrimSpace(string(existing.Data[key])); tok != "" {
			return tok, nil
		}
	} else if !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("get Secret %s: %w", secretName, err)
	}

	raw := make([]byte, 24)
	_, err = rand.Read(raw)
	if err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}

	token := hex.EncodeToString(raw)

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      secretName,
			Namespace: dev.Namespace,
			Labels: map[string]string{
				labelDeviceName: dev.Name,
			},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			key: []byte(token),
		},
	}
	err = controllerutil.SetControllerReference(dev, sec, r.Scheme)
	if err != nil {
		return "", fmt.Errorf("set Secret owner reference: %w", err)
	}

	err = r.Create(ctx, sec)
	if err != nil {
		return "", fmt.Errorf("create Secret %s: %w", secretName, err)
	}

	return token, nil
}

func (r *DeviceReconciler) readSecretToken(ctx context.Context, namespace, secretName, key string) (string, error) {
	var sec corev1.Secret

	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: secretName}, &sec)
	if err != nil {
		return "", fmt.Errorf("read secret %s/%s: %w", namespace, secretName, err)
	}

	return strings.TrimSpace(string(sec.Data[key])), nil
}

type workspaceDeviceManifest struct {
	Devices []workspaceDeviceEntry `json:"devices"`
}

type workspaceDeviceEntry struct {
	Name      string                                 `json:"name"`
	Alias     string                                 `json:"alias"`
	Platform  devicesv1alpha1.DevicePlatform         `json:"platform"`
	Driver    devicedef.DriverKind                   `json:"driverKind"`
	Model     string                                 `json:"model"`
	Service   string                                 `json:"serviceName"`
	Endpoints []devicesv1alpha1.DeviceEndpointStatus `json:"endpoints,omitempty"`
}

func (r *DeviceReconciler) reconcileWorkspaceAttachments(ctx context.Context, dev *devicesv1alpha1.Device, accessToken string) error {
	attached := make([]string, 0, len(dev.Spec.Attachments))

	for _, att := range dev.Spec.Attachments {
		alias := att.Alias
		if alias == "" {
			alias = dev.Name
		}

		secretName := workspaceDevicesSecretName(att.WorkspaceName)

		var sec corev1.Secret

		err := r.Get(ctx, types.NamespacedName{Namespace: dev.Namespace, Name: secretName}, &sec)
		exists := err == nil
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Workspace devices Secret %s: %w", secretName, err)
		}

		manifest := workspaceDeviceManifest{}
		if exists && len(sec.Data["manifest.json"]) > 0 {
			_ = json.Unmarshal(sec.Data["manifest.json"], &manifest)
		}

		entry := workspaceDeviceEntry{
			Name:      dev.Name,
			Alias:     alias,
			Platform:  dev.Status.Platform,
			Driver:    dev.Status.DriverKind,
			Model:     dev.Status.Model,
			Service:   dev.Status.ServiceName,
			Endpoints: dev.Status.Endpoints,
		}

		updated := false
		for i := range manifest.Devices {
			if manifest.Devices[i].Name == dev.Name {
				manifest.Devices[i] = entry
				updated = true

				break
			}
		}

		if !updated {
			manifest.Devices = append(manifest.Devices, entry)
		}

		manifestBytes, err := json.Marshal(manifest)
		if err != nil {
			return fmt.Errorf("marshal workspace device manifest: %w", err)
		}

		if !exists {
			sec = corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
					Name:      secretName,
					Namespace: dev.Namespace,
					Labels: map[string]string{
						labelWorkspaceDevices: att.WorkspaceName,
					},
				},
				Type: corev1.SecretTypeOpaque,
				Data: make(map[string][]byte),
			}
		}

		if sec.Data == nil {
			sec.Data = make(map[string][]byte)
		}

		sec.Data["manifest.json"] = manifestBytes
		sec.Data["token-"+alias] = []byte(accessToken)

		if exists {
			err := r.Update(ctx, &sec)
			if err != nil {
				return fmt.Errorf("update Workspace devices Secret %s: %w", secretName, err)
			}
		} else {
			err := r.Create(ctx, &sec)
			if err != nil {
				return fmt.Errorf("create Workspace devices Secret %s: %w", secretName, err)
			}
		}

		attached = append(attached, att.WorkspaceName)
	}

	dev.Status.AttachedWorkspaces = attached

	return nil
}

func buildEndpointStatuses(dev *devicesv1alpha1.Device, endpoints []devicedef.EndpointSpec, ready bool) []devicesv1alpha1.DeviceEndpointStatus {
	svcHost := fmt.Sprintf("%s.%s.svc", deviceServiceName(dev.Name), dev.Namespace)
	out := make([]devicesv1alpha1.DeviceEndpointStatus, 0, len(endpoints))

	for _, ep := range endpoints {
		if ep.Port == DefaultInternalLifecyclePort {
			continue
		}

		out = append(out, devicesv1alpha1.DeviceEndpointStatus{
			Name:           ep.Name,
			Protocol:       ep.Protocol,
			Transport:      ep.Transport,
			Port:           ep.Port,
			Path:           ep.Path,
			ServiceAddress: net.JoinHostPort(svcHost, strconv.Itoa(int(ep.Port))),
			Ready:          ready,
		})
	}

	return out
}

func effectiveIdleTimeout(def *devicesv1alpha1.DeviceDefinition, dev *devicesv1alpha1.Device) time.Duration {
	if dev.Spec.IdleTimeout != nil {
		return dev.Spec.IdleTimeout.Duration
	}

	if def.Spec.Defaults.IdleTimeout != nil {
		return def.Spec.Defaults.IdleTimeout.Duration
	}

	return 0
}

func (r *DeviceReconciler) lifecycleClient() LifecycleClient {
	if r.LifecycleClient != nil {
		return r.LifecycleClient
	}

	return NewGRPCLifecycleClient()
}

func (r *DeviceReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}

	return time.Now()
}
