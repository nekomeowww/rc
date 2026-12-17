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
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/deviceproto"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

const (
	defaultDeviceStateSize  = "10Gi"
	defaultRequeueAfter     = 10 * time.Second
	suspendRequeueAfter     = 2 * time.Second
	activityQueryTimeout    = 5 * time.Second
	accessTokenRandomBytes  = 24
	deviceTokenSecretSuffix = "-device-token"
	deviceStatePVCPrefix    = "device-"
	deviceStatePVCSuffix    = "-state"
	deviceServicePrefix     = "device-"
)

var sharedActivityHTTPClient = &http.Client{
	Timeout: activityQueryTimeout,
}

// ActivityChecker queries a running Device Pod for its latest control API and stream activity.
type ActivityChecker interface {
	FetchActivity(ctx context.Context, podIP string, port int32, token string) (*deviceproto.ActivityResponse, error)
}

type httpActivityChecker struct{}

func (httpActivityChecker) FetchActivity(ctx context.Context, podIP string, port int32, token string) (*deviceproto.ActivityResponse, error) {
	queryCtx, cancel := context.WithTimeout(ctx, activityQueryTimeout)
	defer cancel()

	baseURL := "http://" + net.JoinHostPort(podIP, strconv.Itoa(int(port)))
	protoClient := deviceproto.NewClient(
		baseURL,
		deviceproto.WithToken(token),
		deviceproto.WithHTTPClient(sharedActivityHTTPClient),
	)

	act, err := protoClient.FetchActivity(queryCtx)
	if err != nil {
		return nil, fmt.Errorf("query device activity at %s: %w", baseURL, err)
	}

	return act, nil
}

