package ir

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConditionExprPrecedenceShellAndString(t *testing.T) {
	a := UseExpr{Flag: "a"}
	b := UseExpr{Flag: "b"}
	c := UseExpr{Flag: "c"}
	d := UseExpr{Flag: "d"}

	testCases := []struct {
		name     string
		expr     Condition
		expected string
		shell    string
	}{
		{
			name:     "atomic Arch",
			expr:     ArchExpr{Arch: "amd64"},
			expected: "Arch(amd64)",
			shell:    "use amd64",
		},
		{
			name:     "atomic Use",
			expr:     UseExpr{Flag: "extended"},
			expected: "Use(extended)",
			shell:    "use extended",
		},
		{
			name:     "NOT atomic",
			expr:     NewNotExpr(UseExpr{Flag: "extended"}),
			expected: "NOT(Use(extended))",
			shell:    "! use extended",
		},
		{
			name:     "AND(A, OR(B, C))",
			expr:     NewAndExpr(a, NewOrExpr(b, c)),
			expected: "AND(OR(Use(b), Use(c)), Use(a))",
			shell:    "{ use b || use c; } && use a",
		},
		{
			name:     "AND(A, OR(B, C)) direct struct",
			expr:     AndExpr{Exprs: []Condition{a, OrExpr{Exprs: []Condition{b, c}}}},
			expected: "AND(Use(a), OR(Use(b), Use(c)))",
			shell:    "use a && { use b || use c; }",
		},
		{
			name:     "OR(A, AND(B, C))",
			expr:     OrExpr{Exprs: []Condition{a, AndExpr{Exprs: []Condition{b, c}}}},
			expected: "OR(Use(a), AND(Use(b), Use(c)))",
			shell:    "use a || { use b && use c; }",
		},
		{
			name:     "NOT(AND(A, B))",
			expr:     NotExpr{Expr: AndExpr{Exprs: []Condition{a, b}}},
			expected: "NOT(AND(Use(a), Use(b)))",
			shell:    "! { use a && use b; }",
		},
		{
			name:     "NOT(OR(A, B))",
			expr:     NotExpr{Expr: OrExpr{Exprs: []Condition{a, b}}},
			expected: "NOT(OR(Use(a), Use(b)))",
			shell:    "! { use a || use b; }",
		},
		{
			name:     "AND(A, NOT(OR(B, C)))",
			expr:     AndExpr{Exprs: []Condition{a, NotExpr{Expr: OrExpr{Exprs: []Condition{b, c}}}}},
			expected: "AND(Use(a), NOT(OR(Use(b), Use(c))))",
			shell:    "use a && ! { use b || use c; }",
		},
		{
			name: "nested combinations several levels deep",
			expr: AndExpr{
				Exprs: []Condition{
					a,
					OrExpr{
						Exprs: []Condition{
							b,
							AndExpr{
								Exprs: []Condition{c, d},
							},
						},
					},
				},
			},
			expected: "AND(Use(a), OR(Use(b), AND(Use(c), Use(d))))",
			shell:    "use a && { use b || { use c && use d; }; }",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.expr.String())
			require.Equal(t, tc.shell, tc.expr.Shell())
		})
	}
}

func TestConditionExprAlgebra(t *testing.T) {
	t.Run("double negation", func(t *testing.T) {
		inner := UseExpr{Flag: "foo"}
		not := NewNotExpr(inner)
		require.Equal(t, "NOT(Use(foo))", not.String())
		notNot := NewNotExpr(not)
		require.Equal(t, "Use(foo)", notNot.String())
		require.True(t, inner.Equals(notNot))
	})

	t.Run("double NOT involving True and False", func(t *testing.T) {
		tr := TrueExpr{}
		fa := FalseExpr{}

		require.Equal(t, fa, NewNotExpr(tr))
		require.Equal(t, tr, NewNotExpr(NewNotExpr(tr)))
		require.Equal(t, tr, NewNotExpr(fa))
		require.Equal(t, fa, NewNotExpr(NewNotExpr(fa)))
	})

	t.Run("Boolean constant identities", func(t *testing.T) {
		x := UseExpr{Flag: "x"}

		// NOT(True) -> False, NOT(False) -> True
		require.Equal(t, FalseExpr{}, NewNotExpr(TrueExpr{}))
		require.Equal(t, TrueExpr{}, NewNotExpr(FalseExpr{}))

		// AND(True, X) -> X, AND(False, X) -> False
		require.Equal(t, x, NewAndExpr(TrueExpr{}, x))
		require.Equal(t, FalseExpr{}, NewAndExpr(FalseExpr{}, x))

		// OR(True, X) -> True, OR(False, X) -> X
		require.Equal(t, TrueExpr{}, NewOrExpr(TrueExpr{}, x))
		require.Equal(t, x, NewOrExpr(FalseExpr{}, x))
	})

	t.Run("nested True/False several levels deep", func(t *testing.T) {
		foo := UseExpr{Flag: "foo"}

		// AND(True, OR(False, AND(True, Use(foo)))) -> Use(foo)
		nested1 := NewAndExpr(TrueExpr{}, NewOrExpr(FalseExpr{}, NewAndExpr(TrueExpr{}, foo)))
		require.Equal(t, foo, nested1)

		// OR(False, AND(True, True)) -> True
		nested2 := NewOrExpr(FalseExpr{}, NewAndExpr(TrueExpr{}, TrueExpr{}))
		require.Equal(t, TrueExpr{}, nested2)

		// NOT(AND(True, NOT(False))) -> False
		nested3 := NewNotExpr(NewAndExpr(TrueExpr{}, NewNotExpr(FalseExpr{})))
		require.Equal(t, FalseExpr{}, nested3)

		// AND(Use(a), OR(True, AND(False, Use(b)))) -> Use(a)
		a := UseExpr{Flag: "a"}
		b := UseExpr{Flag: "b"}
		nested4 := NewAndExpr(a, NewOrExpr(TrueExpr{}, NewAndExpr(FalseExpr{}, b)))
		require.Equal(t, a, nested4)
	})

	t.Run("AND flattening and deduplication", func(t *testing.T) {
		a := ArchExpr{Arch: "amd64"}
		b := UseExpr{Flag: "extended"}
		c := UseExpr{Flag: "foo"}

		and1 := NewAndExpr(a, b)
		and2 := NewAndExpr(and1, c, a) // flattened & deduplicated
		require.Equal(t, "AND(Arch(amd64), Use(extended), Use(foo))", and2.String())
	})

	t.Run("OR flattening and deduplication", func(t *testing.T) {
		a := ArchExpr{Arch: "amd64"}
		b := ArchExpr{Arch: "arm64"}

		or1 := NewOrExpr(a, b)
		or2 := NewOrExpr(or1, a)
		require.Equal(t, "OR(Arch(amd64), Arch(arm64))", or2.String())
	})

	t.Run("Single element simplification", func(t *testing.T) {
		a := ArchExpr{Arch: "amd64"}
		require.Equal(t, a, NewAndExpr(a))
		require.Equal(t, a, NewOrExpr(a))
		require.Nil(t, NewAndExpr())
		require.Nil(t, NewOrExpr())
		require.Nil(t, NewNotExpr(nil))
	})
}

