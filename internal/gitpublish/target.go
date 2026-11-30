// Package gitpublish prepares GitHub overlay changes on review branches.
package gitpublish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/internal/localoverlay"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/release"
)

var repoRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
var oidRE = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

type Target struct {
	Checkout     localoverlay.Checkout
	fork         string
	baseRepo     string
	baseRef      string
	defaultBase  bool
	headDefault  string
	token        string
	apiTransport http.RoundTripper
}

func Open(ctx context.Context, cfg config.Resolved, explicitBase, token string) (*Target, error) {
	repo := cfg.Repository
	fork := repo.Owner + "/" + repo.Name
	if repo.Git.URL != "" {
		location, ok := githubRepo(repo.Git.URL)
		if !ok || fork != "/" && !strings.EqualFold(location, fork) {
			return nil, errors.New("configured Git remote must match the GitHub overlay repository")
		}
		fork = location
	}
	baseRepo := fork
	if pr := repo.PullRequest.Base; pr.Owner != "" || pr.Name != "" {
		owner, name, _ := strings.Cut(fork, "/")
		if pr.Owner != "" {
			owner = pr.Owner
		}
		if pr.Name != "" {
			name = pr.Name
		}
		baseRepo = owner + "/" + name
	}
	if !validRepo(fork) || !validRepo(baseRepo) {
		return nil, errors.New("provide an overlay repository as GitHub owner/name")
	}
	target := &Target{fork: fork, baseRepo: baseRepo, token: token}
	var base repository
	if err := target.api(ctx, "GET", "repos/"+baseRepo, nil, &base); err != nil {
		return nil, err
	}
	target.headDefault = base.DefaultBranch
	if !strings.EqualFold(fork, baseRepo) {
		var head repository
		if err := target.api(ctx, "GET", "repos/"+fork, nil, &head); err != nil {
			return nil, err
		}
		if !strings.EqualFold(base.network(baseRepo), head.network(fork)) {
			return nil, errors.New("overlay head and base repositories must belong to the same GitHub fork network")
		}
		target.headDefault = head.DefaultBranch
	}
	target.baseRef = explicitBase
	if target.baseRef == "" {
		target.baseRef = repo.PullRequest.Base.Branch
	}
	if target.baseRef == "" {
		target.baseRef = base.DefaultBranch
		target.defaultBase = true
	}
	if !validRef(ctx, target.baseRef) || !validRef(ctx, target.headDefault) {
		return nil, errors.New("invalid overlay base or default branch")
	}
	dir, err := os.MkdirTemp("", "gentoo-overlay-target-")
	if err != nil {
		return nil, err
	}
	target.Checkout.Directory = dir
	if _, err := git(ctx, dir, token, "clone", "--quiet", "--no-tags", "--depth=1", "--single-branch", "--branch", target.baseRef,
		githubURL(baseRepo), "."); err != nil {
		target.Close()
		return nil, errors.New("could not initialize overlay checkout from the PR base")
	}
	target.Checkout.Base, err = git(ctx, dir, "", "rev-parse", "HEAD")
	if err != nil || !oidRE.MatchString(target.Checkout.Base) {
		target.Close()
		return nil, errors.New("could not verify overlay checkout base")
	}
	return target, nil
}

func (t *Target) Close() { _ = os.RemoveAll(t.Checkout.Directory) }

func validRepo(repo string) bool {
	return repoRE.MatchString(repo) && !strings.Contains(repo, "..")
}

func githubRepo(cloneURL string) (string, bool) {
	for _, prefix := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if ref, ok := strings.CutPrefix(cloneURL, prefix); ok {
			repo := strings.TrimSuffix(ref, ".git")
			return repo, validRepo(repo)
		}
	}
	return "", false
}

func githubURL(repo string) string { return "https://github.com/" + repo + ".git" }

func validRef(ctx context.Context, ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	_, err := git(ctx, "", "", "check-ref-format", "refs/heads/"+ref)
	return err == nil
}