// DeviceReconciler reconciles Device objects.
type DeviceReconciler struct {
	client.Client

	Scheme       *runtime.Scheme
	Drivers      *DriverRegistry
	GPUResources GPUResourceNames
	RCKubeImage  string
	Activity     ActivityChecker
	Clock        func() time.Time
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/finalizers,verbs=update
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;secrets;services,verbs=get;list;watch;create;update;patch;delete

func (r *DeviceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var device devicesv1alpha1.Device

	err := r.Get(ctx, req.NamespacedName, &device)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !device.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	now := r.now()
	device.Status.ObservedGeneration = device.Generation

	var def devicesv1alpha1.DeviceDefinition

	err = r.Get(ctx, types.NamespacedName{Name: device.Spec.DefinitionRef.Name}, &def)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return r.failStatus(ctx, &device, devicesv1alpha1.DeviceConditionDefinitionResolved, "DefinitionNotFound",
				fmt.Sprintf("DeviceDefinition %q was not found", device.Spec.DefinitionRef.Name))
		}

		return ctrl.Result{}, fmt.Errorf("get DeviceDefinition %q: %w", device.Spec.DefinitionRef.Name, err)
	}

	drivers := r.Drivers
	if drivers == nil {
		drivers = NewDefaultDriverRegistry()
	}

	planner, ok := drivers.Lookup(def.Spec.Driver)
	if !ok {
		return r.failStatus(ctx, &device, devicesv1alpha1.DeviceConditionDefinitionResolved, "UnsupportedDriver",
			fmt.Sprintf("Device driver %q is not registered", def.Spec.Driver))
	}

	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionDefinitionResolved, metav1.ConditionTrue, "Resolved",
		fmt.Sprintf("Resolved DeviceDefinition %q (%s/%s)", def.Name, def.Spec.Platform, def.Spec.Driver))
	device.Status.Platform = def.Spec.Platform
	device.Status.Driver = def.Spec.Driver
	device.Status.Model = def.Spec.Model
	device.Status.ControlPort = deviceproto.DefaultControlPort
	device.Status.StreamPort = resolveStreamConfig(&device).port

	attached, err := r.resolveAttachedWorkspaces(ctx, &device)
	if err != nil {
		return ctrl.Result{}, err
	}

	device.Status.AttachedWorkspaces = attached

	// Resolve adoption before provisioning cold resources.
	adopted, err := r.tryAdoptWarmPod(ctx, &device)
	if err != nil {
		return ctrl.Result{}, err
	}

	if adopted != nil {
		device.Status.RuntimePodName = adopted.Name
	}

	tokenSecretName, tokenValue, err := r.ensureAccessTokenSecret(ctx, &device)
	if err != nil {
		return ctrl.Result{}, err
	}

	device.Status.AccessTokenSecretName = tokenSecretName

	svcName, err := r.ensureDeviceService(ctx, &device)
	if err != nil {
		return ctrl.Result{}, err
	}

	device.Status.ServiceName = svcName
	svcHost := fmt.Sprintf("%s.%s.svc.cluster.local", svcName, device.Namespace)
	device.Status.ControlEndpoint = "http://" + net.JoinHostPort(svcHost, strconv.Itoa(int(device.Status.ControlPort)))
	device.Status.StreamEndpoint = "http://" + net.JoinHostPort(svcHost, strconv.Itoa(int(device.Status.StreamPort)))

	pvc, err := r.ensureStatePVC(ctx, &device, &def)
	if err != nil {
		return ctrl.Result{}, err
	}

	device.Status.StateVolumeClaimName = pvc.Name

	desiredState := device.Spec.DesiredState
	if desiredState == "" {
		desiredState = devicesv1alpha1.DeviceDesiredStateRunning
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStateSuspended {
		return r.reconcileSuspended(ctx, &device, now)
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStatePaused {
		return r.reconcilePaused(ctx, &device)
	}

	if pvc.Status.Phase == corev1.ClaimBound {
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionTrue, "Bound",
			fmt.Sprintf("State PVC %q is bound", pvc.Name))
	} else {
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionFalse, "Provisioning",
			fmt.Sprintf("Waiting for state PVC %q to bind", pvc.Name))
	}

	pod, created, err := r.ensureRuntimePod(ctx, &device, &def, planner, pvc.Name, tokenSecretName)
	if err != nil {
		return ctrl.Result{}, err
	}

	if created {
		log.Info("Created Device Pod", "device", device.Name, "pod", pod.Name)
	}

	device.Status.RuntimePodName = pod.Name
	device.Status.RuntimePodIP = pod.Status.PodIP

	if !conditions.IsPodReady(pod) {
		device.Status.Phase = devicesv1alpha1.DevicePhaseBooting
		if pvc.Status.Phase != corev1.ClaimBound && pod.Status.Phase == "" {
			device.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
		}

		progressMsg := describePodProgress(pod)
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Booting", progressMsg)
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionStreamReady, metav1.ConditionFalse, "WaitingForRuntime",
			"Display stream starts once runtime container is ready")
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Booting", progressMsg)

		err := r.Status().Update(ctx, &device)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update booting Device status: %w", err)
		}

		return ctrl.Result{RequeueAfter: defaultRequeueAfter}, nil
	}

	if device.Status.RunningSince == nil {
		t := metav1.NewTime(now)
		device.Status.RunningSince = &t
	}

	if device.Status.LastActivityTime == nil {
		t := metav1.NewTime(now)
		device.Status.LastActivityTime = &t
	}

	device.Status.SuspendedAt = nil
	device.Status.Phase = devicesv1alpha1.DevicePhaseRunning

	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Running",
		fmt.Sprintf("Device Pod %q is ready", pod.Name))
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionStreamReady, metav1.ConditionTrue, "Available",
		fmt.Sprintf("Stream endpoint listening on port %d", device.Status.StreamPort))
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready",
		"Device is running and ready for control and streaming")

	requeueAfter, suspended, err := r.evaluateIdleAndMaxRun(ctx, &device, &def, tokenValue, now)
	if err != nil {
		return ctrl.Result{}, err
	}

	if suspended {
		return ctrl.Result{RequeueAfter: suspendRequeueAfter}, nil
	}

	err = r.Status().Update(ctx, &device)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update running Device status: %w", err)
	}

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// SetupWithManager registers the DeviceReconciler with the controller-runtime Manager.
func (r *DeviceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	err := ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.Device{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.Service{}).
		Named("device").
		Complete(r)
	if err != nil {
		return fmt.Errorf("setup device controller: %w", err)
	}

	return nil
}

