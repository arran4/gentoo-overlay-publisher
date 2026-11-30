package overlay

import (
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/stretchr/testify/require"
)

func TestLayoutManifestRequiredHashes(t *testing.T) {
	for _, tt := range []struct {
		name, content    string
		override         []string
		hashes, required []string
		err              string
	}{
		{name: "required only", content: "manifest-required-hashes = SHA256", hashes: []string{"SHA256"}, required: []string{"SHA256"}},
		{name: "all configured are required by default", content: "manifest-hashes = SHA512 SHA256", hashes: []string{"SHA256", "SHA512"}, required: []string{"SHA256", "SHA512"}},
		{name: "override optional algorithm", content: "manifest-hashes = SHA512 SHA256\nmanifest-required-hashes = SHA256",
			override: []string{"SHA256", "BLAKE2B"}, hashes: []string{"BLAKE2B", "SHA256"}, required: []string{"SHA256"}},
		{name: "override discards required algorithm", content: "manifest-required-hashes = SHA256",
			override: []string{"SHA512"}, err: "manifest_hashes omits required Manifest hash SHA256"},
		{name: "invalid declared subset", content: "manifest-hashes = SHA512\nmanifest-required-hashes = SHA256",
			err: "metadata/layout.conf omits required Manifest hash SHA256"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			layout, err := parseLayout([]byte(tt.content), config.ReconcilePolicy{ManifestHashes: tt.override})
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.hashes, layout.hashes)
			require.Equal(t, tt.required, layout.required)
		})
	}
}

func TestOverlayManifestRequiredHashForRetainedDistfile(t *testing.T) {
	previous := &manifest.Manifest{}
	record := releaseCandidate(t, "1.0").Distfiles[0]
	previous.ReplaceDist(record)
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		"metadata/layout.conf": []byte("thin-manifests = true\nmanifest-required-hashes = SHA512\n"),
		dir + "/Manifest":      previous.Render(),
		dir + "/foo-bin-1.0.ebuild": generatedEbuild("GoReleaser",
			`amd64? ( https://example.org/old -> foo-1.0.tar.gz )`, ""),
	}}
	next := releaseCandidate(t, "2.0")
	incoming, err := manifest.NewManifestHasher([]string{"SHA512"}).
		HashReader("DIST", next.Distfiles[0].Name, 4, strings.NewReader("data"))
	require.NoError(t, err)
	next.Ebuild = generatedEbuild("Gentoo Overlay Publisher", `amd64? ( https://example.org/new -> foo-2.0.tar.gz )`, "")
	next.Distfiles = []manifest.ManifestRecord{incoming}
	policy := preferences()
	policy.ManifestHashes = nil
	plan, err := Plan(policy, snapshot, next)
	require.ErrorContains(t, err, "retained distfile foo-1.0.tar.gz lacks a valid required SHA512 digest")
	require.Empty(t, plan.Edits)

	policy.KeepVersions = 1
	policy.VersionRetentionStrategy = config.VersionRetentionStrategyKeepLatest
	plan, err = Plan(policy, snapshot, next)
	require.NoError(t, err)
	digests := string(applySnapshot(snapshot, plan).Files[dir+"/Manifest"])
	require.Contains(t, digests, "DIST foo-2.0.tar.gz 4 SHA512 ")
	require.NotContains(t, digests, "DIST foo-1.0.tar.gz ")
}

func TestOverlayDistfileHashSelectionPreservesMatchingExistingDigests(t *testing.T) {
	policy := preferences()
	policy.ManifestHashes = nil
	candidate := releaseCandidate(t, "1.0")
	record, err := manifest.NewManifestHasher([]string{"BLAKE2B", "SHA512", "SHA256"}).
		HashReader("DIST", candidate.Distfiles[0].Name, 4, strings.NewReader("data"))
	require.NoError(t, err)
	candidate.Distfiles = []manifest.ManifestRecord{record}
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		"metadata/layout.conf": []byte("thin-manifests = true\nmanifest-hashes = BLAKE2B SHA512\n"),
	}}
	plan, err := Plan(policy, snapshot, candidate)
	require.NoError(t, err)
	files := applySnapshot(snapshot, plan).Files
	got, err := manifest.ParseManifest(files[dir+"/Manifest"])
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"BLAKE2B": record.Hashes["BLAKE2B"],
		"SHA512":  record.Hashes["SHA512"],
	}, got.Records()[0].Hashes)
	require.Len(t, candidate.Distfiles[0].Hashes, 3)

	// Keep preexisting digests, including algorithms outside the selected list.
	existing := &manifest.Manifest{}
	existing.ReplaceDist(record)
	snapshot.Files = files
	snapshot.Files[dir+"/Manifest"] = existing.Render()
	plan, err = Plan(policy, snapshot, candidate)
	require.NoError(t, err)
	require.Empty(t, plan.Edits)

	// Every available overlap remains evidence of a collision, including SHA256.
	record.Hashes["SHA256"] = strings.Repeat("1", 64)
	plan, err = Plan(policy, snapshot, candidate)
	require.ErrorContains(t, err, "collides with an existing DIST record")
	require.Empty(t, plan.Edits)
}