func TestUniversalArchSimplification(t *testing.T) {
	universe := []string{"amd64", "arm64"}

	t.Run("Universal Arch at root yields True", func(t *testing.T) {
		or := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		require.True(t, isUniversalArchExpr(or, universe))
		require.Equal(t, TrueExpr{}, simplifyExpr(or, universe))
	})

	t.Run("Single-arch universe yields True", func(t *testing.T) {
		singleUniverse := []string{"amd64"}
		arch := ArchExpr{Arch: "amd64"}
		require.True(t, isUniversalArchExpr(arch, singleUniverse))
		require.Equal(t, TrueExpr{}, simplifyExpr(arch, singleUniverse))
	})

	t.Run("Partial arch set is not universal", func(t *testing.T) {
		arch := ArchExpr{Arch: "amd64"}
		require.False(t, isUniversalArchExpr(arch, universe))
		require.Equal(t, arch, simplifyExpr(arch, universe))
	})

	t.Run("NOT(universal architecture) simplifies to False", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		notUniv := NewNotExpr(univ)
		simplified := simplifyExpr(notUniv, universe)
		require.Equal(t, FalseExpr{}, simplified)
	})

	t.Run("AND(NOT(universal architecture), Use(foo)) simplifies to False", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		notUniv := NewNotExpr(univ)
		foo := UseExpr{Flag: "foo"}
		and := NewAndExpr(notUniv, foo)
		simplified := simplifyExpr(and, universe)
		require.Equal(t, FalseExpr{}, simplified)
	})

	t.Run("OR(NOT(universal architecture), Use(foo)) simplifies to Use(foo)", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		notUniv := NewNotExpr(univ)
		foo := UseExpr{Flag: "foo"}
		or := NewOrExpr(notUniv, foo)
		simplified := simplifyExpr(or, universe)
		require.Equal(t, foo, simplified)
	})

	t.Run("AND(UniversalArch, Use(foo)) simplifies to Use(foo)", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		foo := UseExpr{Flag: "foo"}
		and := NewAndExpr(univ, foo)
		simplified := simplifyExpr(and, universe)
		require.Equal(t, foo, simplified)
	})

	t.Run("OR(UniversalArch, Use(foo)) simplifies to True", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		foo := UseExpr{Flag: "foo"}
		or := NewOrExpr(univ, foo)
		simplified := simplifyExpr(or, universe)
		require.Equal(t, TrueExpr{}, simplified)
	})

	t.Run("nested AND containing UniversalArch", func(t *testing.T) {
		univ := NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})
		foo := UseExpr{Flag: "foo"}
		bar := UseExpr{Flag: "bar"}
		nested := NewAndExpr(foo, NewAndExpr(univ, bar))
		simplified := simplifyExpr(nested, universe)
		require.Equal(t, NewAndExpr(foo, bar), simplified)
	})

	t.Run("reducer unwraps universal arch condition block (True)", func(t *testing.T) {
		plan := &InstallProgram{
			UniverseArchitectures: universe,
			Body: []Statement{
				Conditional{
					Expr: NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"}),
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app"},
					},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		require.IsType(t, Action{}, reduced.Body[0])
		require.Equal(t, "doexe \"app\" || die \"Failed to install app\"\n", reduced.Body[0].String(""))
	})

	t.Run("reducer removes negated universal arch condition block (False)", func(t *testing.T) {
		plan := &InstallProgram{
			UniverseArchitectures: universe,
			Body: []Statement{
				Conditional{
					Expr: NewNotExpr(NewOrExpr(ArchExpr{Arch: "amd64"}, ArchExpr{Arch: "arm64"})),
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app"},
					},
				},
			},
		}
		reduced := plan.Reduce()
		require.Empty(t, reduced.Body)
	})

	t.Run("reducer retains partial arch condition block", func(t *testing.T) {
		plan := &InstallProgram{
			UniverseArchitectures: universe,
			Body: []Statement{
				Conditional{
					Expr: ArchExpr{Arch: "amd64"},
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app"},
					},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		require.IsType(t, Conditional{}, reduced.Body[0])
	})
}

func TestSemanticInstallOperations(t *testing.T) {
	testCases := []struct {
		name     string
		stmt     Action
		expected string
	}{
		{
			name:     "doexe",
			stmt:     Action{Op: OpDoexe, Source: "prog", RequiredState: StateRequirement{Family: StateFamilyExe}},
			expected: "doexe \"prog\" || die \"Failed to install prog\"\n",
		},
		{
			name:     "newexe",
			stmt:     Action{Op: OpNewexe, Source: "prog_x86", Target: "prog", Die: "Failed to install prog", RequiredState: StateRequirement{Family: StateFamilyExe}},
			expected: "newexe \"prog_x86\" \"prog\" || die \"Failed to install prog\"\n",
		},
		{
			name:     "doins",
			stmt:     Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}},
			expected: "doins \"config.yaml\" || die \"Failed to install config.yaml\"\n",
		},
		{
			name:     "newins",
			stmt:     Action{Op: OpNewins, Source: "config.example", Target: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}},
			expected: "newins \"config.example\" \"config.yaml\" || die \"Failed to install config.yaml\"\n",
		},
		{
			name:     "dobin",
			stmt:     Action{Op: OpDobin, Source: "bin/cli", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			expected: "dobin \"bin/cli\" || die \"Failed to install bin/cli\"\n",
		},
		{
			name:     "newbin",
			stmt:     Action{Op: OpNewbin, Source: "bin/cli_v2", Target: "cli", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			expected: "newbin \"bin/cli_v2\" \"cli\" || die \"Failed to install cli\"\n",
		},
		{
			name:     "dosbin",
			stmt:     Action{Op: OpDosbin, Source: "sbin/daemon", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			expected: "dosbin \"sbin/daemon\" || die \"Failed to install sbin/daemon\"\n",
		},
		{
			name:     "newsbin",
			stmt:     Action{Op: OpNewsbin, Source: "sbin/daemon_v2", Target: "daemon", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			expected: "newsbin \"sbin/daemon_v2\" \"daemon\" || die \"Failed to install daemon\"\n",
		},
		{
			name:     "doconfd",
			stmt:     Action{Op: OpDoconfd, Source: "foo.confd", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "doconfd \"foo.confd\" || die \"Failed to install foo.confd\"\n",
		},
		{
			name:     "newconfd",
			stmt:     Action{Op: OpNewconfd, Source: "foo.confd", Target: "foo", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "newconfd \"foo.confd\" \"foo\" || die \"Failed to install foo\"\n",
		},
		{
			name:     "doenvd",
			stmt:     Action{Op: OpDoenvd, Source: "99foo", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "doenvd \"99foo\" || die \"Failed to install 99foo\"\n",
		},
		{
			name:     "newenvd",
			stmt:     Action{Op: OpNewenvd, Source: "99foo", Target: "99foo_renamed", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "newenvd \"99foo\" \"99foo_renamed\" || die \"Failed to install 99foo_renamed\"\n",
		},
		{
			name:     "doheader",
			stmt:     Action{Op: OpDoheader, Source: "foo.h", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "doheader \"foo.h\" || die \"Failed to install foo.h\"\n",
		},
		{
			name:     "newheader",
			stmt:     Action{Op: OpNewheader, Source: "foo_impl.h", Target: "foo.h", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "newheader \"foo_impl.h\" \"foo.h\" || die \"Failed to install foo.h\"\n",
		},
		{
			name:     "doinitd",
			stmt:     Action{Op: OpDoinitd, Source: "foo.initd", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "doinitd \"foo.initd\" || die \"Failed to install foo.initd\"\n",
		},
		{
			name:     "newinitd",
			stmt:     Action{Op: OpNewinitd, Source: "foo.initd", Target: "foo", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "newinitd \"foo.initd\" \"foo\" || die \"Failed to install foo\"\n",
		},
		{
			name:     "systemd_dounit",
			stmt:     Action{Op: OpSystemdDounit, Source: "foo.service", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "systemd_dounit \"foo.service\" || die \"Failed to install foo.service\"\n",
		},
		{
			name:     "systemd_newunit argument shape",
			stmt:     Action{Op: OpSystemdNewunit, Source: "foo.service", Target: "bar.service", Die: "Failed to install unit", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "systemd_newunit \"foo.service\" \"bar.service\" || die \"Failed to install unit\"\n",
		},
		{
			name:     "dosym",
			stmt:     Action{Op: OpDosym, Source: "target", Target: "linkpath", Die: "Failed to create symlink", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "dosym \"target\" \"linkpath\" || die \"Failed to create symlink\"\n",
		},
		{
			name:     "dodoc",
			stmt:     Action{Op: OpDodoc, Source: "README.md", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}},
			expected: "dodoc \"README.md\"\n",
		},
		{
			name:     "newdoc",
			stmt:     Action{Op: OpNewdoc, Source: "README.txt", Target: "README", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}},
			expected: "newdoc \"README.txt\" \"README\"\n",
		},
		{
			name:     "doman",
			stmt:     Action{Op: OpDoman, Source: "foo.1", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "doman \"foo.1\"\n",
		},
		{
			name:     "newman",
			stmt:     Action{Op: OpNewman, Source: "foo_man.1", Target: "foo.1", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "newman \"foo_man.1\" \"foo.1\"\n",
		},
		{
			name:     "dodir",
			stmt:     Action{Op: OpDodir, Source: "/var/lib/myapp", RequiredState: StateRequirement{Family: StateFamilyNone}},
			expected: "dodir \"/var/lib/myapp\"\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.stmt.String(""))
			require.NoError(t, tc.stmt.Validate())
		})
	}
}

func TestDestinationStateModeling(t *testing.T) {
	t.Run("same state repeated is deduplicated", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				Action{Op: OpDoexe, Source: "app1", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				Action{Op: OpDoexe, Source: "app2", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/usr/bin"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "app1", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoexe, Source: "app2", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}}, reduced.Body[2])
	})

	t.Run("state change is retained", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				Action{Op: OpDoexe, Source: "app1", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Action{Op: OpDoexe, Source: "app2", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
	})

	t.Run("first required setter is retained when no initial state", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 2)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/opt/bin"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}}, reduced.Body[1])
	})

	t.Run("default initial state is suppressed at plan start", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyBin, Value: "/usr"},
				Action{Op: OpDobin, Source: "bin1", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
				State{Family: StateFamilyDoc, Value: ""},
				Action{Op: OpDodoc, Source: "README.md", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 2)
		require.Equal(t, Action{Op: OpDobin, Source: "bin1", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDodoc, Source: "README.md", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}}, reduced.Body[1])
	})

	t.Run("consecutive identical setters are deduplicated", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 2)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/opt/bin"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}}, reduced.Body[1])
	})

	t.Run("conditional dataflow restores required state outside branch", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/a"},
				Action{Op: OpDoexe, Source: "a", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/a"}},
				Conditional{
					Expr: UseExpr{Flag: "x"},
					Body: []Statement{
						State{Family: StateFamilyExe, Value: "/b"},
						Action{Op: OpDoexe, Source: "x", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/b"}},
					},
				},
				State{Family: StateFamilyExe, Value: "/a"},
				Action{Op: OpDoexe, Source: "y", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/a"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 5)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/a"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "a", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/a"}}, reduced.Body[1])
		require.IsType(t, Conditional{}, reduced.Body[2])
		require.Equal(t, State{Family: StateFamilyExe, Value: "/a"}, reduced.Body[3])
		require.Equal(t, Action{Op: OpDoexe, Source: "y", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/a"}}, reduced.Body[4])
	})

	t.Run("insinto retention and deduplication", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyIns, Value: "/etc/myapp"},
				Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/myapp"}},
				State{Family: StateFamilyIns, Value: "/etc/myapp"},
				Action{Op: OpDoins, Source: "extra.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/myapp"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, State{Family: StateFamilyIns, Value: "/etc/myapp"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/myapp"}}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoins, Source: "extra.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/myapp"}}, reduced.Body[2])
	})

	t.Run("into and docinto retention and deduplication", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyBin, Value: "/usr/local"},
				Action{Op: OpDobin, Source: "tool1", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}},
				State{Family: StateFamilyBin, Value: "/usr/local"},
				Action{Op: OpDobin, Source: "tool2", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}},
				State{Family: StateFamilyDoc, Value: "html"},
				Action{Op: OpDodoc, Source: "index.html", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"}},
				State{Family: StateFamilyDoc, Value: "html"},
				Action{Op: OpDodoc, Source: "style.css", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 6)
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr/local"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDobin, Source: "tool1", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDobin, Source: "tool2", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}}, reduced.Body[2])
		require.Equal(t, State{Family: StateFamilyDoc, Value: "html"}, reduced.Body[3])
		require.Equal(t, Action{Op: OpDodoc, Source: "index.html", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"}}, reduced.Body[4])
		require.Equal(t, Action{Op: OpDodoc, Source: "style.css", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"}}, reduced.Body[5])
	})

	t.Run("state inside conditional is local and does not eliminate required state outside", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: UseExpr{Flag: "custom"},
					Body: []Statement{
						State{Family: StateFamilyExe, Value: "/opt/bin"},
						Action{Op: OpDoexe, Source: "app_custom", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
					},
				},
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Action{Op: OpDoexe, Source: "app_main", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.IsType(t, Conditional{}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyExe, Value: "/opt/bin"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoexe, Source: "app_main", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}}, reduced.Body[2])
	})

	t.Run("state families are independent (exeinto vs insinto vs into)", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				State{Family: StateFamilyIns, Value: "/etc/myapp"},
				State{Family: StateFamilyBin, Value: "/usr/local"},
				Action{Op: OpDoexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
				Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/myapp"}},
				Action{Op: OpDobin, Source: "tool", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 6)
	})
}

func TestStateFamilyDescriptor(t *testing.T) {
	testCases := []struct {
		family                  StateFamily
		expectedCommand         string
		expectedHasKnownInitial bool
		expectedDefaultState    string
		expectedRequiresInit    bool
	}{
		{
			family:                  StateFamilyExe,
			expectedCommand:         "exeinto",
			expectedHasKnownInitial: false,
			expectedDefaultState:    "",
			expectedRequiresInit:    true,
		},
		{
			family:                  StateFamilyIns,
			expectedCommand:         "insinto",
			expectedHasKnownInitial: true,
			expectedDefaultState:    "/",
			expectedRequiresInit:    false,
		},
		{
			family:                  StateFamilyBin,
			expectedCommand:         "into",
			expectedHasKnownInitial: true,
			expectedDefaultState:    "/usr",
			expectedRequiresInit:    false,
		},
		{
			family:                  StateFamilyDoc,
			expectedCommand:         "docinto",
			expectedHasKnownInitial: true,
			expectedDefaultState:    "",
			expectedRequiresInit:    false,
		},
		{
			family:                  StateFamilyNone,
			expectedCommand:         "",
			expectedHasKnownInitial: false,
			expectedDefaultState:    "",
			expectedRequiresInit:    false,
		},
	}

	for _, tc := range testCases {
		t.Run(string(tc.family), func(t *testing.T) {
			desc := tc.family.Descriptor()
			require.Equal(t, tc.expectedCommand, desc.Command)
			require.Equal(t, tc.expectedHasKnownInitial, desc.HasKnownInitialState)
			require.Equal(t, tc.expectedDefaultState, desc.DefaultState)
			require.Equal(t, tc.expectedRequiresInit, desc.RequiresStateInitialization)
		})
	}

	t.Run("InitialState map", func(t *testing.T) {
		initial := InitialState()
		require.Equal(t, "/usr", initial[StateFamilyBin])
		require.Empty(t, initial[StateFamilyDoc])
		require.Equal(t, "/", initial[StateFamilyIns])
		_, hasExe := initial[StateFamilyExe]
		require.False(t, hasExe)
	})
}

func TestOpDescriptors(t *testing.T) {
	testCases := []struct {
		op                      InstallOp
		expectedCommand         string
		expectedArgMode         ArgMode
		expectedSupportsRename  bool
		expectedRenameOp        InstallOp
		expectedIsRename        bool
		expectedStateFamily     StateFamily
		expectedRequiresInit    bool
		expectedDefaultState    string
		expectedHasKnownInitial bool
		expectedDestMode        DestinationMode
		expectedFixedDir        string
		expectedValidFixedDirs  []string
		expectedAppendDie       bool
	}{
		{
			op:                     OpDoexe,
			expectedCommand:        "doexe",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewexe,
			expectedStateFamily:    StateFamilyExe,
			expectedRequiresInit:   true,
			expectedDestMode:       DestinationModeExe,
			expectedAppendDie:      true,
		},
		{
			op:                   OpNewexe,
			expectedCommand:      "newexe",
			expectedArgMode:      ArgModeRename,
			expectedIsRename:     true,
			expectedStateFamily:  StateFamilyExe,
			expectedRequiresInit: true,
			expectedDestMode:     DestinationModeExe,
			expectedAppendDie:    true,
		},
		{
			op:                      OpDobin,
			expectedCommand:         "dobin",
			expectedArgMode:         ArgModeSingle,
			expectedSupportsRename:  true,
			expectedRenameOp:        OpNewbin,
			expectedStateFamily:     StateFamilyBin,
			expectedDefaultState:    "/usr",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIntoBin,
			expectedAppendDie:       true,
		},
		{
			op:                      OpNewbin,
			expectedCommand:         "newbin",
			expectedArgMode:         ArgModeRename,
			expectedIsRename:        true,
			expectedStateFamily:     StateFamilyBin,
			expectedDefaultState:    "/usr",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIntoBin,
			expectedAppendDie:       true,
		},
		{
			op:                      OpDosbin,
			expectedCommand:         "dosbin",
			expectedArgMode:         ArgModeSingle,
			expectedSupportsRename:  true,
			expectedRenameOp:        OpNewsbin,
			expectedStateFamily:     StateFamilyBin,
			expectedDefaultState:    "/usr",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIntoSbin,
			expectedAppendDie:       true,
		},
		{
			op:                      OpNewsbin,
			expectedCommand:         "newsbin",
			expectedArgMode:         ArgModeRename,
			expectedIsRename:        true,
			expectedStateFamily:     StateFamilyBin,
			expectedDefaultState:    "/usr",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIntoSbin,
			expectedAppendDie:       true,
		},
		{
			op:                      OpDoins,
			expectedCommand:         "doins",
			expectedArgMode:         ArgModeSingle,
			expectedSupportsRename:  true,
			expectedRenameOp:        OpNewins,
			expectedStateFamily:     StateFamilyIns,
			expectedRequiresInit:    false,
			expectedDefaultState:    "/",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIns,
			expectedAppendDie:       true,
		},
		{
			op:                      OpNewins,
			expectedCommand:         "newins",
			expectedArgMode:         ArgModeRename,
			expectedIsRename:        true,
			expectedStateFamily:     StateFamilyIns,
			expectedRequiresInit:    false,
			expectedDefaultState:    "/",
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeIns,
			expectedAppendDie:       true,
		},
		{
			op:                     OpDoconfd,
			expectedCommand:        "doconfd",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewconfd,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/conf.d",
			expectedValidFixedDirs: []string{"/etc/conf.d", "etc/conf.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpNewconfd,
			expectedCommand:        "newconfd",
			expectedArgMode:        ArgModeRename,
			expectedIsRename:       true,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/conf.d",
			expectedValidFixedDirs: []string{"/etc/conf.d", "etc/conf.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpDoenvd,
			expectedCommand:        "doenvd",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewenvd,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/env.d",
			expectedValidFixedDirs: []string{"/etc/env.d", "etc/env.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpNewenvd,
			expectedCommand:        "newenvd",
			expectedArgMode:        ArgModeRename,
			expectedIsRename:       true,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/env.d",
			expectedValidFixedDirs: []string{"/etc/env.d", "etc/env.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpDoheader,
			expectedCommand:        "doheader",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewheader,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/usr/include",
			expectedValidFixedDirs: []string{"/usr/include", "usr/include"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpNewheader,
			expectedCommand:        "newheader",
			expectedArgMode:        ArgModeRename,
			expectedIsRename:       true,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/usr/include",
			expectedValidFixedDirs: []string{"/usr/include", "usr/include"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpDoinitd,
			expectedCommand:        "doinitd",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewinitd,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/init.d",
			expectedValidFixedDirs: []string{"/etc/init.d", "etc/init.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpNewinitd,
			expectedCommand:        "newinitd",
			expectedArgMode:        ArgModeRename,
			expectedIsRename:       true,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/etc/init.d",
			expectedValidFixedDirs: []string{"/etc/init.d", "etc/init.d"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpSystemdDounit,
			expectedCommand:        "systemd_dounit",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpSystemdNewunit,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/usr/lib/systemd/system",
			expectedValidFixedDirs: []string{"/usr/lib/systemd/system", "usr/lib/systemd/system"},
			expectedAppendDie:      true,
		},
		{
			op:                     OpSystemdNewunit,
			expectedCommand:        "systemd_newunit",
			expectedArgMode:        ArgModeRename,
			expectedIsRename:       true,
			expectedDestMode:       DestinationModeFixed,
			expectedFixedDir:       "/usr/lib/systemd/system",
			expectedValidFixedDirs: []string{"/usr/lib/systemd/system", "usr/lib/systemd/system"},
			expectedAppendDie:      true,
		},
		{
			op:                OpDosym,
			expectedCommand:   "dosym",
			expectedArgMode:   ArgModeTwoArgs,
			expectedDestMode:  DestinationModeSymlink,
			expectedAppendDie: true,
		},
		{
			op:                      OpDodoc,
			expectedCommand:         "dodoc",
			expectedArgMode:         ArgModeSingle,
			expectedSupportsRename:  true,
			expectedRenameOp:        OpNewdoc,
			expectedStateFamily:     StateFamilyDoc,
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeDoc,
			expectedAppendDie:       false,
		},
		{
			op:                      OpNewdoc,
			expectedCommand:         "newdoc",
			expectedArgMode:         ArgModeRename,
			expectedIsRename:        true,
			expectedStateFamily:     StateFamilyDoc,
			expectedHasKnownInitial: true,
			expectedDestMode:        DestinationModeDoc,
			expectedAppendDie:       false,
		},
		{
			op:                     OpDoman,
			expectedCommand:        "doman",
			expectedArgMode:        ArgModeSingle,
			expectedSupportsRename: true,
			expectedRenameOp:       OpNewman,
			expectedDestMode:       DestinationModeMan,
			expectedAppendDie:      false,
		},
		{
			op:                OpNewman,
			expectedCommand:   "newman",
			expectedArgMode:   ArgModeRename,
			expectedIsRename:  true,
			expectedDestMode:  DestinationModeMan,
			expectedAppendDie: false,
		},
		{
			op:                OpDodir,
			expectedCommand:   "dodir",
			expectedArgMode:   ArgModeSingle,
			expectedDestMode:  DestinationModeDir,
			expectedAppendDie: false,
		},
	}

	require.Len(t, testCases, len(allInstallOps))

	for _, tc := range testCases {
		t.Run(string(tc.op), func(t *testing.T) {
			desc := tc.op.Descriptor()
			require.Equal(t, tc.expectedCommand, desc.Command)
			require.Equal(t, tc.expectedArgMode, desc.ArgMode)
			require.Equal(t, tc.expectedSupportsRename, desc.SupportsRename)
			require.Equal(t, tc.expectedRenameOp, desc.RenameOp)
			require.Equal(t, tc.expectedIsRename, desc.IsRename)
			require.Equal(t, tc.expectedStateFamily, desc.StateFamily)
			require.Equal(t, tc.expectedRequiresInit, desc.RequiresStateInitialization)
			require.Equal(t, tc.expectedDefaultState, desc.DefaultState)
			require.Equal(t, tc.expectedHasKnownInitial, desc.HasKnownInitialState)
			require.Equal(t, tc.expectedDestMode, desc.DestinationMode)
			if tc.expectedFixedDir != "" {
				require.Equal(t, tc.expectedFixedDir, desc.FixedDir)
				require.Equal(t, tc.expectedValidFixedDirs, desc.ValidFixedDirs)
			}
			require.Equal(t, tc.expectedAppendDie, desc.AppendDie)
		})
	}
}

func TestStateResetAndRestoration(t *testing.T) {
	t.Run("custom dobin -> default dobin", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDobin,
					Source:        "custom",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"},
				},
				Action{
					Op:            OpDobin,
					Source:        "normal",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr/local"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDobin, Source: "custom", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDobin, Source: "normal", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[3])
	})

	t.Run("custom dobin -> default dosbin", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDobin,
					Source:        "custom",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"},
				},
				Action{
					Op:            OpDosbin,
					Source:        "normal",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr/local"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDobin, Source: "custom", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr/local"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDosbin, Source: "normal", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[3])
	})

	t.Run("custom dosbin -> default dobin", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDosbin,
					Source:        "custom",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/opt/foo"},
				},
				Action{
					Op:            OpDobin,
					Source:        "normal",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyBin, Value: "/opt/foo"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDosbin, Source: "custom", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/opt/foo"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDobin, Source: "normal", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[3])
	})

	t.Run("custom dosbin -> default dosbin", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDosbin,
					Source:        "custom",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/opt/foo"},
				},
				Action{
					Op:            OpDosbin,
					Source:        "normal",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyBin, Value: "/opt/foo"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDosbin, Source: "custom", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/opt/foo"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDosbin, Source: "normal", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[3])
	})

	t.Run("custom insinto -> default doins", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoins,
					Source:        "custom.conf",
					RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/foo"},
				},
				Action{
					Op:            OpDoins,
					Source:        "normal.yaml",
					RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyIns, Value: "/etc/foo"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoins, Source: "custom.conf", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/foo"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyIns, Value: "/"}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDoins, Source: "normal.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}}, reduced.Body[3])
	})

	t.Run("custom docinto -> default dodoc", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDodoc,
					Source:        "manual.html",
					RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"},
				},
				Action{
					Op:            OpDodoc,
					Source:        "README.md",
					RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyDoc, Value: "html"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDodoc, Source: "manual.html", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "html"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyDoc, Value: ""}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDodoc, Source: "README.md", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}}, reduced.Body[3])
	})

	t.Run("first doexe path must explicitly execute exeinto", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoexe,
					Source:        "prog",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 2)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/usr/bin"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "prog", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}}, reduced.Body[1])
	})

	t.Run("initial default doins does not emit insinto", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoins,
					Source:        "config.yaml",
					RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		require.Equal(t, Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}}, reduced.Body[0])
	})

	t.Run("branch divergence still restores insinto / where required", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: UseExpr{Flag: "custom"},
					Body: []Statement{
						Action{
							Op:            OpDoins,
							Source:        "custom.conf",
							RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/etc/foo"},
						},
					},
				},
				Action{
					Op:            OpDoins,
					Source:        "normal.yaml",
					RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.IsType(t, Conditional{}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyIns, Value: "/"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoins, Source: "normal.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}}, reduced.Body[2])
	})

	t.Run("first no-argument exeinto retained", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoexe,
					Source:        "foo",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 2)
		require.Equal(t, State{Family: StateFamilyExe, Value: ""}, reduced.Body[0])
		require.Equal(t, "exeinto\n", reduced.Body[0].String(""))
		require.Equal(t, Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""}}, reduced.Body[1])
	})

	t.Run("repeated identical no-argument exeinto deduplicated", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoexe,
					Source:        "foo",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""},
				},
				Action{
					Op:            OpDoexe,
					Source:        "bar",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, State{Family: StateFamilyExe, Value: ""}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""}}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoexe, Source: "bar", RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""}}, reduced.Body[2])
	})

	t.Run("custom exeinto /opt/foo followed by required default emits exeinto", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{
					Op:            OpDoexe,
					Source:        "foo",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/foo"},
				},
				Action{
					Op:            OpDoexe,
					Source:        "bar",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 4)
		require.Equal(t, State{Family: StateFamilyExe, Value: "/opt/foo"}, reduced.Body[0])
		require.Equal(t, Action{Op: OpDoexe, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/foo"}}, reduced.Body[1])
		require.Equal(t, State{Family: StateFamilyExe, Value: ""}, reduced.Body[2])
		require.Equal(t, Action{Op: OpDoexe, Source: "bar", RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""}}, reduced.Body[3])
	})

	t.Run("conditional custom exeinto followed by a default action restores/initializes it correctly", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: UseExpr{Flag: "custom"},
					Body: []Statement{
						Action{
							Op:            OpDoexe,
							Source:        "foo",
							RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/foo"},
						},
					},
				},
				Action{
					Op:            OpDoexe,
					Source:        "bar",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.IsType(t, Conditional{}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyExe, Value: ""}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoexe, Source: "bar", RequiredState: StateRequirement{Family: StateFamilyExe, Value: ""}}, reduced.Body[2])
	})

	t.Run("raw into /usr/local -> default dobin restores /usr", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Raw{Content: "into /usr/local"},
				Action{
					Op:            OpDobin,
					Source:        "foo",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, Raw{Content: "into /usr/local"}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDobin, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[2])
	})

	t.Run("raw into /usr/local -> default dosbin restores /usr", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Raw{Content: "into /usr/local"},
				Action{
					Op:            OpDosbin,
					Source:        "foo",
					RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, Raw{Content: "into /usr/local"}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyBin, Value: "/usr"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDosbin, Source: "foo", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}}, reduced.Body[2])
	})

	t.Run("raw insinto /etc/foo -> default doins restores /", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Raw{Content: "insinto /etc/foo"},
				Action{
					Op:            OpDoins,
					Source:        "config.yaml",
					RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, Raw{Content: "insinto /etc/foo"}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyIns, Value: "/"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoins, Source: "config.yaml", RequiredState: StateRequirement{Family: StateFamilyIns, Value: "/"}}, reduced.Body[2])
	})

	t.Run("raw docinto html -> default dodoc resets docinto", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Raw{Content: "docinto html"},
				Action{
					Op:            OpDodoc,
					Source:        "README.md",
					RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, Raw{Content: "docinto html"}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyDoc, Value: ""}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDodoc, Source: "README.md", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: ""}}, reduced.Body[2])
	})

	t.Run("raw exeinto /opt/foo -> subsequent required exe state is emitted", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Raw{Content: "exeinto /opt/foo"},
				Action{
					Op:            OpDoexe,
					Source:        "prog",
					RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 3)
		require.Equal(t, Raw{Content: "exeinto /opt/foo"}, reduced.Body[0])
		require.Equal(t, State{Family: StateFamilyExe, Value: "/opt/bin"}, reduced.Body[1])
		require.Equal(t, Action{Op: OpDoexe, Source: "prog", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}}, reduced.Body[2])
	})
}

