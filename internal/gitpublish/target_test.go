package gitpublish

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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

type reviewTransport func(*http.Request) (*http.Response, error)

func (f reviewTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func apiResponse(t *testing.T, value any) *http.Response {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}
}

func TestPublishSkipsClosedReviewBeforePreparingAnotherProposal(t *testing.T) {
	target := Target{
		fork: "owner/overlay", baseRepo: "owner/overlay", baseRef: "main", headDefault: "main",
		token: "test-token", Checkout: localoverlay.Checkout{Directory: filepath.Join(t.TempDir(), "unopened")},
	}
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{Category: "app-misc", Name: "example"}}
	plan := overlay.ChangeSet{Version: "1.0"}
	identity := release.Identity{Repository: "owner/source", Tag: "v1.0"}
	branch := ReviewBranch(policy, plan.Version)
	pr := pull{Number: 101, URL: "https://github.com/owner/overlay/pull/101", Body: "<!-- Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0 -->", State: "closed"}
	pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, strings.Repeat("a", 40), "owner/overlay"
	pr.Base.Ref, pr.Base.Repo.FullName = "main", "owner/overlay"

	var pages []string
	target.apiTransport = reviewTransport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "api.github.com", req.URL.Host)
		require.Equal(t, "/repos/owner/overlay/pulls", req.URL.Path)
		query := req.URL.Query()
		require.Equal(t, "all", query.Get("state"))
		require.Equal(t, "owner:"+branch, query.Get("head"))
		require.Equal(t, "main", query.Get("base"))
		page := query.Get("page")
		pages = append(pages, page)
		if page == "1" {
			size, err := strconv.Atoi(query.Get("per_page"))
			require.NoError(t, err)
			older := make([]pull, size)
			for i := range older {
				older[i] = pr
				older[i].Number = 200 + i
				older[i].URL = "https://github.com/owner/overlay/pull/" + strconv.Itoa(older[i].Number)
				older[i].Body = "Unrelated proposal for another release"
			}
			return apiResponse(t, older), nil
		}
		require.Equal(t, "2", page)
		return apiResponse(t, []pull{pr}), nil
	})

	url, status, err := target.Publish(t.Context(), policy, plan, identity)
	require.NoError(t, err)
	require.Equal(t, "skipped", status)
	require.Equal(t, pr.URL, url)
	require.Equal(t, []string{"1", "2"}, pages)
	require.NoDirExists(t, target.Checkout.Directory)
}

func TestFindReviewPrefersVerifiedOpenProposalToClosedHistory(t *testing.T) {
	target := Target{fork: "owner/overlay", baseRepo: "owner/overlay", baseRef: "main"}
	branch := "publisher/test"
	marker := "<!-- Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0 -->"
	pr := pull{Number: 2, URL: "https://github.com/owner/overlay/pull/2", Body: marker, State: "open"}
	pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, strings.Repeat("a", 40), "owner/overlay"
	pr.Base.Ref, pr.Base.Repo.FullName = "main", "owner/overlay"
	closed := pr
	closed.State, closed.Number, closed.URL = "closed", 1, "https://github.com/owner/overlay/pull/1"
	otherRelease := closed
	otherRelease.Body = "<!-- Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v0.9 -->"

	for _, tc := range []struct {
		name  string
		pulls []pull
		want  *pull
		error string
	}{
		{"open and closed", []pull{closed, pr}, &pr, ""},
		{"another release's history", []pull{otherRelease}, nil, ""},
		{"initial PR was never created", nil, nil, ""},
		{"multiple open proposals", []pull{pr, pr}, nil, "unverified ownership"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target.apiTransport = reviewTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodGet, req.Method)
				return apiResponse(t, tc.pulls), nil
			})
			found, err := target.findReview(t.Context(), branch, marker)
			if tc.error != "" {
				require.ErrorContains(t, err, tc.error)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, found)
		})
	}
}

func TestReviewDestinationChecksWritableRepositoryDefault(t *testing.T) {
	// The review branch can become the fork default after the target is read.
	const ref = "refs/heads/publisher/example"
	for _, tc := range []struct {
		name    string
		current string
		expect  string
	}{
		{"review branch became default", "publisher/example", "now the destination's default branch"},
		{"a different branch became default", "stable", ""},
		{"missing default", "", "invalid default branch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := Target{
				fork: "owner/writable-fork", baseRepo: "upstream/overlay", baseRef: "main", headDefault: "main",
				apiTransport: reviewTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, http.MethodGet, req.Method)
					require.Equal(t, "/repos/owner/writable-fork", req.URL.Path)
					return apiResponse(t, repository{DefaultBranch: tc.current}), nil
				}),
			}
			err := target.ensureReviewDestination(t.Context(), ref)
			if tc.expect == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.expect)
		})
	}
}

func TestPushRefusesChangedImplicitPRBaseBeforeGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unopened")
	target := Target{
		fork: "owner/writable-fork", baseRepo: "upstream/overlay", baseRef: "main", defaultBase: true,
		Checkout: localoverlay.Checkout{Directory: dir, Base: strings.Repeat("a", 40)},
		apiTransport: reviewTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, http.MethodGet, req.Method)
			require.Equal(t, "/repos/upstream/overlay", req.URL.Path)
			return apiResponse(t, repository{DefaultBranch: "stable"}), nil
		}),
	}
	err := target.pushReview(t.Context(), "refs/heads/publisher/review", "", strings.Repeat("b", 40))
	require.ErrorContains(t, err, "overlay default base branch changed")
	require.NoDirExists(t, dir)
}
