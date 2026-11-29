package command

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/overlay"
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
