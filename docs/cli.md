# Command line

Build the publisher with `go build ./cmd/gentoo-overlay-publisher`. It requires Go 1.24 or newer and Git.

Publish a historical release by giving the CLI a verified producer and destination.

```sh
GENTOO_OVERLAY_TOKEN="$OVERLAY_TOKEN" gentoo-overlay-publisher \
  --tag v0.0.6 --release-repository arran4/header \
  --repository arran4/gentoo-overlay-publisher-smoke-overlay \
  --package app-text/header-bin --license MIT
```

The CLI defaults to `publish`. It resolves the released artifacts, reads the base, computes a fresh plan, and opens a draft overlay PR on a review branch. An identical plan and existing publisher-owned PR returns a no-op. A branch with a different tree requires review before retrying. Configure `GENTOO_OVERLAY_TOKEN` with the destination repository's minimum write permissions. `GENTOO_SOURCE_TOKEN` is optional for authenticated GitHub API reads. Archive downloads use their public URLs.

Use `plan --format json` for an inspection of the same changes. Use `plan --output FILE` to save a plan fingerprint and `apply --overlay-dir PATH --plan FILE` to require a matching fresh plan before local changes. Saved plans contain edit paths, release and configuration provenance, and a fingerprint. They carry neither edit bodies nor tokens. An ordinary invocation computes the plan internally.

Use `--explain-config` for field provenance. `--goreleaser-config auto|none|PATH` selects source configuration. `--dist DIR` supplies local GoReleaser evidence when a workflow uses a custom dist directory. Automatic tag selection gives precedence to the release event, metadata, trusted tag environment and a unique checked-out tag. `--allow-latest` permits a warning-bearing stable fallback.

Exit status `0` covers success, no-op, and help. Status `1` reports execution failure. Status `2` reports invalid command arguments.
