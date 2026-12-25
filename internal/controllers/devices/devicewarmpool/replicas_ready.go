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

package devicewarmpoolctrl

import (
	"errors"
	"fmt"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ReplicasPhase owns ReplicasReady: the GPU ResourceClaimTemplate and the
// missing warm replicas.
type ReplicasPhase struct{}

// NewReplicasPhaseParams are the dependencies of ReplicasPhase: it has none.
type NewReplicasPhaseParams struct{}

// NewReplicasPhase returns the constructor of ReplicasPhase.
func NewReplicasPhase() func(NewReplicasPhaseParams) (*ReplicasPhase, error) {
	return func(NewReplicasPhaseParams) (*ReplicasPhase, error) {
		return &ReplicasPhase{}, nil
	}
}

// Observe counts the available warm Pods and how many are Ready.
// Owns status.totalReplicas and status.readyReplicas.
func (p *ReplicasPhase) Observe(run *pass) (reconcilex.Observation, error) {
	pool := run.Object()
	desired := max(pool.Spec.Replicas, 0)

	ready := int32(lo.CountBy(run.available, func(pod corev1.Pod) bool {
		return conditions.IsPodReady(&pod)
	}))

	pool.Status.TotalReplicas = int32(len(run.available))
	pool.Status.ReadyReplicas = ready

	if ready < desired {
		return reconcilex.Unhealthy(reasonWarming, "%d/%d warm replicas ready", ready, desired), nil
	}

	return reconcilex.Healthy(reasonReady, "%d/%d warm replicas ready", ready, desired), nil
}

// Act creates the warm replicas missing from spec.replicas, after the
// GPU ResourceClaimTemplate they reference. The count comes from Pass.List,
// which includes this controller's own creates the cache does not show yet,
// so a lagging cache never adds an extra replica.
func (p *ReplicasPhase) Act(run *pass) (reconcilex.Observation, error) {
	desired := int(max(run.Object().Spec.Replicas, 0))
	if len(run.available) >= desired {
		return reconcilex.Observation{}, nil
	}

	if tmpl := run.plan.DesiredGPUTemplate; tmpl != nil {
		o, err := run.ensureGPUTemplate(tmpl)
		if err != nil || !o.IsZero() {
			return o, err
		}
	}

	for len(run.available) < desired {
		pod, err := run.createReplica()
		if err != nil {
			return reconcilex.Observation{}, reconcilex.Fail("WarmPodCreateFailed", err)
		}

		run.available = append(run.available, *pod)
	}

	return p.Observe(run)
}

// ensureGPUTemplate creates the pool's GPU ResourceClaimTemplate, and
// reports why replicas wait when it is terminating or taken. The watch on
// owned templates wakes the pool when a terminating one is gone.
func (s *pass) ensureGPUTemplate(desired *resourcev1.ResourceClaimTemplate) (reconcilex.Observation, error) {
	tmpl, err := s.Get[resourcev1.ResourceClaimTemplate](client.ObjectKeyFromObject(desired))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	switch {
	case tmpl == nil:
		err = s.Create(desired.DeepCopy())
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
		}
	case !tmpl.DeletionTimestamp.IsZero():
		return reconcilex.Unhealthy(reasonGPUTemplate, "Waiting for ResourceClaimTemplate %s to finish terminating", desired.Name), nil
	case !metav1.IsControlledBy(tmpl, s.Object()):
		return reconcilex.Unhealthy(reasonGPUTemplate, "ResourceClaimTemplate %s is controlled by another owner", desired.Name), nil
	}

	return reconcilex.Observation{}, nil
}

// createReplica creates one warm replica: its internal-token Secret, its
// state PVC, and its Pod. If a create fails, it deletes what it created so
// no orphan companion is left behind.
func (s *pass) createReplica() (*corev1.Pod, error) {
	pool := s.Object()
	plan := s.plan

	suffix, err := deviceobj.GenerateRandomHex(4)
	if err != nil {
		return nil, fmt.Errorf("generate warm replica suffix: %w", err)
	}

	token, err := deviceobj.GenerateRandomHex(deviceobj.TokenBytes)
	if err != nil {
		return nil, fmt.Errorf("generate internal token: %w", err)
	}

	podName := deviceobj.WarmReplicaPodName(pool.Name, suffix)
	pvcName := deviceobj.WarmReplicaPVCName(pool.Name, suffix)
	tokenSecretName := deviceobj.WarmReplicaTokenSecretName(pool.Name, suffix)

	labels := map[string]string{
		deviceobj.LabelWarmPoolName:     pool.Name,
		deviceobj.LabelWarmPoolState:    deviceobj.WarmPoolStateAvailable,
		deviceobj.LabelDeviceDefinition: plan.DefinitionName,
	}

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      tokenSecretName,
			Namespace: pool.Namespace,
			// The pool reads this Secret back through the label-filtered
			// cache when it recycles the replica.
			Labels: configobj.WithCacheLabel(labels, configobj.SecretConsumerDevices),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			deviceobj.InternalTokenSecretKey: []byte(token),
		},
	}

	pod, err := deviceobj.BuildPod(
		pool.Namespace,
		podName,
		pvcName,
		tokenSecretName,
		"",
		plan,
		labels,
		map[string]string{
			deviceobj.AnnotationWarmPoolPVC:                 pvcName,
			deviceobj.AnnotationWarmPoolInternalTokenSecret: tokenSecretName,
			deviceobj.AnnotationPoolKeyDigest:               plan.PoolKeyDigest,
		},
		ptr.Deref(pool.Spec.PauseWhenReady, true),
	)
	if err != nil {
		return nil, fmt.Errorf("build warm Pod %s: %w", podName, err)
	}

	objects := []client.Object{
		sec,
		deviceobj.BuildPVC(pool.Namespace, pvcName, plan, labels),
		pod,
	}

	for i, obj := range objects {
		err = s.Create(obj)
		if err != nil {
			return nil, errors.Join(err, s.rollback(objects[:i]))
		}
	}

	log.FromContext(s).Info("Created warm Device Pod", "pool", pool.Name, "pod", podName, "pvc", pvcName)

	return pod, nil
}

func (s *pass) rollback(created []client.Object) error {
	var errs []error

	for _, obj := range created {
		err := s.Delete(obj)
		if err != nil {
			errs = append(errs, fmt.Errorf("roll back %T %s: %w", obj, obj.GetName(), err))
		}
	}

	return errors.Join(errs...)
}
