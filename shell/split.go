// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package shell

import (
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Split splits s into words as a shell would, performing quote removal but
// no expansion, like [strings.Fields] with shell quoting or Python's shlex.split.
// Unlike [Fields], parameter expansions, command substitutions,
// and arithmetic expansions are kept verbatim, and tildes and braces are
// left untouched. A word beginning with # starts a comment, which is dropped.
//
// Note that the result is not necessarily the final list of arguments a shell
// would produce, as expanding an unquoted word like $x may then require
// further word splitting and globbing of the expanded value.
// To expand and split at the same time, use [Fields] or the [expand] package.
//
// An error will be reported if the input string had invalid syntax.
// The input must be the words of a single command; operators and redirections
// such as `|`, `;`, and `>` are syntax errors.
func Split(s string) ([]string, error) {
	words, err := parseWords(s)
	if err != nil {
		return nil, err
	}
	var fields []string
	for _, w := range words {
		// Escape a leading tilde, the only one which would be expanded.
		if lit, ok := w.Parts[0].(*syntax.Lit); ok && strings.HasPrefix(lit.Value, "~") {
			lit.Value = `\` + lit.Value
		}
		quoteExpansions(s, w.Parts)
		field, err := expand.Literal(nil, w)
		if err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, nil
}

// quoteExpansions replaces each expansion in parts with its source text,
// single-quoted, so that [expand.Literal] only performs quote removal.
func quoteExpansions(src string, parts []syntax.WordPart) {
	for i, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			quoteExpansions(src, part.Parts)
		default:
			parts[i] = &syntax.SglQuoted{Value: src[part.Pos().Offset():part.End().Offset()]}
		}
	}
}

// Join quotes each argument with [syntax.Quote] for Bash and joins them with
// spaces, so that [Split] or [Fields] on the result recover the original
// arguments. It is the inverse of [Split], and is useful to build a command
// line for `sh -c` or ssh.
//
// Arguments with non-printable characters are quoted with Bash's $'...' syntax,
// which other shells may not support. To quote for a different language,
// such as POSIX, use [syntax.Quote] directly.
//
// An error will be reported if an argument cannot be quoted,
// such as one containing null bytes.
func Join(args ...string) (string, error) {
	var sb strings.Builder
	for i, arg := range args {
		if i > 0 {
			sb.WriteByte(' ')
		}
		quoted, err := syntax.Quote(arg, syntax.LangBash)
		if err != nil {
			return "", err
		}
		sb.WriteString(quoted)
	}
	return sb.String(), nil
}
