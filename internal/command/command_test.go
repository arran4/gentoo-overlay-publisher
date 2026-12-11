package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/internal/adapters/goreleaser"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/stretchr/testify/require"
)

func TestCommandsAndSavedPlan(t *testing.T) {
	var diagnostics bytes.Buffer
	expectedDefault, err := parse([]string{"--repository", "owner/repo"}, &diagnostics)
	require.NoError(t, err)
	require.Equal(t, "publish", expectedDefault.mode)
	for _, command := range []string{"plan", "apply"} {
		o, err := parse([]string{command, "--overlay-dir", "test-overlay"}, &diagnostics)
		require.NoError(t, err)
		require.Equal(t, command, o.mode)
	}
	_, err = parse([]string{"publish", "--overlay-dir", "test-overlay"}, &diagnostics)
	require.Error(t, err)

	actual := report{Snapshot: "base", Edits: []overlay.Edit{{Path: "ebuild", Data: []byte("nonpublic-body")}}, Fingerprint: "fingerprint"}
	saved, err := json.Marshal(actual)
	require.NoError(t, err)
	require.NotContains(t, string(saved), "nonpublic-body")
	filename := filepath.Join(t.TempDir(), "plan.json")
	require.NoError(t, os.WriteFile(filename, saved, 0o600))
	require.NoError(t, checkSaved(filename, actual))
	actual.Fingerprint = "new state"
	require.ErrorContains(t, checkSaved(filename, actual), "fresh plan")
}

func TestResolvePolicyCombinesActionInputsWithImplicitDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publisher.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: 1
gentoo_overlays:
  - name: header
    category: app-text
    bindir: /opt/bin
    skip_upload: true
`), 0o600))
	o := options{pkg: "app-text/header-bin", configFile: path, repository: "owner/smoke", license: "MIT"}
	id := release.Identity{Repository: "owner/header", Tag: "v0.0.6", Version: "0.0.6"}
	resolved, err := resolvePolicy(o, goreleaser.Config{}, id, "0.0.6")
	require.NoError(t, err)
	require.Equal(t, "app-text/header-bin", resolved.PackageDir())
	require.Equal(t, "MIT", resolved.License)
	require.Equal(t, "owner", resolved.Repository.Owner)
	require.Equal(t, "smoke", resolved.Repository.Name)
	require.Equal(t, "/opt/bin", resolved.Bindir)
	require.True(t, resolved.SkipUpload.NonPublishing(false))
	require.Equal(t, "publisher YAML", resolved.Provenance["skip_upload"])
	require.Equal(t, "explicit flags", resolved.Provenance["repository.owner"])
}
