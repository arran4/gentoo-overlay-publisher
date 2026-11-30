package overlay

import (
	"bytes"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/stretchr/testify/require"
)

const dir = "app-misc/foo-bin"

func preferences() config.Resolved {
	return config.Resolved{GentooOverlay: config.GentooOverlay{
		Name: "foo", Category: "app-misc",
		ReconcilePolicy: config.ReconcilePolicy{ManifestHashes: []string{"SHA256"}},
	}}
}

func releaseCandidate(t *testing.T, pv string) Candidate {
	t.Helper()
	name := "foo-" + pv + ".tar.gz"
	record, err := manifest.NewManifestHasher([]string{"SHA256"}).
		HashReader("DIST", name, 4, strings.NewReader("data"))
	require.NoError(t, err)
	return Candidate{Version: pv, Ebuild: []byte("EAPI=8\n"), Distfiles: []manifest.ManifestRecord{record}}
}

func applySnapshot(s Snapshot, plan ChangeSet) Snapshot {
	s.Files = maps.Clone(s.Files)
	for _, edit := range plan.Edits {
		if edit.Delete {
			delete(s.Files, edit.Path)
			continue
		}
		s.Files[edit.Path] = edit.Data
	}
	return s
}

func editPaths(plan ChangeSet) []string {
	out := make([]string, 0, len(plan.Edits))
	for _, edit := range plan.Edits {
		out = append(out, edit.Path)
	}
	return out
}

func TestPlanRejectsFileAndDirectoryConflicts(t *testing.T) {
	for _, tc := range []struct {
		name          string
		existing      []string
		auxiliary     []string
		first, second string
		cache         bool
	}{
		{name: "two candidate files", auxiliary: []string{"guide", "guide/setup"},
			first: dir + "/files/guide", second: dir + "/files/guide/setup"},
		{name: "retained regular file blocks new subpath", existing: []string{dir + "/files/guide"}, auxiliary: []string{"guide/setup"},
			first: dir + "/files/guide", second: dir + "/files/guide/setup"},
		{name: "retained subpath blocks new regular file", existing: []string{dir + "/files/guide-notes", dir + "/files/guide/setup"}, auxiliary: []string{"guide"},
			first: dir + "/files/guide", second: dir + "/files/guide/setup"},
		{name: "regular file occupies package files directory", existing: []string{dir + "/files"}, auxiliary: []string{"patch"},
			first: dir + "/files", second: dir + "/files/patch"},
		{name: "directory occupies generated Manifest", existing: []string{dir + "/Manifest/retained"},
			first: dir + "/Manifest", second: dir + "/Manifest/retained"},
		{name: "directory occupies generated cache entry", existing: []string{"metadata/md5-cache/app-misc/foo-bin-1.0/retained"}, cache: true,
			first: "metadata/md5-cache/app-misc/foo-bin-1.0", second: "metadata/md5-cache/app-misc/foo-bin-1.0/retained"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, thin := range []bool{false, true} {
				policy := preferences()
				policy.ThinManifests, policy.MetaCache = &thin, tc.cache
				snapshot := Snapshot{Revision: "base", Complete: true, Files: make(map[string][]byte)}
				for _, filename := range tc.existing {
					snapshot.Files[filename] = []byte("retained")
				}
				candidate := releaseCandidate(t, "1.0")
				candidate.Auxiliary = make(map[string][]byte)
				for _, filename := range tc.auxiliary {
					candidate.Auxiliary[filename] = []byte("staged")
				}
				candidate.MetaCache = []byte("cache")
				plan, err := Plan(policy, snapshot, candidate)
				require.ErrorContains(t, err, "overlay file and directory conflict", "thin=%t", thin)
				require.ErrorContains(t, err, tc.first)
				require.ErrorContains(t, err, tc.second)
				require.Empty(t, plan.Edits)
			}
		})
	}
}

func TestPlanAllowsFilesWithSharedNamePrefixes(t *testing.T) {
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		dir + "/files/guide":         []byte("old guide"),
		dir + "/files/guide-notes/a": []byte("retained notes"),
	}}
	candidate := releaseCandidate(t, "1.0")
	candidate.Auxiliary = map[string][]byte{"guide": []byte("updated guide")}
	plan, err := Plan(preferences(), snapshot, candidate)
	require.NoError(t, err)
	updated := applySnapshot(snapshot, plan)
	require.Equal(t, []byte("updated guide"), updated.Files[dir+"/files/guide"])
	require.Equal(t, []byte("retained notes"), updated.Files[dir+"/files/guide-notes/a"])
	rerun, err := Plan(preferences(), updated, candidate)
	require.NoError(t, err)
	require.Empty(t, rerun.Edits)
}

