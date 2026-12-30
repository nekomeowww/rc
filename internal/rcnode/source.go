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
	"context"
	"errors"
	"fmt"
	"path/filepath"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
)

// source is where the file system of a claim is visible to rc-node.
type source struct {
	carrier    string
	carrierUID types.UID
	pvName     string
	// path is the absolute path of the volume root.
	path string
	// ownFileSystem is true when the volume is its own file system that
	// kubelet unstages (a CSI volume), so a holder scan of its device
	// tells whether unstaging it is safe.
	ownFileSystem bool
}

// NOTICE: kubelet keeps the volumes of a Pod at
// <kubelet-dir>/pods/<pod-uid>/volumes/<plugin>/<volume>, and publishes a
// CSI volume at its "mount" subdirectory. An inline volume is named after
// the Pod volume, a PersistentVolume after the PersistentVolume (observed in
// the runtime evidence note, "Setup").
const (
	csiPluginDir      = "kubernetes.io~csi"
	emptyDirPluginDir = "kubernetes.io~empty-dir"
)

// podVolumePath returns where kubelet keeps volume of the Pod podUID.
func podVolumePath(kubeletDir string, podUID types.UID, plugin, volume string) string {
	return filepath.Join(kubeletDir, "pods", string(podUID), "volumes", plugin, volume)
}

// csiVolumePath returns where kubelet publishes the CSI volume of the Pod
// podUID.
func csiVolumePath(kubeletDir string, podUID types.UID, volume string) string {
	return filepath.Join(podVolumePath(kubeletDir, podUID, csiPluginDir, volume), "mount")
}

// waitError is a reason to wait that a later Pod event resolves, such as a
// carrier that is not running yet. Any other error fails the mount.
type waitError struct {
	reason string
}

func (e *waitError) Error() string {
	return e.reason
}

func waitFor(reason string) error {
	return &waitError{reason: reason}
}

func isWait(err error) bool {
	_, ok := errors.AsType[*waitError](err)

	return ok
}

// resolveSource finds the carrier Pod that publishes the claim of m on
// this node and the path of the published volume.
func (c *controller) resolveSource(ctx context.Context, namespace string, mount hotmount.Mount) (source, error) {
	carrier, err := c.pods.Pods(namespace).Get(mount.Carrier)
	if apierrors.IsNotFound(err) {
		return source{}, waitFor("carrier Pod " + mount.Carrier + " is not on this node yet")
	}

	if err != nil {
		return source{}, fmt.Errorf("get carrier Pod %s: %w", mount.Carrier, err)
	}

	switch {
	case carrier.Labels[hotmount.CarrierLabel] != hotmount.CarrierLabelValue:
		return source{}, errors.New("Pod " + mount.Carrier + " is not a hot-mount carrier")
	case carrier.DeletionTimestamp != nil:
		return source{}, waitFor("carrier Pod " + mount.Carrier + " is terminating")
	case carrier.Status.Phase != corev1.PodRunning:
		return source{}, waitFor("carrier Pod " + mount.Carrier + " is not running yet")
	}

	if !publishesClaim(carrier, mount.Volume, mount.ClaimName) {
		return source{}, errors.New("volume " + mount.Volume + " of carrier Pod " + mount.Carrier + " does not publish claim " + mount.ClaimName)
	}

	volume, err := c.boundVolume(ctx, namespace, mount.ClaimName)
	if err != nil {
		return source{}, err
	}

	src := source{
		carrier:    carrier.Name,
		carrierUID: carrier.UID,
		pvName:     volume.Name,
	}

	switch {
	case volume.Spec.CSI != nil:
		if !hostmount.IsPathComponent(volume.Name) || !hostmount.IsPathComponent(string(carrier.UID)) {
			return source{}, errors.New("PersistentVolume " + volume.Name + " or its carrier has an invalid name")
		}

		src.path = csiVolumePath(c.kubeletDir, carrier.UID, volume.Name)
		src.ownFileSystem = true

		published, err := hostmount.IsMountPoint(c.mounts, src.path)
		if err != nil {
			return source{}, err
		}

		if !published {
			return source{}, waitFor("carrier Pod " + mount.Carrier + " has not published claim " + mount.ClaimName + " yet")
		}
	case volume.Spec.HostPath != nil:
		src.path = volume.Spec.HostPath.Path
	case volume.Spec.Local != nil:
		src.path = volume.Spec.Local.Path
	default:
		return source{}, errors.New("PersistentVolume " + volume.Name + " is neither a CSI, hostPath, nor local volume")
	}

	// NOTICE: a hostPath or local PersistentVolume path is written by the
	// cluster administrator or a provisioner, never by the tenant, so it
	// may be opened as a path string. rc-node sees it at the same path,
	// which the DaemonSet must mount. Such a directory is not a file system
	// kubelet unstages, so it needs no holder scan.
	if !filepath.IsAbs(src.path) || filepath.Clean(src.path) != src.path {
		return source{}, errors.New("PersistentVolume " + volume.Name + " has an invalid path")
	}

	return src, nil
}

// boundVolume returns the Filesystem PersistentVolume a claim binds.
func (c *controller) boundVolume(ctx context.Context, namespace, claimName string) (*corev1.PersistentVolume, error) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()

	claim, err := c.client.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, claimName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, waitFor("claim " + claimName + " does not exist")
	}

	if err != nil {
		return nil, fmt.Errorf("get claim %s: %w", claimName, err)
	}

	if claim.Spec.VolumeName == "" {
		return nil, waitFor("claim " + claimName + " is not bound yet")
	}

	pv, err := c.client.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get PersistentVolume %s: %w", claim.Spec.VolumeName, err)
	}

	if pv.Spec.VolumeMode != nil && *pv.Spec.VolumeMode == corev1.PersistentVolumeBlock {
		return nil, errors.New("PersistentVolume " + pv.Name + " is a Block volume; only Filesystem volumes are hot-mounted")
	}

	return pv, nil
}

// publishesClaim reports whether the Pod volume named volume is the claim.
func publishesClaim(carrier *corev1.Pod, volume, claimName string) bool {
	for _, v := range carrier.Spec.Volumes {
		if v.Name == volume {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claimName
		}
	}

	return false
}

// carrierClaims lists the claims a carrier Pod publishes.
func carrierClaims(carrier *corev1.Pod) []string {
	var claims []string

	for _, v := range carrier.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			claims = append(claims, v.PersistentVolumeClaim.ClaimName)
		}
	}

	return claims
}
