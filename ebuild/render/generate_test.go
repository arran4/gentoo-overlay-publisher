package render_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/ir"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/render"
	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/stretchr/testify/require"
)

func published(name string, architectures ...string) release.Release {
	out := release.Release{Identity: release.Identity{Version: "1.0.0"}}
	for _, arch := range architectures {
		pattern := name + "_1.0.0_linux_%s.tar.gz"
		if name == "myapp" {
			pattern = "default_linux_%s.tar.gz"
		}
		file := fmt.Sprintf(pattern, arch)
		out.Archives = append(out.Archives, release.Archive{
			ID: "default", Name: file, URL: "https://dummyhost/download//" + file,
			GOOS: "linux", GOARCH: arch, Binaries: []string{name},
		})
	}
	return out
}

func policy(name string) config.Resolved {
	return config.Resolved{GentooOverlay: config.GentooOverlay{
		Name: name, License: "MIT", MetadataPolicy: config.MetadataPolicy{Description: name},
		InstallPolicy: config.InstallPolicy{Bindir: "/opt/bin"},
	}}
}

func assertSourceGolden(t *testing.T, name, content string) {
	t.Helper()
	filename := filepath.Join("testdata", name+".golden")
	data, err := os.ReadFile(filename)
	require.NoError(t, err)
	require.Equal(t, string(data), content)
}

func TestForkGoldenEbuilds(t *testing.T) {
	type fixture struct {
		name    string
		policy  config.Resolved
		release release.Release
	}
	single := policy("foo")
	complex := single
	complex.Dobin = []config.InstallItem{{Src: "bin1"}}
	complex.Doexe = []config.InstallItem{
		{Src: "exe1", Dst: "/opt/foo/exe1"},
		{Src: "exe2", Dst: "/opt/foo/exe2"},
		{Src: "exe3", Dst: "/usr/local/bin/exe3"},
	}
	complex.Doins = []config.InstallItem{
		{Src: "ins1", Dst: "/etc/foo/ins1"}, {Src: "ins2"}, {Src: "ins3", Dst: "/etc/foo/ins3"},
	}
	complex.Systemd = []config.InstallItem{{Src: "sys1.service"}, {Src: "sys2.service", Dst: "sys2-rename.service"}}

	doins := single
	doins.Doins = []config.InstallItem{
		{Src: "config.yaml", Dst: "/etc/foo/foo.conf"}, {Src: "simple.yaml"},
	}
	doins.Doman = []config.InstallItem{{Src: "foo.1"}}

	extra := single
	extra.ExtraInstall = `dobin "${DISTDIR}/foo"`

	systemd := single
	systemd.UseFlags = []config.UseFlag{{Flag: "+systemd"}}
	systemd.Doinitd = []config.InstallItem{{Src: "foo.init", Dst: "foo", Use: []string{"!systemd"}}}
	systemd.Dosym = []config.InstallItem{{Src: "/usr/bin/foo", Dst: "/usr/bin/bar"}}
	systemd.Systemd = []config.InstallItem{{Src: "foo.service", Use: []string{"systemd"}}}

	specific := policy("myapp")
	specific.Doexe = []config.InstallItem{{SrcID: "default", Archs: []string{"amd64"}, Dst: "/opt/bin/foo"}}
	three := policy("myapp")
	three.Doexe = []config.InstallItem{
		{SrcID: "default", Archs: []string{"amd64"}, Dst: "/opt/bin/foo-amd64"},
		{SrcID: "default", Archs: []string{"arm64"}, Dst: "/opt/bin/foo-arm64"},
	}
	mismatch := policy("myapp")
	mismatch.Doins = []config.InstallItem{{
		SrcID: "default", Src: "config.yaml", Dst: "/etc/myapp/config.yaml", Archs: []string{"amd64", "arm64"},
	}}
	mismatchRelease := published("myapp", "amd64", "arm64")
	for i := range mismatchRelease.Archives {
		archive := &mismatchRelease.Archives[i]
		archive.Binaries = []string{archive.Binaries[0] + "-" + archive.GOARCH}
		archive.Members = []string{"config.yaml"}
	}

	for _, f := range []fixture{
		{"TestDoRunSingleArch", single, published("foo", "amd64")},
		{"TestDoRunDifferentBinaries", single, published("foo", "amd64", "arm64")},
		{"TestComplexInstallersTracking", complex, published("foo", "amd64")},
		{"TestDoRunWithDoinsAndDoman", doins, published("foo", "amd64")},
		{"TestDoRunWithExtraInstall", extra, published("foo", "amd64")},
		{"TestDoRunWithSystemdAndUseFlags", systemd, published("foo", "amd64")},
		{"TestGentooArchSpecificSuppression", specific, published("myapp", "amd64", "arm64")},
		{"TestGentooThreeArchSpecificSuppression", three, published("myapp", "amd64", "arm64", "arm")},
		{"TestGentooMismatchedArchiveBypass", mismatch, mismatchRelease},
	} {
		t.Run(f.name, func(t *testing.T) {
			got, err := render.Generate(f.policy, f.release, "1.0.0", nil)
			require.NoError(t, err)
			assertSourceGolden(t, f.name, got.Ebuild)
		})
	}
}

