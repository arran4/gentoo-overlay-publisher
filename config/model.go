// Package config describes binary ebuild and overlay preferences independently of
// the source of a release.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// Document is the versioned standalone YAML format.
type Document struct {
	Version  int             `yaml:"version" json:"version"`
	Overlays []GentooOverlay `yaml:"gentoo_overlays" json:"gentoo_overlays"`
}

// DefaultProducerName is the standard producer display name.
const DefaultProducerName = "Gentoo Overlay Publisher"

// GentooOverlay describes one package and publication destination. Its YAML
// representation keeps the flat gentoo_overlays mapping from GoReleaser.
type GentooOverlay struct {
	ID                    string   `yaml:"id,omitempty" json:"id,omitempty"`
	IDs                   []string `yaml:"ids,omitempty" json:"ids,omitempty"`
	Name                  string   `yaml:"name,omitempty" json:"name,omitempty"`
	Category              string   `yaml:"category,omitempty" json:"category,omitempty"`
	OverlayPath           string   `yaml:"overlay_path,omitempty" json:"overlay_path,omitempty"`
	VersionRepresentation string   `yaml:"version_representation,omitempty" json:"version_representation,omitempty"`
	License               string   `yaml:"license,omitempty" json:"license,omitempty"`
	Keywords              Keywords `yaml:"keywords,omitempty" json:"keywords,omitempty"`
	Bin                   *bool    `yaml:"bin,omitempty" json:"bin,omitempty"`
	Type                  string   `yaml:"type,omitempty" json:"type,omitempty"`
	// ProducerName is a display name for the program producing the package. It does not establish ownership or authentication.
	ProducerName string `yaml:"producer_name,omitempty" json:"producer_name,omitempty"`
	// GeneratedNotice is one line of comment text; nil uses the producer name in the standard notice,
	// and an explicit empty string omits it. It is not ownership evidence.
	GeneratedNotice *string `yaml:"generated_notice,omitempty" json:"generated_notice,omitempty"`
	MetadataPolicy  `yaml:",inline"`
	InstallPolicy   `yaml:",inline"`
	ReconcilePolicy `yaml:",inline"`
	PublishPolicy   `yaml:",inline"`
}

// EffectiveProducerName returns the caller-supplied producer name or the standard default.
func (g GentooOverlay) EffectiveProducerName() string {
	return cmp.Or(g.ProducerName, DefaultProducerName)
}

