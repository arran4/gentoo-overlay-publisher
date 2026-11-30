# Gentoo Overlay Publisher

Gentoo Overlay Publisher generates binary ebuilds from existing GoReleaser releases. It proposes the ebuild, Manifest, metadata and required package files in a GitHub pull request against a Gentoo overlay. Portage downloads the original published archives.

The implementation is under review. Use a reviewed commit containing the Action for development testing. No `@v1` Action has been released.

## Publish with GitHub Actions

Use a Linux runner with Git and jq. Supply a token scoped to the destination overlay with repository contents and pull request write permissions. The source workflow token needs read access for API calls. Overlay updates go to a separate review branch and default to a Draft PR.

### Separate workflow for a published release

```yaml
name: Publish Gentoo ebuild
on:
  release:
    types: [published]
permissions:
  contents: read
jobs:
  gentoo:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v6
        with:
          ref: ${{ github.event.release.tag_name }}
          persist-credentials: false
      - uses: arran4/gentoo-overlay-publisher@REPLACE_WITH_REVIEWED_COMMIT
        with:
          overlay-repository: org/gentoo-overlay
          package: app-misc/example-bin
          license: MIT
          token: ${{ secrets.OVERLAY_PUBLISH_TOKEN }}
```

The Action reads the release event and verifies the published assets at that tag.

### Same job after GoReleaser publishes

Place this step immediately after the producer's existing GoReleaser publication step.

```yaml
- uses: arran4/gentoo-overlay-publisher@REPLACE_WITH_REVIEWED_COMMIT
  with:
    overlay-repository: org/gentoo-overlay
    package: app-misc/example-bin
    license: MIT
    token: ${{ secrets.OVERLAY_PUBLISH_TOKEN }}
```

Matching `dist/metadata.json` provides the tag, version and commit. The publisher checks `dist/artifacts.json` and local archives against the published release. Set `artifact-directory` when GoReleaser writes to a custom directory.

### Historical release or opt-in latest lookup

Set `tag` to an already published tag for an independent historical rerun. Set `source-repository` when invoking the Action outside the producer repository.

```yaml
- uses: arran4/gentoo-overlay-publisher@REPLACE_WITH_REVIEWED_COMMIT
  with:
    tag: v0.0.6
    source-repository: arran4/header
    overlay-repository: arran4/gentoo-overlay-publisher-smoke-overlay
    package: app-text/header-bin
    license: MIT
    token: ${{ secrets.SMOKE_OVERLAY_TOKEN }}
```

With no reliable tag, `allow-latest: true` permits a fallback to the latest stable published release and emits a warning. Use `tag: latest` to request that lookup explicitly. The Action reports `status`, `changed`, the PR URL and number, review branch, package, resolved release tag/version, tag source and warnings.

## Optional Gentoo policy

The Action reads `gentoo_overlays` from `.goreleaser.yaml` or `.goreleaser.yml` at the verified release commit. To add overrides, use the same fields in `.gentoo-overlay-publisher.yaml`.

```yaml
version: 1
gentoo_overlays:
  - name: example
    category: app-misc
    license: MIT
    doexe:
      - src_id: default
        src: example
        dst: /usr/bin/example
```

The helper families are `dobin`, `doconfd`, `dodir`, `dodoc`, `doenvd`, `doexe`, `doheader`, `doinitd`, `doins`, `doman`, `dosbin`, `dosym` and `systemd`. Policy also covers auxiliary files, eclasses, USE flags, metadata, Manifest and retention. See [the configuration inventory](docs/configuration.md) and [the API and precedence rules](docs/configuration-api.md).

## Command line and Go API

Build with `go build ./cmd/gentoo-overlay-publisher`. A single invocation defaults to publishing. Use `plan` for a read-only preview or `apply --overlay-dir PATH` to write to a local overlay. The [CLI reference](docs/cli.md) covers flags, outputs, exit status and optional saved plans.

Go callers can use the typed [configuration](docs/configuration-api.md), `release`, `ebuild/ir`, `ebuild/render`, and [overlay planning](docs/overlay-api.md) packages in one module.

## Development

Check the [implementation forest](docs/implementation-forest.md) for branch ownership and verification. The pinned extraction source and original MIT attribution are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

[GitHub Pages](https://arran4.github.io/gentoo-overlay-publisher/) · [MIT license](LICENSE.md)
