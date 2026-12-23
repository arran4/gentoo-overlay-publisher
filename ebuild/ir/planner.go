package ir

import (
	"errors"
	"fmt"
	"path"

	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/release"
)

type BinaryKey struct {
	ArchiveID string
	Arch      string
	Binary    string
}

// BinaryClaims records binaries handled by explicit install rules. Keys carry
// architecture so an amd64 override cannot suppress arm64 automatic installs.
type BinaryClaims struct {
	claimed map[BinaryKey]struct{}
}

func NewBinaryClaims() *BinaryClaims { return &BinaryClaims{claimed: map[BinaryKey]struct{}{}} }

func (c *BinaryClaims) Claim(key BinaryKey) { c.claimed[key] = struct{}{} }

func (c *BinaryClaims) IsClaimed(key BinaryKey) bool {
	_, ok := c.claimed[key]
	return ok
}

type installSection struct {
	name       string
	items      []config.InstallItem
	defaultDir string
}

type installItemData struct {
	Source      string
	Target      string
	Dir         string
	Base        string
	Use         []string
	Keywords    []string
	Section     string
	StateFamily StateFamily
}

func (d installItemData) Validate() error {
	if d.Section == "" {
		return errors.New("section is required")
	}
	if d.Source == "" {
		return errors.New("source is required")
	}
	isRename := d.Source != d.Base && d.Section != "dosym"
	descriptor := resolveInstallOp(d.Section, isRename).Descriptor()
	if descriptor.ArgMode == ArgModeRename && d.Base == "" {
		return fmt.Errorf("%s requires a destination base name", resolveInstallOp(d.Section, isRename))
	}
	return nil
}