func TestAuxiliaryUpdatesPreserveRetainedEbuildInputs(t *testing.T) {
	const older = dir + "/foo-bin-1.0.ebuild"
	const auxiliary = dir + "/files/units/config"
	for _, tc := range []struct {
		name, command, incoming, wantError string
		prune                              bool
	}{
		{"retained literal reference", `newins "${FILESDIR}/units/config" renamed`, "units/config", "uses auxiliary file", false},
		{"retained directory reference", `doins -r "$FILESDIR"/units`, "units/config", "uses auxiliary file", false},
		{"retained dynamic reference", `doins "${FILESDIR}/units/${MY_CONFIG}"`, "units/config", "cannot verify", false},
		{"retained custom install", `source special-install.sh`, "units/config", "cannot verify", false},
		{"retained eclass", "inherit example\n", "units/config", "cannot verify", false},
		{"retained glob", `doins "${FILESDIR}"/units/*`, "units/config", "auxiliary file", false},
		{"retained partial glob", `doins "${FILESDIR}/units/conf"*`, "units/config", "auxiliary file", false},
		{"retained brace expansion", `doins "${FILESDIR}"/units/{config,other}`, "units/config", "auxiliary file", false},
		{"retained dotdot path", `doins "${FILESDIR}/units/../units/config"`, "units/config", "auxiliary file", false},
		{"retained indirect directory", "d=\"${FILESDIR}\"\n  doins \"${d}/units/config\"", "units/config", "auxiliary file", false},
		{"retained parameter expansion", `doins "${FILESDIR%/}/units/config"`, "units/config", "auxiliary file", false},
		{"retained ebuild directory", `doins "${EBUILD%/*}/files/units/config"`, "units/config", "auxiliary file", false},
		{"retained sourced shell", `. "${FILESDIR}/install.sh"`, "units/config", "auxiliary file", false},
		{"retained eval", `eval "${CMD}"`, "units/config", "auxiliary file", false},
		{"retained command chain", `einfo ok && source helper.sh`, "units/config", "auxiliary file", false},
		{"retained continued line", "doins \\\n    \"${FILESDIR}/units/config\"", "units/config", "auxiliary file", false},
		{"unrelated glob", `doins "${FILESDIR}"/other/*`, "units/config", "", false},
		{"unrelated partial glob", `doins "${FILESDIR}/units/other"*`, "units/config", "", false},
		{"commented reference", "# source helper.sh", "units/config", "", false},
		{"unrelated static reference", `doins "${FILESDIR}/other/config"`, "units/config", "", false},
		{"release-specific auxiliary path", `doins "${FILESDIR}/units/config"`, "units/config-2.0", "", false},
		{"owning ebuild pruned", `doins "${FILESDIR}/units/config"`, "units/config", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := preferences()
			if tc.prune {
				policy.KeepVersions = 1
				policy.VersionRetentionStrategy = config.VersionRetentionStrategyKeepLatest
			}
			oldContents := "EAPI=8\nsrc_install() {\n  " + tc.command + "\n}\n"
			if tc.name == "retained eclass" {
				oldContents = "EAPI=8\n" + tc.command
			}
			s := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
				older: []byte(oldContents), auxiliary: []byte("old"),
			}}
			candidate := releaseCandidate(t, "2.0")
			candidate.Auxiliary = map[string][]byte{tc.incoming: []byte("new")}
			plan, err := Plan(policy, s, candidate)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.ErrorContains(t, err, "foo-bin-1.0.ebuild")
				require.ErrorContains(t, err, "units/config")
				require.Empty(t, plan.Edits)
				require.Equal(t, []byte("old"), s.Files[auxiliary])
				return
			}
			require.NoError(t, err)
			updated := applySnapshot(s, plan)
			require.Equal(t, []byte("new"), updated.Files[dir+"/files/"+tc.incoming])
			if tc.prune {
				require.NotContains(t, updated.Files, older)
			} else {
				require.Equal(t, s.Files[older], updated.Files[older])
			}
			if tc.incoming != "units/config" {
				require.Equal(t, []byte("old"), updated.Files[auxiliary])
			}
			rerun, err := Plan(policy, updated, candidate)
			require.NoError(t, err)
			require.Empty(t, rerun.Edits)
		})
	}
}

