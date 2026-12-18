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
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonStorageTerminating = "StorageTerminating"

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

func (r *DeviceReconciler) ensureCredentials(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	state := deviceStateFromContext(ctx)

	accessToken, err := r.ensureSecretToken(ctx, scope, deviceTokenSecretName(dev.Name), deviceTokenSecretKey)
	if err != nil {
		return err
	}

	internalToken, err := r.ensureSecretToken(ctx, scope, deviceInternalTokenSecretName(dev.Name), internalTokenSecretKey)
	if err != nil {
		return err
	}

	dev.Status.AccessTokenSecretName = deviceTokenSecretName(dev.Name)
	state.accessToken = accessToken
	state.internalToken = internalToken

	return nil
}

func (r *DeviceReconciler) ensureRuntime(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	state := deviceStateFromContext(ctx)
	plan := state.plan

	if state.existingPod != nil {
		return r.reconcileExistingPod(ctx, scope, state, state.existingPod)
	}

	logger := log.FromContext(ctx)

	adoptedPod, adoptedPVC, adoptedToken, claimed, adoptErr := r.tryAdoptWarmPod(ctx, scope, plan)
	if adoptErr != nil {
		if claimed {
			// Pod ownership already transferred; retry ownership transfer or Resume
			// on the next reconcile instead of leaking the claimed Pod via cold boot.
			return adoptErr
		}

		logger.Info("Skipping DeviceWarmPool adoption, falling back to cold boot", "device", dev.Name, "error", adoptErr.Error())
	}

	if adoptedPod != nil {
		dev.Status.StateVolumeClaimName = adoptedPVC
		conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionTrue, "Ready", "State PVC ready")

		state.pod = adoptedPod
		if adoptedToken != "" {
			state.internalToken = adoptedToken
		}

		return nil
	}

	pvcName := dev.Status.StateVolumeClaimName
	if pvcName == "" {
		pvcName = deviceStatePVCName(dev.Name)
	}

	err := r.ensurePVC(ctx, scope, pvcName, plan)
	if err != nil {
		return err
	}

	dev.Status.StateVolumeClaimName = pvcName
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionTrue, "Ready", "State PVC ready")

	err = r.deleteTerminalColdPodIfPresent(ctx, scope)
	if err != nil {
		return err
	}

	if plan.DesiredGPUTemplate != nil {
		err = ensureGPUTemplate(ctx, scope.Kube(), dev, plan.DesiredGPUTemplate)
		if err != nil {
			return err
		}
	}

	pod, err := r.createColdPod(ctx, scope, pvcName, plan)
	if err != nil {
		return err
	}

	state.pod = pod

	return nil
}

func (r *DeviceReconciler) reconcileExistingPod(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	state *deviceReconcileState,
	pod *corev1.Pod,
) error {
	dev := scope.Object()

	err := r.ensureAdoptedWarmResourcesOwned(ctx, scope, pod)
	if err != nil {
		return err
	}

	tokenSecretName := podInternalTokenSecretName(pod, dev.Name)
	if tokenSecretName != deviceInternalTokenSecretName(dev.Name) {
		tok, err := r.readSecretToken(ctx, scope.Kube(), dev.Namespace, tokenSecretName, internalTokenSecretKey)
		if err != nil {
			return fmt.Errorf("read adopted Pod internal token Secret %s: %w", tokenSecretName, err)
		}

		state.internalToken = tok
	}

	if dev.Status.StateVolumeClaimName == "" {
		if pvcName := warmPodPVCName(pod); pvcName != "" {
			dev.Status.StateVolumeClaimName = pvcName
		}
	}

	if dev.Status.StateVolumeClaimName != "" {
		conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionStorageReady, metav1.ConditionTrue, "Ready", "State PVC ready")
	}

	state.pod = pod

	return nil
}

