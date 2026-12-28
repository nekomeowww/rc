<script setup>
import DevLoop from '../../../.vitepress/components/developer/DevLoop.vue'

const loop = [
  { icon: 'i-lucide-git-fork', title: 'Clone and build', command: 'make build', desc: 'Builds manager, rcctl, and rc-kube into bin/.' },
  { icon: 'i-lucide-container', title: 'Run on Kind', command: 'make setup-kind', desc: 'A local cluster with CSI volume cloning.' },
  { icon: 'i-lucide-flask-conical', title: 'Test', command: 'make test', desc: 'Then make test-integration for envtest.' },
  { icon: 'i-lucide-scan-search', title: 'Lint', command: 'make lint', desc: 'golangci-lint, test layout, import boundaries.' },
  { icon: 'i-lucide-wand-sparkles', title: 'Generate', command: 'make manifests generate', desc: 'After API types, markers, labels, or config fields change.' },
  { icon: 'i-lucide-git-pull-request', title: 'Open a PR', command: 'make test-e2e', desc: 'E2E for controller, RBAC, or deployment changes.' },
]
</script>

# Developer Guide

This tab is for people who change rc itself: the manager, `rc-kube`, `rcctl`,
the CRDs, the Helm chart, and these docs. If you only want to run rc, start
with the [Guide](../guide/get-started/README.md) instead.

The pages here summarize the rules in
[`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) and
[`AGENTS.md`](../../../../AGENTS.md). Those two files are the source of truth.
When a page here and those files disagree, the files win.

## The development loop

<DevLoop :steps="loop" label="Development loop" />

[Contributing](contributing.md) walks through each step.

Run `make help` to list every target with its description. The Makefile
downloads project-scoped versions of Kustomize, controller-gen, setup-envtest,
and golangci-lint into `bin/` when a target needs them.

## What you need

- Go 1.26 or newer, matching `go.mod`
- Docker with BuildKit support
- `kubectl`
- [Kind](https://kind.sigs.k8s.io/)

## Pages in this tab

<Cards min="15rem">

<Card icon="i-lucide-hand-heart" title="Contributing" link="contributing.md">

The workflow from branch to pull request, code style, scope rules, and the files you must not edit.

</Card>

<Card icon="i-lucide-folder-tree" title="Project Structure" link="project-structure.md">

An expandable map of the repository, package naming, and the process zones that limit imports.

</Card>

<Card icon="i-lucide-flask-conical" title="Unit & Integration Tests" link="testing/README.md">

`make test`, envtest with `make test-integration`, test file layout, and regression tests.

</Card>

<Card icon="i-lucide-container" title="End-to-End Tests" link="testing/e2e.md">

The two Kind suites, their make targets and variables, and the CI workflow that runs them.

</Card>

<Card icon="i-lucide-gauge" title="Benchmarks" link="testing/benchmarks.md">

Go micro-benchmarks, the Workspace lifecycle benchmark, and the rules for performance claims.

</Card>

<Card icon="i-lucide-sparkles" title="alint" link="tools/alint.md">

Model-based lint rules for design, safety, controllers, tests, and docs.

</Card>

<Card icon="i-lucide-layers" title="cfval" link="tools/cfval.md">

Typed configuration layers that remember where each value came from.

</Card>

<Card icon="i-lucide-tags" title="metadatagen" link="tools/metadatagen.md">

One YAML registry for every label and annotation, generated into Go and docs.

</Card>

<Card icon="i-lucide-table-properties" title="reconcilex" link="tools/reconcilex.md">

The phase-table reconciler that every rc controller runs on.

</Card>

</Cards>
