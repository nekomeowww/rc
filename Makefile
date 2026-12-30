# Controller image used by deployment targets.
IMG ?= ghcr.io/nekomeowww/rc/controller:latest
# Shared image used by Repository and Worktree Jobs and Workspace runtimes.
RUNNER_IMG ?= ghcr.io/nekomeowww/rc/runner:latest
# rc-kube image that the controller injects into Linux runtime Pods. Build it
# together with the controller: the controller runs this rc-kube.
RC_KUBE_IMG ?= ghcr.io/nekomeowww/rc/rc-kube:latest
# env-tools image that Linux WorkspaceEnvironment build Pods mount: pixi, proto,
# and a CA bundle under /opt/rc/env-tools.
ENV_TOOLS_IMG ?= ghcr.io/nekomeowww/rc/env-tools:latest
# Rootless x86sim Apple simulator runtime image for Device Pods (linux/amd64 only).
DEVICE_X86SIM_IMG ?= ghcr.io/nekomeowww/rc/device-x86sim:latest
# VERSION is the release version stamped into the manager and rc-kube, without
# the "v" prefix. Empty builds a development version.
VERSION ?=
# Minimal Workspace runtime image built from this checkout for the e2e suite.
E2E_RUNNER_IMG ?= example.com/rc-runner:v0.0.1
# INSTALLER_OUTPUT defines where build-installer writes the consolidated manifest.
INSTALLER_OUTPUT ?= dist/install.yaml
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
YEAR ?= $(shell date +%Y)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: sync-helm-crds
sync-helm-crds: ## Sync generated CRDs from config/crd/bases/ into charts/rc/files/crds/.
	./hack/sync-helm-crds.sh

.PHONY: sync-helm-deps
sync-helm-deps: ## Download optional community Helm subchart dependencies into charts/rc/charts/.
	./hack/sync-helm-deps.sh

.PHONY: check-helm-chart
check-helm-chart: sync-helm-deps ## Lint charts/rc and check what it renders for the rc-node values cases.
	helm lint --strict charts/rc
	./hack/check-helm-chart.sh

.PHONY: generate
generate: controller-gen ## Generate metadata registry, typed configuration resolvers, Kubernetes DeepCopy methods, and the docs reference pages.
	go generate ./apis/kubernetes/metadata ./internal/managerconfig ./cmd/rc-manager
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt",year=$(YEAR) paths="./..."
	"$(MAKE)" docs-reference

# NOTICE: the CLI pages are written by the binaries themselves, built with the
# refdocs tag (cmd/*/refdocs.go), because their command trees live in package
# main.
REFERENCE_DIR ?= docs/content/en/reference

.PHONY: docs-reference
docs-reference: ## Generate the CRD, CLI, and Helm values reference pages of the docs site.
	go run hack/refdocs/main.go $(REFERENCE_DIR)
	go run -tags refdocs ./cmd/rcctl $(REFERENCE_DIR)/cli/rcctl.md
	go run -tags refdocs ./cmd/rc-manager $(REFERENCE_DIR)/cli/rc-manager.md
	go run -tags refdocs ./cmd/rc-kube $(REFERENCE_DIR)/cli/rc-kube.md

.PHONY: proto
proto: buf protoc-gen-go protoc-gen-go-grpc ## Generate the Go SDK in apis/sdk/go from the protos in apis/proto.
	./hack/proto-gen

.PHONY: proto-sync
proto-sync: ## Copy needy's protos into apis/proto; set NEEDY_PROTO_VERSION=vX.Y.Z to change the pinned release.
	./hack/proto-sync $(NEEDY_PROTO_VERSION)

# GO_MODULES lists the Go modules of this repository. enva is its own
# module so the environment builder can later leave this repository; the
# root go.work ties them together and ./... in one module never reaches the
# other.
GO_MODULES := . enva

.PHONY: fmt
fmt: ## Run go fmt against code.
	@for mod in $(GO_MODULES); do (cd "$$mod" && go fmt ./...) || exit 1; done

.PHONY: vet
vet: ## Run go vet against code.
	@for mod in $(GO_MODULES); do (cd "$$mod" && go vet ./...) || exit 1; done

