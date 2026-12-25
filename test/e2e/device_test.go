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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/test/utils"
)

// deviceNamespace holds the Devices of this suite.
const deviceNamespace = "rc-e2e-devices"

var _ = Describe("Device", Ordered, func() {
	const (
		definition = "e2e-x86sim"
		name       = "probe"
	)

	BeforeAll(func() {
		Expect(utils.CreateNamespace(deviceNamespace)).To(Succeed())

		// NOTICE: Kind has no x86sim image, so the Device runs the e2e runner
		// image. The device Module serves DeviceLifecycleService either way;
		// only its guest boot fails, which it reports through the lifecycle
		// status instead of ending the container run.
		By("creating an x86sim Device on the e2e runner image")
		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: devices.rc.ayaka.io/v1alpha1
kind: DeviceDefinition
metadata:
  name: %[2]s
spec:
  platform: AppleiOS
  driver:
    x86Sim:
      fidelity: Fast
      displayPort: 7380
      nonRoot: true
  displayName: "Example"
  model: example
  os:
    name: iOS
    version: "27.2"
  image: %[3]s
  formFactor:
    category: Phone
  defaults:
    storageSize: 512Mi
    storageClassName: %[4]s
---
apiVersion: devices.rc.ayaka.io/v1alpha1
kind: Device
metadata:
  name: %[5]s
  namespace: %[1]s
spec:
  definitionRef:
    name: %[2]s
  desiredState: Running
`, deviceNamespace, definition, runnerImage, workspaceStorageClass, name))).To(Succeed())
	})

	AfterAll(func() {
		if CurrentSpecReport().Failed() {
			utils.DumpNamespaceDiagnostics(namespace, deviceNamespace)
		}

		if skipCleanup() {
			return
		}

		_, _ = utils.Kubectl("delete", "device", name, "-n", deviceNamespace, "--ignore-not-found", "--timeout=2m")
		_, _ = utils.Kubectl("delete", "devicedefinition", definition, "--ignore-not-found")
		_, _ = utils.Kubectl("delete", "ns", deviceNamespace, "--ignore-not-found", "--timeout=2m")
	})

	It("runs the Device container through rc-kube run", func() {
		Eventually(func(g Gomega) {
			pod := deviceField(g, name, "{.status.runtimePodName}")
			g.Expect(pod).NotTo(BeEmpty())
			g.Expect(utils.Field(g, deviceNamespace, "pod", pod,
				"{.spec.containers[?(@.name=='device')].command[1]}")).To(Equal(podmanifest.RunSubcommand))
			g.Expect(utils.Field(g, deviceNamespace, "pod", pod,
				"{.status.conditions[?(@.type=='Ready')].status}")).To(Equal("True"))
		}, readyTimeout, pollInterval).Should(Succeed())
	})

	It("lists the device Module as Running", func() {
		Eventually(func(g Gomega) {
			report := deviceModules(g, name)
			g.Expect(report.Cause).To(BeEmpty())
			g.Expect(report.Fingerprint).To(Equal(deviceField(g, name, "{.status.runtime.fingerprint}")))
			g.Expect(report.Modules).To(ContainElement(SatisfyAll(
				HaveField("Name", "device"),
				HaveField("Container", podmanifest.DeviceContainerName),
				HaveField("Required", true),
				HaveField("State", podmanifest.ModuleRunning),
			)))
		}, readyTimeout, pollInterval).Should(Succeed())
	})
})

func deviceField(g Gomega, name, jsonPath string) string {
	return utils.Field(g, deviceNamespace, "device", name, jsonPath)
}

// deviceModules lists the Module table of the Device container through Pod
// exec and the container's own rc-kube run socket.
func deviceModules(g Gomega, name string) podmanifest.ModuleReport {
	pod := deviceField(g, name, "{.status.runtimePodName}")
	output, err := utils.Kubectl("exec", pod, "-n", deviceNamespace, "-c", podmanifest.DeviceContainerName, "--",
		deviceobj.RcKubeMountPath+"/rc-kube", "modules", "-o", "json")
	g.Expect(err).NotTo(HaveOccurred())
	var report podmanifest.ModuleReport
	g.Expect(json.Unmarshal([]byte(output), &report)).To(Succeed(), "unexpected Module table %q", output)
	return report
}
