# Gentoo Overlay Publisher

Generate Gentoo ebuilds for binaries already published by GoReleaser. The publisher validates the release and proposes the ebuild, Manifest, metadata and required package files in an overlay pull request. Portage downloads the original release archives when installing the package.

- [GitHub Action](action.md) shows how to invoke the publisher after a published release or GoReleaser step.
- [Command line](cli.md) covers publishing, inspecting a plan and applying changes to a local overlay.
- [Gentoo configuration reference](configuration.md) lists the GoReleaser-compatible YAML fields and install helpers.
- [Release discovery](release-adapter.md) explains tags, archive discovery and checksums.
- [Go package overview](architecture.md) introduces the typed configuration, rendering and overlay planning APIs.

The implementation is under review. Use a reviewed commit for development testing.
