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

// Package podspec provides declarative, pure-Kubernetes builders for PodSpecs,
// Jobs, container volume/device attachments, and security auditing without CRD
// coupling.
package podspec

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// VolumeDecl declares a named Kubernetes Volume that can be attached to one or
// more containers via Mount or Device. BuildPodSpec automatically collects and
// deduplicates all VolumeDecls referenced by container attachments.
type VolumeDecl struct {
	volume corev1.Volume
}

// Name returns the declared Volume name.
func (v VolumeDecl) Name() string {
	return v.volume.Name
}

// Volume returns a deep copy of the underlying corev1.Volume.
func (v VolumeDecl) Volume() corev1.Volume {
	return *v.volume.DeepCopy()
}

// FromVolume wraps an existing corev1.Volume as a VolumeDecl.
func FromVolume(vol corev1.Volume) VolumeDecl {
	return VolumeDecl{
		volume: *vol.DeepCopy(),
	}
}

// PVC declares a PersistentVolumeClaim-backed Volume.
//
// NOTICE: PersistentVolumeClaim.ReadOnly is unconditionally set to false;
// enforce read-only access per container via Mount(..., ReadOnly()) instead.
// Setting ReadOnly on the PVC volume source mounts the underlying block
// device's XFS superblock read-only, which can race with a subsequent RW
// NodePublishVolume and poison the runtime mount with EROFS.
func PVC(name, claimName string) VolumeDecl {
	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: claimName,
					ReadOnly:  false,
				},
			},
		},
	}
}

// EmptyDir declares a default disk-backed EmptyDir Volume.
func EmptyDir(name string) VolumeDecl {
	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
	}
}

// Tmpfs declares a memory-backed EmptyDir Volume with an optional sizeLimit.
// A zero sizeLimit leaves SizeLimit unset.
func Tmpfs(name string, sizeLimit resource.Quantity) VolumeDecl {
	src := &corev1.EmptyDirVolumeSource{
		Medium: corev1.StorageMediumMemory,
	}
	if !sizeLimit.IsZero() {
		limit := sizeLimit.DeepCopy()
		src.SizeLimit = &limit
	}

	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: src,
			},
		},
	}
}

// ConfigMapOption configures a ConfigMap VolumeDecl.
type ConfigMapOption func(*corev1.ConfigMapVolumeSource)

// WithConfigMapDefaultMode sets the default file permission mode on a ConfigMap volume.
func WithConfigMapDefaultMode(mode int32) ConfigMapOption {
	return func(src *corev1.ConfigMapVolumeSource) {
		m := mode
		src.DefaultMode = &m
	}
}

// WithConfigMapItems projects specific keys from a ConfigMap into paths.
func WithConfigMapItems(items ...corev1.KeyToPath) ConfigMapOption {
	return func(src *corev1.ConfigMapVolumeSource) {
		src.Items = append(src.Items, items...)
	}
}

// WithConfigMapOptional marks whether the referenced ConfigMap must exist.
func WithConfigMapOptional(optional bool) ConfigMapOption {
	return func(src *corev1.ConfigMapVolumeSource) {
		opt := optional
		src.Optional = &opt
	}
}

// ConfigMap declares a ConfigMap-backed Volume.
func ConfigMap(name, cmName string, opts ...ConfigMapOption) VolumeDecl {
	src := &corev1.ConfigMapVolumeSource{
		Name: cmName,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(src)
		}
	}

	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: src,
			},
		},
	}
}

// SecretFileMode is the canonical read-only permission mode for Kubernetes
// Secret and sensitive Projected volumes read by non-root Pods with a matching
// FSGroup: owner and fsGroup can read; other users have zero access.
const SecretFileMode int32 = 0o440

