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

package warmpoolctrl

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ReplicasPhase owns ReplicasReady: it creates the warm Pods missing from
// spec.replicas.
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
		return reconcilex.Unhealthy(reasonWarming, "%d/%d warm Pods ready", ready, desired), nil
	}

	return reconcilex.Healthy(reasonReady, "%d/%d warm Pods ready", ready, desired), nil
}

// Act creates the warm Pods missing from spec.replicas. The count comes
// from Pass.List, which includes this controller's own creates the cache
// does not show yet, so a lagging cache never adds an extra Pod.
func (p *ReplicasPhase) Act(run *pass) (reconcilex.Observation, error) {
	desired := int(max(run.Object().Spec.Replicas, 0))
	if len(run.available) >= desired {
		return reconcilex.Observation{}, nil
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

// createReplica creates one warm Pod with its Home PVC and, when Docker has
// a StorageClass, its Docker PVC. If a create fails, it deletes what it
// created so no orphan PVC is left behind.
func (s *pass) createReplica() (*corev1.Pod, error) {
	pool := s.Object()
	cfg, plan := s.cfg, s.plan

	image := cfg.RunnerImage().ToValue()
	if image == "" {
		return nil, errors.New("warm pool " + pool.Name + " has no image configured")
	}

	// NOTICE: 8 base32 chars (40 bits) keep warm Pod names short while
	// avoiding collisions at normal pool churn rates.
	podName := pool.Name + "-" + strings.ToLower(rand.Text())[:8]
	homeClaimName := podName + "-home"
	dockerPodCfg, dockerPVC := workspaceobj.BuildWarmPoolDockerResources(pool, podName, cfg.Docker, cfg.DockerEnabled().ToValue(), plan)

	platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux, Placement: plan.Placement})
	if err != nil {
		return nil, fmt.Errorf("resolve warm pool platform: %w", err)
	}

	podAnnotations := map[string]string{workspaceobj.WarmPoolTemplateHashAnnotation: s.templateHash}
	cfg.AnnotateRollouts(podAnnotations)

	// TODO: Warm Pods do not pre-bind SPIFFE/DataPlane identities or
	// TranscriptScope because the adopting Workspace name and UID are unknown
	// at pre-warm time. Workspaces with spec.dataPlane fall back to cold start
	// until dynamic identity binding is implemented.
	// NOTICE: Warm Pods also omit DevicesSecretName; WorkspaceReconciler
	// replaces an adopted warm Pod once idle when a Device attaches to it.
	pod, err := platform.WorkspacePod(podspec.WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      podName,
			Namespace: pool.Namespace,
			Labels: map[string]string{
				warmpods.PoolNameLabel:                pool.Name,
				warmpods.StateLabel:                   warmpods.StateAvailable,
				workspaceobj.WorkspaceVolumeRoleLabel: workspaceobj.WorkspaceVolumeRoleEphemeralDocker,
			},
			Annotations: podAnnotations,
		},
		Image:             image,
		HomeClaim:         homeClaimName,
		HomeBlockVolume:   plan.HomeVolume.Effective == corev1.PersistentVolumeBlock,
		Resources:         pool.Spec.Resources,
		PodLevelResources: cfg.PodLevelResources(),
		HostUsers:         plan.HostUsers,
		LXCFSDir:          lo.Ternary(plan.UseLXCFS, cfg.Effective.Runtime.LXCFSDir, ""),
		// The bus is keyed by the Pod, not the Workspace, so a claimed warm
		// Pod receives hot mounts like a Pod made for its Workspace.
		HotMountBus: plan.UseHotMounts,
		RCKubeImage: cfg.RCKubeImage().ToValue(),
		// The pool's plan decides the Features and the fingerprint, so the
		// warm Pod's Pod Manifest equals the one of a Workspace that claims
		// it (both keys match in WarmRuntimeHash).
		Features:           plan.EnabledFeatures(),
		RuntimeFingerprint: plan.RuntimeFingerprint(),
		Docker:             dockerPodCfg,
	})
	if err != nil {
		return nil, fmt.Errorf("build warm pool Pod: %w", err)
	}

	objects := []client.Object{workspaceobj.BuildWarmHomePVC(pool, homeClaimName, cfg.HomeStorageClass().ToPtr(), plan.HomeVolume.Effective)}
	if dockerPVC != nil {
		objects = append(objects, dockerPVC)
	}

	objects = append(objects, pod)

	for i, obj := range objects {
		err = s.Create(obj)
		if err != nil {
			return nil, errors.Join(err, s.rollback(objects[:i]))
		}
	}

	logf.FromContext(s).Info("Created warm pool Pod", "pool", pool.Name, "pod", podName, "homePVC", homeClaimName)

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