func SourceTree(ctx context.Context, identity release.Identity) (fs.FS, func(), error) {
	if !validRepo(identity.Repository) || !oidRE.MatchString(identity.Commit) {
		return nil, nil, errors.New("source tree requires a verified producer commit")
	}
	dir, err := os.MkdirTemp("", "gentoo-overlay-source-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if _, err := git(ctx, dir, "", "init", "--quiet"); err != nil {
		cleanup()
		return nil, nil, errors.New("could not initialize temporary source checkout")
	}
	if _, err := git(ctx, dir, "", "fetch", "--quiet", "--no-tags", "--depth=1", githubURL(identity.Repository), identity.Commit); err != nil {
		cleanup()
		return nil, nil, errors.New("could not read producer tree at the verified release commit")
	}
	if _, err := git(ctx, dir, "", "checkout", "--quiet", "--detach", identity.Commit); err != nil {
		cleanup()
		return nil, nil, errors.New("source checkout does not match the verified release commit")
	}
	return sourceFS{FS: os.DirFS(dir)}, cleanup, nil
}

type sourceFS struct{ fs.FS }

func (s sourceFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(s.FS, name)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }), nil
}

func git(ctx context.Context, dir, token string, args ...string) (string, error) {
	out, err := gitOutput(ctx, dir, token, args...)
	return strings.TrimSpace(string(out)), err
}

func gitOutput(ctx context.Context, dir, token string, args ...string) ([]byte, error) {
	prefix := []string{"-c", "core.hooksPath=/dev/null", "-c", "init.templateDir=", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false"}
	cmd := exec.CommandContext(ctx, "git", append(prefix, args...)...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(env string) bool {
		return strings.HasPrefix(env, "GIT_") || strings.HasPrefix(env, "GENTOO_OVERLAY_TOKEN=") ||
			strings.HasPrefix(env, "GENTOO_SOURCE_TOKEN=")
	})
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+encoded)
	}
	return cmd.Output()
}

type repository struct {
	DefaultBranch string `json:"default_branch"`
	Source        struct {
		FullName string `json:"full_name"`
	} `json:"source"`
}

func (r repository) network(fullName string) string {
	if r.Source.FullName != "" {
		return r.Source.FullName
	}
	return fullName
}

type pull struct {
	URL    string  `json:"html_url"`
	Number int     `json:"number"`
	Body   string  `json:"body"`
	State  string  `json:"state"`
	Head   pullRef `json:"head"`
	Base   pullRef `json:"base"`
}

type pullRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

func (t Target) matchesPull(pr pull, branch, marker, expectedHead string) bool {
	return pr.State == "open" && t.ownsPull(pr, branch, marker, expectedHead)
}

func (t Target) ownsPull(pr pull, branch, marker, expectedHead string) bool {
	return t.ownsReviewIdentity(pr, branch, marker) && pr.Base.Ref == t.baseRef &&
		(expectedHead == "" || pr.Head.SHA == expectedHead)
}

func (t Target) ownsReviewIdentity(pr pull, branch, marker string) bool {
	wantURL := "https://github.com/" + t.baseRepo + "/pull/" + strconv.Itoa(pr.Number)
	return pr.Number > 0 && strings.EqualFold(wantURL, pr.URL) &&
		hasMarker(pr.Body, marker) && strings.EqualFold(pr.Head.Repo.FullName, t.fork) && pr.Head.Ref == branch &&
		strings.EqualFold(pr.Base.Repo.FullName, t.baseRepo) && pr.Base.Ref != "" && oidRE.MatchString(pr.Head.SHA)
}

