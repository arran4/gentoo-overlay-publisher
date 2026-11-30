package gitpublish

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/internal/localoverlay"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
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

	// A similarly named package's cache entry belongs to that package.
	neighbor := "metadata/md5-cache/app-misc/example-bin-tools-1.0"
	write(neighbor, "neighboring package cache")
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, commit(second, marker), marker), "outside the package")
	run(repo, "rm", "--force", "--", neighbor)

	// A review marker alone cannot authorize files outside the package.
	const unrelated = "app-text/unrelated/unrelated-1.ebuild"
	write(unrelated, "unrelated content")
	outside := commit(second, marker)
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, outside, marker), "outside the package")
	run(repo, "rm", "--force", "--", unrelated)
	reverted := commit(outside, marker)
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, reverted, marker), "outside the package")

	const space = " app-misc/example-bin/example-bin-1.0.ebuild"
	write(space, "another path with a leading space")
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, commit(second, marker), marker), "outside the package")
	run(repo, "rm", "--force", "--", space)

	tree := run(repo, "write-tree")
	merge := run(repo, "-c", "user.name=Tester", "-c", "user.email=tester@example.com",
		"commit-tree", tree, "-p", second, "-p", first, "-m", marker)
	require.ErrorContains(t, target.verifyReviewHistory(ctx, policy, merge, marker), "linear publication history")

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
		require.False(t, query.Has("base"))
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

func TestPublishChecksRetargetedPullBeforeRecoveringReviewBranch(t *testing.T) {
	policy := config.Resolved{GentooOverlay: config.GentooOverlay{Category: "app-misc", Name: "example"}}
	plan := overlay.ChangeSet{Version: "1.0"}
	identity := release.Identity{Repository: "owner/source", Tag: "v1.0"}
	branch := ReviewBranch(policy, plan.Version)
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			pr := pull{Number: 11, URL: "https://github.com/owner/overlay/pull/11", State: state,
				Body: "<!-- Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0 -->"}
			pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, strings.Repeat("a", 40), "owner/overlay"
			pr.Base.Ref, pr.Base.Repo.FullName = "maintenance", "owner/overlay"
			requests := 0
			target := Target{
				fork: "owner/overlay", baseRepo: "owner/overlay", baseRef: "main", headDefault: "main", token: "test-token",
				Checkout: localoverlay.Checkout{Directory: filepath.Join(t.TempDir(), "unopened")},
				apiTransport: reviewTransport(func(req *http.Request) (*http.Response, error) {
					requests++
					require.Equal(t, http.MethodGet, req.Method)
					require.Equal(t, "/repos/owner/overlay/pulls", req.URL.Path)
					query := req.URL.Query()
					require.Equal(t, "owner:"+branch, query.Get("head"))
					if query.Has("base") && query.Get("base") != pr.Base.Ref {
						return apiResponse(t, []pull{}), nil
					}
					return apiResponse(t, []pull{pr}), nil
				}),
			}
			url, status, err := target.Publish(t.Context(), policy, plan, identity)
			if state == "open" {
				require.ErrorContains(t, err, "a different base")
				require.Empty(t, url)
				require.Empty(t, status)
			} else {
				require.NoError(t, err)
				require.Equal(t, pr.URL, url)
				require.Equal(t, "skipped", status)
			}
			require.Equal(t, 1, requests)
			require.NoDirExists(t, target.Checkout.Directory)
		})
	}
}