func TestTemplateScenarios(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules []config.InstallItem
	}{
		{"scenario_1", []config.InstallItem{
			{Src: "prog1", Archs: []string{"amd64", "arm64"}},
			{Src: "prog2", Archs: []string{"amd64", "arm64"}},
		}},
		{"scenario_2", []config.InstallItem{
			{Src: "prog1_x86", Dst: "prog1", Archs: []string{"amd64"}},
			{Src: "prog2_x86", Dst: "prog2", Archs: []string{"amd64"}},
			{Src: "prog1_arm", Dst: "prog1", Archs: []string{"arm64"}},
			{Src: "prog2_arm", Dst: "prog2", Archs: []string{"arm64"}},
		}},
		{"scenario_3", []config.InstallItem{
			{Src: "prog1_x86", Dst: "prog1", Archs: []string{"amd64"}},
			{Src: "prog2"},
			{Src: "prog1_arm", Dst: "prog1", Archs: []string{"arm64"}},
			{Src: "prog3", Dst: "prog2", Archs: []string{"arm64"}},
		}},
		{"scenario_doexe", []config.InstallItem{
			{Src: "custom_bin", Dst: "/opt/custom/custom_bin"},
			{Src: "renamed_bin_x86", Dst: "/opt/other/renamed_bin", Archs: []string{"amd64"}},
			{Src: "default_bin"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := ir.Plan(config.InstallPolicy{Bindir: "/opt/bin", Doexe: tc.rules}, nil, nil)
			require.NoError(t, err)
			content, err := (render.Ebuild{Description: "test scenario ebuild", License: "MIT", Plan: plan}).Render()
			require.NoError(t, err)
			assertSourceGolden(t, filepath.Join("TestTemplateScenarios", tc.name+".txt"), content)
		})
	}
}