func TestRawStatementRendering(t *testing.T) {
	t.Run("single raw line", func(t *testing.T) {
		stmt := Raw{Content: "echo \"hello\""}
		require.Equal(t, "  echo \"hello\"\n", stmt.String("  "))
	})

	t.Run("multiline raw with relative indentation", func(t *testing.T) {
		stmt := Raw{Content: "if foo; then\n    bar\nfi"}
		expected := "  if foo; then\n      bar\n  fi\n"
		require.Equal(t, expected, stmt.String("  "))
	})

	t.Run("blank line and trailing newline", func(t *testing.T) {
		stmt := Raw{Content: "line1\n\nline2\n"}
		expected := "  line1\n\n  line2\n\n"
		require.Equal(t, expected, stmt.String("  "))
	})

	t.Run("raw nested inside condition with custom indent", func(t *testing.T) {
		cond := Conditional{
			Expr: UseExpr{Flag: "foo"},
			Body: []Statement{
				Raw{Content: "setup_env\nrun_setup"},
			},
		}
		expected := ">>>>if use foo; then\n>>>>  setup_env\n>>>>  run_setup\n>>>>fi\n"
		require.Equal(t, expected, cond.String(">>>>"))
	})
}

func TestInitialIndentationInput(t *testing.T) {
	plan := &InstallProgram{
		Body: []Statement{
			Conditional{
				Expr: UseExpr{Flag: "foo"},
				Body: []Statement{
					Conditional{
						Expr: UseExpr{Flag: "bar"},
						Body: []Statement{
							Action{Op: OpDoexe, Source: "app"},
						},
					},
				},
			},
		},
	}
	rendered := plan.String(">>>>")
	expected := ">>>>if use foo; then\n>>>>  if use bar; then\n>>>>    doexe \"app\" || die \"Failed to install app\"\n>>>>  fi\n>>>>fi"
	require.Equal(t, expected, rendered)
}