func (r *DeviceReconciler) tryAdoptWarmPod(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	plan *deviceRuntimePlan,
) (*corev1.Pod, string, string, bool, error) {
	dev := scope.Object()
	if dev.Spec.WarmPoolName == "" {
		return nil, "", "", false, nil
	}

	// Spec §4.4 invariant: Devices resuming an existing PVC or overriding
	// resourceClaims, sidecars, or pod MUST bypass DeviceWarmPool.
	if dev.Status.StateVolumeClaimName != "" ||
		len(dev.Spec.ResourceClaims) > 0 ||
		len(dev.Spec.Sidecars) > 0 ||
		dev.Spec.Pod != nil {
		return nil, "", "", false, nil
	}

	store := warmPoolStore{kube: scope.Kube()}

	pods, err := store.listAvailableByName(ctx, dev.Namespace, dev.Spec.WarmPoolName)
	if err != nil {
		return nil, "", "", false, err
	}

	slices.SortFunc(pods, func(a, b corev1.Pod) int {
		if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return cmp.Compare(a.Name, b.Name)
		}

		if a.CreationTimestamp.Before(&b.CreationTimestamp) {
			return -1
		}

		return 1
	})

	for i := range pods {
		candidate := &pods[i]
		if !candidate.DeletionTimestamp.IsZero() || conditions.IsPodTerminal(candidate) || !conditions.IsPodReady(candidate) {
			continue
		}

		if candidate.Annotations[annotationPoolKeyDigest] != plan.PoolKeyDigest {
			continue
		}

		pvcName := warmPodPVCName(candidate)
		if pvcName == "" {
			continue
		}

		err := scope.Adopt(ctx, candidate, func(p *corev1.Pod) error {
			if p.Labels == nil {
				p.Labels = make(map[string]string)
			}

			p.Labels[labelWarmPoolState] = warmPoolStateClaimed
			p.Labels[labelDeviceName] = dev.Name

			return nil
		})
		if err != nil {
			if apierrors.IsConflict(err) {
				continue
			}

			return nil, "", "", false, fmt.Errorf("claim warm Pod %s: %w", candidate.Name, err)
		}

		// From this point on, candidate is owned by dev. Checkpoint Phase=Paused
		// before companion transfer and Resume so any transient failure retries
		// Resume on the next reconcile before transitioning to Running.
		dev.Status.RuntimePodName = candidate.Name
		dev.Status.StateVolumeClaimName = pvcName
		dev.Status.Phase = devicesv1alpha1.DevicePhasePaused

		err = scope.Checkpoint(ctx)
		if err != nil {
			return nil, "", "", true, fmt.Errorf("checkpoint adopted warm Pod %s: %w", candidate.Name, err)
		}

		err = r.ensureAdoptedWarmResourcesOwned(ctx, scope, candidate)
		if err != nil {
			return nil, "", "", true, err
		}

		tokenSecretName := podInternalTokenSecretName(candidate, dev.Name)

		warmToken, err := r.readSecretToken(ctx, scope.Kube(), dev.Namespace, tokenSecretName, internalTokenSecretKey)
		if err != nil {
			return nil, "", "", true, fmt.Errorf("read warm Pod internal token Secret %s: %w", tokenSecretName, err)
		}

		if candidate.Status.PodIP != "" {
			err = r.lifecycle.Resume(ctx, candidate.Status.PodIP, warmToken)
			if err != nil {
				return nil, "", "", true, fmt.Errorf("resume adopted warm Pod %s: %w", candidate.Name, err)
			}

			deviceStateFromContext(ctx).warmPodResumed = true
		}

		return candidate, pvcName, warmToken, true, nil
	}

	return nil, "", "", false, nil
}

func (r *DeviceReconciler) ensureAdoptedWarmResourcesOwned(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pod *corev1.Pod,
) error {
	if !hasWarmPoolProvenance(pod) {
		return nil
	}

	err := r.adoptWarmPVC(ctx, scope, pod)
	if err != nil {
		return err
	}

	return r.adoptWarmInternalTokenSecret(ctx, scope, pod)
}

func (r *DeviceReconciler) adoptWarmPVC(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pod *corev1.Pod,
) error {
	pvcName := warmPodPVCName(pod)
	if pvcName == "" {
		return nil
	}

	dev := scope.Object()

	pvc, err := scope.Kube().GetOne[*corev1.PersistentVolumeClaim](ctx, types.NamespacedName{
		Namespace: dev.Namespace,
		Name:      pvcName,
	})
	if err != nil {
		return fmt.Errorf("get warm PVC %s: %w", pvcName, err)
	}

	if metav1.IsControlledBy(pvc, dev) {
		return nil
	}

	err = verifyWarmPoolCompanionOwner(pod, pvc, "PVC")
	if err != nil {
		return err
	}

	err = scope.Adopt(ctx, pvc, func(claim *corev1.PersistentVolumeClaim) error {
		if claim.Labels == nil {
			claim.Labels = make(map[string]string)
		}

		claim.Labels[labelWarmPoolState] = warmPoolStateClaimed
		claim.Labels[labelDeviceName] = dev.Name

		return nil
	})
	if err != nil {
		return fmt.Errorf("transfer warm PVC %s: %w", pvc.Name, err)
	}

	return nil
}

