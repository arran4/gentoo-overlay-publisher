package goreleaser

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/arran4/gentoo-overlay-publisher/release"
	"golang.org/x/crypto/blake2b"
)

type assetsStub map[string][]byte

func (stub assetsStub) DownloadReleaseAsset(_ context.Context, _ release.Identity, asset Asset) ([]byte, error) {
	if data, ok := stub[asset.Name]; ok {
		return data, nil
	}
	return nil, errors.New("simulated download failure with private response data")
}

func elfHeader(machine elf.Machine) []byte {
	header := make([]byte, 64)
	copy(header, "\x7fELF")
	header[4], header[5], header[6] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), 1
	if machine == elf.EM_ARM || machine == elf.EM_386 {
		header[4] = byte(elf.ELFCLASS32)
	}
	binary.LittleEndian.PutUint16(header[16:], uint16(elf.ET_EXEC))
	binary.LittleEndian.PutUint16(header[18:], uint16(machine))
	return header
}

func archiveBytes(t *testing.T, name string, machine elf.Machine) []byte {
	t.Helper()
	return archiveWithMembers(t, name, machine, "README.md")
}

func archiveWithMembers(t *testing.T, name string, machine elf.Machine, readme string, otherExecutables ...string) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	executable := elfHeader(machine)
	type member struct {
		name string
		mode int64
		body []byte
	}
	members := []member{
		{name, 0o755, executable},
		{readme, 0o644, []byte("project documentation")},
	}
	for _, other := range otherExecutables {
		members = append(members, member{other, 0o755, executable})
	}
	for _, item := range members {
		if err := tw.WriteHeader(&tar.Header{Name: item.name, Size: int64(len(item.body)), Mode: item.mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(item.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestResolveArchivesUsesGoReleaserBinaryLayout(t *testing.T) {
	const binaryName = "bin/project"
	const archiveID = "cli"
	for _, tc := range []struct {
		name, member, extra string
		strip, indexOnly    bool
		wantErr             string
	}{
		{name: "strip selects the archive root", member: "project", extra: binaryName, strip: true},
		{name: "preserve uses the original directory", member: binaryName, extra: "project"},
		{name: "strip requires the archive root", member: binaryName, strip: true, wantErr: "configured executable is missing"},
		{name: "preserve requires the original directory", member: "project", wantErr: "configured executable is missing"},
		{name: "index alone can verify a preserved member", member: binaryName, indexOnly: true},
		{name: "index alone can verify a stripped member", member: "project", extra: "examples/project", indexOnly: true},
		{name: "index alone cannot distinguish real and stripped paths", member: "project", extra: binaryName, indexOnly: true, wantErr: "matches both the original and stripped paths"},
		{name: "index alone cannot use an unrelated directory", member: "examples/project", indexOnly: true, wantErr: "configured executable is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var other []string
			if tc.extra != "" {
				other = []string{"release/" + tc.extra}
			}
			data := archiveWithMembers(t, "release/"+tc.member, elf.EM_X86_64, "release/README.md", other...)
			asset := assetFromBytes("project_1.2.3_linux_amd64.tar.gz", data)
			selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}}
			index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "amd64", Type: "Archive"}
			index.Extra.ID, index.Extra.Wrapped = archiveID, "release"
			index.Extra.Bins = []string{binaryName} // GoReleaser records the name before stripping.
			indexData, err := json.Marshal([]indexedArchive{index})
			if err != nil {
				t.Fatal(err)
			}
			options := ArchiveOptions{IDs: []string{archiveID}, Dist: fstest.MapFS{asset.Name: {Data: data}}, ArtifactIndex: indexData}
			sources := []string{"dist"}
			if !tc.indexOnly {
				options.Config.Builds = []BuildHint{{Binary: binaryName}}
				options.Config.Archives = []ArchiveHint{
					{ID: archiveID, WrapInDirectory: "release", StripBinaryDirectory: tc.strip},
					{ID: "other", WrapInDirectory: "release", StripBinaryDirectory: !tc.strip},
				}
				sources = append(sources, "published")
			}
			for _, source := range sources {
				t.Run(source, func(t *testing.T) {
					selected := selected
					selected.UseDist = source == "dist"
					got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, options)
					if tc.wantErr != "" {
						if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
							t.Fatalf("got %v, want %s", err, tc.wantErr)
						}
						return
					}
					if err != nil || len(got.Archives) != 1 {
						t.Fatalf("archives = %+v, error = %v", got.Archives, err)
					}
					if got := got.Archives[0].Binaries; !slices.Equal(got, []string{tc.member}) {
						t.Fatalf("binaries = %q, want %q", got, tc.member)
					}
				})
			}
		})
	}
}

