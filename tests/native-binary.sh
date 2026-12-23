#!/usr/bin/env bash
set -euo pipefail
root=$(mktemp -d)
container="publisher-smoke-${GITHUB_RUN_ID:-$$}-${GITHUB_RUN_ATTEMPT:-0}"
trap 'docker rm -v "$container" >/dev/null 2>&1 || true; sudo rm -rf -- "$root"' EXIT
overlay="$root/overlay"
distfiles="$root/distfiles"
mkdir -p "$overlay"/{metadata,profiles} "$distfiles" "$root/archive"
chmod 755 "$root"
printf '%s\n' publisher-smoke > "$overlay/profiles/repo_name"
printf '%s\n' 8 > "$overlay/profiles/eapi"
printf '%s\n' app-misc > "$overlay/profiles/categories"
printf '%s\n' 'masters = gentoo' 'thin-manifests = true' 'manifest-hashes = BLAKE2B SHA512' 'manifest-required-hashes = BLAKE2B SHA512' > "$overlay/metadata/layout.conf"
GENTOO_NATIVE_FIXTURE="$overlay" go test -count=1 -run '^TestNativeBinaryFixture$' ./ebuild/render
printf '%s\n' '#!/bin/sh' 'echo publisher binary smoke' > "$root/archive/publisher-smoke"
chmod +x "$root/archive/publisher-smoke"
printf '%s\n' 'all:' $'\tfalse' > "$root/archive/Makefile"
printf '%s\n' '#!/bin/sh' 'exit 1' > "$root/archive/configure"
chmod +x "$root/archive/configure"
printf "%s\n" "root documentation" > "$root/archive/README"
printf "%s\n" "example documentation" > "$root/archive/example.conf"
printf "%s\n" ".TH PUBLISHER-SMOKE 1" ".SH NAME" "publisher-smoke" > "$root/archive/publisher-smoke.1"
printf "%s\n" ".TH PUBLISHER-GUIDE 5" ".SH NAME" "publisher-guide" > "$root/archive/guide.txt"
tar -C "$root/archive" -czf "$distfiles/publisher-smoke_1.0.0_linux_amd64.tar.gz" publisher-smoke Makefile configure README example.conf publisher-smoke.1 guide.txt
stage3=gentoo/stage3@sha256:b49a69efcf22e141a2cc5e6a08fe75d651463d8ecec0ec055c2da4b97056ec89
portage=gentoo/portage@sha256:ba123797c5c0f8b5c3de0af4cddbaf5878e9d277161dbdb45e740c7d449f7058
docker create --name "$container" -v /var/db/repos/gentoo "$portage" /bin/true >/dev/null
docker run --rm --volumes-from "$container:ro" \
  --mount "type=bind,src=$overlay,dst=/var/db/repos/smoke" \
  --mount "type=bind,src=$distfiles,dst=/var/cache/distfiles" \
  "$stage3" /bin/bash -euc '
    mkdir -p /etc/portage/repos.conf /etc/portage/package.accept_keywords
    printf "%s\n" "[gentoo]" "location = /var/db/repos/gentoo" "auto-sync = no" > /etc/portage/repos.conf/gentoo.conf
    printf "%s\n" "[publisher-smoke]" "location = /var/db/repos/smoke" "masters = gentoo" "auto-sync = no" > /etc/portage/repos.conf/smoke.conf
    printf "%s\n" "app-misc/publisher-smoke-bin ~amd64" > /etc/portage/package.accept_keywords/smoke
    chown -R portage:portage /var/cache/distfiles
    ebuild /var/db/repos/smoke/app-misc/publisher-smoke-bin/publisher-smoke-bin-1.0.0.ebuild manifest
    USE=man emerge --color=n --ask=n --oneshot "=app-misc/publisher-smoke-bin-1.0.0::publisher-smoke"
    /usr/bin/publisher-smoke | grep -Fx "publisher binary smoke"
    test -f /usr/share/doc/publisher-smoke-bin-1.0.0/README.bz2 || test -f /usr/share/doc/publisher-smoke-bin-1.0.0/README.gz || test -f /usr/share/doc/publisher-smoke-bin-1.0.0/README
    test -f /usr/share/doc/publisher-smoke-bin-1.0.0/examples/settings.example.bz2 || test -f /usr/share/doc/publisher-smoke-bin-1.0.0/examples/settings.example.gz || test -f /usr/share/doc/publisher-smoke-bin-1.0.0/examples/settings.example
    compgen -G "/usr/share/man/man1/publisher-smoke.1*"
    compgen -G "/usr/share/man/man5/publisher-guide.5*"
    if compgen -G "/usr/share/man/man5/publisher-disabled.5*"; then
      echo "Disabled manpage was installed" >&2
      exit 1
    fi
  '
