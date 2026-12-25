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
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/test/utils"
)

// dockerReadyTimeout adds the docker:28-dind pull and the dockerd start to
// readyTimeout.
const dockerReadyTimeout = readyTimeout + 3*time.Minute

var _ = Describe("Workspace Docker", func() {
	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			utils.DumpNamespaceDiagnostics(namespace, workspaceNamespace)
		}
	})

	Context("on the default runtime", Ordered, func() {
		const name = "docker-default"

		BeforeAll(func() {
			By("creating a Workspace with Docker")
			Expect(utils.KubectlApply(utils.WorkspaceManifest(workspaceNamespace, name, runnerImage,
				workspaceStorageClass, `  docker:
    enabled: true
`))).To(Succeed())
		})

		AfterAll(func() {
			if skipCleanup() {
				return
			}
			_, _ = utils.Kubectl("delete", "workspace", name, "-n", workspaceNamespace, "--timeout=3m")
		})

		It("reports the docker Feature in UnsafePrivileged mode", func() {
			waitWorkspaceReadyIn(workspaceNamespace, name, dockerReadyTimeout)
			Expect(workspaceText(workspaceNamespace, name,
				"{.status.runtime.features[?(@.name=='docker')].mode}")).To(Equal("UnsafePrivileged"))
		})

		It("renders one Pod Manifest for the runtime container and the docker sidecar", func() {
			Eventually(func(g Gomega) {
				pod := runtimePod(g, workspaceNamespace, name)
				expectManifestMatchesStatus(g, pod, workspaceNamespace, name, podmanifest.RuntimeContainerName)
				expectManifestMatchesStatus(g, pod, workspaceNamespace, name, podspec.DockerContainerName)

				manifest, err := podspec.DecodeManifest(pod, podspec.DockerContainerName)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(manifest.Docker).NotTo(BeNil())
				g.Expect(manifest.Docker.Mode).To(Equal(runtimedef.DockerModeUnsafePrivileged))
			}, time.Minute, pollInterval).Should(Succeed())
		})

		It("lists the docker Module as Running in the docker sidecar", func() {
			Eventually(func(g Gomega) {
				report := dockerModules(g, workspaceNamespace, name)
				g.Expect(report.Cause).To(BeEmpty())
				g.Expect(report.Modules).To(ContainElement(SatisfyAll(
					HaveField("Name", "docker"),
					HaveField("Container", podspec.DockerContainerName),
					HaveField("State", podmanifest.ModuleRunning),
				)))
			}, time.Minute, pollInterval).Should(Succeed())
		})

		It("runs a container through the Docker socket", func() {
			Eventually(func(g Gomega) {
				pod := workspaceField(g, workspaceNamespace, name, "{.status.podName}")
				output, err := utils.Kubectl("exec", pod, "-n", workspaceNamespace, "-c", podspec.DockerContainerName, "--",
					"docker", "-H", "unix://"+podspec.DockerSocketPath, "run", "--rm", "hello-world")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("Hello from Docker!"))
			}, 3*time.Minute, 10*time.Second).Should(Succeed())
		})

		// The docker Module nests the sidecar cgroup before dockerd starts,
		// so dockerd can delegate the memory controller to its containers.
		It("applies a memory limit to a container", func() {
			Eventually(func(g Gomega) {
				pod := workspaceField(g, workspaceNamespace, name, "{.status.podName}")
				output, err := utils.Kubectl("exec", pod, "-n", workspaceNamespace, "-c", podspec.DockerContainerName, "--",
					"docker", "-H", "unix://"+podspec.DockerSocketPath, "run", "--rm", "--quiet", "--memory", "64m",
					"busybox", "cat", "/sys/fs/cgroup/memory.max")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(strings.TrimSpace(output)).To(Equal("67108864"))
			}, 3*time.Minute, 10*time.Second).Should(Succeed())
		})
	})
})

// dockerModules lists the Module table of the docker sidecar through Pod exec
// and the sidecar's own rc-kube run socket.
func dockerModules(g Gomega, ns, name string) podmanifest.ModuleReport {
	pod := workspaceField(g, ns, name, "{.status.podName}")
	output, err := utils.Kubectl("exec", pod, "-n", ns, "-c", podspec.DockerContainerName, "--",
		"/opt/rc/bin/rc-kube", "modules", "-o", "json")
	g.Expect(err).NotTo(HaveOccurred())
	var report podmanifest.ModuleReport
	g.Expect(json.Unmarshal([]byte(output), &report)).To(Succeed(), "unexpected Module table %q", output)
	return report
}
