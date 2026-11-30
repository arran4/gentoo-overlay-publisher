package localoverlay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/stretchr/testify/require"
)

func TestApplyChecksSnapshotAndPackageScope(t *testing.T) {
	directory := t.TempDir()
	target := Checkout{Directory: directory}
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{
		Name: "test", Category: "app-misc",
		ReconcilePolicy: config.ReconcilePolicy{ManifestHashes: []string{"SHA256"}},
	}}
	snapshot, err := target.Read(policy)
	require.NoError(t, err)
	record, err := manifest.NewManifestHasher([]string{"SHA256"}).HashReader("DIST", "test.tar.gz", 3, strings.NewReader("abc"))
	require.NoError(t, err)
	candidate := overlay.Candidate{
		Version: "1.0", Ebuild: []byte("EAPI=8\n"), Distfiles: []manifest.ManifestRecord{record},
		Auxiliary: map[string][]byte{"help": {0, 42}},
	}
	plan, err := overlay.Plan(policy, snapshot, candidate)
	require.NoError(t, err)

	unrelated := plan
	unrelated.Edits = append(append([]overlay.Edit{}, plan.Edits...), overlay.Edit{Path: "app-misc/other/untouched"})
	require.ErrorContains(t, target.Apply(t.Context(), policy, unrelated), "unrelated path")
	_, err = os.Stat(filepath.Join(directory, policy.PackageDir()))
	require.True(t, os.IsNotExist(err))

	require.NoError(t, target.Apply(t.Context(), policy, plan))
	data, err := os.ReadFile(filepath.Join(directory, policy.PackageDir(), "files", "help"))
	require.NoError(t, err)
	require.Equal(t, []byte{0, 42}, data)
	require.ErrorContains(t, target.Apply(t.Context(), policy, plan), "snapshot changed")

	snapshot, err = target.Read(policy)
	require.NoError(t, err)
	noop, err := overlay.Plan(policy, snapshot, candidate)
	require.NoError(t, err)
	require.Empty(t, noop.Edits)
}

func TestApplyRejectsSymbolicLinks(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	target := Checkout{Directory: dir}
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{Name: "test", Category: "app-misc"}}
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "app-misc")))
	_, err := target.Read(policy)
	require.ErrorContains(t, err, "symbolic link")
	files, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestNeighboringCacheEntriesDoNotAffectLocalApply(t *testing.T) {
	directory := t.TempDir()
	checkout := Checkout{Directory: directory}
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{
		Name: "example", Category: "app-misc",
		ReconcilePolicy: config.ReconcilePolicy{ManifestHashes: []string{"SHA256"}},
	}}
	const cache = "metadata/md5-cache/app-misc/"
	const own = cache + "example-bin-1.0_rc1-r2"
	const neighbor = cache + "example-bin-tools-1.0"
	const neighborLink = cache + "example-bin-utils-1.0"
	require.NoError(t, os.MkdirAll(filepath.Join(directory, cache), 0o755))
	write := func(name, contents string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(directory, name), []byte(contents), 0o644))
	}
	write(own, "owned cache entry")
	write(neighbor, "neighbor cache entry")

	snapshot, err := checkout.Read(policy)
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{own: []byte("owned cache entry")}, snapshot.Files)
	record, err := manifest.NewManifestHasher([]string{"SHA256"}).HashReader("DIST", "example.tar.gz", 3, strings.NewReader("abc"))
	require.NoError(t, err)
	plan, err := overlay.Plan(policy, snapshot, overlay.Candidate{
		Version: "1.0", Ebuild: []byte("EAPI=8\n"), Distfiles: []manifest.ManifestRecord{record},
	})
	require.NoError(t, err)

	write(neighbor, "concurrent update to neighbor")
	require.NoError(t, os.Symlink(filepath.Join(directory, neighbor), filepath.Join(directory, neighborLink)))
	tampered := plan
	tampered.Edits = append(append([]overlay.Edit{}, plan.Edits...), overlay.Edit{Path: neighbor, Delete: true})
	require.ErrorContains(t, checkout.Apply(t.Context(), policy, tampered), "unrelated path")
	require.NoDirExists(t, filepath.Join(directory, policy.PackageDir()))
	require.NoError(t, checkout.Apply(t.Context(), policy, plan))
	data, err := os.ReadFile(filepath.Join(directory, neighbor))
	require.NoError(t, err)
	require.Equal(t, "concurrent update to neighbor", string(data))
}
