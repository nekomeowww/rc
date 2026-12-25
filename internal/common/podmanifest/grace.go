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

package podmanifest

import "time"

// The stop budgets of an rc runtime Pod. The manager sets
// TerminationGracePeriod on the Pod, and rc-kube bounds the stop of each
// container by its budget.
//
// NOTICE: the kubelet sends SIGKILL to every container once the grace
// period, counted from the start of preStop, ends. Native Sidecars stop
// after the main container, in reverse order, within the same period, so the
// budgets add up instead of overlapping: RuntimeStopBudget (40s) +
// DockerStopBudget (20s) + BlockUnmountBudget (15s) for each of two mount
// sidecars (for example the Home and Docker data Block volumes) = 90s =
// TerminationGracePeriod. TestStopBudget in cmd/rc-kube checks the sum.
// Source: https://github.com/kubernetes/website/blob/b9ab6105d0e3b6824dc368d3dd3b101fb4774575/content/en/docs/concepts/workloads/pods/sidecar-containers.md?plain=1#L71-L75
// Source: https://github.com/kubernetes/website/blob/b9ab6105d0e3b6824dc368d3dd3b101fb4774575/content/en/docs/concepts/workloads/pods/sidecar-containers.md?plain=1#L100-L102
// Reference: https://github.com/kubernetes/enhancements/tree/release-1.33/keps/sig-node/753-sidecar-containers
//
// TODO: a Pod with more than two Block mounts (additional Block volumes) has
// more mount sidecars than the grace period covers, and its last unmounts
// can be killed. Derive the grace period from the Pod's sidecars when such
// Pods need a clean unmount of every volume.
const (
	// TerminationGracePeriod is the terminationGracePeriodSeconds of rc
	// runtime Pods: Workspace, Editor, build, and Device Pods.
	TerminationGracePeriod = 90 * time.Second
	// RuntimeStopBudget bounds the stop of all Modules of the runtime
	// container (RuntimeContainerName).
	RuntimeStopBudget = 40 * time.Second
	// DockerStopBudget bounds the stop of all Modules of the Docker sidecar
	// (DockerContainerName), dockerd included.
	DockerStopBudget = 20 * time.Second
	// BlockUnmountBudget bounds sync and umount of one mount sidecar
	// (MountBlockSubcommand).
	BlockUnmountBudget = 15 * time.Second
)

// DockerShutdownTimeout is the dockerd --shutdown-timeout the manager passes
// to the Docker sidecar.
//
// NOTICE: dockerd treats it as a minimum. It stops each container within the
// container's own stop timeout and bounds its whole shutdown by the largest
// of this value and every container stop timeout plus 5s, so with the
// default container stop timeout of 10s dockerd stops within 15s. The value
// is pinned so that bound does not depend on the dockerd default (15s).
// Source: https://github.com/moby/moby/blob/8d9e3502aba39127e4d12196dae16d306f76993d/daemon/daemon.go#L1233-L1264
// Source: https://github.com/moby/moby/blob/8d9e3502aba39127e4d12196dae16d306f76993d/daemon/config/config.go#L47-L49
const DockerShutdownTimeout = 10 * time.Second