func TestFactoringPreservesStatementOrdering(t *testing.T) {
	// Condition X -> A
	// Raw -> R
	// Condition X -> B
	// Must NOT factor A and B together across R!
	plan := &InstallProgram{
		Body: []Statement{
			Conditional{
				Expr: UseExpr{Flag: "x"},
				Body: []Statement{
					Action{Op: OpDoexe, Source: "a"},
				},
			},
			Raw{Content: "echo \"step in between\""},
			Conditional{
				Expr: UseExpr{Flag: "x"},
				Body: []Statement{
					Action{Op: OpDoexe, Source: "b"},
				},
			},
		},
	}
	reduced := plan.Reduce()
	require.Len(t, reduced.Body, 3)
	require.IsType(t, Conditional{}, reduced.Body[0])
	require.IsType(t, Raw{}, reduced.Body[1])
	require.IsType(t, Conditional{}, reduced.Body[2])
}

func TestSiblingConditionMergingAndFactoring(t *testing.T) {
	t.Run("exact sibling conditions merged", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: ArchExpr{Arch: "amd64"},
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app1"},
					},
				},
				Conditional{
					Expr: ArchExpr{Arch: "amd64"},
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app2"},
					},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		cond := reduced.Body[0].(Conditional)
		require.Equal(t, ArchExpr{Arch: "amd64"}, cond.Expr)
		require.Len(t, cond.Body, 2)
	})

	t.Run("factoring common architecture with nested positive and negative USE", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, UseExpr{Flag: "extended"}),
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app_ext"},
					},
				},
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, NewNotExpr(UseExpr{Flag: "extended"})),
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app_std"},
					},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		cond := reduced.Body[0].(Conditional)
		require.Equal(t, ArchExpr{Arch: "amd64"}, cond.Expr)
		require.Len(t, cond.Body, 2)
		require.Equal(t, UseExpr{Flag: "extended"}, cond.Body[0].(Conditional).Expr)
		require.Equal(t, NewNotExpr(UseExpr{Flag: "extended"}), cond.Body[1].(Conditional).Expr)
	})

	t.Run("multi-level recursive factoring", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, UseExpr{Flag: "gui"}, UseExpr{Flag: "opengl"}),
					Body: []Statement{Action{Op: OpDoexe, Source: "app_gui_gl"}},
				},
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, UseExpr{Flag: "gui"}, NewNotExpr(UseExpr{Flag: "opengl"})),
					Body: []Statement{Action{Op: OpDoexe, Source: "app_gui_sw"}},
				},
			},
		}
		reduced := plan.Reduce()
		require.Len(t, reduced.Body, 1)
		outer := reduced.Body[0].(Conditional)
		require.Equal(t, ArchExpr{Arch: "amd64"}, outer.Expr)
		require.Len(t, outer.Body, 1)
		mid := outer.Body[0].(Conditional)
		require.Equal(t, UseExpr{Flag: "gui"}, mid.Expr)
		require.Len(t, mid.Body, 2)
	})
}

