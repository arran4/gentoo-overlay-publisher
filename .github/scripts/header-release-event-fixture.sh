#!/usr/bin/env bash
set -euo pipefail

scripts="$(realpath "$(dirname "$0")")"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

cd "$work"
unset PUBLISHER_TAG PUBLISHER_DIST PUBLISHER_SOURCE PUBLISHER_REPOSITORY
GITHUB_EVENT_NAME=release GITHUB_EVENT_PATH="$scripts/../fixtures/header-release-published.json" \
  GITHUB_REPOSITORY=arran4/header bash "$scripts/publish-action.sh"