.PHONY: test
test: ## Run ordinary tests without Kubernetes binaries or a cluster.
	go test ./... -coverprofile cover.out
	cd enva && go test ./... -coverprofile cover.out

.PHONY: test-integration-run
test-integration-run: setup-envtest ## Run controller and reconcilex integration tests with envtest without re-running codegen/vet.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test -tags=integration ./internal/controllers/... ./pkg/k8s/reconcilex/... -coverprofile cover-integration.out

.PHONY: test-integration
test-integration: manifests generate fmt vet test-integration-run ## Run controller integration tests with envtest.

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# kubectl kuberc is disabled by default for test isolation; enable with:
# - KUBECTL_KUBERC=true
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= rc-test-e2e
CSI_HOSTPATH_VERSION ?= v1.18.0
CSI_HOSTPATH_STORAGE_CLASS ?= csi-hostpath-sc
# kwok fakes Nodes and Pod status for the controller-level e2e suite.
KWOK_VERSION ?= v0.8.0
KWOK_KIND_CLUSTER ?= rc-test-e2e-kwok
# KIND_CONFIG optionally passes a kind cluster configuration file to "kind create cluster".
KIND_CONFIG ?=

.PHONY: setup-kind
setup-kind: setup-kind-cluster ## Set up a single-node Kind cluster with CSI volume cloning.
	@$(MAKE) setup-csi-hostpath KIND_CLUSTER="$(KIND_CLUSTER)"

.PHONY: setup-kind-cluster
setup-kind-cluster: ## Create a single-node Kind cluster without add-ons if it does not exist.
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@if $(KIND) get clusters | grep -Fxq "$(KIND_CLUSTER)"; then \
		echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation."; \
	else \
		echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
		$(KIND) create cluster --name "$(KIND_CLUSTER)" $(if $(KIND_CONFIG),--config "$(KIND_CONFIG)"); \
	fi

