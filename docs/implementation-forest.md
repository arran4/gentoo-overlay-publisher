# Implementation forest

## Baselines

- Publisher `main` is at `c5345cc735db61030f7fa108e9f1a873cb19b353`. The open [publisher PR #11](https://github.com/arran4/gentoo-overlay-publisher/pull/11) supplies the architecture, configuration and MIT licensing baseline at `6b4a7be11223c04ab972773928c317b9c35025ee`.
- The extraction reference is [GoReleaser fork PR #37](https://github.com/arran4/goreleaser/pull/37) at [57e854f065bebb65a63654ec453080fed7a015d2](https://github.com/arran4/goreleaser/tree/57e854f065bebb65a63654ec453080fed7a015d2). Review notes highlight incomplete Manifest reads, architecture coverage, archive IDs, preservation of unmodeled XML, version ordering, and publication credential isolation.
- [Cross-project PR #42](https://github.com/arran4/projects/pull/42) is a draft handoff. The publisher design and issue tracker incorporate its subsequent scope and tag-resolution decisions.
- [#9](https://github.com/arran4/gentoo-overlay-publisher/issues/9) and [#10](https://github.com/arran4/gentoo-overlay-publisher/issues/10) are deferred and unassigned.

## Ownership and ancestry

The issue column lists intended ownership. An owning PR exists only once the PR column has a GitHub number. Planned parent refs describe the stack to create after their interfaces stabilize. Worktrees are relative to the primary checkout.

| Issues | Owning PR | Head | Parent | Worktree | Prerequisites | State | Verification and checkpoint |
| --- | --- | --- | --- | --- | --- | --- | --- |
| #2, #12 | [#14](https://github.com/arran4/gentoo-overlay-publisher/pull/14) | `forest/config-2-12` | `docs/binary-ebuild-scope-roadmap-20261111` | `.git/forest-worktrees/config-2-12` | #11 | Draft | `c34e4a1bbbd613edb4141923d47a5d359a41d3ea` verified.  `go test ./...`, `go test -race ./...` and `go vet ./...` cover portable config and verified-ref discovery. Artifact selection and workflow integration still require child branches. |
| #3 | [#15](https://github.com/arran4/gentoo-overlay-publisher/pull/15) | `forest/ebuild-ir-3` | `forest/config-2-12` | `.git/forest-worktrees/ebuild-ir-3` | #14 | Draft | `41b82e3bbc35230e9ce3e3bda3acbfad78c3902c`. Typed IR regressions and 13 upstream ebuild goldens pass. Review integration and real Portage validation pending. |
| #4 | [#16](https://github.com/arran4/gentoo-overlay-publisher/pull/16) | `forest/overlay-4` | `forest/config-2-12` | `.git/forest-worktrees/overlay-4` | #14 | Draft | `148ff08bab4aa796caff2d58d1272ad842ac3324`. Overlay, Manifest, metadata, version and retention tests pass. Checkout ownership review pending. |
| #5, #13 | [#17](https://github.com/arran4/gentoo-overlay-publisher/pull/17) | `forest/goreleaser-5-13` | `forest/config-2-12` | `.git/forest-worktrees/goreleaser-5-13` | #14 | Draft | `0aea20405abf7f045521df9b59f1ab5ffdadfbec`. Identity matrix and archive checks pass, including three real header v0.0.6 Linux archives. CLI/Action runtime verification pending. |
| #6 | Pending | `forest/cli-6` | `forest/preview-base` | `.git/forest-worktrees/cli-6` | #15, #16, #17 | Active | Worktree created from verified integration base. CLI and publisher pending. |
| #7 | Pending | `forest/action-7` | `forest/cli-6` | `.git/forest-worktrees/action-7` | #6 | Planned | Invoke the shared CLI in both release workflow modes |
| #8 | Pending | `forest/smoke-8` | `forest/action-7` | `.git/forest-worktrees/smoke-8` | #7 | Planned | Real Portage validation and trusted publication to the smoke overlay |

## Resume

Fetch `origin`, inspect all GitHub issues and PRs and run `git worktree list`. Compare every head and parent to GitHub before pushing or changing a PR base. Reuse existing owner branches. When a parent merges, check whether it was squash-merged and preserve child-only commits before retargeting. The CLI uses `forest/preview-base` at `b905a07b2e54edbeebc76baa21de45efe42793ce`. That commit combines only the exact heads of #15, #16 and #17 above. Its conflict resolution combines module dependencies and source attribution. It carries no issue ownership or merge proposal. The CLI PR can use that base to show only its own changes. Once the three prerequisite PRs have landed, verify the actual merged trees, transplant the CLI-only commits to `main`, update the CLI PR base and rerun integrated checks.

The three sibling PRs start from `0b152ab7b0fdfec3ad596b0e739a87e9313ccda6` of #14. Later forest checkpoints on #14 are documentation updates. Git HTTPS push has no configured credentials in the current workspace. The GitHub connector can publish commits with an identical tree, then `git fetch` and `git diff --exit-code` can verify and align the local worktree. The preview ran `go test -race ./...` and `go vet ./...` with all three library branches combined. GitHub reported no check runs for #14 and #15 at the inspected heads. Portage installation and remote smoke publication remain unverified.

## Compatibility checkpoint

The fork has 18 production Go files and 5,257 lines in `internal/pipe/gentoo`, excluding templates and tests. The preview includes 23 production Go files and about 6,300 lines across the configuration, typed program, renderer, overlay reconciliation and release adapter. That count includes validation and GitHub release transport added for standalone use. It measures the new code surface and does not establish a source-line retention fraction or a future upstream adapter size.

PR #14 carries the extracted config types and the fork YAML fixture. PR #15 adapts destination descriptors, condition and state IR, binary claims, rendering, and the 13 upstream ebuild goldens. PR #16 adapts version ordering, retention, metadata preservation and Manifest construction. PR #17 handles already published assets and GoReleaser metadata instead of accessing GoReleaser's build artifact registry. Git and PR publication remain work for #6. Upstream GoReleaser remains deferred, including any estimate of the adapter diff until the joined API is stable.
