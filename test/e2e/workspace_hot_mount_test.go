//go:build e2e
// +build e2e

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

package e2e

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/test/utils"
)

const (
	// hotMountTimeout covers a carrier Pod start, kubelet staging the cloned
	// Worktree PVC, and rc-node attaching the mount.
	hotMountTimeout = 3 * time.Minute
	// dependencyTimeout covers the Repository checkout Job, the Worktree PVC
	// clone, and the Worktree bootstrap Job.
	dependencyTimeout = 5 * time.Minute
)

// The Worktree hot-mount spec of ADR 0018: rc-node attaches a Worktree to a
// running Linux Workspace Pod through its hot-mount bus and a carrier Pod,
// and detaches it again, without replacing the runtime Pod.
var _ = Describe("Workspace Worktree hot mounts", Label("hot-mount"), Ordered, func() {
	const (
		remoteName    = "hot-mount-git-remote"
		repoName      = "hot-mount-repo"
		worktreeName  = "hot-mount-worktree"
		workspaceName = "hot-mount"
		mountName     = "repo"
		mountPath     = "repo"
		readmeText    = "hot mounted"
	)

	var podUID string

	BeforeAll(func() {
		By("waiting for the rc-node DaemonSet rollout")
		_, err := utils.Kubectl("rollout", "status", "daemonset/rc-node", "-n", namespace, "--timeout=3m")
		Expect(err).NotTo(HaveOccurred(), "rc-node did not become available")

		By("starting an in-cluster Git remote")
		Expect(utils.KubectlApply(gitRemoteManifest(workspaceNamespace, remoteName, readmeText))).To(Succeed())
		_, err = utils.Kubectl("wait", "pod/"+remoteName, "-n", workspaceNamespace, "--for=condition=Ready", "--timeout=2m")
		Expect(err).NotTo(HaveOccurred(), "the Git remote did not become Ready")

		By("creating a Repository and a Worktree of it")
		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: repositories.rc.ayaka.io/v1alpha1
kind: Repository
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  remote:
    url: git://%[3]s.%[2]s.svc.cluster.local:9418/repo.git
  ref: refs/heads/main
  storage:
    storageClassName: %[4]s
    size: 1Gi
---
apiVersion: repositories.rc.ayaka.io/v1alpha1
kind: Worktree
metadata:
  name: %[5]s
  namespace: %[2]s
spec:
  repositoryRef:
    name: %[1]s
  branch: e2e/hot-mount
`, repoName, workspaceNamespace, remoteName, workspaceStorageClass, worktreeName))).To(Succeed())

		By("creating a Workspace without mounts")
		Expect(utils.KubectlApply(utils.WorkspaceManifest(workspaceNamespace, workspaceName, runnerImage,
			workspaceStorageClass, ""))).To(Succeed())
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			utils.DumpNamespaceDiagnostics(namespace, workspaceNamespace)
		}
	})

	AfterAll(func() {
		if skipCleanup() {
			return
		}
		_, _ = utils.Kubectl("delete", "workspace", workspaceName, "-n", workspaceNamespace, "--ignore-not-found", "--timeout=3m")
		_, _ = utils.Kubectl("delete", "worktree", worktreeName, "-n", workspaceNamespace, "--ignore-not-found", "--timeout=3m")
		_, _ = utils.Kubectl("delete", "repository", repoName, "-n", workspaceNamespace, "--ignore-not-found", "--timeout=3m")
		_, _ = utils.Kubectl("delete", "pod,service", remoteName, "-n", workspaceNamespace, "--ignore-not-found", "--timeout=2m")
	})

	It("mounts a Worktree into the running Workspace Pod", func() {
		By("waiting for the Worktree to become Ready")
		Eventually(func(g Gomega) {
			g.Expect(utils.Field(g, workspaceNamespace, "worktree", worktreeName,
				"{.status.conditions[?(@.type=='Ready')].status}")).To(Equal("True"))
		}, dependencyTimeout, pollInterval).Should(Succeed())

		waitWorkspaceReady(workspaceName)
		podUID = runtimePodUID(workspaceName)

		By("adding the Worktree mount to the running Workspace")
		_, err := utils.Kubectl("patch", "workspace", workspaceName, "-n", workspaceNamespace, "--type=merge",
			"-p", fmt.Sprintf(`{"spec":{"mounts":[{"name":%q,"path":%q,"worktreeRef":{"name":%q}}]}}`,
				mountName, mountPath, worktreeName))
		Expect(err).NotTo(HaveOccurred())

		By("waiting for MountsReady and an Attached mount condition")
		Eventually(func(g Gomega) {
			g.Expect(workspaceField(g, workspaceNamespace, workspaceName,
				"{.status.conditions[?(@.type=='MountsReady')].status}")).To(Equal("True"))
			reasons := hotMountReasons(runtimePod(g, workspaceNamespace, workspaceName))
			g.Expect(reasons).To(ConsistOf(hotmount.ReasonAttached))
		}, hotMountTimeout, pollInterval).Should(Succeed())

		By("reading and writing the Worktree at the mount path")
		Eventually(func(g Gomega) {
			output := workspaceShell(g, workspaceName, fmt.Sprintf(
				"cat %[1]s/README.md && echo written > %[1]s/e2e-write && cat %[1]s/e2e-write",
				hotmount.WorkspaceMountPath+"/"+mountPath))
			g.Expect(output).To(ContainSubstring(readmeText))
			g.Expect(output).To(ContainSubstring("written"))
		}, time.Minute, pollInterval).Should(Succeed())

		By("checking a carrier Pod holds the Worktree PVC")
		Expect(carrierPods(Default)).NotTo(BeEmpty())

		Expect(runtimePodUID(workspaceName)).To(Equal(podUID), "a hot mount must not replace the runtime Pod")
	})

	It("removes the Worktree mount from the idle Workspace Pod", func() {
		Expect(podUID).NotTo(BeEmpty(), "the mount spec must run first")

		By("removing the mount from the Workspace")
		_, err := utils.Kubectl("patch", "workspace", workspaceName, "-n", workspaceNamespace, "--type=merge",
			"-p", `{"spec":{"mounts":null}}`)
		Expect(err).NotTo(HaveOccurred())

		By("waiting until the mount and its conditions disappear")
		Eventually(func(g Gomega) {
			g.Expect(hotMountReasons(runtimePod(g, workspaceNamespace, workspaceName))).To(BeEmpty())
			output := workspaceShell(g, workspaceName, fmt.Sprintf(
				"if [ -e %s/README.md ]; then echo mounted; else echo detached; fi",
				hotmount.WorkspaceMountPath+"/"+mountPath))
			g.Expect(output).To(ContainSubstring("detached"))
		}, hotMountTimeout, pollInterval).Should(Succeed())

		By("waiting until the carrier Pods are gone")
		Eventually(func(g Gomega) {
			g.Expect(carrierPods(g)).To(BeEmpty())
		}, hotMountTimeout, pollInterval).Should(Succeed())

		Expect(workspaceText(workspaceNamespace, workspaceName,
			"{.status.conditions[?(@.type=='Ready')].status}")).To(Equal("True"))
		Expect(runtimePodUID(workspaceName)).To(Equal(podUID), "a hot unmount must not replace the runtime Pod")
	})
})

// gitRemoteManifest renders a git daemon Pod and Service that serve one
// repository, repo.git, with a README.md holding readme on branch main. The
// e2e runner image provides Git, and the Pod passes Pod Security restricted.
func gitRemoteManifest(ns, name, readme string) string {
	script := strings.Join([]string{
		"mkdir -p /tmp/src /tmp/srv",
		"cd /tmp/src",
		"git init -q -b main",
		"printf '%s\\n' \"$README\" > README.md",
		"git add README.md",
		"git -c user.name=e2e -c user.email=e2e@example.com commit -q -m initial",
		"git clone -q --bare /tmp/src /tmp/srv/repo.git",
		"exec git daemon --reuseaddr --export-all --base-path=/tmp/srv --port=9418 /tmp/srv",
	}, "\n")

	return fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %[1]s
  namespace: %[2]s
  labels:
    app.kubernetes.io/name: %[1]s
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: git
      image: %[3]s
      command: ["sh", "-ceu", %[4]q]
      env:
        - name: HOME
          value: /tmp
        - name: README
          value: %[5]q
      ports:
        - containerPort: 9418
          name: git
      readinessProbe:
        tcpSocket:
          port: git
        periodSeconds: 2
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
---
apiVersion: v1
kind: Service
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  selector:
    app.kubernetes.io/name: %[1]s
  ports:
    - name: git
      port: 9418
      targetPort: git
`, name, ns, runnerImage, script, readme)
}

// workspaceShell runs a shell script in the runtime container of the
// Workspace name through Pod exec.
func workspaceShell(g Gomega, name, script string) string {
	pod := workspaceField(g, workspaceNamespace, name, "{.status.podName}")
	output, err := utils.Kubectl("exec", pod, "-n", workspaceNamespace, "-c", podmanifest.RuntimeContainerName,
		"--", "sh", "-c", script)
	g.Expect(err).NotTo(HaveOccurred())
	return output
}

// hotMountReasons returns the reasons of the hot-mount conditions rc-node
// wrote on pod.
func hotMountReasons(pod *corev1.Pod) []string {
	reasons := make([]string, 0)
	for _, condition := range pod.Status.Conditions {
		if hotmount.IsConditionType(string(condition.Type)) {
			reasons = append(reasons, condition.Reason)
		}
	}
	return reasons
}

// carrierPods lists the hot-mount carrier Pods in the Workspace namespace.
func carrierPods(g Gomega) []string {
	output, err := utils.Kubectl("get", "pods", "-n", workspaceNamespace,
		"-l", hotmount.CarrierLabel+"="+hotmount.CarrierLabelValue,
		"-o", "jsonpath={.items[*].metadata.name}")
	g.Expect(err).NotTo(HaveOccurred())
	return strings.Fields(output)
}