func TestAuxiliaryFilesAndEclassOrder(t *testing.T) {
	p := policy("foo")
	p.Eclasses = []string{"systemd", "desktop", "systemd"}
	p.Systemd = []config.InstallItem{{Src: "nested/foo.service", Dst: "daemon.service", Use: []string{"systemd"}}}
	p.MetaCache = true
	assets := published("foo", "amd64", "arm64")
	assets.Archives[0].Members = []string{"nested/foo.service"}
	aux := map[string][]byte{"nested/foo.service": []byte("[Service]")}
	got, err := render.Generate(p, assets, "1.0.0", aux)
	require.NoError(t, err)
	require.Contains(t, got.Ebuild, "inherit systemd desktop")
	require.Contains(t, got.Ebuild, `systemd_newunit "${FILESDIR}/nested/foo.service" "daemon.service"`)
	require.Empty(t, got.MetaCache)
	require.Len(t, got.Warnings, 1)
	require.Equal(t, aux, got.Auxiliary)
	assets.Archives[1].Members = []string{"nested/foo.service"}
	got, err = render.Generate(p, assets, "1.0.0", aux)
	require.NoError(t, err)
	require.Empty(t, got.Auxiliary)
	require.Contains(t, got.Ebuild, `systemd_newunit "nested/foo.service" "daemon.service"`)

	_, err = render.Generate(p, assets, "1.0.0", map[string][]byte{"../unsafe": {}})
	require.ErrorContains(t, err, "inside the package")
	_, err = render.Generate(p, assets, "1.0.0", map[string][]byte{"binary": {0}})
	require.ErrorContains(t, err, "binary")
	p.SkipFilesValidation = true
	_, err = render.Generate(p, assets, "1.0.0", map[string][]byte{"binary": {0}})
	require.NoError(t, err)
}

func TestGenerateMultiArchiveAndTargetCoverage(t *testing.T) {
	p := policy("foo")
	p.Doexe = []config.InstallItem{{SrcID: "plugin", Src: "helper", Dst: "demo-helper"}}
	assets := published("foo", "arm64", "amd64")
	assets.Archives = append(assets.Archives, release.Archive{
		ID: "plugin", Name: "addon.tar.gz", URL: "https://dummyhost/addon.tar.gz", GOOS: "linux", GOARCH: "arm64", Binaries: []string{"helper", "other"},
	})
	got, err := render.Generate(p, assets, "1.0.0", nil)
	require.NoError(t, err)
	require.Len(t, got.Distfiles, 3)
	require.Contains(t, got.Ebuild, "arm64? (\n")
	require.Contains(t, got.Ebuild, `newexe "helper" "demo-helper"`)
	require.Contains(t, got.Ebuild, `doexe "other"`)
	require.Contains(t, got.Ebuild, "if use arm64; then")
	p.Keywords = []string{"~riscv"}
	_, err = render.Generate(p, assets, "1.0.0", nil)
	require.ErrorContains(t, err, "matching Linux archive")
	_, err = render.Generate(p, assets, "1.0.0-dev.1", nil)
	require.ErrorContains(t, err, "Gentoo PV")
}

func TestForkYAMLFlowsThroughTypedProgram(t *testing.T) {
	data, err := os.ReadFile("../../config/testdata/fork-example.yaml")
	require.NoError(t, err)
	layer, err := config.ParseGoReleaserStanza("fork example", data)
	require.NoError(t, err)
	resolved, err := config.Resolve(config.Context{ProjectName: "myproject", Tag: "v1.0.0"}, layer)
	require.NoError(t, err)
	assets := published("myproject", "amd64", "arm64")
	for i := range assets.Archives {
		assets.Archives[i].ID = "foo"
	}
	got, err := render.Generate(resolved[0], assets, "1.0.0", map[string][]byte{"myproject.init": []byte("service")})
	require.NoError(t, err)
	for _, fragment := range []string{
		`newbin "path/to/bin"`, `newconfd "path/to/conf"`, `dodir "/var/lib/myproject"`,
		`dodoc "README.md"`, `newenvd "path/to/env"`, `newexe "path/to/script.sh"`,
		`newheader "path/to/header.h"`, `newinitd "path/to/init"`, `newins "path/to/file"`,
		`doman "man/myproject.1"`, `newsbin "path/to/sbin"`, `dosym "/usr/bin/myproject"`,
		`newins "path/to/service.service"`,
	} {
		require.Contains(t, got.Ebuild, fragment)
	}
}

