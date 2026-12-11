package goreleaser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/release"
)

// Asset is a release asset as reported by the source provider. Its URL, size
// and digest still have to be checked against the publicly downloadable bytes.
type Asset struct {
	Name   string
	URL    string
	Size   int64
	Digest string
}

// Published contains facts corroborated by the source provider. Repository is
// the release repository and Commit is the peeled commit at Tag.
type Published struct {
	Repository string
	Tag        string
	Commit     string
	URL        string
	Draft      bool
	Published  bool
	Prerelease bool
	Assets     []Asset
}

type PublishedReleases interface {
	ByTag(context.Context, string, string) (Published, error)
	Latest(context.Context, string, bool) (Published, error)
}

type ReleaseEvent struct {
	Name       string
	Action     string
	Repository string
	Tag        string
	Ref        string
	Commit     string
}

type Checkout struct {
	Repository string
	Commit     string
	TagsAtHEAD []string
}

type Environment struct {
	Repository string
	GoReleaser string
	RefType    string
	RefName    string
}

type SourceMode string

const (
	Auto                SourceMode = ""
	PublishedAssets     SourceMode = "github-release"
	GoReleaserArtifacts SourceMode = "goreleaser-artifacts"
)

type IdentityHints struct {
	Repository       string
	ExplicitTag      string
	Event            ReleaseEvent
	DistMetadata     []byte
	Mode             SourceMode
	Environment      Environment
	Checkout         Checkout
	AllowLatest      bool
	LatestPrerelease bool
}

type distMetadata struct {
	ProjectName string `json:"project_name"`
	Tag         string `json:"tag"`
	Version     string `json:"version"`
	Commit      string `json:"commit"`
}

type SelectedRelease struct {
	Identity release.Identity
	Assets   []Asset
	UseDist  bool
	Notes    []string
	Warnings []string
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var tagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+./-]*$`)
var releaseVersionPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+.-]*$`)

