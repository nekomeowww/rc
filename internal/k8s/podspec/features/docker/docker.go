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

// Package docker renders the Docker Feature into the Docker sidecar of a
// Workspace Pod: the dockerd command line, the security context and startup
// probe of the decided mode, and the Docker entry of the Pod Manifest. The
// sidecar's storage, mounts, and resources are rendered by podspec.
package docker

import (
	"errors"
	"fmt"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	// SocketDir is the guest tmpfs directory shared between dockerd and the
	// Workspace runtime container.
	SocketDir = "/run/rc/docker"
	// SocketPath is the Docker socket the Workspace dials.
	SocketPath = SocketDir + "/docker.sock"
	// DaemonSocketPath is the socket dockerd listens on in lazy mode, behind
	// the docker Module that listens on SocketPath.
	DaemonSocketPath = SocketDir + "/dockerd.sock"
	// HostEnvValue is exported as DOCKER_HOST inside the Workspace.
	HostEnvValue = "unix://" + SocketPath
)

// Intent is the part of the Pod intent the Docker renderer reads. It comes
// from manager config and the storage the manager chose, and never holds the
// mode: the mode is the enabled docker Feature.
type Intent struct {
	// Lazy starts dockerd on the first client connection.
	Lazy bool
	// DataRoot is where the mount-docker-data sidecar mounts a Block-mode
	// data volume. Empty keeps the dockerd default data root.
	DataRoot string
	// RegistryMirror is passed to dockerd when set.
	RegistryMirror string
	// Group owns the Docker socket, so the agent user can reach it.
	Group int64
}

// Patch is the Pod change of the Docker Feature to the Docker sidecar.
type Patch struct {
	// Daemon is the dockerd command line that follows "--" of rc-kube run.
	Daemon []string
	// StartupProbe is nil in lazy mode.
	StartupProbe    *corev1.Probe
	SecurityContext *corev1.SecurityContext
}

// Render returns the Docker sidecar changes and the manifest entry of the
// enabled docker Feature.
func Render(feature runtimedef.EnabledFeature, intent Intent) (Patch, *podmanifest.Docker, error) {
	if feature.Name != runtimedef.FeatureDocker {
		return Patch{}, nil, fmt.Errorf("render Docker: Feature %q is not %q", feature.Name, runtimedef.FeatureDocker)
	}

	mode := runtimedef.DockerMode(feature.Mode)
	switch mode {
	case runtimedef.DockerModeUnprivileged, runtimedef.DockerModePrivileged, runtimedef.DockerModeUnsafePrivileged:
	default:
		return Patch{}, nil, fmt.Errorf("render Docker: unsupported Docker mode %q", feature.Mode)
	}

	if mode == runtimedef.DockerModeUnprivileged && intent.DataRoot != "" {
		return Patch{}, nil, errors.New("render Docker: unprivileged docker sidecar cannot use block-mode storage volumes")
	}

	entry := &podmanifest.Docker{
		Mode:   mode,
		Lazy:   intent.Lazy,
		Socket: SocketPath,
	}

	group := "--group=" + strconv.FormatInt(intent.Group, 10)

	var patch Patch

	if intent.Lazy {
		entry.DaemonSocket = DaemonSocketPath
		entry.Group = intent.Group

		// WORKAROUND: Invoke `docker-init -- dockerd` directly instead of
		// `dockerd-entrypoint.sh`. Inside a Kata microVM, dockerd-entrypoint.sh
		// spends ~16s in shell dind/modprobe/iptables probes and also binds an
		// unauthenticated tcp://0.0.0.0:2375 listener when DOCKER_TLS_CERTDIR is
		// empty. Starting dockerd under docker-init (tini) preserves zombie
		// reaping while cutting first-activation boot from ~18.5s to ~2.1s.
		// Skipping the script also skips the cgroup v2 nesting step of its
		// dind script, so the docker Module of rc-kube runs that step itself
		// before it starts dockerd (see nestCgroup in
		// internal/rckube/dockerd/cgroup.go).
		// Remove when: dockerd-entrypoint.sh no longer adds seconds to the
		// first activation in a Kata guest.
		patch.Daemon = []string{
			"docker-init",
			"--",
			"dockerd",
			"--host=unix://" + DaemonSocketPath,
			group,
		}

		// NOTICE: Intentionally omit StartupProbe in lazy mode. Per Kubernetes
		// KEP-753 (Native Sidecars), Kubelet blocks starting the main rc-kube
		// container until every native sidecar's StartupProbe succeeds. Because
		// the docker Module binds /run/rc/docker/docker.sock in milliseconds and
		// only starts dockerd on the first client connection (and rc-kube never
		// dials DOCKER_HOST at startup), omitting StartupProbe lets Kubelet
		// start rc-kube immediately in parallel without waiting for a 1s
		// Exec probe tick over CRI -> kata-agent.
		// Reference: https://github.com/kubernetes/enhancements/tree/release-1.33/keps/sig-node/753-sidecar-containers#startup
	} else {
		// NOTICE: dockerd-entrypoint.sh is the ENTRYPOINT of the docker:dind
		// images, which the sidecar ran before rc-kube run. Running it keeps
		// the cgroup v2 nesting setup of its dind script in eager mode; the
		// docker Module nests the cgroup before it, so the script then finds
		// nothing left to move or enable.
		// Reference: `docker image inspect docker:28-dind --format
		// '{{json .Config.Entrypoint}}'` prints ["dockerd-entrypoint.sh"]
		// (checked 2026-12-25).
		patch.Daemon = []string{
			"dockerd-entrypoint.sh",
			"--host=" + HostEnvValue,
			group,
		}

		patch.StartupProbe = &corev1.Probe{
			Exec: &corev1.ExecAction{
				Command: []string{
					"docker",
					"-H",
					HostEnvValue,
					"info",
				},
			},
			PeriodSeconds:    2,
			TimeoutSeconds:   5,
			FailureThreshold: 60,
		}
	}

	if intent.DataRoot != "" {
		entry.DataRoot = intent.DataRoot
		entry.BlockVolume = true

		patch.Daemon = append(patch.Daemon, "--data-root="+intent.DataRoot)
	}

	if intent.RegistryMirror != "" {
		patch.Daemon = append(patch.Daemon, "--registry-mirror="+intent.RegistryMirror)
	}

	patch.SecurityContext = &corev1.SecurityContext{
		RunAsNonRoot: ptr.To(false),
		RunAsUser:    ptr.To[int64](0),
		RunAsGroup:   ptr.To[int64](0),
	}
	if mode != runtimedef.DockerModeUnprivileged {
		// NOTICE: VM-isolated runtimes (such as Kata) run dockerd privileged
		// inside the guest kernel; user-namespace runtimes (such as Sysbox)
		// set Unprivileged=true and omit privileged: true.
		patch.SecurityContext.Privileged = ptr.To(true)
	}

	return patch, entry, nil
}
