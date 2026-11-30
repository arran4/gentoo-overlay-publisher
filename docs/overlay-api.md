# Overlay planning API

`overlay.Plan` takes a resolved Gentoo policy, a snapshot at a single revision, and a candidate containing an ebuild, verified distfile hashes, auxiliary files and optional cache content. A caller can supply an ebuild from any renderer. The planner reads from the snapshot and returns ordered package edits. Use `ChangeSet.Validate` against a fresh snapshot before applying those edits.

Snapshot readers must distinguish missing files from incomplete reads. For a thick Manifest, provide all retained package files, including nested auxiliary files. For a thin Manifest, provide the current DIST records and verified digests for the candidate's distfiles. An explicit hash policy must include the algorithms required by `metadata/layout.conf`. Retained DIST records must already have valid required digests. When an incoming distfile reuses a name, matching size and at least one validated common digest establish compatibility.

The planner retains metadata it does not manage and preserves bytes when policy makes no semantic update. Revision comparison ignores the known generator header and compares install content and incoming auxiliary bytes. Retention ranks the candidate together with prior versions, keeping a newer release when backfilling an older one.

Retention can prune a DIST record after removing its last proven ebuild reference. The planner reads static archive aliases from publisher-generated and legacy GoReleaser ebuilds without evaluating the shell. If any package ebuild uses an eclass, a dynamic source list, or another unrecognized form, the planner keeps records whose references it cannot prove. Library callers can supply complete verified references in `DistfileOwners` for individual distfiles.