func (r *DeviceReconciler) adoptWarmInternalTokenSecret(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pod *corev1.Pod,
) error {
	dev := scope.Object()

	secretName := warmPodInternalTokenSecretName(pod)
	if secretName == "" || secretName == deviceInternalTokenSecretName(dev.Name) {
		return nil
	}

	sec, err := scope.Kube().GetOne[*corev1.Secret](ctx, types.NamespacedName{
		Namespace: dev.Namespace,
		Name:      secretName,
	})
	if err != nil {
		return fmt.Errorf("get warm internal token Secret %s: %w", secretName, err)
	}

	if metav1.IsControlledBy(sec, dev) {
		return nil
	}

	err = verifyWarmPoolCompanionOwner(pod, sec, "Secret")
	if err != nil {
		return err
	}

	err = scope.Adopt(ctx, sec, func(s *corev1.Secret) error {
		if s.Labels == nil {
			s.Labels = make(map[string]string)
		}

		s.Labels[labelWarmPoolState] = warmPoolStateClaimed
		s.Labels[labelDeviceName] = dev.Name

		return nil
	})
	if err != nil {
		return fmt.Errorf("transfer warm internal token Secret %s: %w", sec.Name, err)
	}

	return nil
}

func hasWarmPoolProvenance(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	return pod.Labels[labelWarmPoolName] != "" ||
		pod.Annotations[annotationWarmPoolPVC] != "" ||
		pod.Annotations[annotationWarmPoolInternalTokenSecret] != ""
}

func verifyWarmPoolCompanionOwner(pod *corev1.Pod, obj metav1.Object, kind string) error {
	owner := metav1.GetControllerOf(obj)
	if owner == nil || owner.Kind != "DeviceWarmPool" {
		return fmt.Errorf("refusing to adopt %s %s: controller owner is not DeviceWarmPool", kind, obj.GetName())
	}

	if poolName := pod.Labels[labelWarmPoolName]; poolName != "" && owner.Name != poolName {
		return fmt.Errorf("refusing to adopt %s %s: controlled by DeviceWarmPool %q, expected %q", kind, obj.GetName(), owner.Name, poolName)
	}

	return nil
}

func (r *DeviceReconciler) deleteTerminalColdPodIfPresent(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	key := types.NamespacedName{
		Namespace: dev.Namespace,
		Name:      devicePodName(dev.Name),
	}

	existing, err := scope.Kube().GetCachedOne[*corev1.Pod](ctx, key)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get existing cold Pod %s: %w", key.Name, err)
	}

	if !metav1.IsControlledBy(existing, dev) {
		return nil
	}

	if conditions.IsPodTerminal(existing) || !existing.DeletionTimestamp.IsZero() {
		return scope.Kube().AwaitDeletedOne[*corev1.Pod](ctx, key, suspendAwaitPoll)
	}

	return nil
}

func (r *DeviceReconciler) findActivePod(
	ctx context.Context,
	kube *reconcilex.Kube,
	dev *devicesv1alpha1.Device,
) (*corev1.Pod, error) {
	if dev.Status.RuntimePodName != "" {
		pod, err := kube.GetCachedOne[*corev1.Pod](ctx, types.NamespacedName{
			Namespace: dev.Namespace,
			Name:      dev.Status.RuntimePodName,
		})
		if err == nil {
			if pod.DeletionTimestamp.IsZero() && !conditions.IsPodTerminal(pod) {
				return pod, nil
			}
		} else if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get Device Pod %s: %w", dev.Status.RuntimePodName, err)
		}
	}

	podList, err := kube.ListCachedMany[*corev1.PodList](
		ctx,
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{
			labelDeviceName: dev.Name,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list Device Pods: %w", err)
	}

	for i := range podList.Items {
		pod := &podList.Items[i]
		if pod.DeletionTimestamp.IsZero() && !conditions.IsPodTerminal(pod) {
			return pod, nil
		}
	}

	return nil, nil
}