// Secret declares a Secret-backed Volume. A positive mode sets DefaultMode;
// zero defaults to SecretFileMode (0440) rather than Kubernetes' world-readable
// 0644 default.
func Secret(name, secretName string, mode int32, items ...corev1.KeyToPath) VolumeDecl {
	if mode <= 0 {
		mode = SecretFileMode
	}

	m := mode
	src := &corev1.SecretVolumeSource{
		SecretName:  secretName,
		DefaultMode: &m,
	}

	if len(items) > 0 {
		src.Items = slices.Clone(items)
	}

	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				Secret: src,
			},
		},
	}
}

// HostPath declares a HostPath-backed Volume. A non-empty kind sets HostPath.Type.
func HostPath(name, hostPath string, kind corev1.HostPathType) VolumeDecl {
	src := &corev1.HostPathVolumeSource{
		Path: hostPath,
	}
	if kind != "" {
		k := kind
		src.Type = &k
	}

	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				HostPath: src,
			},
		},
	}
}

// Image declares an OCI Image-backed Volume.
func Image(name, ref string, pullPolicy corev1.PullPolicy) VolumeDecl {
	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				Image: &corev1.ImageVolumeSource{
					Reference:  ref,
					PullPolicy: pullPolicy,
				},
			},
		},
	}
}

// Projected declares a Projected Volume combining multiple volume projections.
func Projected(name string, sources ...corev1.VolumeProjection) VolumeDecl {
	return ProjectedWithMode(name, 0, sources...)
}

// ProjectedWithMode declares a Projected Volume with an optional DefaultMode.
// A positive mode sets DefaultMode (use SecretFileMode for volumes containing
// Secrets or PodCertificates).
func ProjectedWithMode(name string, mode int32, sources ...corev1.VolumeProjection) VolumeDecl {
	cloned := make([]corev1.VolumeProjection, 0, len(sources))
	for i := range sources {
		cloned = append(cloned, *sources[i].DeepCopy())
	}

	src := &corev1.ProjectedVolumeSource{
		Sources: cloned,
	}
	if mode > 0 {
		m := mode
		src.DefaultMode = &m
	}

	return VolumeDecl{
		volume: corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				Projected: src,
			},
		},
	}
}

// MountOption configures a filesystem VolumeMount created by VolumeDecl.Mount.
type MountOption func(*corev1.VolumeMount)

// ReadOnly marks the container VolumeMount read-only.
func ReadOnly() MountOption {
	return func(m *corev1.VolumeMount) {
		m.ReadOnly = true
	}
}

// SubPath mounts a specific sub-path within the volume.
func SubPath(p string) MountOption {
	return func(m *corev1.VolumeMount) {
		m.SubPath = p
	}
}

// Propagation sets MountPropagation on the container VolumeMount.
func Propagation(p corev1.MountPropagationMode) MountOption {
	return func(m *corev1.VolumeMount) {
		mode := p
		m.MountPropagation = &mode
	}
}

// Attachment pairs a VolumeDecl with either a filesystem VolumeMount or a raw
// block VolumeDevice for a single container.
type Attachment struct {
	volume VolumeDecl
	mount  *corev1.VolumeMount
	device *corev1.VolumeDevice
}

// Mount attaches v as a filesystem VolumeMount at mountPath.
func (v VolumeDecl) Mount(mountPath string, opts ...MountOption) Attachment {
	m := &corev1.VolumeMount{
		Name:      v.volume.Name,
		MountPath: mountPath,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}

	return Attachment{
		volume: v,
		mount:  m,
	}
}

// Device attaches v as a raw block VolumeDevice at devicePath.
func (v VolumeDecl) Device(devicePath string) Attachment {
	return Attachment{
		volume: v,
		device: &corev1.VolumeDevice{
			Name:       v.volume.Name,
			DevicePath: devicePath,
		},
	}
}

func (a Attachment) clone() Attachment {
	out := Attachment{
		volume: FromVolume(a.volume.volume),
	}
	if a.mount != nil {
		out.mount = a.mount.DeepCopy()
	}

	if a.device != nil {
		out.device = a.device.DeepCopy()
	}

	return out
}
