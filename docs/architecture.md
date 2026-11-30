# Go package overview

Use the reusable packages to generate ebuilds or reconcile an overlay from already published release data. The Go module contains provider-neutral configuration, release, rendering and planning packages.

| Package | Use it to |
| --- | --- |
| `config` | Parse Gentoo YAML, build typed inputs, and resolve policy with field-level provenance |
| `release` | Describe the verified immutable release and archives |
| `ebuild/ir` | Build a typed installation program with operations, destination state, architecture predicates and USE conditions |
| `ebuild/render` | Render ebuild and metadata cache data |
| `overlay` | Calculate deterministic package changes from an overlay snapshot and a candidate |

For configuration entry points and an in-memory example, see the [configuration API](configuration-api.md). For YAML fields and override behavior, see the [configuration reference](configuration.md).

The generator and planner operate on typed inputs. The caller verifies release evidence, reads the target overlay and applies the planned changes. You can use the public packages without GitHub credentials or a GoReleaser installation.