type MetadataPolicy struct {
	Homepage        string       `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Description     string       `yaml:"description,omitempty" json:"description,omitempty"`
	Maintainers     []Maintainer `yaml:"maintainers,omitempty" json:"maintainers,omitempty"`
	BugsTo          string       `yaml:"bugs_to,omitempty" json:"bugs_to,omitempty"`
	Upstream        Upstream     `yaml:"upstream,omitempty" json:"upstream,omitempty"`
	LongDescription string       `yaml:"long_description,omitempty" json:"long_description,omitempty"`
	UseFlags        []UseFlag    `yaml:"useflags,omitempty" json:"useflags,omitempty"`
}

type InstallPolicy struct {
	Slot                string        `yaml:"slot,omitempty" json:"slot,omitempty"`
	Restrict            *string       `yaml:"restrict,omitempty" json:"restrict,omitempty"`
	BuildDependencies   string        `yaml:"build_dependencies,omitempty" json:"build_dependencies,omitempty"`
	CompileDependencies string        `yaml:"compile_dependencies,omitempty" json:"compile_dependencies,omitempty"`
	RuntimeDependencies string        `yaml:"runtime_dependencies,omitempty" json:"runtime_dependencies,omitempty"`
	Files               []PackageFile `yaml:"files,omitempty" json:"files,omitempty"`
	SkipFilesValidation bool          `yaml:"skip_files_validation,omitempty" json:"skip_files_validation,omitempty"`
	Bindir              string        `yaml:"bindir,omitempty" json:"bindir,omitempty"`
	ExtraInstall        string        `yaml:"extra_install,omitempty" json:"extra_install,omitempty"`
	Dobin               []InstallItem `yaml:"dobin,omitempty" json:"dobin,omitempty"`
	Doconfd             []InstallItem `yaml:"doconfd,omitempty" json:"doconfd,omitempty"`
	Dodir               []string      `yaml:"dodir,omitempty" json:"dodir,omitempty"`
	Dodoc               []InstallItem `yaml:"dodoc,omitempty" json:"dodoc,omitempty"`
	Doenvd              []InstallItem `yaml:"doenvd,omitempty" json:"doenvd,omitempty"`
	Doexe               []InstallItem `yaml:"doexe,omitempty" json:"doexe,omitempty"`
	Doheader            []InstallItem `yaml:"doheader,omitempty" json:"doheader,omitempty"`
	Doinitd             []InstallItem `yaml:"doinitd,omitempty" json:"doinitd,omitempty"`
	Doins               []InstallItem `yaml:"doins,omitempty" json:"doins,omitempty"`
	Doman               []InstallItem `yaml:"doman,omitempty" json:"doman,omitempty"`
	Dosbin              []InstallItem `yaml:"dosbin,omitempty" json:"dosbin,omitempty"`
	Dosym               []InstallItem `yaml:"dosym,omitempty" json:"dosym,omitempty"`
	Systemd             []InstallItem `yaml:"systemd,omitempty" json:"systemd,omitempty"`
	Eclasses            []string      `yaml:"eclasses,omitempty" json:"eclasses,omitempty"`
}

type ReconcilePolicy struct {
	KeepVersions             int                      `yaml:"keep_versions,omitempty" json:"keep_versions,omitempty"`
	ConflictResolution       ConflictResolution       `yaml:"conflict_resolution,omitempty" json:"conflict_resolution,omitempty"`
	VersionRetentionStrategy VersionRetentionStrategy `yaml:"version_retention_strategy,omitempty" json:"version_retention_strategy,omitempty"`
	ManifestHashes           []string                 `yaml:"manifest_hashes,omitempty" json:"manifest_hashes,omitempty"`
	ThinManifests            *bool                    `yaml:"thin_manifests,omitempty" json:"thin_manifests,omitempty"`
	MetaCache                bool                     `yaml:"meta_cache,omitempty" json:"meta_cache,omitempty"`
}

type PublishPolicy struct {
	Repository            Repository   `yaml:"repository,omitempty" json:"repository,omitempty"`
	CommitAuthor          CommitAuthor `yaml:"commit_author,omitempty" json:"commit_author,omitempty"`
	CommitMessageTemplate string       `yaml:"commit_msg_template,omitempty" json:"commit_msg_template,omitempty"`
	SkipUpload            SkipUpload   `yaml:"skip_upload,omitempty" json:"skip_upload,omitempty"`
}

type UseFlag struct {
	Flag        string `yaml:"flag" json:"flag"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

type InstallItem struct {
	SrcID string   `yaml:"src_id,omitempty" json:"src_id,omitempty"`
	Src   string   `yaml:"src,omitempty" json:"src,omitempty"`
	Dst   string   `yaml:"dst,omitempty" json:"dst,omitempty"`
	Use   []string `yaml:"use,omitempty" json:"use,omitempty"`
	Archs []string `yaml:"archs,omitempty" json:"archs,omitempty"`
}

// UnmarshalYAML accepts a literal source name or the full install mapping.
// Keep strict field validation for mappings, including within preference layers.
func (i *InstallItem) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		*i = InstallItem{Src: node.Value}
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("install item must be a source string or mapping")
	}
	type item InstallItem
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	return decoder.Decode((*item)(i))
}

func (i *InstallItem) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var source string
		if err := json.Unmarshal(data, &source); err != nil {
			return err
		}
		*i = InstallItem{Src: source}
		return nil
	}
	if len(data) == 0 || data[0] != '{' {
		return fmt.Errorf("install item must be a source string or mapping")
	}
	type item InstallItem
	return json.Unmarshal(data, (*item)(i))
}

