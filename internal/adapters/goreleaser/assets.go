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
	GOARM  string `json:"goarm"`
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
	arm                  string
	format               string
	wrapped              string
	bins                 []string
	conditionalBins      []string
	checksum             publishedChecksum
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
	checksums := releaseChecksums{identity: selected.Identity, hints: options.Config, assets: assets}
	seen := make(map[[2]string]bool)
	ids := make(map[string]bool)
	slices.SortFunc(inputs, func(a, b archiveInput) int { return strings.Compare(a.asset.Name, b.asset.Name) })
	for _, input := range inputs {
		key := [2]string{input.id, input.arch}
		if seen[key] {
			return release.Release{}, fmt.Errorf("multiple Linux archives match archive ID %q on %s; select a unique GoReleaser build", input.id, input.arch)
		}
		seen[key], ids[input.id] = true, true
		if !selected.UseDist && len(input.conditionalBins) > 0 {
			return release.Release{}, errors.New("templated GoReleaser build skip requires matching dist artifact metadata")
		}
		if !validAssetURL(selected.Identity, input.asset) {
			return release.Release{}, errors.New("invalid public release download URL")
		}
		if input.asset.Digest == "" {
			input.checksum, err = checksums.forArchive(ctx, reader, input.asset.Name)
			if err != nil {
				return release.Release{}, err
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
	byName := make(map[string]int)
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
		if item.GOARM != "" && (item.GOARCH != "arm" || !validGoARM(item.GOARM)) {
			return nil, errors.New("dist archive has an unsupported ARM version")
		}
		if _, duplicate := byName[item.Name]; duplicate {
			return nil, errors.New("dist artifact index lists a selected archive more than once")
		}
		input := archiveInput{asset: asset, id: item.Extra.ID, arch: item.GOARCH, arm: item.GOARM,
			format: format, wrapped: item.Extra.Wrapped, bins: item.Extra.Bins, indexed: &item}
		if spec := specs[item.Extra.ID]; spec != nil {
			if !supportsArchiveFormat(*spec, format) {
				return nil, errors.New("dist archive format conflicts with the tagged GoReleaser configuration")
			}
			input.stripBinaryDirectory = &spec.StripBinaryDirectory
		}
		byName[item.Name] = len(result)
		result = append(result, input)
	}

	// When tagged hints independently identify the public archives, corroborate
	// both the selection and the archive layout against the index.
	// Matching local bytes remain the evidence for unsupported name templates.
	published, err := fromPublished(identity, options, assets)
	if err == nil {
		for _, expected := range published {
			i, found := byName[expected.asset.Name]
			if !found {
				return nil, errors.New("dist artifact index omits a selected published Linux archive; verify it came from the selected release")
			}
			local := &result[i]
			if local.arch != expected.arch || len(options.Config.Archives) > 0 && local.id != expected.id {
				return nil, errors.New("dist archive mapping conflicts with the tagged GoReleaser configuration")
			}
			if local.arm != "" && expected.arm != "" && local.arm != expected.arm {
				return nil, errors.New("dist ARM version conflicts with the published archive name")
			}
			spec := specs[local.id]
			if expected.arm == "" && local.arm != "" {
				// The asset name may omit GOARM even when binary or wrapper
				// templates need it. Evaluate them using the matching index.
				layout := ArchiveHint{}
				if spec != nil {
					layout = *spec
				}
				expected.arm = local.arm
				covered, err := expected.applyTaggedLayout(identity, options.Config, layout)
				if err != nil {
					return nil, err
				}
				if !covered {
					return nil, errors.New("dist ARM version conflicts with the tagged GoReleaser build targets")
				}
			}
			if local.arm == "" {
				local.arm = expected.arm
			}
			if spec != nil && strings.TrimSuffix(local.wrapped, "/") != strings.TrimSuffix(expected.wrapped, "/") {
				return nil, errors.New("dist archive wrapper conflicts with the tagged GoReleaser configuration")
			}
			strip := expected.stripBinaryDirectory != nil && *expected.stripBinaryDirectory
			if len(expected.conditionalBins) > 0 {
				if len(local.bins) == 0 {
					return nil, errors.New("templated GoReleaser build skip requires binary names in the matching dist artifact index")
				}
				indexed := normalizedBinaryPaths(local.bins, strip)
				required := normalizedBinaryPaths(expected.bins, strip)
				conditional := normalizedBinaryPaths(expected.conditionalBins, strip)
				if slices.ContainsFunc(required, func(name string) bool { return !slices.Contains(indexed, name) }) ||
					slices.ContainsFunc(indexed, func(name string) bool {
						return !slices.Contains(required, name) && !slices.Contains(conditional, name)
					}) {
					return nil, errors.New("dist archive binaries conflict with the tagged GoReleaser configuration")
				}
			} else if len(expected.bins) > 0 {
				if len(local.bins) > 0 && !slices.Equal(normalizedBinaryPaths(local.bins, strip), normalizedBinaryPaths(expected.bins, strip)) {
					return nil, errors.New("dist archive binaries conflict with the tagged GoReleaser configuration")
				}
				local.bins = expected.bins
				local.stripBinaryDirectory = expected.stripBinaryDirectory
			}
		}
	}
	return result, nil
}

func (hints Hints) releaseProjectName(repository string) string {
	if hints.ProjectName != "" {
		return hints.ProjectName
	}
	return path.Base(repository)
}

func (input *archiveInput) applyTaggedLayout(identity release.Identity, hints Hints, spec ArchiveHint) (bool, error) {
	project := hints.releaseProjectName(identity.Repository)
	bins, conditional, covered, err := binaryHints(hints.Builds, spec, project, identity, input.arch, input.arm)
	if err != nil || !covered {
		return false, err
	}
	wrapped := spec.WrapInDirectory
	switch wrapped {
	case "true":
		wrapped = strings.TrimSuffix(input.asset.Name, "."+input.format)
	case "false":
		wrapped = ""
	default:
		wrapped, err = archiveTemplate(wrapped, archiveTemplateValues(project, identity, input.arch, input.arm))
		if err != nil {
			return false, err
		}
	}
	input.bins, input.conditionalBins, input.wrapped = bins, conditional, wrapped
	input.stripBinaryDirectory = &spec.StripBinaryDirectory
	return true, nil
}

func fromPublished(identity release.Identity, options ArchiveOptions, assets map[string]Asset) ([]archiveInput, error) {
	project := options.Config.releaseProjectName(identity.Repository)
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
				arm, matched, err := matchArchive(stem, spec.NameTemplate, project, identity, arch)
				if err != nil {
					return nil, err
				}
				if !matched {
					continue
				}
				input := archiveInput{asset: asset, id: spec.ID, arch: arch, arm: arm, format: format}
				covered, err := input.applyTaggedLayout(identity, options.Config, spec)
				if err != nil {
					return nil, err
				}
				if covered {
					matches = append(matches, input)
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

func validGoARM(version string) bool { return version == "5" || version == "6" || version == "7" }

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

func archiveTemplateValues(project string, identity release.Identity, arch, arm string) map[string]string {
	return map[string]string{
		"ProjectName": project, "Version": identity.Version, "Tag": identity.Tag, "Os": "linux", "Arch": arch, "Arm": arm,
	}
}

func matchArchive(stem, tmpl, project string, identity release.Identity, arch string) (string, bool, error) {
	if tmpl == "" {
		expected := project + "_" + identity.Version + "_linux_" + arch
		if stem == expected {
			return "", true, nil
		}
		if suffix, ok := strings.CutPrefix(stem, expected); ok && arch == "arm" && len(suffix) == 2 &&
			(suffix[0] == 'v' || suffix[0] == '_') && validGoARM(suffix[1:]) {
			return suffix[1:], true, nil
		}
		return "", false, nil
	}
	if !strings.Contains(tmpl, "{{") {
		return "", false, errors.New("literal GoReleaser archive template needs dist metadata to prove architecture")
	}
	for _, arm := range []string{"", "5", "6", "7"} {
		if arch != "arm" && arm != "" {
			continue
		}
		value, err := archiveTemplate(tmpl, archiveTemplateValues(project, identity, arch, arm))
		if err != nil {
			return "", false, err
		}
		if value == stem {
			return arm, true, nil
		}
	}
	return "", false, nil
}

func binaryHints(builds []BuildHint, archive ArchiveHint, project string, identity release.Identity, arch, arm string) (required, conditional []string, covered bool, err error) {
	if len(builds) == 0 {
		return nil, nil, true, nil
	}
	restrictIDs := len(archive.IDs) > 0 || len(archive.Builds) > 0
	variant := arm
	if arch == "amd64" && archive.NameTemplate == "" {
		// Only GoReleaser's baseline v1 omits the AMD64 suffix by default.
		variant = "v1"
	}
	for _, build := range builds {
		// GoReleaser trims and case-folds the rendered value before checking
		// for true. A template's outcome must come from the actual release.
		if strings.EqualFold(strings.TrimSpace(build.Skip), "true") {
			continue
		}
		id := build.ID
		if id == "" {
			id = project
		}
		if restrictIDs && !slices.Contains(archive.IDs, id) && !slices.Contains(archive.Builds, id) || !build.targetsLinux(arch, variant) {
			continue
		}
		covered = true
		binary := build.Binary
		if binary == "" {
			binary = project
		}
		binary, err := archiveTemplate(binary, archiveTemplateValues(project, identity, arch, arm))
		if err != nil {
			return nil, nil, false, err
		}
		if strings.Contains(build.Skip, "{{") {
			conditional = append(conditional, binary)
		} else {
			required = append(required, binary)
		}
	}
	slices.Sort(required)
	slices.Sort(conditional)
	return slices.Compact(required), slices.Compact(conditional), covered, nil
}

func (build BuildHint) targetsLinux(arch, variant string) bool {
	goBuilder := build.Builder == "" || build.Builder == "go"
	defaultGoArch := arch == "386" || arch == "amd64" || arch == "arm64"
	if goBuilder && len(build.Targets) > 0 {
		// Explicit targets bypass GoReleaser's generated matrix and ignore rules.
		return slices.ContainsFunc(build.Targets, func(target string) bool {
			if target == "go_first_class" || target == "go_118_first_class" {
				return defaultGoArch || arch == "arm"
			}
			os, rest, _ := strings.Cut(target, "_")
			targetArch, setting, _ := strings.Cut(rest, "_")
			targetVariant, _, _ := strings.Cut(setting, ",")
			return os == "linux" && targetArch == arch && (variant == "" || targetVariant == "" || targetVariant == variant)
		})
	}
	if len(build.GOOS) > 0 && !slices.Contains(build.GOOS, "linux") {
		return false
	}
	if len(build.GOARCH) > 0 && !slices.Contains(build.GOARCH, arch) {
		return false
	}
	if !goBuilder {
		return true
	}
	if len(build.GOARCH) == 0 && !defaultGoArch {
		return false
	}
	return slices.ContainsFunc(build.matrixVariants(arch), func(setting string) bool {
		version, _, _ := strings.Cut(setting, ",")
		return (variant == "" || version == variant) && !slices.ContainsFunc(build.Ignore, func(rule BuildIgnore) bool {
			return rule.matchesLinux(arch, setting)
		})
	})
}

func (build BuildHint) matrixVariants(arch string) []string {
	var configured, defaults []string
	switch arch {
	case "386":
		configured, defaults = build.GO386, []string{"sse2"}
	case "amd64":
		configured, defaults = build.GOAMD64, []string{"v1"}
	case "arm":
		// GoReleaser defaults to 6 or 7 depending on a producer-side experiment.
		configured, defaults = build.GOARM, []string{"6", "7"}
	case "arm64":
		configured, defaults = build.GOARM64, []string{"v8.0"}
	case "riscv64":
		configured, defaults = build.GORISCV64, []string{"rva20u64"}
	default:
		defaults = []string{""}
	}
	if len(configured) > 0 {
		return configured
	}
	return defaults
}

func (rule BuildIgnore) matchesLinux(arch, setting string) bool {
	return (rule.GOOS == "" || rule.GOOS == "linux") && (rule.GOARCH == "" || rule.GOARCH == arch) &&
		(rule.GO386 == "" || arch == "386" && rule.GO386 == setting) &&
		(rule.GOAMD64 == "" || arch == "amd64" && rule.GOAMD64 == setting) &&
		(rule.GOARM == "" || arch == "arm" && rule.GOARM == setting) &&
		(rule.GOARM64 == "" || arch == "arm64" && rule.GOARM64 == setting) &&
		(rule.GORISCV64 == "" || arch == "riscv64" && rule.GORISCV64 == setting) &&
		rule.GOMIPS == "" && rule.GOPPC64 == ""
}
