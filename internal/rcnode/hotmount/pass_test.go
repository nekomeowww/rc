//go:build !windows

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

package hotmountctrl

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount/hostmounttest"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/safemount"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

func defaultMounts() *hostmounttest.Mounter {
	return hostmounttest.New(testWorkspaceBus, testRootsBus, carrierSource("carrier-uid-a"), carrierSource("carrier-uid-b"))
}

// testSubPath is the sub path of the Worktree that a sub path mount exposes.
const testSubPath = "packages/app"

// testInjectedRCKube is where the manager injects rc-kube into a Linux
// runtime container.
const testInjectedRCKube = "/opt/rc/bin/rc-kube"

// testInjectedCommand is the command of a container that runs the injected
// rc-kube.
var testInjectedCommand = []string{testInjectedRCKube, "run"}

// testRevalidateWorkspaceSrc is the revalidate flag of testMountPath in a
// container that mounts the workspace bus at /workspace.
const testRevalidateWorkspaceSrc = "--path=/workspace/src"

func TestPassSync(t *testing.T) {
	t.Parallel()

	t.Run("attaches a mount and reports Attached", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		recheck, err := env.reconcile()
		require.NoError(t, err)
		assert.False(t, recheck)

		target := testWorkspaceBus + "/src"
		assert.Equal(t, hostmounttest.Mount{Source: carrierSource("carrier-uid-a")}, env.mounts.Attached[target])
		assert.Equal(t, hostmounttest.Mkdir{UID: 1000, GID: 1000}, env.mounts.Mkdirs[target], "the mount point belongs to the Workspace user")

		condition, ok := env.condition(m)
		require.True(t, ok)
		assert.Equal(t, corev1.ConditionTrue, condition.Status)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason)

		assert.Contains(t, env.loadRecords(), testPodUID, "the mount is recorded")

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.Equal(t, 1, env.mounts.Attaches, "an attached mount is kept")
	})

	// ROOT CAUSE:
	//
	// The tenant owns the mount point that MkdirAllBeneath creates, and can
	// rename it before AttachTo. move_mount attaches to the pinned directory,
	// so the mount appeared at the new name while the record named the old
	// one. A later detach found nothing at the recorded path, dropped the
	// attachment, and released the carrier under a mount that still existed.
	//
	// mountAttachment now checks the mount table at the recorded path after
	// AttachTo and detaches a moved mount through its handle.
	t.Run("detaches a mount whose mount point the tenant moved before the attach", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		mounts := defaultMounts()
		mounts.MoveBeforeAttach[testWorkspaceBus+"/src"] = testWorkspaceBus + "/moved"
		env := newTestEnv(t, mounts, workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.Error(t, err)

		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/moved"), "the moved mount is detached")
		assert.Contains(t, env.mounts.Detached, testWorkspaceBus+"/moved")
		assert.NotContains(t, env.ctrl.records, testPodUID, "no attachment is recorded")

		condition, ok := env.condition(m)
		require.True(t, ok)
		assert.Equal(t, hotmount.ReasonFailed, condition.Reason)
		assert.Contains(t, condition.Message, "was moved")
	})

	t.Run("attaches a read-only sub path and its read-only Worktree root", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		m.SubPath = testSubPath
		m.ReadOnly = true
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		source := carrierSource("carrier-uid-a")
		assert.Equal(t, hostmounttest.Mount{Source: source + "/" + testSubPath, ReadOnly: true}, env.mounts.Attached[testWorkspaceBus+"/src"])
		assert.Equal(t, hostmounttest.Mount{Source: source, ReadOnly: true}, env.mounts.Attached[testRootsBus+"/wt-1"])

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason)
	})

	// ROOT CAUSE:
	//
	// sameIdentity treated a Worktree root as the same attachment whatever
	// its mode, so a root attached read-write stayed writable after every
	// mount of the Worktree turned read-only. The manager admits Worktree
	// writers by the desired mode, so another Workspace could be admitted as
	// the writer while this one still wrote through /mnt/rc/worktrees.
	//
	// A writable root no longer serves a read-only want: it is detached,
	// reported Busy while held, and attached again read-only.
	t.Run("attaches the Worktree root again read-only when its mounts turn read-only", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		m.SubPath = testSubPath
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)
		require.False(t, env.mounts.Attached[testRootsBus+"/wt-1"].ReadOnly)

		m.ReadOnly = true
		env.setDesired(m)

		for range 3 {
			_, err = env.reconcile()
			require.NoError(t, err)
		}

		source := carrierSource("carrier-uid-a")
		assert.Equal(t, hostmounttest.Mount{Source: source + "/" + testSubPath, ReadOnly: true}, env.mounts.Attached[testWorkspaceBus+"/src"])
		assert.Equal(t, hostmounttest.Mount{Source: source, ReadOnly: true}, env.mounts.Attached[testRootsBus+"/wt-1"], "no writable path to the Worktree is left")

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason)
	})

	t.Run("keeps a read-only Worktree root while a writable mount waits for it", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		m.SubPath = testSubPath
		m.ReadOnly = true
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		m.ReadOnly = false
		env.setDesired(m)

		_, err = env.reconcile()
		require.NoError(t, err)

		assert.Equal(t, hostmounttest.Mount{Source: carrierSource("carrier-uid-a"), ReadOnly: true}, env.mounts.Attached[testRootsBus+"/wt-1"], "a read-only root only loses function, so it is kept")
		assert.False(t, env.mounts.Attached[testWorkspaceBus+"/src"].ReadOnly, "the visible mount turns writable")
	})

	t.Run("idmaps the mount only when the Pod has hostUsers false", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		pod := workspacePod(m)
		pod.Spec.HostUsers = ptr.To(false)
		env := newTestEnv(t, defaultMounts(), pod, carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(env.ctrl.host.procRoot, "1234", "ns", "user"), env.mounts.Attached[testWorkspaceBus+"/src"].IDMap)

		hostPod := workspacePod(m)
		hostPod.Spec.HostUsers = ptr.To(true)
		hostEnv := newTestEnv(t, defaultMounts(), hostPod, carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err = hostEnv.reconcile()
		require.NoError(t, err)
		assert.Empty(t, hostEnv.mounts.Attached[testWorkspaceBus+"/src"].IDMap)
	})

	t.Run("moves to a new carrier without remounting", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim), carrierPod("carrier-b", "carrier-uid-b", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		m.Carrier = "carrier-b"
		env.setDesired(m)

		_, err = env.reconcile()
		require.NoError(t, err)

		assert.Equal(t, 1, env.mounts.Attaches)
		a := env.ctrl.records[testPodUID].Attachments[nodestate.AttachmentKey(hotmount.RoleWorkspace, testMountPath)]
		assert.Equal(t, "carrier-b", a.Carrier)

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason, "the condition type does not change with the carrier")
	})

	t.Run("detaches, revalidates, reports Busy while held, then Released", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		env.mounts.Holders[testDevice] = []hostmount.Holder{{PID: 77, Comm: "virtiofsd", Kind: "fd"}}
		m.Detach = true
		env.setDesired(m)

		recheck, err := env.reconcile()
		require.NoError(t, err)
		assert.True(t, recheck, "a busy mount is checked again on the local timer")
		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
		assert.Equal(t, [][]string{{"rc-kube", hotmount.RevalidateSubcommand, testRevalidateWorkspaceSrc}}, env.cri.execs)

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonBusy, condition.Reason)
		assert.Contains(t, condition.Message, "pid 77 (virtiofsd, fd)")
		assert.Equal(t, []string{carrierSource("carrier-uid-a")}, env.mounts.HolderTrees, "holders are looked for only inside the claim")
		assert.True(t, env.ctrl.claimInUse(testNamespace, testClaim), "a busy mount keeps its claim in use")

		env.mounts.Holders[testDevice] = nil

		recheck, err = env.reconcile()
		require.NoError(t, err)
		assert.False(t, recheck)
		assert.Len(t, env.cri.execs, 2, "revalidation is retried with the holder check")

		condition, _ = env.condition(m)
		assert.Equal(t, hotmount.ReasonReleased, condition.Reason)
		assert.False(t, env.ctrl.claimInUse(testNamespace, testClaim))
		assert.NotContains(t, env.loadRecords(), testPodUID, "the record is deleted")

		env.setDesired()

		_, err = env.reconcile()
		require.NoError(t, err)

		_, ok := env.condition(m)
		assert.False(t, ok, "the condition of a mount no longer desired is removed")
	})

	// ROOT CAUSE:
	//
	// revalidate ran the bare rc-kube, but the manager injects rc-kube at
	// /opt/rc/bin/rc-kube, which is not on the PATH of the runtime
	// container. The exec failed with "executable file not found in $PATH",
	// so every hot unmount stayed Busy in the Kind e2e suite.
	//
	// revalidate now runs the rc-kube that the runtime container runs, and
	// the rc-kube on PATH only when an image provides it.
	t.Run("revalidates with the rc-kube that the runtime container runs", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		pod := workspacePod(m)
		pod.Spec.Containers = []corev1.Container{{
			Name:         podmanifest.RuntimeContainerName,
			Command:      testInjectedCommand,
			VolumeMounts: busMounts(),
		}}
		env := newTestEnv(t, defaultMounts(), pod, carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		m.Detach = true
		env.setDesired(m)

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.Equal(t, [][]string{{testInjectedRCKube, hotmount.RevalidateSubcommand, testRevalidateWorkspaceSrc}}, env.cri.execs)
	})

	// ROOT CAUSE:
	//
	// Under Kata, every container mounts its own virtiofs submount of a bus
	// volume, so the Docker sidecar's /workspace is a separate guest
	// superblock with its own dentry for the mount point. A `docker run -v
	// /workspace/repo:...` makes the sidecar look the mount point up, and the
	// guest keeps that dentry cached after the Docker container is gone.
	// revalidate ran only in the runtime container, so nothing made the
	// sidecar's superblock look the mount point up again; the guest never
	// sent FUSE FORGET, virtiofsd kept its fd to the detached file system,
	// and the hot unmount stayed Busy until the guest dropped its caches.
	//
	// revalidate now runs in every running container that mounts the bus
	// volume, restartable init containers such as the Docker sidecar
	// included, at the path that container mounts the volume at.
	// Reference: evidence note of ADR 0018, "Kata with Docker".
	t.Run("revalidates in every running container that mounts the bus", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		pod := workspacePod(m)
		always := corev1.ContainerRestartPolicyAlways
		pod.Spec.InitContainers = []corev1.Container{
			{
				Name:    "mount-home",
				Command: testInjectedCommand,
			},
			{
				Name:          podmanifest.DockerContainerName,
				Command:       testInjectedCommand,
				RestartPolicy: &always,
				VolumeMounts: []corev1.VolumeMount{
					{
						Name:      hotmount.WorkspaceVolume,
						MountPath: "/docker-workspace",
					},
				},
			},
			{
				Name:          "stopped-sidecar",
				RestartPolicy: &always,
				VolumeMounts:  busMounts(),
			},
		}
		running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{
			{
				Name:        "mount-home",
				ContainerID: "containerd://ctr-home",
				State:       running,
			},
			{
				Name:        podmanifest.DockerContainerName,
				ContainerID: "containerd://ctr-docker",
				State:       running,
			},
			{
				Name:        "stopped-sidecar",
				ContainerID: "containerd://ctr-stopped",
			},
		}
		env := newTestEnv(t, defaultMounts(), pod, carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		m.Detach = true
		env.setDesired(m)

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"ctr-docker", "ctr-1"}, env.cri.execIn, "only running containers that mount the bus are revalidated")
		assert.ElementsMatch(t, [][]string{
			{testInjectedRCKube, hotmount.RevalidateSubcommand, "--path=/docker-workspace/src"},
			{"rc-kube", hotmount.RevalidateSubcommand, testRevalidateWorkspaceSrc},
		}, env.cri.execs)

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonReleased, condition.Reason)
	})

	t.Run("waits for a carrier that is not running", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		carrier := carrierPod("carrier-a", "carrier-uid-a", testClaim)
		carrier.Status.Phase = corev1.PodPending
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrier)

		recheck, err := env.reconcile()
		require.NoError(t, err)
		assert.True(t, recheck)

		condition, _ := env.condition(m)
		assert.Equal(t, corev1.ConditionFalse, condition.Status)
		assert.Equal(t, hotmount.ReasonAttaching, condition.Reason)
		assert.Contains(t, condition.Message, "not running")
		assert.Empty(t, env.mounts.Attached)
	})

	t.Run("fails on a symlink in the sub path and records nothing", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		m.SubPath = "link"
		mounts := defaultMounts()
		mounts.FailBeneath[carrierSource("carrier-uid-a")+"/link"] = safemount.ErrSymlink
		env := newTestEnv(t, mounts, workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.Error(t, err, "a failed mount is retried with backoff")

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonFailed, condition.Reason)
		assert.Contains(t, condition.Message, safemount.ErrSymlink.Error())
		assert.NotEmpty(t, env.recorder.Events)
		assert.False(t, env.ctrl.claimInUse(testNamespace, testClaim))
	})

	t.Run("keeps mounts when the annotation cannot be decoded", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		env.updatePod(testPodName, func(pod *corev1.Pod) {
			pod.Annotations[hotmount.DesiredAnnotation] = "{"
		})

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.True(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
	})

	t.Run("detaches the mounts of a Pod that is gone", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		env.deletePod(testPodName)

		_, err = env.reconcile()
		require.NoError(t, err)
		assert.False(t, env.mounts.IsMounted(testWorkspaceBus+"/src"))
		assert.Empty(t, env.cri.execs, "a container that is gone is not revalidated")
		assert.Empty(t, env.ctrl.records)
	})

	t.Run("reports a detach failure as Busy", func(t *testing.T) {
		t.Parallel()

		m := testMount()
		env := newTestEnv(t, defaultMounts(), workspacePod(m), carrierPod("carrier-a", "carrier-uid-a", testClaim))

		_, err := env.reconcile()
		require.NoError(t, err)

		env.mounts.FailDetach[testWorkspaceBus+"/src"] = errors.New("device or resource busy")
		m.Detach = true
		env.setDesired(m)

		_, err = env.reconcile()
		require.Error(t, err)

		condition, _ := env.condition(m)
		assert.Equal(t, hotmount.ReasonBusy, condition.Reason)
		assert.Contains(t, condition.Message, "device or resource busy")
	})
}