func TestOverlayThickManifestMatchesPortagePackageFileSelection(t *testing.T) {
	files := map[string][]byte{
		dir + "/.draft.ebuild":              []byte("ignored hidden ebuild"),
		dir + "/.editor":                    []byte("ignored hidden setting"),
		dir + "/ChangeLog":                  []byte("misc"),
		dir + "/file with space":            []byte("invalid misc name"),
		dir + "/notes/packaging.md":         []byte("outside top-level misc"),
		dir + "/files/.keep":                []byte("ignored auxiliary file"),
		dir + "/files/.notes/draft.patch":   []byte("ignored auxiliary directory"),
		dir + "/files/child/CVS/Entries":    []byte("ignored CVS data"),
		dir + "/files/child/digest-example": []byte("nested filename is eligible"),
		dir + "/files/child/existing.patch": []byte("eligible patch"),
		dir + "/files/digest-foo-bin-1.0":   []byte("ignored legacy digest"),
		dir + "/files/invalid@name.patch":   []byte("invalid auxiliary name"),
		dir + "/foo-bin-0.9.ebuild":         []byte("EAPI=8\n"),
		"other/package/foo-bin-0.9.ebuild":  []byte("unrelated"),
	}
	snapshot := Snapshot{Revision: "base", Complete: true, Files: files}
	candidate := releaseCandidate(t, "1.0")
	candidate.Auxiliary = map[string][]byte{"child/added.patch": []byte("new patch")}
	plan, err := Plan(preferences(), snapshot, candidate)
	require.NoError(t, err)
	updated := applySnapshot(snapshot, plan)
	for name, content := range files {
		require.Equal(t, content, updated.Files[name], name)
	}
	parsed, err := manifest.ParseManifest(updated.Files[dir+"/Manifest"])
	require.NoError(t, err)
	var records []string
	for _, record := range parsed.Records() {
		records = append(records, record.Type+" "+record.Name)
	}
	require.Equal(t, []string{
		"AUX child/added.patch", "AUX child/digest-example", "AUX child/existing.patch",
		"DIST foo-1.0.tar.gz", "EBUILD foo-bin-0.9.ebuild", "EBUILD foo-bin-1.0.ebuild", "MISC ChangeLog",
	}, records)
	rerun, err := Plan(preferences(), updated, candidate)
	require.NoError(t, err)
	require.Empty(t, rerun.Edits)
}

func TestOverlayThickManifestRejectsAnAuxiliaryRecordOutsideFiles(t *testing.T) {
	snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
		dir + "/metadata.xml": []byte("<pkgmetadata/>"),
		dir + "/Manifest":     []byte("AUX ../metadata.xml 14 SHA256 historic\n"),
	}}
	plan, err := Plan(preferences(), snapshot, releaseCandidate(t, "1.0"))
	require.ErrorContains(t, err, "invalid file record path")
	require.Empty(t, plan.Edits)
}

func TestOverlayRejectsAnEbuildFilenameThatPortageCannotLoad(t *testing.T) {
	for _, thin := range []bool{true, false} {
		policy := preferences()
		policy.ThinManifests = &thin
		snapshot := Snapshot{Revision: "base", Complete: true, Files: map[string][]byte{
			dir + "/other-bin-0.9.ebuild": []byte("EAPI=8\n"),
		}}
		plan, err := Plan(policy, snapshot, releaseCandidate(t, "1.0"))
		require.ErrorContains(t, err, "invalid existing ebuild filename")
		require.Empty(t, plan.Edits)
	}
}
