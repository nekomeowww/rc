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

// Package carrierpods builds Worktree hot-mount carrier Pods (ADR 0018) and
// provides stateless list selectors, cached and live queries, and pure
// getters for them. A carrier references the hot-mounted Worktree PVCs of a
// Workspace so kubelet stages them on the node of the Workspace runtime Pod;
// rc-node mounts them from there. The Workspace controller creates and
// deletes carriers through its reconcilex pass.
package carrierpods

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/cliargs"
)

const (
	// volumePrefix starts the name of every PVC volume of a carrier.
	volumePrefix = "wt-"
	// claimMountRoot holds the container mount of each PVC volume. The
	// carrier never reads it; the mount only makes the volume part of the
	// container, as KubeVirt's attachment Pod does.
	claimMountRoot = "/run/rc/claims/"
	// controlSizeLimit bounds the Memory emptyDir that holds the release
	// file, which is empty.
	controlSizeLimit = "1Mi"
)

// NOTICE: a carrier does not exit on SIGTERM. It keeps its PVCs published
// until rc-node writes the release file into its control volume, which
// happens once no hot mount on the node still needs a volume only this
// carrier publishes (ADR 0018, "Carrier release"). The grace period is the
// upper bound of that wait, after which kubelet kills the carrier and may
// unstage a volume a hot mount still uses. One hour covers a slow unmount of
// a busy Worktree; rc-node normally releases within seconds.
const terminationGracePeriodSeconds int64 = 3600

// Of returns the list options that select the carrier Pods of ws.
func Of(ws *workspacesv1alpha1.Workspace) []client.ListOption {
	return []client.ListOption{
		client.InNamespace(ws.Namespace),
		client.MatchingLabels{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmount.CarrierLabel:                      hotmount.CarrierLabelValue,
		},
	}
}

// FindManyLiveOf lists the carrier Pods of ws from the live APIReader. Use it
// before an irreversible act that needs every carrier gone, such as
// releasing a Worktree write holder.
func FindManyLiveOf(ctx context.Context, live client.Reader, ws *workspacesv1alpha1.Workspace) ([]corev1.Pod, error) {
	list := new(corev1.PodList)

	err := live.List(ctx, list, Of(ws)...)
	if err != nil {
		return nil, fmt.Errorf("list hot-mount carrier Pods for Workspace %s: %w", ws.Name, err)
	}

	return list.Items, nil
}

// VolumeName returns the name of the carrier volume that references claim.
// It is a hash, because a PVC name can be longer than a volume name.
func VolumeName(claim string) string {
	sum := sha256.Sum256([]byte(claim))

	return volumePrefix + hex.EncodeToString(sum[:8])
}

// ClaimNames returns the sorted PVC claim names that pod references. Volumes
// of other kinds, such as those a webhook injects, are not counted.
func ClaimNames(pod *corev1.Pod) []string {
	claims := lo.FilterMap(pod.Spec.Volumes, func(volume corev1.Volume, _ int) (string, bool) {
		if volume.PersistentVolumeClaim == nil {
			return "", false
		}

		return volume.PersistentVolumeClaim.ClaimName, true
	})
	slices.Sort(claims)

	return slices.Compact(claims)
}

// IsRunning reports whether pod runs and is not being deleted. kubelet
// publishes every volume of a Pod before it starts its containers, so a
// running carrier publishes all of its claims.
func IsRunning(pod *corev1.Pod) bool {
	return pod.DeletionTimestamp.IsZero() && pod.Status.Phase == corev1.PodRunning
}

// Serves reports whether pod is a carrier for runtimePod: it refers to that
// runtime Pod, by UID, as an owner. A runtime Pod never changes its node, so
// such a carrier is pinned to the right node.
func Serves(pod, runtimePod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.OwnerReferences, func(ref metav1.OwnerReference) bool {
		return ref.UID == runtimePod.UID
	})
}

// Inputs are the planned parts of a carrier Pod.
type Inputs struct {
	// Name is the carrier Pod name.
	Name string
	// Claims are the Worktree PVCs the carrier references.
	Claims []string
	// Image is the rc-kube image, which runs the carrier subcommand.
	Image string
}

