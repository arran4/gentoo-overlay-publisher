// Package overlay plans deterministic edits to a single Gentoo package.
package overlay

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
	"github.com/arran4/gentoo-overlay-publisher/metadata"
	"github.com/arran4/gentoo-overlay-publisher/version"
)

// Snapshot contains a complete view of the target package, layout.conf and
// relevant md5-cache entries at a single revision. Absent files are distinct
// from incomplete reads. DistfileOwners is optional verified reference
// evidence. Each supplied list must name all ebuilds referencing that distfile.
type Snapshot struct {
	Revision       string
	Complete       bool
	Files          map[string][]byte
	DistfileOwners map[string][]string
}

// Candidate is a rendered binary ebuild and associated package-owned data.
// Provide hashes of verified downloads. Archive bytes never enter the plan.
type Candidate struct {
	Version   string
	Ebuild    []byte
	Auxiliary map[string][]byte
	Distfiles []manifest.ManifestRecord
	MetaCache []byte
}

type Edit struct {
	Path   string `json:"path"`
	Data   []byte `json:"-"`
	Delete bool   `json:"delete,omitempty"`
}

// ChangeSet binds ordered package edits to the snapshot they were planned from.
type ChangeSet struct {
	BaseRevision string
	Version      string
	Edits        []Edit
	snapshotHash [32]byte
}

func (c ChangeSet) Validate(now Snapshot) error {
	if !now.Complete || now.Revision != c.BaseRevision || snapshotHash(now) != c.snapshotHash {
		return errors.New("overlay snapshot changed; read it again and replan")
	}
	return nil
}

func snapshotHash(snapshot Snapshot) [32]byte {
	hash := sha256.New()
	fmt.Fprintf(hash, "files:%d:", len(snapshot.Files))
	for _, name := range slices.Sorted(maps.Keys(snapshot.Files)) {
		fmt.Fprintf(hash, "%d:%s%d:", len(name), name, len(snapshot.Files[name]))
		hash.Write(snapshot.Files[name])
	}
	fmt.Fprintf(hash, "distfile-owners:%d:", len(snapshot.DistfileOwners))
	for _, name := range slices.Sorted(maps.Keys(snapshot.DistfileOwners)) {
		fmt.Fprintf(hash, "%d:%s%d:", len(name), name, len(snapshot.DistfileOwners[name]))
		owners := slices.Clone(snapshot.DistfileOwners[name])
		slices.Sort(owners)
		for _, owner := range owners {
			fmt.Fprintf(hash, "%d:%s", len(owner), owner)
		}
	}
	return [32]byte(hash.Sum(nil))
}

