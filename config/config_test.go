package config_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"gopkg.in/yaml.v3"
)

func layer(t *testing.T, label, body string) config.Layer {
	t.Helper()
	out, err := config.Parse(label, []byte("version: 1\n"+body))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestForkStanzaRoundTrip(t *testing.T) {
	fork, err := os.ReadFile("testdata/fork-example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	producer, err := config.ParseGoReleaserStanza(".goreleaser.yaml", fork)
	if err != nil {
		t.Fatal(err)
	}
	portable := layer(t, "publisher", string(fork))
	if !reflect.DeepEqual(producer.Document(), portable.Document()) {
		t.Fatal("copying the fork stanza changed the config")
	}
	entry := portable.Document().Overlays[0]
	if got := []int{len(entry.Dobin), len(entry.Doconfd), len(entry.Dodir), len(entry.Dodoc),
		len(entry.Doenvd), len(entry.Doexe), len(entry.Doheader), len(entry.Doinitd), len(entry.Doins),
		len(entry.Doman), len(entry.Dosbin), len(entry.Dosym), len(entry.Systemd)}; !reflect.DeepEqual(got, []int{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}) {
		t.Fatalf("fork example lost an install family: %v", got)
	}
	if entry.Bin == nil || !*entry.Bin || entry.Bindir != "/usr/bin" ||
		entry.VersionRetentionStrategy != config.VersionRetentionStrategyKeepLatest ||
		entry.Files[0].NameTemplate != "myproject.init" || entry.UseFlags[0].Flag != "systemd" {
		t.Fatalf("fork example decoded incorrectly: %+v", entry)
	}
	encoded, err := yaml.Marshal(portable.Document())
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := config.Parse("roundtrip", encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roundtrip.Document(), portable.Document()) {
		t.Fatalf("unexpected change in YAML round trip:\n%s", encoded)
	}
}

func TestResolutionPrecedence(t *testing.T) {
	producer, err := config.ParseGoReleaserStanza("producer", []byte(`
builds:
  - hooks:
      post: ['{{ arbitrary_release_hook }}']
gentoo_overlays:
  - id: cli
    name: demo
    category: app-text
    license: MIT
    bindir: /opt/bin
    keywords: "~amd64"
    doexe:
      - src_id: cli
        src: demo
        dst: /usr/bin/demo
        use: [feature, "!other"]
        archs: [amd64]
    dodoc: [README]
    doman: [demo.1]
    upstream:
      doc: https://example.org/docs
      remote_ids: [{type: github, id: demo/project}]
    manifest_hashes: [SHA512]
    thin_manifests: true
    eclasses: [systemd, desktop]
    keep_versions: 3
    version_retention_strategy: keep_latest
    repository:
      owner: example
      name: overlay
      branch: legacy
      pull_request:
        draft: false
        base: {branch: main}
    commit_author: {name: "Overlay BOT", email: bot@example.org}
    skip_upload: auto
`))
	if err != nil {
		t.Fatal(err)
	}
	publisher := layer(t, "publisher", `gentoo_overlays:
  - id: cli
    repository: {branch: updates}
    dodoc: []
    doman: null
    thin_manifests: false
`)
	override, err := config.FromTyped("explicit", config.GentooOverlay{
		ID: "cli", MetadataPolicy: config.MetadataPolicy{Description: "Explicit description"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.Resolve(config.Context{}, producer, publisher, override)
	if err != nil {
		t.Fatal(err)
	}
	got := resolved[0]
	if got.PackageDir() != "app-text/demo-bin" || got.Bindir != "/opt/bin" || got.Description != "Explicit description" {
		t.Fatalf("unexpected resolution: %+v", got)
	}
	if got.Dodoc == nil || len(got.Dodoc) != 0 || got.Doman != nil {
		t.Fatalf("omitted, empty and null lists must be distinct: %#v, %#v", got.Dodoc, got.Doman)
	}
	if got.ThinManifests == nil || *got.ThinManifests || got.Repository.PullRequest.Draft == nil || *got.Repository.PullRequest.Draft {
		t.Fatal("explicit false was lost")
	}
	if got.Repository.Owner != "example" || got.Repository.Branch != "updates" || got.Repository.PullRequest.Base.Branch != "main" ||
		!got.SkipUpload.NonPublishing(true) || got.SkipUpload.NonPublishing(false) {
		t.Fatal("legacy publication preferences were lost")
	}
	if !reflect.DeepEqual(got.Doexe, []config.InstallItem{{
		SrcID: "cli", Src: "demo", Dst: "/usr/bin/demo", Use: []string{"feature", "!other"}, Archs: []string{"amd64"},
	}}) {
		t.Fatalf("unexpected install item: %+v", got.Doexe)
	}
	for key, source := range map[string]string{
		"repository.owner": "producer", "repository.branch": "publisher",
		"description": "explicit", "type": "default", "thin_manifests": "publisher",
		"doman": "publisher", "dobin": "",
	} {
		if got.Provenance[key] != source {
			t.Errorf("provenance %s = %q, expected %q", key, got.Provenance[key], source)
		}
	}
}

func TestResolveTypedOnly(t *testing.T) {
	falseValue := false
	explicit, err := config.FromTyped("typed", config.GentooOverlay{
		License: "MIT", InstallPolicy: config.InstallPolicy{Dodoc: []config.InstallItem{}},
		PublishPolicy: config.PublishPolicy{Repository: config.Repository{
			Owner: "example", Name: "overlay", PullRequest: config.PullRequest{Draft: &falseValue},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	one, err := config.Resolve(config.Context{ProjectName: "example"}, explicit)
	if err != nil {
		t.Fatal(err)
	}
	if one[0].PackageDir() != "app-misc/example-bin" || one[0].Bindir != "/usr/bin" ||
		!*one[0].Repository.PullRequest.Enabled || *one[0].Repository.PullRequest.Draft || one[0].Dodoc == nil {
		t.Fatalf("unexpected defaults: %+v", one[0])
	}
}

func TestResolveInvalidPolicy(t *testing.T) {
	for _, tt := range []struct{ name, input, want string }{
		{"duplicate ID", "- {id: same, name: foo, license: MIT}\n- {id: same, name: bar, license: MIT}", "duplicate gentoo_overlays id"},
		{"duplicate destination", "- {id: one, name: foo, license: MIT}\n- {id: two, name: foo-bin, license: MIT}", "duplicate package destination"},
		{"name traversal", "- {name: ../foo, license: MIT}", "package name"},
		{"category traversal", "- {name: foo, category: ../app-misc, license: MIT}", "Gentoo category"},
		{"overlay traversal", "- {name: foo, overlay_path: x/../outside, license: MIT}", "within the overlay"},
		{"unsupported type", "- {name: foo, type: source, license: MIT}", "only binary"},
		{"unsupported bin", "- {name: foo, bin: false, license: MIT}", "only binary"},
		{"missing license", "- {name: foo}", "license is required"},
		{"unsupported retention", "- {name: foo, license: MIT, keep_versions: 2}", "version_retention_strategy is required"},
		{"arbitrary template", "- {name: '{{ env \"TOKEN\" }}', license: MIT}", "unsupported template"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed := layer(t, "input", "gentoo_overlays:\n"+tt.input+"\n")
			_, err := config.Resolve(config.Context{}, parsed)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %s", err, tt.want)
			}
		})
	}
}

func TestSecretHandling(t *testing.T) {
	const secret = "test-private-value"
	for _, body := range []string{
		"repository: {token: " + secret + "}",
		"repository: {git: {private_key: " + secret + "}}",
		"repository: {pull_request: {token: " + secret + "}}",
		"repository: {git: {url: 'https://git:" + secret + "@example.org/repo'}}",
		"repository: {git: {url: 'git@example.org:repo?" + secret + "'}}",
		"repository: {pull_request: {enabled: " + secret + "}}",
	} {
		_, err := config.Parse("release YAML", []byte("version: 1\ngentoo_overlays:\n- {"+body+"}\n"))
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("invalid error handling for secret-bearing config: %v", err)
		}
	}
	producer, err := config.ParseGoReleaserStanza("producer", []byte("env: ["+secret+"]\ngentoo_overlays:\n- name: demo\n  license: MIT\n  repository: {token: null}\n"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := config.Resolve(config.Context{}, producer)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(entries)
	if err != nil || strings.Contains(string(data), secret) || strings.Contains(string(data), `"token"`) {
		t.Fatalf("secret appeared in resolved data: %v %s", err, data)
	}
}

func TestResolveExplicitDefaultTargetOverridesUnnamedID(t *testing.T) {
	producer := layer(t, "producer", `gentoo_overlays:
  - name: header
    category: app-text
    bindir: /opt/bin
    skip_upload: true
`)
	override := layer(t, "explicit inputs", `gentoo_overlays:
  - id: default
    name: header-bin
    category: app-text
    license: MIT
    repository: {owner: example, name: overlay}
`)
	resolved, err := config.Resolve(config.Context{ProjectName: "header"}, producer, override)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 {
		t.Fatalf("expected one merged entry, got %d", len(resolved))
	}
	got := resolved[0]
	if got.ID != "default" || got.PackageDir() != "app-text/header-bin" || got.License != "MIT" ||
		got.Repository.Owner != "example" || got.Repository.Name != "overlay" ||
		got.Bindir != "/opt/bin" || !got.SkipUpload.NonPublishing(false) {
		t.Fatalf("unexpected merged entry: %+v", got)
	}
	if got.Provenance["repository.owner"] != "explicit inputs" || got.Provenance["bindir"] != "producer" {
		t.Fatalf("unexpected provenance: %#v", got.Provenance)
	}
}

func TestResolveExplicitDefaultRefusesAmbiguousImplicitIDs(t *testing.T) {
	producer := layer(t, "producer", `gentoo_overlays:
  - {name: header, license: MIT}
  - {name: helper, license: MIT}
`)
	override := layer(t, "explicit inputs", `gentoo_overlays:
  - {id: default, name: header, repository: {owner: example, name: overlay}}
`)
	_, err := config.Resolve(config.Context{}, producer, override)
	if err == nil || !strings.Contains(err.Error(), "ambiguous match") {
		t.Fatalf("expected an ambiguous implicit-ID match, got %v", err)
	}
}

func TestTypedEntriesPresence(t *testing.T) {
	no := false
	base := layer(t, "base", `gentoo_overlays:
  - name: demo
    license: MIT
    homepage: https://example.org
    meta_cache: true
    skip_files_validation: true
    keep_versions: 2
    version_retention_strategy: keep_latest
    dodoc: [README]
    doman: [demo.1]
    thin_manifests: true
    repository: {pull_request: {draft: true}}
`)
	typed, err := config.FromTypedEntries("typed", config.TypedEntry{
		Overlay: config.GentooOverlay{
			Name: "demo",
			ReconcilePolicy: config.ReconcilePolicy{
				ThinManifests: &no,
			},
			InstallPolicy: config.InstallPolicy{Dodoc: []config.InstallItem{}, Eclasses: []string{}},
		},
		Set:   []string{"meta_cache", "skip_files_validation", "keep_versions", "dodoc", "eclasses", "repository.pull_request.base.branch"},
		Clear: []string{"homepage", "doman", "version_retention_strategy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.Resolve(config.Context{}, base, typed)
	if err != nil {
		t.Fatal(err)
	}
	got := resolved[0]
	if got.MetaCache || got.SkipFilesValidation || got.KeepVersions != 0 || got.Homepage != "" || got.Doman != nil ||
		got.Dodoc == nil || len(got.Dodoc) != 0 || got.VersionRetentionStrategy != "" || *got.ThinManifests ||
		!*got.Repository.PullRequest.Draft || got.Repository.PullRequest.Base.Branch != "" {
		t.Fatalf("typed overrides were not applied: %+v", got)
	}
	for _, key := range []string{"meta_cache", "keep_versions", "homepage", "doman", "dodoc"} {
		if got.Provenance[key] != "typed" {
			t.Errorf("provenance %s = %q", key, got.Provenance[key])
		}
	}
	// Without Set or Clear, existing FromTyped semantics are unchanged.
	plain, err := config.FromTyped("plain", config.GentooOverlay{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err = config.Resolve(config.Context{}, base, plain)
	if err != nil || !resolved[0].MetaCache || resolved[0].KeepVersions != 2 {
		t.Fatalf("omitted typed zero values must inherit: %v %+v", err, resolved)
	}
}

func TestTypedEntriesRejectBadPaths(t *testing.T) {
	for _, entry := range []config.TypedEntry{
		{Set: []string{"no_such_field"}},
		{Clear: []string{"repository.nope"}},
		{Set: []string{"meta_cache"}, Clear: []string{"meta_cache"}},
		{Set: []string{"repository.token"}},
	} {
		entry.Overlay.Name = "demo"
		if _, err := config.FromTypedEntries("typed", entry); err == nil {
			t.Errorf("expected an error for %+v", entry)
		}
	}
}

func TestDocumentationItemLayers(t *testing.T) {
	producer := layer(t, "producer", `gentoo_overlays:
  - id: docs
    name: example
    license: MIT
    dodoc:
      - README.md
      - src_id: default
        src: examples/gocdmrc
        dst: examples/gocdmrc.example
`)
	expected := []config.InstallItem{{Src: "README.md"}, {SrcID: "default", Src: "examples/gocdmrc", Dst: "examples/gocdmrc.example"}}
	got, err := config.Resolve(config.Context{}, producer)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got[0].Dodoc, expected) {
		t.Fatalf("documentation entries: %+v", got[0].Dodoc)
	}
	var decoded config.InstallPolicy
	if err := json.Unmarshal([]byte(`{"dodoc":["README.md",{"src_id":"default","src":"examples/gocdmrc","dst":"examples/gocdmrc.example"}]}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Dodoc, expected) {
		t.Fatalf("JSON documentation entries: %+v", decoded.Dodoc)
	}
	typed, err := config.FromTyped("clear docs", config.GentooOverlay{ID: "docs", InstallPolicy: config.InstallPolicy{Dodoc: []config.InstallItem{}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = config.Resolve(config.Context{}, producer, typed)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Dodoc == nil || len(got[0].Dodoc) != 0 {
		t.Fatalf("empty documentation list: %+v", got[0].Dodoc)
	}
	for _, invalid := range []string{"{src: README.md, typo: bad}", "123", "[README.md]"} {
		_, err := config.ParseGoReleaserStanza("invalid", []byte("gentoo_overlays:\n  - name: example\n    dodoc: ["+invalid+"]\n"))
		if err == nil {
			t.Fatalf("invalid documentation item: %s", invalid)
		}
	}
}

func TestManpageItemsRoundTrip(t *testing.T) {
	l := layer(t, "publisher", `gentoo_overlays:
- name: demo
  license: MIT
  doman:
    - demo.1
    - {src_id: cli, src: manuals/guide.txt, dst: demo-guide.5, use: [man], archs: [amd64]}
`)
	expected := []config.InstallItem{
		{Src: "demo.1"},
		{SrcID: "cli", Src: "manuals/guide.txt", Dst: "demo-guide.5", Use: []string{"man"}, Archs: []string{"amd64"}},
	}
	if got := l.Document().Overlays[0].Doman; !reflect.DeepEqual(got, expected) {
		t.Fatalf("unexpected manpage rules: %+v", got)
	}
	data, err := yaml.Marshal(l.Document())
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := config.Parse("roundtrip", data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roundtrip.Document().Overlays[0].Doman, expected) {
		t.Fatal("manpage rules changed")
	}
}

func TestGeneratedNoticePreference(t *testing.T) {
	custom, omitted := "Generated by a library consumer.", ""
	for _, tc := range []struct {
		name, field string
		want        *string
	}{
		{"default", "", nil},
		{"custom", "    generated_notice: Generated by a library consumer.\n", &custom},
		{"omitted", "    generated_notice: \"\"\n", &omitted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := layer(t, "publisher", "gentoo_overlays:\n  - name: demo\n    license: MIT\n"+tc.field)
			got, err := config.Resolve(config.Context{ProjectName: "demo", Version: "1.0.0", GentooVersion: "1.0.0"}, l)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got[0].GeneratedNotice, tc.want) {
				t.Fatalf("unexpected notice: %#v", got[0].GeneratedNotice)
			}
		})
	}
}

func TestProducerDisplayNamePreference(t *testing.T) {
	for _, tc := range []struct {
		name, field, want string
		invalid           bool
	}{
		{"default", "", config.DefaultProducerName, false},
		{"caller", "    producer_name: My packaging program\n", "My packaging program", false},
		{"blank", "    producer_name: \" \"\n", "", true},
		{"control", "    producer_name: \"bad\\nname\"\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := layer(t, "publisher", "gentoo_overlays:\n  - name: demo\n    license: MIT\n"+tc.field)
			got, err := config.Resolve(config.Context{ProjectName: "demo", Version: "1.0.0", GentooVersion: "1.0.0"}, l)
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid producer name accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if actual := got[0].EffectiveProducerName(); actual != tc.want {
				t.Fatalf("unexpected display name %q", actual)
			}
		})
	}
}
