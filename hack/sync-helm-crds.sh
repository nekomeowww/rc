#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src_dir="${repo_root}/config/crd/bases"
dst_dir="${repo_root}/charts/rc/files/crds"

mkdir -p "${dst_dir}"
rm -f "${dst_dir}"/*.yaml
cp "${src_dir}"/*.yaml "${dst_dir}/"

echo "Synced $(find "${dst_dir}" -maxdepth 1 -name '*.yaml' | wc -l | tr -d ' ') CRDs from config/crd/bases/ to charts/rc/files/crds/."
