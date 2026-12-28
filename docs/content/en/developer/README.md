<script setup>
import DevLoop from '../../../.vitepress/components/developer/DevLoop.vue'

const loop = [
  { icon: 'i-lucide-git-fork', title: 'Clone and build', command: 'make build', desc: 'Builds manager, rcctl, and rc-kube into bin/.' },
  { icon: 'i-lucide-container', title: 'Run on Kind', command: 'make setup-kind', desc: 'Creates a local Kind cluster with CSI volume cloning.' },
  { icon: 'i-lucide-flask-conical', title: 'Test', command: 'make test', desc: 'Runs unit tests; follow with make test-integration for envtest.' },
  { icon: 'i-lucide-scan-search', title: 'Lint', command: 'make lint', desc: 'Runs golangci-lint, test layout checks, and import boundaries.' },
  { icon: 'i-lucide-wand-sparkles', title: 'Generate', command: 'make manifests generate', desc: 'Regenerates CRDs, RBAC, metadata, cfval, and reference docs.' },
  { icon: 'i-lucide-git-pull-request', title: 'Open a PR', command: 'make test-e2e', desc: 'Required for controller, RBAC, or deployment changes.' },
]
</script>

# Developer Guide

Contributor reference for modifying rc itself: <RcManager />, <RcKube />, <Rcctl />, <KubernetesCRD>CRDs</KubernetesCRD>, the <TechHelm /> chart, and this documentation site. To install and operate rc, see the [Guide](../guide/get-started/README.md).

[`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) and [`AGENTS.md`](../../../../AGENTS.md) are the authoritative sources for repository rules; if anything here diverges, those two files win.

## The development loop {#the-development-loop}

<DevLoop :steps="loop" label="Development loop" />

- **Step-by-step workflow:** [Contributing](contributing.md) walks through each stage from clone to pull request.
- **Makefile targets:** Run `make help` to list every target and its description.
- **Tooling versions:** Targets automatically download pinned copies of Kustomize, `controller-gen`, `setup-envtest`, and `golangci-lint` into `bin/` on first use.

## What you need {#what-you-need}

- **<TechGo />:** 1.26 or newer (matching `go.mod`)
- **<TechDocker />:** Engine with BuildKit enabled
- **<KubernetesKubectl />**
- **[Kind](https://kind.sigs.k8s.io/)**

## Pages in this tab {#pages-in-this-tab}

<Cards min="15rem">

<Card icon="i-lucide-hand-heart" title="Contributing" link="contributing.md">

Branch-to-PR workflow, code style, scope rules, and generated files not to edit by hand.

</Card>

<Card icon="i-lucide-folder-tree" title="Project Structure" link="project-structure.md">

Expandable repository map, package naming tiers, and process-zone import boundaries.

</Card>

<Card icon="i-lucide-flask-conical" title="Unit & Integration Tests" link="testing/README.md">

`make test`, envtest via `make test-integration`, test file pairing, and regression tests.

</Card>

<Card icon="i-lucide-container" title="End-to-End Tests" link="testing/e2e.md">

The runtime and kwok Kind suites, Make targets, environment variables, and CI jobs.

</Card>

<Card icon="i-lucide-gauge" title="Benchmarks" link="testing/benchmarks.md">

Go micro-benchmarks, the Workspace lifecycle benchmark, and performance reporting rules.

</Card>

<Card icon="i-lucide-sparkles" title="alint" link="tools/alint.md">

Model-based lint rules covering design, safety, controllers, tests, and docs.

</Card>

<Card icon="i-lucide-layers" title="cfval" link="tools/cfval.md">

Typed configuration layering with per-field origin tracking and zero runtime reflection.

</Card>

<Card icon="i-lucide-tags" title="metadatagen" link="tools/metadatagen.md">

Single YAML registry for all rc labels and annotations, generating Go constants and reference docs.

</Card>

<Card icon="i-lucide-table-properties" title="reconcilex" link="tools/reconcilex.md">

The phase-table reconciler powering every rc controller.

</Card>

</Cards>