func TestChangeSetValidationSeparatesFilesFromOwnershipEvidence(t *testing.T) {
	const name = "foo-1.0.tar.gz"
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{name: nil}}
	plan, err := Plan(preferences(), snapshot, releaseCandidate(t, "1.0"))
	require.NoError(t, err)
	require.NoError(t, plan.Validate(snapshot))

	changed := Snapshot{Revision: snapshot.Revision, Complete: true, DistfileOwners: map[string][]string{name: {}}}
	require.ErrorContains(t, plan.Validate(changed), "overlay snapshot changed")
}

func TestOverlayThickReconcileAndRevisionStability(t *testing.T) {
	policy := preferences()
	policy.MetaCache = true
	policy.Maintainers = []config.Maintainer{{Email: "team@example.org", Type: "project"}}
	prior := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata>
  <upstream><extra key="keep">Unknown text</extra></upstream>
  <use><flag name="demo">Existing description</flag></use>
</pkgmetadata>
`)
	s := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		"other/pkg/Manifest": []byte("unrelated"), dir + "/metadata.xml": prior,
		dir + "/files/nested/existing.patch": []byte("unowned"),
		dir + "/foo-bin-0.1.ebuild":          []byte("EAPI=8\n"),
	}}
	candidate := releaseCandidate(t, "1.0")
	candidate.Ebuild = []byte("# This file was generated by GoReleaser. DO NOT EDIT.\nEAPI=8\n")
	candidate.Auxiliary = map[string][]byte{"nested/demo.conf": []byte("config")}
	candidate.MetaCache = []byte("oldcache")
	plan, err := Plan(policy, s, candidate)
	require.NoError(t, err)
	require.NoError(t, plan.Validate(s))
	require.Equal(t, []string{
		dir + "/Manifest", dir + "/files/nested/demo.conf", dir + "/foo-bin-1.0.ebuild",
		dir + "/metadata.xml", "metadata/md5-cache/app-misc/foo-bin-1.0",
	}, editPaths(plan))
	s = applySnapshot(s, plan)
	xml := string(s.Files[dir+"/metadata.xml"])
	require.Contains(t, xml, `<extra key="keep">Unknown text</extra>`)
	require.Contains(t, xml, "Existing description")
	require.Contains(t, xml, "team@example.org")
	records := string(s.Files[dir+"/Manifest"])
	for _, row := range []string{"DIST foo-1.0.tar.gz", "AUX nested/demo.conf", "AUX nested/existing.patch",
		"EBUILD foo-bin-0.1.ebuild", "EBUILD foo-bin-1.0.ebuild", "MISC metadata.xml"} {
		require.Contains(t, records, row)
	}

	candidate.Ebuild = []byte("# This file was generated by Gentoo Overlay Publisher. DO NOT EDIT.\nEAPI=8\n")
	candidate.MetaCache = []byte("newcache")
	rerun, err := Plan(policy, s, candidate)
	require.NoError(t, err)
	require.Empty(t, rerun.Edits)
	candidate.Auxiliary["nested/demo.conf"] = []byte("changed")
	changed, err := Plan(policy, s, candidate)
	require.NoError(t, err)
	require.Equal(t, "1.0-r1", changed.Version)
	require.Contains(t, editPaths(changed), "metadata/md5-cache/app-misc/foo-bin-1.0-r1")
	require.ErrorContains(t, changed.Validate(applySnapshot(s, changed)), "snapshot changed")
	s = applySnapshot(s, changed)
	again, err := Plan(policy, s, candidate)
	require.NoError(t, err)
	require.Equal(t, "1.0-r1", again.Version)
	require.Empty(t, again.Edits)
	require.Equal(t, []byte("unrelated"), s.Files["other/pkg/Manifest"])
}

func TestOverlayRevisionAndRetentionUsePortageNumericRange(t *testing.T) {
	policy := preferences()
	policy.KeepVersions = 1
	policy.VersionRetentionStrategy = config.VersionRetentionStrategyKeepLatest
	previous := dir + "/foo-bin-1.2-r" + strings.Repeat("9", 25) + ".ebuild"
	current := "01.2-r1" + strings.Repeat("0", 25)
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		previous: []byte("EAPI=8\nDESCRIPTION=\"before\"\n"),
	}}
	incoming := releaseCandidate(t, "01.2")
	incoming.Ebuild = []byte("EAPI=8\nDESCRIPTION=\"after\"\n")
	plan, err := Plan(policy, snapshot, incoming)
	require.NoError(t, err)
	require.Equal(t, current, plan.Version)
	updated := applySnapshot(snapshot, plan)
	require.Contains(t, updated.Files, dir+"/foo-bin-"+current+".ebuild")
	require.NotContains(t, updated.Files, previous)
	rerun, err := Plan(policy, updated, incoming)
	require.NoError(t, err)
	require.Equal(t, current, rerun.Version)
	require.Empty(t, rerun.Edits)
}

func TestOverwriteReconcilesOnlyTheSelectedVersionCache(t *testing.T) {
	const selectedCache = "metadata/md5-cache/app-misc/foo-bin-1.0"
	const retainedCache = "metadata/md5-cache/app-misc/foo-bin-0.9"
	const neighboringCache = "metadata/md5-cache/app-misc/foo-bin-tools-1.0"
	for _, tc := range []struct {
		name, layout, cache, wantCache string
		generate, unchanged            bool
	}{
		{name: "overwrite without a replacement cache", generate: true},
		{name: "configuration suppresses new cache", cache: "generated"},
		{name: "layout suppresses new cache", layout: "cache-formats = ", cache: "generated", generate: true},
		{name: "cache replacement", cache: "generated", wantCache: "generated", generate: true},
		{name: "unchanged ebuild preserves its cache", wantCache: "previous", unchanged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := preferences()
			policy.ConflictResolution = config.ConflictResolutionOverwrite
			policy.MetaCache = tc.generate
			candidate := releaseCandidate(t, "1.0")
			candidate.Ebuild = []byte("EAPI=8\ninherit systemd\n")
			candidate.MetaCache = []byte(tc.cache)
			previous := []byte("EAPI=8\n")
			if tc.unchanged {
				previous = candidate.Ebuild
			}
			snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
				"metadata/layout.conf":      []byte(tc.layout),
				dir + "/foo-bin-1.0.ebuild": previous,
				dir + "/foo-bin-0.9.ebuild": []byte("EAPI=8\n"),
				selectedCache:               []byte("previous"),
				retainedCache:               []byte("retained"),
				neighboringCache:            []byte("unrelated"),
			}}
			changes, err := Plan(policy, snapshot, candidate)
			require.NoError(t, err)
			result := applySnapshot(snapshot, changes)
			if tc.wantCache == "" {
				require.NotContains(t, result.Files, selectedCache)
			} else {
				require.Equal(t, tc.wantCache, string(result.Files[selectedCache]))
			}
			require.Equal(t, "retained", string(result.Files[retainedCache]))
			require.Equal(t, "unrelated", string(result.Files[neighboringCache]))
			rerun, err := Plan(policy, result, candidate)
			require.NoError(t, err)
			require.Empty(t, rerun.Edits)
		})
	}
}

func TestOverwriteReplacesEquivalentVersionSpellings(t *testing.T) {
	for _, tc := range []struct{ existing, incoming string }{
		{"1.01", "1.010"},
		{"1.0_rc", "1.0_rc0"},
		{"1.0-r0", "1.0"},
	} {
		t.Run(tc.existing, func(t *testing.T) {
			policy := preferences()
			policy.ConflictResolution = config.ConflictResolutionOverwrite
			policy.MetaCache = true
			const cache = "metadata/md5-cache/app-misc/foo-bin-"
			oldName := "foo-bin-" + tc.existing + ".ebuild"
			newName := "foo-bin-" + tc.incoming + ".ebuild"
			old := releaseCandidate(t, "0.9")
			oldManifest := &manifest.Manifest{}
			oldManifest.ReplaceDist(old.Distfiles[0])
			snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
				dir + "/" + oldName:         old.Ebuild,
				dir + "/foo-bin-2.0.ebuild": []byte("EAPI=8\n"),
				dir + "/Manifest":           oldManifest.Render(),
				cache + tc.existing:         []byte("old cache"),
				cache + "2.0":               []byte("newer version cache"),
			}, DistfileOwners: map[string][]string{old.Distfiles[0].Name: {oldName}}}
			candidate := releaseCandidate(t, tc.incoming)
			candidate.Ebuild = []byte("EAPI=8\nDESCRIPTION=\"replacement\"\n")
			candidate.MetaCache = []byte("replacement cache")
			changes, err := Plan(policy, snapshot, candidate)
			require.NoError(t, err)
			require.Equal(t, tc.incoming, changes.Version)
			result := applySnapshot(snapshot, changes)
			_, oldEbuild := result.Files[dir+"/"+oldName]
			_, oldCache := result.Files[cache+tc.existing]
			require.False(t, oldEbuild, "the equivalent old ebuild should be replaced")
			require.False(t, oldCache, "the equivalent old cache should be replaced")
			require.Equal(t, candidate.Ebuild, result.Files[dir+"/"+newName])
			require.Equal(t, candidate.MetaCache, result.Files[cache+tc.incoming])
			require.Equal(t, []byte("newer version cache"), result.Files[cache+"2.0"])
			require.Contains(t, string(result.Files[dir+"/Manifest"]), "DIST "+candidate.Distfiles[0].Name)
			require.NotContains(t, string(result.Files[dir+"/Manifest"]), old.Distfiles[0].Name)
			rerun, err := Plan(policy, result, candidate)
			require.NoError(t, err)
			require.Empty(t, rerun.Edits)
		})
	}
}

func TestPlanRejectsExistingEquivalentVersions(t *testing.T) {
	policy := preferences()
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		dir + "/foo-bin-1.01.ebuild":  []byte("EAPI=8\n"),
		dir + "/foo-bin-1.010.ebuild": []byte("EAPI=8\n"),
	}}
	changes, err := Plan(policy, snapshot, releaseCandidate(t, "2.0"))
	require.ErrorContains(t, err, "equal Gentoo versions")
	require.ErrorContains(t, err, "foo-bin-1.01.ebuild")
	require.ErrorContains(t, err, "foo-bin-1.010.ebuild")
	require.Empty(t, changes.Edits)
}

func TestRetentionRemovesCacheWhenGenerationIsDisabled(t *testing.T) {
	for _, generate := range []bool{false, true} {
		policy := preferences()
		policy.KeepVersions = 1
		policy.VersionRetentionStrategy = config.VersionRetentionStrategyKeepLatest
		policy.MetaCache = generate
		snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
			"metadata/layout.conf":                          []byte("cache-formats = \n"),
			dir + "/foo-bin-1.0-r1.ebuild":                  []byte("EAPI=8\n"),
			"metadata/md5-cache/app-misc/foo-bin-1.0-r1":    []byte("removed version cache"),
			"metadata/md5-cache/app-misc/foo-bin-tools-1.0": []byte("unrelated"),
		}}
		changes, err := Plan(policy, snapshot, releaseCandidate(t, "2.0"))
		require.NoError(t, err)
		result := applySnapshot(snapshot, changes)
		require.NotContains(t, result.Files, dir+"/foo-bin-1.0-r1.ebuild")
		require.NotContains(t, result.Files, "metadata/md5-cache/app-misc/foo-bin-1.0-r1")
		require.Equal(t, "unrelated", string(result.Files["metadata/md5-cache/app-misc/foo-bin-tools-1.0"]))
	}
}

func TestOverlayRefusesUnsafePlans(t *testing.T) {
	candidate := releaseCandidate(t, "1.0")
	empty := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{}}
	for _, tc := range []struct {
		name  string
		edit  func(*config.Resolved, *Snapshot, *Candidate)
		error string
	}{
		{"incomplete", func(_ *config.Resolved, s *Snapshot, _ *Candidate) { s.Complete = false }, "complete overlay snapshot"},
		{"missing retained file", func(_ *config.Resolved, s *Snapshot, _ *Candidate) {
			s.Files[dir+"/Manifest"] = []byte("AUX patch 1 SHA256 old\n")
		}, "unavailable retained"},
		{"malformed XML", func(p *config.Resolved, s *Snapshot, _ *Candidate) {
			p.LongDescription = "update"
			s.Files[dir+"/metadata.xml"] = []byte("<pkgmetadata/><wrong/>")
		}, "exactly one"},
		{"unsupported digest", func(p *config.Resolved, _ *Snapshot, _ *Candidate) { p.ManifestHashes = []string{"MD5"} }, "unsupported manifest hash"},
		{"missing digest", func(p *config.Resolved, _ *Snapshot, _ *Candidate) { p.ManifestHashes = []string{"SHA512"} }, "missing or invalid verified SHA512 digest"},
		{"path traversal", func(p *config.Resolved, _ *Snapshot, _ *Candidate) { p.OverlayPath = "../../etc" }, "invalid overlay package destination"},
		{"distfile collision", func(_ *config.Resolved, s *Snapshot, c *Candidate) {
			other := c.Distfiles[0]
			other.Hashes = map[string]string{"SHA256": strings.Repeat("8", 64)}
			m := &manifest.Manifest{}
			m.ReplaceDist(other)
			s.Files[dir+"/Manifest"] = m.Render()
		}, "collides"},
		{"explicit conflict", func(p *config.Resolved, s *Snapshot, _ *Candidate) {
			p.ConflictResolution = config.ConflictResolutionFail
			s.Files[dir+"/foo-bin-1.0-r1.ebuild"] = []byte("EAPI=8\n")
		}, "Fail conflict policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, s, c := preferences(), empty, candidate
			s.Files = maps.Clone(s.Files)
			tc.edit(&p, &s, &c)
			plan, err := Plan(p, s, c)
			require.ErrorContains(t, err, tc.error)
			require.Empty(t, plan.Edits)
		})
	}
}

func TestOverlayRetentionPrunesOnlyProvenUnreferencedDistfiles(t *testing.T) {
	p := preferences()
	p.KeepVersions = 1
	p.VersionRetentionStrategy = config.VersionRetentionStrategyKeepLatest
	p.MetaCache = true
	old := releaseCandidate(t, "1.0")
	oldRecord := &manifest.Manifest{}
	oldRecord.ReplaceDist(old.Distfiles[0])
	files := map[string][]byte{
		"metadata/layout.conf":                       []byte("thin-manifests = true\ncache-formats = md5-dict\n"),
		dir + "/foo-bin-1.0-r1.ebuild":               old.Ebuild,
		dir + "/Manifest":                            oldRecord.Render(),
		"metadata/md5-cache/app-misc/foo-bin-1.0-r1": []byte("cache"),
	}
	s := Snapshot{Revision: "base", Complete: true, Files: files}
	c := releaseCandidate(t, "2.0")
	withoutEvidence, err := Plan(p, s, c)
	require.NoError(t, err)
	require.Contains(t, string(applySnapshot(s, withoutEvidence).Files[dir+"/Manifest"]), "DIST foo-1.0.tar.gz")
	s.DistfileOwners = map[string][]string{"foo-1.0.tar.gz": {"foo-bin-1.0-r1.ebuild"}}
	proven, err := Plan(p, s, c)
	require.NoError(t, err)
	output := applySnapshot(s, proven)
	require.NotContains(t, string(output.Files[dir+"/Manifest"]), "DIST foo-1.0.tar.gz")
	require.NotContains(t, output.Files, "metadata/md5-cache/app-misc/foo-bin-1.0-r1")
	require.NotContains(t, output.Files, dir+"/foo-bin-1.0-r1.ebuild")
	require.True(t, bytes.HasPrefix(output.Files[dir+"/Manifest"], []byte("DIST foo-2.0.tar.gz ")))
}

func TestSourceRetentionCases(t *testing.T) {
	for _, tc := range []struct {
		name, incoming string
		existing       []string
		delete         []string
		keep           int
		strategy       config.VersionRetentionStrategy
	}{
		{"older backfill", "1.0", []string{"2.0"}, nil, 1, config.VersionRetentionStrategyKeepLatest},
		{"newer incoming", "2.0", []string{"1.0"}, []string{"1.0"}, 1, config.VersionRetentionStrategyKeepLatest},
		{"latest N", "2.5", []string{"1.0", "2.0", "3.0"}, []string{"1.0", "2.0"}, 2, config.VersionRetentionStrategyKeepLatest},
		{"release supersedes rc", "2.0", []string{"2.0_rc1"}, []string{"2.0_rc1"}, 1, config.VersionRetentionStrategyKeepPrereleases},
		{"beta supersedes alpha", "2.0_beta1", []string{"2.0_alpha1"}, []string{"2.0_alpha1"}, 1, config.VersionRetentionStrategyKeepPrereleases},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := preferences()
			p.KeepVersions, p.VersionRetentionStrategy = tc.keep, tc.strategy
			s := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{}}
			ebuild := func(pv string) string { return path.Join(dir, "foo-bin-"+pv+".ebuild") }
			for _, pv := range tc.existing {
				s.Files[ebuild(pv)] = []byte("EAPI=8\n")
			}
			changes, err := Plan(p, s, releaseCandidate(t, tc.incoming))
			require.NoError(t, err)
			for _, pv := range tc.existing {
				idx := slices.Index(editPaths(changes), ebuild(pv))
				if slices.Contains(tc.delete, pv) {
					require.GreaterOrEqual(t, idx, 0)
					require.True(t, changes.Edits[idx].Delete)
				} else {
					require.Equal(t, -1, idx)
				}
			}
		})
	}
}
