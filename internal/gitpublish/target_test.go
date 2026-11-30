package gitpublish

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/internal/localoverlay"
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

func TestPullRequestMustMatchThePublicationRepositoryAndRefs(t *testing.T) {
	target := Target{fork: "Org/review-overlay", baseRepo: "org/overlay", baseRef: "main"}
	branch := "publisher/review"
	marker := "<!-- Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0 -->"
	sha := strings.Repeat("a", 40)
	pr := pull{URL: "https://github.com/Org/overlay/pull/7", Number: 7, Body: marker + "\n\nRelease link", State: "open"}
	pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, sha, "org/review-overlay"
	pr.Base.Ref, pr.Base.Repo.FullName = "main", "Org/overlay"
	require.True(t, target.matchesPull(pr, branch, marker, sha))

	for _, tc := range []struct {
		name string
		edit func(*pull)
	}{
		{"displaced marker", func(pr *pull) { pr.Body = "> " + marker }},
		{"different head repository", func(pr *pull) { pr.Head.Repo.FullName = "org/another-overlay" }},
		{"different head branch", func(pr *pull) { pr.Head.Ref = "another-review" }},
		{"different head commit", func(pr *pull) { pr.Head.SHA = strings.Repeat("b", 40) }},
		{"different base", func(pr *pull) { pr.Base.Ref = "maintenance" }},
		{"different base repository", func(pr *pull) { pr.Base.Repo.FullName = "org/unrelated" }},
		{"different PR link", func(pr *pull) { pr.URL = "https://github.com/org/overlay/pull/8" }},
		{"closed", func(pr *pull) { pr.State = "closed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pr
			tc.edit(&got)
			require.False(t, target.matchesPull(got, branch, marker, sha))
		})
	}

	fields := target.pullRequestFields(branch, "Release", marker, true)
	require.Equal(t, "Org:publisher/review", fields["head"])
	require.Equal(t, "review-overlay", fields["head_repo"])
	target.fork = target.baseRepo
	require.NotContains(t, target.pullRequestFields(branch, "Release", marker, true), "head_repo")
}

func TestReviewPushLeasesExactRefAndOnlyAllowsFastForward(t *testing.T) {
	ctx := t.Context()
	local, remoteDir := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		result, err := git(ctx, dir, "", args...)
		require.NoError(t, err, "%v", args)
		return result
	}
	run(local, "init", "--quiet", "--initial-branch=main")
	run(remoteDir, "init", "--quiet", "--bare")
	tree := run(local, "write-tree")
	makeCommit := func(parent, message string) string {
		t.Helper()
		args := []string{"-c", "user.name=Tester", "-c", "user.email=tester@example.com", "commit-tree", tree, "-m", message}
		if parent != "" {
			args = append(args, "-p", parent)
		}
		return run(local, args...)
	}
	base := makeCommit("", "base")
	start := makeCommit(base, "existing")
	next := makeCommit(start, "publisher update")
	remote, ref := "file://"+remoteDir, "refs/heads/review"
	push := func(previous, commit string) error {
		t.Helper()
		args, err := reviewPushArgs(ctx, local, remote, ref, previous, commit)
		if err != nil {
			return err
		}
		_, err = git(ctx, local, "", append([]string{"-c", "protocol.file.allow=always"}, args...)...)
		return err
	}
	require.NoError(t, push("", start))
	require.Equal(t, start, run(remoteDir, "rev-parse", ref))
	require.Error(t, push("", next), "an absent-ref lease cannot update an existing branch")

	// An operator may rewind or delete a branch while a publisher prepares a
	// valid child of the observed head. Ordinary fast-forward push would accept
	// both changes, but the lease must reject them.
	run(remoteDir, "update-ref", ref, base, start)
	require.Error(t, push(start, next))
	require.Equal(t, base, run(remoteDir, "rev-parse", ref))
	run(remoteDir, "update-ref", "-d", ref, base)
	require.Error(t, push(start, next))
	require.Empty(t, run(remoteDir, "for-each-ref", ref))

	require.NoError(t, push("", start))
	require.ErrorContains(t, push(start, base), "directly extend")
	require.NoError(t, push(start, next))
	require.Equal(t, next, run(remoteDir, "rev-parse", ref))
}
