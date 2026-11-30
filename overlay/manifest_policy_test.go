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
