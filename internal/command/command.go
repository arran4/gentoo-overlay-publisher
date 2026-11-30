package command

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/auxiliary"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/render"
	"github.com/arran4/gentoo-overlay-publisher/internal/adapters/goreleaser"
	"github.com/arran4/gentoo-overlay-publisher/internal/gitpublish"
	"github.com/arran4/gentoo-overlay-publisher/internal/localoverlay"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/release"
	"github.com/arran4/gentoo-overlay-publisher/version"
)

type options struct {
	draft                                                                        *bool
	mode, tag, releaseRepo, repository, overlayDir, pkg, id, license, configFile string
	goreleaserConfig, dist, source, format, output, savedPlan, base, branch      string
	allowLatest, allowPrerelease, explain                                        bool
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	o, err := parse(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	result, err := execute(ctx, o)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := writeReport(o, result, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func parse(args []string, stderr io.Writer) (options, error) {
	o := options{mode: "publish"}
	if len(args) > 0 {
		switch args[0] {
		case "publish", "plan", "apply":
			o.mode, args = args[0], args[1:]
		}
	}
	f := flag.NewFlagSet("gentoo-overlay-publisher", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {
		fmt.Fprintln(stderr, "Usage: gentoo-overlay-publisher [publish|plan|apply] [flags]")
		f.PrintDefaults()
	}
	f.StringVar(&o.tag, "tag", "", "published release tag, or latest to opt in")
	f.StringVar(&o.releaseRepo, "release-repository", "", "GitHub producer repository as owner/name")
	f.StringVar(&o.repository, "repository", "", "GitHub overlay repository as owner/name")
	f.StringVar(&o.overlayDir, "overlay-dir", "", "local overlay directory for plan or apply")
	f.StringVar(&o.pkg, "package", "", "Gentoo package as category/name")
	f.StringVar(&o.id, "id", "", "Gentoo config entry ID")
	f.StringVar(&o.license, "license", "", "Gentoo license expression")
	f.StringVar(&o.base, "base", "", "overlay PR base branch")
	f.StringVar(&o.branch, "branch", "", "separate overlay publication branch")
	draft := f.Bool("draft", true, "publish a draft overlay pull request")
	f.StringVar(&o.configFile, "config", "", "publisher YAML file (optional by default)")
	f.StringVar(&o.goreleaserConfig, "goreleaser-config", "auto", "source configuration selection: auto, none or a release-relative path")
	f.StringVar(&o.dist, "dist", "", "GoReleaser artifact directory")
	f.StringVar(&o.source, "source", "auto", "asset discovery: auto, github-release or goreleaser-artifacts")
	f.BoolVar(&o.allowLatest, "allow-latest", false, "allow latest stable release when other tag evidence is missing")
	f.BoolVar(&o.allowPrerelease, "allow-latest-prerelease", false, "include prereleases in an opt-in latest lookup")
	f.BoolVar(&o.explain, "explain-config", false, "show configuration and release provenance")
	f.StringVar(&o.format, "format", "text", "output format: text or json")
	f.StringVar(&o.output, "output", "", "write plan JSON to a new file")
	f.StringVar(&o.savedPlan, "plan", "", "require an existing saved plan fingerprint to match the fresh plan")
	if err := f.Parse(args); err != nil {
		return options{}, err
	}
	f.Visit(func(field *flag.Flag) {
		if field.Name == "draft" {
			o.draft = draft
		}
	})
	if f.NArg() != 0 || o.format != "text" && o.format != "json" ||
		o.mode == "publish" && o.overlayDir != "" || o.mode == "apply" && o.overlayDir == "" ||
		o.output != "" && o.mode != "plan" {
		f.Usage()
		return options{}, errors.New("invalid arguments or incompatible mode flags")
	}
	if o.repository == "" && o.overlayDir == "" && o.configFile == "" && o.pkg == "" && o.id == "" {
		if _, err := os.Stat(".gentoo-overlay-publisher.yaml"); errors.Is(err, fs.ErrNotExist) && o.releaseRepo == "" && o.tag == "" && os.Getenv("GITHUB_REPOSITORY") == "" {
			f.Usage()
			return options{}, errors.New("provide a release and overlay destination or their configuration")
		}
	}
	return o, nil
}

type report struct {
	Branch      string            `json:"branch,omitempty"`
	Status      string            `json:"status"`
	Identity    release.Identity  `json:"release"`
	Version     string            `json:"gentoo_version"`
	Package     string            `json:"package"`
	Target      string            `json:"repository,omitempty"`
	Snapshot    string            `json:"snapshot"`
	Fingerprint string            `json:"fingerprint"`
	Edits       []overlay.Edit    `json:"edits"`
	Provenance  map[string]string `json:"provenance"`
	Warnings    []string          `json:"warnings,omitempty"`
	Notes       []string          `json:"notes,omitempty"`
	PullRequest string            `json:"pull_request,omitempty"`
}

func execute(ctx context.Context, o options) (report, error) {
	hints, dist, err := runtimeHints(ctx, o)
	if err != nil {
		return report{}, err
	}
	source := goreleaser.GitHub{Repository: hints.Repository, Token: os.Getenv("GENTOO_SOURCE_TOKEN")}
	selected, err := goreleaser.ResolveIdentity(ctx, source, hints)
	if err != nil {
		return report{}, err
	}
	upstream, err := goreleaser.ReadConfig(ctx, source, selected.Identity.Commit, o.goreleaserConfig)
	if err != nil {
		return report{}, err
	}
	pv, err := version.FromRelease(selected.Identity.Version, "gentoo-version")
	if err != nil {
		return report{}, err
	}
	policy, err := resolvePolicy(o, upstream, selected.Identity, pv.String())
	if err != nil {
		return report{}, err
	}
	artifactOptions := goreleaser.ArchiveOptions{Config: upstream.Hints, IDs: policy.IDs, DistDirectory: dist}
	if selected.UseDist {
		artifactOptions.WorkingDirectory, err = os.Getwd()
		if err != nil {
			return report{}, errors.New("could not identify the GoReleaser working directory")
		}
		root, err := os.OpenRoot(dist)
		if err != nil {
			return report{}, errors.New("could not open the matching GoReleaser artifact directory")
		}
		defer root.Close()
		artifactOptions.Dist = root.FS()
		artifactOptions.ArtifactIndex, err = fs.ReadFile(root.FS(), "artifacts.json")
		if err != nil {
			return report{}, errors.New("could not read artifacts.json at the matching GoReleaser dist directory")
		}
	}
	archives, err := goreleaser.ResolveArchives(ctx, source, selected, artifactOptions)
	if err != nil {
		return report{}, err
	}
	var files map[string][]byte
	if len(policy.Files) > 0 {
		tree, cleanup, err := gitpublish.SourceTree(ctx, selected.Identity)
		if err != nil {
			return report{}, err
		}
		defer cleanup()
		files, err = auxiliary.Read(tree, policy.Files, auxiliary.Variables{
			ProjectName: upstream.Hints.ProjectName, Name: policy.Name, Category: policy.Category,
			Tag: selected.Identity.Tag, Version: pv.String(),
		})
		if err != nil {
			return report{}, err
		}
	}
	generated, err := render.Generate(policy, archives, pv.String(), files)
	if err != nil {
		return report{}, err
	}

	var checkout localoverlay.Checkout
	var publication *gitpublish.Target
	if o.overlayDir != "" {
		checkout = localoverlay.Checkout{Directory: o.overlayDir}
	} else {
		publication, err = gitpublish.Open(ctx, policy, o.base, os.Getenv("GENTOO_OVERLAY_TOKEN"))
		if err != nil {
			return report{}, err
		}
		defer publication.Close()
		checkout = publication.Checkout
	}
	snapshot, err := checkout.Read(policy)
	if err != nil {
		return report{}, err
	}
	candidate := overlay.Candidate{Version: pv.String(), Ebuild: []byte(generated.Ebuild), MetaCache: []byte(generated.MetaCache), Auxiliary: generated.Auxiliary}
	for name, archive := range generated.Distfiles {
		candidate.Distfiles = append(candidate.Distfiles, manifest.ManifestRecord{
			Type: "DIST", Name: name, Size: archive.Size, Hashes: archive.Hashes,
		})
	}
	plan, err := overlay.Plan(policy, snapshot, candidate)
	if err != nil {
		return report{}, err
	}
	result := report{
		Status: "planned", Identity: selected.Identity, Version: plan.Version, Package: policy.Category + "/" + policy.PackageName(),
		Target:   strings.Trim(policy.Repository.Owner+"/"+policy.Repository.Name, "/"),
		Snapshot: plan.BaseRevision, Edits: plan.Edits, Provenance: policy.Provenance,
		Warnings: append(selected.Warnings, generated.Warnings...), Notes: selected.Notes,
	}
	result.Fingerprint = fingerprint(result, plan)
	if o.savedPlan != "" {
		if err := checkSaved(o.savedPlan, result); err != nil {
			return report{}, err
		}
	}
	if len(plan.Edits) == 0 {
		result.Status = "noop"
		return result, nil
	}
	switch o.mode {
	case "apply":
		if err := checkout.Apply(ctx, policy, plan); err != nil {
			return report{}, err
		}
		result.Status = "applied"
	case "publish":
		if policy.SkipUpload.NonPublishing(selected.Identity.Prerelease) {
			result.Status = "skipped"
			result.Warnings = append(result.Warnings, "skip_upload policy permits planning without publication")
			return result, nil
		}
		result.Branch = gitpublish.ReviewBranch(policy, plan.Version)
		result.PullRequest, result.Status, err = publication.Publish(ctx, policy, plan, result.Identity)
		if err != nil {
			return report{}, err
		}
		if result.Status == "skipped" {
			result.Warnings = append(result.Warnings, "the existing overlay pull request is closed; choose a new review branch to propose another update")
		}
	}
	return result, nil
}

func resolvePolicy(o options, upstream goreleaser.Config, identity release.Identity, pv string) (config.Resolved, error) {
	label := o.configFile
	if label == "" {
		label = ".gentoo-overlay-publisher.yaml"
	}
	publisher := config.Layer{}
	if data, err := os.ReadFile(label); err == nil {
		publisher, err = config.Parse("publisher YAML", data)
		if err != nil {
			return config.Resolved{}, err
		}
	} else if o.configFile != "" || !errors.Is(err, fs.ErrNotExist) {
		return config.Resolved{}, errors.New("could not read the publisher YAML")
	}
	project := upstream.Hints.ProjectName
	if project == "" {
		project = filepath.Base(identity.Repository)
	}
	resolution := config.Context{ProjectName: project, Tag: identity.Tag, Version: identity.Version, GentooVersion: pv}

	var category, name string
	var ok bool
	if o.pkg != "" {
		category, name, ok = strings.Cut(o.pkg, "/")
		if !ok || category == "" || name == "" || strings.Contains(name, "/") {
			return config.Resolved{}, errors.New("--package requires a Gentoo category/name")
		}
	}
	entryID := o.id
	for _, layer := range []config.Layer{publisher, upstream.Overlay} {
		for _, entry := range layer.Document().Overlays {
			if entryID == "" && name != "" && entry.PackageName() == name && (entry.Category == category || entry.Category == "") {
				entryID = entry.ID
				if entryID == "" {
					entryID = "default"
				}
			}
		}
	}
	if entryID == "" && len(upstream.Overlay.Document().Overlays) <= 1 && len(publisher.Document().Overlays) <= 1 {
		entryID = "default"
		if entries := upstream.Overlay.Document().Overlays; len(entries) == 1 && entries[0].ID != "" {
			entryID = entries[0].ID
		}
		if entries := publisher.Document().Overlays; len(entries) == 1 && entries[0].ID != "" {
			entryID = entries[0].ID
		}
	}
	if entryID == "" && (o.pkg != "" || o.repository != "" || o.license != "") {
		return config.Resolved{}, errors.New("multiple Gentoo entries are configured; select a package configuration with --id")
	}
	explicit := config.GentooOverlay{ID: entryID, Name: name, Category: category, License: o.license}
	if o.repository != "" {
		owner, repository, ok := strings.Cut(o.repository, "/")
		if !ok || owner == "" || repository == "" || strings.Contains(repository, "/") {
			return config.Resolved{}, errors.New("--repository requires GitHub owner/name")
		}
		explicit.Repository = config.Repository{Owner: owner, Name: repository}
	}
	var layers []config.Layer
	layers = append(layers, upstream.Overlay, publisher)
	explicit.Repository.Branch = o.branch
	explicit.Repository.PullRequest.Draft = o.draft
	if entryID != "" || name != "" || category != "" || o.license != "" || o.repository != "" || o.branch != "" || o.draft != nil {
		top, err := config.FromTyped("explicit flags", explicit)
		if err != nil {
			return config.Resolved{}, err
		}
		layers = append(layers, top)
	}
	entries, err := config.Resolve(resolution, layers...)
	if err != nil {
		return config.Resolved{}, err
	}
	for _, entry := range entries {
		if entry.ID == entryID || entryID == "" && len(entries) == 1 {
			return entry, nil
		}
	}
	return config.Resolved{}, errors.New("select a unique Gentoo configuration using --id")
}

func fingerprint(result report, plan overlay.ChangeSet) string {
	hash := sha256.New()
	for _, part := range []string{result.Identity.Repository, result.Identity.Tag, result.Identity.Commit,
		result.Version, result.Package, result.Target, plan.BaseRevision} {
		fmt.Fprintf(hash, "%d:%s", len(part), part)
	}
	for _, edit := range plan.Edits {
		fmt.Fprintf(hash, "%d:%s:%t:%x", len(edit.Path), edit.Path, edit.Delete, sha256.Sum256(edit.Data))
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func checkSaved(filename string, actual report) error {
	data, err := os.ReadFile(filename)
	if err != nil {
		return errors.New("could not read saved plan")
	}
	var expected report
	if json.Unmarshal(data, &expected) != nil || expected.Fingerprint == "" ||
		expected.Fingerprint != actual.Fingerprint || !reflect.DeepEqual(expected.Edits, withoutData(actual.Edits)) {
		return errors.New("saved plan differs from the fresh plan; discard it and replan")
	}
	return nil
}

func withoutData(edits []overlay.Edit) []overlay.Edit {
	var output []overlay.Edit
	for _, edit := range edits {
		edit.Data = nil
		output = append(output, edit)
	}
	return output
}

func writeReport(o options, result report, out io.Writer) error {
	if o.output != "" {
		file, err := os.OpenFile(o.output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = json.NewEncoder(file).Encode(result)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if o.format == "json" {
		return json.NewEncoder(out).Encode(result)
	}
	fmt.Fprintf(out, "%s %s %s (%s, %s)\n", result.Status, result.Package, result.Version, result.Identity.Tag, result.Identity.Source)
	for _, edit := range result.Edits {
		word := "write"
		if edit.Delete {
			word = "delete"
		}
		fmt.Fprintf(out, "  %s %s\n", word, edit.Path)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
	if o.explain {
		explain := json.NewEncoder(out)
		explain.SetIndent("", "  ")
		if err := explain.Encode(result); err != nil {
			return err
		}
	}
	if result.PullRequest != "" {
		fmt.Fprintln(out, result.PullRequest)
	}
	return nil
}
