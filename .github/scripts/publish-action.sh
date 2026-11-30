#!/usr/bin/env bash
set -euo pipefail

args=(--format=json)
include() {
  if [[ -n "$2" ]]; then
    args+=("$1=$2")
  fi
}

include --repository "${PUBLISHER_OVERLAY:-}"
include --package "${PUBLISHER_PACKAGE:-}"
include --id "${PUBLISHER_ID:-}"
include --license "${PUBLISHER_LICENSE:-}"
include --release-repository "${PUBLISHER_REPOSITORY:-}"
include --tag "${PUBLISHER_TAG:-}"
include --allow-latest "${PUBLISHER_ALLOW_LATEST:-}"
include --allow-latest-prerelease "${PUBLISHER_ALLOW_LATEST_PRERELEASE:-}"
include --source "${PUBLISHER_SOURCE:-}"
include --dist "${PUBLISHER_DIST:-}"
include --goreleaser-config "${PUBLISHER_GORELEASER_CONFIG:-}"
include --config "${PUBLISHER_CONFIG:-}"
include --base "${PUBLISHER_BASE:-}"
include --branch "${PUBLISHER_BRANCH:-}"
include --draft "${PUBLISHER_DRAFT:-}"

result="$("$PUBLISHER_EXECUTABLE" "${args[@]}")"
jq -e '.status == "published" or .status == "noop" or .status == "skipped"' <<< "$result" >/dev/null
jq -r '"\(.status) \(.package) \(.gentoo_version) from \(.release.repository) \(.release.tag) (\(.release.source))",
       (.pull_request // empty)' <<< "$result"

while IFS= read -r warning; do
  printf '::warning::%s\n' "${warning//%/%25}"
done < <(jq -r '.warnings // [] | .[]' <<< "$result")

jq -r '
  "changed=\(.status == "published")",
  "pull-request-url=\(.pull_request // "")",
  "pull-request-number=\((.pull_request // "") | split("/") | last)",
  "branch=\(.branch // "")",
  "package=\(.package)",
  "resolved-tag=\(.release.tag)",
  "resolved-version=\(.gentoo_version)",
  "tag-source=\(.release.source)",
  "warnings=\((.warnings // []) | tojson)",
  "status=\(.status)"
' <<< "$result" >> "$GITHUB_OUTPUT"