func TestResolveArchivesHandlesGoReleaserWrappers(t *testing.T) {
	for _, tc := range []struct {
		name, project, configWrapper, wrapper, binary, document string
		wantErr                                                 string
	}{
		{name: "file shares wrapper basename", project: "project", configWrapper: "project", wrapper: "project", binary: "project", document: "README.md"},
		{name: "file shares wrapper ancestor", project: "project", configWrapper: "project/out", wrapper: "project/out", binary: "project", document: "README.md"},
		{name: "boolean true uses archive stem", project: "project", configWrapper: "true", wrapper: "project_1.2.3_linux_amd64", binary: "project", document: "README.md"},
		{name: "boolean false disables wrapping", project: "project", configWrapper: "false", binary: "project", document: "README.md"},
		{name: "rendered true stays literal", project: "true", configWrapper: "{{ .ProjectName }}", wrapper: "true", binary: "project", document: "README.md"},
		{name: "rendered false stays literal", project: "false", configWrapper: "{{ .ProjectName }}", wrapper: "false", binary: "project", document: "README.md"},
		{name: "child below a real file", project: "project", configWrapper: "out", wrapper: "out", binary: "project", document: "project/README.md", wantErr: "child below a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := archiveWithMembers(t, path.Join(tc.wrapper, tc.binary), elf.EM_X86_64, path.Join(tc.wrapper, tc.document))
			asset := assetFromBytes(tc.project+"_1.2.3_linux_amd64.tar.gz", data)
			selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}}
			index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "amd64", Type: "Archive"}
			index.Extra.ID, index.Extra.Wrapped = "default", tc.wrapper
			index.Extra.Bins, index.Extra.Files = []string{tc.binary}, []string{tc.document}
			indexData, err := json.Marshal([]indexedArchive{index})
			if err != nil {
				t.Fatal(err)
			}
			options := ArchiveOptions{
				Config: Hints{ProjectName: tc.project, Archives: []ArchiveHint{{ID: "default", WrapInDirectory: tc.configWrapper}}},
				Dist:   fstest.MapFS{asset.Name: {Data: data}}, ArtifactIndex: indexData,
			}
			for _, source := range []string{"published", "dist"} {
				t.Run(source, func(t *testing.T) {
					selected := selected
					selected.UseDist = source == "dist"
					got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, options)
					if tc.wantErr != "" {
						if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
							t.Fatalf("got %v, want %s", err, tc.wantErr)
						}
						return
					}
					if err != nil || len(got.Archives) != 1 {
						t.Fatalf("archives = %+v, error = %v", got.Archives, err)
					}
					archive := got.Archives[0]
					if archive.WrappedIn != tc.wrapper || !slices.Equal(archive.Binaries, []string{tc.binary}) || !slices.Contains(archive.Members, tc.document) {
						t.Fatalf("unexpected normalized archive: %+v", archive)
					}
				})
			}
		})
	}
}

func assetFromBytes(name string, data []byte) Asset {
	sum := sha256.Sum256(data)
	return Asset{
		Name: name, Size: int64(len(data)), Digest: "sha256:" + hex.EncodeToString(sum[:]),
		URL: "https://github.com/" + repo + "/releases/download/" + tag + "/" + name,
	}
}

func archiveFixture(t *testing.T) (SelectedRelease, Asset, []byte) {
	t.Helper()
	name := "project_1.2.3_linux_amd64.tar.gz"
	data := archiveBytes(t, "project", elf.EM_X86_64)
	asset := assetFromBytes(name, data)
	selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}}
	return selected, asset, data
}

func TestResolveArchivesUsesGoReleaserARMNamesAndMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, stem, template, goarm, wantErr string
		useDist                              bool
	}{
		{name: "default published name", stem: "project_1.2.3_linux_armv7"},
		{name: "legacy published name", stem: "project_1.2.3_linux_arm_7"},
		{name: "custom published name", stem: "project-arm7", template: "{{ .ProjectName }}-{{ .Arch }}{{ .Arm }}"},
		{name: "matching local metadata", stem: "project_1.2.3_linux_armv7", goarm: "7", useDist: true},
		{name: "custom name omits ARM version", stem: "project-arm", template: "{{ .ProjectName }}-{{ .Arch }}", goarm: "7", useDist: true},
		{name: "fallback to public name", stem: "project_1.2.3_linux_armv7", useDist: true},
		{name: "mismatched local metadata", stem: "project_1.2.3_linux_armv7", goarm: "6", useDist: true, wantErr: "ARM version conflicts with the published archive name"},
		{name: "unsupported local metadata", stem: "project_1.2.3_linux_armv7", goarm: "8", useDist: true, wantErr: "unsupported ARM version"},
		{name: "unsupported published name", stem: "project_1.2.3_linux_armv8", wantErr: "no verified GoReleaser Linux binary archives"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := archiveWithMembers(t, "release-arm7/project-arm7", elf.EM_ARM, "release-arm7/README.md")
			asset := assetFromBytes(tc.stem+".tar.gz", data)
			selected := SelectedRelease{
				Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion},
				Assets:   []Asset{asset}, UseDist: tc.useDist,
			}
			options := ArchiveOptions{Config: Hints{
				Builds: []BuildHint{
					{Binary: "project-arm{{ .Arm }}", GOARCH: []string{"arm"}, GOARM: []string{"7,softfloat"}},
					{ID: "other", Binary: "unrelated", Targets: []string{"linux_arm_6,hardfloat"}},
				},
				Archives: []ArchiveHint{{NameTemplate: tc.template, WrapInDirectory: "release-{{ .Arch }}{{ .Arm }}"}},
			}}
			if tc.useDist {
				index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "arm", GOARM: tc.goarm, Type: "Archive"}
				index.Extra.Wrapped, index.Extra.Bins = "release-arm7", []string{"project-arm7"}
				var err error
				options.ArtifactIndex, err = json.Marshal([]indexedArchive{index})
				if err != nil {
					t.Fatal(err)
				}
				options.Dist = fstest.MapFS{asset.Name: {Data: data}}
			}
			got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, options)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got.Archives) != 1 {
				t.Fatalf("archives = %+v, error = %v", got.Archives, err)
			}
			archive := got.Archives[0]
			if archive.GOARCH != "arm" || archive.Variant != "7" || archive.WrappedIn != "release-arm7" ||
				!slices.Equal(archive.Binaries, []string{"project-arm7"}) {
				t.Fatalf("unexpected normalized ARM archive: %+v", archive)
			}
		})
	}
}

