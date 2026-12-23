// Package render renders binary EAPI 8 ebuilds from typed inputs.
package render

import (
	"bytes"
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/ebuild/ir"
)

//go:embed templates/ebuild.tmpl
var ebuildTemplate string

//go:embed templates/md5-cache.tmpl
var metaCacheTemplate string

type Source struct {
	File string
	URI  string
}

// Expression emits a rename only when the URL's literal filename differs.
// Encoded or ambiguous path components retain the explicit distfile name.
func (s Source) Expression() string {
	u, err := url.Parse(s.URI)
	if err == nil && !strings.HasSuffix(u.EscapedPath(), "/") && path.Base(u.EscapedPath()) == s.File {
		return s.URI
	}
	return fmt.Sprintf("%s -> %s", s.URI, s.File)
}

type Architecture struct {
	Keyword string
	URIs    []Source
}

// Ebuild is a rendered package definition built from a normalized Release and
// an already reduced install program. It never performs archive selection or
// config install-item resolution.
type Ebuild struct {
	Name                string
	Slot                string
	Restrict            *string
	BuildDependencies   string
	CompileDependencies string
	RuntimeDependencies string
	Description         string
	Homepage            string
	License             string
	Keywords            string
	Archs               []Architecture
	UseFlags            []config.UseFlag
	Eclasses            []string
	Plan                *ir.InstallProgram
}

func (e Ebuild) EffectiveSlot() string {
	if e.Slot == "" {
		return "0"
	}
	return e.Slot
}

func (e Ebuild) EffectiveRestrict() string {
	if e.Restrict == nil {
		return ""
	}
	return *e.Restrict
}

func (e Ebuild) Validate() error {
	for _, value := range []string{e.Slot, e.EffectiveRestrict(), e.BuildDependencies, e.CompileDependencies, e.RuntimeDependencies} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("metadata must be a single-line expression")
		}
	}
	if strings.TrimSpace(e.Description) == "" {
		return errors.New("gentoo description is required and cannot be empty")
	}
	if strings.TrimSpace(e.License) == "" {
		return errors.New("gentoo license is required and cannot be empty")
	}
	for _, value := range e.Eclasses {
		if !ir.ValidFlag(value) {
			return errors.New("invalid eclass name")
		}
	}
	for _, flag := range e.UseFlags {
		if !ir.ValidFlag(strings.TrimLeft(flag.Flag, "+-")) {
			return errors.New("invalid USE flag")
		}
	}
	for _, architecture := range e.Archs {
		if !ir.ValidFlag(architecture.Keyword) {
			return errors.New("invalid architecture")
		}
		for _, source := range architecture.URIs {
			if !validSource(source) {
				return errors.New("invalid public source URL or distfile name")
			}
		}
	}
	for _, keyword := range strings.Fields(e.Keywords) {
		arch := strings.TrimLeft(keyword, "~-")
		if arch != "*" && !ir.ValidFlag(arch) {
			return errors.New("invalid KEYWORDS")
		}
	}
	return e.Plan.Validate()
}

func (e Ebuild) HasEclasses() bool { return len(e.Eclasses) > 0 }

func shellEscape(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, `$`, `\$`)
	return strings.ReplaceAll(value, "`", "\\`")
}

func (e Ebuild) InstallScript(indent string) string {
	if e.Plan == nil {
		return ""
	}
	return e.Plan.String(indent)
}

var parsedEbuild = template.Must(template.New("ebuild").Funcs(template.FuncMap{"escape": shellEscape}).Parse(ebuildTemplate))
var parsedCache = template.Must(template.New("md5-cache").Parse(metaCacheTemplate))

func (e Ebuild) Render() (string, error) {
	if err := e.Validate(); err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	if err := parsedEbuild.Execute(&buffer, e); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

func (e Ebuild) SortedUseFlags() []string {
	var result []string
	for _, flag := range e.UseFlags {
		if flag.Flag != "" {
			result = append(result, flag.Flag)
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func (e Ebuild) FormattedSrcURIs() []string {
	var result []string
	for _, architecture := range e.Archs {
		if architecture.Keyword == "" || len(architecture.URIs) == 0 {
			continue
		}
		files := make([]string, 0, len(architecture.URIs))
		for _, uri := range architecture.URIs {
			files = append(files, uri.Expression())
		}
		result = append(result, fmt.Sprintf("%s? ( %s )", architecture.Keyword, strings.Join(files, " ")))
	}
	return result
}

// RenderMetaCache produces only the metadata knowable without evaluating
// eclasses. Callers must skip inherited eclasses rather than publishing a
// misleading cache entry.
func (e Ebuild) RenderMetaCache(content string) (string, error) {
	if e.HasEclasses() {
		return "", errors.New("cannot render metadata cache for ebuild with inherited eclasses")
	}
	hash := md5.Sum([]byte(content))
	data := struct {
		Slot                string
		Restrict            string
		BuildDependencies   string
		CompileDependencies string
		RuntimeDependencies string
		Description         string
		Homepage            string
		IUSE                string
		Keywords            string
		License             string
		SrcURI              string
		MD5                 string
	}{
		Slot: e.EffectiveSlot(), Restrict: e.EffectiveRestrict(), BuildDependencies: e.BuildDependencies,
		CompileDependencies: e.CompileDependencies, RuntimeDependencies: e.RuntimeDependencies,
		Description: e.Description, Homepage: e.Homepage, IUSE: strings.Join(e.SortedUseFlags(), " "),
		Keywords: e.Keywords, License: e.License, SrcURI: strings.Join(e.FormattedSrcURIs(), " "), MD5: hex.EncodeToString(hash[:]),
	}
	var buffer bytes.Buffer
	if err := parsedCache.Execute(&buffer, data); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

var filename = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$`)
var urlChars = regexp.MustCompile(`^[a-zA-Z0-9_:/%+.@~-]+$`)

func validSource(source Source) bool {
	u, err := url.Parse(source.URI)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		urlChars.MatchString(source.URI) && filename.MatchString(source.File)
}
