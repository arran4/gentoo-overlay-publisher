package ir

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

type installReducer struct {
	universe []string
}

type installState map[StateFamily]string

func newInstallState() installState { return installState(InitialState()) }

func (s installState) Clone() installState {
	clone := installState{}
	maps.Copy(clone, s)
	return clone
}

func (s installState) Get(family StateFamily) (string, bool) {
	value, ok := s[family]
	return value, ok
}
func (s installState) Set(family StateFamily, value string) { s[family] = value }
func (s installState) Clear()                               { clear(s) }

func (s installState) Join(before, branch installState) {
	for family, value := range before {
		branchValue, ok := branch[family]
		if !ok || branchValue != value {
			delete(s, family)
		}
	}
	for family := range branch {
		if _, ok := before[family]; !ok {
			delete(s, family)
		}
	}
}

func (r *installReducer) reduceFixedPoint(plan *InstallProgram) *InstallProgram {
	current := plan
	const maxIterations = 100
	for range maxIterations {
		next := &InstallProgram{
			UniverseArchitectures: current.UniverseArchitectures,
			Body:                  r.reduceStatements(current.Body, newInstallState()),
		}
		if planEqual(current, next) {
			return next
		}
		current = next
	}
	return current
}

func (p *InstallProgram) Validate() error {
	if p == nil {
		return nil
	}
	for _, stmt := range p.Body {
		if stmt == nil {
			return errors.New("empty install statement")
		}
		if err := stmt.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func planEqual(a, b *InstallProgram) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if !slices.Equal(a.UniverseArchitectures, b.UniverseArchitectures) {
		return false
	}
	if len(a.Body) != len(b.Body) {
		return false
	}
	for i := range a.Body {
		if !a.Body[i].Equals(b.Body[i]) {
			return false
		}
	}
	return true
}

func (r *installReducer) reduceStatements(stmts []Statement, state installState) []Statement {
	var reduced []Statement

	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case Conditional:
			simplifiedExpr := simplifyExpr(s.Expr, r.universe)
			if simplifiedExpr == nil || simplifiedExpr.Equals(TrueExpr{}) {
				sBody := r.reduceStatements(s.Body, state)
				reduced = append(reduced, sBody...)
				continue
			}
			if simplifiedExpr.Equals(FalseExpr{}) {
				continue
			}
			s.Expr = simplifiedExpr

			stateBefore := state.Clone()
			branchState := stateBefore.Clone()
			reducedBody := r.reduceStatements(s.Body, branchState)
			if len(reducedBody) == 0 {
				continue
			}

			s.Body = reducedBody
			reduced = append(reduced, s)

			state.Join(stateBefore, branchState)

		case Raw:
			state.Clear()
			reduced = append(reduced, s)

		case State:
			if val, ok := state.Get(s.Family); ok && val == s.Value {
				continue // redundant with already tracked state
			}
			state.Set(s.Family, s.Value)
			reduced = append(reduced, s)

		case Action:
			if s.RequiredState.Family != StateFamilyNone {
				current, known := state.Get(s.RequiredState.Family)
				if !known || current != s.RequiredState.Value {
					reduced = append(reduced, State{
						Family: s.RequiredState.Family,
						Value:  s.RequiredState.Value,
					})
					state.Set(s.RequiredState.Family, s.RequiredState.Value)
				}
			}
			reduced = append(reduced, s)

		default:
			reduced = append(reduced, s)
		}
	}

	// Merge and factor sibling conditions
	reduced = r.mergeSiblingConditions(reduced)

	return reduced
}

func (r *installReducer) mergeSiblingConditions(stmts []Statement) []Statement {
	var result []Statement
	i := 0
	for i < len(stmts) {
		_, isCond := stmts[i].(Conditional)
		if !isCond {
			if raw, isRaw := stmts[i].(Raw); isRaw && raw.Content == "" {
				i++
				continue
			}
			result = append(result, stmts[i])
			i++
			continue
		}

		// Collect contiguous conditionStmts
		var conds []Conditional
		j := i
		for j < len(stmts) {
			c, ok := stmts[j].(Conditional)
			if !ok {
				break
			}
			conds = append(conds, c)
			j++
		}

		factored := r.factorConditions(conds)
		result = append(result, factored...)
		i = j
	}
	return result
}

func (r *installReducer) factorConditions(conds []Conditional) []Statement {
	if len(conds) == 0 {
		return nil
	}
	if len(conds) == 1 {
		return []Statement{conds[0]}
	}

	var result []Statement
	i := 0
	for i < len(conds) {
		bestJ := i
		var bestFactor Condition

		for j := len(conds) - 1; j > i; j-- {
			factors := findCommonFactors(conds[i : j+1])
			if len(factors) > 0 {
				bestJ = j
				bestFactor = selectBestFactor(factors)
				break
			}
		}

		if bestJ > i && bestFactor != nil {
			var innerBody []Statement
			for k := i; k <= bestJ; k++ {
				rem := removeTerm(conds[k].Expr, bestFactor)
				if rem == nil || rem.Equals(TrueExpr{}) {
					innerBody = append(innerBody, conds[k].Body...)
				} else {
					innerBody = append(innerBody, Conditional{
						Expr: rem,
						Body: conds[k].Body,
					})
				}
			}
			factoredCond := Conditional{
				Expr: bestFactor,
				Body: r.mergeSiblingConditions(innerBody),
			}
			result = append(result, factoredCond)
			i = bestJ + 1
		} else {
			result = append(result, conds[i])
			i++
		}
	}
	return result
}

func getTerms(expr Condition) []Condition {
	if expr == nil {
		return nil
	}
	if and, ok := expr.(AndExpr); ok {
		return and.Exprs
	}
	return []Condition{expr}
}

func findCommonFactors(slice []Conditional) []Condition {
	if len(slice) == 0 {
		return nil
	}
	common := getTerms(slice[0].Expr)
	for _, c := range slice[1:] {
		cTerms := getTerms(c.Expr)
		var nextCommon []Condition
		for _, f := range common {
			if slices.ContainsFunc(cTerms, func(ct Condition) bool {
				return f.Equals(ct)
			}) {
				nextCommon = append(nextCommon, f)
			}
		}
		common = nextCommon
		if len(common) == 0 {
			break
		}
	}
	return common
}

func selectBestFactor(factors []Condition) Condition {
	if len(factors) == 0 {
		return nil
	}
	slices.SortFunc(factors, func(a, b Condition) int {
		pA := factorPriority(a)
		pB := factorPriority(b)
		if pA != pB {
			return pA - pB
		}
		return strings.Compare(a.String(), b.String())
	})
	return factors[0]
}

func factorPriority(e Condition) int {
	switch e.(type) {
	case ArchExpr, OrExpr:
		return 1
	case UseExpr:
		return 2
	case NotExpr:
		return 3
	default:
		return 4
	}
}

func removeTerm(expr Condition, term Condition) Condition {
	if expr == nil || term == nil {
		return expr
	}
	if expr.Equals(term) {
		return TrueExpr{}
	}
	if and, ok := expr.(AndExpr); ok {
		var remaining []Condition
		for _, t := range and.Exprs {
			if !t.Equals(term) {
				remaining = append(remaining, t)
			}
		}
		if len(remaining) == 0 {
			return TrueExpr{}
		}
		if len(remaining) == 1 {
			return remaining[0]
		}
		return NewAndExpr(remaining...)
	}
	return expr
}

func formatStmts(stmts []Statement, indent string) string {
	var sb strings.Builder
	for _, stmt := range stmts {
		sb.WriteString(stmt.String(indent))
	}
	return strings.TrimRight(sb.String(), "\n")
}
