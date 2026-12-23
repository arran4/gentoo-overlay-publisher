package render_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/render"
	"github.com/stretchr/testify/require"
)

func TestNativeBinaryFixture(t *testing.T) {
	dir := os.Getenv("GENTOO_NATIVE_FIXTURE")
	if dir == "" {
		t.Skip("native Portage fixture only")
	}
	p := policy("publisher-smoke")
	p.Bindir = "/usr/bin"
	p.Homepage = "https://example.invalid"
	restrict := "strip test"
	p.Restrict = &restrict
	p.Dodoc = []config.InstallItem{{SrcID: "default", Src: "example.conf", Dst: "examples/settings.example"}, {Src: "README"}}
	p.UseFlags = []config.UseFlag{{Flag: "+man"}}
	p.Doman = []config.InstallItem{{Src: "publisher-smoke.1"}, {SrcID: "default", Src: "guide.txt", Dst: "publisher-guide.5", Use: []string{"man"}, Archs: []string{"amd64"}}, {SrcID: "default", Src: "guide.txt", Dst: "publisher-disabled.5", Use: []string{"!man"}}}
	assets := published("publisher-smoke", "amd64")
	assets.Archives[0].Members = []string{"README", "example.conf", "publisher-smoke.1", "guide.txt"}
	got, err := render.Generate(p, assets, "1.0.0", nil)
	require.NoError(t, err)
	file := filepath.Join(dir, "app-misc", "publisher-smoke-bin", "publisher-smoke-bin-1.0.0.ebuild")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
	require.NoError(t, os.WriteFile(file, []byte(got.Ebuild), 0644))
	require.Contains(t, got.Distfiles, "publisher-smoke_1.0.0_linux_amd64.tar.gz")
}