func TestPublishRefreshesReviewBeforeUpdatingTheBranch(t *testing.T) {
	for _, tc := range []struct {
		name, change, status, wantErr string
		identical, pushed, orphan     bool
	}{
		{name: "pull request closed during planning", change: "closed", status: "skipped"},
		{name: "pull request retargeted during planning", change: "retargeted", wantErr: "ownership or refs changed"},
		{name: "pull request body edited during planning", change: "unowned", wantErr: "ownership or refs changed"},
		{name: "pull request closed before no-op", change: "closed", status: "skipped", identical: true},
		{name: "verified no-op", status: "noop", identical: true},
		{name: "verified update with delayed PR head", status: "published", pushed: true},
		{name: "pull request closed after push", change: "closed after push", wantErr: "its pull request closed during publication", pushed: true},
		{name: "review branch rewound after push", change: "rewound after push", wantErr: "expected commit could not be reverified", pushed: true},
		{name: "recover a verified branch after a failed PR creation", status: "published", identical: true, orphan: true},
		{name: "branch recovery rejects reverted outside-package history", change: "reverted outside package", wantErr: "outside the package", identical: true, orphan: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			repo, remote, checkout := t.TempDir(), t.TempDir(), t.TempDir()
			run := func(dir string, args ...string) string {
				t.Helper()
				out, err := git(ctx, dir, "", args...)
				require.NoError(t, err, "%v", args)
				return out
			}
			realGit, err := exec.LookPath("git")
			require.NoError(t, err)
			shim := t.TempDir()
			// Route the GitHub Git endpoint to a bare repository. API responses
			// are still supplied independently by the review transport.
			require.NoError(t, os.WriteFile(filepath.Join(shim, "git"), []byte(`#!/bin/sh
exec "$PUBLISHER_TEST_REAL_GIT" -c protocol.file.allow=always -c "url.file://$PUBLISHER_TEST_REMOTE.insteadOf=https://github.com/owner/overlay.git" "$@"
`), 0o755))
			t.Setenv("PUBLISHER_TEST_REAL_GIT", realGit)
			t.Setenv("PUBLISHER_TEST_REMOTE", remote)
			t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))

			run(repo, "init", "--quiet", "--initial-branch=main")
			run(repo, "-c", "user.name=Tester", "-c", "user.email=tester@example.com",
				"-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "base")
			base := run(repo, "rev-parse", "HEAD")
			policy := config.Resolved{GentooOverlay: config.GentooOverlay{
				Category: "app-misc", Name: "example",
				ReconcilePolicy: config.ReconcilePolicy{ManifestHashes: []string{"SHA256"}},
			}}
			identity := release.Identity{Repository: "owner/source", Tag: "v1.0"}
			baseTree := localoverlay.Checkout{Directory: repo, Base: base}
			snapshot, err := baseTree.Read(policy)
			require.NoError(t, err)
			distfile, err := manifest.NewManifestHasher([]string{"SHA256"}).HashReader("DIST", "example.tar.gz", 3, strings.NewReader("abc"))
			require.NoError(t, err)
			candidate := func(description string) overlay.ChangeSet {
				t.Helper()
				plan, err := overlay.Plan(policy, snapshot, overlay.Candidate{
					Version: "1.0", Ebuild: []byte("EAPI=8\nDESCRIPTION=\"" + description + "\"\n"),
					Distfiles: []manifest.ManifestRecord{distfile},
				})
				require.NoError(t, err)
				return plan
			}
			plan := candidate("new overlay update")
			priorPlan := plan
			if !tc.identical {
				priorPlan = candidate("previous overlay update")
			}
			require.NoError(t, baseTree.Apply(ctx, policy, priorPlan))
			run(repo, "add", "--", policy.PackageDir())
			tree := run(repo, "write-tree")
			branch := ReviewBranch(policy, plan.Version)
			ref := "refs/heads/" + branch
			const marker = "Gentoo-Overlay-Publisher: app-misc/example-bin owner/source v1.0"
			prep := Target{Checkout: baseTree}
			parent := base
			if tc.change == "reverted outside package" {
				const outside = "profiles/other"
				require.NoError(t, os.MkdirAll(filepath.Join(repo, "profiles"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(repo, outside), []byte("outside change"), 0o644))
				run(repo, "add", "--", outside)
				parent, err = prep.commitReview(ctx, policy, base, run(repo, "write-tree"), plan.Version, marker)
				require.NoError(t, err)
			}
			priorHead, err := prep.commitReview(ctx, policy, parent, tree, plan.Version, marker)
			require.NoError(t, err)
			run(repo, "update-ref", ref, priorHead)
			run(remote, "clone", "--quiet", "--bare", "file://"+repo, ".")
			run(checkout, "clone", "--quiet", "--depth=1", "--single-branch", "--branch", "main", "file://"+remote, ".")

			pr := pull{Number: 11, URL: "https://github.com/owner/overlay/pull/11", Body: "<!-- " + marker + " -->", State: "open"}
			pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, priorHead, "owner/overlay"
			pr.Base.Ref, pr.Base.Repo.FullName = "main", "owner/overlay"
			refreshes := 0
			created := false
			target := Target{
				Checkout: localoverlay.Checkout{Directory: checkout, Base: base},
				fork:     "owner/overlay", baseRepo: "owner/overlay", baseRef: "main", headDefault: "main", token: "test-token",
				apiTransport: reviewTransport(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPost && req.URL.Path == "/repos/owner/overlay/pulls" && tc.orphan {
						created = true
						return apiResponse(t, pr), nil
					}
					require.Equal(t, http.MethodGet, req.Method)
					switch req.URL.Path {
					case "/repos/owner/overlay/pulls":
						if tc.orphan {
							return apiResponse(t, []pull{}), nil
						}
						return apiResponse(t, []pull{pr}), nil
					case "/repos/owner/overlay/pulls/11":
						refreshes++
						current := pr
						switch tc.change {
						case "closed":
							current.State = "closed"
						case "closed after push":
							if refreshes == 2 {
								current.State = "closed"
							}
						case "rewound after push":
							if refreshes == 2 {
								require.NotEqual(t, priorHead, run(remote, "rev-parse", ref))
								run(remote, "update-ref", ref, priorHead)
							}
						case "retargeted":
							current.Base.Ref = "other-base"
						case "unowned":
							current.Body = "new proposal context"
						}
						return apiResponse(t, current), nil
					case "/repos/owner/overlay":
						return apiResponse(t, repository{DefaultBranch: "main"}), nil
					default:
						t.Fatalf("unexpected API request %s", req.URL.Path)
						return nil, nil
					}
				}),
			}
			url, status, err := target.Publish(ctx, policy, plan, identity)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.status, status)
				require.Equal(t, pr.URL, url)
			}
			currentHead := run(remote, "rev-parse", ref)
			if tc.pushed {
				require.Equal(t, 2, refreshes)
				if tc.change == "rewound after push" {
					require.Equal(t, priorHead, currentHead)
				} else {
					require.NotEqual(t, priorHead, currentHead)
					require.Equal(t, priorHead, run(remote, "rev-parse", currentHead+"^"))
				}
			} else {
				if tc.orphan {
					require.Equal(t, 0, refreshes)
					require.Equal(t, tc.wantErr == "", created)
				} else {
					require.Equal(t, 1, refreshes)
				}
				require.Equal(t, priorHead, currentHead)
			}
			require.Equal(t, base, run(remote, "rev-parse", "refs/heads/main"))
		})
	}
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
