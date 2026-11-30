// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp

// Bash builtins that are not about running commands.

import (
	"maps"
	"slices"
	"strings"
)

// posixSpecialBuiltins are the ones POSIX calls special, listed by `enable -s`.
var posixSpecialBuiltins = []string{
	".", ":", "break", "continue", "eval", "exec", "exit", "export",
	"readonly", "return", "set", "shift", "source", "times", "trap", "unset",
}

// declBuiltins are parsed as declaration or let clauses rather than calls,
// so `enable -n` cannot turn them off.
var declBuiltins = []string{"declare", "export", "let", "local", "readonly", "typeset"}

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
		if slices.Contains(declBuiltins, name) {
			r.errf("enable: %s: disabling this builtin is not supported\n", name)
			exit.code = 1
			continue
		}
		if r.disabledBuiltins == nil {
			r.disabledBuiltins = make(map[string]bool)
		}
		r.disabledBuiltins[name] = true
	}
	return exit
}
