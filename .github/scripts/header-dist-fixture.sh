#!/usr/bin/env bash
set -euo pipefail

# Recreate GoReleaser's artifact evidence around the existing public release.
dist="$1"
commit="$2"
fixture=https://github.com/arran4/header/releases/download/v0.0.6
mkdir "$dist"
jq -n --arg commit "$commit" '{tag:"v0.0.6",version:"0.0.6",project_name:"header",commit:$commit}' > "$dist/metadata.json"
for arch in 386 amd64 arm64; do
  archive="header_0.0.6_linux_$arch.tar.gz"
  curl -fsSL --max-time 90 "$fixture/$archive" -o "$dist/$archive"
  jq -nc --arg arch "$arch" --arg archive "$archive" --arg dir "${dist##*/}" \
    '{type:"Archive",name:$archive,path:($dir+"/"+$archive),goos:"linux",goarch:$arch,extra:{ID:"default",Binaries:["header"]}}'
done | jq -s . > "$dist/artifacts.json"
