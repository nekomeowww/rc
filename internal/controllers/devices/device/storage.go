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

package devicectrl

import (
	"cmp"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// stateClaimName is the PVC that holds the Device's writable state: the one
// status records, else the one the Pod mounts, else the Device's own.
func (s *pass) stateClaimName() string {
	dev := s.Object()

	switch {
	case dev.Status.StateVolumeClaimName != "":
		return dev.Status.StateVolumeClaimName
	case deviceobj.WarmPodPVCName(s.pod) != "":
		return deviceobj.WarmPodPVCName(s.pod)
	default:
		return deviceobj.DeviceStatePVCName(dev.Name)
	}
}

// StoragePhase owns StorageReady: it claims a warm replica or creates the
// state PVC.
type StoragePhase struct{}

// NewStoragePhaseParams are the dependencies of StoragePhase: it has none.
type NewStoragePhaseParams struct{}

// NewStoragePhase returns the constructor of StoragePhase.
func NewStoragePhase() func(NewStoragePhaseParams) (*StoragePhase, error) {
	return func(NewStoragePhaseParams) (*StoragePhase, error) {
		return &StoragePhase{}, nil
	}
}

// Observe reports whether the state PVC exists and belongs to the
// Device.
func (p *StoragePhase) Observe(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()
	name := run.stateClaimName()

	pvc, err := run.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: dev.Namespace, Name: name})
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get state PVC %s: %w", name, err)
	}

	run.pvc = pvc

	return run.storageObservation(), nil
}

func (s *pass) storageObservation() reconcilex.Observation {
	dev := s.Object()
	pvc := s.pvc
	name := s.stateClaimName()

	switch {
	case s.claimInFlight != "":
		return reconcilex.Unknown(reasonClaimInFlight, "Waiting for the cache to show warm Pod %s as claimed", s.claimInFlight)
	case pvc == nil:
		return reconcilex.Unhealthy(reasonPVCMissing, "State PVC %q does not exist", name)
	case !pvc.DeletionTimestamp.IsZero():
		return reconcilex.Unhealthy(reasonStorageTerminating, "Waiting for previous state PVC %q to finish terminating", name)
	case !metav1.IsControlledBy(pvc, dev):
		return reconcilex.Unhealthy(reasonStorageConflict, "State PVC %q is controlled by another owner", name)
	}

	dev.Status.StateVolumeClaimName = name

	return reconcilex.Healthy(reasonReady, "State PVC %q ready", name)
}

// Act gives a Device without storage its state PVC when it is not
// suspended: a matching warm replica's PVC, claimed together with its Pod,
// or a new PVC of its own. For
// a claimed warm Pod, it moves the companion PVC and token Secret to the
// Device.
func (p *StoragePhase) Act(run *pass) (reconcilex.Observation, error) {
	if run.claimInFlight != "" {
		return reconcilex.Observation{}, nil
	}

	if run.pod == nil && run.pvc == nil {
		// A suspended Device takes no storage: a warm replica it claimed
		// would lose its Pod at once, and a PVC of its own would keep it
		// from claiming a replica when it resumes.
		if desiredState(run.Object()) == devicesv1alpha1.DeviceDesiredStateSuspended {
			return reconcilex.Unhealthy(reasonSuspended, "State PVC is provisioned when the Device resumes"), nil
		}

		claimed, err := run.claimWarmPod()
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if !claimed {
			return run.createStatePVC()
		}
	}

	if run.pod != nil && deviceobj.HasWarmPoolProvenance(run.pod) {
		err := run.ownWarmCompanions(run.pod)
		if err != nil {
			return reconcilex.Observation{}, reconcilex.Fail(reasonWarmClaimRefused, err)
		}
	}

	return run.storageObservation(), nil
}

func (s *pass) createStatePVC() (reconcilex.Observation, error) {
	dev := s.Object()
	name := s.stateClaimName()

	pvc := deviceobj.BuildPVC(dev.Namespace, name, s.plan, map[string]string{
		deviceobj.LabelDeviceName:       dev.Name,
		deviceobj.LabelDeviceDefinition: s.plan.DefinitionName,
	})

	err := s.Create(pvc)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create state PVC %s: %w", name, err)
	}

	s.pvc = pvc

	return s.storageObservation(), nil
}

// warmEligible reports whether the Device may claim a warm replica.
//
// NOTICE: spec §4.4 invariant: a Device that resumes an existing PVC or sets
// resourceClaims, sidecars, or pod bypasses DeviceWarmPool, because a warm
// replica was built without them.
func warmEligible(dev *devicesv1alpha1.Device) bool {
	return dev.Spec.WarmPoolName != "" &&
		dev.Status.StateVolumeClaimName == "" &&
		len(dev.Spec.ResourceClaims) == 0 &&
		len(dev.Spec.Sidecars) == 0 &&
		dev.Spec.Pod == nil
}

