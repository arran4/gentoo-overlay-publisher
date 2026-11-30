package goreleaser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/release"
)

type ArchiveOptions struct {
	Config        Hints
	IDs           []string
	ArtifactIndex []byte
	Dist          fs.FS
	DistDirectory string
	// WorkingDirectory is the producer working directory for index paths.
	WorkingDirectory string
}

type AssetReader interface {
	DownloadReleaseAsset(context.Context, release.Identity, Asset) ([]byte, error)
}

type indexedArchive struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	Type   string `json:"type"`
	Extra  struct {
		ID      string   `json:"ID"`
		Wrapped string   `json:"WrappedIn"`
		Bins    []string `json:"Binaries"`
		Files   []string `json:"Files"`
	} `json:"extra"`
}

type archiveInput struct {
	asset                Asset
	id                   string
	arch                 string
	format               string
	wrapped              string
	bins                 []string
	stripBinaryDirectory *bool // nil when the archive's tagged policy is unavailable
	indexed              *indexedArchive
}

// ResolveArchives verifies public downloads and lowers only allowlisted
// GoReleaser fields into normalized archive descriptors. Releases are never built.
func ResolveArchives(ctx context.Context, reader AssetReader, selected SelectedRelease, options ArchiveOptions) (release.Release, error) {
	if reader == nil {
		return release.Release{}, errors.New("release asset reader is required")
	}
	if repo := options.Config.Release.GitHub; repo.Owner != "" || repo.Name != "" {
		if !strings.EqualFold(repo.Owner+"/"+repo.Name, selected.Identity.Repository) {
			return release.Release{}, errors.New("GoReleaser release repository hint conflicts with the selected producer")
		}
	}
	assets := make(map[string]Asset)
	for _, asset := range selected.Assets {
		if _, exists := assets[asset.Name]; exists {
			return release.Release{}, errors.New("published release contains duplicate asset names")
		}
		assets[asset.Name] = asset
	}
	var inputs []archiveInput
	var err error
	if selected.UseDist {
		inputs, err = fromIndex(selected.Identity, options, assets)
	} else {
		inputs, err = fromPublished(selected.Identity, options, assets)
	}
	if err != nil {
		return release.Release{}, err
	}
	result := release.Release{Identity: selected.Identity}
	var checksums map[string]string
	seen := make(map[[2]string]bool)
	ids := make(map[string]bool)
	slices.SortFunc(inputs, func(a, b archiveInput) int { return strings.Compare(a.asset.Name, b.asset.Name) })
	for _, input := range inputs {
		key := [2]string{input.id, input.arch}
		if seen[key] {
			return release.Release{}, fmt.Errorf("multiple Linux archives match archive ID %q on %s; select a unique GoReleaser build", input.id, input.arch)
		}
		seen[key], ids[input.id] = true, true
		if !validAssetURL(selected.Identity, input.asset) {
			return release.Release{}, errors.New("invalid public release download URL")
		}
		if input.asset.Digest == "" {
			if checksums == nil {
				checksums, err = releaseChecksums(ctx, reader, selected.Identity, assets)
				if err != nil {
					return release.Release{}, err
				}
			}
			input.asset.Digest = checksums[input.asset.Name]
			if input.asset.Digest == "" {
				return release.Release{}, errors.New("published checksum asset does not cover the selected archive")
			}
		}
		data, err := reader.DownloadReleaseAsset(ctx, selected.Identity, input.asset)
		if err != nil {
			return release.Release{}, fmt.Errorf("could not download verified public release asset %s", input.asset.Name)
		}
		archive, err := inspectArchive(input, data)
		if err != nil {
			return release.Release{}, fmt.Errorf("invalid release archive %s: %w", input.asset.Name, err)
		}
		if input.indexed != nil {
			if err := corroborateLocal(options, *input.indexed, archive); err != nil {
				return release.Release{}, err
			}
		}
		result.Archives = append(result.Archives, archive)
	}
	for _, id := range options.IDs {
		if !ids[id] {
			return release.Release{}, errors.New("configured archive ID has no matching published Linux assets")
		}
	}
	if len(result.Archives) == 0 {
		return release.Release{}, errors.New("release has no verified GoReleaser Linux binary archives; check archive IDs and formats")
	}
	return result, nil
}

