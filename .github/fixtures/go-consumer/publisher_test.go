package consumer_test

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/render"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/release"
)

func TestPlanPublishedReleaseFromExternalModule(t *testing.T) {
	const version = "1.2.3"
	const archiveName = "sample_1.2.3_linux_amd64.tar.gz"
	const downloadURL = "https://releases.example.invalid/sample/" + archiveName
	const packageDir = "app-misc/sample-bin/"

	// Simulate the release information a caller provides after verifying the download.
	distfile, err := manifest.NewManifestHasher([]string{"SHA256"}).
		HashBytes("DIST", archiveName, []byte("fixture download bytes"))
	if err != nil {
		t.Fatal(err)
	}
	published := release.Release{
		Identity: release.Identity{Repository: "example/sample", Tag: "v" + version, Version: version},
		Archives: []release.Archive{{
			ID: "default", Name: archiveName, URL: downloadURL, GOOS: "linux", GOARCH: "amd64",
			Members: []string{"sample"}, Binaries: []string{"sample"}, Size: distfile.Size, Hashes: distfile.Hashes,
		}},
	}

	typed, err := config.FromTyped("typed preferences", config.GentooOverlay{
		Name: "sample", Category: "app-misc", License: "MIT",
		MetadataPolicy: config.MetadataPolicy{LongDescription: "A binary package for the public API smoke test."},
		InstallPolicy: config.InstallPolicy{
			Doexe: []config.InstallItem{{SrcID: "default", Src: "sample", Dst: "/usr/bin/sample-tool"}},
			Doins: []config.InstallItem{{Src: "files/sample.conf", Dst: "/usr/share/sample/sample.conf"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	yaml, err := config.Parse("publisher YAML", []byte(`version: 1
gentoo_overlays:
  - name: sample
    category: app-misc
    license: MIT
    long_description: A binary package for the public API smoke test.
    doexe:
      - src_id: default
        src: sample
        dst: /usr/bin/sample-tool
    doins:
      - src: files/sample.conf
        dst: /usr/share/sample/sample.conf
`))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := overlay.Snapshot{Revision: "before", Complete: true, Files: map[string][]byte{
		"metadata/layout.conf": []byte("thin-manifests = false\nmanifest-hashes = SHA256\nmanifest-required-hashes = SHA256\n"),
	}}
	auxiliary := map[string][]byte{"sample.conf": []byte("enabled=true\n")}
	makePlan := func(layer config.Layer, snapshot overlay.Snapshot) overlay.ChangeSet {
		t.Helper()
		policies, err := config.Resolve(config.Context{ProjectName: "sample", Tag: "v" + version, Version: version}, layer)
		if err != nil {
			t.Fatal(err)
		}
		generated, err := render.Generate(policies[0], published, version, auxiliary)
		if err != nil {
			t.Fatal(err)
		}
		archive := generated.Distfiles[archiveName]
		if archive.URL != downloadURL || !reflect.DeepEqual(archive.Hashes, distfile.Hashes) {
			t.Fatalf("rendered distfile = %+v", archive)
		}
		plan, err := overlay.Plan(policies[0], snapshot, overlay.Candidate{
			Version: version, Ebuild: []byte(generated.Ebuild), Auxiliary: generated.Auxiliary,
			Distfiles: []manifest.ManifestRecord{distfile},
		})
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}

	plan := makePlan(typed, snapshot)
	if equivalent := makePlan(yaml, snapshot); !reflect.DeepEqual(plan, equivalent) {
		t.Fatal("typed preferences and equivalent YAML produced different plans")
	}
	if err := plan.Validate(snapshot); err != nil {
		t.Fatal(err)
	}
	next := snapshot
	next.Files = maps.Clone(snapshot.Files)
	wantedEdits := map[string]string{
		packageDir + "Manifest":                "DIST " + archiveName + " ",
		packageDir + "sample-bin-1.2.3.ebuild": `newexe "sample" "sample-tool"`,
		packageDir + "files/sample.conf":       "enabled=true\n",
		packageDir + "metadata.xml":            "A binary package for the public API smoke test.",
	}
	for _, edit := range plan.Edits {
		fragment, ok := wantedEdits[edit.Path]
		if !ok || edit.Delete || !strings.Contains(string(edit.Data), fragment) {
			t.Fatalf("unexpected edit %s: %s", edit.Path, edit.Data)
		}
		delete(wantedEdits, edit.Path)
		next.Files[edit.Path] = edit.Data
	}
	if len(wantedEdits) != 0 {
		t.Fatalf("missing edits: %v", wantedEdits)
	}
	parsed, err := manifest.ParseManifest(next.Files[packageDir+"Manifest"])
	if err != nil {
		t.Fatal(err)
	}
	records := make(map[string]string)
	for _, record := range parsed.Records() {
		if _, duplicate := records[record.Type]; duplicate {
			t.Fatalf("unexpected second %s record: %s", record.Type, record.Name)
		}
		if record.Type == "DIST" && (record.Size != distfile.Size || !maps.Equal(record.Hashes, distfile.Hashes)) {
			t.Fatalf("unexpected DIST record: %+v", record)
		}
		records[record.Type] = record.Name
	}
	if !maps.Equal(records, map[string]string{"AUX": "sample.conf", "DIST": archiveName, "EBUILD": "sample-bin-1.2.3.ebuild", "MISC": "metadata.xml"}) {
		t.Fatalf("unexpected thick Manifest records: %v", records)
	}
	if plan.Validate(next) == nil {
		t.Fatal("the original plan accepted a changed snapshot at the same revision")
	}
	next.Revision = "after"
	if rerun := makePlan(typed, next); rerun.Version != version || len(rerun.Edits) != 0 {
		t.Fatalf("expected a no-op for version %s, got version %s with %d edits", version, rerun.Version, len(rerun.Edits))
	}
}
