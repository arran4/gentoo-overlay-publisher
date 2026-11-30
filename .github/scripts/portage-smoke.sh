#!/usr/bin/env bash
set -euo pipefail

# The images are from gentoo/gentoo-docker-images. Keep the digests fixed so
# reruns exercise the same Portage and repository snapshot.
stage3=gentoo/stage3@sha256:b49a69efcf22e141a2cc5e6a08fe75d651463d8ecec0ec055c2da4b97056ec89
portage=gentoo/portage@sha256:ba123797c5c0f8b5c3de0af4cddbaf5878e9d277161dbdb45e740c7d449f7058
overlay_url=https://github.com/arran4/gentoo-overlay-publisher-smoke-overlay.git
overlay_commit=311ffad8ef05bc3e8a2f5ff5f7ae669f03254e8f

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

event_fixture="$(dirname "$0")/header-release-event-fixture.sh"
cat > "$work/action-event.yaml" <<'YAML'
version: 1
gentoo_overlays:
  - name: header
    category: app-text
    skip_upload: true
YAML
GITHUB_OUTPUT="$work/action-event.outputs" PUBLISHER_EXECUTABLE="$work/publisher" \
  PUBLISHER_OVERLAY=arran4/gentoo-overlay-publisher-smoke-overlay PUBLISHER_PACKAGE=app-text/header-bin \
  PUBLISHER_LICENSE=MIT PUBLISHER_CONFIG="$work/action-event.yaml" \
  bash "$event_fixture"
for expected in 'status=skipped' 'changed=false' 'resolved-tag=v0.0.6' 'resolved-version=0.0.6' \
    'tag-source=release event' 'pull-request-url=' 'branch='; do
  grep -Fx "$expected" "$work/action-event.outputs" >/dev/null
done
printf '%s\n' 'The Action publishing script selected header from a release event without a tag or dist directory.'

bash "$event_fixture" "$work/publisher" plan "${target[@]}" > "$work/event-plan.json"
jq -e '.status == "planned" and .release.source == "release event" and .release.tag == "v0.0.6"' "$work/event-plan.json" >/dev/null
commit="$(jq -r '.release.commit' "$work/event-plan.json")"

bash "$(dirname "$0")/header-dist-fixture.sh" "$work/dist" "$commit"
(
  cd "$work"
  GITHUB_EVENT_NAME='' GITHUB_REPOSITORY=arran4/header "$work/publisher" plan "${target[@]}"
) > "$work/dist-plan.json"
jq -e '.status == "planned" and .release.source == "GoReleaser metadata" and .release.tag == "v0.0.6"' "$work/dist-plan.json" >/dev/null
diff -u <(jq -r .fingerprint "$work/event-plan.json") <(jq -r .fingerprint "$work/dist-plan.json")

(
  cd "$work"
  GITHUB_EVENT_NAME='' GITHUB_REPOSITORY=arran4/header "$work/publisher" plan --dist "$work/dist" "${target[@]}"
) > "$work/absolute-dist-plan.json"
jq -e '.status == "planned" and .release.source == "GoReleaser metadata"' "$work/absolute-dist-plan.json" >/dev/null
diff -u <(jq -r .fingerprint "$work/dist-plan.json") <(jq -r .fingerprint "$work/absolute-dist-plan.json")
printf '%s\n' 'An absolute dist selection verified the same release and relative artifact index.'

expect_rejection() {
  local diagnostic="$1"
  shift
  if "$@" > "$work/rejected.json" 2> "$work/rejected.err"; then
    printf 'Expected apply to fail with: %s\n' "$diagnostic" >&2
    return 1
  fi
  if ! grep -F -- "$diagnostic" "$work/rejected.err"; then
    printf 'Expected apply to fail with: %s\n' "$diagnostic" >&2
    cat "$work/rejected.err" >&2
    return 1
  fi
}

HEADER_RELEASE_EVENT_SHA=0000000000000000000000000000000000000000 expect_rejection \
  'release event commit does not match the current published tag' \
  bash "$event_fixture" "$work/publisher" apply "${target[@]}"
test -z "$(git -C "$work/overlay" status --porcelain)"
printf '%s\n' 'Rejected a stale release-event commit without writing overlay changes.'

