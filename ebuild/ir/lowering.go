package ir

import (
	"slices"
	"strings"
)

type installData struct {
	Source   string
	Target   string
	Keywords []string
}

type installProgramBuilder struct {
	bindir        string
	architectures []string
	extraInstall  string
	automatic     map[string][]installData
	explicit      []installItemData
	directories   []string
	manpages      []string
	docs          []string
	statements    []Statement
}

func (b *installProgramBuilder) Build() *InstallProgram {
	b.addExtraInstall()
	b.addDirectories()
	b.addAutomaticBinaries()
	b.addExplicitInstalls()
	b.addManpages()
	b.addDocs()
	return &InstallProgram{UniverseArchitectures: b.architectures, Body: b.statements}
}

func (b *installProgramBuilder) addExtraInstall() {
	if b.extraInstall != "" {
		b.statements = append(b.statements, Raw{Content: b.extraInstall})
	}
}

func (b *installProgramBuilder) addDirectories() {
	for _, directory := range b.directories {
		b.statements = append(b.statements, Action{Op: OpDodir, Source: directory})
	}
}

func (b *installProgramBuilder) addAutomaticBinaries() {
	if len(b.automatic) == 0 {
		return
	}
	if b.bindir != "" {
		b.statements = append(b.statements, State{Family: StateFamilyExe, Value: b.bindir})
	}
	groups := b.automaticGroups()
	for _, group := range groups {
		body := make([]Statement, 0, len(group.installs))
		for _, install := range group.installs {
			body = append(body, automaticInstallStatement(install, b.bindir))
		}
		b.statements = append(b.statements, Conditional{Expr: newArchsAndUseExpr(group.architectures, nil), Body: body})
	}
}

type automaticInstallGroup struct {
	architectures []string
	installs      []installData
}

func (b *installProgramBuilder) automaticGroups() []automaticInstallGroup {
	byKey := map[string]*automaticInstallGroup{}
	for _, architecture := range b.architectures {
		installs := b.automatic[architecture]
		if len(installs) == 0 {
			continue
		}
		parts := make([]string, 0, len(installs))
		for _, install := range installs {
			parts = append(parts, install.Source+":"+install.Target)
		}
		key := strings.Join(parts, ";")
		if byKey[key] == nil {
			byKey[key] = &automaticInstallGroup{installs: installs}
		}
		byKey[key].architectures = append(byKey[key].architectures, architecture)
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	result := make([]automaticInstallGroup, 0, len(keys))
	for _, key := range keys {
		slices.Sort(byKey[key].architectures)
		result = append(result, *byKey[key])
	}
	return result
}

func automaticInstallStatement(install installData, bindir string) Action {
	rename := install.Source != install.Target && !strings.HasSuffix(install.Source, "/"+install.Target)
	if !rename {
		return Action{Op: OpDoexe, Source: install.Source, Die: "Failed to install binary", RequiredState: StateRequirement{Family: StateFamilyExe, Value: bindir}}
	}
	return Action{Op: OpNewexe, Source: install.Source, Target: install.Target, Die: "Failed to install " + install.Target, RequiredState: StateRequirement{Family: StateFamilyExe, Value: bindir}}
}

func (b *installProgramBuilder) addExplicitInstalls() {
	for _, install := range b.explicit {
		body := explicitInstallStatements(install)
		if len(install.Keywords) == 0 && len(install.Use) == 0 {
			b.statements = append(b.statements, body...)
			continue
		}
		b.statements = append(b.statements, Conditional{Expr: newArchsAndUseExpr(install.Keywords, install.Use), Body: body})
	}
}

func explicitInstallStatements(install installItemData) []Statement {
	var body []Statement
	if install.StateFamily != StateFamilyNone && install.Dir != "" {
		body = append(body, State{Family: install.StateFamily, Value: install.Dir})
	}
	rename := install.Source != install.Base && install.Section != "dosym"
	target := ""
	if install.Section == "dosym" {
		target = install.Target
	} else if rename {
		target = install.Base
	}
	return append(body, Action{
		Op: resolveInstallOp(install.Section, rename), Source: install.Source, Target: target,
		Die:           "Failed to install " + install.Source,
		RequiredState: StateRequirement{Family: install.StateFamily, Value: install.Dir},
	})
}

func (b *installProgramBuilder) addManpages() {
	for _, manpage := range b.manpages {
		b.statements = append(b.statements, Action{Op: OpDoman, Source: manpage, RequiredState: StateRequirement{Family: StateFamilyNone}})
	}
}

func (b *installProgramBuilder) addDocs() {
	for _, doc := range b.docs {
		b.statements = append(b.statements, Action{Op: OpDodoc, Source: doc, RequiredState: StateRequirement{Family: StateFamilyDoc}})
	}
}
