#!/usr/bin/env bash
set -euo pipefail

root="$(realpath "$(dirname "$0")/../..")"
publisher=github.com/arran4/gentoo-overlay-publisher
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

cp "$root/.github/fixtures/go-consumer/publisher_test.go" "$work/"
cd "$work"
export GOWORK=off
go mod init example.test/publisher-consumer
go mod edit "-require=$publisher@v0.0.0" "-replace=$publisher=$root"
go mod tidy
go list -deps -test -f '{{.ImportPath}}' . > dependencies.txt
go list -m -f '{{.Path}}' all >> dependencies.txt
if grep -Ei '^github\.com/(goreleaser/|arran4/((g2|goreleaser)(/|$)|gentoo-overlay-publisher/(internal|cmd)/))' dependencies.txt; then
  printf '%s\n' 'The external consumer acquired a provider or publisher runtime dependency.' >&2
  exit 1
fi
go test -c -o consumer.test .
env -i PATH="$work/no-tools" ./consumer.test -test.v
