// Package ir models Gentoo install operations, conditions and destination state.
package ir

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Statement interface {
	isInstallStmt()
	String(indent string) string
	Validate() error
	Equals(other Statement) bool
}

type State struct {
	Family StateFamily
	Value  string
}

func (s State) isInstallStmt() {}

func (s State) String(indent string) string {
	var sb strings.Builder
	sb.WriteString(indent)
	sb.WriteString(string(s.Family))
	if s.Value != "" {
		sb.WriteString(" ")
		sb.WriteString(shellWord(s.Value))
	}
	sb.WriteString("\n")
	return sb.String()
}

func (s State) Validate() error {
	if s.Family.Descriptor().Command == "" {
		return errors.New("state requires a recognized state family")
	}
	return nil
}

func (s State) Equals(other Statement) bool {
	o, ok := other.(State)
	return ok && s.Family == o.Family && s.Value == o.Value
}

type Action struct {
	Op            InstallOp
	Source        string
	Target        string
	Die           string
	RequiredState StateRequirement
}

func (a Action) isInstallStmt() {}

func (a Action) String(indent string) string {
	desc := a.Op.Descriptor()
	var sb strings.Builder
	sb.WriteString(indent)
	sb.WriteString(shellWord(desc.Command))
	sb.WriteString(" \"")
	sb.WriteString(escapeSource(a.Source))
	sb.WriteString("\"")

	if desc.TakesTwoArgs() && a.Target != "" {
		sb.WriteString(" \"")
		sb.WriteString(escapeDoubleQuoted(a.Target))
		sb.WriteString("\"")
	}

	if desc.AppendDie {
		dieMsg := a.Die
		if dieMsg == "" {
			if a.Target != "" {
				dieMsg = "Failed to install " + a.Target
			} else {
				dieMsg = "Failed to install " + a.Source
			}
		}
		sb.WriteString(" || die \"")
		sb.WriteString(escapeDoubleQuoted(dieMsg))
		sb.WriteString("\"")
	}
	sb.WriteString("\n")
	return sb.String()
}

func (a Action) Validate() error {
	desc, known := installOpDescriptors[a.Op]
	if !known {
		return errors.New("unknown install operation")
	}
	if a.Source == "" {
		return fmt.Errorf("%s requires a source argument", desc.Command)
	}
	if a.Op == OpDosym && a.Target == "" {
		return errors.New("dosym requires a destination")
	}
	if desc.IsRename && a.Target == "" {
		return fmt.Errorf("%s requires a destination", a.Op)
	}
	if desc.ArgMode == ArgModeSingle && a.Target != "" {
		return fmt.Errorf("%s does not accept a second argument", desc.Command)
	}
	if desc.StateFamily != StateFamilyNone {
		if a.RequiredState.Family != desc.StateFamily {
			return fmt.Errorf("%s requires state family %s, got %s", desc.Command, desc.StateFamily, a.RequiredState.Family)
		}
	} else {
		if a.RequiredState.Family != StateFamilyNone {
			return fmt.Errorf("%s does not use destination state, got family %s", desc.Command, a.RequiredState.Family)
		}
	}
	return nil
}

func (a Action) Equals(other Statement) bool {
	o, ok := other.(Action)
	return ok && a.Op == o.Op && a.Source == o.Source && a.Target == o.Target && a.Die == o.Die && a.RequiredState == o.RequiredState
}

type Raw struct {
	Content string
}

func (r Raw) isInstallStmt() {}

func (r Raw) String(indent string) string {
	if r.Content == "" {
		return ""
	}
	var sb strings.Builder
	for line := range strings.SplitSeq(r.Content, "\n") {
		if line != "" {
			sb.WriteString(indent)
			sb.WriteString(line)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func (r Raw) Validate() error { return nil }

func (r Raw) Equals(other Statement) bool {
	o, ok := other.(Raw)
	return ok && r.Content == o.Content
}

type Conditional struct {
	Expr Condition
	Body []Statement
}

func (c Conditional) isInstallStmt() {}

func (c Conditional) String(indent string) string {
	var sb strings.Builder
	sb.WriteString(indent)
	sb.WriteString("if ")
	if c.Expr != nil {
		sb.WriteString(c.Expr.Shell())
	}
	sb.WriteString("; then\n")
	childIndent := indent + "  "
	if strings.HasSuffix(indent, "\t") {
		childIndent = indent + "\t"
	}
	for _, stmt := range c.Body {
		sb.WriteString(stmt.String(childIndent))
	}
	sb.WriteString(indent)
	sb.WriteString("fi\n")
	return sb.String()
}

func (c Conditional) Validate() error {
	if err := validateCondition(c.Expr); err != nil {
		return err
	}
	for _, s := range c.Body {
		if s == nil {
			return errors.New("empty install statement")
		}
		if err := s.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (c Conditional) Equals(other Statement) bool {
	o, ok := other.(Conditional)
	if !ok {
		return false
	}
	if (c.Expr == nil) != (o.Expr == nil) {
		return false
	}
	if c.Expr != nil && !c.Expr.Equals(o.Expr) {
		return false
	}
	if len(c.Body) != len(o.Body) {
		return false
	}
	for i := range c.Body {
		if !c.Body[i].Equals(o.Body[i]) {
			return false
		}
	}
	return true
}

// InstallProgram is the install statement IR shared by lowering, reduction,
// validation, and ebuild rendering.
type InstallProgram struct {
	UniverseArchitectures []string
	Body                  []Statement
}

func (p *InstallProgram) String(indent string) string {
	if p == nil {
		return ""
	}
	return formatStmts(p.Body, indent)
}

// Reduce simplifies an install program to a fixed point while preserving its
// state requirements and architecture/USE conditions.
func (p *InstallProgram) Reduce() *InstallProgram {
	if p == nil {
		return nil
	}
	return (&installReducer{universe: p.UniverseArchitectures}).reduceFixedPoint(p)
}

// Shell operands are literal by default. FILESDIR expansion is reserved for
// auxiliary files gathered by the publisher.
func escapeSource(value string) string {
	if file, ok := strings.CutPrefix(value, "${FILESDIR}/"); ok {
		return "${FILESDIR}/" + escapeDoubleQuoted(file)
	}
	return escapeDoubleQuoted(value)
}

func escapeDoubleQuoted(value string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(value)
}

var wordRE = regexp.MustCompile(`^[a-zA-Z0-9_+/.:-]+$`)

func shellWord(value string) string {
	if wordRE.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

var flagRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_+@-]*$`)

// ValidFlag reports whether a bare flag can be used as a Gentoo USE atom.
func ValidFlag(flag string) bool {
	return flagRE.MatchString(flag)
}

func validateCondition(expr Condition) error {
	switch node := expr.(type) {
	case TrueExpr, FalseExpr:
		return nil
	case ArchExpr:
		if ValidFlag(node.Arch) {
			return nil
		}
	case UseExpr:
		if ValidFlag(node.Flag) {
			return nil
		}
	case NotExpr:
		return validateCondition(node.Expr)
	case AndExpr:
		for _, child := range node.Exprs {
			if err := validateCondition(child); err != nil {
				return err
			}
		}
		return nil
	case OrExpr:
		for _, child := range node.Exprs {
			if err := validateCondition(child); err != nil {
				return err
			}
		}
		return nil
	case nil:
		return errors.New("condition requires an expression")
	}
	return errors.New("invalid architecture or USE condition")
}