// findReview distinguishes a closed proposal from a branch whose initial PR
// creation failed. Search by head across bases so retargeted PRs remain visible.
// An open, verified PR takes precedence over closed history.
func (t Target) findReview(ctx context.Context, branch, marker string) (*pull, error) {
	owner, _, _ := strings.Cut(t.fork, "/")
	const pageSize = 30
	query := url.Values{
		"state": {"all"}, "head": {owner + ":" + branch},
		"per_page": {strconv.Itoa(pageSize)}, "sort": {"created"}, "direction": {"desc"},
	}
	endpoint := "repos/" + t.baseRepo + "/pulls"
	var open, closed *pull
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		var results []pull
		if err := t.api(ctx, "GET", endpoint+"?"+query.Encode(), nil, &results); err != nil {
			return nil, err
		}
		for _, pr := range results {
			switch pr.State {
			case "open":
				if open != nil || !t.matchesPull(pr, branch, marker, "") {
					return nil, errors.New("the matching overlay pull request has unverified ownership or a different base")
				}
				open = &pr
			case "closed":
				if closed == nil && t.ownsReviewIdentity(pr, branch, marker) {
					closed = &pr
				}
			default:
				return nil, errors.New("GitHub returned an unexpected overlay pull request state")
			}
		}
		if len(results) < pageSize {
			break
		}
	}
	if open != nil {
		return open, nil
	}
	return closed, nil
}

func (t Target) refreshReview(ctx context.Context, number int, branch, marker string, heads ...string) (pull, error) {
	var current pull
	endpoint := "repos/" + t.baseRepo + "/pulls/" + strconv.Itoa(number)
	if err := t.api(ctx, "GET", endpoint, nil, &current); err != nil {
		return pull{}, fmt.Errorf("could not refresh the existing overlay pull request: %w", err)
	}
	if current.Number != number || !t.ownsPull(current, branch, marker, "") || !slices.Contains(heads, current.Head.SHA) {
		return pull{}, errors.New("existing overlay pull request ownership or refs changed; inspect the PR and rerun")
	}
	if current.State != "open" && current.State != "closed" {
		return pull{}, errors.New("GitHub returned an unexpected overlay pull request state")
	}
	return current, nil
}

func (t Target) pullRequestFields(branch, title, body string, draft bool) map[string]any {
	owner, repo, _ := strings.Cut(t.fork, "/")
	fields := map[string]any{
		"title": title, "body": body, "head": owner + ":" + branch, "base": t.baseRef, "draft": draft,
	}
	baseOwner, _, _ := strings.Cut(t.baseRepo, "/")
	if strings.EqualFold(owner, baseOwner) && !strings.EqualFold(t.fork, t.baseRepo) {
		fields["head_repo"] = repo
	}
	return fields
}

func ReviewBranch(policy config.Resolved, version string) string {
	if policy.Repository.Branch != "" {
		return policy.Repository.Branch
	}
	return "gentoo-overlay-publisher/" + policy.Category + "/" + policy.PackageName() + "-" + strings.Split(version, "-r")[0]
}

