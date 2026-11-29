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
	git := func(args ...string) string {
		data, err := exec.CommandContext(ctx, "git", args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(data))
	}
	repository := strings.TrimSuffix(git("remote", "get-url", "origin"), ".git")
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
		Mode: goreleaser.SourceMode(o.source), Checkout: goreleaser.Checkout{Repository: repository, Commit: git("rev-parse", "HEAD")},
		Environment: goreleaser.Environment{
			Repository: githubRepo, RefType: os.Getenv("GITHUB_REF_TYPE"),
			RefName: os.Getenv("GITHUB_REF_NAME"), GoReleaser: os.Getenv("GORELEASER_CURRENT_TAG"),
		},
	}
	if hints.Environment.Repository == "" {
		hints.Environment.Repository = repository
	}
	if tags := git("tag", "--points-at", "HEAD"); tags != "" {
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
			hints.Event = goreleaser.ReleaseEvent{Name: "release", Action: payload.Action, Repository: payload.Repository.Name, Tag: payload.Release.Tag}
		}
	}
	dist := o.dist
	if dist == "" {
		dist = "dist"
	}
	dist = filepath.ToSlash(filepath.Clean(dist))
	if data, err := os.ReadFile(filepath.Join(dist, "metadata.json")); err == nil {
		hints.DistMetadata = data
	} else if !errors.Is(err, fs.ErrNotExist) && o.source != "github-release" {
		return hints, "", errors.New("could not read GoReleaser metadata")
	}
	return hints, dist, nil
}
