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

package podspec

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Scheduling configures node placement fields on a Pod template.
type Scheduling struct {
	spec *corev1.PodSpec
}

// NodeSelector sets NodeSelector on the PodSpec.
func (s *Scheduling) NodeSelector(selector map[string]string) {
	if selector == nil {
		s.spec.NodeSelector = nil
		return
	}

	s.spec.NodeSelector = maps.Clone(selector)
}

// Tolerations sets Tolerations on the PodSpec.
func (s *Scheduling) Tolerations(tolerations ...corev1.Toleration) {
	if len(tolerations) == 0 {
		s.spec.Tolerations = nil
		return
	}

	cloned := make([]corev1.Toleration, 0, len(tolerations))
	for i := range tolerations {
		cloned = append(cloned, *tolerations[i].DeepCopy())
	}

	s.spec.Tolerations = cloned
}

// Affinity sets Affinity on the PodSpec.
func (s *Scheduling) Affinity(affinity *corev1.Affinity) {
	if affinity == nil {
		s.spec.Affinity = nil
		return
	}

	s.spec.Affinity = affinity.DeepCopy()
}

// NodeName sets NodeName on the PodSpec.
func (s *Scheduling) NodeName(name string) {
	s.spec.NodeName = name
}

// Pod is an immutable-by-derivation Pod template. Derive specialized templates
// with Extend without mutating the base template, then compile with BuildSpec
// or BuildPod.
type Pod struct {
	spec           corev1.PodSpec
	initContainers []*Container
	containers     []*Container
	volumes        []VolumeDecl
	errs           []error
}

// NewPod creates a new Pod template and applies fn to configure it.
func NewPod(fn func(*Pod)) *Pod {
	pod := &Pod{}
	if fn != nil {
		fn(pod)
	}

	return pod
}

// Extend deep-clones p, applies fn to the clone, and returns the derived
// template without mutating p.
func (p *Pod) Extend(fn func(*Pod)) *Pod {
	var clone *Pod
	if p == nil {
		clone = &Pod{}
	} else {
		clone = p.clone()
	}

	if fn != nil {
		fn(clone)
	}

	return clone
}

// RestartPolicy sets RestartPolicy on the PodSpec.
func (p *Pod) RestartPolicy(policy corev1.RestartPolicy) {
	p.spec.RestartPolicy = policy
}

// TerminationGracePeriodSeconds sets TerminationGracePeriodSeconds on the PodSpec.
func (p *Pod) TerminationGracePeriodSeconds(seconds int64) {
	s := seconds
	p.spec.TerminationGracePeriodSeconds = &s
}

// DisableServiceAccountToken sets AutomountServiceAccountToken to false.
func (p *Pod) DisableServiceAccountToken() {
	p.spec.AutomountServiceAccountToken = new(false)
}

// DisableServiceLinks sets EnableServiceLinks to false.
func (p *Pod) DisableServiceLinks() {
	p.spec.EnableServiceLinks = new(false)
}

// SecurityContext sets Pod-level SecurityContext on the PodSpec.
func (p *Pod) SecurityContext(sc *corev1.PodSecurityContext) {
	if sc == nil {
		p.spec.SecurityContext = nil
		return
	}

	p.spec.SecurityContext = sc.DeepCopy()
}

// ImagePullSecrets sets ImagePullSecrets on the PodSpec.
func (p *Pod) ImagePullSecrets(secrets ...corev1.LocalObjectReference) {
	if len(secrets) == 0 {
		p.spec.ImagePullSecrets = nil
		return
	}

	p.spec.ImagePullSecrets = slices.Clone(secrets)
}

// HostUsers sets HostUsers on the PodSpec.
func (p *Pod) HostUsers(hostUsers bool) {
	h := hostUsers
	p.spec.HostUsers = &h
}

// RuntimeClassName sets RuntimeClassName on the PodSpec. An empty name clears it.
func (p *Pod) RuntimeClassName(name string) {
	if name == "" {
		p.spec.RuntimeClassName = nil
		return
	}

	n := name
	p.spec.RuntimeClassName = &n
}

// Resources sets Pod-level ResourceRequirements on the PodSpec.
func (p *Pod) Resources(res *corev1.ResourceRequirements) {
	if res == nil {
		p.spec.Resources = nil
		return
	}

	p.spec.Resources = res.DeepCopy()
}

// ServiceAccountName sets ServiceAccountName on the PodSpec.
func (p *Pod) ServiceAccountName(name string) {
	p.spec.ServiceAccountName = name
}

// Volumes registers additional VolumeDecls on the PodSpec.
func (p *Pod) Volumes(volumes ...VolumeDecl) {
	p.volumes = append(p.volumes, cloneVolumeDecls(volumes)...)
}

// Scheduling configures node placement fields inside a scoped callback.
func (p *Pod) Scheduling(fn func(*Scheduling)) {
	if fn != nil {
		fn(&Scheduling{spec: &p.spec})
	}
}

// Container appends a main container configured by fn.
func (p *Pod) Container(name, image string, fn func(*Container)) {
	p.containers = append(p.containers, newContainer(name, image, fn))
}

