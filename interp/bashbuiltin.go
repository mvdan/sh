// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp

// Bash builtins that are not about running commands.

import (
	"maps"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// posixSpecialBuiltins are the ones POSIX calls special, listed by `enable -s`.
var posixSpecialBuiltins = []string{
	".", ":", "break", "continue", "eval", "exec", "exit", "export",
	"readonly", "return", "set", "shift", "source", "times", "trap", "unset",
}

// bashBuiltin reports whether bash has a builtin by this name, which `enable` lists.
// POSIX lists newgrp as a builtin, but bash leaves it to an external program.
func bashBuiltin(name string) bool {
	return IsBuiltin(name) && name != "newgrp"
}

// isBuiltin is like [IsBuiltin], but leaves out the builtins turned off
// by `enable -n`, which bash then looks up as external commands.
func (r *Runner) isBuiltin(name string) bool {
	return IsBuiltin(name) && !r.disabledBuiltins[name]
}

// runEnable implements the enable builtin. Disabling a builtin makes the shell
// fall through to the exec handler for that name, like in bash.
func (r *Runner) runEnable(args []string) exitStatus {
	var disable, printAll, specialOnly bool
	rest := args
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") && len(rest[0]) > 1 {
		flag := rest[0]
		if flag == "--" {
			rest = rest[1:]
			break
		}
		for _, c := range flag[1:] {
			switch c {
			case 'n':
				disable = true
			case 'a':
				printAll = true
			case 'p':
				// Only picks the output format, which is the only one we have.
			case 's':
				specialOnly = true
			case 'd', 'f':
				r.errf("enable: loadable builtins are not supported\n")
				return exitStatus{code: 2}
			default:
				r.errf("enable: -%c: invalid option\n", c)
				r.errf("enable: usage: %s\n", helpTable["enable"].synopsis)
				return exitStatus{code: 2}
			}
		}
		rest = rest[1:]
	}

	if len(rest) == 0 {
		names := posixSpecialBuiltins
		if !specialOnly {
			names = slices.Sorted(maps.Keys(helpTable))
		}
		for _, name := range names {
			if !bashBuiltin(name) {
				continue // such as a keyword with its own help entry
			}
			off := r.disabledBuiltins[name]
			// Like bash, -a lists all builtins, -n the disabled ones,
			// and otherwise only the enabled ones are listed.
			if !printAll && off != disable {
				continue
			}
			if off {
				r.outf("enable -n %s\n", name)
			} else {
				r.outf("enable %s\n", name)
			}
		}
		return exitStatus{}
	}

	exit := exitStatus{}
	for _, name := range rest {
		if !bashBuiltin(name) {
			r.errf("enable: %s: not a shell builtin\n", name)
			exit.code = 1
			continue
		}
		if !disable {
			delete(r.disabledBuiltins, name)
			continue
		}
		if r.disabledBuiltins == nil {
			r.disabledBuiltins = make(map[string]bool)
		}
		r.disabledBuiltins[name] = true
	}
	return exit
}

// declClauseFields rebuilds the arguments of a declaration clause as bash
// passes them to a command, used once `enable -n` turned its builtin off.
// Like in bash, assignments are expanded without splitting or globbing,
// and array values are passed as written.
func (r *Runner) declClauseFields(cm *syntax.DeclClause) []string {
	fields := []string{cm.Variant.Value}
	printer := syntax.NewPrinter()
	for _, as := range cm.Args {
		if as.Name == nil {
			fields = append(fields, r.fields(as.Value)...)
			continue
		}
		var sb strings.Builder
		if as.Index == nil && as.Array == nil {
			sb.WriteString(as.Name.Value)
		} else {
			// Print the source, from which only an index is kept for a value.
			printed := &syntax.Assign{Name: as.Name, Index: as.Index, Naked: true}
			if as.Array != nil {
				printed = as
			}
			printer.Print(&sb, &syntax.CallExpr{Assigns: []*syntax.Assign{printed}})
		}
		if !as.Naked && as.Array == nil {
			if as.Append {
				sb.WriteString("+")
			}
			sb.WriteString("=")
			if as.Value != nil {
				sb.WriteString(r.literal(as.Value))
			}
		}
		fields = append(fields, sb.String())
	}
	return fields
}

// letClauseFields rebuilds the arguments of a let clause as bash passes them
// to a command, used once `enable -n` turned the let builtin off.
func (r *Runner) letClauseFields(cm *syntax.LetClause) []string {
	fields := []string{"let"}
	printer := syntax.NewPrinter()
	for _, expr := range cm.Exprs {
		if word, ok := expr.(*syntax.Word); ok {
			fields = append(fields, r.fields(word)...)
		} else {
			fields = append(fields, letExprString(printer, expr))
		}
	}
	return fields
}
