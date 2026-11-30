package metadata

import (
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/stretchr/testify/require"
)

func TestMetadataPreservesOrderedUnknownContentWhileUpdatingManagedFields(t *testing.T) {
	input := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata custom="root">
  <!-- before maintainer -->
  <maintainer type="person" custom="x">
    <email>alice@example.com</email>
    <name>Old Name</name>
    <description>Lead maintainer</description>
    <unknown maintainer-attr="kept">maintainer child</unknown>
  </maintainer>
  <!-- between elements -->
  <doc lang="de">https://example.com/de</doc>
  <longdescription lang="en" custom="long">A long description.</longdescription>
  <use custom="use"><flag name="systemd" custom="flag">Old description</flag><unknown-use>keep</unknown-use></use>
  <upstream custom="upstream">
    <remote-id type="github">owner/repo</remote-id>
    <unknown attr="x">upstream child</unknown>
  </upstream>
  <unknown-top attr="kept">top-level child</unknown-top>
</pkgmetadata>`)
	metadata, err := ParseMetadata(input)
	require.NoError(t, err)
	require.NoError(t, metadata.AddMaintainers([]config.Maintainer{{Email: "alice@example.com", Name: "Alice Updated", Type: "person"}}))
	metadata.AddUseFlags([]config.UseFlag{{Flag: "systemd", Description: "Install service unit"}})
	metadata.SetLongDescription("New long desc.")
	require.NoError(t, metadata.SetUpstream("https://bugs.example.com", "https://docs.example.com", []config.RemoteID{{Type: "pypi", ID: "mypackage"}}))

	output, err := metadata.Render()
	require.NoError(t, err)
	text := string(output)
	for _, expected := range []string{
		`custom="root"`, `<!-- before maintainer -->`, `<!-- between elements -->`,
		`<maintainer type="person" custom="x">`, `<name>Alice Updated</name>`,
		`<description>Lead maintainer</description>`, `maintainer-attr="kept"`,
		`<doc lang="de">https://example.com/de</doc>`,
		`<longdescription lang="en" custom="long">A long description.</longdescription>`,
		`<use custom="use">`, `<flag name="systemd" custom="flag">Install service unit</flag>`, `<unknown-use>keep</unknown-use>`,
		`<upstream custom="upstream">`, `<remote-id type="github">owner/repo</remote-id>`,
		`<unknown attr="x">upstream child</unknown>`, `<unknown-top attr="kept">top-level child</unknown-top>`,
		`<longdescription>New long desc.</longdescription>`,
		`<bugs-to>https://bugs.example.com</bugs-to>`, `<doc>https://docs.example.com</doc>`,
		`<remote-id type="pypi">mypackage</remote-id>`,
	} {
		require.Contains(t, text, expected)
	}
	require.Less(t, strings.Index(text, "before maintainer"), strings.Index(text, "between elements"))
	require.Less(t, strings.Index(text, "between elements"), strings.Index(text, "longdescription"))
	require.Less(t, strings.Index(text, "longdescription"), strings.Index(text, "remote-id"))
}

func TestMetadataPreservesNamespacesAndEditsUnqualifiedFields(t *testing.T) {
	const prefix = `<?xml version="1.0" encoding="UTF-8"?>
<!-- Before the document -->
<!DOCTYPE pkgmetadata SYSTEM "https://www.gentoo.org/dtd/metadata.dtd">
`
	const suffix = "\n<!-- After the document -->\n"
	input := prefix + `<pkgmetadata xmlns:ext="urn:gentoo-extension">
  <ext:use><ext:flag name="feature">Extension flag</ext:flag></ext:use>
  <use xmlns="urn:other-extension"><flag name="feature">Other namespace</flag></use>
  <use><flag ext:name="feature">Extension-only attribute</flag><flag name="feature">Old description</flag></use>
  <maintainer ext:type="external"><email>a@example.org</email></maintainer>
  <ext:upstream><ext:doc>extension docs</ext:doc></ext:upstream>
  <upstream><remote-id ext:type="github">org/repo</remote-id></upstream>
</pkgmetadata>` + suffix
	doc, err := ParseMetadata([]byte(input))
	require.NoError(t, err)
	doc.AddUseFlags([]config.UseFlag{{Flag: "feature", Description: "New description"}})
	require.NoError(t, doc.AddMaintainers([]config.Maintainer{{Email: "a@example.org", Type: "project"}}))
	require.NoError(t, doc.SetUpstream("", "https://example.org", []config.RemoteID{{Type: "github", ID: "org/repo"}}))
	result, err := doc.Render()
	require.NoError(t, err)
	text := string(result)
	require.True(t, strings.HasPrefix(text, prefix))
	require.True(t, strings.HasSuffix(text, suffix))
	for _, expected := range []string{
		`xmlns:ext="urn:gentoo-extension"`,
		`<ext:use><ext:flag name="feature">Extension flag</ext:flag></ext:use>`,
		`<use xmlns="urn:other-extension"><flag name="feature">Other namespace</flag></use>`,
		`<flag ext:name="feature">Extension-only attribute</flag>`,
		`<flag name="feature">New description</flag>`,
		`<maintainer ext:type="external" type="project">`,
		`<ext:upstream><ext:doc>extension docs</ext:doc></ext:upstream>`,
		`<remote-id ext:type="github">org/repo</remote-id>`,
		`<remote-id type="github">org/repo</remote-id>`,
		`<doc>https://example.org</doc>`,
	} {
		require.Contains(t, text, expected)
	}
	require.NotContains(t, text, `Old description`)
	parsed, err := ParseMetadata(result)
	require.NoError(t, err)
	parsed.AddUseFlags([]config.UseFlag{{Flag: "feature", Description: "New description"}})
	require.NoError(t, parsed.AddMaintainers([]config.Maintainer{{Email: "a@example.org", Type: "project"}}))
	require.NoError(t, parsed.SetUpstream("", "https://example.org", []config.RemoteID{{Type: "github", ID: "org/repo"}}))
	rerun, err := parsed.Render()
	require.NoError(t, err)
	require.Equal(t, result, rerun)
}