func (r *DeviceReconciler) evaluateIdleAndMaxRun(
	ctx context.Context,
	device *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
	token string,
	now time.Time,
) (time.Duration, bool, error) {
	if device.Spec.MaxRunDuration != nil && device.Spec.MaxRunDuration.Duration > 0 && device.Status.RunningSince != nil {
		deadline := device.Status.RunningSince.Add(device.Spec.MaxRunDuration.Duration)
		if !now.Before(deadline) {
			err := r.requestSuspend(ctx, device)
			if err != nil {
				return 0, false, err
			}

			return 0, true, nil
		}
	}

	idleTimeout := resolveIdleTimeout(device, def)
	if idleTimeout <= 0 || device.Status.LastActivityTime == nil {
		return 0, false, nil
	}

	lastActive := latestRecordedActivity(device)

	deadline := lastActive.Add(idleTimeout)
	if now.Before(deadline) {
		return deadline.Sub(now), false, nil
	}

	requeueAfter, stillActive := r.probeLiveActivity(ctx, device, token, lastActive, idleTimeout, now)
	if stillActive {
		return requeueAfter, false, nil
	}

	err := r.requestSuspend(ctx, device)
	if err != nil {
		return 0, false, err
	}

	return 0, true, nil
}

func (r *DeviceReconciler) probeLiveActivity(
	ctx context.Context,
	device *devicesv1alpha1.Device,
	token string,
	lastActive time.Time,
	idleTimeout time.Duration,
	now time.Time,
) (time.Duration, bool) {
	if device.Status.RuntimePodIP == "" {
		return 0, false
	}

	checker := r.Activity
	if checker == nil {
		checker = httpActivityChecker{}
	}

	act, err := checker.FetchActivity(ctx, device.Status.RuntimePodIP, device.Status.ControlPort, token)
	if err != nil || act == nil {
		// An unanswered probe is unknown activity, not evidence of idleness.
		// MaxRunDuration is checked first and still bounds the running lifetime.
		t := metav1.NewTime(now)
		device.Status.LastActivityTime = &t

		return idleTimeout, true
	}

	device.Status.ActiveStreams = act.ActiveStreams
	if act.LastActivity != nil && act.LastActivity.After(lastActive) {
		t := metav1.NewTime(*act.LastActivity)
		device.Status.LastActivityTime = &t
		lastActive = *act.LastActivity
	}

	if act.LastStreamActivity != nil {
		t := metav1.NewTime(*act.LastStreamActivity)
		device.Status.LastStreamActivityTime = &t

		if act.LastStreamActivity.After(lastActive) {
			lastActive = *act.LastStreamActivity
		}
	}

	if act.ActiveStreams > 0 {
		t := metav1.NewTime(now)
		device.Status.LastStreamActivityTime = &t

		return idleTimeout, true
	}

	nextDeadline := lastActive.Add(idleTimeout)
	if now.Before(nextDeadline) {
		return nextDeadline.Sub(now), true
	}

	return 0, false
}

func (r *DeviceReconciler) requestSuspend(ctx context.Context, device *devicesv1alpha1.Device) error {
	patch := client.MergeFrom(device.DeepCopy())

	device.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended

	err := r.Patch(ctx, device, patch)
	if err != nil {
		return fmt.Errorf("patch Device %s/%s to Suspended: %w", device.Namespace, device.Name, err)
	}

	return nil
}

