package command

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/internal/adapters/goreleaser"
)

func runtimeHints(ctx context.Context, o options) (goreleaser.IdentityHints, string, error) {
	git := func(args ...string) []byte {
		data, err := exec.CommandContext(ctx, "git", args...).Output()
		if err != nil {
			return nil
		}
		return data
	}
	gitText := func(args ...string) string {
		return strings.TrimSpace(string(git(args...)))
	}
	repository := strings.TrimSuffix(gitText("remote", "get-url", "origin"), ".git")
	if value, ok := strings.CutPrefix(repository, "https://github.com/"); ok {
		repository = value
	} else if value, ok := strings.CutPrefix(repository, "git@github.com:"); ok {
		repository = value
	} else if value, ok := strings.CutPrefix(repository, "ssh://git@github.com/"); ok {
		repository = value
	} else {
		repository = ""
	}
	githubRepo := os.Getenv("GITHUB_REPOSITORY")
	hints := goreleaser.IdentityHints{
		Repository: o.releaseRepo, ExplicitTag: o.tag, AllowLatest: o.allowLatest, LatestPrerelease: o.allowPrerelease,
		Mode: goreleaser.SourceMode(o.source), Checkout: goreleaser.Checkout{Repository: repository, Commit: gitText("rev-parse", "HEAD")},
		Environment: goreleaser.Environment{
			Repository: githubRepo, RefType: os.Getenv("GITHUB_REF_TYPE"),
			RefName: os.Getenv("GITHUB_REF_NAME"), GoReleaser: os.Getenv("GORELEASER_CURRENT_TAG"),
		},
	}
	if hints.Environment.Repository == "" {
		hints.Environment.Repository = repository
	}
	if tags := gitText("tag", "--points-at", "HEAD"); tags != "" {
		hints.Checkout.TagsAtHEAD = strings.Split(tags, "\n")
	}
	if hints.Repository == "" {
		hints.Repository = githubRepo
		if hints.Repository == "" {
			hints.Repository = repository
		}
	}
	if hints.Repository == "" {
		return hints, "", errors.New("provide --release-repository owner/name or run from the producer checkout")
	}
	if os.Getenv("GITHUB_EVENT_NAME") == "release" {
		var payload struct {
			Action     string `json:"action"`
			Repository struct {
				Name string `json:"full_name"`
			} `json:"repository"`
			Release struct {
				Tag string `json:"tag_name"`
			} `json:"release"`
		}
		data, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH"))
		if err != nil || json.Unmarshal(data, &payload) != nil {
			if o.tag == "" {
				return hints, "", errors.New("could not read GitHub release event identity; pass --tag to select an existing release")
			}
		} else {
			if o.tag == "" && payload.Release.Tag != "" && githubRepo != "" && !strings.EqualFold(githubRepo, payload.Repository.Name) {
				return hints, "", errors.New("GitHub release event repository differs from the workflow repository; pass --tag to select an existing release")
			}
			hints.Event = goreleaser.ReleaseEvent{
				Name: "release", Action: payload.Action, Repository: payload.Repository.Name, Tag: payload.Release.Tag,
				Ref: os.Getenv("GITHUB_REF"), Commit: os.Getenv("GITHUB_SHA"),
			}
		}
	}
	dist := o.dist
	if dist == "" {
		dist = "dist"
		if hints.Mode != goreleaser.PublishedAssets && hints.Checkout.Commit != "" &&
			strings.EqualFold(hints.Checkout.Repository, hints.Repository) {
			configured := goreleaser.LocalDistHint(o.goreleaserConfig, func(name string) []byte {
				return git("show", "HEAD:./"+name)
			})
			if filepath.IsLocal(configured) && !strings.ContainsAny(configured, "{}\x00\r\n") {
				dist = configured
			}
		}
	}
	dist = filepath.Clean(dist)
	if hints.Mode == goreleaser.PublishedAssets && o.tag != "" {
		return hints, dist, nil
	}
	data, err := readDistMetadata(dist)
	switch {
	case err == nil:
		hints.DistMetadata = data
	case errors.Is(err, fs.ErrNotExist), hints.Mode == goreleaser.PublishedAssets:
	case o.tag != "" && hints.Mode != goreleaser.GoReleaserArtifacts:
		// Present but unusable evidence is ignored with a warning for an
		// explicit tag, just like unrelated metadata from a different release.
		hints.DistMetadata = []byte{}
	default:
		return hints, "", errors.New("could not read GoReleaser metadata")
	}
	return hints, dist, nil
}

func readDistMetadata(dist string) ([]byte, error) {
	root, err := os.OpenRoot(dist)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return fs.ReadFile(root.FS(), "metadata.json")
}