func TestMetadataPreservesExistingUseDescriptionMarkup(t *testing.T) {
	const preserved = `<flag name="peer" xml:space="preserve"><pkg>app-misc/one</pkg>` + " \t " + `<pkg>app-misc/two</pkg><?note kept?> and <cat>net-misc</cat>.</flag>`
	doc, err := ParseMetadata([]byte("<pkgmetadata>\n  <use>\n    " + preserved + "\n  </use>\n</pkgmetadata>\n"))
	require.NoError(t, err)
	doc.AddUseFlags([]config.UseFlag{{Flag: "new", Description: "New USE flag"}})
	output, err := doc.Render()
	require.NoError(t, err)
	require.Contains(t, string(output), preserved)
	require.Contains(t, string(output), "\n    <flag name=\"new\">New USE flag</flag>\n  </use>")
}

func TestMetadataUseUpdatesPreserveTranslatedAndRestrictedDescriptions(t *testing.T) {
	for _, tc := range []struct {
		name, initial, expected string
	}{
		{name: "existing English block", initial: `<use lang="en"><flag name="feature" restrict="&lt;app-misc/demo-2">Older release</flag><flag name="feature">Old general description</flag></use>`,
			expected: `<use lang="en"><flag name="feature" restrict="&lt;app-misc/demo-2">Older release</flag><flag name="feature">New general description</flag></use>`},
		{name: "only a restricted English description", initial: `<use><flag name="feature" restrict="&lt;app-misc/demo-2">Older release</flag></use>`,
			expected: `<use><flag name="feature" restrict="&lt;app-misc/demo-2">Older release</flag><flag name="feature">New general description</flag></use>`},
		{name: "only translated descriptions", expected: `<flag name="feature">New general description</flag>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const french = `<use lang="fr"><flag name="feature">Description française</flag></use>`
			const german = `<use xml:lang="de"><flag name="feature">Deutsche Beschreibung</flag></use>`
			doc, err := ParseMetadata([]byte("<pkgmetadata>" + french + german + tc.initial + "</pkgmetadata>"))
			require.NoError(t, err)
			flags := []config.UseFlag{{Flag: "+feature", Description: "New general description"}}
			doc.AddUseFlags(flags)
			out, err := doc.Render()
			require.NoError(t, err)
			require.Contains(t, string(out), french)
			require.Contains(t, string(out), german)
			require.Contains(t, string(out), tc.expected)
			if tc.initial == "" {
				require.Contains(t, string(out), "<use>")
			}
			require.Equal(t, 1, strings.Count(string(out), "New general description"))

			doc, err = ParseMetadata(out)
			require.NoError(t, err)
			doc.AddUseFlags(flags)
			rerun, err := doc.Render()
			require.NoError(t, err)
			require.Equal(t, out, rerun)
		})
	}
}

func TestMetadataMaintainerUpdatesPreserveRestrictedEntriesAndAreAtomic(t *testing.T) {
	const restricted = `<maintainer restrict="&lt;app-misc/demo-2" type="person"><email>team@example.org</email><name>Earlier maintainer</name></maintainer>`
	const general = `<maintainer type="person"><email>team@example.org</email><name>General maintainer</name></maintainer>`
	for _, initial := range []string{"", general} {
		doc, err := ParseMetadata([]byte("<pkgmetadata>" + restricted + initial + "</pkgmetadata>"))
		require.NoError(t, err)
		maintainers := []config.Maintainer{{Email: "team@example.org", Name: "New maintainer name", Type: "project"}}
		require.NoError(t, doc.AddMaintainers(maintainers))
		out, err := doc.Render()
		require.NoError(t, err)
		require.Contains(t, string(out), restricted)
		require.Contains(t, string(out), `<maintainer type="project">`)
		require.Equal(t, 1, strings.Count(string(out), `<name>New maintainer name</name>`))
		require.Equal(t, 2, strings.Count(string(out), `<email>team@example.org</email>`))
		require.NotContains(t, string(out), "General maintainer")

		err = doc.AddMaintainers([]config.Maintainer{
			{Email: "team@example.org", Name: "Should not be committed"},
			{Email: "invalid@example.org", Type: "invalid"},
		})
		require.Error(t, err)
		after, err := doc.Render()
		require.NoError(t, err)
		require.Equal(t, out, after)
	}
}

func TestMetadataAddsMaintainerWithoutDiscardingExistingChildren(t *testing.T) {
	metadata, err := ParseMetadata([]byte(`<pkgmetadata><maintainer custom="x"><email>a@example.com</email><unknown>keep</unknown></maintainer></pkgmetadata>`))
	require.NoError(t, err)
	require.NoError(t, metadata.AddMaintainers([]config.Maintainer{
		{Email: "a@example.com", Name: "A"}, // omitted defaults to person
		{Email: "b@example.com", Name: "B", Type: "project"},
	}))
	content, err := metadata.Render()
	require.NoError(t, err)
	require.Contains(t, string(content), `<unknown>keep</unknown>`)
	require.Contains(t, string(content), `<maintainer custom="x" type="person">`)
	require.Contains(t, string(content), `<maintainer type="project">`)
	require.ElementsMatch(t, []string{"a@example.com", "b@example.com"}, metadata.MaintainerEmails())

	err = metadata.AddMaintainers([]config.Maintainer{
		{Email: "invalid@example.com", Name: "Invalid", Type: "invalid"},
	})
	require.ErrorContains(t, err, "invalid gentoo maintainer type \"invalid\"")
}

func TestMetadataUpstreamRemoteIDs(t *testing.T) {
	metadata := NewMetadata()
	require.NoError(t, metadata.SetUpstream("", "", []config.RemoteID{
		{Type: " github ", ID: " owner/repo "},
		{Type: " github ", ID: " owner/repo "}, // duplicate should be ignored
		{Type: " pypi ", ID: " mypackage "},
	}))
	content, err := metadata.Render()
	require.NoError(t, err)
	text := string(content)
	require.Equal(t, 1, strings.Count(text, `<remote-id type="github">owner/repo</remote-id>`))
	require.Equal(t, 1, strings.Count(text, `<remote-id type="pypi">mypackage</remote-id>`))

	// Add another existing
	require.NoError(t, metadata.SetUpstream("", "", []config.RemoteID{
		{Type: "github", ID: "owner/repo"},
		{Type: "gitlab", ID: "owner/repo"},
	}))
	content, err = metadata.Render()
	require.NoError(t, err)
	text = string(content)
	require.Equal(t, 1, strings.Count(text, `<remote-id type="github">owner/repo</remote-id>`))
	require.Equal(t, 1, strings.Count(text, `<remote-id type="pypi">mypackage</remote-id>`))
	require.Equal(t, 1, strings.Count(text, `<remote-id type="gitlab">owner/repo</remote-id>`))

	err = metadata.SetUpstream("", "", []config.RemoteID{{ID: "foo"}})
	require.ErrorContains(t, err, "remote_ids[0] is invalid: type is required for id \"foo\"")
	err = metadata.SetUpstream("", "", []config.RemoteID{{Type: "foo"}})
	require.ErrorContains(t, err, "remote_ids[0] is invalid: id is required for type \"foo\"")

	err = metadata.SetUpstream("", "", []config.RemoteID{{Type: "   ", ID: "foo"}})
	require.ErrorContains(t, err, "remote_ids[0] is invalid: type is required for id \"foo\"")

	err = metadata.SetUpstream("", "", []config.RemoteID{{Type: "foo", ID: "   "}})
	require.ErrorContains(t, err, "remote_ids[0] is invalid: id is required for type \"foo\"")

	// Ensure nothing was committed to the metadata node from the failed calls
	content2, _ := metadata.Render()
	text = string(content2)
	require.Equal(t, 0, strings.Count(text, `<remote-id type="foo">`))

	require.NoError(t, metadata.SetUpstream("", "", []config.RemoteID{
		{Type: "github", ID: "new/repo"},
	}))
	content, _ = metadata.Render()
	require.Equal(t, 1, strings.Count(string(content), `<remote-id type="github">new/repo</remote-id>`))
	require.Equal(t, 1, strings.Count(string(content), `<remote-id type="github">owner/repo</remote-id>`))
}

func TestMetadataUpstreamDoc(t *testing.T) {
	metadata, err := ParseMetadata([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata>
  <upstream>
    <doc lang="de">https://example.com/de</doc>
    <doc lang="fr">https://example.com/fr</doc>
  </upstream>
</pkgmetadata>`))
	require.NoError(t, err)
	require.NoError(t, metadata.SetUpstream("", "https://example.com/generic", nil))
	content, err := metadata.Render()
	require.NoError(t, err)
	text := string(content)
	require.Contains(t, text, `<doc lang="de">https://example.com/de</doc>`)
	require.Contains(t, text, `<doc lang="fr">https://example.com/fr</doc>`)
	require.Contains(t, text, `<doc>https://example.com/generic</doc>`)

	require.NoError(t, metadata.SetUpstream("", "https://example.com/new", nil))
	content, err = metadata.Render()
	require.NoError(t, err)
	text = string(content)
	require.Contains(t, text, `<doc lang="de">https://example.com/de</doc>`)
	require.Contains(t, text, `<doc lang="fr">https://example.com/fr</doc>`)
	require.Contains(t, text, `<doc>https://example.com/new</doc>`)
	require.NotContains(t, text, `<doc>https://example.com/generic</doc>`)
}