mv "$work/dist/artifacts.json" "$work/full-artifacts.json"
jq '.[0:1]' "$work/full-artifacts.json" > "$work/dist/artifacts.json"
(
  cd "$work"
  GITHUB_EVENT_NAME='' GITHUB_REPOSITORY=arran4/header expect_rejection \
    'dist artifact index omits a selected published Linux archive' \
    "$work/publisher" apply "${target[@]}"
)
test -z "$(git -C "$work/overlay" status --porcelain)"
mv "$work/full-artifacts.json" "$work/dist/artifacts.json"

"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 "${target[@]}" > "$work/apply.json"
jq -e '.status == "applied" and .release.source == "explicit" and .gentoo_version == "0.0.6"' "$work/apply.json" >/dev/null
"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 "${target[@]}" > "$work/rerun.json"
jq -e '.status == "noop"' "$work/rerun.json" >/dev/null

test "$(find "$work/overlay/app-text/header-bin" -type f | wc -l)" -eq 2
test "$(awk '$1=="DIST" { count++ } END {print count+0}' "$work/overlay/app-text/header-bin/Manifest")" -eq 3
printf '%s\n' 'Release event, matching GoReleaser dist, and explicit tag resolved the same package plan.'

header_dir="$work/overlay/app-text/header-bin"
awk '$1 == "DIST" && (NF != 7 || $4 != "BLAKE2B" || $6 != "SHA512") {exit 1}' "$header_dir/Manifest"
cp "$header_dir/header-bin-0.0.6.ebuild" "$work/original-header-0.0.6.ebuild"
cat > "$header_dir/metadata.xml" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
<pkgmetadata>
  <!-- Retain this editing note. -->
  <upstream>
    <doc>https://github.com/arran4/header</doc>
  </upstream>
</pkgmetadata>
XML
cat > "$work/header-retention.yaml" <<'YAML'
version: 1
gentoo_overlays:
  - name: header
    category: app-text
    description: Inspect HTTP headers from the terminal.
    long_description: A terminal program for auditing public web metadata.
    keep_versions: 1
    version_retention_strategy: keep_latest
    meta_cache: true
YAML

# Compare a disposable copy with its expected tree after each rejected apply.
rejected_overlay="$work/rejected-overlay"
cp -a "$work/overlay" "$rejected_overlay"
rejected_target=(--overlay-dir "$rejected_overlay" --package app-text/header-bin --license MIT --format=json)
rejected_apply=("$work/publisher" apply --release-repository arran4/header --tag v0.0.6 "${rejected_target[@]}")

asset=header_0.0.6_linux_386.tar.gz
cp "$work/dist/$asset" "$work/original-archive"
# Corrupt one byte without changing the published archive's length.
printf '\000' | dd of="$work/dist/$asset" bs=1 count=1 conv=notrunc status=none
(
  cd "$work"
  GITHUB_EVENT_NAME='' GITHUB_REPOSITORY=arran4/header expect_rejection \
    'dist archive bytes do not match the selected published release' \
    "$work/publisher" apply "${rejected_target[@]}"
)
mv "$work/original-archive" "$work/dist/$asset"
diff -r --no-dereference "$work/overlay" "$rejected_overlay"

cat > "$work/header-conflict.yaml" <<'YAML'
version: 1
gentoo_overlays:
  - name: header
    category: app-text
    conflict_resolution: Fail
YAML
expect_rejection 'ebuild version already exists under Fail conflict policy' \
  "${rejected_apply[@]}" --config "$work/header-conflict.yaml"
diff -r --no-dereference "$work/overlay" "$rejected_overlay"

rejected_manifest="$rejected_overlay/app-text/header-bin/Manifest"
awk -v archive="$asset" '
  $1 == "DIST" && $2 == archive { $5 = (substr($5, 1, 1) == "0" ? "1" : "0") substr($5, 2) }
  { print }
' "$header_dir/Manifest" > "$rejected_manifest"
cp -a "$rejected_overlay" "$work/expected-collision"
expect_rejection "distfile $asset collides with an existing DIST record" "${rejected_apply[@]}"
diff -r --no-dereference "$work/expected-collision" "$rejected_overlay"
cp "$header_dir/Manifest" "$rejected_manifest"

