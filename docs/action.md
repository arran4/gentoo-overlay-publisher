# GitHub Action

Replace `REPLACE_WITH_REVIEWED_COMMIT` with a reviewed commit that includes the Action.

## Quick start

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

## Inputs

| Input | Purpose |
| --- | --- |
| `overlay-repository`, `package`, `license` | Target overlay, Gentoo package and license. These can come from [configuration](configuration.md). |
| `id`, `config` | Gentoo entry ID and optional standalone publisher YAML path. |
| `token`, `source-token` | Destination write credential and optional source read credential. |
| `source-repository`, `tag` | GitHub producer and explicit published release tag. |
| `source`, `artifact-directory`, `goreleaser-config` | Archive evidence and source configuration selection. |
| `allow-latest`, `allow-latest-prerelease` | Explicit fallback to latest and optional prerelease inclusion. |
| `base`, `branch`, `draft` | Base ref, review branch, and draft preference. |

## Results and troubleshooting

`status` is `published`, `noop`, or `skipped`. A previously closed publisher-owned PR returns `skipped` and its existing link. Supply a separate `branch` to propose a new update explicitly. `changed` is true when the publisher creates or updates the proposal. `pull-request-url`, `pull-request-number` and `branch` identify the proposal when one exists. `package`, `resolved-tag`, `resolved-version`, `tag-source` and `warnings` report what the publisher selected.

If publication cannot identify a release, use an explicit tag or check the producer repository and [release evidence](release-adapter.md). If GitHub denies access, check that the destination token can write contents and pull requests to the overlay. Use an isolated workflow with a write credential only for trusted code.