func (t Target) Publish(ctx context.Context, policy config.Resolved, plan overlay.ChangeSet, identity release.Identity) (string, string, error) {
	if t.token == "" {
		return "", "", errors.New("publish requires GENTOO_OVERLAY_TOKEN for the destination repository")
	}
	if policy.Repository.PullRequest.Enabled != nil && !*policy.Repository.PullRequest.Enabled {
		return "", "", errors.New("publication requires pull requests enabled")
	}
	if policy.CommitAuthor.Signing.Enabled || policy.Repository.Git.SSHCommand != "" {
		return "", "", errors.New("custom Git signing or SSH commands require a separate trusted publication setup")
	}
	branch := ReviewBranch(policy, plan.Version)
	if !validRef(ctx, branch) || branch == t.headDefault || branch == t.baseRef {
		return "", "", errors.New("publication requires a separate review branch outside the overlay base and default branches")
	}

	markerKey := "Gentoo-Overlay-Publisher: " + policy.Category + "/" + policy.PackageName() + " " + identity.Repository + " " + identity.Tag
	prMarker := "<!-- " + markerKey + " -->"
	prior, err := t.findReview(ctx, branch, prMarker)
	if err != nil {
		return "", "", err
	}
	if prior != nil && prior.State == "closed" {
		return prior.URL, "skipped", nil
	}
	if err := t.ensureBase(ctx); err != nil {
		return "", "", err
	}
	if err := t.Checkout.Apply(ctx, policy, plan); err != nil {
		return "", "", err
	}

	dir := t.Checkout.Directory
	names := []string{"add", "--"}
	for _, edit := range plan.Edits {
		names = append(names, edit.Path)
	}
	if _, err := git(ctx, dir, "", names...); err != nil {
		return "", "", errors.New("could not stage package-only overlay edits")
	}
	proposedTree, err := git(ctx, dir, "", "write-tree")
	if err != nil || !oidRE.MatchString(proposedTree) {
		return "", "", errors.New("could not create expected overlay tree")
	}
	headRef := "refs/heads/" + branch
	forkURL := githubURL(t.fork)
	remoteHead, err := t.branchTip(ctx, forkURL, headRef)
	if err != nil {
		return "", "", err
	}
	parent := t.Checkout.Base
	if remoteHead != "" {
		if _, err := git(ctx, dir, t.token, "fetch", "--quiet", "--no-tags", "--depth=1", forkURL, remoteHead); err != nil {
			return "", "", errors.New("could not inspect the existing publication branch")
		}
		existingTree, treeErr := git(ctx, dir, "", "rev-parse", remoteHead+"^{tree}")
		message, messageErr := git(ctx, dir, "", "show", "-s", "--format=%B", remoteHead)
		if treeErr != nil || messageErr != nil || !hasMarker(message, markerKey) {
			return "", "", errors.New("existing publication branch has unverified ownership")
		}
		if prior != nil && prior.Head.SHA != remoteHead {
			return "", "", errors.New("existing overlay pull request moved while publication was checked")
		}
		sameTree := existingTree == proposedTree
		if sameTree && prior != nil {
			if err := t.ensureBase(ctx); err != nil {
				return "", "", err
			}
			current, err := t.branchTip(ctx, forkURL, headRef)
			if err != nil || current != remoteHead {
				return "", "", errors.New("publication branch changed while checking for a no-op")
			}
			review, err := t.refreshReview(ctx, prior.Number, branch, prMarker, remoteHead)
			if err != nil {
				return "", "", err
			}
			if review.State == "closed" {
				return review.URL, "skipped", nil
			}
			return review.URL, "noop", nil
		}
		if !sameTree && prior == nil {
			return "", "", errors.New("changing a publication branch requires an existing publisher-owned pull request")
		}
		if _, err := git(ctx, dir, t.token, "fetch", "--quiet", "--no-tags", "--unshallow", forkURL, remoteHead); err != nil {
			return "", "", errors.New("could not verify the history of the existing publication branch")
		}
		if err := t.verifyReviewHistory(ctx, policy, remoteHead, markerKey); err != nil {
			return "", "", err
		}
		if !sameTree {
			parent = remoteHead
		}
	} else if prior != nil {
		return "", "", errors.New("overlay pull request head is missing; inspect the existing PR")
	}

	expectedHead := remoteHead
	if remoteHead == "" || parent == remoteHead {
		commit, err := t.commitReview(ctx, policy, parent, proposedTree, plan.Version, markerKey)
		if err != nil {
			return "", "", err
		}
		if prior != nil {
			review, err := t.refreshReview(ctx, prior.Number, branch, prMarker, remoteHead)
			if err != nil {
				return "", "", err
			}
			if review.State == "closed" {
				return review.URL, "skipped", nil
			}
		}
		if err := t.pushReview(ctx, headRef, remoteHead, commit); err != nil {
			return "", "", err
		}
		expectedHead = commit
		if prior != nil {
			if err := t.ensureBase(ctx); err != nil {
				return "", "", fmt.Errorf("review branch was pushed, but the base could not be reverified: %w", err)
			}
			// GitHub's PR metadata can briefly show the previous commit after a
			// push. Verify the current Git ref independently in that case too.
			review, err := t.refreshReview(ctx, prior.Number, branch, prMarker, expectedHead, remoteHead)
			if err != nil {
				return "", "", fmt.Errorf("review branch was pushed, but the pull request could not be reverified: %w", err)
			}
			if review.State == "closed" {
				return "", "", errors.New("review branch was pushed, but its pull request closed during publication")
			}
			current, err := t.branchTip(ctx, forkURL, headRef)
			if err != nil || current != expectedHead {
				return "", "", errors.New("review branch was pushed, but its expected commit could not be reverified")
			}
			return review.URL, "published", nil
		}
	}
	body := prMarker + "\n\nPublished upstream release " + identity.URL + "\n\nResolved tag " + identity.Tag +
		" from " + identity.Source + ". Gentoo version " + plan.Version + "."
	draft := policy.Repository.PullRequest.Draft == nil || *policy.Repository.PullRequest.Draft
	// Refresh PR history before creating a proposal. A concurrent publisher
	// may have opened a PR, and it may already have been closed by a reviewer.
	now, err := t.findReview(ctx, branch, prMarker)
	if err != nil {
		return "", "", err
	}
	if now != nil {
		if now.State == "closed" {
			return now.URL, "skipped", nil
		}
		if t.matchesPull(*now, branch, prMarker, expectedHead) {
			if expectedHead == remoteHead {
				return now.URL, "noop", nil
			}
			return now.URL, "published", nil
		}
		return "", "", errors.New("overlay pull request head changed while preparing publication")
	}
	if err := t.ensureBase(ctx); err != nil {
		return "", "", err
	}
	current, err := t.branchTip(ctx, forkURL, headRef)
	if err != nil || current != expectedHead {
		return "", "", errors.New("publication branch changed while preparing the overlay pull request")
	}
	if err := t.ensureReviewDestination(ctx, headRef); err != nil {
		return "", "", err
	}

	var pr pull
	title := "Update " + policy.Category + "/" + policy.PackageName() + " to " + plan.Version
	endpoint := "repos/" + t.baseRepo + "/pulls"
	err = t.api(ctx, "POST", endpoint, t.pullRequestFields(branch, title, body, draft), &pr)
	if err != nil {
		now, readErr := t.findReview(ctx, branch, prMarker)
		if readErr == nil && now != nil {
			if now.State == "closed" {
				return now.URL, "skipped", nil
			}
			if t.matchesPull(*now, branch, prMarker, expectedHead) {
				return now.URL, "published", nil
			}
		}
		return "", "", errors.New("overlay branch exists but pull request creation was not confirmed; rerun to recover")
	}
	if !t.matchesPull(pr, branch, prMarker, expectedHead) {
		return "", "", errors.New("GitHub returned a pull request with unexpected overlay ownership or refs")
	}
	return pr.URL, "published", nil
}