type Upstream struct {
	BugsTo    string     `yaml:"bugs_to,omitempty" json:"bugs_to,omitempty"`
	Doc       string     `yaml:"doc,omitempty" json:"doc,omitempty"`
	RemoteIDs []RemoteID `yaml:"remote_ids,omitempty" json:"remote_ids,omitempty"`
}

type RemoteID struct {
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	ID   string `yaml:"id,omitempty" json:"id,omitempty"`
}

type Maintainer struct {
	Name  string `yaml:"name,omitempty" json:"name,omitempty"`
	Email string `yaml:"email,omitempty" json:"email,omitempty"`
	Type  string `yaml:"type,omitempty" json:"type,omitempty"`
}

// CommitAuthor is the author of a Git commit.
type CommitAuthor struct {
	Name              string        `yaml:"name,omitempty" json:"name,omitempty"`
	Email             string        `yaml:"email,omitempty" json:"email,omitempty"`
	Signing           CommitSigning `yaml:"signing,omitempty" json:"signing,omitempty"`
	UseGitHubAppToken bool          `yaml:"use_github_app_token,omitempty" json:"use_github_app_token,omitempty"`
}

type CommitSigning struct {
	Enabled bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Key     string `yaml:"key,omitempty" json:"key,omitempty"`
	Program string `yaml:"program,omitempty" json:"program,omitempty"`
	Format  string `yaml:"format,omitempty" json:"format,omitempty"`
}

type Repository struct {
	Owner  string `yaml:"owner,omitempty" json:"owner,omitempty"`
	Name   string `yaml:"name,omitempty" json:"name,omitempty"`
	Branch string `yaml:"branch,omitempty" json:"branch,omitempty"`

	Git         GitRepository `yaml:"git,omitempty" json:"git,omitempty"`
	PullRequest PullRequest   `yaml:"pull_request,omitempty" json:"pull_request,omitempty"`
}

type GitRepository struct {
	URL        string `yaml:"url,omitempty" json:"url,omitempty"`
	SSHCommand string `yaml:"ssh_command,omitempty" json:"ssh_command,omitempty"`
}

type PullRequestBase struct {
	Owner  string `yaml:"owner,omitempty" json:"owner,omitempty"`
	Name   string `yaml:"name,omitempty" json:"name,omitempty"`
	Branch string `yaml:"branch,omitempty" json:"branch,omitempty"`
}

type PullRequest struct {
	Enabled *bool           `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Base    PullRequestBase `yaml:"base,omitempty" json:"base,omitempty"`
	Draft   *bool           `yaml:"draft,omitempty" json:"draft,omitempty"`
}

type PackageFile struct {
	Glob         string `yaml:"glob,omitempty" json:"glob,omitempty"`
	NameTemplate string `yaml:"name_template,omitempty" json:"name_template,omitempty"`
}

type ConflictResolution string

const (
	ConflictResolutionFail      ConflictResolution = "Fail"
	ConflictResolutionOverwrite ConflictResolution = "Overwrite"
	ConflictResolutionRevision  ConflictResolution = "Revision"
)

type VersionRetentionStrategy string

const (
	VersionRetentionStrategyKeepLatest      VersionRetentionStrategy = "keep_latest"
	VersionRetentionStrategyKeepPrereleases VersionRetentionStrategy = "keep_prereleases"
)

// Keywords accepts both the fork's single-string and string-list forms.
type Keywords []string

func (k *Keywords) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		*k = Keywords{node.Value}
		return nil
	}
	return node.Decode((*[]string)(k))
}

// SkipUpload selects when generation is permitted without remote publication.
type SkipUpload string

func (s *SkipUpload) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || (node.Tag != "!!str" && node.Tag != "!!bool") {
		return fmt.Errorf("skip_upload must be a boolean or string")
	}
	*s = SkipUpload(node.Value)
	return nil
}

func (s SkipUpload) NonPublishing(prerelease bool) bool {
	return s == "true" || s == "auto" && prerelease
}
