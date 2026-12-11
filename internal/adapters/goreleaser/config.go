package goreleaser

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"gopkg.in/yaml.v3"
)

// SourceFile is a file read at an immutable commit. The reader must use the
// producer repository already verified by the release resolver.
type SourceFile struct {
	Commit string
	Data   []byte
}

// ConfigSource reads from the producer repository at the requested commit.
// Missing files return fs.ErrNotExist, which permits auto-discovery fallback.
type ConfigSource interface {
	ReadReleaseFile(ctx context.Context, commit, name string) (SourceFile, error)
}

type Config struct {
	Path    string
	Commit  string
	Overlay config.Layer
	Hints   Hints
}

// Hints only describe expected published artifacts. They do not establish
// release identity or replace validation of the actual archives.
type Hints struct {
	ProjectName string        `yaml:"project_name"`
	Dist        string        `yaml:"dist"`
	Builds      []BuildHint   `yaml:"builds"`
	Archives    []ArchiveHint `yaml:"archives"`
	Release     ReleaseHint   `yaml:"release"`
	Checksum    ChecksumHint  `yaml:"checksum"`
}

type ChecksumHint struct {
	NameTemplate string `yaml:"name_template"`
	Algorithm    string `yaml:"algorithm"`
	Split        bool   `yaml:"split"`
	Disable      bool   `yaml:"disable"`
}

type BuildHint struct {
	ID        string        `yaml:"id"`
	Builder   string        `yaml:"builder"`
	Binary    string        `yaml:"binary"`
	Skip      string        `yaml:"skip"`
	GOOS      []string      `yaml:"goos"`
	GOARCH    []string      `yaml:"goarch"`
	GO386     []string      `yaml:"go386"`
	GOAMD64   []string      `yaml:"goamd64"`
	GOARM     []string      `yaml:"goarm"`
	GOARM64   []string      `yaml:"goarm64"`
	GORISCV64 []string      `yaml:"goriscv64"`
	Targets   []string      `yaml:"targets"`
	Ignore    []BuildIgnore `yaml:"ignore"`
}

type BuildIgnore struct {
	GOOS      string `yaml:"goos"`
	GOARCH    string `yaml:"goarch"`
	GO386     string `yaml:"go386"`
	GOAMD64   string `yaml:"goamd64"`
	GOARM     string `yaml:"goarm"`
	GOARM64   string `yaml:"goarm64"`
	GOMIPS    string `yaml:"gomips"`
	GOPPC64   string `yaml:"goppc64"`
	GORISCV64 string `yaml:"goriscv64"`
}

type ArchiveHint struct {
	ID                   string          `yaml:"id"`
	IDs                  []string        `yaml:"ids"`
	Builds               []string        `yaml:"builds"`
	NameTemplate         string          `yaml:"name_template"`
	Formats              config.Keywords `yaml:"formats"`
	Format               string          `yaml:"format"`
	FormatOverrides      []FormatHint    `yaml:"format_overrides"`
	WrapInDirectory      string          `yaml:"wrap_in_directory"`
	StripBinaryDirectory bool            `yaml:"strip_binary_directory"`
	Meta                 bool            `yaml:"meta"`
}

type FormatHint struct {
	GOOS    string          `yaml:"goos"`
	Formats config.Keywords `yaml:"formats"`
	Format  string          `yaml:"format"`
}

type ReleaseHint struct {
	GitHub RepositoryHint `yaml:"github"`
	IDs    []string       `yaml:"ids"`
}

type RepositoryHint struct {
	Owner string `yaml:"owner"`
	Name  string `yaml:"name"`
}

var commitID = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

// ReadConfig discovers source configuration at the verified release commit.
// An empty mode uses auto discovery. Mode accepts auto, none or a relative path.
func ReadConfig(ctx context.Context, from ConfigSource, commit, mode string) (Config, error) {
	if mode == "none" {
		return Config{}, nil
	}
	if !commitID.MatchString(commit) {
		return Config{}, fmt.Errorf("GoReleaser config requires a verified release commit")
	}
	if from == nil {
		return Config{}, fmt.Errorf("GoReleaser config requires a source repository reader")
	}

	candidates, auto, err := configPaths(mode)
	if err != nil {
		return Config{}, err
	}

	var selected Config
	var data []byte
	for _, name := range candidates {
		file, err := from.ReadReleaseFile(ctx, commit, name)
		if errors.Is(err, fs.ErrNotExist) {
			if auto {
				continue
			}
			return Config{}, fmt.Errorf("GoReleaser config not found at the release commit")
		}
		if err != nil {
			return Config{}, sourceReadFailure("could not read GoReleaser config at the release commit", err)
		}
		if !strings.EqualFold(file.Commit, commit) {
			return Config{}, fmt.Errorf("GoReleaser config came from a different commit than the published release")
		}
		if selected.Path != "" {
			return Config{}, fmt.Errorf("both .goreleaser.yaml and .goreleaser.yml exist at the release commit; select one explicitly")
		}
		selected = Config{Path: name, Commit: commit}
		data = file.Data
	}
	if selected.Path == "" {
		return Config{}, nil
	}
	layer, err := config.ParseGoReleaserStanza(selected.Path+"@"+commit, data)
	if err != nil {
		return Config{}, err
	}
	selected.Overlay = layer
	if err := yaml.Unmarshal(data, &selected.Hints); err != nil {
		return Config{}, fmt.Errorf("GoReleaser config has malformed archive discovery hints")
	}
	return selected, nil
}

// LocalDistHint reads only the optional dist field in a producer checkout.
// Missing or ambiguous hints leave directory selection to the default or the
// caller. The release resolver corroborates any metadata found in this directory.
func LocalDistHint(mode string, read func(string) []byte) string {
	if mode == "none" {
		return ""
	}
	candidates, _, err := configPaths(mode)
	if err != nil {
		return ""
	}
	var data []byte
	for _, name := range candidates {
		if content := read(name); content != nil {
			if data != nil {
				return ""
			}
			data = content
		}
	}
	var hint struct {
		Dist string `yaml:"dist"`
	}
	if yaml.Unmarshal(data, &hint) != nil {
		return ""
	}
	return hint.Dist
}

func configPaths(mode string) ([]string, bool, error) {
	if mode == "" || mode == "auto" {
		return []string{".goreleaser.yaml", ".goreleaser.yml"}, true, nil
	}
	if !fs.ValidPath(mode) || mode == "." || strings.ContainsAny(mode, "\\:\x00\r\n") || path.Clean(mode) != mode {
		return nil, false, fmt.Errorf("GoReleaser config path must be relative to the source repository")
	}
	return []string{mode}, false, nil
}
