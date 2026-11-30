# Overlay planning API

`overlay.Plan` takes a resolved Gentoo policy, a snapshot at a single revision, and a candidate containing an ebuild, verified distfile hashes, auxiliary files and optional cache content. A caller can supply an ebuild from any renderer. The planner reads from the snapshot and returns ordered package edits. Use `ChangeSet.Validate` against a fresh snapshot before applying those edits.

Planning rejects an edit when the file would also have to be a directory for a retained or proposed path. This checks paths represented in the snapshot and applies to thin and thick Manifests. Stale-plan validation binds both the file contents and the distfile ownership evidence to the plan.

Snapshot readers must distinguish missing files from incomplete reads. For a thick Manifest, provide all retained package files, including nested auxiliary files. For a thin Manifest, provide the current DIST records and verified digests for the candidate's distfiles. An explicit hash policy must include the algorithms required by `metadata/layout.conf`. New DIST records carry the configured algorithms. When reusing a matching DIST record, the planner preserves its existing digests and checks every available overlap for conflicts. Retained DIST records must already have valid required digests. When an incoming distfile reuses a name, matching size and at least one validated common digest establish compatibility.

Thick Manifest generation hashes visible top-level ebuilds and eligible top-level miscellaneous files, plus eligible auxiliary files at any depth under `files/`. Files excluded by Portage, such as hidden files, legacy auxiliary digest files and nested files outside `files/`, stay in the package tree. A visible top-level `.ebuild` whose filename cannot identify a version of the selected package causes planning to fail.

The planner retains metadata it does not manage and preserves bytes when policy makes no semantic update. Revision comparison ignores the known generator header and compares install content and incoming auxiliary bytes. Retention ranks the candidate together with prior versions, keeping a newer release when backfilling an older one.

Metadata edits target unqualified Gentoo elements and attributes. Namespaced extensions, document comments, processing instructions and whitespace in existing inline content are preserved when editing other fields.

Configured USE descriptions update unrestricted flags in the default USE block. The editor reuses an explicit English block when there is no unlabelled block. Translated descriptions, version-restricted flags and maintainers retain their scope and content. Configured maintainer updates apply to unrestricted entries.

The planner rejects a snapshot containing two ebuilds for the same package that compare equal under Gentoo version rules. With `conflict_resolution: Overwrite`, a candidate whose version compares equal to a differently named ebuild replaces that file using the candidate's spelling. Its old cache entry is removed, and its Manifest records follow the same verified ownership rules as other removed ebuilds.

Version ordering and revision planning use the full decimal values of numeric components, suffixes and revisions. The `version.Version.Revision` accessor saturates at `math.MaxInt`. Use `WithNextRevision` to advance the full revision while keeping the candidate's base version spelling.

The `meta_cache` policy and repository layout control writes of new cache content. When ebuild bytes change without a replacement cache, the planner removes the affected version's previous cache entry. Retention removes the cache entry that belongs to each removed ebuild. Cache entries for unchanged, retained versions are preserved.

Retention and overwrite can prune a DIST record after superseding its last proven ebuild reference. The planner reads static archive aliases from publisher-generated and legacy GoReleaser ebuilds without evaluating the shell. An unrecognized candidate preserves prior DIST records. An eclass, dynamic source list or another unrecognized form in a retained ebuild can limit pruning. An unrecognized ebuild being removed leaves its unattributed DIST entries in place, while the planner can still prune records proven obsolete through other ebuilds. Library callers can supply complete verified snapshot references in `DistfileOwners` for individual distfiles.