// ResolveIdentity selects one published tag and corroborates all evidence that
// can contribute to that release. Explicit tag selection may ignore current
// context. Artifact data is never a tag source.
func ResolveIdentity(ctx context.Context, provider PublishedReleases, hints IdentityHints) (SelectedRelease, error) {
	if !repoPattern.MatchString(hints.Repository) || strings.Contains(hints.Repository, "..") {
		return SelectedRelease{}, errors.New("select a verified source repository in owner/name form")
	}
	if provider == nil {
		return SelectedRelease{}, errors.New("published release provider is required")
	}
	switch hints.Mode {
	case Auto, "auto", PublishedAssets, GoReleaserArtifacts:
	default:
		return SelectedRelease{}, errors.New("source mode must be auto, github-release or goreleaser-artifacts")
	}
	var result SelectedRelease
	var dist distMetadata
	hasDist := hints.DistMetadata != nil
	distValid := hasDist && json.Unmarshal(hints.DistMetadata, &dist) == nil &&
		validTag(dist.Tag) && releaseVersionPattern.MatchString(dist.Version) && commitID.MatchString(dist.Commit)
	explicit := hints.ExplicitTag != ""
	tag, source := hints.ExplicitTag, "explicit"
	latest := tag == "latest"
	if !explicit {
		tag, source = "", ""
		if hints.Event.Name == "release" && hints.Event.Tag != "" {
			if !strings.EqualFold(hints.Event.Repository, hints.Repository) {
				return SelectedRelease{}, errors.New("release event repository conflicts with the selected producer; use an explicit tag for a different source")
			}
			if hints.Event.Action != "" && hints.Event.Action != "published" && hints.Event.Action != "released" && hints.Event.Action != "prereleased" {
				return SelectedRelease{}, errors.New("release event is not a publication event")
			}
			if hints.Event.Ref != "" && hints.Event.Ref != "refs/tags/"+hints.Event.Tag {
				return SelectedRelease{}, errors.New("release event tag conflicts with the workflow ref; verify the event or specify --tag")
			}
			if hints.Event.Commit != "" && !commitID.MatchString(hints.Event.Commit) {
				return SelectedRelease{}, errors.New("release event has an invalid workflow commit")
			}
			tag, source = hints.Event.Tag, "release event"
		} else {
			result.Notes = append(result.Notes, "no published release event tag")
		}
		if tag == "" {
			switch {
			case distValid:
				tag, source = dist.Tag, "GoReleaser metadata"
			case !hasDist:
				result.Notes = append(result.Notes, "GoReleaser metadata is unavailable")
			default:
				return SelectedRelease{}, errors.New("GoReleaser metadata must contain a valid tag, version and commit; use --tag for historical releases")
			}
		}
		if tag == "" {
			if strings.EqualFold(hints.Environment.Repository, hints.Repository) {
				envTag := hints.Environment.GoReleaser
				refTag := ""
				if hints.Environment.RefType == "tag" {
					refTag = hints.Environment.RefName
				}
				if envTag != "" && refTag != "" && envTag != refTag {
					return SelectedRelease{}, errors.New("GoReleaser environment and GitHub tag ref disagree; specify --tag")
				}
				if envTag != "" {
					tag, source = envTag, "GoReleaser environment"
				} else if refTag != "" {
					tag, source = refTag, "GitHub tag ref"
				}
			}
			if tag == "" {
				result.Notes = append(result.Notes, "no trusted producer tag environment")
			}
		}
		if tag == "" && strings.EqualFold(hints.Checkout.Repository, hints.Repository) && commitID.MatchString(hints.Checkout.Commit) {
			switch len(hints.Checkout.TagsAtHEAD) {
			case 0:
				result.Notes = append(result.Notes, "no Git tag at the producer checkout commit")
			case 1:
				tag, source = hints.Checkout.TagsAtHEAD[0], "Git tag at HEAD"
			default:
				return SelectedRelease{}, errors.New("multiple Git tags point at the checkout; specify --tag")
			}
		}
		if tag == "" {
			if !hints.AllowLatest {
				return SelectedRelease{}, errors.New("no reliable release tag; use --tag or opt in to --allow-latest")
			}
			latest = true
		}
	}
	var published Published
	var err error
	if latest {
		published, err = provider.Latest(ctx, hints.Repository, hints.LatestPrerelease)
		source = "opt-in latest release"
		tag = published.Tag
	} else {
		if !validTag(tag) {
			return SelectedRelease{}, errors.New("invalid release tag")
		}
		published, err = provider.ByTag(ctx, hints.Repository, tag)
	}
	if err != nil {
		const failure = "could not verify a published release for the selected tag and repository"
		if errors.Is(err, fs.ErrNotExist) {
			return SelectedRelease{}, errors.New(failure + ". Verify that the release is published and check the source repository, tag and source token access")
		}
		return SelectedRelease{}, sourceReadFailure(failure, err)
	}
	if !published.Published || published.Draft || !validTag(tag) || tag != published.Tag ||
		!strings.EqualFold(hints.Repository, published.Repository) || !commitID.MatchString(published.Commit) ||
		!validReleaseURL(published.URL, hints.Repository, tag) {
		return SelectedRelease{}, errors.New("published release identity did not match the selected tag, source repository and Git commit")
	}
	if len(published.Assets) == 0 {
		return SelectedRelease{}, errors.New("published release has no downloadable assets")
	}
	if latest {
		if published.Prerelease && !hints.LatestPrerelease {
			return SelectedRelease{}, errors.New("latest release must be stable unless prereleases are explicitly enabled")
		}
		result.Warnings = append(result.Warnings, fmt.Sprintf("latest release selected %s and may differ from the original workflow ref", tag))
	}
	if source == "Git tag at HEAD" && !strings.EqualFold(hints.Checkout.Commit, published.Commit) {
		return SelectedRelease{}, errors.New("checkout commit does not match the selected published Git tag")
	}
	if source == "release event" && hints.Event.Commit != "" && !strings.EqualFold(hints.Event.Commit, published.Commit) {
		return SelectedRelease{}, errors.New("release event commit does not match the current published tag; verify the tag or specify --tag")
	}
	v := strings.TrimPrefix(tag, "v")
	if hasDist && (hints.Mode != PublishedAssets || source == "GoReleaser metadata") {
		matches := distValid && dist.Tag == tag && strings.EqualFold(dist.Commit, published.Commit) &&
			dist.Version == v &&
			(hints.Checkout.Repository == "" || strings.EqualFold(hints.Checkout.Repository, hints.Repository)) &&
			(hints.Checkout.Commit == "" || strings.EqualFold(hints.Checkout.Commit, published.Commit))
		switch {
		case matches:
			result.UseDist = hints.Mode != PublishedAssets
			v = dist.Version
		case hints.Mode == GoReleaserArtifacts || !explicit:
			return SelectedRelease{}, errors.New("GoReleaser metadata conflicts with the selected release tag, version, commit or producer; use --tag with github-release for a historical run")
		default:
			result.Warnings = append(result.Warnings, "ignored unrelated GoReleaser dist data for the explicitly selected release")
		}
	}
	if hints.Mode == GoReleaserArtifacts && !result.UseDist {
		return SelectedRelease{}, errors.New("goreleaser-artifacts requires matching dist/metadata.json")
	}
	if !releaseVersionPattern.MatchString(v) {
		return SelectedRelease{}, errors.New("selected tag needs a release version that can be represented in Gentoo")
	}
	result.Identity = release.Identity{
		Repository: hints.Repository, Tag: tag, Version: v, Commit: published.Commit,
		URL: published.URL, Prerelease: published.Prerelease, Source: source,
	}
	result.Assets = published.Assets
	return result, nil
}

func validTag(tag string) bool {
	return tagPattern.MatchString(tag) && !strings.Contains(tag, "..") && !strings.Contains(tag, "//") &&
		!strings.HasPrefix(tag, "refs/") && !strings.HasSuffix(tag, "/")
}

func validReleaseURL(raw, repo, tag string) bool {
	u, err := url.Parse(raw)
	pathPrefix := "/" + repo + "/releases/tag/"
	return err == nil && u.Scheme == "https" && u.Host == "github.com" && u.User == nil &&
		u.RawQuery == "" && u.Fragment == "" &&
		strings.HasPrefix(strings.ToLower(u.Path), strings.ToLower(pathPrefix)) &&
		u.Path[len(pathPrefix):] == tag
}
