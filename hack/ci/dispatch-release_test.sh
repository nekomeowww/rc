#!/usr/bin/env bash
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/dispatch-release.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null
git init -q --bare "$tmp/remote"
git init -q "$tmp/work"
cd "$tmp/work"
git remote add origin "$tmp/remote"
git -c user.name=test -c user.email=test@example.org commit -qm draft --allow-empty
export RELEASE_SHA
RELEASE_SHA=$(git rev-parse HEAD)
git -c user.name=test -c user.email=test@example.org commit -qm next --allow-empty

# Capture dispatches locally, including their order relative to the tag push.
cat > "$tmp/gh" <<'STUB'
#!/usr/bin/env bash
set -eu
echo "$*" >> dispatches
test "$(git --git-dir=../remote rev-parse "refs/tags/$RELEASE_TAG")" = "$RELEASE_SHA"
STUB
chmod +x "$tmp/gh"
export PATH="$tmp:$PATH"

export RELEASE_TAG=v1.2.3
bash "$script"
test "$(cat dispatches)" = 'workflow run release.yaml --ref v1.2.3 -f version=1.2.3'

# Retry after a successful push with the tag already present.
bash "$script"
test "$(wc -l < dispatches)" -eq 2

git tag v1.2.4 HEAD
for tag in v1.2.4 v1.2.3-rc.1; do
  if RELEASE_TAG="$tag" bash "$script"; then
    echo "Unexpected dispatch for $tag" >&2
    exit 1
  fi
done
test "$(wc -l < dispatches)" -eq 2
