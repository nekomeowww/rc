#!/usr/bin/env bash
# Renders charts/rc with helm template and checks the rc-node objects for the
# values cases below. Run ./hack/sync-helm-deps.sh first so the optional
# subcharts are present.
set -euo pipefail

chart="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/charts/rc"
failures=0

render() {
	helm template rc "${chart}" --namespace rc-system "$@"
}

# expect NAME PATTERN COUNT [helm args...] fails unless PATTERN, an extended
# regular expression, matches exactly COUNT lines of the rendered chart.
expect() {
	local name="$1" pattern="$2" want="$3"
	shift 3

	local output got
	if ! output="$(render "$@" 2>&1)"; then
		echo "FAIL: ${name}: helm template failed:" >&2
		echo "${output}" | tail -n 5 >&2
		failures=$((failures + 1))
		return
	fi

	got="$(grep -cE -- "${pattern}" <<<"${output}" || true)"
	if [[ "${got}" != "${want}" ]]; then
		echo "FAIL: ${name}: /${pattern}/ matched ${got} lines, want ${want}" >&2
		failures=$((failures + 1))
		return
	fi

	echo "ok: ${name}"
}

# expect_failure NAME MESSAGE [helm args...] fails unless helm template fails
# with an error that contains MESSAGE.
expect_failure() {
	local name="$1" message="$2"
	shift 2

	local output
	if output="$(render "$@" 2>&1)"; then
		echo "FAIL: ${name}: helm template succeeded, want an error" >&2
		failures=$((failures + 1))
		return
	fi

	if [[ "${output}" != *"${message}"* ]]; then
		echo "FAIL: ${name}: error does not contain \"${message}\":" >&2
		echo "${output}" | tail -n 5 >&2
		failures=$((failures + 1))
		return
	fi

	echo "ok: ${name}"
}

# helm template prints one Source comment above every rendered object.
rc_node_objects='^# Source: rc/templates/rc-node-'

# The ServiceAccount, ClusterRole, ClusterRoleBinding, DaemonSet, and CSIDriver.
expect "renders the rc-node objects by default" \
	"${rc_node_objects}" 5
expect "keeps rc-node off virtual-kubelet nodes by default" \
	'^                - virtual-kubelet$' 1
expect "disables rc-node" \
	"${rc_node_objects}" 0 --set rcNode.enabled=false

# NOTICE: `helm upgrade --reuse-values` from a release that predates rcNode
# renders with no rcNode values at all. rcNode=null reproduces that offline.
expect_failure "explains how to upgrade when the values have no rcNode" \
	"--reset-then-reuse-values" --set rcNode=null

expect "removes the default affinity with null" \
	'virtual-kubelet' 0 --set rcNode.affinity=null
expect "uses an explicit rc-node image" \
	'image: "registry.example.com/rc/rc-kube:test"' 1 --set rcNode.image.reference=registry.example.com/rc/rc-kube:test

# The manager adds the hot-mount bus to Workspace Pods only with
# runtime.hotMounts, which follows rcNode.enabled unless the values set it.
expect "turns hot mounts on with rc-node by default" \
	'^      hotMounts: true$' 1
expect "turns hot mounts off without rc-node" \
	'^      hotMounts: false$' 1 --set rcNode.enabled=false
expect "keeps an explicit hotMounts without rc-node" \
	'^      hotMounts: true$' 1 --set rcNode.enabled=false --set managerConfig.config.runtime.hotMounts=true
expect "keeps an explicit hotMounts with rc-node" \
	'^      hotMounts: false$' 1 --set managerConfig.config.runtime.hotMounts=false
expect "passes hot mounts as a flag without the ConfigMap" \
	'^            - --enable-hot-mounts$' 1 --set managerConfig.enabled=false
expect "passes no hot-mount flag with the ConfigMap" \
	'--enable-hot-mounts' 0
expect "passes no hot-mount flag without rc-node" \
	'--enable-hot-mounts' 0 --set managerConfig.enabled=false --set rcNode.enabled=false

expect "rolls rc-node out one node at a time by default" \
	'^      maxUnavailable: 1$' 1
expect "uses the configured rc-node maxUnavailable" \
	'^      maxUnavailable: 25%$' 1 --set-string rcNode.updateStrategy.rollingUpdate.maxUnavailable=25%

if ((failures > 0)); then
	echo "${failures} Helm chart check(s) failed" >&2
	exit 1
fi
