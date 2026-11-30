# Gentoo Overlay Publisher

Generate Gentoo ebuilds for binaries already published by GoReleaser. The publisher uses the existing release archives and proposes an overlay update through a pull request. Portage fetches the original archives when installing the package.

The Go library and configuration are under review. Use a reviewed commit for development testing.

- [Configuration reference](docs/configuration.md)
- [Configuration API](docs/configuration-api.md)
- [Go package overview](docs/architecture.md)
- [GitHub Pages](https://arran4.github.io/gentoo-overlay-publisher/)

[MIT license](LICENSE.md) · [Source attribution](THIRD_PARTY_NOTICES.md)
