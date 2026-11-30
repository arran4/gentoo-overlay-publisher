#!/usr/bin/env bash
set -euo pipefail

scripts="$(realpath "$(dirname "$0")")"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

if [[ $# -eq 0 ]]; then
  set -- bash "$scripts/publish-action.sh"
fi
cd "$work"
unset PUBLISHER_TAG PUBLISHER_DIST PUBLISHER_SOURCE PUBLISHER_REPOSITORY
GITHUB_EVENT_NAME=release GITHUB_EVENT_PATH="$scripts/../fixtures/header-release-published.json" \
  GITHUB_REPOSITORY=arran4/header GITHUB_REF=refs/tags/v0.0.6 \
  GITHUB_SHA="${HEADER_RELEASE_EVENT_SHA:-0210915f4523ae1fa9b268431a55759fe8971bb7}" "$@"