func (r *DeviceReconciler) reconcileSuspended(ctx context.Context, device *devicesv1alpha1.Device, now time.Time) (ctrl.Result, error) {
	var pod corev1.Pod

	podName := device.Status.RuntimePodName
	if podName == "" {
		podName = device.Name
	}

	err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: podName}, &pod)
	if err == nil {
		delErr := r.Delete(ctx, &pod)
		if delErr != nil && !apierrors.IsNotFound(delErr) {
			return ctrl.Result{}, fmt.Errorf("delete Device Pod %s/%s: %w", device.Namespace, pod.Name, delErr)
		}

		device.Status.Phase = devicesv1alpha1.DevicePhaseSuspending
		conditions.Set(&device.Status.Conditions, device.Generation,
			devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspending",
			"Terminating Device Pod while retaining state storage")

		err := r.Status().Update(ctx, device)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("update suspending Device status: %w", err)
		}

		return ctrl.Result{RequeueAfter: suspendRequeueAfter}, nil
	}

	if !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get Device Pod %s/%s: %w", device.Namespace, device.Name, err)
	}

	device.Status.RuntimePodName = ""
	device.Status.RuntimePodIP = ""
	device.Status.RunningSince = nil

	device.Status.ActiveStreams = 0
	if device.Status.SuspendedAt == nil {
		t := metav1.NewTime(now)
		device.Status.SuspendedAt = &t
	}

	device.Status.Phase = devicesv1alpha1.DevicePhaseSuspended
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspended",
		"Device runtime is suspended")
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionStreamReady, metav1.ConditionFalse, "Suspended",
		"Display stream is stopped while suspended")
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspended",
		"Device is suspended with state retained")

	err = r.Status().Update(ctx, device)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update suspended Device status: %w", err)
	}

	return ctrl.Result{}, nil
}

func (r *DeviceReconciler) resolveAttachedWorkspaces(ctx context.Context, device *devicesv1alpha1.Device) ([]string, error) {
	if len(device.Spec.Attachments) == 0 {
		return nil, nil
	}

	attached := make([]string, 0, len(device.Spec.Attachments))
	for _, att := range device.Spec.Attachments {
		if att.WorkspaceName == "" || slices.Contains(attached, att.WorkspaceName) {
			continue
		}

		var ws workspacesv1alpha1.Workspace

		err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: att.WorkspaceName}, &ws)
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}

			return nil, fmt.Errorf("get attached Workspace %s/%s: %w", device.Namespace, att.WorkspaceName, err)
		}

		attached = append(attached, ws.Name)
	}

	return attached, nil
}

func (r *DeviceReconciler) ensureDeviceService(ctx context.Context, device *devicesv1alpha1.Device) (string, error) {
	svcName := deviceServicePrefix + device.Name

	var existing corev1.Service

	err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: svcName}, &existing)
	if err == nil {
		return svcName, nil
	}

	if !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("get Device Service %s/%s: %w", device.Namespace, svcName, err)
	}

	streamPort := resolveStreamConfig(device).port

	svc := &corev1.Service{
		Name:      svcName,
		Namespace: device.Namespace,
		Labels: map[string]string{
			labelManagedBy:  controllerManagerTag,
			labelDeviceName: device.Name,
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Selector: map[string]string{
				labelDeviceName: device.Name,
			},
			Ports: []corev1.ServicePort{
				{
					Name:       "control",
					Port:       deviceproto.DefaultControlPort,
					TargetPort: intstr.FromInt32(deviceproto.DefaultControlPort),
					Protocol:   corev1.ProtocolTCP,
				},
				{
					Name:       "stream",
					Port:       streamPort,
					TargetPort: intstr.FromInt32(streamPort),
					Protocol:   corev1.ProtocolTCP,
				},
			},
		},
	}

	err = controllerutil.SetControllerReference(device, svc, r.Scheme)
	if err != nil {
		return "", fmt.Errorf("set owner reference on Device Service %s: %w", svcName, err)
	}

	err = r.Create(ctx, svc)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return "", fmt.Errorf("create Device Service %s/%s: %w", device.Namespace, svcName, err)
	}

	return svcName, nil
}