func TestResolveArchivesRejectsMultipleARMVariantsForOneArchiveID(t *testing.T) {
	data := archiveBytes(t, "project", elf.EM_ARM)
	arm6 := assetFromBytes("project_1.2.3_linux_armv6.tar.gz", data)
	arm7 := assetFromBytes("project_1.2.3_linux_armv7.tar.gz", data)
	selected := SelectedRelease{
		Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion},
		Assets:   []Asset{arm6, arm7},
	}
	if _, err := ResolveArchives(t.Context(), assetsStub{arm6.Name: data, arm7.Name: data}, selected, ArchiveOptions{}); err == nil ||
		!strings.Contains(err.Error(), "multiple Linux archives match archive ID") {
		t.Fatalf("unexpected ARM archive conflict error: %v", err)
	}
}

func TestResolveArchivesUsesLegacyArchiveKeysAndGoTargets(t *testing.T) {
	data := archiveWithMembers(t, "primary", elf.EM_X86_64, "README.md", "companion")
	asset := assetFromBytes("project_1.2.3_linux_amd64.tar.gz", data)
	selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}}
	configFile := SourceFile{Commit: commit, Data: []byte(`
project_name: project
builds:
  - binary: primary
    targets: [linux_amd64_v1]
    goos: [windows]
    goarch: [arm64]
  - id: companion
    binary: companion
    targets: [go_first_class]
  - id: windows
    binary: windows
    targets: [windows_amd64]
  - id: arm64
    builder: go
    binary: arm64
    targets: [linux_arm64_v8.0]
  - id: unrelated
    binary: unrelated
archives:
  - ids: [project, windows, arm64]
    builds: [companion]
    formats: [zip]
    format: tar.gz
`)}
	config, err := ReadConfig(t.Context(), &sourceStub{files: map[string]SourceFile{".goreleaser.yaml": configFile}}, commit, "auto")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, ArchiveOptions{Config: config.Hints})
	if err != nil || len(got.Archives) != 1 {
		t.Fatalf("archives = %+v, error = %v", got.Archives, err)
	}
	if got := got.Archives[0].Binaries; !slices.Equal(got, []string{"companion", "primary"}) {
		t.Fatalf("unexpected binary selection %q", got)
	}
}

func TestBuildHintTargetsLinux(t *testing.T) {
	for _, tc := range []struct {
		build BuildHint
		arch  string
		want  bool
	}{
		{BuildHint{}, "386", true},
		{BuildHint{}, "arm", false},
		{BuildHint{GOOS: []string{"darwin"}}, "arm64", false},
		{BuildHint{GOARCH: []string{"loong64"}}, "loong64", true},
		{BuildHint{Targets: []string{"go_118_first_class"}}, "arm", true},
		{BuildHint{Targets: []string{"go_first_class"}}, "riscv64", false},
		{BuildHint{Builder: "rust", Targets: []string{"x86_64-unknown-linux-gnu"}}, "amd64", true},
	} {
		if got := tc.build.targetsLinux(tc.arch, ""); got != tc.want {
			t.Errorf("build %+v targets Linux %s = %t, want %t", tc.build, tc.arch, got, tc.want)
		}
	}
}