func TestGenerateRejectsEscapingInstallPaths(t *testing.T) {
	for name, item := range map[string]config.InstallItem{
		"destination traversal": {Src: "bin1", Dst: "/opt/../../etc/x"},
		"relative traversal":    {Src: "bin1", Dst: "../../etc/x"},
		"source traversal":      {Src: "../x"},
		"newline":               {Src: "bin1\nx"},
	} {
		t.Run(name, func(t *testing.T) {
			p := policy("foo")
			p.Doins = []config.InstallItem{item}
			_, err := render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
			require.Error(t, err)
		})
	}
	p := policy("foo")
	p.Dosym = []config.InstallItem{{Src: "../lib/foo/bin1", Dst: "/usr/bin/foo-link"}}
	_, err := render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
	require.NoError(t, err)
}

func TestBinaryMetadataAndNoBuild(t *testing.T) {
	p := policy("foo")
	restrict := "strip test"
	p.Slot = "1"
	p.Restrict = &restrict
	p.BuildDependencies = "dev-util/pkgconf"
	p.CompileDependencies = "dev-libs/example"
	p.RuntimeDependencies = "dev-util/github-cli"
	p.MetaCache = true
	got, err := render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
	require.NoError(t, err)
	for _, want := range []string{`SLOT="1"`, `RESTRICT="strip test"`, `BDEPEND="dev-util/pkgconf"`, `DEPEND="dev-libs/example"`, `RDEPEND="dev-util/github-cli"`, "src_configure() { :; }", "src_compile() { :; }"} {
		require.Contains(t, got.Ebuild, want)
	}
	for _, want := range []string{"SLOT=1", "RESTRICT=strip test", "RDEPEND=dev-util/github-cli", "BDEPEND=dev-util/pkgconf", "DEPEND=dev-libs/example", "DEFINED_PHASES=compile configure install"} {
		require.Contains(t, got.MetaCache, want)
	}
	empty := ""
	p.Restrict = &empty
	got, err = render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
	require.NoError(t, err)
	require.Contains(t, got.Ebuild, `RESTRICT=""`)
}

func TestTypedDocumentationInstallItems(t *testing.T) {
	p := policy("foo")
	p.Dodoc = []config.InstallItem{
		{SrcID: "default", Src: "examples/gocdmrc", Dst: "examples/gocdmrc.example", Use: []string{"examples"}, Archs: []string{"amd64"}},
		{Src: "files/guide.txt", Dst: "guide.txt"},
		{Src: "app/README"},
	}
	assets := published("foo", "amd64", "arm64")
	for i := range assets.Archives {
		assets.Archives[i].Members = []string{"README", "examples/gocdmrc"}
		assets.Archives[i].WrappedIn = "app"
	}
	got, err := render.Generate(p, assets, "1.0.0", map[string][]byte{"guide.txt": []byte("guide")})
	require.NoError(t, err)
	require.Contains(t, got.Ebuild, `docinto examples`)
	require.Contains(t, got.Ebuild, `newdoc "app/examples/gocdmrc" "gocdmrc.example"`)
	require.Contains(t, got.Ebuild, `dodoc "${FILESDIR}/guide.txt"`)
	require.Contains(t, got.Ebuild, `dodoc "app/README"`)
	require.Contains(t, got.Ebuild, `use examples`)
	require.Contains(t, got.Ebuild, `use amd64`)
	require.Contains(t, got.Ebuild, `IUSE="examples"`)
	require.Equal(t, map[string][]byte{"guide.txt": []byte("guide")}, got.Auxiliary)
	p.Dodoc = []config.InstallItem{{SrcID: "default", Src: "missing"}}
	_, err = render.Generate(p, assets, "1.0.0", nil)
	require.ErrorContains(t, err, "source is missing")
	p.Dodoc = []config.InstallItem{{SrcID: "default"}}
	_, err = render.Generate(p, assets, "1.0.0", nil)
	require.ErrorContains(t, err, "src is required")
	p.Dodoc = []config.InstallItem{{Src: "README", Dst: "../outside"}}
	_, err = render.Generate(p, assets, "1.0.0", nil)
	require.ErrorContains(t, err, "must not contain")
	p.Dodoc = []config.InstallItem{{Src: "README", Dst: "/usr/share/example"}}
	_, err = render.Generate(p, assets, "1.0.0", nil)
	require.ErrorContains(t, err, "dst must be relative")
}