func TestReducerIdempotenceAndConvergence(t *testing.T) {
	t.Run("canonical reduction idempotence", func(t *testing.T) {
		plan := &InstallProgram{
			UniverseArchitectures: []string{"amd64", "arm64", "riscv64"},
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, UseExpr{Flag: "extended"}),
					Body: []Statement{Action{Op: OpDoexe, Source: "prog_amd64_ext"}},
				},
				Conditional{
					Expr: NewAndExpr(ArchExpr{Arch: "amd64"}, NewNotExpr(UseExpr{Flag: "extended"})),
					Body: []Statement{Action{Op: OpDoexe, Source: "prog_amd64_std"}},
				},
				Conditional{
					Expr: ArchExpr{Arch: "arm64"},
					Body: []Statement{Action{Op: OpDoexe, Source: "prog_arm64"}},
				},
			},
		}

		once := plan.Reduce()
		twice := once.Reduce()

		require.True(t, planEqual(once, twice))
		require.Equal(t, once, twice)
	})

	t.Run("deeply nested structure idempotence", func(t *testing.T) {
		plan := &InstallProgram{
			UniverseArchitectures: []string{"amd64", "arm64", "riscv64"},
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Conditional{
					Expr: ArchExpr{Arch: "amd64"},
					Body: []Statement{
						Conditional{
							Expr: UseExpr{Flag: "gui"},
							Body: []Statement{
								Conditional{
									Expr: UseExpr{Flag: "opengl"},
									Body: []Statement{
										State{Family: StateFamilyExe, Value: "/opt/gl"},
										Action{Op: OpDoexe, Source: "app_gl"},
									},
								},
								Conditional{
									Expr: NewNotExpr(UseExpr{Flag: "opengl"}),
									Body: []Statement{
										State{Family: StateFamilyExe, Value: "/opt/sw"},
										Action{Op: OpDoexe, Source: "app_sw"},
									},
								},
							},
						},
						Conditional{
							Expr: NewNotExpr(UseExpr{Flag: "gui"}),
							Body: []Statement{
								Action{Op: OpDoexe, Source: "app_cli"},
							},
						},
					},
				},
				Conditional{
					Expr: ArchExpr{Arch: "arm64"},
					Body: []Statement{
						Action{Op: OpDoexe, Source: "app_arm"},
					},
				},
				State{Family: StateFamilyExe, Value: "/opt/bin"},
				Action{Op: OpDoexe, Source: "app_common"},
			},
		}

		once := plan.Reduce()
		twice := once.Reduce()
		thrice := twice.Reduce()

		require.True(t, planEqual(once, twice))
		require.True(t, planEqual(twice, thrice))
		require.Equal(t, once, twice)
	})
}