var archiveName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$`)

func fromIndex(identity release.Identity, options ArchiveOptions, assets map[string]Asset) ([]archiveInput, error) {
	if options.Dist == nil || len(options.ArtifactIndex) == 0 {
		return nil, errors.New("matching dist metadata requires readable artifacts.json and local archives")
	}
	var index []indexedArchive
	if err := json.Unmarshal(options.ArtifactIndex, &index); err != nil {
		return nil, errors.New("invalid GoReleaser artifact index")
	}
	specs := make(map[string]*ArchiveHint, len(options.Config.Archives))
	for _, spec := range options.Config.Archives {
		id := spec.ID
		if id == "" {
			id = "default"
		}
		specs[id] = &spec
	}
	var result []archiveInput
	byName := make(map[string]archiveInput)
	for _, item := range index {
		if item.Type != "Archive" || item.GOOS != "linux" {
			continue
		}
		if item.Extra.ID == "" {
			item.Extra.ID = "default"
		}
		if !includeID(options, item.Extra.ID) {
			continue
		}
		asset, ok := assets[item.Name]
		format := archiveFormat(item.Name)
		if !ok || !archiveName.MatchString(item.Name) || format == "" || !validGoArch(item.GOARCH) {
			return nil, errors.New("dist archive does not match a supported published Linux release asset")
		}
		if _, duplicate := byName[item.Name]; duplicate {
			return nil, errors.New("dist artifact index lists a selected archive more than once")
		}
		input := archiveInput{asset: asset, id: item.Extra.ID, arch: item.GOARCH,
			format: format, wrapped: item.Extra.Wrapped, bins: item.Extra.Bins, indexed: &item}
		if spec := specs[item.Extra.ID]; spec != nil {
			if !supportsArchiveFormat(*spec, format) {
				return nil, errors.New("dist archive format conflicts with the tagged GoReleaser configuration")
			}
			input.stripBinaryDirectory = &spec.StripBinaryDirectory
		}
		result = append(result, input)
		byName[item.Name] = input
	}

	// If tagged hints independently identify the public archive selection, a
	// partial index must not drop a published architecture or relabel its ID.
	// Matching local bytes remain the evidence for unsupported name templates.
	published, err := fromPublished(identity, options, assets)
	if err == nil {
		for _, expected := range published {
			local, found := byName[expected.asset.Name]
			if !found {
				return nil, errors.New("dist artifact index omits a selected published Linux archive; verify it came from the selected release")
			}
			if local.arch != expected.arch || len(options.Config.Archives) > 0 && local.id != expected.id {
				return nil, errors.New("dist archive mapping conflicts with the tagged GoReleaser configuration")
			}
		}
	}
	return result, nil
}

func fromPublished(identity release.Identity, options ArchiveOptions, assets map[string]Asset) ([]archiveInput, error) {
	project := options.Config.ProjectName
	if project == "" {
		project = path.Base(identity.Repository)
	}
	if !archiveName.MatchString(project) {
		return nil, errors.New("GoReleaser project_name must identify the published archive name")
	}
	specs := options.Config.Archives
	if len(specs) == 0 {
		specs = []ArchiveHint{{ID: "default"}}
	}
	var result []archiveInput
	for _, asset := range assets {
		format := archiveFormat(asset.Name)
		if format == "" || !archiveName.MatchString(asset.Name) {
			continue
		}
		stem := strings.TrimSuffix(asset.Name, "."+format)
		var matches []archiveInput
		for _, spec := range specs {
			if spec.ID == "" {
				spec.ID = "default"
			}
			if spec.Meta || !includeID(options, spec.ID) || !supportsArchiveFormat(spec, format) {
				continue
			}
			for _, arch := range goArchitectures {
				matched, err := matchArchive(stem, spec.NameTemplate, project, identity.Version, identity.Tag, arch)
				if err != nil {
					return nil, err
				}
				if !matched {
					continue
				}
				bins, covered, err := binaryHints(options.Config.Builds, spec, project, identity, arch)
				if err != nil {
					return nil, err
				}
				if covered {
					wrapped := spec.WrapInDirectory
					switch wrapped {
					case "true":
						wrapped = stem
					case "false":
						wrapped = ""
					default:
						wrapped, err = archiveTemplate(wrapped, map[string]string{
							"ProjectName": project, "Version": identity.Version, "Tag": identity.Tag, "Os": "linux", "Arch": arch,
						})
						if err != nil {
							return nil, err
						}
					}
					matches = append(matches, archiveInput{asset: asset, id: spec.ID, arch: arch,
						format: format, bins: bins, wrapped: wrapped, stripBinaryDirectory: &spec.StripBinaryDirectory})
				}
			}
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("published asset %s has ambiguous GoReleaser archive mapping; select an archive ID or use matching dist metadata", asset.Name)
		}
		result = append(result, matches...)
	}
	return result, nil
}

func supportsArchiveFormat(spec ArchiveHint, actual string) bool {
	for _, override := range spec.FormatOverrides {
		if override.GOOS == "" || !strings.HasPrefix("linux", override.GOOS) ||
			len(override.Formats) == 0 && override.Format == "" {
			continue
		}
		return override.Format == actual || slices.Contains(override.Formats, actual)
	}
	if len(spec.Formats) == 0 && spec.Format == "" {
		return actual == "tar.gz" || actual == "tgz"
	}
	return spec.Format == actual || slices.Contains(spec.Formats, actual)
}

func includeID(options ArchiveOptions, id string) bool {
	return (len(options.IDs) == 0 || slices.Contains(options.IDs, id)) &&
		(len(options.Config.Release.IDs) == 0 || slices.Contains(options.Config.Release.IDs, id))
}

func archiveFormat(name string) string {
	for _, ext := range []string{"tar.gz", "tgz", "tar.xz", "txz", "tar", "zip"} {
		if strings.HasSuffix(name, "."+ext) {
			return ext
		}
	}
	return ""
}

var goArchitectures = []string{"386", "amd64", "arm", "arm64", "loong64", "riscv64", "s390x"}

func validGoArch(value string) bool { return slices.Contains(goArchitectures, value) }

var archivePlaceholder = regexp.MustCompile(`{{[ \t]*\.([A-Za-z][A-Za-z0-9]*)[ \t]*}}`)

func archiveTemplate(tmpl string, values map[string]string) (string, error) {
	bad := false
	result := archivePlaceholder.ReplaceAllStringFunc(tmpl, func(placeholder string) string {
		key := archivePlaceholder.FindStringSubmatch(placeholder)[1]
		value, ok := values[key]
		bad = bad || !ok
		return value
	})
	if bad || strings.Contains(result, "{{") || strings.Contains(result, "}}") {
		return "", errors.New("unsupported GoReleaser name template; use matching dist artifacts or a literal supported name")
	}
	return result, nil
}

func matchArchive(stem, tmpl, project, version, tag, arch string) (bool, error) {
	if tmpl == "" {
		expected := project + "_" + version + "_linux_" + arch
		if stem == expected {
			return true, nil
		}
		rest := strings.TrimPrefix(stem, expected+"_")
		return arch == "arm" && (rest == "5" || rest == "6" || rest == "7"), nil
	}
	if !strings.Contains(tmpl, "{{") {
		return false, errors.New("literal GoReleaser archive template needs dist metadata to prove architecture")
	}
	for _, arm := range []string{"", "5", "6", "7"} {
		if arch != "arm" && arm != "" {
			continue
		}
		value, err := archiveTemplate(tmpl, map[string]string{
			"ProjectName": project, "Version": version, "Tag": tag, "Os": "linux", "Arch": arch, "Arm": arm,
		})
		if err != nil {
			return false, err
		}
		if value == stem {
			return true, nil
		}
	}
	return false, nil
}

func binaryHints(builds []BuildHint, archive ArchiveHint, project string, identity release.Identity, arch string) ([]string, bool, error) {
	if len(builds) == 0 {
		return nil, true, nil
	}
	var bins []string
	covered := false
	restrictIDs := len(archive.IDs) > 0 || len(archive.Builds) > 0
	for _, build := range builds {
		id := build.ID
		if id == "" {
			id = project
		}
		if restrictIDs && !slices.Contains(archive.IDs, id) && !slices.Contains(archive.Builds, id) || !build.targetsLinux(arch) {
			continue
		}
		covered = true
		binary := build.Binary
		if binary == "" {
			binary = project
		}
		binary, err := archiveTemplate(binary, map[string]string{
			"ProjectName": project, "Version": identity.Version, "Tag": identity.Tag, "Os": "linux", "Arch": arch,
		})
		if err != nil {
			return nil, false, err
		}
		bins = append(bins, binary)
	}
	slices.Sort(bins)
	return slices.Compact(bins), covered, nil
}

func (build BuildHint) targetsLinux(arch string) bool {
	goBuilder := build.Builder == "" || build.Builder == "go"
	defaultGoArch := arch == "386" || arch == "amd64" || arch == "arm64"
	if goBuilder && len(build.Targets) > 0 {
		return slices.ContainsFunc(build.Targets, func(target string) bool {
			if target == "go_first_class" || target == "go_118_first_class" {
				return defaultGoArch || arch == "arm"
			}
			os, rest, _ := strings.Cut(target, "_")
			targetArch, _, _ := strings.Cut(rest, "_")
			return os == "linux" && targetArch == arch
		})
	}
	if len(build.GOOS) > 0 && !slices.Contains(build.GOOS, "linux") {
		return false
	}
	if len(build.GOARCH) > 0 {
		return slices.Contains(build.GOARCH, arch)
	}
	return !goBuilder || defaultGoArch
}
