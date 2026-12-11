package goreleaser

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

type sourceStub struct {
	files  map[string]SourceFile
	errors map[string]error
	reads  []string
}

func (s *sourceStub) ReadReleaseFile(_ context.Context, commit, name string) (SourceFile, error) {
	s.reads = append(s.reads, commit+":"+name)
	if err := s.errors[name]; err != nil {
		return SourceFile{}, err
	}
	f, ok := s.files[name]
	if !ok {
		return SourceFile{}, fs.ErrNotExist
	}
	return f, nil
}

func TestReadConfig(t *testing.T) {
	commit := strings.Repeat("a", 40)
	file := SourceFile{Commit: commit, Data: []byte(`
version: 2
project_name: demo
dist: build-dist
builds:
  - id: cli
    binary: demo
    goos: [linux]
    command: ignored
archives:
  - id: app
    ids: [cli]
    wrap_in_directory: true
    strip_binary_directory: true
    formats: tar.gz
    format_overrides: [{goos: windows, formats: "zip"}]
release:
  github: {owner: source, name: demo}
  ids: [app]
checksum:
  algorithm: sha512
  split: true
  name_template: '{{ .ArtifactName }}.{{ .Algorithm }}'
gentoo_overlays:
  - license: MIT
`)}
	for _, tc := range []struct {
		name   string
		mode   string
		commit string
		files  map[string]SourceFile
		want   string
		read   int
	}{
		{"long extension", "auto", commit, map[string]SourceFile{".goreleaser.yaml": file}, ".goreleaser.yaml", 2},
		{"short extension", "", commit, map[string]SourceFile{".goreleaser.yml": file}, ".goreleaser.yml", 2},
		{"custom", "build/release.yaml", commit, map[string]SourceFile{"build/release.yaml": file}, "build/release.yaml", 1},
		{"missing", "", commit, nil, "", 2},
		{"disabled", "none", "", map[string]SourceFile{".goreleaser.yaml": file}, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := &sourceStub{files: tc.files}
			got, err := ReadConfig(t.Context(), from, tc.commit, tc.mode)
			if err != nil || got.Path != tc.want || len(from.reads) != tc.read {
				t.Fatalf("unexpected config %+v, reads %v, error %v", got, from.reads, err)
			}
			if got.Path != "" {
				if got.Commit != commit || got.Hints.ProjectName != "demo" || got.Hints.Builds[0].Binary != "demo" ||
					got.Hints.Archives[0].Formats[0] != "tar.gz" || !got.Hints.Archives[0].StripBinaryDirectory ||
					got.Hints.Release.GitHub.Owner != "source" || got.Hints.Checksum.Algorithm != "sha512" ||
					!got.Hints.Checksum.Split || got.Hints.Checksum.NameTemplate != "{{ .ArtifactName }}.{{ .Algorithm }}" ||
					got.Overlay.Document().Overlays[0].License != "MIT" {
					t.Fatalf("hints or Gentoo stanza missing: %+v", got)
				}
			}
		})
	}
	t.Run("ambiguous", func(t *testing.T) {
		from := &sourceStub{files: map[string]SourceFile{".goreleaser.yaml": file, ".goreleaser.yml": file}}
		if _, err := ReadConfig(t.Context(), from, commit, "auto"); err == nil || !strings.Contains(err.Error(), "both") {
			t.Fatalf("expected ambiguity error, got %v", err)
		}
	})
	t.Run("wrong revision", func(t *testing.T) {
		from := &sourceStub{files: map[string]SourceFile{".goreleaser.yaml": {Commit: strings.Repeat("b", 40)}}}
		if _, err := ReadConfig(t.Context(), from, commit, "auto"); err == nil || !strings.Contains(err.Error(), "different commit") {
			t.Fatalf("expected ref error, got %v", err)
		}
	})
	t.Run("read failure", func(t *testing.T) {
		from := &sourceStub{errors: map[string]error{".goreleaser.yaml": errors.New("private-text")}}
		if _, err := ReadConfig(t.Context(), from, commit, "auto"); err == nil || strings.Contains(err.Error(), "private-text") {
			t.Fatalf("expected redacted failure, got %v", err)
		}
		if len(from.reads) != 1 {
			t.Fatalf("an incomplete read must fail before using fallback: %v", from.reads)
		}
	})
}
