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
	Checkout    localoverlay.Checkout
	fork        string
	baseRepo    string
	baseRef     string
	headDefault string
	token       string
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
	var base struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := target.api(ctx, "GET", "repos/"+baseRepo, nil, &base); err != nil {
		return nil, err
	}
	target.headDefault = base.DefaultBranch
	if !strings.EqualFold(fork, baseRepo) {
		var head struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := target.api(ctx, "GET", "repos/"+fork, nil, &head); err != nil {
			return nil, err
		}
		target.headDefault = head.DefaultBranch
	}
	target.baseRef = explicitBase
	if target.baseRef == "" {
		target.baseRef = repo.PullRequest.Base.Branch
	}
	if target.baseRef == "" {
		target.baseRef = base.DefaultBranch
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
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

type pull struct {
	URL  string `json:"html_url"`
	Body string `json:"body"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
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

	if err := t.ensureBase(ctx); err != nil {
		return "", "", err
	}
	if err := t.Checkout.Apply(ctx, policy, plan); err != nil {
		return "", "", err
	}

	owner, _, _ := strings.Cut(t.fork, "/")
	query := url.Values{"state": {"open"}, "head": {owner + ":" + branch}, "base": {t.baseRef}}
	endpoint := "repos/" + t.baseRepo + "/pulls"
	var prior []pull
	if err := t.api(ctx, "GET", endpoint+"?"+query.Encode(), nil, &prior); err != nil {
		return "", "", err
	}
	markerKey := "Gentoo-Overlay-Publisher: " + policy.Category + "/" + policy.PackageName() + " " + identity.Repository + " " + identity.Tag
	prMarker := "<!-- " + markerKey + " -->"
	if len(prior) > 1 || len(prior) == 1 && !strings.Contains(prior[0].Body, prMarker) {
		return "", "", errors.New("the matching overlay pull request has unverified ownership")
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
	if remoteHead != "" {
		if _, err := git(ctx, dir, t.token, "fetch", "--quiet", "--no-tags", "--depth=1", forkURL, remoteHead); err != nil {
			return "", "", errors.New("could not inspect the existing publication branch")
		}
		existingTree, _ := git(ctx, dir, "", "rev-parse", remoteHead+"^{tree}")
		message, _ := git(ctx, dir, "", "show", "-s", "--format=%B", remoteHead)
		if existingTree != proposedTree || !slices.Contains(strings.Split(message, "\n"), markerKey) {
			return "", "", errors.New("existing publication branch differs from the fresh plan; review the branch before retrying")
		}
		if len(prior) == 1 {
			if prior[0].Head.SHA != remoteHead {
				return "", "", errors.New("existing overlay pull request moved while publication was checked")
			}
			return prior[0].URL, "noop", nil
		}
	} else {
		if len(prior) != 0 {
			return "", "", errors.New("overlay pull request head is missing; inspect the existing PR")
		}
		title := policy.CommitMessageTemplate
		if title == "" {
			title = "Update " + policy.PackageName() + " to " + plan.Version
		}
		name, email := policy.CommitAuthor.Name, policy.CommitAuthor.Email
		if name == "" {
			name = "Gentoo Overlay Publisher"
		}
		if email == "" {
			email = "gentoo-overlay-publisher@users.noreply.github.com"
		}
		if _, err := git(ctx, dir, "", "-c", "user.name="+name, "-c", "user.email="+email,
			"-c", "commit.gpgsign=false", "commit", "--quiet", "--no-verify", "-m", title, "-m", markerKey); err != nil {
			return "", "", errors.New("could not create overlay publication commit")
		}
		if err := t.ensureBase(ctx); err != nil {
			return "", "", err
		}
		if _, err := git(ctx, dir, t.token, "push", "--quiet", "--force-with-lease="+headRef+":", forkURL, "HEAD:"+headRef); err != nil {
			return "", "", errors.New("could not create the overlay branch without replacing an existing branch")
		}
	}
	if err := t.ensureBase(ctx); err != nil {
		return "", "", err
	}
	body := prMarker + "\n\nPublished upstream release " + identity.URL + "\n\nResolved tag " + identity.Tag +
		" from " + identity.Source + ". Gentoo version " + plan.Version + "."
	draft := policy.Repository.PullRequest.Draft == nil || *policy.Repository.PullRequest.Draft
	var pr pull
	err = t.api(ctx, "POST", endpoint, map[string]any{
		"title": "Update " + policy.Category + "/" + policy.PackageName() + " to " + plan.Version,
		"body":  body, "head": owner + ":" + branch, "base": t.baseRef, "draft": draft,
	}, &pr)
	if err != nil {
		// A retry may have to recover after transient errors or concurrent calls.
		var now []pull
		if readErr := t.api(ctx, "GET", endpoint+"?"+query.Encode(), nil, &now); readErr == nil &&
			len(now) == 1 && strings.Contains(now[0].Body, prMarker) {
			return now[0].URL, "published", nil
		}
		return "", "", errors.New("overlay branch exists but pull request creation was not confirmed; rerun to recover")
	}
	if pr.URL == "" {
		return "", "", errors.New("GitHub did not return an overlay pull request URL")
	}
	return pr.URL, "published", nil
}

func (t Target) ensureBase(ctx context.Context) error {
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
	client := http.Client{Timeout: 35 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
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