func TestTypedManpageInstallItems(t *testing.T) {
	p := policy("foo")
	p.Doman = []config.InstallItem{
		{SrcID: "default", Src: "manuals/guide.txt", Dst: "foo-guide.5", Use: []string{"man"}, Archs: []string{"amd64"}},
		{Src: "files/foo.1"},
		{Src: "app/manuals/plain.8"},
	}
	assets := published("foo", "amd64", "arm64")
	for i := range assets.Archives {
		assets.Archives[i].Members = []string{"manuals/guide.txt", "manuals/plain.8"}
		assets.Archives[i].WrappedIn = "app"
	}
	got, err := render.Generate(p, assets, "1.0.0", map[string][]byte{"foo.1": []byte("manpage")})
	require.NoError(t, err)
	require.Contains(t, got.Ebuild, `newman "app/manuals/guide.txt" "foo-guide.5"`)
	require.Contains(t, got.Ebuild, `doman "${FILESDIR}/foo.1"`)
	require.Contains(t, got.Ebuild, `doman "app/manuals/plain.8"`)
	require.Contains(t, got.Ebuild, `use man`)
	require.Contains(t, got.Ebuild, `use amd64`)
	require.Contains(t, got.Ebuild, `IUSE="man"`)
	for _, tc := range []struct {
		item config.InstallItem
		want string
	}{
		{config.InstallItem{SrcID: "default", Src: "missing"}, "source is missing"},
		{config.InstallItem{SrcID: "default"}, "src is required"},
		{config.InstallItem{Src: "foo.1", Dst: "../foo.1"}, "must not contain"},
		{config.InstallItem{Src: "foo.1", Dst: "foo.txt"}, "must end in a manual section"},
		{config.InstallItem{Src: "foo.1", Dst: "/usr/share/man/man2/foo.1"}, "expected /usr/share/man/man1/"},
	} {
		p.Doman = []config.InstallItem{tc.item}
		_, err := render.Generate(p, assets, "1.0.0", nil)
		require.ErrorContains(t, err, tc.want)
	}
}

func TestSourceURIExpression(t *testing.T) {
	for _, tc := range []struct {
		source render.Source
		want   string
	}{
		{render.Source{URI: "https://example.invalid/tool-1.0.tar.gz", File: "tool-1.0.tar.gz"}, "https://example.invalid/tool-1.0.tar.gz"},
		{render.Source{URI: "https://example.invalid/tool.tar.gz", File: "tool-1.0.tar.gz"}, "https://example.invalid/tool.tar.gz -> tool-1.0.tar.gz"},
		{render.Source{URI: "https://example.invalid/%74ool.tar.gz", File: "tool.tar.gz"}, "https://example.invalid/%74ool.tar.gz -> tool.tar.gz"},
		{render.Source{URI: "https://example.invalid/tool.tar.gz/", File: "tool.tar.gz"}, "https://example.invalid/tool.tar.gz/ -> tool.tar.gz"},
	} {
		require.Equal(t, tc.want, tc.source.Expression())
	}
}