func TestMetadataSetUpstreamAtomicity(t *testing.T) {
	original := `<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata>
  <upstream custom="keep">
    <bugs-to>old-bugs</bugs-to>
    <doc>old-doc</doc>
    <doc lang="de">old-localized-doc</doc>
    <remote-id type="github">existing/repo</remote-id>
    <unknown>keep-me</unknown>
  </upstream>
</pkgmetadata>`
	metadata, err := ParseMetadata([]byte(original))
	require.NoError(t, err)
	renderedOriginal, _ := metadata.Render()

	err = metadata.SetUpstream("new-bugs", "new-doc", []config.RemoteID{{Type: "github", ID: "valid/repo"}, {Type: "   ", ID: "invalid"}})
	require.ErrorContains(t, err, "remote_ids[1] is invalid: type is required for id \"invalid\"")
	content, _ := metadata.Render()
	require.Equal(t, string(renderedOriginal), string(content))
}

func TestMetadataLongDescription(t *testing.T) {
	metadata, err := ParseMetadata([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata>
  <longdescription>old</longdescription>
  <longdescription lang="de">localized</longdescription>
</pkgmetadata>`))
	require.NoError(t, err)
	metadata.SetLongDescription("new")
	content, err := metadata.Render()
	require.NoError(t, err)
	text := string(content)
	require.Contains(t, text, `<longdescription lang="de">localized</longdescription>`)
	require.Contains(t, text, `<longdescription>new</longdescription>`)
	require.NotContains(t, text, `<longdescription>old</longdescription>`)

	// Ensure no duplicate unqualified nodes are added
	require.Equal(t, 1, strings.Count(text, `<longdescription>`))
	// 1 open tag without attributes + 2 close tags (one for localized, one for unqualified)
	require.Equal(t, 2, strings.Count(text, `</longdescription>`))
}

func TestMetadataIdempotency(t *testing.T) {
	metadata, err := ParseMetadata([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<pkgmetadata>
  <!-- existing comment -->
  <longdescription lang="de">localized</longdescription>
  <unknown-element />
  <upstream>
    <doc lang="de">docs-de</doc>
    <remote-id type="github">existing/repo</remote-id>
  </upstream>
</pkgmetadata>`))
	require.NoError(t, err)
	metadata.SetLongDescription("long")
	require.NoError(t, metadata.AddMaintainers([]config.Maintainer{
		{Email: "a@example.com", Name: "A", Type: "person"},
	}))
	require.NoError(t, metadata.SetUpstream("bugs", "docs", []config.RemoteID{
		{Type: "github", ID: "owner/repo"},
	}))
	content, err := metadata.Render()
	require.NoError(t, err)

	parsed, err := ParseMetadata(content)
	require.NoError(t, err)
	parsed.SetLongDescription("long")
	require.NoError(t, parsed.AddMaintainers([]config.Maintainer{
		{Email: "a@example.com", Name: "A", Type: "person"},
	}))
	require.NoError(t, parsed.SetUpstream("bugs", "docs", []config.RemoteID{
		{Type: "github", ID: "owner/repo"},
	}))
	content2, err := parsed.Render()
	require.NoError(t, err)
	require.Equal(t, string(content), string(content2))
}

func TestParseMetadataRejectsMalformedXML(t *testing.T) {
	for _, input := range []string{
		`<pkgmetadata>`,
		`<pkgmetadata><use></upstream></pkgmetadata>`,
		`<pkgmetadata/></pkgmetadata>`,
	} {
		_, err := ParseMetadata([]byte(input))
		require.Error(t, err, input)
	}
}
