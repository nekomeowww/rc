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

const (
	sysboxRuntimeClassName = "sysbox-runc"
	gvisorRuntimeClassName = "gvisor"
)

var _ = Describe("RuntimeProfiles, Sysbox DinD, and DRA claims on kwok Nodes", Ordered, func() {
	const testNS = "rc-e2e-kwok-profiles"

	BeforeAll(func() {
		Expect(utils.CreateNamespace(testNS)).To(Succeed())
		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: %s
handler: sysbox-runc
---
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: %s
handler: runsc
`, sysboxRuntimeClassName, gvisorRuntimeClassName))).To(Succeed())
	})

	AfterAll(func() {
		_, _ = utils.Kubectl("delete", "workspaces", "--all", "-n", testNS, "--timeout=3m")
		_, _ = utils.Kubectl("delete", "ns", testNS, "--ignore-not-found", "--timeout=3m")
		_, _ = utils.Kubectl("delete", "runtimeclass", sysboxRuntimeClassName, gvisorRuntimeClassName, "--ignore-not-found")
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			utils.DumpNamespaceDiagnostics(managerNamespace, testNS)
		}
	})

	It("provisions an unprivileged Sysbox DinD Pod with hostUsers=false", func() {
		const name = "sysbox-dind"

		Expect(utils.KubectlApply(utils.WorkspaceManifest(testNS, name, fakeImage, storageClassName,
			placement+fmt.Sprintf(`  runtimeClassName: %s
  docker:
    enabled: true
`, sysboxRuntimeClassName)))).To(Succeed())

		waitReady(testNS, name, timeoutShort)

		pod, err := utils.GetJSONPath(testNS, "workspace", name, "{.status.podName}")
		Expect(err).NotTo(HaveOccurred())
		Expect(pod).NotTo(BeEmpty())

		Expect(utils.GetJSONPath(testNS, "pod", pod, "{.spec.runtimeClassName}")).To(Equal(sysboxRuntimeClassName))
		Expect(utils.GetJSONPath(testNS, "pod", pod, "{.spec.hostUsers}")).To(Equal("false"))
		Expect(utils.GetJSONPath(testNS, "pod", pod,
			"{.spec.initContainers[?(@.name=='docker')].name}")).To(Equal("docker"))
		Expect(utils.GetJSONPath(testNS, "pod", pod,
			"{.spec.initContainers[?(@.name=='docker')].securityContext.privileged}")).NotTo(Equal("true"))
	})

	It("applies cluster-scoped RuntimeDefinition overlays matched by CEL when", func() {
		const (
			rdefName = "kwok-sysbox-label-overlay"
			wsName   = "sysbox-rdef-overlay"
		)

		DeferCleanup(func() {
			_, _ = utils.Kubectl("delete", "runtimedefinition", rdefName, "--ignore-not-found")
		})

		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: %s
spec:
  priority: 50
  match:
    runtimeClasses:
      - "sysbox-*"
    namespaces:
      - %q
    when: "labels['rc.example.com/overlay'] == 'enabled'"
  pod:
    nodeSelector:
      kwok-overlay: applied
`, rdefName, testNS))).To(Succeed())

		// Only an accepted RuntimeDefinition is a candidate, so create the
		// Workspace after the RuntimeDefinition controller accepted it.
		_, err := utils.Kubectl("wait", "--for=condition=Accepted", "runtimedefinition/"+rdefName, "--timeout=1m")
		Expect(err).NotTo(HaveOccurred())

		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: %s
  namespace: %s
  labels:
    rc.example.com/overlay: enabled
spec:
  image: %s
  storage:
    size: 1Gi
    storageClassName: %s
  runtimeClassName: %s
%s`, wsName, testNS, fakeImage, storageClassName, sysboxRuntimeClassName, placement))).To(Succeed())

		Eventually(func(g Gomega) {
			pod := utils.Field(g, testNS, "workspace", wsName, "{.status.podName}")
			g.Expect(pod).NotTo(BeEmpty())
			g.Expect(utils.Field(g, testNS, "pod", pod, "{.spec.nodeSelector.kwok-overlay}")).To(Equal("applied"))
		}).WithTimeout(timeoutShort).WithPolling(pollInterval).Should(Succeed())
	})

	It("fails fast with IncompatibleRuntimeCapabilities for gvisor with DinD", func() {
		const name = "gvisor-bad-dind"

		Expect(utils.KubectlApply(utils.WorkspaceManifest(testNS, name, fakeImage, storageClassName,
			placement+fmt.Sprintf(`  runtimeClassName: %s
  docker:
    enabled: true
`, gvisorRuntimeClassName)))).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(readyStatus(g, testNS, name)).To(Equal("False"))
			g.Expect(utils.Field(g, testNS, "workspace", name,
				"{.status.conditions[?(@.type=='Ready')].reason}")).To(Equal("IncompatibleRuntimeCapabilities"))
		}).WithTimeout(timeoutShort).WithPolling(pollInterval).Should(Succeed())

		Expect(utils.GetJSONPath(testNS, "workspace", name, "{.status.podName}")).To(BeEmpty())
	})

	It("attaches generic spec.resourceClaims to both rc-kube and docker sidecar containers", func() {
		const (
			name         = "sysbox-dra-claim"
			templateName = "kwok-example-claim-template"
		)

		Expect(utils.KubectlApply(fmt.Sprintf(`apiVersion: resource.k8s.io/v1
kind: ResourceClaimTemplate
metadata:
  name: %s
  namespace: %s
spec:
  spec:
    devices:
      requests:
        - name: gpu
          exactly:
            deviceClassName: gpu.example.io
            allocationMode: ExactCount
            count: 1
`, templateName, testNS))).To(Succeed())

		Expect(utils.KubectlApply(utils.WorkspaceManifest(testNS, name, fakeImage, storageClassName,
			placement+fmt.Sprintf(`  runtimeClassName: %s
  docker:
    enabled: true
  resourceClaims:
    - name: shared-gpu
      resourceClaimTemplateName: %s
`, sysboxRuntimeClassName, templateName)))).To(Succeed())

		Eventually(func(g Gomega) {
			pod := utils.Field(g, testNS, "workspace", name, "{.status.podName}")
			g.Expect(pod).NotTo(BeEmpty())
			g.Expect(utils.Field(g, testNS, "pod", pod, "{.spec.resourceClaims[0].name}")).To(Equal("shared-gpu"))
			g.Expect(utils.Field(g, testNS, "pod", pod, "{.spec.resourceClaims[0].resourceClaimTemplateName}")).To(Equal(templateName))
			g.Expect(utils.Field(g, testNS, "pod", pod,
				"{.spec.containers[?(@.name=='rc-kube')].resources.claims[0].name}")).To(Equal("shared-gpu"))
			g.Expect(utils.Field(g, testNS, "pod", pod,
				"{.spec.initContainers[?(@.name=='docker')].resources.claims[0].name}")).To(Equal("shared-gpu"))
		}).WithTimeout(timeoutShort).WithPolling(pollInterval).Should(Succeed())
	})
})
