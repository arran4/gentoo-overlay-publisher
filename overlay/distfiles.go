package overlay

import (
	"bytes"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// distfileOwners completes the caller's per-file evidence only when every
// package ebuild has a recognized static source list. An eclass, an unknown
// top-level statement, or a dynamic source list can hide a retained reference.
func distfileOwners(snapshot Snapshot, directory, newName string, candidate []byte) map[string][]string {
	inferred := make(map[string][]string)
	sources, complete := generatedDistfiles(candidate)
	for name := range sources {
		inferred[name] = append(inferred[name], newName)
	}
	for filename, content := range snapshot.Files {
		if path.Dir(filename) != directory || !strings.HasSuffix(filename, ".ebuild") {
			continue
		}
		distfiles, ok := generatedDistfiles(content)
		if !ok {
			complete = false
			continue
		}
		for name := range distfiles {
			inferred[name] = append(inferred[name], path.Base(filename))
		}
	}

	owners := make(map[string][]string)
	maps.Copy(owners, snapshot.DistfileOwners)
	for name, references := range inferred {
		if complete || len(owners[name]) > 0 {
			owners[name] = append(slices.Clone(owners[name]), references...)
		}
	}
	return owners
}

func generatedDistfiles(content []byte) (map[string]bool, bool) {
	body, generated := splitGeneratedHeader(content)
	if !generated {
		return nil, false
	}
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
			if command.Name.Value != "src_install" {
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
			case "EAPI", "DESCRIPTION", "HOMEPAGE", "LICENSE", "SLOT", "KEYWORDS", "IUSE":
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
		if !ok || !component.MatchString(condition) || len(fields) < 6 || fields[1] != "(" {
			return nil, false
		}
		fields = fields[2:]
		for {
			if len(fields) < 4 || fields[1] != "->" || !component.MatchString(fields[2]) {
				return nil, false
			}
			address, err := url.Parse(fields[0])
			if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil {
				return nil, false
			}
			names[fields[2]] = true
			fields = fields[3:]
			if fields[0] == ")" {
				fields = fields[1:]
				break
			}
		}
	}
	return names, true
}