func (r *DeviceReconciler) ensureAccessTokenSecret(ctx context.Context, device *devicesv1alpha1.Device) (string, string, error) {
	secretName := device.Status.AccessTokenSecretName
	if secretName == "" {
		secretName = device.Name + deviceTokenSecretSuffix
	}

	var existing corev1.Secret

	err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: secretName}, &existing)
	if err == nil {
		return secretName, string(existing.Data[deviceproto.AccessTokenSecretKey]), nil
	}

	if !apierrors.IsNotFound(err) {
		return "", "", fmt.Errorf("get Device token Secret %s/%s: %w", device.Namespace, secretName, err)
	}

	raw := make([]byte, accessTokenRandomBytes)

	_, err = rand.Read(raw)
	if err != nil {
		return "", "", fmt.Errorf("generate device access token: %w", err)
	}

	token := hex.EncodeToString(raw)

	secret := &corev1.Secret{
		Name:      secretName,
		Namespace: device.Namespace,
		Labels: map[string]string{
			labelManagedBy:  controllerManagerTag,
			labelDeviceName: device.Name,
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			deviceproto.AccessTokenSecretKey: []byte(token),
		},
	}

	err = controllerutil.SetControllerReference(device, secret, r.Scheme)
	if err != nil {
		return "", "", fmt.Errorf("set owner reference on Device token Secret %s: %w", secretName, err)
	}

	err = r.Create(ctx, secret)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			getErr := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: secretName}, &existing)
			if getErr != nil {
				return "", "", fmt.Errorf("re-fetch Device token Secret %s: %w", secretName, getErr)
			}

			return secretName, string(existing.Data[deviceproto.AccessTokenSecretKey]), nil
		}

		return "", "", fmt.Errorf("create Device token Secret %s: %w", secretName, err)
	}

	return secretName, token, nil
}

func (r *DeviceReconciler) ensureStatePVC(
	ctx context.Context,
	device *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
) (*corev1.PersistentVolumeClaim, error) {
	pvcName := device.Status.StateVolumeClaimName
	if pvcName == "" {
		pvcName = deviceStatePVCPrefix + device.Name + deviceStatePVCSuffix
	}

	var existing corev1.PersistentVolumeClaim

	err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: pvcName}, &existing)
	if err == nil {
		return &existing, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get Device state PVC %s/%s: %w", device.Namespace, pvcName, err)
	}

	size := resource.MustParse(defaultDeviceStateSize)
	if def.Spec.Defaults.StorageSize != nil && !def.Spec.Defaults.StorageSize.IsZero() {
		size = *def.Spec.Defaults.StorageSize
	}

	if device.Spec.Storage != nil && device.Spec.Storage.Size != nil && !device.Spec.Storage.Size.IsZero() {
		size = *device.Spec.Storage.Size
	}

	storageClass := def.Spec.Defaults.StorageClassName
	if device.Spec.Storage != nil && device.Spec.Storage.StorageClassName != nil {
		storageClass = device.Spec.Storage.StorageClassName
	}

	volumeMode := def.Spec.Defaults.VolumeMode
	if device.Spec.Storage != nil && device.Spec.Storage.VolumeMode != nil {
		volumeMode = device.Spec.Storage.VolumeMode
	}

	pvc := &corev1.PersistentVolumeClaim{
		Name:      pvcName,
		Namespace: device.Namespace,
		Labels: map[string]string{
			labelManagedBy:  controllerManagerTag,
			labelDeviceName: device.Name,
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

	err = controllerutil.SetControllerReference(device, pvc, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set owner reference on Device state PVC %s: %w", pvcName, err)
	}

	err = r.Create(ctx, pvc)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			getErr := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: pvcName}, &existing)
			if getErr != nil {
				return nil, fmt.Errorf("re-fetch Device state PVC %s: %w", pvcName, getErr)
			}

			return &existing, nil
		}

		return nil, fmt.Errorf("create Device state PVC %s: %w", pvcName, err)
	}

	return pvc, nil
}