func TestResolveArchivesHonorsGoReleaserBuildIgnore(t *testing.T) {
	for _, tc := range []struct {
		name, arch, arm, config string
		machine                 elf.Machine
		omitsCompanion          bool
	}{
		{name: "Linux architecture excluded", arch: "amd64", machine: elf.EM_X86_64, omitsCompanion: true,
			config: "    ignore: [{goos: linux, goarch: amd64}]\n"},
		{name: "other platform rules leave Linux enabled", arch: "amd64", machine: elf.EM_X86_64,
			config: "    ignore: [{goos: windows, goarch: amd64}, {gomips: hardfloat}]\n"},
		{name: "explicit targets take precedence over exclusions", arch: "amd64", machine: elf.EM_X86_64,
			config: "    targets: [linux_amd64_v1]\n    ignore: [{goos: linux}]\n"},
		{name: "generic amd64 archive selects v1", arch: "amd64", machine: elf.EM_X86_64, omitsCompanion: true,
			config: "    goamd64: [v1, v3]\n    ignore: [{goamd64: v1}]\n"},
		{name: "explicit AMD64 variant must also fit the default archive name", arch: "amd64", machine: elf.EM_X86_64, omitsCompanion: true,
			config: "    targets: [linux_amd64_v3]\n"},
		{name: "numeric GOARM applies to matching archive", arch: "arm", arm: "6", machine: elf.EM_ARM, omitsCompanion: true,
			config: "    goarm: [6, 7]\n    ignore: [{goarm: 6}]\n"},
		{name: "different ARM ABI is not excluded", arch: "arm", arm: "7", machine: elf.EM_ARM,
			config: "    goarm: ['7,softfloat']\n    ignore: [{goarm: '7,hardfloat'}]\n"},
		{name: "matching ARM ABI is excluded", arch: "arm", arm: "7", machine: elf.EM_ARM, omitsCompanion: true,
			config: "    goarm: ['7,softfloat']\n    ignore: [{goarm: '7,softfloat'}]\n"},
		{name: "ignore uses the default 386 variant", arch: "386", machine: elf.EM_386, omitsCompanion: true,
			config: "    ignore: [{go386: sse2}]\n"},
		{name: "configured 386 variant replaces the default", arch: "386", machine: elf.EM_386,
			config: "    go386: [softfloat]\n    ignore: [{go386: sse2}]\n"},
		{name: "ignore uses the default ARM64 variant", arch: "arm64", machine: elf.EM_AARCH64, omitsCompanion: true,
			config: "    ignore: [{goarm64: v8.0}]\n"},
		{name: "ignore uses the default RISC-V variant", arch: "riscv64", machine: elf.EM_RISCV, omitsCompanion: true,
			config: "    ignore: [{goriscv64: rva20u64}]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var companion []string
			binaries := []string{"project"}
			if !tc.omitsCompanion {
				companion = []string{"companion"}
				binaries = []string{"companion", "project"}
			}
			data := archiveWithMembers(t, "project", tc.machine, "README.md", companion...)
			stem := "project_1.2.3_linux_" + tc.arch
			if tc.arm != "" {
				stem += "v" + tc.arm
			}
			asset := assetFromBytes(stem+".tar.gz", data)
			file := SourceFile{Commit: commit, Data: []byte("builds:\n" +
				"  - id: project\n    binary: project\n    goarch: [" + tc.arch + "]\n" +
				"  - id: companion\n    binary: companion\n    goarch: [" + tc.arch + "]\n" + tc.config +
				"archives:\n  - id: cli\n    ids: [project, companion]\n")}
			config, err := ReadConfig(t.Context(), &sourceStub{files: map[string]SourceFile{".goreleaser.yaml": file}}, commit, "auto")
			if err != nil {
				t.Fatal(err)
			}
			index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: tc.arch, GOARM: tc.arm, Type: "Archive"}
			index.Extra.ID, index.Extra.Bins = "cli", binaries
			indexData, err := json.Marshal([]indexedArchive{index})
			if err != nil {
				t.Fatal(err)
			}
			for _, useDist := range []bool{false, true} {
				selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}, UseDist: useDist}
				got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, ArchiveOptions{
					Config: config.Hints, ArtifactIndex: indexData, Dist: fstest.MapFS{asset.Name: {Data: data}},
				})
				if err != nil || len(got.Archives) != 1 || !slices.Equal(got.Archives[0].Binaries, binaries) {
					t.Errorf("useDist = %t, archives = %+v, error = %v, want binaries %q", useDist, got.Archives, err, binaries)
				}
			}
		})
	}
}

