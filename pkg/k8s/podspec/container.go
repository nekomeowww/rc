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
	"slices"

	corev1 "k8s.io/api/core/v1"
)

// Container configures a single container (main or init) inside a Pod template.
type Container struct {
	container   corev1.Container
	attachments []Attachment
	extraVols   []VolumeDecl
}

// ContainerSpec wraps a pre-built corev1.Container together with any
// VolumeDecls that its mounts or devices reference (for example a Native
// Sidecar built by an external helper).
type ContainerSpec struct {
	container corev1.Container
	extraVols []VolumeDecl
}

// FromContainer wraps a pre-built corev1.Container along with any VolumeDecls
// that its VolumeMounts or VolumeDevices reference.
func FromContainer(container corev1.Container, volumes ...VolumeDecl) ContainerSpec {
	return ContainerSpec{
		container: *container.DeepCopy(),
		extraVols: cloneVolumeDecls(volumes),
	}
}

func newContainer(name, image string, fn func(*Container)) *Container {
	c := &Container{
		container: corev1.Container{
			Name:  name,
			Image: image,
		},
	}
	if fn != nil {
		fn(c)
	}

	return c
}

// Name updates the container name (useful when deriving a specialized container
// via OverrideContainer / OverrideInitContainer).
func (c *Container) Name(name string) {
	c.container.Name = name
}

// Image sets Image on the container.
func (c *Container) Image(image string) {
	c.container.Image = image
}

// ImagePullPolicy sets ImagePullPolicy on the container.
func (c *Container) ImagePullPolicy(policy corev1.PullPolicy) {
	c.container.ImagePullPolicy = policy
}

// Command sets Command on the container.
func (c *Container) Command(cmd ...string) {
	c.container.Command = slices.Clone(cmd)
}

// Args sets Args on the container.
func (c *Container) Args(args ...string) {
	c.container.Args = slices.Clone(args)
}

// Env appends environment variables to the container.
func (c *Container) Env(env ...corev1.EnvVar) {
	for i := range env {
		c.container.Env = append(c.container.Env, *env[i].DeepCopy())
	}
}

// SetEnv replaces all environment variables on the container.
func (c *Container) SetEnv(env ...corev1.EnvVar) {
	if len(env) == 0 {
		c.container.Env = nil
		return
	}

	out := make([]corev1.EnvVar, 0, len(env))
	for i := range env {
		out = append(out, *env[i].DeepCopy())
	}

	c.container.Env = out
}

// EnvFrom appends EnvFrom sources to the container.
func (c *Container) EnvFrom(sources ...corev1.EnvFromSource) {
	for i := range sources {
		c.container.EnvFrom = append(c.container.EnvFrom, *sources[i].DeepCopy())
	}
}

// EnvFromSecret appends an EnvFrom SecretRef source to the container.
func (c *Container) EnvFromSecret(secretName string) {
	c.container.EnvFrom = append(c.container.EnvFrom, corev1.EnvFromSource{
		SecretRef: &corev1.SecretEnvSource{
			Name: secretName,
		},
	})
}

// Ports appends container ports to the container.
func (c *Container) Ports(ports ...corev1.ContainerPort) {
	for i := range ports {
		c.container.Ports = append(c.container.Ports, *ports[i].DeepCopy())
	}
}

// SecurityContext sets SecurityContext on the container.
func (c *Container) SecurityContext(sc *corev1.SecurityContext) {
	if sc == nil {
		c.container.SecurityContext = nil
		return
	}

	c.container.SecurityContext = sc.DeepCopy()
}

// Resources sets ResourceRequirements on the container.
func (c *Container) Resources(res corev1.ResourceRequirements) {
	c.container.Resources = *res.DeepCopy()
}

// Attach appends volume mounts or raw block devices to the container.
// Referenced VolumeDecls are collected and deduplicated into PodSpec.Volumes
// when the Pod is built.
func (c *Container) Attach(attachments ...Attachment) {
	for i := range attachments {
		c.attachments = append(c.attachments, attachments[i].clone())
	}
}

// NativeSidecar marks an init container as a Kubernetes Native Sidecar
// (RestartPolicy=Always).
func (c *Container) NativeSidecar() {
	always := corev1.ContainerRestartPolicyAlways
	c.container.RestartPolicy = &always
}

// StartupProbe sets StartupProbe on the container.
func (c *Container) StartupProbe(probe *corev1.Probe) {
	if probe == nil {
		c.container.StartupProbe = nil
		return
	}

	c.container.StartupProbe = probe.DeepCopy()
}

// ReadinessProbe sets ReadinessProbe on the container.
func (c *Container) ReadinessProbe(probe *corev1.Probe) {
	if probe == nil {
		c.container.ReadinessProbe = nil
		return
	}

	c.container.ReadinessProbe = probe.DeepCopy()
}

// WorkingDir sets WorkingDir on the container.
func (c *Container) WorkingDir(dir string) {
	c.container.WorkingDir = dir
}

func (c *Container) clone() *Container {
	attachments := make([]Attachment, len(c.attachments))
	for i := range c.attachments {
		attachments[i] = c.attachments[i].clone()
	}

	return &Container{
		container:   *c.container.DeepCopy(),
		attachments: attachments,
		extraVols:   cloneVolumeDecls(c.extraVols),
	}
}

func cloneVolumeDecls(vols []VolumeDecl) []VolumeDecl {
	if len(vols) == 0 {
		return nil
	}

	out := make([]VolumeDecl, len(vols))
	for i := range vols {
		out[i] = FromVolume(vols[i].volume)
	}

	return out
}
