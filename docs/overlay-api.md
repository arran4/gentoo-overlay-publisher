# Overlay planning API

`overlay.Plan` takes a resolved Gentoo policy, a snapshot at a single revision, and a candidate containing an ebuild, verified distfile hashes, auxiliary files and optional cache content. A caller can supply an ebuild from any renderer. The planner reads from the snapshot and returns ordered package edits. Use `ChangeSet.Validate` against a fresh snapshot before applying those edits.

Snapshot readers must distinguish missing files from incomplete reads. For a thick Manifest, provide all retained package files, including nested auxiliary files. For a thin Manifest, provide the current DIST records and verified digests for the candidate's distfiles. When an incoming distfile reuses a name, matching size and at least one validated common digest establish compatibility.

The planner retains metadata it does not manage and preserves bytes when policy makes no semantic update. Revision comparison ignores the known generator header and compares install content and incoming auxiliary bytes. Retention ranks the candidate together with prior versions, keeping a newer release when backfilling an older one.

Provide complete verified references in `DistfileOwners` when a distfile is known to be referenced exclusively by particular ebuild filenames. Removing the last proven reference can prune that DIST record. When complete reference evidence is missing, keep the record.
