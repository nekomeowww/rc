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

package rcnode

import (
	"fmt"
	"path/filepath"
	"slices"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

// releaseCarriers writes the release file of every terminating carrier Pod
// in namespace whose claims no attachment on the node needs from it any
// more (ADR 0018 "Carrier release"). A claim is not needed from a carrier
// when no attachment uses it, or when another running carrier on the node
// publishes it too.
func (c *controller) releaseCarriers(namespace string) error {
	carriers, err := c.pods.Pods(namespace).List(labels.SelectorFromSet(labels.Set{hotmount.CarrierLabel: hotmount.CarrierLabelValue}))
	if err != nil {
		return fmt.Errorf("list carrier Pods: %w", err)
	}

	present := set.Of[types.UID]()
	for _, carrier := range carriers {
		present.Insert(carrier.UID)
	}

	for uid, ns := range c.released {
		if ns == namespace && !present.Contains(uid) {
			delete(c.released, uid)
		}
	}

	for _, carrier := range carriers {
		if carrier.DeletionTimestamp == nil || carrier.Spec.NodeName != c.nodeName {
			continue
		}

		if _, done := c.released[carrier.UID]; done {
			continue
		}

		if !c.carrierReleasable(carrier, carriers) {
			continue
		}

		err := c.writeReleaseFile(carrier)
		if err != nil {
			return err
		}

		c.released[carrier.UID] = namespace
		c.log.Info("Released carrier Pod", "pod", carrier.Namespace+"/"+carrier.Name)
	}

	return nil
}

func (c *controller) carrierReleasable(carrier *corev1.Pod, carriers []*corev1.Pod) bool {
	for _, claim := range carrierClaims(carrier) {
		if !c.claimInUse(carrier.Namespace, claim) {
			continue
		}

		// Make-before-break: another running carrier keeps the volume
		// staged, so this one may go.
		published := slices.ContainsFunc(carriers, func(other *corev1.Pod) bool {
			return other.UID != carrier.UID &&
				other.DeletionTimestamp == nil &&
				other.Spec.NodeName == c.nodeName &&
				other.Status.Phase == corev1.PodRunning &&
				slices.Contains(carrierClaims(other), claim)
		})
		if !published {
			return false
		}
	}

	return true
}

// writeReleaseFile creates the release file in the carrier's control
// volume. The carrier can write that directory, so it is opened as a root
// and the file is written beneath it, never through a path string.
func (c *controller) writeReleaseFile(carrier *corev1.Pod) error {
	if !isSafeName(string(carrier.UID)) {
		return fmt.Errorf("carrier Pod %s/%s has an invalid UID", carrier.Namespace, carrier.Name)
	}

	// NOTICE: kubelet keeps an emptyDir of a Pod at
	// <kubelet-dir>/pods/<pod-uid>/volumes/kubernetes.io~empty-dir/<volume>
	// (observed in the runtime evidence note, "Setup"). The control volume
	// is a Memory emptyDir, its own tmpfs mount, so it is opened as the
	// root: resolving into it from its parent would cross a mount point.
	controlDir := filepath.Join(c.kubeletDir, "pods", string(carrier.UID), "volumes", "kubernetes.io~empty-dir", hotmount.ControlVolume)

	root, err := c.mounts.OpenRoot(controlDir)
	if err != nil {
		return fmt.Errorf("open control volume of carrier Pod %s/%s: %w", carrier.Namespace, carrier.Name, err)
	}
	defer func() { _ = root.Close() }()

	err = root.WriteFileBeneath(hotmount.ReleaseFileName, nil, 0o644)
	if err != nil {
		return fmt.Errorf("write release file of carrier Pod %s/%s: %w", carrier.Namespace, carrier.Name, err)
	}

	return nil
}