# Make a concurrent layout edit at the patch-staging boundary. The real Git
# command still prepares the patch. The edit is outside its file preimages.
cp -a "$rejected_overlay" "$work/expected-stale"
printf '\n# Concurrent layout edit\n' >> "$work/expected-stale/metadata/layout.conf"
mkdir "$work/git-shim"
cat > "$work/git-shim/git" <<'SH'
#!/bin/sh
set -eu
if [ "$1" = diff ] && [ "$2" = --no-index ]; then
  printf '\n# Concurrent layout edit\n' >> "$SMOKE_STALE_LAYOUT"
fi
exec "$SMOKE_REAL_GIT" "$@"
SH
chmod +x "$work/git-shim/git"
SMOKE_REAL_GIT="$(command -v git)" SMOKE_STALE_LAYOUT="$rejected_overlay/metadata/layout.conf" \
  PATH="$work/git-shim:$PATH" expect_rejection 'overlay snapshot changed; read it again and replan' \
  "${rejected_apply[@]}" --config "$work/header-retention.yaml"
diff -r --no-dereference "$work/expected-stale" "$rejected_overlay"
printf '%s\n' 'Rejected corrupted dist bytes, an ebuild conflict, a DIST collision and a stale snapshot without writing overlay changes.'

"$work/publisher" apply --release-repository arran4/header --tag v0.0.5 \
  --config "$work/header-retention.yaml" "${target[@]}" > "$work/header-backfill.json"
jq -e '.status == "applied" and .gentoo_version == "0.0.5"' "$work/header-backfill.json" >/dev/null
cmp "$header_dir/header-bin-0.0.6.ebuild" "$work/original-header-0.0.6.ebuild"
test -f "$header_dir/header-bin-0.0.5.ebuild"
test -f "$work/overlay/metadata/md5-cache/app-text/header-bin-0.0.5"
test "$(awk '$1 == "DIST" {count++} END {print count+0}' "$header_dir/Manifest")" -eq 6

sed 's/meta_cache: true/meta_cache: false/' "$work/header-retention.yaml" > "$work/header-without-cache.yaml"
"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 \
  --config "$work/header-without-cache.yaml" "${target[@]}" > "$work/header-revision.json"
jq -e '.status == "applied" and .gentoo_version == "0.0.6-r1"' "$work/header-revision.json" >/dev/null
test -f "$header_dir/header-bin-0.0.6-r1.ebuild"
test ! -e "$work/overlay/metadata/md5-cache/app-text/header-bin-0.0.6-r1"
test ! -e "$work/overlay/metadata/md5-cache/app-text/header-bin-0.0.5"
test ! -e "$header_dir/header-bin-0.0.5.ebuild"
test ! -e "$header_dir/header-bin-0.0.6.ebuild"
diff -u <(printf '%s\n' header_0.0.6_linux_{386,amd64,arm64}.tar.gz) \
  <(awk '$1 == "DIST" {print $2}' "$header_dir/Manifest")
grep -F 'Retain this editing note.' "$header_dir/metadata.xml" >/dev/null
grep -F '<doc>https://github.com/arran4/header</doc>' "$header_dir/metadata.xml" >/dev/null
grep -F 'A terminal program for auditing public web metadata.' "$header_dir/metadata.xml" >/dev/null

"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 \
  --config "$work/header-retention.yaml" "${target[@]}" > "$work/header-cache.json"
jq -e '.status == "applied" and .gentoo_version == "0.0.6-r1"' "$work/header-cache.json" >/dev/null
test -f "$work/overlay/metadata/md5-cache/app-text/header-bin-0.0.6-r1"
printf '%s\n' 'Retention removed the old header cache with generation disabled. Re-enabling generation restored the current version cache.'

"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 \
  --config "$work/header-retention.yaml" "${target[@]}" > "$work/header-revision-rerun.json"
jq -e '.status == "noop" and .gentoo_version == "0.0.6-r1"' "$work/header-revision-rerun.json" >/dev/null
printf '%s\n' 'Backfilled header v0.0.5, preserved v0.0.6, retained v0.0.6-r1 and confirmed an unchanged rerun.'

layout="$work/overlay/metadata/layout.conf"
grep -Fx 'thin-manifests = true' "$layout" >/dev/null
sed -i 's/^thin-manifests = true$/thin-manifests = false/' "$layout"
"$work/publisher" apply --release-repository arran4/header --tag v0.0.6 \
  --config "$work/header-retention.yaml" "${target[@]}" > "$work/header-thick.json"