func TestResolveArchivesHonorsGoReleaserBuildSkip(t *testing.T) {
	data := archiveBytes(t, "project", elf.EM_X86_64)
	asset := assetFromBytes("project_1.2.3_linux_amd64.tar.gz", data)
	selected := SelectedRelease{Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion}, Assets: []Asset{asset}}
	index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "amd64", Type: "Archive"}
	index.Extra.ID = "cli"
	const template = `'{{ .Env.SKIP_COMPANION }}'`
	const templateError = "templated GoReleaser build skip"
	for _, tc := range []struct {
		name, skip, publicError, distError string
		indexedBinaries                    []string
	}{
		{name: "literal true", skip: "true"},
		{name: "case and whitespace match upstream", skip: `' TRUE '`},
		{name: "literal false requires the named binary", skip: "false", publicError: "configured executable is missing", distError: "binaries conflict"},
		{name: "dynamic condition needs the actual archive index", skip: template, publicError: templateError},
		{name: "dynamic condition rejects missing binary evidence", skip: template, indexedBinaries: []string{}, publicError: templateError, distError: "requires binary names"},
		{name: "dynamic condition keeps the unconditional binary required", skip: template, indexedBinaries: []string{"companion"}, publicError: templateError, distError: "binaries conflict"},
		{name: "dynamic condition rejects unrelated names", skip: template, indexedBinaries: []string{"project", "unrelated"}, publicError: templateError, distError: "binaries conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := index
			index.Extra.Bins = tc.indexedBinaries
			if index.Extra.Bins == nil {
				index.Extra.Bins = []string{"project"}
			}
			indexData, err := json.Marshal([]indexedArchive{index})
			if err != nil {
				t.Fatal(err)
			}
			file := SourceFile{Commit: commit, Data: []byte(`builds:
  - id: project
    binary: project
  - id: companion
    binary: companion
    skip: ` + tc.skip + `
archives:
  - id: cli
    ids: [project, companion]
`)}
			config, err := ReadConfig(t.Context(), &sourceStub{files: map[string]SourceFile{".goreleaser.yaml": file}}, commit, "auto")
			if err != nil {
				t.Fatal(err)
			}
			for _, mode := range []struct {
				name, wantError string
				useDist         bool
			}{
				{name: "published", wantError: tc.publicError},
				{name: "index", wantError: tc.distError, useDist: true},
			} {
				t.Run(mode.name, func(t *testing.T) {
					selected := selected
					selected.UseDist = mode.useDist
					got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, ArchiveOptions{
						Config: config.Hints, ArtifactIndex: indexData, Dist: fstest.MapFS{asset.Name: {Data: data}},
					})
					if mode.wantError != "" {
						if err == nil || !strings.Contains(err.Error(), mode.wantError) {
							t.Fatalf("error = %v, want %s", err, mode.wantError)
						}
						return
					}
					if err != nil || len(got.Archives) != 1 || !slices.Equal(got.Archives[0].Binaries, []string{"project"}) {
						t.Fatalf("archives = %+v, error = %v", got.Archives, err)
					}
				})
			}
		})
	}
}

func TestSupportsArchiveFormatUsesFirstMatchingLinuxOverride(t *testing.T) {
	spec := ArchiveHint{Formats: []string{"zip"}, Format: "tar.gz", FormatOverrides: []FormatHint{
		{Formats: []string{"none"}},
		{GOOS: "windows", Formats: []string{"none"}},
		{GOOS: "linux"},
		{GOOS: "lin", Formats: []string{"tar.xz"}, Format: "tgz"},
		{GOOS: "linux", Formats: []string{"zip"}},
	}}
	for _, tc := range []struct {
		name string
		want bool
	}{{"tar.xz", true}, {"tgz", true}, {"tar.gz", false}, {"zip", false}} {
		if got := supportsArchiveFormat(spec, tc.name); got != tc.want {
			t.Errorf("format %q supported = %t, want %t", tc.name, got, tc.want)
		}
	}
	if got := supportsArchiveFormat(ArchiveHint{Formats: []string{"tar.gz"}, FormatOverrides: []FormatHint{
		{GOOS: "linux", Formats: []string{"none"}},
		{GOOS: "linux", Formats: []string{"tar.gz"}},
	}}, "tar.gz"); got {
		t.Error("a first matching none override must exclude Linux archives")
	}
}

func TestResolveArchivesRejectsIndexedFormatExcludedByTaggedPolicy(t *testing.T) {
	selected, asset, data := archiveFixture(t)
	selected.UseDist = true
	index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "amd64", Type: "Archive"}
	indexData, err := json.Marshal([]indexedArchive{index})
	if err != nil {
		t.Fatal(err)
	}
	options := ArchiveOptions{
		Config: Hints{Archives: []ArchiveHint{{FormatOverrides: []FormatHint{{GOOS: "linux", Format: "zip"}}}}},
		Dist:   fstest.MapFS{asset.Name: {Data: data}}, ArtifactIndex: indexData,
	}
	if _, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, options); err == nil ||
		!strings.Contains(err.Error(), "format conflicts with the tagged GoReleaser configuration") {
		t.Fatalf("unexpected tagged format conflict error %v", err)
	}
}

func TestResolveArchivesMatchesArtifactIndexAndChecksums(t *testing.T) {
	selected, asset, data := archiveFixture(t)
	source := assetsStub{asset.Name: data}
	options := ArchiveOptions{Config: Hints{ProjectName: "project"}}
	got, err := ResolveArchives(t.Context(), source, selected, options)
	if err != nil || len(got.Archives) != 1 || got.Archives[0].GOARCH != "amd64" || got.Archives[0].Binaries[0] != "project" ||
		len(got.Archives[0].Hashes["BLAKE2B"]) != 128 || len(got.Archives[0].Hashes["SHA512"]) != 128 {
		t.Fatalf("result = %+v, error = %v", got, err)
	}

	selected.UseDist = true
	options.Dist = fstest.MapFS{asset.Name: {Data: data}}
	options.ArtifactIndex, err = json.Marshal([]map[string]any{{
		"name": asset.Name, "path": "dist/" + asset.Name, "goos": "linux", "goarch": "amd64", "type": "Archive",
		"extra": map[string]any{"ID": "default", "Binaries": []string{"project"}, "Files": []string{"README.md"}, "token": "private-marker"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = ResolveArchives(t.Context(), source, selected, options)
	if err != nil || len(got.Archives) != 1 {
		t.Fatalf("matching GoReleaser artifact data failed: %v", err)
	}
	jsonResult, _ := json.Marshal(got)
	if bytes.Contains(jsonResult, []byte("private-marker")) {
		t.Fatal("result carried unrelated Extra field")
	}
	options.Dist = fstest.MapFS{asset.Name: {Data: bytes.Repeat([]byte{0}, len(data))}}
	if _, err := ResolveArchives(t.Context(), source, selected, options); err == nil || !strings.Contains(err.Error(), "bytes do not match") {
		t.Fatalf("stale local archive error was %v", err)
	}

	selected.UseDist = false
	selected.Assets[0].Digest = ""
	checksum := []byte(strings.TrimPrefix(asset.Digest, "sha256:") + "  " + asset.Name + "\n")
	selected.Assets = append(selected.Assets, assetFromBytes("checksums.txt", checksum))
	source["checksums.txt"] = checksum
	if _, err := ResolveArchives(t.Context(), source, selected, options); err != nil {
		t.Fatalf("published checksum fallback failed: %v", err)
	}
}

func TestResolveArchivesVerifiesTaggedChecksumAssets(t *testing.T) {
	for _, tc := range []struct {
		name, filename, wantErr string
		config                  ChecksumHint
		verifiedGitHubDigest    bool
		wrongChecksum           bool
		badChecksumAssetDigest  bool
		otherChecksums          bool
	}{
		{name: "custom SHA512 checksum list", filename: "project-v1.2.3-integrity.txt", config: ChecksumHint{Algorithm: "sha512", NameTemplate: "{{ .ProjectName }}-{{ .Tag }}-integrity.txt"}},
		{name: "default split BLAKE2b sidecar", filename: "project_1.2.3_linux_amd64.tar.gz.blake2b", config: ChecksumHint{Algorithm: "blake2b", Split: true}},
		{name: "custom split filename", filename: "project_1.2.3_linux_amd64.tar.gz.sha256.txt", config: ChecksumHint{Split: true, NameTemplate: "{{ .ArtifactName }}.{{ .Algorithm }}.txt"}},
		{name: "standard name among other lists", filename: "project_1.2.3_checksums.txt", otherChecksums: true},
		{name: "wrong published SHA512 digest", filename: "sums.txt", config: ChecksumHint{Algorithm: "sha512", NameTemplate: "sums.txt"}, wrongChecksum: true, wantErr: "verified release SHA512 digest"},
		{name: "invalid checksum asset digest", filename: "checksums.txt", badChecksumAssetDigest: true, wantErr: "checksum file digest does not match"},
		{name: "missing explicitly named checksum", filename: "checksums.txt", config: ChecksumHint{NameTemplate: "other.txt"}, wantErr: "release has no verified checksum file"},
		{name: "unsupported algorithm", config: ChecksumHint{Algorithm: "sha1"}, wantErr: "unsupported GoReleaser checksum algorithm"},
		{name: "GitHub digest with checksums disabled", config: ChecksumHint{Disable: true}, verifiedGitHubDigest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, asset, data := archiveFixture(t)
			if !tc.verifiedGitHubDigest {
				selected.Assets[0].Digest = ""
			}
			source := assetsStub{asset.Name: data}
			if tc.filename != "" {
				checksumInput := data
				if tc.wrongChecksum {
					checksumInput = []byte("different archive")
				}
				var digest []byte
				switch tc.config.Algorithm {
				case "sha512":
					sum := sha512.Sum512(checksumInput)
					digest = sum[:]
				case "blake2b":
					sum := blake2b.Sum512(checksumInput)
					digest = sum[:]
				default:
					sum := sha256.Sum256(checksumInput)
					digest = sum[:]
				}
				contents := hex.EncodeToString(digest)
				if !tc.config.Split {
					contents += "  " + asset.Name + "\n"
				}
				checksumAsset := assetFromBytes(tc.filename, []byte(contents))
				if tc.badChecksumAssetDigest {
					checksumAsset.Digest = "sha256:" + strings.Repeat("0", 64)
				}
				selected.Assets = append(selected.Assets, checksumAsset)
				source[tc.filename] = []byte(contents)
			}
			if tc.otherChecksums {
				other := assetFromBytes("other_checksums.txt", []byte("different checksum list"))
				selected.Assets = append(selected.Assets, other)
			}
			options := ArchiveOptions{Config: Hints{Checksum: tc.config}}
			got, err := ResolveArchives(t.Context(), source, selected, options)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got.Archives) != 1 {
				t.Fatalf("archives = %+v, error = %v", got.Archives, err)
			}
			if got.Archives[0].Hashes["SHA256"] != strings.TrimPrefix(asset.Digest, "sha256:") {
				t.Fatal("archive SHA256 does not match the checked bytes")
			}
		})
	}
}

func TestResolveArchivesRejectsUnsafeOrAmbiguousArtifacts(t *testing.T) {
	for _, name := range []string{"bad digest", "bad URL", "wrong machine", "unsafe member", "ambiguous ID", "missing binary"} {
		t.Run(name, func(t *testing.T) {
			selected, asset, data := archiveFixture(t)
			cfg := Hints{ProjectName: "project"}
			want := ""
			switch name {
			case "bad digest":
				asset.Digest = "sha256:" + strings.Repeat("0", 64)
				want = "SHA256 digest"
			case "bad URL":
				asset.URL = "https://user:private-marker@github.com/other/project"
				want = "invalid public release download URL"
			case "wrong machine":
				data = archiveBytes(t, "project", elf.EM_AARCH64)
				asset = assetFromBytes(asset.Name, data)
				want = "exactly one executable"
			case "unsafe member":
				data = archiveBytes(t, "../outside", elf.EM_X86_64)
				asset = assetFromBytes(asset.Name, data)
				want = "unsafe path"
			case "ambiguous ID":
				cfg.Archives = []ArchiveHint{{ID: "one"}, {ID: "two"}}
				want = "ambiguous"
			case "missing binary":
				cfg.Builds = []BuildHint{{Binary: "missing"}}
				want = "configured executable is missing"
			}
			selected.Assets[0] = asset
			_, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, ArchiveOptions{Config: cfg})
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private-marker") {
				t.Fatalf("got %v, want %s", err, want)
			}
		})
	}
}

