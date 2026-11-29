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
| #3 | Pending | `forest/ebuild-ir-3` | `forest/config-2-12` | `.git/forest-worktrees/ebuild-ir-3` | #14 | Planned | Port typed operations and source goldens |
| #4 | Pending | `forest/overlay-4` | `forest/config-2-12` | `.git/forest-worktrees/overlay-4` | #14 | Planned | Reconcile typed candidates independently of the IR |
| #5, #13 | Pending | `forest/goreleaser-5-13` | `forest/config-2-12` | `.git/forest-worktrees/goreleaser-5-13` | #14 | Planned | Resolve release identity and normalized archive evidence |
| #6 | Pending | `forest/cli-6` | `main` after three siblings merge | `.git/forest-worktrees/cli-6` | #3, #4, #5, #13 | Planned | Join generation, planning and Git/PR publication |
| #7 | Pending | `forest/action-7` | `forest/cli-6` | `.git/forest-worktrees/action-7` | #6 | Planned | Invoke the shared CLI in both release workflow modes |
| #8 | Pending | `forest/smoke-8` | `forest/action-7` | `.git/forest-worktrees/smoke-8` | #7 | Planned | Real Portage validation and trusted publication to the smoke overlay |

## Resume

Fetch `origin`, inspect all GitHub issues and PRs and run `git worktree list`. Compare every head and parent to GitHub before pushing or changing a PR base. Reuse existing owner branches. When a parent merges, check whether it was squash-merged and preserve child-only commits before retargeting. The CLI waits for all three independent prerequisites to land on `main`.

The foundation is in Draft PR #14. The next independent branches start from the verified #14 head. Git HTTPS push has no configured credentials in the current workspace. The GitHub connector can publish commits with an identical tree, then `git fetch` and `git diff --exit-code` can verify and align the local worktree. No implementation CI, Portage installation, or remote smoke publication has run.