.PHONY: setup-csi-hostpath
setup-csi-hostpath: ## Install the non-production CSI hostpath driver in a Kind cluster.
	@command -v git >/dev/null 2>&1 || { \
		echo "Git is not installed."; \
		exit 1; \
	}
	@command -v $(KUBECTL) >/dev/null 2>&1 || { \
		echo "kubectl is not installed."; \
		exit 1; \
	}
	@$(KIND) get clusters | grep -Fxq "$(KIND_CLUSTER)" || { \
		echo "Kind cluster '$(KIND_CLUSTER)' does not exist."; \
		exit 1; \
	}
	@driver_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$driver_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(KIND_CLUSTER)" > "$$driver_tmp/kubeconfig"; \
	ready="$$(KUBECONFIG="$$driver_tmp/kubeconfig" $(KUBECTL) get statefulset csi-hostpathplugin -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"; \
	if KUBECONFIG="$$driver_tmp/kubeconfig" $(KUBECTL) get storageclass "$(CSI_HOSTPATH_STORAGE_CLASS)" >/dev/null 2>&1 \
		&& [ "$${ready:-0}" -ge 1 ]; then \
		echo "CSI hostpath driver '$(CSI_HOSTPATH_STORAGE_CLASS)' is already ready. Skipping installation."; \
		exit 0; \
	fi; \
	git -c advice.detachedHead=false clone --quiet --depth 1 --single-branch \
		--branch "$(CSI_HOSTPATH_VERSION)" \
		https://github.com/kubernetes-csi/csi-driver-host-path.git "$$driver_tmp/csi-driver-host-path"; \
	mv "$$driver_tmp/csi-driver-host-path/deploy/kubernetes-latest/hostpath/csi-hostpath-snapshotclass.yaml" \
		"$$driver_tmp/csi-hostpath-snapshotclass.yaml"; \
	mv "$$driver_tmp/csi-driver-host-path/deploy/kubernetes-latest/hostpath/csi-hostpath-testing.yaml" \
		"$$driver_tmp/csi-hostpath-testing.yaml"; \
	KUBECONFIG="$$driver_tmp/kubeconfig" \
		"$$driver_tmp/csi-driver-host-path/deploy/kubernetes-latest/deploy.sh"; \
	KUBECONFIG="$$driver_tmp/kubeconfig" $(KUBECTL) apply \
		-f "$$driver_tmp/csi-driver-host-path/examples/csi-storageclass.yaml"; \
	KUBECONFIG="$$driver_tmp/kubeconfig" $(KUBECTL) rollout status \
		statefulset/csi-hostpathplugin --timeout=5m; \
	KUBECONFIG="$$driver_tmp/kubeconfig" $(KUBECTL) get storageclass "$(CSI_HOSTPATH_STORAGE_CLASS)"

.PHONY: setup-kwok
setup-kwok: ## Install the kwok controller and its fast Node and Pod stages into a Kind cluster.
	@$(KIND) get clusters | grep -Fxq "$(KIND_CLUSTER)" || { \
		echo "Kind cluster '$(KIND_CLUSTER)' does not exist."; \
		exit 1; \
	}
	@kwok_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$kwok_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(KIND_CLUSTER)" > "$$kwok_tmp/kubeconfig"; \
	ready="$$(KUBECONFIG="$$kwok_tmp/kubeconfig" $(KUBECTL) get deployment kwok-controller -n kube-system -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"; \
	if [ "$${ready:-0}" -ge 1 ]; then \
		echo "kwok-controller is already ready in '$(KIND_CLUSTER)'. Skipping installation."; \
		exit 0; \
	fi; \
	KUBECONFIG="$$kwok_tmp/kubeconfig" $(KUBECTL) apply \
		-f "https://github.com/kubernetes-sigs/kwok/releases/download/$(KWOK_VERSION)/kwok.yaml"; \
	KUBECONFIG="$$kwok_tmp/kubeconfig" $(KUBECTL) apply \
		-f "https://github.com/kubernetes-sigs/kwok/releases/download/$(KWOK_VERSION)/stage-fast.yaml"; \
	KUBECONFIG="$$kwok_tmp/kubeconfig" $(KUBECTL) rollout status \
		deployment/kwok-controller -n kube-system --timeout=5m

.PHONY: setup-test-e2e
setup-test-e2e: setup-kind ## Set up a Kind cluster for e2e tests if it does not exist.

E2E_PROCS ?= 4

.PHONY: test-e2e-run
test-e2e-run: setup-test-e2e ## Run the e2e tests without re-running codegen/vet.
	@e2e_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$e2e_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(KIND_CLUSTER)" > "$$e2e_tmp/kubeconfig"; \
	KUBECONFIG="$$e2e_tmp/kubeconfig" KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) \
		go run github.com/onsi/ginkgo/v2/ginkgo --procs=$(E2E_PROCS) --tags=e2e -v --timeout=45m ./test/e2e/
	@if [ "$${E2E_SKIP_CLEANUP:-}" != "1" ] && [ "$${E2E_SKIP_CLEANUP:-}" != "true" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "1" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "true" ]; then \
		$(MAKE) cleanup-test-e2e; \
	fi

.PHONY: test-e2e
test-e2e: manifests generate fmt vet test-e2e-run ## Run the e2e tests. Expected an isolated environment using Kind.

.PHONY: setup-test-e2e-kwok
setup-test-e2e-kwok: ## Set up a Kind cluster with kwok fake nodes if it does not exist.
	@$(MAKE) setup-kind-cluster KIND_CLUSTER="$(KWOK_KIND_CLUSTER)"
	@$(MAKE) setup-kwok KIND_CLUSTER="$(KWOK_KIND_CLUSTER)"

.PHONY: test-e2e-kwok-run
test-e2e-kwok-run: setup-test-e2e-kwok ## Run the controller e2e tests on kwok fake nodes without re-running codegen/vet.
	@e2e_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$e2e_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(KWOK_KIND_CLUSTER)" > "$$e2e_tmp/kubeconfig"; \
	KUBECONFIG="$$e2e_tmp/kubeconfig" KIND=$(KIND) KIND_CLUSTER=$(KWOK_KIND_CLUSTER) \
		go run github.com/onsi/ginkgo/v2/ginkgo --procs=$(E2E_PROCS) --tags=e2e_kwok -v --timeout=30m ./test/e2e/kwok/
	@if [ "$${E2E_SKIP_CLEANUP:-}" != "1" ] && [ "$${E2E_SKIP_CLEANUP:-}" != "true" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "1" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "true" ]; then \
		$(MAKE) cleanup-test-e2e-kwok; \
	fi

.PHONY: test-e2e-kwok
test-e2e-kwok: manifests generate fmt vet test-e2e-kwok-run ## Run the controller e2e tests on kwok fake nodes in an isolated Kind cluster.

.PHONY: cleanup-test-e2e-kwok
cleanup-test-e2e-kwok: ## Tear down the Kind cluster used for kwok e2e tests.
	@$(MAKE) cleanup-kind KIND_CLUSTER="$(KWOK_KIND_CLUSTER)"

# The lifecycle benchmark runs create, suspend, wake, and delete loops against a
# deployed manager and records latency, reconcile metrics, and audited API
# server requests. See docs/ai/references/workspaces/2026-12-24-lifecycle-benchmark-note.md.
BENCH_KIND_CONFIG ?= test/e2e/bench/kind-audit.yaml
BENCH_KWOK_KIND_CLUSTER ?= rc-bench-kwok
BENCH_KIND_CLUSTER ?= rc-bench-kind
BENCH_OUTPUT_DIR ?= $(CURDIR)/bin/bench
# BENCH_CYCLES, BENCH_CONCURRENCY, BENCH_STEADY_COUNT, and BENCH_STEADY_SECONDS
# are read by the benchmark specs from the environment when set.

.PHONY: setup-bench-e2e-kwok
setup-bench-e2e-kwok: ## Set up an audited Kind cluster with kwok fake nodes for the lifecycle benchmark.
	@start="$$(date +%s)"; \
	$(MAKE) setup-kind-cluster KIND_CLUSTER="$(BENCH_KWOK_KIND_CLUSTER)" KIND_CONFIG="$(BENCH_KIND_CONFIG)" && \
	$(MAKE) setup-kwok KIND_CLUSTER="$(BENCH_KWOK_KIND_CLUSTER)" && \
	echo "Benchmark cluster '$(BENCH_KWOK_KIND_CLUSTER)' ready in $$(( $$(date +%s) - start ))s"

.PHONY: bench-e2e-kwok
bench-e2e-kwok: setup-bench-e2e-kwok ## Run the Workspace lifecycle benchmark on kwok fake nodes.
	@e2e_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$e2e_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(BENCH_KWOK_KIND_CLUSTER)" > "$$e2e_tmp/kubeconfig"; \
	KUBECONFIG="$$e2e_tmp/kubeconfig" KIND="$$(command -v $(KIND))" KIND_CLUSTER=$(BENCH_KWOK_KIND_CLUSTER) \
		RC_BENCH=1 BENCH_OUTPUT_DIR="$(BENCH_OUTPUT_DIR)/kwok" BENCH_AUDIT_NODE="$(BENCH_KWOK_KIND_CLUSTER)-control-plane" \
		go run github.com/onsi/ginkgo/v2/ginkgo --procs=1 --tags=e2e_kwok --label-filter=bench -v --timeout=60m ./test/e2e/kwok/
	@if [ "$${E2E_SKIP_CLEANUP:-}" != "1" ] && [ "$${E2E_SKIP_CLEANUP:-}" != "true" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "1" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "true" ]; then \
		$(MAKE) cleanup-kind KIND_CLUSTER="$(BENCH_KWOK_KIND_CLUSTER)"; \
	fi

.PHONY: setup-bench-e2e-kind
setup-bench-e2e-kind: ## Set up an audited Kind cluster with CSI volume cloning for the lifecycle benchmark.
	@start="$$(date +%s)"; \
	$(MAKE) setup-kind KIND_CLUSTER="$(BENCH_KIND_CLUSTER)" KIND_CONFIG="$(BENCH_KIND_CONFIG)" && \
	echo "Benchmark cluster '$(BENCH_KIND_CLUSTER)' ready in $$(( $$(date +%s) - start ))s"

.PHONY: bench-e2e-kind
bench-e2e-kind: setup-bench-e2e-kind ## Run the Workspace lifecycle benchmark with real runtime Pods on Kind.
	@e2e_tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$e2e_tmp"' EXIT; \
	$(KIND) get kubeconfig --name "$(BENCH_KIND_CLUSTER)" > "$$e2e_tmp/kubeconfig"; \
	KUBECONFIG="$$e2e_tmp/kubeconfig" KIND="$$(command -v $(KIND))" KIND_CLUSTER=$(BENCH_KIND_CLUSTER) \
		RC_BENCH=1 CERT_MANAGER_INSTALL_SKIP=true BENCH_OUTPUT_DIR="$(BENCH_OUTPUT_DIR)/kind" BENCH_AUDIT_NODE="$(BENCH_KIND_CLUSTER)-control-plane" \
		go run github.com/onsi/ginkgo/v2/ginkgo --procs=1 --tags=e2e --label-filter=bench -v --timeout=90m ./test/e2e/
	@if [ "$${E2E_SKIP_CLEANUP:-}" != "1" ] && [ "$${E2E_SKIP_CLEANUP:-}" != "true" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "1" ] && [ "$${E2E_KEEP_CLUSTER:-}" != "true" ]; then \
		$(MAKE) cleanup-kind KIND_CLUSTER="$(BENCH_KIND_CLUSTER)"; \
	fi

.PHONY: cleanup-kind
cleanup-kind: ## Tear down a named Kind cluster.
	@$(KIND) delete cluster --name "$(KIND_CLUSTER)"

.PHONY: cleanup-test-e2e
cleanup-test-e2e: cleanup-kind ## Tear down the Kind cluster used for e2e tests.

.PHONY: lint
lint: golangci-lint check-test-layout lint-arch ## Run golangci-lint linter, the test layout check, and the import boundary check
	# Keep formatters out of the goanalysis runner: goimports currently fails
	# there with Go 1.26, while golangci-lint's dedicated fmt command is stable.
	@for mod in $(GO_MODULES); do \
		(cd "$$mod" && "$(GOLANGCI_LINT)" fmt --enable gofmt,goimports --diff && "$(GOLANGCI_LINT)" run --build-tags=integration) || exit 1; \
	done

.PHONY: check-test-layout
check-test-layout: ## Check that each x_test.go file pairs with an x.go source file
	@hack/check-test-layout.sh

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	@for mod in $(GO_MODULES); do \
		(cd "$$mod" && "$(GOLANGCI_LINT)" fmt --enable gofmt,goimports && "$(GOLANGCI_LINT)" run --build-tags=integration --fix) || exit 1; \
	done

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

# Architecture governance and metrics targets. lint-arch runs as part of make lint; arch-metrics is opt-in.
GODA ?= go run github.com/loov/goda@latest
GOCOGNIT ?= go run github.com/uudashr/gocognit/cmd/gocognit@latest
ARCH_COGNIT_TOP ?= 20

.PHONY: lint-arch
lint-arch: ## Enforce package and binary import boundaries.
	go test -count=1 ./test/arch

.PHONY: arch-metrics
arch-metrics: lint-arch ## Report package dependency graph stats (goda) and top cognitive complexity hotspots (gocognit).
	@echo "==> Package dependency metrics (goda)"
	$(GODA) list -f '{{.ID}}	{{.Down.PackageCount}}	{{.Down.Go.Lines}}' './cmd/rc-manager:all + ./cmd/rc-kube:all + ./cmd/rcctl:all' | awk 'NR==1 || /\/cmd\//'
	@echo "==> Shared internal packages across binaries (goda)"
	$(GODA) list 'intersect(./cmd/rc-manager:all, ./cmd/rc-kube:all, ./cmd/rcctl:all, github.com/nekomeowww/rc/internal/...)'
	@echo "==> Top $(ARCH_COGNIT_TOP) cognitive complexity hotspots (gocognit)"
	$(GOCOGNIT) -top $(ARCH_COGNIT_TOP) -ignore '_test\.go$$' ./cmd ./internal ./pkg

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager, rcctl, rc-kube, and rc-node binaries.
	go build -o bin/manager ./cmd/rc-manager
	go build -o bin/rcctl ./cmd/rcctl
	go build -o bin/rc-kube ./cmd/rc-kube
	go build -o bin/rc-node ./cmd/rc-node

.PHONY: build-windows
build-windows: ## Cross-compile the Windows amd64 runtime binaries for image staging.
	mkdir -p bin/windows-amd64
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/windows-amd64/rcctl.exe ./cmd/rcctl
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/windows-amd64/rc-kube.exe ./cmd/rc-kube

.PHONY: build-darwin
build-darwin: ## Build the macOS arm64 guest runtime binary.
	mkdir -p bin/darwin-arm64
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o bin/darwin-arm64/rc-kube ./cmd/rc-kube

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/rc-manager

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
.PHONY: docker-build-controller
docker-build-controller: ## Build only the controller manager Docker image.
	$(CONTAINER_TOOL) build --build-arg VERSION="$(VERSION)" -f docker/images/controller/Dockerfile -t ${IMG} .

.PHONY: docker-build
docker-build: docker-build-controller docker-build-rc-kube docker-build-env-tools ## Build docker images with the manager, the rc-kube it injects, and the env-tools its builds mount.

.PHONY: docker-push
docker-push: docker-push-rc-kube docker-push-env-tools ## Push docker images with the manager, the rc-kube it injects, and the env-tools its builds mount.
	$(CONTAINER_TOOL) push ${IMG}

.PHONY: docker-build-rc-kube
docker-build-rc-kube: ## Build the rc-kube image that the manager injects into Linux runtime Pods and the rc-node DaemonSet runs.
	$(CONTAINER_TOOL) build --build-arg VERSION="$(VERSION)" -f docker/images/rc-kube/Dockerfile -t ${RC_KUBE_IMG} .

.PHONY: docker-push-rc-kube
docker-push-rc-kube: ## Push the rc-kube image.
	$(CONTAINER_TOOL) push ${RC_KUBE_IMG}

.PHONY: docker-build-env-tools
docker-build-env-tools: ## Build the env-tools image that Linux WorkspaceEnvironment build Pods mount.
	$(CONTAINER_TOOL) build -f docker/images/env-tools/Dockerfile -t ${ENV_TOOLS_IMG} .

.PHONY: docker-push-env-tools
docker-push-env-tools: ## Push the env-tools image.
	$(CONTAINER_TOOL) push ${ENV_TOOLS_IMG}

.PHONY: docker-build-runner
docker-build-runner: ## Build the shared Repository, Worktree, and Workspace runner image.
	$(CONTAINER_TOOL) build -f docker/images/runner/Dockerfile -t ${RUNNER_IMG} .

.PHONY: docker-build-e2e-runner
docker-build-e2e-runner: ## Build the minimal Workspace runtime image used by the Kind e2e suite.
	$(CONTAINER_TOOL) build -f test/e2e/Dockerfile.runner -t ${E2E_RUNNER_IMG} test/e2e

.PHONY: docker-push-runner
docker-push-runner: ## Push the shared runner image.
	$(CONTAINER_TOOL) push ${RUNNER_IMG}

.PHONY: docker-build-device-x86sim
docker-build-device-x86sim: ## Build the linux/amd64 rootless x86sim Device runtime image.
	$(CONTAINER_TOOL) buildx build --platform=linux/amd64 -f docker/images/device-x86sim/Dockerfile --tag ${DEVICE_X86SIM_IMG} --load docker/images/device-x86sim

.PHONY: docker-push-device-x86sim
docker-push-device-x86sim: ## Push the x86sim Device runtime image.
	$(CONTAINER_TOOL) push ${DEVICE_X86SIM_IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
# proto publishes Linux binaries for amd64 and arm64, matching the runner release workflow.
RUNNER_PLATFORMS ?= linux/arm64,linux/amd64
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	- $(CONTAINER_TOOL) buildx create --name rc-builder
	$(CONTAINER_TOOL) buildx use rc-builder
	$(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${IMG} -f docker/images/controller/Dockerfile .
	- $(CONTAINER_TOOL) buildx rm rc-builder

.PHONY: docker-buildx-rc-kube
docker-buildx-rc-kube: ## Build and push the rc-kube image for cross-platform support
	- $(CONTAINER_TOOL) buildx create --name rc-builder
	$(CONTAINER_TOOL) buildx use rc-builder
	$(CONTAINER_TOOL) buildx build --push --platform=$(RUNNER_PLATFORMS) --build-arg VERSION="$(VERSION)" --tag ${RC_KUBE_IMG} -f docker/images/rc-kube/Dockerfile .
	- $(CONTAINER_TOOL) buildx rm rc-builder

.PHONY: docker-buildx-env-tools
docker-buildx-env-tools: ## Build and push the env-tools image for cross-platform support
	- $(CONTAINER_TOOL) buildx create --name rc-builder
	$(CONTAINER_TOOL) buildx use rc-builder
	$(CONTAINER_TOOL) buildx build --push --platform=$(RUNNER_PLATFORMS) --tag ${ENV_TOOLS_IMG} -f docker/images/env-tools/Dockerfile .
	- $(CONTAINER_TOOL) buildx rm rc-builder

.PHONY: docker-buildx-runner
docker-buildx-runner: ## Build and push the shared runner image for cross-platform support
	- $(CONTAINER_TOOL) buildx create --name rc-builder
	$(CONTAINER_TOOL) buildx use rc-builder
	$(CONTAINER_TOOL) buildx build --push --platform=$(RUNNER_PLATFORMS) --tag ${RUNNER_IMG} -f docker/images/runner/Dockerfile .
	- $(CONTAINER_TOOL) buildx rm rc-builder

.PHONY: docker-buildx-device-x86sim
docker-buildx-device-x86sim: ## Build and push the linux/amd64 rootless x86sim Device runtime image
	$(CONTAINER_TOOL) buildx build --push --platform=linux/amd64 --tag ${DEVICE_X86SIM_IMG} -f docker/images/device-x86sim/Dockerfile docker/images/device-x86sim

.PHONY: render-installer
render-installer: kustomize ## Render the consolidated installer YAML from committed manifests without re-running codegen.
	mkdir -p "$(dir $(INSTALLER_OUTPUT))"
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG} runner=${RUNNER_IMG} rc-kube=${RC_KUBE_IMG} env-tools=${ENV_TOOLS_IMG}
	cd config/rc-node && "$(KUSTOMIZE)" edit set image rc-kube=${RC_KUBE_IMG}
	"$(KUSTOMIZE)" build config/default > "$(INSTALLER_OUTPUT)"

.PHONY: build-installer
build-installer: manifests generate render-installer ## Generate a consolidated YAML with CRDs and deployment.

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG} runner=${RUNNER_IMG} rc-kube=${RC_KUBE_IMG} env-tools=${ENV_TOOLS_IMG}
	cd config/rc-node && "$(KUSTOMIZE)" edit set image rc-kube=${RC_KUBE_IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
BUF ?= $(LOCALBIN)/buf
PROTOC_GEN_GO ?= $(LOCALBIN)/protoc-gen-go
PROTOC_GEN_GO_GRPC ?= $(LOCALBIN)/protoc-gen-go-grpc

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
CONTROLLER_TOOLS_VERSION ?= v0.23.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.15.0
BUF_VERSION ?= v1.61.0
PROTOC_GEN_GO_VERSION ?= v1.36.12
PROTOC_GEN_GO_GRPC_VERSION ?= v1.6.2
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: buf
buf: $(BUF) ## Download buf locally if necessary.
$(BUF): $(LOCALBIN)
	$(call go-install-tool,$(BUF),github.com/bufbuild/buf/cmd/buf,$(BUF_VERSION))

.PHONY: protoc-gen-go
protoc-gen-go: $(PROTOC_GEN_GO) ## Download protoc-gen-go locally if necessary.
$(PROTOC_GEN_GO): $(LOCALBIN)
	$(call go-install-tool,$(PROTOC_GEN_GO),google.golang.org/protobuf/cmd/protoc-gen-go,$(PROTOC_GEN_GO_VERSION))

.PHONY: protoc-gen-go-grpc
protoc-gen-go-grpc: $(PROTOC_GEN_GO_GRPC) ## Download protoc-gen-go-grpc locally if necessary.
$(PROTOC_GEN_GO_GRPC): $(LOCALBIN)
	$(call go-install-tool,$(PROTOC_GEN_GO_GRPC),google.golang.org/grpc/cmd/protoc-gen-go-grpc,$(PROTOC_GEN_GO_GRPC_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef
