//go:build e2e_kwok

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

package kwok

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/nekomeowww/rc/test/utils"
)

var _ = Describe("Device configuration on kwok Nodes", func() {
	It("applies CEL placement, inherits storage class independently of requested size, and runs the device Module", func() {
		const (
			namespace  = "rc-e2e-device-config"
			definition = "example-device"
		)
		Expect(utils.CreateNamespace(namespace)).To(Succeed())
		DeferCleanup(func() {
			_, _ = utils.Kubectl("delete", "device", "probe", "-n", namespace, "--ignore-not-found", "--timeout=1m")
			_, _ = utils.Kubectl("delete", "devicedefinition", definition, "--ignore-not-found")
			_, _ = utils.Kubectl("delete", "runtimedefinition", definition, "--ignore-not-found")
			_, _ = utils.Kubectl("delete", "ns", namespace, "--ignore-not-found", "--timeout=1m")
		})

		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: %[2]s
spec:
  match:
    namespaces: ["%[1]s"]
    when: "labels['tier'] == 'test'"
  pod:
    nodeSelector:
      %[3]s: %[4]s
    tolerations:
    - key: %[5]s
      operator: Exists
`, namespace, definition, fakeNodeLabel, fakeNodeValue, fakeNodeTaint))).To(Succeed())

		// Only an accepted RuntimeDefinition is a candidate, so create the
		// Device after the RuntimeDefinition controller accepted it.
		_, err := utils.Kubectl("wait", "--for=condition=Accepted", "runtimedefinition/"+definition, "--timeout=1m")
		Expect(err).NotTo(HaveOccurred())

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
    category: FoldablePhone
  defaults:
    storageSize: 512Mi
    storageClassName: %[4]s
---
apiVersion: devices.rc.ayaka.io/v1alpha1
kind: Device
metadata:
  name: probe
  namespace: %[1]s
  labels:
    tier: test
spec:
  definitionRef:
    name: %[2]s
  desiredState: Running
  storage:
    size: 1Gi
`, namespace, definition, fakeImage, storageClassName))).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(utils.Field(g, namespace, "pod", "rc-device-probe", "{.spec.nodeName}")).To(Equal(fakeNodeName))
			// The x86sim Device container runs the device Module from the
			// Pod Manifest.
			g.Expect(utils.Field(g, namespace, "pod", "rc-device-probe", "{.spec.containers[?(@.name=='device')].command[1]}")).To(Equal("run"))
			g.Expect(utils.Field(g, namespace, "pod", "rc-device-probe", "{.spec.containers[?(@.name=='device')].args[0]}")).To(Equal("--container=device"))
			g.Expect(utils.Field(g, namespace, "pvc", "rc-device-probe-state", "{.spec.storageClassName}")).To(Equal(storageClassName))
			g.Expect(utils.Field(g, namespace, "pvc", "rc-device-probe-state", "{.spec.resources.requests.storage}")).To(Equal("1Gi"))
			g.Expect(utils.Field(g, namespace, "device", "probe", "{.status.conditions[?(@.type=='StorageReady')].status}")).To(Equal("True"))
		}).WithTimeout(timeoutLong).WithPolling(pollInterval).Should(Succeed())
	})
})
