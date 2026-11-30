# Command line

Build the publisher with `go build ./cmd/gentoo-overlay-publisher`. It requires Go 1.24 or newer and Git.

Publish a historical release by giving the CLI a verified producer and destination.

```sh
GENTOO_OVERLAY_TOKEN="$OVERLAY_TOKEN" gentoo-overlay-publisher \
  --tag v0.0.6 --release-repository arran4/header \
  --repository arran4/gentoo-overlay-publisher-smoke-overlay \
  --package app-text/header-bin --license MIT
```

The CLI defaults to `publish`. It resolves the released artifacts, reads the base, computes a fresh plan, and opens a draft overlay PR on a review branch. An identical plan and existing publisher-owned open PR returns a no-op. The publisher checks PRs for that review branch across all bases in the target repository. An open PR against a different base stops publication. A matching closed PR produces a skipped result with the existing PR link, even after retargeting. Choose a separate review branch explicitly when you intend to propose another update. Before fast-forwarding a proposal or opening a PR from a previously pushed branch, the publisher checks that every review commit extends the current base in a linear history and changes only the selected package and its cache. It refreshes the existing PR before a no-op or fast-forward and checks the PR and Git ref again after a successful push. A failure during those final checks reports that the branch was pushed.

Before pushing, the publisher checks the destination’s current default branch and the expected review branch tip. If the PR base was chosen implicitly, it also verifies that the base repository still has the same default branch. A diverged base or manual changes require maintainer review. Configure `GENTOO_OVERLAY_TOKEN` with the destination repository's minimum write permissions. `GENTOO_SOURCE_TOKEN` is optional for authenticated GitHub API reads. Archive downloads use their public URLs.

Use `plan --format json` for an inspection of the same changes. Use `plan --output FILE` to save a plan fingerprint and `apply --overlay-dir PATH --plan FILE` to require a matching fresh plan before local changes. A package snapshot covers its own files, valid versioned cache entries and the overlay layout. After staging the patch, the publisher rechecks that snapshot before applying any edits. Saved plans contain edit paths, release and configuration provenance, and a fingerprint. They carry neither edit bodies nor tokens. An ordinary invocation computes the plan internally.

Use `--explain-config` for field provenance. `--goreleaser-config auto|none|PATH` selects source configuration. A producer checkout can supply a literal relative `dist` setting from its committed GoReleaser file. Otherwise the publisher looks in `dist`. Use `--dist DIR` to select a different relative or absolute directory explicitly. Automatic tag selection gives precedence to the release event, metadata, trusted tag environment and a unique checked-out tag. `--allow-latest` permits a warning-bearing stable fallback.

Exit status `0` covers success, no-op, and help. Status `1` reports execution failure. Status `2` reports invalid command arguments.

## Options

| Flags | Purpose |
| --- | --- |
| `--repository`, `--package`, `--id`, `--license` | Select the overlay, Gentoo package, configuration entry and license. |
| `--config`, `--goreleaser-config` | Choose publisher YAML and tagged GoReleaser configuration. |
| `--release-repository`, `--tag`, `--source`, `--dist` | Select the producer, release and archive evidence. |
| `--allow-latest`, `--allow-latest-prerelease` | Opt into a fallback lookup, with optional prerelease inclusion. |
| `--base`, `--branch`, `--draft` | Set the PR base, separate review branch and draft preference. |
| `--overlay-dir` | Read a local overlay for planning or apply to it locally. |
| `--format`, `--output`, `--plan`, `--explain-config` | Select output format, save a plan fingerprint or show source provenance. |

## Troubleshooting

If a tag or archive is ambiguous, pass an explicit tag or select the archive IDs in [Gentoo configuration](configuration.md). A release-event or dist-based run must match the published release from the producer repository. A historical run can use `--source github-release` to consume only published assets.

If the overlay base or review branch moves while publishing, retry to calculate a fresh plan. If an existing branch has human edits, outside-package changes or a different base, review the existing proposal before selecting a different review branch. For authentication failures, confirm the destination repository and the token's contents and pull request permissions before retrying.