func TestNativeEbuildStyle(t *testing.T) {
	p := policy("txtar")
	p.Bindir = "/usr/bin"
	p.License = "BSD"
	p.Homepage = "https://pkg.go.dev/github.com/arran4/txtar"
	p.Description = "txtar enhanced and with a cli tool"
	restrict := "strip"
	p.Restrict = &restrict
	p.MetaCache = true
	p.Dobin = []config.InstallItem{{SrcID: "default", Src: "txtar"}}
	p.Dodoc = []config.InstallItem{{Src: "LICENSE"}, {Src: "README.md"}}
	assets := release.Release{Identity: release.Identity{Tag: "v0.0.10", Version: "0.0.10"}}
	for _, arch := range []string{"amd64", "arm64"} {
		name := fmt.Sprintf("txtar_0.0.10_linux_%s.tar.gz", arch)
		assets.Archives = append(assets.Archives, release.Archive{ID: "default", Name: name, URL: "https://github.com/arran4/txtar/releases/download/v0.0.10/" + name, GOOS: "linux", GOARCH: arch, Binaries: []string{"txtar"}, Members: []string{"LICENSE", "README.md"}})
	}
	got, err := render.Generate(p, assets, "0.0.10", nil)
	require.NoError(t, err)
	require.NotContains(t, got.Ebuild, `IUSE=""`)
	require.NotContains(t, got.MetaCache, "IUSE=")
	require.True(t, strings.HasSuffix(got.Ebuild, "\n"))
	require.Less(t, strings.Index(got.Ebuild, `S="${WORKDIR}"`), strings.Index(got.Ebuild, `LICENSE="BSD"`))
	require.NotContains(t, got.Ebuild, " -> ")
	require.NotContains(t, got.MetaCache, " -> ")
	for _, line := range strings.Split(got.Ebuild, "\n") {
		require.False(t, strings.HasPrefix(line, " "), "unexpected leading space: %q", line)
		require.LessOrEqual(t, len(line), 120, "long line: %q", line)
	}
	for _, archive := range assets.Archives {
		require.Contains(t, got.Ebuild, archive.URL)
		require.Contains(t, got.Distfiles, archive.Name)
	}
	require.Contains(t, got.Ebuild, "\tdobin \"txtar\"")
	require.Contains(t, got.Ebuild, "\tdodoc \"README.md\"")
}

func TestGeneratedNotice(t *testing.T) {
	custom, empty, unsafe := "Generated by a library consumer.", "", "not a comment\nEAPI=7"
	for _, tc := range []struct {
		name    string
		notice  *string
		prefix  string
		invalid bool
	}{
		{"default", nil, "# This file was generated by Gentoo Overlay Publisher. DO NOT EDIT.\nEAPI=8\n", false},
		{"custom", &custom, "# Generated by a library consumer.\nEAPI=8\n", false},
		{"omitted", &empty, "EAPI=8\n", false},
		{"multiline", &unsafe, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy("foo")
			p.GeneratedNotice = tc.notice
			got, err := render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
			if tc.invalid {
				require.ErrorContains(t, err, "generated notice must be a single line")
				return
			}
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(got.Ebuild, tc.prefix), "%q", got.Ebuild)
		})
	}
}

func TestProducerDisplayName(t *testing.T) {
	custom, empty := "A different notice.", ""
	for _, tc := range []struct {
		name, producer string
		notice         *string
		prefix         string
		invalid        bool
	}{
		{"default", "", nil, "# This file was generated by Gentoo Overlay Publisher. DO NOT EDIT.\n", false},
		{"named", "My packaging program", nil, "# This file was generated by My packaging program. DO NOT EDIT.\n", false},
		{"explicit override", "My packaging program", &custom, "# A different notice.\n", false},
		{"explicit omission", "My packaging program", &empty, "EAPI=8\n", false},
		{"blank", "  ", nil, "", true},
		{"multiline", "bad\nname", nil, "", true},
		{"control even with override", "bad\x00name", &custom, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy("foo")
			p.ProducerName = tc.producer
			p.GeneratedNotice = tc.notice
			got, err := render.Generate(p, published("foo", "amd64"), "1.0.0", nil)
			if tc.invalid {
				require.ErrorContains(t, err, "producer name must be a nonblank single line")
				return
			}
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(got.Ebuild, tc.prefix), "%q", got.Ebuild)
		})
	}
}