func TestDecomposeDestination(t *testing.T) {
	testCases := []struct {
		name           string
		section        string
		src            string
		dst            string
		defaultDir     string
		expectedFamily StateFamily
		expectedDir    string
		expectedBase   string
		expectErr      bool
		errContains    string
	}{
		{
			name:           "dobin -> default",
			section:        "dobin",
			src:            "bin/mycli",
			dst:            "",
			expectedFamily: StateFamilyBin,
			expectedDir:    "/usr",
			expectedBase:   "mycli",
		},
		{
			name:           "newbin rename",
			section:        "dobin",
			src:            "bin/mycli_v2",
			dst:            "mycli",
			expectedFamily: StateFamilyBin,
			expectedDir:    "/usr",
			expectedBase:   "mycli",
		},
		{
			name:           "dobin under custom into root",
			section:        "dobin",
			src:            "bin/mycli",
			dst:            "/usr/local/bin/mycli",
			expectedFamily: StateFamilyBin,
			expectedDir:    "/usr/local",
			expectedBase:   "mycli",
		},
		{
			name:           "dosbin under custom into root",
			section:        "dosbin",
			src:            "sbin/mydaemon",
			dst:            "/opt/foo/sbin/mydaemon",
			expectedFamily: StateFamilyBin,
			expectedDir:    "/opt/foo",
			expectedBase:   "mydaemon",
		},
		{
			name:           "doexe with exeinto",
			section:        "doexe",
			src:            "prog",
			dst:            "/opt/myprog/prog",
			defaultDir:     "/opt/bin",
			expectedFamily: StateFamilyExe,
			expectedDir:    "/opt/myprog",
			expectedBase:   "prog",
		},
		{
			name:           "doexe with defaultDir fallback",
			section:        "doexe",
			src:            "prog",
			dst:            "",
			defaultDir:     "/opt/bin",
			expectedFamily: StateFamilyExe,
			expectedDir:    "/opt/bin",
			expectedBase:   "prog",
		},
		{
			name:           "doins with insinto",
			section:        "doins",
			src:            "config.yaml",
			dst:            "/etc/myapp/config.yaml",
			defaultDir:     "/",
			expectedFamily: StateFamilyIns,
			expectedDir:    "/etc/myapp",
			expectedBase:   "config.yaml",
		},
		{
			name:           "systemd_newunit two arguments",
			section:        "systemd",
			src:            "app.service",
			dst:            "/usr/lib/systemd/system/app-custom.service",
			expectedFamily: StateFamilyNone,
			expectedDir:    "/usr/lib/systemd/system",
			expectedBase:   "app-custom.service",
		},
		{
			name:           "fixed-destination helper valid rename (doconfd)",
			section:        "doconfd",
			src:            "foo.confd",
			dst:            "/etc/conf.d/foo",
			expectedFamily: StateFamilyNone,
			expectedDir:    "/etc/conf.d",
			expectedBase:   "foo",
		},
		{
			name:           "fixed-destination helper valid rename (doinitd)",
			section:        "doinitd",
			src:            "foo.init",
			dst:            "foo",
			expectedFamily: StateFamilyNone,
			expectedDir:    "",
			expectedBase:   "foo",
		},
		{
			name:           "fixed-destination helper valid rename (doheader)",
			section:        "doheader",
			src:            "foo_impl.h",
			dst:            "/usr/include/foo.h",
			expectedFamily: StateFamilyNone,
			expectedDir:    "/usr/include",
			expectedBase:   "foo.h",
		},
		{
			name:        "fixed-destination helper incompatible directory (doconfd)",
			section:     "doconfd",
			src:         "foo.confd",
			dst:         "/etc/foo/foo.confd",
			expectErr:   true,
			errContains: "incompatible with doconfd",
		},
		{
			name:        "fixed-destination helper incompatible directory (doenvd)",
			section:     "doenvd",
			src:         "99foo",
			dst:         "/etc/custom/99foo",
			expectErr:   true,
			errContains: "incompatible with doenvd",
		},
		{
			name:        "fixed-destination helper incompatible directory (doinitd)",
			section:     "doinitd",
			src:         "foo.init",
			dst:         "/etc/rc.d/foo",
			expectErr:   true,
			errContains: "incompatible with doinitd",
		},
		{
			name:        "fixed-destination helper incompatible directory (doheader)",
			section:     "doheader",
			src:         "foo.h",
			dst:         "/usr/local/include/foo.h",
			expectErr:   true,
			errContains: "incompatible with doheader",
		},
		{
			name:        "fixed-destination helper incompatible directory (systemd)",
			section:     "systemd",
			src:         "foo.service",
			dst:         "/etc/systemd/system/foo.service",
			expectErr:   true,
			errContains: "incompatible with systemd",
		},
		{
			name:        "fixed-destination helper incompatible directory (systemd with /lib)",
			section:     "systemd",
			src:         "foo.service",
			dst:         "/lib/systemd/system/foo.service",
			expectErr:   true,
			errContains: "incompatible with systemd_dounit",
		},
		{
			name:        "dobin incompatible directory",
			section:     "dobin",
			src:         "bin/cli",
			dst:         "/usr/local/custom/cli",
			expectErr:   true,
			errContains: "incompatible with dobin",
		},
		{
			name:        "dosbin incompatible directory",
			section:     "dosbin",
			src:         "sbin/daemon",
			dst:         "/opt/bin/daemon",
			expectErr:   true,
			errContains: "incompatible with dosbin",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			family, dir, base, err := resolveSectionOp(tc.section).Descriptor().DecomposeDestination(tc.src, tc.dst, tc.defaultDir)
			if tc.expectErr {
				require.Error(t, err)
				if tc.errContains != "" {
					require.Contains(t, err.Error(), tc.errContains)
				}
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expectedFamily, family)
				require.Equal(t, tc.expectedDir, dir)
				require.Equal(t, tc.expectedBase, base)
			}
		})
	}
}