// claimWarmPod claims the oldest Ready warm replica that runs the plan (pool
// key and Pod Manifest), by moving the Pod to the Device with a
// resourceVersion-guarded update (Pass.Adopt). A replica another Device
// claimed first is a conflict and the next candidate is tried.
//
// NOTICE: the claim update is the write-ahead record; no status write comes
// first. A claimed Pod carries the Device's label and owner reference, so a
// crash before the status write cannot lose it: findPods finds it again by
// label. Within the process, Pass.Adopt makes findPods see the claim before
// the cache does, so a pass whose status write conflicted does not claim a
// second replica.
func (s *pass) claimWarmPod() (bool, error) {
	dev := s.Object()
	if !warmEligible(dev) {
		return false, nil
	}

	pods, err := s.List[corev1.PodList](
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{
			deviceobj.LabelWarmPoolName:  dev.Spec.WarmPoolName,
			deviceobj.LabelWarmPoolState: deviceobj.WarmPoolStateAvailable,
		},
	)
	if err != nil {
		return false, fmt.Errorf("list warm Pods of pool %s: %w", dev.Spec.WarmPoolName, err)
	}

	candidates := slices.Clone(pods.Items)
	slices.SortFunc(candidates, func(a, b corev1.Pod) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})

	for i := range candidates {
		candidate := &candidates[i]
		// Pass.Adopt replaces the owner references, so only a replica the
		// requested pool controls may be claimed; labels alone are not proof.
		if !deviceobj.IsControlledByWarmPool(candidate, dev.Spec.WarmPoolName) ||
			!candidate.DeletionTimestamp.IsZero() ||
			conditions.IsPodTerminal(candidate) ||
			!conditions.IsPodReady(candidate) ||
			!deviceobj.WarmPodMatchesPlan(candidate, s.plan) ||
			deviceobj.WarmPodPVCName(candidate) == "" {
			continue
		}

		err := s.Adopt(candidate, func(p *corev1.Pod) {
			markClaimed(p, dev.Name)
		})
		if apierrors.IsConflict(err) {
			continue
		}

		if err != nil {
			return false, fmt.Errorf("claim warm Pod %s: %w", candidate.Name, err)
		}

		log.FromContext(s).Info("Claimed warm Pod", "pod", candidate.Name, "pool", dev.Spec.WarmPoolName)

		s.pod = candidate
		s.claimedWarmPod = true
		dev.Status.StateVolumeClaimName = deviceobj.WarmPodPVCName(candidate)

		pvc, err := s.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: dev.Namespace, Name: dev.Status.StateVolumeClaimName})
		if err != nil {
			return true, fmt.Errorf("get warm PVC %s: %w", dev.Status.StateVolumeClaimName, err)
		}

		s.pvc = pvc

		return true, nil
	}

	return false, nil
}

// ownWarmCompanions moves the state PVC and internal token Secret of a
// claimed warm Pod from its DeviceWarmPool to the Device, so they live and
// die with the Device. Companions controlled by anything other than the
// Pod's pool are never taken.
func (s *pass) ownWarmCompanions(pod *corev1.Pod) error {
	dev := s.Object()

	if name := deviceobj.WarmPodPVCName(pod); name != "" {
		pvc, err := s.Get[corev1.PersistentVolumeClaim](client.ObjectKey{Namespace: dev.Namespace, Name: name})
		if err != nil {
			return fmt.Errorf("get warm PVC %s: %w", name, err)
		}

		err = ownWarmCompanion(s, pod, pvc, "PVC")
		if err != nil {
			return err
		}

		if pvc != nil && name == s.stateClaimName() {
			s.pvc = pvc
		}
	}

	name := deviceobj.WarmPodInternalTokenSecretName(pod)
	if name == "" || name == deviceobj.DeviceInternalTokenSecretName(dev.Name) {
		return nil
	}

	key := client.ObjectKey{Namespace: dev.Namespace, Name: name}

	sec, err := s.Get[corev1.Secret](key)
	if err != nil {
		return fmt.Errorf("get warm internal token Secret %s: %w", name, err)
	}

	if sec == nil {
		// NOTICE: uncached read before the adoption. The warm pool labels
		// the token Secret at creation, so a miss is cache lag or a Secret
		// created before the label-filtered cache, which the adoption below
		// labels. It runs only on a cache miss, never in steady state.
		sec, err = s.GetLive[corev1.Secret](key)
		if err != nil {
			return fmt.Errorf("get live warm internal token Secret %s: %w", name, err)
		}
	}

	return ownWarmCompanion(s, pod, sec, "Secret")
}

func ownWarmCompanion[P interface {
	*T
	client.Object
}, T any](s *pass, pod *corev1.Pod, obj P, kind string) error {
	dev := s.Object()
	if obj == nil || metav1.IsControlledBy(obj, dev) {
		return nil
	}

	err := deviceobj.VerifyWarmPoolCompanionOwner(pod, obj, kind)
	if err != nil {
		return err
	}

	err = s.Adopt(obj, func(o P) {
		labels := o.GetLabels()
		if labels == nil {
			labels = make(map[string]string)
		}

		labels[deviceobj.LabelWarmPoolState] = deviceobj.WarmPoolStateClaimed
		labels[deviceobj.LabelDeviceName] = dev.Name

		if _, isSecret := any(o).(*corev1.Secret); isSecret {
			labels = configobj.WithCacheLabel(labels, configobj.SecretConsumerDevices)
		}

		o.SetLabels(labels)
	})
	if err != nil {
		return fmt.Errorf("transfer warm %s %s: %w", kind, obj.GetName(), err)
	}

	return nil
}

func markClaimed(pod *corev1.Pod, deviceName string) {
	if pod.Labels == nil {
		pod.Labels = make(map[string]string)
	}

	pod.Labels[deviceobj.LabelWarmPoolState] = deviceobj.WarmPoolStateClaimed
	pod.Labels[deviceobj.LabelDeviceName] = deviceName
}