func TestOutcomeMountCondition(t *testing.T) {
	t.Parallel()

	m := testMount()
	sig := m.Signature()
	key := nodestate.AttachmentKey(hotmount.RoleWorkspace, testMountPath)

	recordWith := func(state nodestate.AttachmentState) *nodestate.PodRecord {
		record := nodestate.NewPodRecord(testPodUID, testNamespace, testPodName)
		record.Attachments[key] = &nodestate.Attachment{Role: hotmount.RoleWorkspace, Rel: testMountPath, Users: []string{sig}, State: state}

		return record
	}
	empty := nodestate.NewPodRecord(testPodUID, testNamespace, testPodName)

	t.Run("reports an attached mount", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		condition := out.mountCondition(m, recordWith(nodestate.StateAttached))
		assert.Equal(t, corev1.ConditionTrue, condition.Status)
		assert.Equal(t, hotmount.ReasonAttached, condition.Reason)
		assert.Equal(t, m.ConditionType(), string(condition.Type))
	})

	t.Run("reports what an attaching mount waits for", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		out.wait(&wantedAttachment{Users: []string{sig}}, "waiting for the carrier")

		condition := out.mountCondition(m, empty)
		assert.Equal(t, corev1.ConditionFalse, condition.Status)
		assert.Equal(t, hotmount.ReasonAttaching, condition.Reason)
		assert.Equal(t, "waiting for the carrier", condition.Message)
	})

	t.Run("reports a failure before anything else", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		out.fail(&wantedAttachment{Users: []string{sig}}, "claim is a Block volume")

		condition := out.mountCondition(m, recordWith(nodestate.StateAttached))
		assert.Equal(t, hotmount.ReasonFailed, condition.Reason)
		assert.Equal(t, "claim is a Block volume", condition.Message)
	})

	t.Run("reports a detached mount as Busy until its attachment is gone", func(t *testing.T) {
		t.Parallel()

		detached := m
		detached.Detach = true

		out := newOutcome()
		out.setBusy(key, "claim claim-1 is still used by pid 77 (sleep, cwd)")

		condition := out.mountCondition(detached, recordWith(nodestate.StateDetached))
		assert.Equal(t, hotmount.ReasonBusy, condition.Reason)
		assert.Equal(t, "claim claim-1 is still used by pid 77 (sleep, cwd)", condition.Message)

		condition = out.mountCondition(detached, empty)
		assert.Equal(t, hotmount.ReasonReleased, condition.Reason)
	})
}

func TestOutcome(t *testing.T) {
	t.Parallel()

	both := &wantedAttachment{Users: []string{"sig-a", "sig-b"}}

	t.Run("fails a wanted attachment only when every mount it serves failed", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		out.fail(&wantedAttachment{Users: []string{"sig-a"}}, "failed")
		assert.False(t, out.allFailed(both))

		out.fail(&wantedAttachment{Users: []string{"sig-b"}}, "failed")
		assert.True(t, out.allFailed(both))
	})

	t.Run("waits on a wait error and fails on any other", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		out.failOrWait(both, waitFor("carrier is not running yet"))
		assert.True(t, out.pending(), "a wait is rechecked")
		require.NoError(t, out.err())

		out.failOrWait(both, assert.AnError)
		require.EqualError(t, out.err(), "2 hot mounts failed")
	})

	t.Run("is pending while a detach is busy", func(t *testing.T) {
		t.Parallel()

		out := newOutcome()
		assert.False(t, out.pending())

		out.setBusy("workspace:src", "busy")
		assert.True(t, out.pending())
	})
}