func hasMarker(message, marker string) bool {
	return slices.Contains(strings.Split(message, "\n"), marker)
}

func (t Target) verifyReviewHistory(ctx context.Context, policy config.Resolved, head, marker string) error {
	dir, base := t.Checkout.Directory, t.Checkout.Base
	if _, err := git(ctx, dir, "", "merge-base", "--is-ancestor", base, head); err != nil {
		return errors.New("existing publication branch is not based on the current overlay base; ask a maintainer to review it")
	}
	commits, err := git(ctx, dir, "", "log", "--format=%x00%P%n%B", base+".."+head, "--")
	if err != nil || commits == "" {
		return errors.New("could not verify publication commit history")
	}
	for commit := range strings.SplitSeq(strings.TrimPrefix(commits, "\x00"), "\x00") {
		parent, message, ok := strings.Cut(commit, "\n")
		if !ok || !oidRE.MatchString(parent) {
			return errors.New("existing review branch must have linear publication history")
		}
		if !hasMarker(message, marker) {
			return errors.New("existing publication branch contains commits without publisher ownership")
		}
	}
	paths, err := gitOutput(ctx, dir, "", "log", "--format=", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "-z", base+".."+head, "--")
	if err != nil {
		return errors.New("could not verify existing publication paths")
	}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(paths), "\x00"), "\x00") {
		if !localoverlay.AllowedEdit(policy, name) {
			return errors.New("existing publication branch contains changes outside the package")
		}
	}
	return nil
}

