package overlay

import (
	"bytes"
	"net/url"
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// obsoleteDistfiles requires a positive reference from a superseded ebuild and
// no reference from the candidate or any retained ebuild. Caller-supplied
// ownership can corroborate an individual name when static evidence is partial.
func obsoleteDistfiles(snapshot Snapshot, directory string, superseded []string, candidate []byte) map[string]bool {
	if len(superseded) == 0 {
		return nil
	}
	retained, complete := staticDistfiles(semanticEbuild(candidate))
	if !complete {
		// Ownership in the snapshot cannot rule out a reference from the
		// new ebuild if its source list cannot be determined.
		return nil
	}
	obsolete := make(map[string]bool)
	for filename, content := range snapshot.Files {
		if path.Dir(filename) != directory || !isVisibleEbuild(path.Base(filename)) {
			continue
		}
		removed := slices.Contains(superseded, path.Base(filename))
		distfiles, ok := generatedDistfiles(content)
		if !ok {
			if !removed {
				complete = false
			}
			continue
		}
		references := retained
		if removed {
			references = obsolete
		}
		for name := range distfiles {
			references[name] = true
		}
	}

	for name, owners := range snapshot.DistfileOwners {
		for _, ebuild := range owners {
			if slices.Contains(superseded, ebuild) {
				obsolete[name] = true
			} else {
				retained[name] = true
			}
		}
	}
	for name := range obsolete {
		if retained[name] || !complete && len(snapshot.DistfileOwners[name]) == 0 {
			delete(obsolete, name)
		}
	}
	return obsolete
}

func generatedDistfiles(content []byte) (map[string]bool, bool) {
	body, generated := splitGeneratedHeader(content)
	if !generated {
		return nil, false
	}
	return staticDistfiles(body)
}

func staticDistfiles(body []byte) (map[string]bool, bool) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(bytes.NewReader(body), "")
	if err != nil {
		return nil, false
	}

	var sourceList string
	seen := make(map[string]bool)
	for _, stmt := range file.Stmts {
		if stmt.Background || stmt.Coprocess || stmt.Negated || len(stmt.Redirs) != 0 {
			return nil, false
		}
		switch command := stmt.Cmd.(type) {
		case *syntax.FuncDecl:
			switch command.Name.Value {
			case "src_install":
			case "src_configure", "src_compile":
				// The binary renderer intentionally disables these phases.
				// Accept only its exact no-op, not arbitrary phase code.
				raw := body[command.Pos().Offset():command.End().Offset()]
				if string(raw) != command.Name.Value+"() { :; }" {
					return nil, false
				}
			default:
				return nil, false
			}
		case *syntax.CallExpr:
			if len(command.Args) != 0 || len(command.Assigns) != 1 {
				return nil, false
			}
			assignment := command.Assigns[0]
			if assignment.Name == nil || assignment.Value == nil || assignment.Append ||
				assignment.Naked || assignment.Index != nil || assignment.Array != nil {
				return nil, false
			}
			name := assignment.Name.Value
			if seen[name] {
				return nil, false
			}
			seen[name] = true
			switch name {
			case "S":
				raw := body[assignment.Value.Pos().Offset():assignment.Value.End().Offset()]
				if !bytes.Equal(raw, []byte(`"${WORKDIR}"`)) {
					return nil, false
				}
			case "SRC_URI":
				var ok bool
				sourceList, ok = doubleQuotedLiteral(assignment.Value)
				if !ok || strings.Contains(sourceList, `\`) {
					return nil, false
				}
			case "EAPI", "DESCRIPTION", "HOMEPAGE", "LICENSE", "SLOT", "KEYWORDS", "IUSE", "RESTRICT", "BDEPEND", "DEPEND", "RDEPEND":
				if _, ok := doubleQuotedLiteral(assignment.Value); !ok && assignment.Value.Lit() == "" {
					return nil, false
				}
			default:
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if !seen["SRC_URI"] {
		return make(map[string]bool), true
	}
	return parseGeneratedSourceList(strings.Fields(sourceList))
}

func doubleQuotedLiteral(word *syntax.Word) (string, bool) {
	if len(word.Parts) != 1 {
		return "", false
	}
	quote, ok := word.Parts[0].(*syntax.DblQuoted)
	if !ok || quote.Dollar {
		return "", false
	}
	var value strings.Builder
	for _, part := range quote.Parts {
		literal, ok := part.(*syntax.Lit)
		if !ok {
			return "", false
		}
		value.WriteString(literal.Value)
	}
	return value.String(), true
}

func parseGeneratedSourceList(fields []string) (map[string]bool, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	names := make(map[string]bool)
	for len(fields) > 0 {
		condition, ok := strings.CutSuffix(fields[0], "?")
		if !ok || !component.MatchString(condition) || len(fields) < 4 || fields[1] != "(" {
			return nil, false
		}
		fields = fields[2:]
		for {
			if len(fields) < 2 {
				return nil, false
			}
			rawURL := fields[0]
			address, err := url.Parse(rawURL)
			if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil {
				return nil, false
			}
			fields = fields[1:]
			var name string
			if fields[0] == "->" {
				if len(fields) < 3 || !component.MatchString(fields[1]) {
					return nil, false
				}
				name = fields[1]
				fields = fields[2:]
			} else {
				// Match the renderer's unambiguous literal basename. Never
				// infer names from escaped, query-bearing or directory URLs.
				escaped := address.EscapedPath()
				name = path.Base(escaped)
				if address.Hostname() == "" || strings.ContainsAny(rawURL, "?#") ||
					strings.HasSuffix(escaped, "/") || !component.MatchString(name) {
					return nil, false
				}
			}
			names[name] = true
			if fields[0] == ")" {
				fields = fields[1:]
				break
			}
		}
	}
	return names, true
}
