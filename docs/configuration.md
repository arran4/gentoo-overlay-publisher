# Gentoo configuration reference

Configure `gentoo_overlays` in your GoReleaser file, or put the same entries in `.gentoo-overlay-publisher.yaml` with a top-level `version: 1`. A separate publisher file is optional.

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

## Discovery and precedence

The publisher reads GoReleaser configuration at the verified release commit. Select `auto` for `.goreleaser.yaml` or `.goreleaser.yml`, `none` to skip it, or a file path relative to that commit. If both default names exist, specify one.

Explicit inputs take precedence over standalone publisher YAML, followed by the tagged GoReleaser stanza and defaults. Entries combine by `id` or matching package destination. Assign distinct IDs when configuring multiple packages. An omitted field inherits its value. A supplied list replaces the earlier list. Use `[]` for an empty list or `null` to clear the previous value and use the field's default when one applies.

A new package can use the verified project name and the default `app-misc` category. Set its Gentoo `license` explicitly. An existing entry with `bindir: /opt/bin` keeps that directory when a higher layer changes only the description. Conflicting entry identities are errors. Select a unique `id` instead of relying on an ambiguous match. Policy values cannot override the verified release tag, archive digest, or member paths.

## Entry fields

| Area | Fields |
| --- | --- |
| Package and archive selection | `id`, `ids`, `name`, `category`, `overlay_path`, `type`, `bin` |
| Ebuild metadata | `license`, `homepage`, `description`, `keywords`, `useflags`, `eclasses` |
| Package metadata | `maintainers`, `bugs_to`, `upstream`, `long_description` |
| Installation | `bindir`, typed helpers, `files`, `skip_files_validation`, `extra_install` |
| Version policy | `version_representation`, `conflict_resolution`, `keep_versions`, `version_retention_strategy` |
| Repository behavior | `manifest_hashes`, `thin_manifests`, `meta_cache` |
| Publication | `repository`, `commit_author`, `commit_msg_template`, `skip_upload` |

The default `id` is `default`. Use `ids` to select named GoReleaser archive groups. Package names receive a `-bin` suffix unless already suffixed. `overlay_path` is relative to the overlay repository. `type` defaults to `bin`, and an explicitly supplied `bin` must be true. The default binary install directory is `/usr/bin`.

Use `gentoo-version` for version representation. The default `Revision` conflict policy increments a revision when package output changes. `Fail` and `Overwrite` are explicit alternatives. `keep_versions: 0` disables retention; positive values require `keep_latest` or `keep_prereleases`.

`keywords` accepts a list or a string. `useflags` takes `flag` and `description` values. Define `maintainers` with `name`, `email`, and `type` of `person` or `project`. `upstream` accepts `bugs_to`, `doc` and `remote_ids` entries with `type` and `id`. Explicit Manifest and cache policy must be compatible with the overlay being updated.

## Installation helpers

| Effect | Helpers |
| --- | --- |
| Executables and directories | `dobin`, `dosbin`, `doexe`, `dodir` |
| Configuration and environment | `doconfd`, `doenvd`, `doins` |
| Documentation and headers | `dodoc`, `doman`, `doheader` |
| Init scripts, units and symlinks | `doinitd`, `systemd`, `dosym` |

`dodir` takes a list of directory paths. The other helpers accept a source string or an item with `src` and optional archive `src_id`, destination `dst`, architecture list `archs`, and USE conditions `use`. A destination can rename the installed member where the helper supports a rename. Use `!flag` as a quoted YAML string to negate a USE condition.

A rule that explicitly installs an executable with `src_id` suppresses automatic installation of that executable on the same architecture. Other executables and architectures still receive their corresponding rules. Use the archive ID `default` for a conventional GoReleaser archive group.

For documentation, `dst` is relative to the package documentation root and defaults to the source basename. For example:

```yaml
dodoc:
  - README.md
  - src_id: default
    src: examples/gocdmrc
    dst: examples/gocdmrc.example
```

The original literal string form and the typed mapping can coexist in the same list. The planner uses native `docinto` and `newdoc` for the subdirectory and rename, and returns to the root for ordinary documentation.

For manpages, specify a source filename with its manual section or a renamed destination ending in the desired section (e.g. `tool.1`). Gentoo chooses the installed section and locale from the filename using its native `doman` or `newman` helper. A literal string or typed mapping can coexist:

```yaml
doman:
  - tool.1
  - src_id: default
    src: manuals/guide.txt
    dst: tool-guide.5
    use: [man]
```

`files` accepts `glob` and optional `name_template` to add trusted files from the release source tree to the overlay package. `extra_install` adds trusted Bash to the generated ebuild, which runs during installation in Portage. The publisher does not execute it during planning.

Set `producer_name: GoReleaser` to use your program’s display name in the standard generated-file notice. The default name is Gentoo Overlay Publisher. Use `generated_notice` to replace the entire comment line, or set it to `""` to omit that line; this overrides the standard notice. Both values must be single-line text. The producer display name and notice do not establish package ownership, Git identity, or authentication. A caller using custom or omitted notices should supply verified distfile ownership when applying retention.

## Repository and credentials

Use `repository.owner`, `repository.name` and optional `repository.branch` to select the review destination. Set `repository.pull_request.base.owner`, `name` and `branch` for a different base. The pull request must be enabled and defaults to draft. A compatible GitHub URL can also be supplied as `repository.git.url`.

Set a commit author with `commit_author.name` and `commit_author.email`, and a commit message with `commit_msg_template`. Supported scalar placeholders are `{{ .ProjectName }}`, `{{ .Tag }}`, `{{ .Version }}` and `{{ .GentooVersion }}`. Custom templates, Git signing commands and SSH commands require a different workflow. Runtime credentials belong in Action secrets or CLI environment variables. Inline repository tokens and private keys are rejected. Set `skip_upload: true` to skip publication, or `skip_upload: auto` to skip prerelease publication.

See the [configuration API](configuration-api.md) for in-memory inputs and provenance.

### Binary package metadata

Optional `slot` (default `0`), `restrict` (omitted by default; an explicit empty string clears it), `build_dependencies` (BDEPEND), `compile_dependencies` (DEPEND) and `runtime_dependencies` (RDEPEND) accept single-line Gentoo expressions. They are included in generated ebuilds and static metadata cache. Binary recipes explicitly skip configure and compile, even if a released archive contains a Makefile.