func (t Target) commitReview(ctx context.Context, policy config.Resolved, parent, tree, version, marker string) (string, error) {
	title := policy.CommitMessageTemplate
	if title == "" {
		title = "Update " + policy.PackageName() + " to " + version
	}
	name, email := policy.CommitAuthor.Name, policy.CommitAuthor.Email
	if name == "" {
		name = "Gentoo Overlay Publisher"
	}
	if email == "" {
		email = "gentoo-overlay-publisher@users.noreply.github.com"
	}
	commit, err := git(ctx, t.Checkout.Directory, "", "-c", "user.name="+name, "-c", "user.email="+email,
		"-c", "commit.gpgsign=false", "commit-tree", tree, "-p", parent, "-m", title, "-m", marker)
	if err != nil || !oidRE.MatchString(commit) {
		return "", errors.New("could not create overlay publication commit")
	}
	return commit, nil
}

func (t Target) pushReview(ctx context.Context, ref, previous, commit string) error {
	if err := t.ensureBase(ctx); err != nil {
		return err
	}
	args, err := reviewPushArgs(ctx, t.Checkout.Directory, githubURL(t.fork), ref, previous, commit)
	if err != nil {
		return err
	}
	if err := t.ensureReviewDestination(ctx, ref); err != nil {
		return err
	}
	if _, err := git(ctx, t.Checkout.Directory, t.token, args...); err != nil {
		return errors.New("could not push the publication branch; verify its current head and rerun")
	}
	return nil
}

func reviewPushArgs(ctx context.Context, dir, remote, ref, previous, commit string) ([]string, error) {
	if previous != "" {
		parent, err := git(ctx, dir, "", "rev-parse", "--verify", commit+"^")
		if err != nil || parent != previous {
			return nil, errors.New("publication commit must directly extend the verified branch head")
		}
	}
	// The lease checks the exact ref at push time. The parent check limits an
	// existing ref to a fast-forward; an empty lease permits creation only.
	return []string{"push", "--quiet", "--force-with-lease=" + ref + ":" + previous, remote, commit + ":" + ref}, nil
}

func (t Target) ensureReviewDestination(ctx context.Context, ref string) error {
	current, err := t.currentDefaultBranch(ctx, t.fork)
	if err != nil {
		return err
	}
	if ref == "refs/heads/"+current {
		return errors.New("the review branch is now the destination's default branch; choose a separate review branch")
	}
	return nil
}

func (t Target) currentDefaultBranch(ctx context.Context, repo string) (string, error) {
	var current repository
	if err := t.api(ctx, "GET", "repos/"+repo, nil, &current); err != nil {
		return "", fmt.Errorf("could not verify the current default branch: %w", err)
	}
	if !validRef(ctx, current.DefaultBranch) {
		return "", errors.New("GitHub returned an invalid default branch")
	}
	return current.DefaultBranch, nil
}

func (t Target) ensureBase(ctx context.Context) error {
	if t.defaultBase {
		current, err := t.currentDefaultBranch(ctx, t.baseRepo)
		if err != nil {
			return err
		}
		if current != t.baseRef {
			return errors.New("overlay default base branch changed; rerun to read fresh state")
		}
	}
	base, err := t.branchTip(ctx, githubURL(t.baseRepo), "refs/heads/"+t.baseRef)
	if err != nil || base != t.Checkout.Base {
		return errors.New("overlay PR base changed; rerun to read fresh state")
	}
	return nil
}

func (t Target) branchTip(ctx context.Context, remote, ref string) (string, error) {
	out, err := git(ctx, t.Checkout.Directory, t.token, "ls-remote", "--refs", remote, ref)
	if err != nil {
		return "", errors.New("could not check the current overlay Git reference")
	}
	if out == "" {
		return "", nil
	}
	fields := strings.Fields(out)
	if len(fields) != 2 || fields[1] != ref || !oidRE.MatchString(fields[0]) {
		return "", errors.New("Git remote returned an unexpected reference")
	}
	return fields[0], nil
}

func (t Target) api(ctx context.Context, method, endpoint string, payload, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("could not encode overlay GitHub request")
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not create overlay GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	client := http.Client{Transport: t.apiTransport, Timeout: 35 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("overlay GitHub request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("overlay GitHub API returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || json.Unmarshal(data, result) != nil {
		return errors.New("invalid overlay GitHub API response")
	}
	return nil
}
