package overlay

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/manifest"
)

type layoutPolicy struct {
	hashes   []string
	required []string
	thin     bool
	cache    bool
}

func parseLayout(content []byte, preferences config.ReconcilePolicy) (layoutPolicy, error) {
	layout := layoutPolicy{hashes: []string{"BLAKE2B", "SHA512"}, cache: true}
	seen := make(map[string]bool)
	for line := range strings.Lines(string(content)) {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "manifest-hashes":
			layout.hashes = strings.Fields(value)
		case "manifest-required-hashes":
			layout.required = strings.Fields(value)
		case "thin-manifests":
			switch value {
			case "true":
				layout.thin = true
			case "false":
				layout.thin = false
			default:
				return layoutPolicy{}, fmt.Errorf("invalid thin-manifests in metadata/layout.conf")
			}
		case "cache-formats":
			formats := strings.Fields(value)
			layout.cache = slices.Contains(formats, "md5-dict") || slices.Contains(formats, "md5-cache")
		default:
			continue
		}
		if seen[key] {
			return layoutPolicy{}, fmt.Errorf("duplicate overlay layout setting: %s", key)
		}
		seen[key] = true
	}
	if preferences.ThinManifests != nil {
		layout.thin = *preferences.ThinManifests
	}
	switch {
	case seen["manifest-hashes"] && !seen["manifest-required-hashes"]:
		layout.required = layout.hashes
	case !seen["manifest-hashes"] && len(layout.required) > 0:
		layout.hashes = layout.required
	}

	var err error
	layout.hashes, err = normalizeManifestHashes(layout.hashes)
	if err != nil {
		return layoutPolicy{}, err
	}
	layout.required, err = normalizeManifestHashes(layout.required)
	if err != nil {
		return layoutPolicy{}, err
	}
	if err := requireManifestHashes(layout.hashes, layout.required, "metadata/layout.conf"); err != nil {
		return layoutPolicy{}, err
	}
	if len(preferences.ManifestHashes) > 0 {
		layout.hashes, err = normalizeManifestHashes(preferences.ManifestHashes)
		if err != nil {
			return layoutPolicy{}, err
		}
		if err := requireManifestHashes(layout.hashes, layout.required, "manifest_hashes"); err != nil {
			return layoutPolicy{}, err
		}
	}
	if len(layout.hashes) == 0 {
		return layoutPolicy{}, fmt.Errorf("overlay layout requires at least one Manifest hash")
	}
	return layout, nil
}

func normalizeManifestHashes(hashes []string) ([]string, error) {
	hashes = slices.Clone(hashes)
	for i, hash := range hashes {
		hashes[i] = strings.ToUpper(hash)
		if digestSize(hashes[i]) == 0 {
			return nil, fmt.Errorf("unsupported manifest hash algorithm")
		}
	}
	slices.Sort(hashes)
	return slices.Compact(hashes), nil
}

func requireManifestHashes(hashes, required []string, field string) error {
	for _, algorithm := range required {
		if !slices.Contains(hashes, algorithm) {
			return fmt.Errorf("%s omits required Manifest hash %s", field, algorithm)
		}
	}
	return nil
}

