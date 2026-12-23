package config

import (
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Context supplies trusted release facts for the supported literal placeholders.
// These values come from the caller after verifying the published release.
type Context struct {
	ProjectName   string
	Tag           string
	Version       string
	GentooVersion string
}

// Resolved contains effective preferences and their field-level sources.
// Provenance keys are YAML paths. Values are labels supplied when loading layers.
type Resolved struct {
	GentooOverlay
	Provenance map[string]string
}

// Resolve applies layers from lowest to highest precedence. Pass overlay
// conventions first, followed by GoReleaser, publisher YAML and explicit inputs.
// Use a higher layer with a matching ID to redirect an existing entry.
func Resolve(context Context, layers ...Layer) ([]Resolved, error) {
	type entry struct {
		policy *yaml.Node
		match  GentooOverlay
		source map[string]string
	}
	var entries []entry
	for _, layer := range layers {
		seenIDs := make(map[string]bool)
		seenDestinations := make(map[string]bool)
		seenMatches := make(map[int]bool)
		for i, policy := range layer.entries {
			value := decodeEntry(policy)
			if err := expandIdentity(&value, context); err != nil {
				return nil, fmt.Errorf("%s: gentoo_overlays[%d]: %w", layer.label, i, err)
			}
			if value.ID != "" && seenIDs[value.ID] {
				return nil, fmt.Errorf("%s: duplicate gentoo_overlays id at entry %d", layer.label, i)
			}
			seenIDs[value.ID] = true
			destination := value.destinationKey()
			if destination != "" && seenDestinations[destination] {
				return nil, fmt.Errorf("%s: duplicate package destination at entry %d", layer.label, i)
			}
			seenDestinations[destination] = true
			match := -1
			for j, previous := range entries {
				if sameEntry(value, previous.match) {
					if match >= 0 {
						return nil, fmt.Errorf("%s: ambiguous match for gentoo_overlays[%d]; use its unique id", layer.label, i)
					}
					match = j
				}
			}
			if match < 0 {
				match = len(entries)
				entries = append(entries, entry{source: make(map[string]string)})
			}
			if seenMatches[match] {
				return nil, fmt.Errorf("%s: entries select the same package at entry %d", layer.label, i)
			}
			seenMatches[match] = true
			target := &entries[match]
			target.policy = mergeFields(target.policy, policy, "", layer.label, target.source)
			target.match = decodeEntry(target.policy)
			if err := expandIdentity(&target.match, context); err != nil {
				return nil, fmt.Errorf("%s: gentoo_overlays[%d]: %w", layer.label, i, err)
			}
		}
	}

	if len(entries) == 0 {
		entries = append(entries, entry{source: make(map[string]string)})
	}
	var result []Resolved
	ids := make(map[string]bool)
	destinations := make(map[string]bool)
	for i, candidate := range entries {
		value := candidate.match
		if err := resolvePolicy(&value, context, candidate.source); err != nil {
			return nil, fmt.Errorf("gentoo_overlays[%d]: %w", i, err)
		}
		if ids[value.ID] {
			return nil, fmt.Errorf("gentoo_overlays[%d]: duplicate resolved id; assign distinct ids", i)
		}
		ids[value.ID] = true
		dest := value.destinationKey()
		if destinations[dest] {
			return nil, fmt.Errorf("gentoo_overlays[%d]: duplicate resolved package destination", i)
		}
		destinations[dest] = true
		result = append(result, Resolved{GentooOverlay: value, Provenance: candidate.source})
	}
	return result, nil
}

func sameEntry(current, earlier GentooOverlay) bool {
	if current.ID != "" && earlier.ID != "" && current.ID == earlier.ID {
		return true
	}
	if current.ID == "default" && earlier.ID == "" {
		return true
	}
	if current.Name == "" || earlier.Name == "" || current.PackageName() != earlier.PackageName() ||
		current.OverlayPath != earlier.OverlayPath {
		return false
	}
	if current.ID != "" && earlier.ID != "" && current.ID != earlier.ID {
		return false
	}
	return defaultCategory(current.Category) == defaultCategory(earlier.Category) &&
		strings.EqualFold(current.Repository.Owner, earlier.Repository.Owner) &&
		strings.EqualFold(current.Repository.Name, earlier.Repository.Name) &&
		current.Repository.Branch == earlier.Repository.Branch &&
		current.Repository.Git.URL == earlier.Repository.Git.URL
}

func defaultCategory(category string) string {
	if category == "" {
		return "app-misc"
	}
	return category
}

func mergeFields(base, patch *yaml.Node, prefix, label string, sources map[string]string) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if base != nil && base.Kind == yaml.MappingNode {
		out.Content = append(out.Content, base.Content...)
	}
	for key, value := range pairs(patch) {
		name := prefix + key.Value
		if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
			delete(sources, name)
			value = mergeFields(field(out, key.Value), value, name+".", label, sources)
		} else {
			maps.DeleteFunc(sources, func(k, _ string) bool { return strings.HasPrefix(k, name+".") })
			sources[name] = label
		}
		replaced := false
		for i := 0; i < len(out.Content); i += 2 {
			if out.Content[i].Value == key.Value {
				out.Content[i+1] = value
				replaced = true
				break
			}
		}
		if !replaced {
			out.Content = append(out.Content, key, value)
		}
	}
	return out
}