func (r *DeviceReconciler) ensureRuntimePod(
	ctx context.Context,
	device *devicesv1alpha1.Device,
	def *devicesv1alpha1.DeviceDefinition,
	planner DriverPlanner,
	pvcName string,
	tokenSecretName string,
) (*corev1.Pod, bool, error) {
	podName := device.Status.RuntimePodName
	if podName == "" {
		podName = device.Name
	}

	var existing corev1.Pod

	err := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: podName}, &existing)
	if err == nil {
		return &existing, false, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, false, fmt.Errorf("get Device Pod %s/%s: %w", device.Namespace, podName, err)
	}

	pod, err := planner.PlanPod(PodPlanInput{
		Device:          device,
		Definition:      def,
		StatePVCName:    pvcName,
		TokenSecretName: tokenSecretName,
		RCKubeImage:     r.RCKubeImage,
		GPUResources:    r.GPUResources,
	})
	if err != nil {
		return nil, false, err
	}

	err = controllerutil.SetControllerReference(device, pod, r.Scheme)
	if err != nil {
		return nil, false, fmt.Errorf("set owner reference on Device Pod %s: %w", pod.Name, err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			getErr := r.Get(ctx, types.NamespacedName{Namespace: device.Namespace, Name: device.Name}, &existing)
			if getErr != nil {
				return nil, false, fmt.Errorf("re-fetch Device Pod %s: %w", device.Name, getErr)
			}

			return &existing, false, nil
		}

		return nil, false, fmt.Errorf("create Device Pod %s: %w", pod.Name, err)
	}

	return pod, true, nil
}

func (r *DeviceReconciler) tryAdoptWarmPod(ctx context.Context, device *devicesv1alpha1.Device) (*corev1.Pod, error) {
	// A retained state volume means this Device is resuming its own runtime
	// and must not consume another warm slot.
	if device.Spec.WarmPoolName == "" || device.Status.StateVolumeClaimName != "" ||
		device.Spec.DesiredState == devicesv1alpha1.DeviceDesiredStateSuspended ||
		device.Spec.DesiredState == devicesv1alpha1.DeviceDesiredStatePaused {
		return nil, nil
	}

	// A cold Pod may already exist after a failed status update.
	var existing corev1.Pod

	err := r.Get(ctx, client.ObjectKeyFromObject(device), &existing)
	if err == nil {
		return nil, nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get existing Device Pod before adoption: %w", err)
	}

	var pool devicesv1alpha1.DeviceWarmPool

	err = r.Get(ctx, client.ObjectKey{Namespace: device.Namespace, Name: device.Spec.WarmPoolName}, &pool)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("get DeviceWarmPool for adoption: %w", err)
	}

	var podList corev1.PodList

	err = r.List(ctx, &podList,
		client.InNamespace(device.Namespace),
		client.MatchingLabels{
			labelWarmPool: device.Spec.WarmPoolName,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list warm Pods in pool %q: %w", device.Spec.WarmPoolName, err)
	}

	var candidate *corev1.Pod

	for i := range podList.Items {
		pod := &podList.Items[i]
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}

		// Recover a claim whose resource transfer or status update was interrupted.
		if metav1.IsControlledBy(pod, device) {
			candidate = pod
			break
		}

		if pod.Labels[labelWarmState] != warmStateAvailable || !metav1.IsControlledBy(pod, &pool) {
			continue
		}

		if conditions.IsPodReady(pod) {
			candidate = pod
			// Continue looking for an already claimed Pod before taking a new slot.
			continue
		}

		if candidate == nil {
			candidate = pod
		}
	}

	if candidate == nil {
		return nil, nil
	}

	patch := client.MergeFromWithOptions(candidate.DeepCopy(), client.MergeFromWithOptimisticLock{})
	candidate.Labels[labelDeviceName] = device.Name
	candidate.Labels[labelWarmState] = warmStateClaimed
	candidate.OwnerReferences = nil

	err = controllerutil.SetControllerReference(device, candidate, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("transfer owner reference on warm Pod %s: %w", candidate.Name, err)
	}

	err = r.Patch(ctx, candidate, patch)
	if err != nil {
		return nil, fmt.Errorf("claim warm Pod %s for Device %s: %w", candidate.Name, device.Name, err)
	}

	for _, vol := range candidate.Spec.Volumes {
		var (
			obj  client.Object
			name string
		)

		switch {
		case vol.Name == deviceStateVolumeName && vol.PersistentVolumeClaim != nil:
			name = vol.PersistentVolumeClaim.ClaimName
			device.Status.StateVolumeClaimName = name
			obj = &corev1.PersistentVolumeClaim{}
		case vol.Name == deviceTokenVolumeName && vol.Secret != nil:
			name = vol.Secret.SecretName
			device.Status.AccessTokenSecretName = name
			obj = &corev1.Secret{}
		default:
			continue
		}

		err = r.Get(ctx, client.ObjectKey{Namespace: device.Namespace, Name: name}, obj)
		if err != nil {
			return nil, fmt.Errorf("get warm resource %s: %w", name, err)
		}

		if metav1.IsControlledBy(obj, device) {
			continue
		}

		if !metav1.IsControlledBy(obj, &pool) {
			return nil, fmt.Errorf("warm resource %s is not owned by DeviceWarmPool %s", name, pool.Name)
		}

		obj.SetOwnerReferences(nil)

		err = controllerutil.SetControllerReference(device, obj, r.Scheme)
		if err != nil {
			return nil, fmt.Errorf("set Device owner on warm resource %s: %w", name, err)
		}

		err = r.Update(ctx, obj)
		if err != nil {
			return nil, fmt.Errorf("transfer warm resource %s: %w", name, err)
		}
	}

	return candidate, nil
}

