package gitpublish

import (
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/stretchr/testify/require"
)

func TestPublishRejectsUnsafeBranchBeforeGitOrNetwork(t *testing.T) {
	target := Target{token: "private-token", fork: "owner/target", baseRepo: "owner/target", baseRef: "main", headDefault: "other"}
	for _, branch := range []string{"main", "other", "-branch", "../../other"} {
		cfg := config.Resolved{}
		cfg.Repository.Branch = branch
		_, _, err := target.Publish(t.Context(), cfg, overlay.ChangeSet{}, release.Identity{})
		require.ErrorContains(t, err, "separate review branch")
		require.NotContains(t, err.Error(), "private-token")
	}
}

func TestGitHubRepoValidation(t *testing.T) {
	for _, input := range []string{"https://user:secret@github.com/owner/repo", "https://other.invalid/owner/repo",
		"git@github.com:owner/../repo", "https://github.com/owner/repo?token=secret"} {
		_, ok := githubRepo(input)
		require.False(t, ok)
	}
	for _, input := range []string{
		"https://github.com/owner/repo", "git@github.com:owner/repo.git", "ssh://git@github.com/owner/repo",
	} {
		got, ok := githubRepo(input)
		require.True(t, ok)
		require.Equal(t, "owner/repo", got)
	}
}
