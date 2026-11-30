#!/usr/bin/env bash
set -euo pipefail

# The images are from gentoo/gentoo-docker-images. Keep the digests fixed so
# reruns exercise the same Portage and repository snapshot.
stage3=gentoo/stage3@sha256:b49a69efcf22e141a2cc5e6a08fe75d651463d8ecec0ec055c2da4b97056ec89
portage=gentoo/portage@sha256:ba123797c5c0f8b5c3de0af4cddbaf5878e9d277161dbdb45e740c7d449f7058
overlay_url=https://github.com/arran4/gentoo-overlay-publisher-smoke-overlay.git
overlay_commit=311ffad8ef05bc3e8a2f5ff5f7ae669f03254e8f
fixture=https://github.com/arran4/header/releases/download/v0.0.6

work="$(mktemp -d)"
container="gentoo-publisher-portage-${work##*.}"
cleanup() {
  docker rm -v "$container" >/dev/null 2>&1 || true
  rm -rf -- "$work"
}
trap cleanup EXIT

go build -o "$work/publisher" ./cmd/gentoo-overlay-publisher

git init --quiet "$work/overlay"
git -C "$work/overlay" fetch --quiet --no-tags --depth=1 "$overlay_url" "$overlay_commit"
git -C "$work/overlay" checkout --quiet --detach "$overlay_commit"
target=(--overlay-dir "$work/overlay" --package app-text/header-bin --license MIT --format=json)

printf '%s\n' '{"action":"published","repository":{"full_name":"arran4/header"},"release":{"tag_name":"v0.0.6"}}' > "$work/event.json"
(
  cd "$work"
  GITHUB_EVENT_NAME=release GITHUB_EVENT_PATH="$work/event.json" GITHUB_REPOSITORY=arran4/header \
    "$work/publisher" plan "${target[@]}"
) > "$work/event-plan.json"
jq -e '.status == "planned" and .release.source == "release event" and .release.tag == "v0.0.6"' "$work/event-plan.json" >/dev/null
commit="$(jq -r '.release.commit' "$work/event-plan.json")"

mkdir "$work/dist"
jq -n --arg commit "$commit" '{tag:"v0.0.6",version:"0.0.6",project_name:"header",commit:$commit}' > "$work/dist/metadata.json"
for arch in 386 amd64 arm64; do
  archive="header_0.0.6_linux_$arch.tar.gz"
  curl -fsSL --max-time 90 "$fixture/$archive" -o "$work/dist/$archive"
  jq -nc --arg arch "$arch" --arg archive "$archive" \
    '{type:"Archive",name:$archive,path:("dist/"+$archive),goos:"linux",goarch:$arch,extra:{ID:"default",Binaries:["header"]}}'
done | jq -s . > "$work/dist/artifacts.json"
(
  cd "$work"
  GITHUB_EVENT_NAME= GITHUB_REPOSITORY=arran4/header "$work/publisher" plan "${target[@]}"
) > "$work/dist-plan.json"
jq -e '.status == "planned" and .release.source == "GoReleaser metadata" and .release.tag == "v0.0.6"' "$work/dist-plan.json" >/dev/null
diff -u <(jq -r .fingerprint "$work/event-plan.json") <(jq -r .fingerprint "$work/dist-plan.json")

"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 "${target[@]}" > "$work/apply.json"
jq -e '.status == "applied" and .release.source == "explicit" and .gentoo_version == "0.0.6"' "$work/apply.json" >/dev/null
"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 "${target[@]}" > "$work/rerun.json"
jq -e '.status == "noop"' "$work/rerun.json" >/dev/null

test "$(find "$work/overlay/app-text/header-bin" -type f | wc -l)" -eq 2
test "$(awk '$1=="DIST" { count++ } END {print count+0}' "$work/overlay/app-text/header-bin/Manifest")" -eq 3
printf '%s\n' 'Release event, matching GoReleaser dist, and explicit tag resolved the same package plan.'

docker create --name "$container" -v /var/db/repos/gentoo "$portage" /bin/true >/dev/null
docker inspect --format '{{.Name}}' "$container" >/dev/null
if ! docker run --rm --volumes-from "${container}:ro" \
  --mount "type=bind,src=$work/overlay,dst=/var/db/repos/smoke,readonly" \
  "$stage3" /bin/bash -euc '
    mkdir -p /etc/portage/repos.conf /etc/portage/package.accept_keywords
    printf "%s\n" "[gentoo]" "location = /var/db/repos/gentoo" > /etc/portage/repos.conf/gentoo.conf
    printf "%s\n" "[gentoo-overlay-publisher-smoke-overlay]" "location = /var/db/repos/smoke" "masters = gentoo" > /etc/portage/repos.conf/smoke.conf
    printf "%s\n" "=app-text/header-bin-0.0.6 ~amd64" > /etc/portage/package.accept_keywords/smoke
    emerge --color=n --ask=n --oneshot --verbose =app-text/header-bin-0.0.6::gentoo-overlay-publisher-smoke-overlay
    test -x /usr/bin/header
    /usr/bin/header --help
    printf "%s\n" "Installed and invoked /usr/bin/header"
  ' > "$work/portage.log" 2>&1; then
  # Public release redirects contain short-lived signed query strings.
  tail -80 "$work/portage.log" | sed -E 's#(https?://[^ ?]+)\?[^ ]*#\1?<redacted>#g'
  exit 1
fi
awk '/BLAKE2B.*SHA512|>>> Unpacking |>>> .*merged\.|Installed and invoked/' "$work/portage.log"