// Plan lowers supported configuration and selected archives into a reduced
// install program. Auxiliary is a set of package-relative names under files/.
func Plan(policy config.InstallPolicy, archives []release.Archive, auxiliary map[string]struct{}) (*InstallProgram, error) {
	if policy.Bindir == "" {
		policy.Bindir = "/usr/bin"
	}
	p := &planner{policy: policy, archives: slices.Clone(archives), auxiliary: auxiliary, claims: NewBinaryClaims()}
	slices.SortFunc(p.archives, func(a, b release.Archive) int {
		if c := strings.Compare(a.Architecture, b.Architecture); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, archive := range p.archives {
		if !ValidFlag(archive.Architecture) {
			return nil, fmt.Errorf("archive has no valid Gentoo architecture")
		}
		p.architectures = append(p.architectures, archive.Architecture)
	}
	p.architectures = slices.Compact(p.architectures)
	if err := p.resolveExplicit(); err != nil {
		return nil, err
	}
	builder := installProgramBuilder{
		bindir:        policy.Bindir,
		architectures: p.architectures,
		extraInstall:  policy.ExtraInstall,
		automatic:     p.automaticBinaries(),
		explicit:      p.installers,
		directories:   policy.Dodir,
		manpages:      p.resolveAuxiliary(policy.Doman),
	}
	reduced := builder.Build().Reduce()
	if err := reduced.Validate(); err != nil {
		return nil, err
	}
	return reduced, nil
}

type planner struct {
	policy        config.InstallPolicy
	archives      []release.Archive
	architectures []string
	auxiliary     map[string]struct{}
	claims        *BinaryClaims
	installers    []installItemData
}

func (p *planner) installSections() []installSection {
	c := p.policy
	return []installSection{
		{name: "dobin", items: c.Dobin},
		{name: "doconfd", items: c.Doconfd},
		{name: "doenvd", items: c.Doenvd},
		{name: "doexe", items: c.Doexe, defaultDir: c.Bindir},
		{name: "doheader", items: c.Doheader},
		{name: "doinitd", items: c.Doinitd},
		{name: "doins", items: c.Doins, defaultDir: "/"},
		{name: "dosbin", items: c.Dosbin},
		{name: "dosym", items: c.Dosym},
		{name: "systemd", items: c.Systemd},
		{name: "dodoc", items: c.Dodoc},
	}
}

func (p *planner) resolveAuxiliary(names []string) []string {
	result := make([]string, len(names))
	for i, name := range names {
		result[i] = p.source(name)
	}
	return result
}

func (p *planner) source(name string) string {
	file := strings.TrimPrefix(name, "files/")
	if _, ok := p.auxiliary[file]; ok {
		return "${FILESDIR}/" + file
	}
	return name
}

func (p *planner) resolveExplicit() error {
	for _, section := range p.installSections() {
		for _, item := range section.items {
			resolved, err := p.resolveItem(section, item)
			if err != nil {
				return err
			}
			p.installers = append(p.installers, resolved...)
		}
	}
	return nil
}

func (p *planner) resolveItem(section installSection, item config.InstallItem) ([]installItemData, error) {
	if section.name == "dodoc" {
		if item.Src == "" {
			return nil, fmt.Errorf("gentoo dodoc: src is required for documentation items")
		}
		if path.IsAbs(item.Dst) {
			return nil, fmt.Errorf("gentoo dodoc: dst must be relative to the package documentation root")
		}
	}
	if item.Src == "" && item.SrcID == "" {
		return nil, fmt.Errorf("gentoo %s: either src or src_id is required", section.name)
	}
	if err := checkItemPaths(section.name, item); err != nil {
		return nil, err
	}
	archs, err := gentooArchitectures(item.Archs)
	if err != nil {
		return nil, fmt.Errorf("gentoo %s: %w", section.name, err)
	}
	if item.SrcID == "" {
		return p.lowerLiteral(section, item, archs)
	}
	return p.lowerArchiveItem(section, item, archs)
}

func (p *planner) lowerLiteral(section installSection, item config.InstallItem, archs []string) ([]installItemData, error) {
	return p.lowerSources(section, item, archs, []string{p.source(item.Src)})
}

func (p *planner) lowerArchiveItem(section installSection, item config.InstallItem, archs []string) ([]installItemData, error) {
	var archives []release.Archive
	var available []string
	for _, archive := range p.archives {
		if archive.ID != item.SrcID || len(archs) > 0 && !slices.Contains(archs, archive.Architecture) {
			continue
		}
		archives = append(archives, archive)
		available = append(available, archive.Architecture)
	}
	available = slices.Compact(available)
	if len(archs) > 0 && !slices.Equal(available, archs) {
		return nil, fmt.Errorf("gentoo %s: src_id %q does not match a selected archive for archs %v", section.name, item.SrcID, item.Archs)
	}
	if len(archives) == 0 {
		return nil, fmt.Errorf("gentoo %s: src_id %q does not match a selected archive", section.name, item.SrcID)
	}
	if err := validateArchiveLayouts(section.name, item, archives); err != nil {
		return nil, err
	}
	if !slices.Equal(available, p.architectures) {
		archs = available
	}
	if item.Src != "" {
		for _, archive := range archives {
			if !slices.Contains(archive.Members, item.Src) && !slices.Contains(archive.Binaries, item.Src) {
				return nil, fmt.Errorf("gentoo %s: source is missing from src_id %q on %s", section.name, item.SrcID, archive.Architecture)
			}
			if slices.Contains(archive.Binaries, item.Src) {
				p.claims.Claim(BinaryKey{ArchiveID: archive.ID, Arch: archive.Architecture, Binary: item.Src})
			}
		}
		return p.lowerSources(section, item, archs, []string{archivePath(archives[0], item.Src)})
	}

	binaries := archives[0].Binaries
	if len(binaries) == 0 {
		return nil, fmt.Errorf("gentoo %s: src_id %q does not supply an executable; specify src", section.name, item.SrcID)
	}
	if len(binaries) > 1 && item.Dst != "" {
		return nil, fmt.Errorf("gentoo %s: dst cannot be used with multiple binaries in src_id %q; specify explicit src for each binary", section.name, item.SrcID)
	}
	for _, archive := range archives {
		for _, binary := range archive.Binaries {
			p.claims.Claim(BinaryKey{ArchiveID: archive.ID, Arch: archive.Architecture, Binary: binary})
		}
	}
	sources := make([]string, 0, len(binaries))
	for _, binary := range binaries {
		sources = append(sources, archivePath(archives[0], binary))
	}
	return p.lowerSources(section, item, archs, sources)
}

func (p *planner) lowerSources(section installSection, item config.InstallItem, archs, sources []string) ([]installItemData, error) {
	result := make([]installItemData, 0, len(sources))
	for _, source := range sources {
		name, family, dir, base, err := p.decomposeDestination(section.name, source, item.Dst, section.defaultDir)
		if err != nil {
			return nil, err
		}
		resolved := installItemData{Source: source, Target: item.Dst, Dir: dir, Base: base, Use: item.Use, Keywords: archs, Section: name, StateFamily: family}
		if err := resolved.Validate(); err != nil {
			return nil, err
		}
		result = append(result, resolved)
	}
	return result, nil
}

func (p *planner) decomposeDestination(section, source, destination, defaultDir string) (string, StateFamily, string, string, error) {
	if section != "systemd" {
		family, dir, base, err := resolveSectionOp(section).Descriptor().DecomposeDestination(source, destination, defaultDir)
		return section, family, dir, base, err
	}
	hasEclass := slices.Contains(p.policy.Eclasses, "systemd")
	if destination == "" && hasEclass {
		return "systemd", StateFamilyNone, "", path.Base(source), nil
	}
	if destination == "" {
		return "doins", StateFamilyIns, "/usr/lib/systemd/system", path.Base(source), nil
	}
	cleaned := path.Clean(destination)
	dir, base := path.Dir(cleaned), path.Base(cleaned)
	if hasEclass && (dir == "." || dir == "" || dir == "/usr/lib/systemd/system" || dir == "usr/lib/systemd/system") {
		return "systemd", StateFamilyNone, "", base, nil
	}
	if dir == "." || dir == "" {
		dir = "/usr/lib/systemd/system"
	}
	return "doins", StateFamilyIns, dir, base, nil
}

func (p *planner) automaticBinaries() map[string][]installData {
	result := map[string][]installData{}
	for _, archive := range p.archives {
		for _, binary := range archive.Binaries {
			key := BinaryKey{ArchiveID: archive.ID, Arch: archive.Architecture, Binary: binary}
			if p.claims.IsClaimed(key) {
				continue
			}
			result[archive.Architecture] = append(result[archive.Architecture], installData{
				Source: archivePath(archive, binary), Target: path.Base(binary), Keywords: []string{archive.Architecture},
			})
		}
	}
	for arch := range result {
		slices.SortFunc(result[arch], func(a, b installData) int {
			if c := strings.Compare(a.Source, b.Source); c != 0 {
				return c
			}
			return strings.Compare(a.Target, b.Target)
		})
	}
	return result
}

func gentooArchitectures(goarchs []string) ([]string, error) {
	result := make([]string, 0, len(goarchs))
	for _, goarch := range goarchs {
		arch, err := GentooArchitecture(goarch)
		if err != nil {
			return nil, err
		}
		result = append(result, arch)
	}
	slices.Sort(result)
	return slices.Compact(result), nil
}

func archivePath(archive release.Archive, member string) string {
	return path.Join(archive.WrappedIn, member)
}

func validateArchiveLayouts(section string, item config.InstallItem, archives []release.Archive) error {
	first := archives[0]
	for _, archive := range archives[1:] {
		wrappedMatches := archive.WrappedIn == first.WrappedIn
		binariesMatch := slices.Equal(archive.Binaries, first.Binaries)
		if wrappedMatches && (item.Src != "" || binariesMatch) {
			continue
		}
		return fmt.Errorf("gentoo %s: src_id %q has mismatched archive layouts across architectures; specify archs and src explicitly", section, item.SrcID)
	}
	return nil
}

// checkItemPaths keeps installs inside ${ED} and the unpacked archive. Only a
// dosym link target may legitimately use ".." because it is not opened.
func checkItemPaths(section string, item config.InstallItem) error {
	for field, value := range map[string]string{"src": item.Src, "dst": item.Dst} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return fmt.Errorf("gentoo %s: %s contains a control character", section, field)
		}
		if field == "src" && section == "dosym" {
			continue
		}
		for _, segment := range strings.Split(value, "/") {
			if segment == ".." {
				return fmt.Errorf("gentoo %s: %s must not contain \"..\" path segments", section, field)
			}
		}
	}
	return nil
}
