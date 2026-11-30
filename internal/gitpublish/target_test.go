package gitpublish

import (
	"os"
	"path/filepath"

	"github.com/arran4/gentoo-overlay-publisher/internal/localoverlay"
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

func TestReviewUpdatesRequireOwnedHistoryAndCurrentBase(t *testing.T) {
	ctx := t.Context()
	repo := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		value, err := git(ctx, dir, "", args...)
		require.NoError(t, err, "%v", args)
		return value
	}
	run(repo, "init", "--quiet", "--initial-branch=main")
	run(repo, "-c", "user.name=Tester", "-c", "user.email=tester@example.com",
		"-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "base")
	base := run(repo, "rev-parse", "HEAD")
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{Category: "app-misc", Name: "example"}}
	target := Target{Checkout: localoverlay.Checkout{Base: base, Directory: repo}}
	marker := "Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0"
	contentPath := "app-misc/example-bin/example-bin-1.0.ebuild"
	write := func(name, content string) {
		t.Helper()
		file := filepath.Join(repo, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
		run(repo, "add", "--", name)
	}
	commit := func(parent, ownership string) string {
		t.Helper()
		tree := run(repo, "write-tree")
		revision, err := target.commitReview(ctx, policy, parent, tree, "1.0", ownership)
		require.NoError(t, err)
		return revision
	}

	write(contentPath, "original")
	first := commit(base, marker)
	write(contentPath, "updated")
	second := commit(first, marker)
	run(repo, "update-ref", "refs/heads/review", second)

	shallow := t.TempDir()
	remote := "file://" + repo
	run(shallow, "-c", "protocol.file.allow=always", "clone", "--quiet", "--depth=1", "--branch", "main", remote, ".")
	run(shallow, "-c", "protocol.file.allow=always", "fetch", "--quiet", "--depth=1", remote, second)
	run(shallow, "-c", "protocol.file.allow=always", "fetch", "--quiet", "--unshallow", remote, second)
	review := Target{Checkout: localoverlay.Checkout{Base: base, Directory: shallow}}
	require.NoError(t, review.verifyReviewHistory(ctx, policy, second, marker))
	require.Equal(t, first, run(shallow, "rev-parse", second+"^"))

	// A same-package manual edit cannot be discarded, even when a tool commit follows it.
	write(contentPath, "human edit")
	human := commit(second, "manual edit")
	write(contentPath, "candidate undoing the human edit")
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, commit(human, marker), marker), "without publisher ownership")

	// A review marker alone cannot authorize files outside the package.
	write("app-text/unrelated/unrelated-1.ebuild", "unrelated content")
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, commit(second, marker), marker), "outside the package")

	// A published review still based on an older main must be reconciled by a maintainer.
	target.Checkout.Base = commit(base, "independent advance on main")
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, second, marker), "not based on the current overlay base")
}
