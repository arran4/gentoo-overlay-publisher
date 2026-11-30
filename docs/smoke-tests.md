# Smoke verification

Run `bash .github/scripts/portage-smoke.sh` on an amd64 Linux host with Go, Git, jq, curl and Docker. It checks the public header v0.0.6 release against the tagged configuration and the existing smoke overlay baseline. It exercises release-event, matching GoReleaser dist and explicit historical discovery with local plans, then checks local apply, no-op, three DIST records and an amd64 Portage install. The Docker images are pinned official Gentoo stage3 and Portage snapshots.

The ordinary verification workflow has read-only permissions and runs the Go suite and the public Gentoo smoke. Live PR publication uses a separate manual workflow restricted to the publisher's `main` branch. Its `overlay-smoke` environment needs a `SMOKE_OVERLAY_TOKEN` scoped to contents and pull request writes on `arran4/gentoo-overlay-publisher-smoke-overlay`. The workflow repeats the Action call, checks the two runs resolve the same open PR, and verifies the smoke overlay's default branch did not move.

The trusted workflow uses the designated smoke overlay. Its review branch and PR are left available for inspection. Real publication is verified only by a successful trusted run with a recorded PR and no-op.

The integrated Go regression suite compares metadata XML with the original fork's `TestHandleGentooMetadata.golden` at the extraction reference recorded in the implementation forest. The test supplies the literal values produced by the fork's sample template.
