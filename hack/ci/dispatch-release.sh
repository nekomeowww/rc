#!/usr/bin/env bash
set -euo pipefail

if [[ ! "$RELEASE_TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "Unexpected release tag $RELEASE_TAG" >&2
  exit 1
fi
# Draft releases can exist before their Git tag does.
target_sha="${RELEASE_SHA:-$GITHUB_SHA}"
if ! git rev-parse -q --verify "refs/tags/$RELEASE_TAG" >/dev/null; then
  git tag "$RELEASE_TAG" "$target_sha"
  git push origin "refs/tags/$RELEASE_TAG"
elif [[ "$(git rev-parse "refs/tags/$RELEASE_TAG^{commit}")" != "$target_sha" ]]; then
  echo "Tag $RELEASE_TAG points to a different commit" >&2
  exit 1
fi
# GITHUB_TOKEN pushes do not trigger the tag workflow.
gh workflow run release.yaml --ref "$RELEASE_TAG" -f version="${RELEASE_TAG#v}"