func reconcileManifest(files map[string][]byte, directory string, layout layoutPolicy, incoming []manifest.ManifestRecord, deleted []string, obsolete map[string]bool) error {
	manifestPath := path.Join(directory, "Manifest")
	previous, err := manifest.ParseManifest(files[manifestPath])
	if err != nil {
		return err
	}
	if len(incoming) == 0 {
		return fmt.Errorf("binary ebuild requires at least one verified distfile")
	}
	next := previous.Clone()
	old := make(map[string]manifest.ManifestRecord)
	for _, record := range previous.Records() {
		if record.Type == "DIST" {
			old[record.Name] = record
		}
	}
	seen := make(map[string]bool)
	for _, record := range incoming {
		if seen[record.Name] {
			return fmt.Errorf("duplicate incoming distfile")
		}
		seen[record.Name] = true
		if record.Type != "DIST" || !component.MatchString(record.Name) || record.Size < 0 {
			return fmt.Errorf("invalid incoming distfile record")
		}
		for algorithm, digest := range record.Hashes {
			if !validDigest(algorithm, digest) {
				return fmt.Errorf("invalid verified hash for incoming distfile")
			}
		}
		hashes := make(map[string]string, len(layout.hashes))
		for _, algorithm := range layout.hashes {
			digest := record.Hashes[algorithm]
			if !validDigest(algorithm, digest) {
				return fmt.Errorf("missing or invalid verified %s digest for distfile %s", algorithm, record.Name)
			}
			hashes[algorithm] = strings.ToLower(digest)
		}
		if previous, exists := old[record.Name]; exists {
			if !sameDistfile(previous, record) {
				return fmt.Errorf("distfile %s collides with an existing DIST record; use a different distfile name", record.Name)
			}
			for algorithm, digest := range previous.Hashes {
				if _, ok := hashes[algorithm]; !ok {
					hashes[algorithm] = digest
				}
			}
		}
		record.Hashes = hashes
		next.ReplaceDist(record)
	}
	for name := range old {
		if !seen[name] && obsolete[name] {
			next.RemoveDist(name)
		}
	}
	if len(layout.required) > 0 {
		for _, record := range next.Records() {
			if record.Type != "DIST" {
				continue
			}
			for _, algorithm := range layout.required {
				if !validDigest(algorithm, record.Hashes[algorithm]) {
					return fmt.Errorf("retained distfile %s lacks a valid required %s digest", record.Name, algorithm)
				}
			}
		}
	}
	if !layout.thin {
		for _, record := range previous.Records() {
			name := ""
			switch record.Type {
			case "AUX":
				name = path.Join(directory, "files", record.Name)
			case "EBUILD", "MISC":
				name = path.Join(directory, record.Name)
			}
			if name == "" {
				continue
			}
			if !safePath(record.Name) || !strings.HasPrefix(name, directory+"/") {
				return fmt.Errorf("existing package Manifest contains an invalid file record path")
			}
			if _, available := files[name]; !available && (record.Type != "EBUILD" || !slices.Contains(deleted, record.Name)) {
				return fmt.Errorf("cannot rebuild thick Manifest with unavailable retained package files")
			}
		}
	}
	next.RemovePackageRecords()
	if !layout.thin {
		hasher := manifest.NewManifestHasher(layout.hashes)
		for _, name := range slices.Sorted(maps.Keys(files)) {
			if name == manifestPath || !strings.HasPrefix(name, directory+"/") {
				continue
			}
			relative := strings.TrimPrefix(name, directory+"/")
			if !safePath(relative) {
				return fmt.Errorf("cannot represent package file in thick Manifest")
			}
			recordType, recordName := packageManifestFile(relative)
			if recordType == "" {
				continue
			}
			record, err := hasher.HashBytes(recordType, recordName, files[name])
			if err != nil {
				return err
			}
			next.ReplacePackageFile(record)
		}
	}
	if content := next.Render(); !bytes.Equal(content, previous.Render()) {
		files[manifestPath] = content
	}
	return nil
}

var manifestFileName = regexp.MustCompile(`^[A-Za-z0-9._+/-]+$`)

// packageManifestFile selects the real package files included by Portage's
// thick Manifest generation. Unlisted files remain part of the package tree.
func packageManifestFile(relative string) (string, string) {
	if strings.HasPrefix(relative, ".") || relative == "Manifest" {
		return "", ""
	}
	if aux, ok := strings.CutPrefix(relative, "files/"); ok {
		if strings.HasPrefix(aux, "digest-") || !manifestFileName.MatchString(aux) {
			return "", ""
		}
		for segment := range strings.SplitSeq(aux, "/") {
			if segment == "CVS" || strings.HasPrefix(segment, ".") {
				return "", ""
			}
		}
		return "AUX", aux
	}
	if strings.Contains(relative, "/") {
		return "", ""
	}
	if isVisibleEbuild(relative) {
		return "EBUILD", relative
	}
	if !manifestFileName.MatchString(relative) {
		return "", ""
	}
	return "MISC", relative
}

func digestSize(algorithm string) int {
	switch algorithm {
	case "BLAKE2B", "SHA512":
		return 64
	case "SHA256":
		return 32
	}
	return 0
}

func validDigest(algorithm, digest string) bool {
	magnitude := digestSize(algorithm)
	if magnitude == 0 || len(digest) != 2*magnitude {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func sameDistfile(a, b manifest.ManifestRecord) bool {
	if a.Size != b.Size {
		return false
	}
	match := false
	for algorithm, offered := range b.Hashes {
		if existing, ok := a.Hashes[algorithm]; ok {
			if !strings.EqualFold(offered, existing) {
				return false
			}
			if validDigest(algorithm, offered) {
				match = true
			}
		}
	}
	return match
}