jq -e '.status == "applied" and .gentoo_version == "0.0.6-r1"
  and [.edits[].path] == ["app-text/header-bin/Manifest"]' "$work/header-thick.json" >/dev/null
grep -F 'EBUILD header-bin-0.0.6-r1.ebuild ' "$header_dir/Manifest" >/dev/null
grep -F 'MISC metadata.xml ' "$header_dir/Manifest" >/dev/null

playerctl_commit=71d9b7961099da3619cefe5c5dbe1b1c3bde5e94
git init --quiet "$work/playerctl-source"
git -C "$work/playerctl-source" fetch --quiet --no-tags --depth=1 \
  https://github.com/arran4/go-playerctl.git "$playerctl_commit"
git -C "$work/playerctl-source" show "$playerctl_commit:data/mpris-dbus-interface.xml" > "$work/source-interface.xml"

cat > "$work/playerctl.yaml" <<'YAML'
version: 1
gentoo_overlays:
  - name: go-playerctl
    category: media-sound
    license: LGPL-3
    ids: [default]
    eclasses: [bash-completion-r1]
    useflags:
      - flag: bash-completion
        description: Install the Bash completion script
      - flag: mpris-interface
        description: Install the MPRIS D-Bus interface XML
    files:
      - glob: data/mpris-dbus-interface.xml
        name_template: mpris/interface.xml
    doexe:
      - src_id: default
        src: goplayerctl
        dst: /usr/bin/goplayerctl-smoke
    doins:
      - src_id: default
        src: data/goplayerctl.zsh
        dst: /usr/share/zsh/site-functions/_goplayerctl-smoke
      - src: files/mpris/interface.xml
        dst: /usr/share/go-playerctl-smoke/interface.xml
        use: [mpris-interface]
    doman: [doc/goplayerctl.1]
    dodoc: [README.md]
    extra_install: |
      if use bash-completion; then
        newbashcomp "${WORKDIR}/data/goplayerctl.bash" goplayerctl-smoke
      fi
YAML
"$work/publisher" apply --release-repository arran4/go-playerctl --tag v0.0.23 \
  --config "$work/playerctl.yaml" --overlay-dir "$work/overlay" --format=json > "$work/playerctl.json"
jq -e --arg commit "$playerctl_commit" '.status == "applied" and .release.tag == "v0.0.23"
  and .release.commit == $commit and .package == "media-sound/go-playerctl-bin"' "$work/playerctl.json" >/dev/null
playerctl_dir="$work/overlay/media-sound/go-playerctl-bin"
diff -u <(printf '%s\n' go-playerctl_0.0.23_linux_{amd64,arm64}.tar.gz) \
  <(awk '$1 == "DIST" {print $2}' "$playerctl_dir/Manifest")
cmp "$work/source-interface.xml" "$playerctl_dir/files/mpris/interface.xml"
size="$(stat -c %s "$work/source-interface.xml")"
blake2b="$(b2sum < "$work/source-interface.xml")"
sha512="$(sha512sum < "$work/source-interface.xml")"
diff -u <(printf 'AUX mpris/interface.xml %s BLAKE2B %s SHA512 %s\n' "$size" "${blake2b%% *}" "${sha512%% *}") \
  <(awk '$1 == "AUX"' "$playerctl_dir/Manifest")
grep -F "\${FILESDIR}/mpris/interface.xml" "$playerctl_dir/go-playerctl-bin-0.0.23.ebuild" >/dev/null
printf '%s\n' 'Verified the thick Manifest AUX record and source checkout bytes for go-playerctl.'

