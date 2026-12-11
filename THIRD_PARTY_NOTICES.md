# Third-party source attribution

The Gentoo Overlay Publisher project is licensed under the [MIT License](LICENSE.md), matching [GoReleaser](https://github.com/goreleaser/goreleaser/blob/main/LICENSE.md).

The implementation plan includes adapting Gentoo-related code and regression tests originally developed in [arran4/goreleaser PR #37](https://github.com/arran4/goreleaser/pull/37), a fork of GoReleaser. The repository's root MIT license retains the upstream copyright notice for applicable portions. The configuration model in `config/model.go` adapts the Gentoo, install item, repository, commit and package-file definitions in `pkg/config/config.go`. The example in `config/testdata/fork-example.yaml` reproduces the Gentoo YAML from `www/content/customization/publish/gentoo.md`; the GoReleaser documentation includes repository and author snippets at render time. The ebuild IR, rendering, and regression fixtures under `ebuild/` adapt code and tests in `internal/pipe/gentoo`. The GoReleaser adapter in `internal/adapters/goreleaser` refers to `internal/pipe/gentoo/release.go`, `internal/pipe/archive/archive.go`, `internal/pipe/metadata/metadata.go` and `internal/artifact/artifact.go` for archive and metadata contracts. These files use [the pinned fork commit](https://github.com/arran4/goreleaser/tree/57e854f065bebb65a63654ec453080fed7a015d2).

When code or substantial documentation is ported, preserve any original file-level copyright/license headers and update this notice with the relevant provenance, contributors and applicable third-party notices. A compatible MIT license does not authorize removal of the original MIT copyright and permission notice.

This project should not embed GoReleaser's internal Go packages in its importable core.
