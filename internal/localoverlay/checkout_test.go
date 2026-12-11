package localoverlay

import (
	"os"
	"os/exec"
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

func TestApplyRechecksInputsAfterStaging(t *testing.T) {
	for _, tc := range []struct {
		name, input, before, after string
	}{
		{"layout changes", "metadata/layout.conf", "thin-manifests = true\n", "thin-manifests = false\n"},
		{"retained ebuild changes", "app-misc/example-bin/example-bin-0.9.ebuild", "EAPI=8\n", "EAPI=8\n# another editor\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			checkout := Checkout{Directory: directory}
			policy := config.Resolved{GentooOverlay: config.GentooOverlay{
				Name: "example", Category: "app-misc",
				ReconcilePolicy: config.ReconcilePolicy{ManifestHashes: []string{"SHA256"}},
			}}
			input := filepath.Join(directory, tc.input)
			require.NoError(t, os.MkdirAll(filepath.Dir(input), 0o755))
			require.NoError(t, os.WriteFile(input, []byte(tc.before), 0o644))
			snapshot, err := checkout.Read(policy)
			require.NoError(t, err)
			record, err := manifest.NewManifestHasher([]string{"SHA256"}).HashReader("DIST", "example.tar.gz", 3, strings.NewReader("abc"))
			require.NoError(t, err)
			plan, err := overlay.Plan(policy, snapshot, overlay.Candidate{
				Version: "1.0", Ebuild: []byte("EAPI=8\n"), Distfiles: []manifest.ManifestRecord{record},
			})
			require.NoError(t, err)
			require.NotEmpty(t, plan.Edits)
			for _, edit := range plan.Edits {
				require.NotEqual(t, tc.input, edit.Path)
			}

			realGit, err := exec.LookPath("git")
			require.NoError(t, err)
			shim := t.TempDir()
			// Change an input that Git's patch preimage check cannot see.
			require.NoError(t, os.WriteFile(filepath.Join(shim, "git"), []byte(`#!/bin/sh
set -eu
if [ "$1" = diff ]; then
  printf '%s' "$PUBLISHER_TEST_CHANGED" > "$PUBLISHER_TEST_INPUT"
fi
exec "$PUBLISHER_TEST_REAL_GIT" "$@"
`), 0o755))
			t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("PUBLISHER_TEST_REAL_GIT", realGit)
			t.Setenv("PUBLISHER_TEST_INPUT", input)
			t.Setenv("PUBLISHER_TEST_CHANGED", tc.after)

			require.ErrorContains(t, checkout.Apply(t.Context(), policy, plan), "snapshot changed")
			changed, err := os.ReadFile(input)
			require.NoError(t, err)
			require.Equal(t, tc.after, string(changed))
			for _, edit := range plan.Edits {
				require.NoFileExists(t, filepath.Join(directory, edit.Path))
			}
		})
	}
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
