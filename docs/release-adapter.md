# GoReleaser release discovery

The adapter reads GoReleaser-produced releases already published to GitHub. The selected tag must identify a published GitHub Release and a Git commit in the producer repository. Select a tag explicitly to target a historical release. Otherwise the adapter tries a published release event, GoReleaser metadata, trusted tag environment, and an exact tag at the producer checkout. Opt-in latest lookup emits a warning and uses GitHub's latest stable release by default. If prerelease inclusion is also enabled, the adapter checks the full release list and chooses by publication time. Drafts and unpublished entries are excluded.

For automatic release-event selection, the payload must identify the workflow repository. When GitHub provides the workflow ref and commit, the ref must match the payload's tag and the commit must match the published tag's current peeled commit. A tag moved after the event will stop publication. See [GitHub's release event reference](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#release).

When GitHub rate-limits release or tagged configuration reads, retry after the limit resets. For authenticated source reads, set `GENTOO_SOURCE_TOKEN` in the CLI or `source-token` in the Action. The source token needs read access to the producer repository. Authentication and permission errors identify which source read failed.

Tagged GoReleaser configuration may provide archive and binary names. The adapter supports the default Linux archive name, simple release placeholders, and tar, tar.gz, tar.xz and ZIP formats. `wrap_in_directory: true` uses the archive name without its extension. A template can supply a literal wrapper directory, and the GoReleaser artifact index records that directory in `WrappedIn`. The adapter checks archive type, paths, members and executable architecture. Bare binary assets and Linux package formats are outside this adapter's archive selection.

The adapter verifies GitHub's SHA256 asset digest when available. For releases without that digest, it can verify the published GoReleaser checksum list or the per-asset checksum files from `checksum.split`. The fallback accepts SHA256, SHA512 and BLAKE2b. It recognizes the standard GoReleaser filenames and accepts a tagged `checksum.name_template` with a literal name or the `.ProjectName`, `.Version` and `.Tag` placeholders. Split checksum filenames also support `.ArtifactName` and `.Algorithm`.

Archive selection combines `archives.ids` with legacy `archives.builds`, and `formats` with legacy `format`. The first applicable Linux format override supplies the format list. An omitted GoReleaser build ID defaults to the project name. Explicit Go `builds.targets` determine platform coverage when supplied, including targets with architecture suffixes and the GoReleaser first-class target aliases. Builds with a literal `skip: true` are excluded. Templated skip rules require binary names in matching dist metadata. The adapter checks those names against the tagged build hints and the published archive.

For packages using GoReleaser's Go build matrix, `builds.ignore` excludes matching Linux targets by OS, architecture and Go CPU variant. An explicit `builds.targets` list bypasses the matrix and its exclusions. When an archive name proves a variant, such as baseline `amd64` or `armv7` under the default naming convention, the adapter uses that variant to match the build. GOARM exclusions match the full setting, including a float ABI suffix when present.

For 32-bit Linux ARM, the adapter recognizes the default `linux_armv5`, `linux_armv6` and `linux_armv7` asset names. `.Arm` in a supported wrapper or binary template uses the version established by the asset name or corroborated index metadata. If both declare a version, they must agree. A package can select one ARM archive per archive ID because the Gentoo keyword is `arm` for all three versions.

`strip_binary_directory: true` places the executable at the root of the archive or inside its wrapper, using the basename of the build's binary path. The artifact index records the original binary path. When the relevant tagged archive configuration is unavailable, the original path and stripped path are both candidates. If both contain a matching executable, supply the tagged configuration to resolve the ambiguity.

When local GoReleaser evidence is used, `metadata.json` supplies tag, version and commit. `artifacts.json` provides archive IDs and member hints. Each selected local archive must match the public download byte for byte by size and SHA256. Relative index paths resolve from the producer working directory and must stay inside the chosen dist directory. The same check applies when the caller supplies an absolute dist directory. When the tagged naming rules independently identify the selected public Linux archives, the index must account for all of them with matching architecture, configured archive IDs and declared wrappers. Indexed binary names must agree with tagged build hints after applying the archive's directory policy. If the index omits binary names, the adapter uses the verified tagged hints when available. Explicit historical selection can fall back to the public assets and ignore unrelated local evidence. An explicit GoReleaser-artifacts selection requires matching local evidence.

Run the optional public fixture check with:

```sh
GENTOO_PUBLISHER_TEST_PUBLIC_RELEASE=1 go test ./internal/adapters/goreleaser -run '^TestPublishedHeaderFixture$' -v
```

It verifies the published `arran4/header` v0.0.6 Linux archives and tagged configuration. This check covers downloads, digests and archive members.