func (r *DeviceReconciler) reconcilePaused(ctx context.Context, device *devicesv1alpha1.Device) (ctrl.Result, error) {
	device.Status.Phase = devicesv1alpha1.DevicePhasePaused
	conditions.Set(&device.Status.Conditions, device.Generation,
		devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Paused",
		"Device is paused at 0% CPU and ready for sub-300ms resume")

	err := r.Status().Update(ctx, device)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update paused Device status: %w", err)
	}

	return ctrl.Result{}, nil
}

func (r *DeviceReconciler) failStatus(
	ctx context.Context,
	device *devicesv1alpha1.Device,
	condType string,
	reason string,
	message string,
) (ctrl.Result, error) {
	device.Status.Phase = devicesv1alpha1.DevicePhaseFailed
	conditions.Set(&device.Status.Conditions, device.Generation, condType, metav1.ConditionFalse, reason, message)
	conditions.Set(&device.Status.Conditions, device.Generation, devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, reason, message)

	err := r.Status().Update(ctx, device)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("update failed Device status: %w", err)
	}

	return ctrl.Result{RequeueAfter: defaultRequeueAfter}, nil
}

func (r *DeviceReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock()
	}

	return time.Now()
}

func latestRecordedActivity(device *devicesv1alpha1.Device) time.Time {
	last := device.Status.LastActivityTime.Time
	if device.Status.LastStreamActivityTime != nil && device.Status.LastStreamActivityTime.After(last) {
		return device.Status.LastStreamActivityTime.Time
	}

	return last
}

func resolveIdleTimeout(device *devicesv1alpha1.Device, def *devicesv1alpha1.DeviceDefinition) time.Duration {
	if device.Spec.IdleTimeout != nil {
		return device.Spec.IdleTimeout.Duration
	}

	if def.Spec.Defaults.IdleTimeout != nil {
		return def.Spec.Defaults.IdleTimeout.Duration
	}

	return 0
}

func describePodProgress(pod *corev1.Pod) string {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse && cond.Message != "" {
			return "Scheduling pending: " + cond.Message
		}
	}

	for _, cs := range pod.Status.InitContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			return fmt.Sprintf("Init container %s: %s", cs.Name, cs.State.Waiting.Reason)
		}
	}

	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			return fmt.Sprintf("Container %s: %s", cs.Name, cs.State.Waiting.Reason)
		}
	}

	return fmt.Sprintf("Pod phase %s", pod.Status.Phase)
}
