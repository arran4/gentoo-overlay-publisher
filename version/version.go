// Package version parses and compares Gentoo package versions.
package version

import (
	"cmp"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var gentooPrereleaseRe = regexp.MustCompile(`(?i)-(alpha|beta|pre|rc|p)[.\-]?(\d*)`)

func convertToVersion(v string, from string) (string, error) {
	v = strings.TrimPrefix(v, "v")
	switch from {
	case "", "gentoo-version":
		converted := gentooPrereleaseRe.ReplaceAllStringFunc(v, func(m string) string {
			match := gentooPrereleaseRe.FindStringSubmatch(m)
			return "_" + strings.ToLower(match[1]) + match[2]
		})
		if fromEbuild(converted+".ebuild", "") == nil {
			return "", fmt.Errorf("version %q cannot be naturally represented in Gentoo", v)
		}
		return converted, nil
	default:
		return "", fmt.Errorf("unsupported version representation %v", from)
	}
}

type suffixKind int

const (
	suffixAlpha suffixKind = 1
	suffixBeta  suffixKind = 2
	suffixPre   suffixKind = 3
	suffixRc    suffixKind = 4
	suffixP     suffixKind = 5
)

type gentooSuffix struct {
	kind suffixKind
	val  string
}

// Version is the parsed Gentoo version value used for ordering,
// retention buckets, and revision planning.
type Version struct {
	value      string
	numbers    []string
	baseLetter rune
	suffixes   []gentooSuffix
	revision   string
}

func (v *Version) Compare(other *Version) int {
	if cmp := v.compareBase(other); cmp != 0 {
		return cmp
	}
	if v == nil {
		return 0
	}
	return compareDecimal(v.revision, other.revision)
}

func (v *Version) compareBase(other *Version) int {
	if v == nil && other == nil {
		return 0
	}
	if v == nil {
		return -1
	}
	if other == nil {
		return 1
	}
	if n := compareDecimal(v.numbers[0], other.numbers[0]); n != 0 {
		return n
	}
	for i := 1; i < min(len(v.numbers), len(other.numbers)); i++ {
		left, right := v.numbers[i], other.numbers[i]
		var n int
		if strings.HasPrefix(left, "0") || strings.HasPrefix(right, "0") {
			n = cmp.Compare(strings.TrimRight(left, "0"), strings.TrimRight(right, "0"))
		} else {
			n = compareDecimal(left, right)
		}
		if n != 0 {
			return n
		}
	}
	if n := cmp.Compare(len(v.numbers), len(other.numbers)); n != 0 {
		return n
	}
	if n := cmp.Compare(v.baseLetter, other.baseLetter); n != 0 {
		return n
	}
	return compareGentooSuffixes(v.suffixes, other.suffixes)
}

func compareDecimal(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if n := cmp.Compare(len(left), len(right)); n != 0 {
		return n
	}
	return cmp.Compare(left, right)
}

func (v *Version) GreaterThan(other *Version) bool {
	return v.Compare(other) > 0
}

func (v *Version) BaseEqual(other *Version) bool {
	return v.compareBase(other) == 0
}

func compareGentooSuffixes(s1, s2 []gentooSuffix) int {
	if len(s1) == 0 && len(s2) == 0 {
		return 0
	}
	if len(s1) == 0 {
		if s2[0].kind == suffixP {
			return -1 // release < _p
		}
		return 1 // release > _alpha, _beta, _pre, _rc
	}
	if len(s2) == 0 {
		if s1[0].kind == suffixP {
			return 1 // _p > release
		}
		return -1 // _alpha, _beta, _pre, _rc < release
	}

	maxLen := max(len(s1), len(s2))
	for i := range maxLen {
		if i >= len(s1) {
			if s2[i].kind == suffixP {
				return -1
			}
			return 1
		}
		if i >= len(s2) {
			if s1[i].kind == suffixP {
				return 1
			}
			return -1
		}
		if s1[i].kind < s2[i].kind {
			return -1
		}
		if s1[i].kind > s2[i].kind {
			return 1
		}
		if n := compareDecimal(s1[i].val, s2[i].val); n != 0 {
			return n
		}
	}
	return 0
}

var gentooSuffixTokenRe = regexp.MustCompile(`_(alpha|beta|pre|rc|p)(\d*)$`)

// Parse parses a standalone Gentoo version. It rejects values
// that cannot be represented by the ebuild version grammar.
func Parse(version string) (*Version, error) {
	v := fromEbuild(version+".ebuild", "")
	if v == nil {
		return nil, fmt.Errorf("invalid Gentoo version %q", version)
	}
	return v, nil
}

func FromRelease(version, representation string) (*Version, error) {
	converted, err := convertToVersion(version, representation)
	if err != nil {
		return nil, err
	}
	return Parse(converted)
}

func (v *Version) String() string {
	if v == nil {
		return ""
	}
	return v.value
}

// Revision returns the revision as an int, saturating at math.MaxInt. Use
// WithNextRevision to advance versions whose revisions exceed the int range.
func (v *Version) Revision() int {
	if v == nil || v.revision == "" {
		return 0
	}
	revision, _ := strconv.Atoi(v.revision)
	return revision
}

func (v *Version) WithoutRevision() *Version {
	if v == nil {
		return nil
	}
	clone := *v
	clone.revision = ""
	if index := strings.LastIndex(clone.value, "-r"); index >= 0 {
		clone.value = clone.value[:index]
	}
	return &clone
}

func (v *Version) WithRevision(revision int) *Version {
	if revision <= 0 {
		return v.WithoutRevision()
	}
	return v.withRevision(strconv.Itoa(revision))
}

// WithNextRevision returns v with a revision one greater than previous's, using
// the base spelling of v. A nil or unrevised previous version counts as zero.
func (v *Version) WithNextRevision(previous *Version) *Version {
	var revision big.Int
	if previous != nil && previous.revision != "" {
		revision.SetString(previous.revision, 10)
	}
	revision.Add(&revision, big.NewInt(1))
	return v.withRevision(revision.String())
}

func (v *Version) withRevision(revision string) *Version {
	if v == nil {
		return nil
	}
	clone := v.WithoutRevision()
	clone.revision = revision
	clone.value += "-r" + revision
	return clone
}

// FromEbuild returns the version from a filename for the given package.
func FromEbuild(name, pkg string) (*Version, error) {
	prefix := pkg + "-"
	if v := fromEbuild(name, prefix); v != nil {
		return v, nil
	}
	return nil, fmt.Errorf("invalid ebuild filename for package")
}

var versionGrammar = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*[a-z]?(_(alpha|beta|pre|rc|p)[0-9]*)*(-r[0-9]+)?$`)

func fromEbuild(n, prefix string) *Version {
	vStr, hasPrefix := strings.CutPrefix(n, prefix)
	vStr, hasSuffix := strings.CutSuffix(vStr, ".ebuild")
	if !hasPrefix || !hasSuffix || !versionGrammar.MatchString(vStr) {
		return nil
	}

	value := vStr
	vStr, revision, _ := strings.Cut(vStr, "-r")

	var suffixes []gentooSuffix
	for {
		loc := gentooSuffixTokenRe.FindStringSubmatchIndex(vStr)
		if loc == nil {
			break
		}
		kindStr := vStr[loc[2]:loc[3]]
		val := vStr[loc[4]:loc[5]]

		var kind suffixKind
		switch kindStr {
		case "alpha":
			kind = suffixAlpha
		case "beta":
			kind = suffixBeta
		case "pre":
			kind = suffixPre
		case "rc":
			kind = suffixRc
		case "p":
			kind = suffixP
		default:
			return nil
		}

		suffixes = append([]gentooSuffix{{kind: kind, val: val}}, suffixes...)
		vStr = vStr[:loc[0]]
	}

	if vStr == "" {
		return nil
	}

	var letter rune
	lastChar := vStr[len(vStr)-1]
	if lastChar >= 'a' && lastChar <= 'z' {
		letter = rune(lastChar)
		vStr = vStr[:len(vStr)-1]
	}

	if vStr == "" {
		return nil
	}

	return &Version{
		value:      value,
		numbers:    strings.Split(vStr, "."),
		baseLetter: letter,
		suffixes:   suffixes,
		revision:   strings.TrimLeft(revision, "0"),
	}
}

func (v *Version) Bucket() string {
	if v == nil || len(v.suffixes) == 0 {
		return "stable"
	}
	last := v.suffixes[len(v.suffixes)-1]
	switch last.kind {
	case suffixAlpha:
		return "alpha"
	case suffixBeta:
		return "beta"
	case suffixPre:
		return "pre"
	case suffixRc:
		return "rc"
	default:
		return "stable"
	}
}
