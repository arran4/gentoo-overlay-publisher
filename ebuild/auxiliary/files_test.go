package auxiliary_test

import (
	"testing"
	"testing/fstest"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/auxiliary"
	"github.com/stretchr/testify/require"
)

func TestRead(t *testing.T) {
	source := fstest.MapFS{
		"assets/demo.conf":    {Data: []byte("example")},
		"units/sub/a.service": {Data: []byte("service a")},
		"units/b.service":     {Data: []byte("service b")},
		"other/b.service":     {Data: []byte("other")},
	}
	got, err := auxiliary.Read(source, []config.PackageFile{
		{Glob: "./assets/{{ .Name }}.conf", NameTemplate: "files/config/{{ .Name }}.conf"},
		{Glob: "units/**/*.service"},
	}, auxiliary.Variables{Name: "demo"})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{
		"config/demo.conf": []byte("example"), "a.service": []byte("service a"), "b.service": []byte("service b"),
	}, got)

	for _, rules := range [][]config.PackageFile{
		{{Glob: "../*.service"}}, {{Glob: "missing"}},
		{{Glob: "units/**/*.service", NameTemplate: "one"}},
		{{Glob: "assets/*.conf", NameTemplate: "../outside"}},
		{{Glob: "units/**/*.service"}, {Glob: "other/b.service"}},
		{{Glob: "{{ env \"TOKEN\" }}"}},
	} {
		_, err := auxiliary.Read(source, rules, auxiliary.Variables{})
		require.Error(t, err)
	}
}