func (r *DeviceReconciler) ensurePVC(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pvcName string,
	plan *deviceRuntimePlan,
) error {
	dev := scope.Object()
	key := types.NamespacedName{
		Namespace: dev.Namespace,
		Name:      pvcName,
	}

	existing, err := scope.Kube().GetOne[*corev1.PersistentVolumeClaim](ctx, key)
	if err == nil {
		if !existing.DeletionTimestamp.IsZero() || !metav1.IsControlledBy(existing, dev) {
			msg := fmt.Sprintf("Waiting for previous state PVC %q to finish terminating", pvcName)
			if existing.DeletionTimestamp.IsZero() {
				msg = fmt.Sprintf("State PVC %q is controlled by another owner", pvcName)
			}

			conditions.Set(
				&dev.Status.Conditions,
				scope.Generation(),
				devicesv1alpha1.DeviceConditionStorageReady,
				metav1.ConditionFalse,
				reasonStorageTerminating,
				msg,
			)
			conditions.Set(
				&dev.Status.Conditions,
				scope.Generation(),
				devicesv1alpha1.DeviceConditionReady,
				metav1.ConditionFalse,
				reasonStorageTerminating,
				msg,
			)

			return reconcilex.RequeueAfter(suspendAwaitPoll)
		}
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("check existing Device PVC %s: %w", pvcName, err)
	}

	desired := buildDevicePVC(dev.Namespace, pvcName, plan, map[string]string{
		labelDeviceName:       dev.Name,
		labelDeviceDefinition: plan.DefinitionName,
	})

	pvc := new(corev1.PersistentVolumeClaim)
	pvc.Name = pvcName
	pvc.Namespace = dev.Namespace

	_, err = scope.EnsureOwnedOne(ctx, pvc, func(current *corev1.PersistentVolumeClaim) error {
		if current.Labels == nil {
			current.Labels = make(map[string]string)
		}

		current.Labels[labelDeviceName] = dev.Name
		current.Labels[labelDeviceDefinition] = plan.DefinitionName

		// Only populate immutable PVC spec fields on creation.
		if current.CreationTimestamp.IsZero() && len(current.Spec.AccessModes) == 0 {
			current.Spec = desired.Spec
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure Device PVC %s: %w", pvcName, err)
	}

	return nil
}

func ensureGPUTemplate(
	ctx context.Context,
	kube *reconcilex.Kube,
	owner metav1.Object,
	desired *resourcev1.ResourceClaimTemplate,
) error {
	key := types.NamespacedName{
		Namespace: desired.Namespace,
		Name:      desired.Name,
	}

	existing, err := kube.GetOne[*resourcev1.ResourceClaimTemplate](ctx, key)
	if err == nil {
		if !existing.DeletionTimestamp.IsZero() {
			return reconcilex.RequeueAfter(suspendAwaitPoll)
		}

		if !metav1.IsControlledBy(existing, owner) {
			return fmt.Errorf("ResourceClaimTemplate %s is not controlled by %s", desired.Name, owner.GetName())
		}

		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = kube.Client().Create(ctx, desired.DeepCopy())
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return nil
}

func (r *DeviceReconciler) createColdPod(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pvcName string,
	plan *deviceRuntimePlan,
) (*corev1.Pod, error) {
	dev := scope.Object()
	podName := devicePodName(dev.Name)

	pod, err := buildDevicePod(
		dev.Namespace,
		podName,
		pvcName,
		deviceInternalTokenSecretName(dev.Name),
		deviceTokenSecretName(dev.Name),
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
	if err != nil {
		return nil, err
	}

	err = controllerutil.SetControllerReference(dev, pod, scope.Kube().Scheme())
	if err != nil {
		return nil, fmt.Errorf("set Pod owner reference: %w", err)
	}

	err = scope.Kube().Client().Create(ctx, pod)
	if err != nil {
		return nil, fmt.Errorf("create Device Pod %s: %w", pod.Name, err)
	}

	return pod, nil
}

func (r *DeviceReconciler) ensureService(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	endpoints []devicedef.EndpointSpec,
) error {
	dev := scope.Object()
	desired := buildDeviceService(dev, endpoints)

	svc := new(corev1.Service)
	svc.Name = desired.Name
	svc.Namespace = dev.Namespace

	_, err := scope.EnsureOwnedOne(ctx, svc, func(current *corev1.Service) error {
		if current.Labels == nil {
			current.Labels = make(map[string]string)
		}

		current.Labels[labelDeviceName] = dev.Name
		current.Spec.Type = desired.Spec.Type
		current.Spec.Selector = desired.Spec.Selector
		current.Spec.Ports = desired.Spec.Ports

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure Device Service %s: %w", desired.Name, err)
	}

	return nil
}

func (r *DeviceReconciler) ensureSecretToken(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	secretName string,
	key string,
) (string, error) {
	dev := scope.Object()
	sec := new(corev1.Secret)
	sec.Name = secretName
	sec.Namespace = dev.Namespace

	var token string

	_, err := scope.EnsureOwnedOne(ctx, sec, func(current *corev1.Secret) error {
		if current.Labels == nil {
			current.Labels = make(map[string]string)
		}

		current.Labels[labelDeviceName] = dev.Name
		current.Type = corev1.SecretTypeOpaque

		if tok := strings.TrimSpace(string(current.Data[key])); tok != "" {
			token = tok

			return nil
		}

		generated, genErr := generateRandomHex(24)
		if genErr != nil {
			return fmt.Errorf("generate random token: %w", genErr)
		}

		if current.Data == nil {
			current.Data = make(map[string][]byte)
		}

		current.Data[key] = []byte(generated)
		token = generated

		return nil
	})
	if err != nil {
		return "", fmt.Errorf("ensure Secret %s: %w", secretName, err)
	}

	return token, nil
}

func (r *DeviceReconciler) readSecretToken(
	ctx context.Context,
	kube *reconcilex.Kube,
	namespace string,
	secretName string,
	key string,
) (string, error) {
	sec, err := kube.GetOne[*corev1.Secret](ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      secretName,
	})
	if err != nil {
		return "", fmt.Errorf("read Secret %s/%s: %w", namespace, secretName, err)
	}

	return strings.TrimSpace(string(sec.Data[key])), nil
}

func (r *DeviceReconciler) reconcileWorkspaceAttachments(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	accessToken string,
) error {
	dev := scope.Object()
	kubeClient := scope.Kube().Client()

	desiredWorkspaces := make(map[string]struct{}, len(dev.Spec.Attachments))
	for _, att := range dev.Spec.Attachments {
		desiredWorkspaces[att.WorkspaceName] = struct{}{}
	}

	// Prune Workspaces that were previously attached but removed from spec.attachments.
	for _, prevWS := range dev.Status.AttachedWorkspaces {
		if _, stillAttached := desiredWorkspaces[prevWS]; stillAttached {
			continue
		}

		err := r.detachDeviceFromWorkspace(ctx, kubeClient, dev.Namespace, prevWS, dev.Name)
		if err != nil {
			return err
		}
	}

	attached := make([]string, 0, len(dev.Spec.Attachments))
	for _, att := range dev.Spec.Attachments {
		alias := att.Alias
		if alias == "" {
			alias = dev.Name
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

		err := r.upsertWorkspaceAttachment(ctx, kubeClient, dev.Namespace, att.WorkspaceName, entry, accessToken)
		if err != nil {
			return err
		}

		attached = append(attached, att.WorkspaceName)
	}

	dev.Status.AttachedWorkspaces = attached

	return nil
}

func (r *DeviceReconciler) finalizeDevice(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	kubeClient := scope.Kube().Client()

	seen := make(map[string]struct{}, len(dev.Status.AttachedWorkspaces)+len(dev.Spec.Attachments))
	for _, wsName := range dev.Status.AttachedWorkspaces {
		if wsName == "" {
			continue
		}

		seen[wsName] = struct{}{}
	}

	for _, att := range dev.Spec.Attachments {
		if att.WorkspaceName == "" {
			continue
		}

		seen[att.WorkspaceName] = struct{}{}
	}

	for wsName := range seen {
		err := r.detachDeviceFromWorkspace(ctx, kubeClient, dev.Namespace, wsName, dev.Name)
		if err != nil {
			return err
		}
	}

	dev.Status.AttachedWorkspaces = nil

	return nil
}

func (r *DeviceReconciler) upsertWorkspaceAttachment(
	ctx context.Context,
	kubeClient client.Client,
	namespace string,
	workspaceName string,
	entry workspaceDeviceEntry,
	accessToken string,
) error {
	secretName := workspaceDevicesSecretName(workspaceName)
	key := types.NamespacedName{
		Namespace: namespace,
		Name:      secretName,
	}

	err := retry.OnError(retry.DefaultBackoff, isConflictOrAlreadyExists, func() error {
		var sec corev1.Secret

		err := kubeClient.Get(ctx, key, &sec)
		exists := err == nil
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Workspace devices Secret %s: %w", secretName, err)
		}

		var manifest workspaceDeviceManifest
		if exists && len(sec.Data["manifest.json"]) > 0 {
			unmarshalErr := json.Unmarshal(sec.Data["manifest.json"], &manifest)
			if unmarshalErr != nil {
				return fmt.Errorf("unmarshal Workspace devices manifest in Secret %s: %w", secretName, unmarshalErr)
			}
		}

		var previousAlias string

		updated := false
		for i := range manifest.Devices {
			if manifest.Devices[i].Name == entry.Name {
				previousAlias = manifest.Devices[i].Alias
				manifest.Devices[i] = entry
				updated = true

				break
			}
		}

		if !updated {
			manifest.Devices = append(manifest.Devices, entry)
		}

		manifestBytes, marshalErr := json.Marshal(manifest)
		if marshalErr != nil {
			return fmt.Errorf("marshal workspace device manifest: %w", marshalErr)
		}

		if !exists {
			sec = corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
					Name:      secretName,
					Namespace: namespace,
					Labels: map[string]string{
						labelWorkspaceDevices: workspaceName,
					},
				},
				Type: corev1.SecretTypeOpaque,
				Data: make(map[string][]byte),
			}
		}

		if sec.Data == nil {
			sec.Data = make(map[string][]byte)
		}

		if previousAlias != "" && previousAlias != entry.Alias {
			delete(sec.Data, "token-"+previousAlias)
		}

		sec.Data["manifest.json"] = manifestBytes
		sec.Data["token-"+entry.Alias] = []byte(accessToken)

		if exists {
			updateErr := kubeClient.Update(ctx, &sec)
			if updateErr != nil {
				return fmt.Errorf("update Workspace devices Secret %s: %w", secretName, updateErr)
			}

			return nil
		}

		createErr := kubeClient.Create(ctx, &sec)
		if createErr != nil {
			return fmt.Errorf("create Workspace devices Secret %s: %w", secretName, createErr)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("upsert Workspace attachment %s: %w", workspaceName, err)
	}

	return nil
}

func (r *DeviceReconciler) detachDeviceFromWorkspace(
	ctx context.Context,
	kubeClient client.Client,
	namespace string,
	workspaceName string,
	deviceName string,
) error {
	secretName := workspaceDevicesSecretName(workspaceName)
	key := types.NamespacedName{
		Namespace: namespace,
		Name:      secretName,
	}

	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var sec corev1.Secret

		err := kubeClient.Get(ctx, key, &sec)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}

			return fmt.Errorf("get Workspace devices Secret %s: %w", secretName, err)
		}

		if len(sec.Data["manifest.json"]) == 0 {
			return nil
		}

		var manifest workspaceDeviceManifest

		err = json.Unmarshal(sec.Data["manifest.json"], &manifest)
		if err != nil {
			return fmt.Errorf("unmarshal Workspace devices manifest in Secret %s: %w", secretName, err)
		}

		filtered := make([]workspaceDeviceEntry, 0, len(manifest.Devices))
		removed := false

		for _, entry := range manifest.Devices {
			if entry.Name == deviceName {
				removed = true

				delete(sec.Data, "token-"+entry.Alias)

				continue
			}

			filtered = append(filtered, entry)
		}

		if !removed {
			return nil
		}

		manifest.Devices = filtered

		manifestBytes, err := json.Marshal(manifest)
		if err != nil {
			return fmt.Errorf("marshal workspace device manifest: %w", err)
		}

		sec.Data["manifest.json"] = manifestBytes

		err = kubeClient.Update(ctx, &sec)
		if err != nil {
			return fmt.Errorf("update Workspace devices Secret %s: %w", secretName, err)
		}

		return nil
	})
}

func podInternalTokenSecretName(pod *corev1.Pod, deviceName string) string {
	if secretName := warmPodInternalTokenSecretName(pod); secretName != "" {
		return secretName
	}

	return deviceInternalTokenSecretName(deviceName)
}

func generateRandomHex(numBytes int) (string, error) {
	raw := make([]byte, numBytes)
	_, err := rand.Read(raw)
	if err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}

	return hex.EncodeToString(raw), nil
}

func isConflictOrAlreadyExists(err error) bool {
	return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
}