func TestRecursiveValidation(t *testing.T) {
	t.Run("valid plan", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: StateFamilyExe, Value: "/usr/bin"},
				Action{Op: OpDoexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
				Action{Op: OpDosym, Source: "target", Target: "link", RequiredState: StateRequirement{Family: StateFamilyNone}},
				Action{Op: OpNewexe, Source: "app_x86", Target: "app", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/usr/bin"}},
			},
		}
		require.NoError(t, plan.Validate())
	})

	t.Run("invalid condition without expr", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Conditional{
					Expr: nil,
					Body: []Statement{Action{Op: OpDoexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyExe}}},
				},
			},
		}
		require.Error(t, plan.Validate())
	})

	t.Run("invalid dosym without destination", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDosym, Source: "app", RequiredState: StateRequirement{Family: StateFamilyNone}},
			},
		}
		require.EqualError(t, plan.Validate(), "dosym requires a destination")
	})

	t.Run("invalid rename without destination", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{Op: OpNewexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyExe}},
			},
		}
		require.EqualError(t, plan.Validate(), "newexe requires a destination")
	})

	t.Run("invalid state without family", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				State{Family: "", Value: "/usr/bin"},
			},
		}
		require.EqualError(t, plan.Validate(), "state requires a recognized state family")
	})

	t.Run("invalid state family for state-dependent operation", func(t *testing.T) {
		plan := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDoexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyNone}},
			},
		}
		require.EqualError(t, plan.Validate(), "doexe requires state family exeinto, got ")

		plan2 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDoexe, Source: "app", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			},
		}
		require.EqualError(t, plan2.Validate(), "doexe requires state family exeinto, got into")

		plan3 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDoins, Source: "cfg", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			},
		}
		require.EqualError(t, plan3.Validate(), "doins requires state family insinto, got into")

		plan4 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDobin, Source: "app", RequiredState: StateRequirement{Family: StateFamilyNone}},
			},
		}
		require.EqualError(t, plan4.Validate(), "dobin requires state family into, got ")

		plan5 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDodoc, Source: "doc", RequiredState: StateRequirement{Family: StateFamilyNone}},
			},
		}
		require.EqualError(t, plan5.Validate(), "dodoc requires state family docinto, got ")
	})

	t.Run("invalid state family on stateless operation", func(t *testing.T) {
		plan1 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDodir, Source: "/var/lib", RequiredState: StateRequirement{Family: StateFamilyBin, Value: "/usr"}},
			},
		}
		require.EqualError(t, plan1.Validate(), "dodir does not use destination state, got family into")

		plan2 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDosym, Source: "a", Target: "b", RequiredState: StateRequirement{Family: StateFamilyExe, Value: "/opt/bin"}},
			},
		}
		require.EqualError(t, plan2.Validate(), "dosym does not use destination state, got family exeinto")

		plan3 := &InstallProgram{
			Body: []Statement{
				Action{Op: OpDoman, Source: "app.1", RequiredState: StateRequirement{Family: StateFamilyDoc, Value: "man"}},
			},
		}
		require.EqualError(t, plan3.Validate(), "doman does not use destination state, got family docinto")
	})

	t.Run("nil plan validate is nil", func(t *testing.T) {
		var plan *InstallProgram
		require.NoError(t, plan.Validate())
	})
}
