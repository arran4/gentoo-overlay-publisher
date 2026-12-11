package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRuntimeHintsUsesCommittedProducerDistDirectory(t *testing.T) {
	checkout := t.TempDir()
	t.Chdir(checkout)
	t.Setenv("GITHUB_EVENT_NAME", "")
	t.Setenv("GITHUB_REPOSITORY", "owner/project")
	runGit := func(args ...string) {
		t.Helper()
		data, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		require.NoError(t, err, "%s", data)
	}
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
	}
	runGit("init", "--quiet")
	runGit("remote", "add", "origin", "https://github.com/owner/project.git")
	write(".goreleaser.yml", "dist: build/artifacts\n")
	write("ci/release.yml", "dist: specialized\n")
	runGit("add", "--", ".goreleaser.yml", "ci/release.yml")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "--quiet", "-m", "producer configuration")

	write(".goreleaser.yml", "dist: edited-after-release\n")
	write("dist/metadata.json", "default")
	write("build/artifacts/metadata.json", "from committed configuration")
	write("specialized/metadata.json", "from explicitly selected config")
	write("override/metadata.json", "from explicit directory")

	for _, tc := range []struct {
		name, wantDir, metadata string
		options                 options
	}{
		{"auto", "build/artifacts", "from committed configuration", options{}},
		{"explicit config path", "specialized", "from explicitly selected config", options{goreleaserConfig: "ci/release.yml"}},
		{"explicit directory", filepath.Join(checkout, "override"), "from explicit directory", options{dist: filepath.Join(checkout, "override")}},
		{"disabled config lookup", "dist", "default", options{goreleaserConfig: "none"}},
		{"unrelated checkout config", "dist", "default", options{releaseRepo: "owner/another"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hints, directory, err := runtimeHints(t.Context(), tc.options)
			require.NoError(t, err)
			require.Equal(t, filepath.FromSlash(tc.wantDir), directory)
			require.Equal(t, tc.metadata, string(hints.DistMetadata))
		})
	}
}

func TestExplicitHistoryCanBypassUnreadableDistMetadata(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GITHUB_EVENT_NAME", "")
	t.Setenv("GITHUB_REPOSITORY", "owner/project")
	require.NoError(t, os.MkdirAll("dist/metadata.json", 0o700))

	hints, _, err := runtimeHints(t.Context(), options{tag: "v0.1.0", source: "github-release"})
	require.NoError(t, err)
	require.Nil(t, hints.DistMetadata)

	hints, _, err = runtimeHints(t.Context(), options{tag: "v0.1.0"})
	require.NoError(t, err)
	require.NotNil(t, hints.DistMetadata)
	require.Empty(t, hints.DistMetadata)

	_, _, err = runtimeHints(t.Context(), options{tag: "v0.1.0", source: "goreleaser-artifacts"})
	require.ErrorContains(t, err, "could not read GoReleaser metadata")
	_, _, err = runtimeHints(t.Context(), options{})
	require.ErrorContains(t, err, "could not read GoReleaser metadata")
}

func TestRuntimeHintsBindsReleaseEventToTheWorkflowContext(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	event := filepath.Join(dir, "event.json")
	require.NoError(t, os.WriteFile(event, []byte(`{"action":"published","repository":{"full_name":"owner/source"},"release":{"tag_name":"v1.0.0"}}`), 0o600))
	t.Setenv("GITHUB_EVENT_NAME", "release")
	t.Setenv("GITHUB_EVENT_PATH", event)
	t.Setenv("GITHUB_REPOSITORY", "Owner/Source")
	t.Setenv("GITHUB_REF", "refs/tags/v1.0.0")
	t.Setenv("GITHUB_SHA", strings.Repeat("a", 40))

	hints, _, err := runtimeHints(t.Context(), options{})
	require.NoError(t, err)
	require.Equal(t, "owner/source", hints.Event.Repository)
	require.Equal(t, "refs/tags/v1.0.0", hints.Event.Ref)
	require.Equal(t, strings.Repeat("a", 40), hints.Event.Commit)

	t.Setenv("GITHUB_REPOSITORY", "owner/unrelated")
	_, _, err = runtimeHints(t.Context(), options{releaseRepo: "owner/source"})
	require.ErrorContains(t, err, "differs from the workflow repository")

	hints, _, err = runtimeHints(t.Context(), options{releaseRepo: "owner/source", tag: "v0.9.0"})
	require.NoError(t, err)
	require.Equal(t, "v0.9.0", hints.ExplicitTag)
}