func TestPublishedHeaderFixture(t *testing.T) {
	if os.Getenv("GENTOO_PUBLISHER_TEST_PUBLIC_RELEASE") != "1" {
		t.Skip("set GENTOO_PUBLISHER_TEST_PUBLIC_RELEASE=1 to inspect the public header release")
	}
	const repository = "arran4/header"
	client := GitHub{Repository: repository}
	selected, err := ResolveIdentity(t.Context(), client, IdentityHints{Repository: repository, ExplicitTag: "v0.0.6"})
	if err != nil {
		t.Fatal(err)
	}
	config, err := ReadConfig(t.Context(), client, selected.Identity.Commit, "auto")
	if err != nil || config.Path != ".goreleaser.yml" {
		t.Fatalf("tagged source config: %v", err)
	}
	got, err := ResolveArchives(t.Context(), client, selected, ArchiveOptions{Config: config.Hints})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Archives) != 3 {
		t.Fatalf("got %d Linux archives, want 3", len(got.Archives))
	}
	for _, archive := range got.Archives {
		if len(archive.Binaries) != 1 || archive.Binaries[0] != "header" || len(archive.Hashes["SHA256"]) != 64 {
			t.Fatalf("incomplete release evidence for %s", archive.GOARCH)
		}
		t.Logf("Verified %s (%s), %d bytes, %d members", archive.Name, archive.GOARCH, archive.Size, len(archive.Members))
	}
}