// PackageName applies the fork's binary-package naming rule.
func (c GentooOverlay) PackageName() string {
	if strings.HasSuffix(c.Name, "-bin") {
		return c.Name
	}
	return c.Name + "-bin"
}

// PackageDir is the repository-relative path of the resolved package.
func (c Resolved) PackageDir() string {
	return path.Join(c.OverlayPath, c.Category, c.PackageName())
}

func (c GentooOverlay) destinationKey() string {
	if c.Name == "" {
		return ""
	}
	repo := c.Repository
	return strings.Join([]string{
		strings.ToLower(repo.Owner), strings.ToLower(repo.Name), repo.Git.URL,
		repo.Branch, c.OverlayPath, defaultCategory(c.Category), c.PackageName(),
	}, "\x00")
}

func expandIdentity(c *GentooOverlay, context Context) error {
	for _, f := range []struct {
		key   string
		value *string
	}{
		{"name", &c.Name}, {"category", &c.Category}, {"overlay_path", &c.OverlayPath},
		{"repository.owner", &c.Repository.Owner}, {"repository.name", &c.Repository.Name},
		{"repository.branch", &c.Repository.Branch}, {"repository.git.url", &c.Repository.Git.URL},
		{"repository.pull_request.base.owner", &c.Repository.PullRequest.Base.Owner},
		{"repository.pull_request.base.name", &c.Repository.PullRequest.Base.Name},
		{"repository.pull_request.base.branch", &c.Repository.PullRequest.Base.Branch},
	} {
		resolved, err := context.expand(*f.value)
		if err != nil {
			return fmt.Errorf("%s: %w", f.key, err)
		}
		*f.value = resolved
	}
	return nil
}

var literalPlaceholder = regexp.MustCompile(`{{[ \t]*\.([A-Za-z][A-Za-z0-9]*)[ \t]*}}`)

func (c Context) expand(value string) (string, error) {
	var err error
	result := literalPlaceholder.ReplaceAllStringFunc(value, func(match string) string {
		switch literalPlaceholder.FindStringSubmatch(match)[1] {
		case "ProjectName":
			return c.ProjectName
		case "Tag":
			return c.Tag
		case "Version":
			if c.GentooVersion != "" {
				return c.GentooVersion
			}
			return c.Version
		case "GentooVersion":
			return c.GentooVersion
		default:
			err = fmt.Errorf("unsupported placeholder; use a literal or a supported release placeholder")
			return ""
		}
	})
	if strings.Contains(result, "{{") || strings.Contains(result, "}}") {
		return "", fmt.Errorf("unsupported template expression; use a literal or a supported release placeholder")
	}
	return result, err
}