// New returns the carrier Pod of ws for runtimePod. The caller makes ws its
// controller when it creates it.
//
// The spec follows KubeVirt's hotplug attachment Pod: non-root, read-only
// root file system, no capabilities, RuntimeDefault seccomp, small fixed
// resources, tolerations for unschedulable and pressure taints plus the
// owner Pod's, and pinned to the owner Pod's node. It passes Pod Security
// restricted.
//
// Source: https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/virt-controller/services/template.go#L1112-L1248
// Source: https://github.com/kubevirt/kubevirt/blob/8b7cfeb4bc1634d428411b9d2f43b67f37c7d246/pkg/virt-controller/services/renderresources.go#L595-L660
//
// NOTICE: the node affinity matches the field metadata.name, as the
// DaemonSet controller does, and not the kubernetes.io/hostname label that
// KubeVirt matches, because a node's hostname label can differ from its
// name. Affinity rather than spec.nodeName keeps a carrier Pending, instead
// of failed by kubelet admission, while the node is out of Pods or
// resources. The carrier sets no fsGroup, so kubelet never changes the
// ownership of a Worktree PVC.
func New(ws *workspacesv1alpha1.Workspace, runtimePod *corev1.Pod, in Inputs) *corev1.Pod {
	claims := slices.Sorted(slices.Values(in.Claims))
	volumes := make([]corev1.Volume, 0, len(claims)+1)
	mounts := make([]corev1.VolumeMount, 0, len(claims)+1)

	controlLimit := resource.MustParse(controlSizeLimit)
	volumes = append(volumes, corev1.Volume{
		Name: hotmount.ControlVolume,
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: &controlLimit,
		},
	})
	mounts = append(mounts, corev1.VolumeMount{
		Name:      hotmount.ControlVolume,
		MountPath: hotmount.ControlMountPath,
	})

	for _, claim := range claims {
		name := VolumeName(claim)
		volumes = append(volumes, corev1.Volume{
			Name:                  name,
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:      name,
			MountPath: claimMountRoot + name,
		})
	}

	runAsUser := podspec.AgentUserID
	gracePeriod := terminationGracePeriodSeconds

	return &corev1.Pod{
		Name:      in.Name,
		Namespace: ws.Namespace,
		Labels: map[string]string{
			workspacesv1alpha1.WorkspaceManagedByLabel: ws.Name,
			hotmount.CarrierLabel:                      hotmount.CarrierLabelValue,
		},
		// The runtime Pod is an owner, not the controller: the Workspace
		// controls the carrier, and garbage collection still removes a
		// carrier whose runtime Pod is gone.
		OwnerReferences: []metav1.OwnerReference{
			{
				APIVersion: "v1",
				Kind:       "Pod",
				Name:       runtimePod.Name,
				UID:        runtimePod.UID,
			},
		},
		Spec: corev1.PodSpec{
			Affinity:                      nodeAffinity(runtimePod.Spec.NodeName),
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: &gracePeriod,
			AutomountServiceAccountToken:  new(false),
			EnableServiceLinks:            new(false),
			ImagePullSecrets:              slices.Clone(ws.Spec.ImagePullSecrets),
			Tolerations:                   tolerations(runtimePod.Spec.Tolerations),
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: new(true),
				RunAsUser:    &runAsUser,
				RunAsGroup:   &runAsUser,
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			Containers: []corev1.Container{
				{
					Name:    hotmount.CarrierContainer,
					Image:   in.Image,
					Command: []string{podmanifest.RCKubeImageExecutable},
					Args: cliargs.New(hotmount.CarrierSubcommand).
						String(hotmount.ReleaseFileFlag, hotmount.ReleaseFilePath).
						Strings(),
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("10m"),
							corev1.ResourceMemory: resource.MustParse("16Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("64Mi"),
						},
					},
					SecurityContext: &corev1.SecurityContext{
						AllowPrivilegeEscalation: new(false),
						ReadOnlyRootFilesystem:   new(true),
						RunAsNonRoot:             new(true),
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{"ALL"},
						},
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
					TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
					VolumeMounts:             mounts,
				},
			},
			Volumes: volumes,
		},
	}
}

// nodeAffinity requires the node named nodeName.
func nodeAffinity(nodeName string) *corev1.Affinity {
	return &corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{
					{
						MatchFields: []corev1.NodeSelectorRequirement{
							{
								Key:      metav1.ObjectNameField,
								Operator: corev1.NodeSelectorOpIn,
								Values:   []string{nodeName},
							},
						},
					},
				},
			},
		},
	}
}

// tolerations returns the taints a carrier tolerates: those of the runtime
// Pod, plus the unschedulable and pressure taints, so a carrier can still
// join a runtime Pod on a cordoned or pressured node. Duplicates are removed.
func tolerations(runtimeTolerations []corev1.Toleration) []corev1.Toleration {
	nodeTolerations := []corev1.Toleration{
		{
			Key:      corev1.TaintNodeUnschedulable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodeNetworkUnavailable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodeDiskPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodeMemoryPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodePIDPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	merged := make([]corev1.Toleration, 0, len(nodeTolerations)+len(runtimeTolerations))
	merged = append(merged, nodeTolerations...)
	merged = append(merged, runtimeTolerations...)

	slices.SortStableFunc(merged, func(left, right corev1.Toleration) int {
		return cmp.Or(
			cmp.Compare(left.Key, right.Key),
			cmp.Compare(left.Operator, right.Operator),
			cmp.Compare(left.Value, right.Value),
			cmp.Compare(left.Effect, right.Effect),
		)
	})

	return slices.CompactFunc(merged, func(left, right corev1.Toleration) bool {
		return left.MatchToleration(&right)
	})
}
