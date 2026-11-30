package smoketest

import (
	"os"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/stretchr/testify/require"
)

func TestForkMetadataGoldenThroughReconciler(t *testing.T) {
	wanted, err := os.ReadFile("testdata/metadata.xml.golden")
	require.NoError(t, err)
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{
		Category: "app-misc",
		Name:     "goreleaser-gentoo-smoke",
		MetadataPolicy: config.MetadataPolicy{
			UseFlags:        []config.UseFlag{{Flag: "systemd", Description: "enables systemd installation"}},
			Maintainers:     []config.Maintainer{{Name: "Maintainer", Email: "maintainer@example.com"}},
			LongDescription: "This is a test-project long description",
			Upstream: config.Upstream{
				BugsTo: "https://github.com/goreleaser/test-project/issues", Doc: "https://test-project.com",
				RemoteIDs: []config.RemoteID{{Type: "github", ID: "goreleaser/test-project"}},
			},
		},
	}}
	snapshot := overlay.Snapshot{Revision: "test", Complete: true}
	file, err := manifest.NewManifestHasher([]string{"BLAKE2B", "SHA512"}).
		HashReader("DIST", "smoke.tar.gz", 5, strings.NewReader("asset"))
	require.NoError(t, err)
	changed, err := overlay.Plan(policy, snapshot, overlay.Candidate{
		Version: "1.0.0", Ebuild: []byte("EAPI=8\n"), Distfiles: []manifest.ManifestRecord{file},
	})
	require.NoError(t, err)
	for _, e := range changed.Edits {
		if strings.HasSuffix(e.Path, "/metadata.xml") {
			require.Equal(t, string(wanted), string(e.Data))
			return
		}
	}
	t.Fatal("metadata edit was missing")
}