func TestDistIndexCorroboratesThePublishedArchiveSelection(t *testing.T) {
	selected, amd64, amd64Bytes := archiveFixture(t)
	arm64Bytes := archiveBytes(t, "project", elf.EM_AARCH64)
	arm64 := assetFromBytes("project_1.2.3_linux_arm64.tar.gz", arm64Bytes)
	selected.Assets = append(selected.Assets, arm64)
	selected.UseDist = true
	source := assetsStub{amd64.Name: amd64Bytes, arm64.Name: arm64Bytes}

	indexEntry := func(asset Asset, arch, id string) indexedArchive {
		record := indexedArchive{
			Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: arch, Type: "Archive",
		}
		record.Extra.ID = id
		record.Extra.Bins = []string{"project"}
		return record
	}
	first := indexEntry(amd64, "amd64", "default")
	second := indexEntry(arm64, "arm64", "default")
	options := ArchiveOptions{
		Config: Hints{ProjectName: "project", Archives: []ArchiveHint{{ID: "default"}}},
		Dist:   fstest.MapFS{amd64.Name: {Data: amd64Bytes}, arm64.Name: {Data: arm64Bytes}},
	}
	for _, tc := range []struct {
		name  string
		index []indexedArchive
		want  string
	}{
		{"matching", []indexedArchive{first, second}, ""},
		{"incomplete", []indexedArchive{first}, "omits a selected published Linux archive"},
		{"mismatched architecture", []indexedArchive{first, indexEntry(arm64, "amd64", "default")}, "mapping conflicts"},
		{"mismatched ID", []indexedArchive{first, indexEntry(arm64, "arm64", "other")}, "mapping conflicts"},
		{"duplicate asset", []indexedArchive{first, second, second}, "more than once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runOptions := options
			var err error
			runOptions.ArtifactIndex, err = json.Marshal(tc.index)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveArchives(t.Context(), source, selected, runOptions)
			if tc.want == "" {
				if err != nil || len(got.Archives) != 2 {
					t.Fatalf("got %d archives, err = %v", len(got.Archives), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got error %v, want %q", err, tc.want)
			}
		})
	}

	// Tagged names may require GoReleaser-specific template evaluation. In
	// that case the index and byte-for-byte release corroboration still work.
	options.Config.Archives[0].NameTemplate = "{{ .Env.ARCHIVE_NAME }}"
	var err error
	options.ArtifactIndex, err = json.Marshal([]indexedArchive{first, second})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveArchives(t.Context(), source, selected, options); err != nil || len(got.Archives) != 2 {
		t.Fatalf("matching dist fallback = %d archives, err = %v", len(got.Archives), err)
	}
}

func TestDistIndexCorroboratesTheTaggedArchiveLayout(t *testing.T) {
	data := archiveWithMembers(t, "release/project", elf.EM_X86_64, "release/README.md", "release/example")
	asset := assetFromBytes("project_1.2.3_linux_amd64.tar.gz", data)
	selected := SelectedRelease{
		Identity: release.Identity{Repository: repo, Tag: tag, Version: stableVersion},
		Assets:   []Asset{asset}, UseDist: true,
	}
	for _, tc := range []struct {
		name, wrapper, wantErr string
		indexedBinaries        []string
		strip                  bool
	}{
		{name: "agree", wrapper: "release/", indexedBinaries: []string{"./project"}},
		{name: "equivalent stripped paths", wrapper: "release", indexedBinaries: []string{"project"}, strip: true},
		{name: "missing index hint uses tagged binaries", wrapper: "release"},
		{name: "other executable in same archive", wrapper: "release", indexedBinaries: []string{"example"}, wantErr: "binaries conflict with the tagged GoReleaser configuration"},
		{name: "extra executable in same archive", wrapper: "release", indexedBinaries: []string{"project", "example"}, wantErr: "binaries conflict with the tagged GoReleaser configuration"},
		{name: "omitted wrapper with already qualified path", indexedBinaries: []string{"release/project"}, wantErr: "wrapper conflicts with the tagged GoReleaser configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary := "project"
			if tc.strip {
				binary = "bin/project"
			}
			index := indexedArchive{Name: asset.Name, Path: "dist/" + asset.Name, GOOS: "linux", GOARCH: "amd64", Type: "Archive"}
			index.Extra.Wrapped, index.Extra.Bins = tc.wrapper, tc.indexedBinaries
			indexData, err := json.Marshal([]indexedArchive{index})
			if err != nil {
				t.Fatal(err)
			}
			options := ArchiveOptions{
				Config: Hints{Builds: []BuildHint{{Binary: binary}}, Archives: []ArchiveHint{{WrapInDirectory: "release", StripBinaryDirectory: tc.strip}}},
				Dist:   fstest.MapFS{asset.Name: {Data: data}}, ArtifactIndex: indexData,
			}
			got, err := ResolveArchives(t.Context(), assetsStub{asset.Name: data}, selected, options)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got.Archives) != 1 {
				t.Fatalf("archives = %+v, error = %v", got.Archives, err)
			}
			if archive := got.Archives[0]; archive.WrappedIn != "release" || !slices.Equal(archive.Binaries, []string{"project"}) {
				t.Fatalf("unexpected matched archive layout %+v", archive)
			}
		})
	}
}

func TestDistArchivePathsStayInTheSelectedDirectory(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "build", "artifacts")
	assetName := "project.tar.gz"
	data := []byte("published archive bytes")
	sha := sha256.Sum256(data)
	archive := release.Archive{Size: int64(len(data)), Hashes: map[string]string{"SHA256": hex.EncodeToString(sha[:])}}
	files := fstest.MapFS{assetName: {Data: data}, "nested/" + assetName: {Data: data}}
	for _, tc := range []struct {
		name, dist, path string
		fail             bool
	}{
		{"relative root and index", "build/artifacts", "build/artifacts/" + assetName, false},
		{"relative index in absolute root", root, "build/artifacts/" + assetName, false},
		{"absolute index in relative root", "build/artifacts", filepath.Join(root, assetName), false},
		{"nested path", root, "./build/artifacts/nested/" + assetName, false},
		{"root prefix without directory boundary", root, filepath.Join(workspace, "build", "artifacts-old", assetName), true},
		{"parent escape", root, "build/artifacts/../" + assetName, true},
		{"wrong archive name", root, "build/artifacts/other.tar.gz", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := ArchiveOptions{Dist: files, DistDirectory: tc.dist, WorkingDirectory: workspace}
			err := corroborateLocal(options, indexedArchive{Name: assetName, Path: tc.path}, archive)
			if tc.fail {
				if err == nil || !strings.Contains(err.Error(), "does not stay inside") {
					t.Fatalf("expected confinement error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
