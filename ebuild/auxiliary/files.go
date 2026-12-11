// Package auxiliary gathers explicitly configured overlay files from the
// verified source tree. It leaves archive members and overlay writes to callers.
package auxiliary

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
)

type Variables struct {
	ProjectName string
	Name        string
	Category    string
	Tag         string
	Version     string
}

// Read uses an fs.FS rooted at the source release commit. It handles relative
// glob patterns, including **, and rejects ambiguous output names.
func Read(source fs.FS, rules []config.PackageFile, vars Variables) (map[string][]byte, error) {
	result := make(map[string][]byte)
	for i, rule := range rules {
		glob, err := expand(rule.Glob, vars)
		if err != nil {
			return nil, fmt.Errorf("files[%d].glob: %w", i, err)
		}
		if glob == "" {
			continue
		}
		glob = strings.TrimPrefix(glob, "./")
		if !fs.ValidPath(glob) || strings.ContainsAny(glob, "\\\x00") {
			return nil, fmt.Errorf("files[%d].glob must stay within the source tree", i)
		}
		rename, err := expand(rule.NameTemplate, vars)
		if err != nil {
			return nil, fmt.Errorf("files[%d].name_template: %w", i, err)
		}
		rename = strings.TrimPrefix(rename, "files/")
		if rename != "" && (!fs.ValidPath(rename) || rename == "." || strings.ContainsAny(rename, "\\\x00")) {
			return nil, fmt.Errorf("files[%d].name_template must stay within the package files directory", i)
		}
		pattern := strings.Split(glob, "/")
		for _, segment := range pattern {
			if _, err := path.Match(segment, ""); err != nil {
				return nil, fmt.Errorf("files[%d].glob is malformed", i)
			}
		}
		var matches []string
		err = fs.WalkDir(source, ".", func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !matchesPath(pattern, strings.Split(file, "/")) {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("matched an auxiliary file that is not regular")
			}
			matches = append(matches, file)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("files[%d]: could not read regular source files", i)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("files[%d].glob did not match a source file", i)
		}
		if len(matches) > 1 && rename != "" {
			return nil, fmt.Errorf("files[%d].name_template cannot rename multiple files to the same destination", i)
		}
		for _, file := range matches {
			name := rename
			if name == "" {
				name = path.Base(file)
			}
			if _, duplicate := result[name]; duplicate {
				return nil, fmt.Errorf("files[%d] produce a duplicate auxiliary destination", i)
			}
			data, err := fs.ReadFile(source, file)
			if err != nil {
				return nil, fmt.Errorf("files[%d]: could not read auxiliary content", i)
			}
			result[name] = data
		}
	}
	return result, nil
}

func matchesPath(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for len(pattern) > 1 && pattern[1] == "**" {
				pattern = pattern[1:]
			}
			for i := 0; i <= len(name); i++ {
				if matchesPath(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		matched, _ := path.Match(pattern[0], name[0])
		if !matched {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

func expand(value string, vars Variables) (string, error) {
	var result strings.Builder
	for {
		before, rest, found := strings.Cut(value, "{{")
		result.WriteString(before)
		if !found {
			break
		}
		field, after, closed := strings.Cut(rest, "}}")
		if !closed {
			return "", fmt.Errorf("unfinished release placeholder")
		}
		switch strings.TrimSpace(field) {
		case ".ProjectName":
			result.WriteString(vars.ProjectName)
		case ".Name":
			result.WriteString(vars.Name)
		case ".Category":
			result.WriteString(vars.Category)
		case ".Tag":
			result.WriteString(vars.Tag)
		case ".Version", ".GentooVersion":
			result.WriteString(vars.Version)
		default:
			return "", fmt.Errorf("unsupported release placeholder")
		}
		value = after
	}
	return result.String(), nil
}