func resolvePolicy(c *GentooOverlay, context Context, sources map[string]string) error {
	if c.ProducerName != "" && (strings.TrimSpace(c.ProducerName) == "" || strings.ContainsFunc(c.ProducerName, unicode.IsControl)) {
		return fmt.Errorf("producer_name must be a nonblank single line without control characters")
	}
	for _, f := range []struct {
		key   string
		value *string
	}{
		{"homepage", &c.Homepage}, {"description", &c.Description}, {"license", &c.License},
		{"bugs_to", &c.BugsTo}, {"upstream.bugs_to", &c.Upstream.BugsTo}, {"upstream.doc", &c.Upstream.Doc},
		{"long_description", &c.LongDescription}, {"commit_msg_template", &c.CommitMessageTemplate},
		{"extra_install", &c.ExtraInstall},
	} {
		resolved, err := context.expand(*f.value)
		if err != nil {
			return fmt.Errorf("%s: %w", f.key, err)
		}
		*f.value = resolved
	}

	setDefault := func(key string, value *string, fallback string) {
		if *value == "" {
			*value = fallback
			if sources[key] == "" {
				sources[key] = "default"
			}
		}
	}
	setDefault("id", &c.ID, "default")
	setDefault("name", &c.Name, context.ProjectName)
	if !packageComponent.MatchString(c.Name) {
		return fmt.Errorf("name must be a Gentoo package name; supply name or a verified project name")
	}
	setDefault("category", &c.Category, "app-misc")
	if !packageComponent.MatchString(c.Category) {
		return fmt.Errorf("category must be a Gentoo category")
	}
	if c.OverlayPath != "" && (!validPath(c.OverlayPath) || path.IsAbs(c.OverlayPath)) {
		return fmt.Errorf("overlay_path must be relative and remain within the overlay")
	}
	if strings.TrimSpace(c.License) == "" {
		return fmt.Errorf("license is required; supply the Gentoo LICENSE expression")
	}
	setDefault("description", &c.Description, c.Name)
	setDefault("bindir", &c.Bindir, "/usr/bin")
	if !path.IsAbs(c.Bindir) || !validPath(c.Bindir) {
		return fmt.Errorf("bindir must be an absolute installation path without traversal")
	}
	setDefault("type", &c.Type, "bin")
	if c.Type != "bin" || c.Bin != nil && !*c.Bin {
		return fmt.Errorf("only binary packages are supported; use type: bin")
	}
	if c.Bin == nil {
		binary := true
		c.Bin = &binary
		if sources["bin"] == "" {
			sources["bin"] = "default"
		}
	}
	setDefault("version_representation", &c.VersionRepresentation, "gentoo-version")
	if c.VersionRepresentation != "gentoo-version" {
		return fmt.Errorf("unsupported version_representation; use gentoo-version")
	}
	if c.ConflictResolution == "" {
		c.ConflictResolution = ConflictResolutionRevision
		if sources["conflict_resolution"] == "" {
			sources["conflict_resolution"] = "default"
		}
	}
	switch c.ConflictResolution {
	case ConflictResolutionFail, ConflictResolutionOverwrite, ConflictResolutionRevision:
	default:
		return fmt.Errorf("conflict_resolution must be Fail, Overwrite or Revision")
	}
	if c.KeepVersions < 0 {
		return fmt.Errorf("keep_versions must be nonnegative")
	}
	switch c.VersionRetentionStrategy {
	case "":
		if c.KeepVersions > 0 {
			return fmt.Errorf("version_retention_strategy is required with keep_versions")
		}
	case VersionRetentionStrategyKeepLatest, VersionRetentionStrategyKeepPrereleases:
	default:
		return fmt.Errorf("version_retention_strategy must be keep_latest or keep_prereleases")
	}
	for i := range c.Maintainers {
		if c.Maintainers[i].Type == "" {
			c.Maintainers[i].Type = "person"
		}
		switch c.Maintainers[i].Type {
		case "person", "project":
		default:
			return fmt.Errorf("maintainers[%d].type must be person or project", i)
		}
	}
	switch c.SkipUpload {
	case "", "false", "true", "auto":
	default:
		return fmt.Errorf("skip_upload must be true, false or auto")
	}
	if c.Repository.PullRequest.Enabled == nil {
		enabled := true
		c.Repository.PullRequest.Enabled = &enabled
		if sources["repository.pull_request.enabled"] == "" {
			sources["repository.pull_request.enabled"] = "default"
		}
	}
	if c.Repository.PullRequest.Draft == nil {
		draft := true
		c.Repository.PullRequest.Draft = &draft
		if sources["repository.pull_request.draft"] == "" {
			sources["repository.pull_request.draft"] = "default"
		}
	}
	return validateCredentials(*c)
}

var packageComponent = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+.-]*$`)

func validPath(value string) bool {
	if strings.ContainsAny(value, "\\\x00\r\n") || path.Clean(value) != value {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == ".." || segment == "." || segment == ".git" {
			return false
		}
	}
	return true
}

var scpGitURL = regexp.MustCompile(`^git@[a-zA-Z0-9.-]+:[a-zA-Z0-9_./-]+$`)

func validateCredentials(c GentooOverlay) error {
	raw := c.Repository.Git.URL
	if raw != "" {
		u, err := url.Parse(raw)
		isSCPStyle := scpGitURL.MatchString(raw)
		if !isSCPStyle && (err != nil || u.RawQuery != "" || u.Fragment != "" ||
			u.User != nil && (u.Scheme != "ssh" || u.User.String() != "git")) {
			return fmt.Errorf("repository.git.url must not contain credentials, query parameters or fragments")
		}
	}
	if key := c.CommitAuthor.Signing.Key; strings.ContainsAny(key, "\r\n") || strings.Contains(key, "PRIVATE KEY") {
		return fmt.Errorf("commit_author.signing.key must identify a runtime key")
	}
	return nil
}