docker create --name "$container" -v /var/db/repos/gentoo "$portage" /bin/true >/dev/null
docker inspect --format '{{.Name}}' "$container" >/dev/null
if ! docker run --rm --volumes-from "${container}:ro" \
  --mount "type=bind,src=$work/overlay,dst=/var/db/repos/smoke,readonly" \
  "$stage3" /bin/bash -euc '
    set -o pipefail
    mkdir -p /etc/portage/repos.conf /etc/portage/package.accept_keywords /etc/portage/package.use
    printf "%s\n" "[gentoo]" "location = /var/db/repos/gentoo" > /etc/portage/repos.conf/gentoo.conf
    printf "%s\n" "[gentoo-overlay-publisher-smoke-overlay]" "location = /var/db/repos/smoke" "masters = gentoo" > /etc/portage/repos.conf/smoke.conf
    playerctl="=media-sound/go-playerctl-bin-0.0.23"
    playerctl_use=/etc/portage/package.use/playerctl
    printf "%s\n" "=app-text/header-bin-0.0.6-r1 ~amd64" "$playerctl ~amd64" > /etc/portage/package.accept_keywords/smoke
    printf "%s\n" "$playerctl bash-completion mpris-interface" > "$playerctl_use"
    emerge --color=n --ask=n --oneshot --verbose \
      =app-text/header-bin-0.0.6-r1::gentoo-overlay-publisher-smoke-overlay \
      "$playerctl::gentoo-overlay-publisher-smoke-overlay"
    test -x /usr/bin/header
    /usr/bin/header --help
    printf "%s\n" "Installed and invoked /usr/bin/header"
    test -x /usr/bin/goplayerctl-smoke
    test ! -e /usr/bin/goplayerctl
    compgen -G "/usr/share/man/man1/goplayerctl.1*"
    compgen -G "/usr/share/doc/go-playerctl-bin-0.0.23/README.md*"
    tar -xOf "$(portageq envvar DISTDIR)/go-playerctl_0.0.23_linux_amd64.tar.gz" data/goplayerctl.bash |
      cmp - /usr/share/bash-completion/completions/goplayerctl-smoke
    test -f /usr/share/zsh/site-functions/_goplayerctl-smoke
    cmp /usr/share/go-playerctl-smoke/interface.xml /var/db/repos/smoke/media-sound/go-playerctl-bin/files/mpris/interface.xml
    printf "%s\n" "Installed go-playerctl executable, man page, documentation, completions and source-derived auxiliary file"

    printf "%s\n" "$playerctl -bash-completion -mpris-interface" > "$playerctl_use"
    emerge --color=n --ask=n --oneshot --newuse "$playerctl::gentoo-overlay-publisher-smoke-overlay"
    test ! -e /usr/share/bash-completion/completions/goplayerctl-smoke
    test ! -e /usr/share/go-playerctl-smoke/interface.xml
    test -x /usr/bin/goplayerctl-smoke
    test -f /usr/share/zsh/site-functions/_goplayerctl-smoke
    printf "%s\n" "Portage USE rebuild omitted the Bash eclass completion and MPRIS XML"

    # Stage the foreign binary with Portage. The host binutils are for amd64.
    ln -sfn /var/db/repos/gentoo/profiles/default/linux/arm64/23.0 /etc/portage/make.profile
    printf "%s\n" "=app-text/header-bin-0.0.6-r1 ~arm64" > /etc/portage/package.accept_keywords/smoke
    test "$(portageq envvar ARCH)" = arm64
    export DISTDIR=/var/cache/distfiles-arm64 FEATURES="-strip -splitdebug"
    ebuild --color n /var/db/repos/smoke/app-text/header-bin/header-bin-0.0.6-r1.ebuild clean install
    test "$(find "$DISTDIR" -maxdepth 1 -type f -name "header_0.0.6_linux_*.tar.gz" -printf "%f\n")" = header_0.0.6_linux_arm64.tar.gz
    arm64_header=/var/tmp/portage/app-text/header-bin-0.0.6-r1/image/usr/bin/header
    test -x "$arm64_header"
    LC_ALL=C readelf -h "$arm64_header" | grep -E "^[[:space:]]*Machine:[[:space:]]*AArch64$"
    printf "%s\n" "Portage fetched only the arm64 header archive and staged an AArch64 executable"
  ' > "$work/portage.log" 2>&1; then
  # Public release redirects contain short-lived signed query strings.
  tail -80 "$work/portage.log" | sed -E 's#(https?://[^ ?]+)\?[^ ]*#\1?<redacted>#g'
  exit 1
fi
awk '/BLAKE2B.*SHA512|>>> Unpacking |>>> .*merged\.|Installed and invoked|Installed go-playerctl|Portage USE rebuild|Portage fetched only the arm64 header archive/' "$work/portage.log"
