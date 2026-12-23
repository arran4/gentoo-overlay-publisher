package render

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/ir"
	"github.com/arran4/gentoo-overlay-publisher/release"
)

type Candidate struct {
	Ebuild    string
	Auxiliary map[string][]byte
	Distfiles map[string]release.Archive
	MetaCache string
	Warnings  []string
}

var packageVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*[a-z]?(_(alpha|beta|pre|rc|p)[0-9]*)*$`)

// Generate prepares an ebuild and package-specific payload from already
// verified archives and caller-resolved auxiliary files. Version is a Gentoo
// PV without an overlay revision. Auxiliary contains names relative to files/.
func Generate(policy config.Resolved, published release.Release, version string, auxiliary map[string][]byte) (Candidate, error) {
	if !packageVersion.MatchString(version) {
		return Candidate{}, fmt.Errorf("release version must be a Gentoo PV without an overlay revision")
	}
	archives := make([]release.Archive, 0, len(published.Archives))
	seen := make(map[[2]string]bool)
	distfiles := make(map[string]release.Archive)
	sources := make(map[string][]Source)
	for _, archive := range published.Archives {
		if archive.GOOS != "linux" || len(policy.IDs) > 0 && !slices.Contains(policy.IDs, archive.ID) {
			continue
		}
		arch, err := ir.GentooArchitecture(archive.GOARCH)
		if err != nil {
			return Candidate{}, err
		}
		if archive.Architecture != "" && arch != archive.Architecture {
			return Candidate{}, fmt.Errorf("archive architecture conflicts with verified Go target")
		}
		archive.Architecture = arch
		if archive.ID == "" {
			return Candidate{}, fmt.Errorf("archive ID is required")
		}
		key := [2]string{arch, archive.ID}
		if seen[key] {
			return Candidate{}, fmt.Errorf("multiple Linux archives map to architecture %s and archive ID %q; select a unique artifact", arch, archive.ID)
		}
		seen[key] = true
		name := distfileName(policy.Name, version, published.Identity.Version, archive.Name)
		if !validSource(Source{File: name, URI: archive.URL}) {
			return Candidate{}, fmt.Errorf("invalid public source URL or distfile name")
		}
		if previous, exists := distfiles[name]; exists && previous.URL != archive.URL {
			return Candidate{}, fmt.Errorf("multiple release assets map to the same distfile")
		}
		distfiles[name] = archive
		sources[arch] = append(sources[arch], Source{File: name, URI: archive.URL})
		archives = append(archives, archive)
	}
	if len(archives) == 0 {
		return Candidate{}, fmt.Errorf("no selected Linux archives")
	}

	var architectures []Architecture
	for arch, entries := range sources {
		slices.SortFunc(entries, func(a, b Source) int { return strings.Compare(a.File, b.File) })
		entries = slices.Compact(entries)
		architectures = append(architectures, Architecture{Keyword: arch, URIs: entries})
	}
	slices.SortFunc(architectures, func(a, b Architecture) int { return strings.Compare(a.Keyword, b.Keyword) })
	keywords := slices.Clone(policy.Keywords)
	if len(keywords) == 0 {
		for _, arch := range architectures {
			keywords = append(keywords, "~"+arch.Keyword)
		}
	}
	for _, keyword := range keywords {
		arch := strings.TrimPrefix(keyword, "~")
		if !strings.HasPrefix(keyword, "-") && len(sources[arch]) == 0 {
			return Candidate{}, fmt.Errorf("positive KEYWORDS must have a matching Linux archive")
		}
	}
	files, names, err := checkedAuxiliary(policy, archives, auxiliary)
	if err != nil {
		return Candidate{}, err
	}
	plan, err := ir.Plan(policy.InstallPolicy, archives, names)
	if err != nil {
		return Candidate{}, err
	}

	build := Ebuild{
		Slot: policy.Slot, Restrict: policy.Restrict, BuildDependencies: policy.BuildDependencies,
		CompileDependencies: policy.CompileDependencies, RuntimeDependencies: policy.RuntimeDependencies,
		Name: policy.Name, ProducerName: policy.EffectiveProducerName(), GeneratedNotice: policy.GeneratedNotice, Description: policy.Description, Homepage: policy.Homepage, License: policy.License,
		Keywords: strings.Join(keywords, " "), Archs: architectures, UseFlags: useFlags(policy),
		Eclasses: uniqueEclasses(policy.Eclasses), Plan: plan,
	}
	content, err := build.Render()
	if err != nil {
		return Candidate{}, err
	}
	result := Candidate{Ebuild: content, Auxiliary: files, Distfiles: distfiles}
	if policy.MetaCache {
		if build.HasEclasses() {
			result.Warnings = append(result.Warnings, "metadata cache omitted because eclass evaluation is required")
		} else {
			result.MetaCache, err = build.RenderMetaCache(content)
			if err != nil {
				return Candidate{}, err
			}
		}
	}
	return result, nil
}

func distfileName(name, version, originalVersion, filename string) string {
	if strings.Contains(filename, version) || originalVersion != "" && strings.Contains(filename, originalVersion) {
		return filename
	}
	return name + "-" + version + "-" + filename
}

func checkedAuxiliary(policy config.Resolved, archives []release.Archive, files map[string][]byte) (map[string][]byte, map[string]struct{}, error) {
	result := make(map[string][]byte)
	names := make(map[string]struct{})
	for name, data := range files {
		if name == "" || name == "." || path.IsAbs(name) || path.Clean(name) != name ||
			strings.HasPrefix(name, "../") || name == ".." || strings.ContainsAny(name, "\\\x00\r\n") {
			return nil, nil, fmt.Errorf("auxiliary file name must stay inside the package files directory")
		}

		inEveryArchive := true
		for _, archive := range archives {
			relative := strings.TrimPrefix(name, archive.WrappedIn+"/")
			if archive.WrappedIn != "" && relative == name ||
				!slices.Contains(archive.Members, relative) && !slices.Contains(archive.Binaries, relative) {
				inEveryArchive = false
				break
			}
		}
		if inEveryArchive {
			continue
		}
		if !policy.SkipFilesValidation && (len(data) > 20*1024 || bytes.IndexByte(data, 0) >= 0) {
			return nil, nil, fmt.Errorf("auxiliary file is larger than 20 KiB or appears to be binary")
		}
		names[name] = struct{}{}
		result[name] = bytes.Clone(data)
	}
	return result, names, nil
}

func uniqueEclasses(values []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, item := range values {
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	return result
}

func useFlags(policy config.Resolved) []config.UseFlag {
	seen := make(map[string]bool)
	var result []config.UseFlag
	for _, flag := range policy.UseFlags {
		name := strings.TrimLeft(flag.Flag, "+-")
		if !seen[name] {
			seen[name] = true
			result = append(result, flag)
		}
	}
	var inferred []string
	for _, group := range [][]config.InstallItem{
		policy.Dobin, policy.Doconfd, policy.Dodoc, policy.Doenvd, policy.Doexe, policy.Doheader,
		policy.Doinitd, policy.Doins, policy.Doman, policy.Dosbin, policy.Dosym, policy.Systemd,
	} {
		for _, item := range group {
			for _, condition := range item.Use {
				flag := strings.TrimLeft(condition, "!+-")
				if flag != "" && !seen[flag] {
					seen[flag] = true
					inferred = append(inferred, flag)
				}
			}
		}
	}
	slices.Sort(inferred)
	for _, flag := range inferred {
		result = append(result, config.UseFlag{Flag: flag})
	}
	return result
}