// Plan computes a package-scoped update from a fresh snapshot. Local writes,
// Git operations and remote publication belong to the caller.
func Plan(policy config.Resolved, snapshot Snapshot, candidate Candidate) (ChangeSet, error) {
	if !snapshot.Complete || snapshot.Revision == "" {
		return ChangeSet{}, errors.New("a complete overlay snapshot and its revision are required")
	}
	directory := policy.PackageDir()
	if !safePath(directory) || policy.OverlayPath != "" && !safePath(policy.OverlayPath) ||
		!component.MatchString(policy.Category) || !component.MatchString(policy.PackageName()) {
		return ChangeSet{}, errors.New("invalid overlay package destination")
	}
	pv, err := version.Parse(candidate.Version)
	if err != nil || strings.Contains(candidate.Version, "-r") {
		return ChangeSet{}, errors.New("candidate version must be a Gentoo PV without an overlay revision")
	}
	if len(candidate.Ebuild) == 0 {
		return ChangeSet{}, errors.New("candidate ebuild is empty")
	}
	for name := range candidate.Auxiliary {
		if !safePath(name) || strings.ContainsAny(name, " \t") {
			return ChangeSet{}, errors.New("invalid package auxiliary path")
		}
	}
	layoutPath := path.Join(policy.OverlayPath, "metadata/layout.conf")
	layout, err := parseLayout(snapshot.Files[layoutPath], policy.ReconcilePolicy)
	if err != nil {
		return ChangeSet{}, err
	}

	working := maps.Clone(snapshot.Files)
	if working == nil {
		working = make(map[string][]byte)
	}
	cacheDir := path.Join(policy.OverlayPath, "metadata/md5-cache", policy.Category)
	existing, err := packageVersions(directory, policy.PackageName(), snapshot.Files)
	if err != nil {
		return ChangeSet{}, err
	}
	selected, err := chooseVersion(policy, existing, snapshot.Files, candidate, pv)
	if err != nil {
		return ChangeSet{}, err
	}
	newName := policy.PackageName() + "-" + selected.String() + ".ebuild"
	var replacedName string
	if policy.ConflictResolution == config.ConflictResolutionOverwrite {
		// Gentoo allows only one spelling of each equivalent version on disk.
		for name, existingVersion := range existing {
			if name != newName && existingVersion.Compare(selected) == 0 {
				replacedName = name
				delete(existing, name)
				break
			}
		}
	}
	ebuildPath := path.Join(directory, newName)
	cachePath := path.Join(cacheDir, strings.TrimSuffix(newName, ".ebuild"))
	previousEbuild, previousExists := working[ebuildPath]
	if !bytes.Equal(previousEbuild, candidate.Ebuild) &&
		bytes.Equal(semanticEbuild(previousEbuild), semanticEbuild(candidate.Ebuild)) &&
		equalAux(directory, snapshot.Files, candidate.Auxiliary) {
		// Preserve original bytes and matching cache when the only change is the generator header.
		candidate.Ebuild = previousEbuild
		candidate.MetaCache = working[cachePath]
	}
	working[ebuildPath] = candidate.Ebuild
	for name, contents := range candidate.Auxiliary {
		working[path.Join(directory, "files", name)] = contents
	}
	if policy.MetaCache && layout.cache && len(candidate.MetaCache) > 0 {
		working[cachePath] = candidate.MetaCache
	} else if !bytes.Equal(previousEbuild, candidate.Ebuild) {
		delete(working, cachePath)
	}

	existing[newName] = selected
	deleted, err := retention(policy.ReconcilePolicy, existing, newName)
	if err != nil {
		return ChangeSet{}, err
	}
	if replacedName != "" {
		deleted = append(deleted, replacedName)
	}
	for _, name := range deleted {
		delete(working, path.Join(directory, name))
		delete(working, path.Join(cacheDir, strings.TrimSuffix(name, ".ebuild")))
	}
	if err := checkRetainedAuxiliary(directory, snapshot.Files, candidate.Auxiliary, existing, newName, deleted); err != nil {
		return ChangeSet{}, err
	}
	if err := reconcileMetadata(working, path.Join(directory, "metadata.xml"), policy.MetadataPolicy); err != nil {
		return ChangeSet{}, err
	}
	superseded := deleted
	if previousExists && !bytes.Equal(previousEbuild, candidate.Ebuild) {
		superseded = append(slices.Clone(deleted), newName)
	}
	obsolete := obsoleteDistfiles(snapshot, directory, superseded, candidate.Ebuild)
	if err := reconcileManifest(working, directory, layout, candidate.Distfiles, deleted, obsolete); err != nil {
		return ChangeSet{}, err
	}

	result := ChangeSet{BaseRevision: snapshot.Revision, Version: selected.String(), snapshotHash: snapshotHash(snapshot)}
	fileNames := slices.Sorted(maps.Keys(working))
	for _, name := range fileNames {
		before, ok := snapshot.Files[name]
		if !ok || !bytes.Equal(working[name], before) {
			if err := validateFileShape(name, working, fileNames); err != nil {
				return ChangeSet{}, err
			}
			result.Edits = append(result.Edits, Edit{Path: name, Data: bytes.Clone(working[name])})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(snapshot.Files)) {
		if _, exists := working[name]; !exists {
			result.Edits = append(result.Edits, Edit{Path: name, Delete: true})
		}
	}
	slices.SortFunc(result.Edits, func(a, b Edit) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}

// Validate the written file against the final tree, including retained files.
// Only actual writes need checking, so unrelated snapshot paths remain untouched.
func validateFileShape(name string, files map[string][]byte, sortedNames []string) error {
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		if _, exists := files[parent]; exists {
			return fmt.Errorf("overlay file and directory conflict between %q and %q", parent, name)
		}
	}
	prefix := name + "/"
	first, _ := slices.BinarySearch(sortedNames, prefix)
	if first < len(sortedNames) && strings.HasPrefix(sortedNames[first], prefix) {
		return fmt.Errorf("overlay file and directory conflict between %q and %q", name, sortedNames[first])
	}
	return nil
}

var component = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+.-]*$`)

func safePath(name string) bool {
	if name == "" || name == "." || path.IsAbs(name) || path.Clean(name) != name ||
		strings.ContainsAny(name, "\\\x00\r\n") {
		return false
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == ".." || segment == "." || strings.EqualFold(segment, ".git") {
			return false
		}
	}
	return true
}

func reconcileMetadata(files map[string][]byte, name string, cfg config.MetadataPolicy) error {
	bugs := cfg.BugsTo
	if bugs == "" {
		bugs = cfg.Upstream.BugsTo
	}
	var descriptions []config.UseFlag
	for _, flag := range cfg.UseFlags {
		if flag.Description != "" {
			descriptions = append(descriptions, flag)
		}
	}
	if len(cfg.Maintainers) == 0 && len(descriptions) == 0 && cfg.LongDescription == "" &&
		bugs == "" && cfg.Upstream.Doc == "" && len(cfg.Upstream.RemoteIDs) == 0 {
		return nil
	}
	doc := metadata.NewMetadata()
	content, present := files[name]
	var original []byte
	if present {
		existing, err := metadata.ParseMetadata(content)
		if err != nil {
			return err
		}
		doc = existing
		original, err = doc.Render()
		if err != nil {
			return err
		}
	}

	doc.AddUseFlags(descriptions)
	if err := doc.AddMaintainers(cfg.Maintainers); err != nil {
		return err
	}
	doc.SetLongDescription(cfg.LongDescription)
	if err := doc.SetUpstream(bugs, cfg.Upstream.Doc, cfg.Upstream.RemoteIDs); err != nil {
		return err
	}
	updated, err := doc.Render()
	if err != nil {
		return err
	}
	if !present || !bytes.Equal(updated, original) {
		files[name] = updated
	}
	return nil
}

var filesDirRef = regexp.MustCompile(`\$\{?FILESDIR\}?(\S*)`)
var commandBreak = regexp.MustCompile(`;|&&|\|\||\||\(|\{|\)|\}`)

// checkRetainedAuxiliary refuses to change an existing shared auxiliary file
// when a retained ebuild may install or patch with it. Package auxiliary files
// are shared across versions, so such an update could silently alter old releases.
func checkRetainedAuxiliary(directory string, files, incoming map[string][]byte, retained map[string]*version.Version, newName string, deleted []string) error {
	var changed []string
	for name, contents := range incoming {
		if before, ok := files[path.Join(directory, "files", name)]; ok && !bytes.Equal(before, contents) {
			changed = append(changed, name)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	slices.Sort(changed)
	for _, ebuild := range slices.Sorted(maps.Keys(retained)) {
		if ebuild == newName || slices.Contains(deleted, ebuild) {
			continue
		}
		body := string(files[path.Join(directory, ebuild)])
		for _, aux := range changed {
			if reason := ebuildAuxiliaryUse(body, aux); reason != "" {
				return fmt.Errorf("retained ebuild %s %s auxiliary file %s; keep it unchanged or use a release-specific auxiliary path", ebuild, reason, aux)
			}
		}
	}
	return nil
}

// ebuildAuxiliaryUse is a deliberately conservative text check, not a shell
// parser. It reports "uses" when a path reference overlaps aux, and the
// "cannot verify" reason when independence cannot be established: sourced or
// inherited code, eval, indirect or computed paths, globs, expansions and
// any reference to the ebuild's own directory.
func ebuildAuxiliaryUse(body, aux string) string {
	const unknown = "cannot verify that it does not use"
	body = strings.ReplaceAll(body, "\\\n", " ")
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "eval") && slicesContainsField(strings.Fields(line), "eval") {
			return unknown
		}
		for _, command := range commandBreak.Split(line, -1) {
			fields := strings.Fields(command)
			if len(fields) > 0 && (fields[0] == "inherit" || fields[0] == "source" || fields[0] == "." ||
				fields[0] == "eval" || fields[0] == "export" && len(fields) > 1 && strings.Contains(command, "FILESDIR")) {
				return unknown
			}
		}
	}
	if strings.Contains(body, "EBUILD") || strings.Contains(body, "/files") || strings.Contains(body, "files/") ||
		strings.Contains(body, "${!") {
		return unknown
	}
	result := ""
	for _, m := range filesDirRef.FindAllStringSubmatch(body, -1) {
		ref := strings.NewReplacer(`"`, "", "'", "").Replace(m[1])
		if i := strings.IndexAny(ref, ";|&)<>"); i >= 0 {
			ref = ref[:i]
		}
		if ref != "" && !strings.HasPrefix(ref, "/") || strings.Contains(ref, "..") {
			return unknown
		}
		ref = strings.TrimPrefix(ref, "/")
		if i := strings.IndexAny(ref, "$`*?[{\\~"); i >= 0 {
			if strings.HasPrefix(aux, ref[:i]) || strings.HasPrefix(ref[:i], aux) {
				return unknown
			}
		} else if ref == "" || ref == aux || strings.HasPrefix(aux, strings.TrimSuffix(ref, "/")+"/") {
			result = "uses"
		}
	}
	return result
}

func slicesContainsField(fields []string, want string) bool {
	for _, f := range fields {
		if f == want {
			return true
		}
	}
	return false
}
