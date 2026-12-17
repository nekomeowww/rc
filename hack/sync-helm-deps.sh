#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart_dir="${repo_root}/charts/rc"

# Use an isolated Helm repository config/cache so CI runners have every
# required HTTP(S) chart repository registered without mutating a developer's
# global Helm configuration.
tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

export HELM_REPOSITORY_CONFIG="${tmp_dir}/repositories.yaml"
export HELM_REPOSITORY_CACHE="${tmp_dir}/cache"
mkdir -p "${HELM_REPOSITORY_CACHE}"

# Register each unique HTTP(S) dependency repository declared by the chart.
# OCI repositories (oci://) do not need 'helm repo add'.
deps="$(helm dependency list "${chart_dir}")"
while IFS=$'\t' read -r name repo; do
  [[ -n "${repo}" ]] || continue
  helm repo add "${name}" "${repo}" --force-update >/dev/null
done < <(
  printf '%s\n' "${deps}" | awk '
    NR > 1 && $3 ~ /^https?:\/\// && !seen[$3]++ {
      printf "%s\t%s\n", $1, $3
    }
  '
)

helm dependency build "${chart_dir}"