// Containers appends pre-built ContainerSpecs (for example from FromContainer)
// as main containers.
func (p *Pod) Containers(specs ...ContainerSpec) {
	for _, spec := range specs {
		p.containers = append(p.containers, &Container{
			container: *spec.container.DeepCopy(),
			extraVols: cloneVolumeDecls(spec.extraVols),
		})
	}
}

// OverrideContainer mutates an existing named main container in place. If no
// main container has name, a validation error is recorded and returned by
// BuildSpec / BuildPod.
func (p *Pod) OverrideContainer(name string, fn func(*Container)) {
	for _, container := range p.containers {
		if container.container.Name == name {
			if fn != nil {
				fn(container)
			}

			return
		}
	}

	p.errs = append(p.errs, fmt.Errorf("podspec: container %q not found for override", name))
}

// InitContainer appends an init container configured by fn. Init container
// mounts are strictly isolated from main container mounts.
func (p *Pod) InitContainer(name, image string, fn func(*Container)) {
	p.initContainers = append(p.initContainers, newContainer(name, image, fn))
}

// OverrideInitContainer mutates an existing named init container in place. If
// no init container has name, a validation error is recorded and returned by
// BuildSpec / BuildPod.
func (p *Pod) OverrideInitContainer(name string, fn func(*Container)) {
	for _, container := range p.initContainers {
		if container.container.Name == name {
			if fn != nil {
				fn(container)
			}

			return
		}
	}

	p.errs = append(p.errs, fmt.Errorf("podspec: init container %q not found for override", name))
}

// InitContainers appends pre-built ContainerSpecs (for example from
// FromContainer) as init containers.
func (p *Pod) InitContainers(specs ...ContainerSpec) {
	for _, spec := range specs {
		p.initContainers = append(p.initContainers, &Container{
			container: *spec.container.DeepCopy(),
			extraVols: cloneVolumeDecls(spec.extraVols),
		})
	}
}

// BuildSpec compiles and validates p into a corev1.PodSpec.
//
// Volumes are collected and deduplicated automatically from all init and main
// container attachments (plus any explicit Volumes). BuildSpec returns an error
// if:
//   - any OverrideContainer or OverrideInitContainer targeted a missing name;
//   - two declarations with the same Volume name have different VolumeSources;
//   - a container declares duplicate MountPath or DevicePath entries;
//   - a volume name, mount path, or device path is empty; or
//   - two containers share the same name.
func (p *Pod) BuildSpec() (corev1.PodSpec, error) {
	if p == nil {
		return corev1.PodSpec{}, nil
	}

	if len(p.errs) > 0 {
		return corev1.PodSpec{}, errors.Join(p.errs...)
	}

	out := *p.spec.DeepCopy()
	volumes := newVolumeRegistry()

	for _, decl := range p.volumes {
		err := volumes.register(decl)
		if err != nil {
			return corev1.PodSpec{}, err
		}
	}

	seenContainers := make(map[string]struct{}, len(p.initContainers)+len(p.containers))

	if len(p.initContainers) > 0 {
		out.InitContainers = make([]corev1.Container, 0, len(p.initContainers))
		for _, spec := range p.initContainers {
			compiled, err := compileContainer(spec, volumes, seenContainers)
			if err != nil {
				return corev1.PodSpec{}, err
			}

			out.InitContainers = append(out.InitContainers, compiled)
		}
	}

	if len(p.containers) > 0 {
		out.Containers = make([]corev1.Container, 0, len(p.containers))
		for _, spec := range p.containers {
			compiled, err := compileContainer(spec, volumes, seenContainers)
			if err != nil {
				return corev1.PodSpec{}, err
			}

			out.Containers = append(out.Containers, compiled)
		}
	}

	out.Volumes = volumes.volumes()

	return out, nil
}

// BuildPod compiles p into a *corev1.Pod with meta.
func (p *Pod) BuildPod(meta metav1.ObjectMeta) (*corev1.Pod, error) {
	spec, err := p.BuildSpec()
	if err != nil {
		return nil, err
	}

	return &corev1.Pod{
		ObjectMeta: *meta.DeepCopy(),
		Spec:       spec,
	}, nil
}

// MustBuildSpec compiles p into a corev1.PodSpec, panicking if validation fails.
func (p *Pod) MustBuildSpec() corev1.PodSpec {
	spec, err := p.BuildSpec()
	if err != nil {
		panic(fmt.Sprintf("podspec: invalid pod spec: %v", err))
	}

	return spec
}

// MustBuildPod compiles p into a *corev1.Pod with meta, panicking if validation fails.
func (p *Pod) MustBuildPod(meta metav1.ObjectMeta) *corev1.Pod {
	pod, err := p.BuildPod(meta)
	if err != nil {
		panic(fmt.Sprintf("podspec: invalid pod: %v", err))
	}

	return pod
}

