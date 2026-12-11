package goreleaser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const repo = "owner/project"
const tag = "v1.2.3"
const stableVersion = "1.2.3"
const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type releaseStub struct {
	release Published
	err     error
	latest  bool
	pre     bool
	usedTag string
}

func (p *releaseStub) ByTag(_ context.Context, _, tag string) (Published, error) {
	p.usedTag = tag
	return p.release, p.err
}
func (p *releaseStub) Latest(_ context.Context, _ string, pre bool) (Published, error) {
	p.latest, p.pre = true, pre
	return p.release, p.err
}

func published(tag string) Published {
	return Published{Repository: repo, Tag: tag, Commit: commit, Published: true,
		URL: "https://github.com/" + repo + "/releases/tag/" + tag, Assets: []Asset{{Name: "asset.tar.gz"}}}
}

func distJSON(tag, commit, version string) []byte {
	data, _ := json.Marshal(distMetadata{Tag: tag, Commit: commit, Version: version})
	return data
}

func TestReleaseIdentityResolutionMatrix(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*IdentityHints, *releaseStub)
		source    string
		dist      bool
		warning   bool
		err       string
	}{
		{"explicit historical", func(h *IdentityHints, _ *releaseStub) {
			h.ExplicitTag = tag
			h.Event = ReleaseEvent{Name: "release", Repository: repo, Tag: "v2.0.0", Ref: "refs/tags/v2.0.0", Commit: strings.Repeat("b", 40)}
			h.DistMetadata = distJSON("v2.0.0", strings.Repeat("b", 40), "2.0.0")
		}, "explicit", false, true, ""},
		{"release event", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag}
		}, "release event", false, false, ""},
		{"release event with matching ref and commit", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag,
				Ref: "refs/tags/" + tag, Commit: strings.ToUpper(commit)}
		}, "release event", false, false, ""},
		{"release tag moved after event", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag,
				Ref: "refs/tags/" + tag, Commit: strings.Repeat("b", 40)}
		}, "", false, false, "release event commit does not match"},
		{"release event and workflow ref conflict", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag,
				Ref: "refs/heads/" + tag, Commit: commit}
		}, "", false, false, "release event tag conflicts with the workflow ref"},
		{"invalid release event workflow commit", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag, Commit: "a sensitive workflow value"}
		}, "", false, false, "invalid workflow commit"},
		{"release event and matching dist", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Action: "published", Repository: repo, Tag: tag}
			h.DistMetadata = distJSON(tag, commit, stableVersion)
		}, "release event", true, false, ""},
		{"matching dist", func(h *IdentityHints, _ *releaseStub) {
			h.DistMetadata = distJSON(tag, commit, stableVersion)
			h.Checkout = Checkout{Repository: repo, Commit: commit}
		}, "GoReleaser metadata", true, false, ""},
		{"GoReleaser env", func(h *IdentityHints, _ *releaseStub) {
			h.Environment = Environment{Repository: repo, GoReleaser: tag}
		}, "GoReleaser environment", false, false, ""},
		{"GitHub tag ref", func(h *IdentityHints, _ *releaseStub) {
			h.Environment = Environment{Repository: repo, RefType: "tag", RefName: tag}
		}, "GitHub tag ref", false, false, ""},
		{"exact Git tag", func(h *IdentityHints, _ *releaseStub) {
			h.Checkout = Checkout{Repository: repo, Commit: commit, TagsAtHEAD: []string{tag}}
		}, "Git tag at HEAD", false, false, ""},
		{"latest explicit", func(h *IdentityHints, _ *releaseStub) {
			h.ExplicitTag = "latest"
		}, "opt-in latest release", false, true, ""},
		{"latest fallback", func(h *IdentityHints, _ *releaseStub) {
			h.AllowLatest = true
		}, "opt-in latest release", false, true, ""},
		{"manual branch", func(h *IdentityHints, _ *releaseStub) {
			h.Environment = Environment{Repository: repo, RefType: "branch", RefName: tag}
		}, "", false, false, "no reliable release tag"},
		{"missing metadata and release evidence", func(_ *IdentityHints, _ *releaseStub) {},
			"", false, false, "no reliable release tag"},
		{"stale dist commit", func(h *IdentityHints, _ *releaseStub) {
			h.DistMetadata = distJSON(tag, strings.Repeat("b", 40), stableVersion)
		}, "", false, false, "conflicts"},
		{"stale dist version", func(h *IdentityHints, _ *releaseStub) {
			h.DistMetadata = distJSON(tag, commit, "2.0.0")
		}, "", false, false, "conflicts"},
		{"event and dist conflict", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Repository: repo, Tag: tag}
			h.DistMetadata = distJSON("v2.0.0", commit, "2.0.0")
		}, "", false, false, "conflicts"},
		{"other repository event", func(h *IdentityHints, _ *releaseStub) {
			h.Event = ReleaseEvent{Name: "release", Repository: "owner/overlay", Tag: tag}
		}, "", false, false, "repository conflicts"},
		{"conflicting environment", func(h *IdentityHints, _ *releaseStub) {
			h.Environment = Environment{Repository: repo, GoReleaser: tag, RefType: "tag", RefName: "v2.0.0"}
		}, "", false, false, "disagree"},
		{"multiple head tags", func(h *IdentityHints, _ *releaseStub) {
			h.AllowLatest = true
			h.Checkout = Checkout{Repository: repo, Commit: commit, TagsAtHEAD: []string{tag, "v2.0.0"}}
		}, "", false, false, "multiple Git tags"},
		{"draft", func(h *IdentityHints, p *releaseStub) {
			h.ExplicitTag = tag
			p.release.Draft = true
		}, "", false, false, "identity did not match"},
		{"unpublished", func(h *IdentityHints, p *releaseStub) {
			h.ExplicitTag = tag
			p.release.Published = false
		}, "", false, false, "identity did not match"},
		{"unavailable", func(h *IdentityHints, p *releaseStub) {
			h.ExplicitTag = tag
			p.err = errors.New("a sensitive API error")
		}, "", false, false, "could not verify"},
		{"missing assets", func(h *IdentityHints, p *releaseStub) {
			h.ExplicitTag = tag
			p.release.Assets = nil
		}, "", false, false, "no downloadable assets"},
		{"latest prerelease disabled", func(h *IdentityHints, p *releaseStub) {
			h.AllowLatest = true
			p.release.Prerelease = true
		}, "", false, false, "must be stable"},
		{"latest prerelease enabled", func(h *IdentityHints, p *releaseStub) {
			h.AllowLatest, h.LatestPrerelease = true, true
			p.release = published("v1.3.0-rc1")
			p.release.Prerelease = true
		}, "opt-in latest release", false, true, ""},
		{"dist explicitly required", func(h *IdentityHints, _ *releaseStub) {
			h.ExplicitTag, h.Mode = tag, GoReleaserArtifacts
		}, "", false, false, "requires matching dist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hints := IdentityHints{Repository: repo}
			stub := &releaseStub{release: published(tag)}
			tc.configure(&hints, stub)
			got, err := ResolveIdentity(t.Context(), stub, hints)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("error = %v, expected %s", err, tc.err)
				}
				return
			}
			if err != nil || got.Identity.Source != tc.source || got.UseDist != tc.dist ||
				(len(got.Warnings) > 0) != tc.warning || got.Identity.Commit != commit || got.Identity.Tag != stub.release.Tag {
				t.Fatalf("result = %+v, err = %v", got, err)
			}
			if stub.latest && stub.pre != hints.LatestPrerelease {
				t.Fatalf("wrong prerelease policy")
			}
		})
	}
}