func (p *Pod) clone() *Pod {
	initContainers := make([]*Container, len(p.initContainers))
	for i := range p.initContainers {
		initContainers[i] = p.initContainers[i].clone()
	}

	containers := make([]*Container, len(p.containers))
	for i := range p.containers {
		containers[i] = p.containers[i].clone()
	}

	return &Pod{
		spec:           *p.spec.DeepCopy(),
		initContainers: initContainers,
		containers:     containers,
		volumes:        cloneVolumeDecls(p.volumes),
		errs:           slices.Clone(p.errs),
	}
}

type volumeRegistry struct {
	byName map[string]corev1.Volume
	order  []string
}

func newVolumeRegistry() *volumeRegistry {
	return &volumeRegistry{
		byName: make(map[string]corev1.Volume),
	}
}

func (r *volumeRegistry) register(decl VolumeDecl) error {
	vol := decl.Volume()
	if vol.Name == "" {
		return errors.New("podspec: volume name must not be empty")
	}

	if existing, ok := r.byName[vol.Name]; ok {
		if !equality.Semantic.DeepEqual(existing.VolumeSource, vol.VolumeSource) {
			return fmt.Errorf("podspec: conflicting VolumeSource for volume %q", vol.Name)
		}

		return nil
	}

	r.byName[vol.Name] = vol
	r.order = append(r.order, vol.Name)

	return nil
}

func (r *volumeRegistry) volumes() []corev1.Volume {
	if len(r.order) == 0 {
		return nil
	}

	out := make([]corev1.Volume, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.byName[name])
	}

	return out
}

func compileContainer(
	containerSpec *Container,
	volumes *volumeRegistry,
	seenContainers map[string]struct{},
) (corev1.Container, error) {
	container := *containerSpec.container.DeepCopy()
	if container.Name == "" {
		return corev1.Container{}, errors.New("podspec: container name must not be empty")
	}

	if _, dup := seenContainers[container.Name]; dup {
		return corev1.Container{}, fmt.Errorf("podspec: duplicate container name %q", container.Name)
	}

	seenContainers[container.Name] = struct{}{}

	for _, decl := range containerSpec.extraVols {
		err := volumes.register(decl)
		if err != nil {
			return corev1.Container{}, err
		}
	}

	mountPaths, err := indexMountPaths(container.Name, container.VolumeMounts)
	if err != nil {
		return corev1.Container{}, err
	}

	devicePaths, err := indexDevicePaths(container.Name, container.VolumeDevices)
	if err != nil {
		return corev1.Container{}, err
	}

	for _, att := range containerSpec.attachments {
		err := volumes.register(att.volume)
		if err != nil {
			return corev1.Container{}, err
		}

		err = applyAttachment(&container, att, mountPaths, devicePaths)
		if err != nil {
			return corev1.Container{}, err
		}
	}

	return container, nil
}

func indexMountPaths(containerName string, mounts []corev1.VolumeMount) (map[string]struct{}, error) {
	paths := make(map[string]struct{}, len(mounts))
	for _, existing := range mounts {
		if existing.MountPath == "" {
			return nil, fmt.Errorf("podspec: container %q has empty mountPath", containerName)
		}

		if _, dup := paths[existing.MountPath]; dup {
			return nil, fmt.Errorf("podspec: container %q has duplicate mountPath %q", containerName, existing.MountPath)
		}

		paths[existing.MountPath] = struct{}{}
	}

	return paths, nil
}

func indexDevicePaths(containerName string, devices []corev1.VolumeDevice) (map[string]struct{}, error) {
	paths := make(map[string]struct{}, len(devices))
	for _, existing := range devices {
		if existing.DevicePath == "" {
			return nil, fmt.Errorf("podspec: container %q has empty devicePath", containerName)
		}

		if _, dup := paths[existing.DevicePath]; dup {
			return nil, fmt.Errorf("podspec: container %q has duplicate devicePath %q", containerName, existing.DevicePath)
		}

		paths[existing.DevicePath] = struct{}{}
	}

	return paths, nil
}

func applyAttachment(
	container *corev1.Container,
	att Attachment,
	mountPaths map[string]struct{},
	devicePaths map[string]struct{},
) error {
	if att.mount != nil {
		if att.mount.MountPath == "" {
			return fmt.Errorf("podspec: container %q has empty mountPath for volume %q", container.Name, att.volume.Name())
		}

		if _, dup := mountPaths[att.mount.MountPath]; dup {
			return fmt.Errorf("podspec: container %q has duplicate mountPath %q", container.Name, att.mount.MountPath)
		}

		mountPaths[att.mount.MountPath] = struct{}{}
		container.VolumeMounts = append(container.VolumeMounts, *att.mount.DeepCopy())
	}

	if att.device != nil {
		if att.device.DevicePath == "" {
			return fmt.Errorf("podspec: container %q has empty devicePath for volume %q", container.Name, att.volume.Name())
		}

		if _, dup := devicePaths[att.device.DevicePath]; dup {
			return fmt.Errorf("podspec: container %q has duplicate devicePath %q", container.Name, att.device.DevicePath)
		}

		devicePaths[att.device.DevicePath] = struct{}{}
		container.VolumeDevices = append(container.VolumeDevices, *att.device.DeepCopy())
	}

	return nil
}
