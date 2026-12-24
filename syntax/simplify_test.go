// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
)

type simplifyTest struct {
	in, want string
}

func noSimple(in string) simplifyTest {
	return simplifyTest{in: in, want: in}
}

var simplifyTests = [...]simplifyTest{
	// arithmetic exprs
	{"$((a + ((b - c))))", "$((a + (b - c)))"},
	{"$((a + (((b - c)))))", "$((a + (b - c)))"},
	{"$(((b - c)))", "$((b - c))"},
	{"(((b - c)))", "((b - c))"},
	{"${foo:(1):(2)}", "${foo:1:2}"},
	// Parentheses in an index are part of an associative array's key.
	noSimple("${foo[(1)]}"),
	noSimple("a[(1)]=2"),
	noSimple("a[((1))]=2"),
	noSimple("${a[($x)]}"),
	noSimple("a=([(1)]=2)"),
	{"$(($a + ${b}))", "$((a + b))"},
	noSimple("$((${!a} + ${#b}))"),
	noSimple("a[$b]=2"),
	noSimple("${a[$b]}"),
	noSimple("${a[x,$b]}"),
	noSimple("${a[$b + 1]}"),
	noSimple("a=([x,$b]=v)"),
	noSimple("${a[@]}"),
	noSimple("((${a[@]}))"),
	noSimple("((${a[*]}))"),
	noSimple("((${a[0]}))"),
	noSimple("(($3 == $#))"),

	// test exprs
	{`[[ "$foo" == "bar" ]]`, `[[ $foo == "bar" ]]`},
	{`[[ (-z "$foo") ]]`, `[[ -z $foo ]]`},
	{`[[ "a b" > "$c" ]]`, `[[ "a b" > $c ]]`},
	{`[[ ! -n $foo ]]`, `[[ -z $foo ]]`},
	{`[[ ! ! -e a && ! -z $b ]]`, `[[ -e a && -n $b ]]`},
	{`[[ (! a == b) || (! c != d) ]]`, `[[ (a != b) || (c == d) ]]`},
	noSimple(`[[ -n a$b && -n $c ]]`),
	noSimple(`[[ ! -e foo ]]`),
	noSimple(`[[ foo == bar ]]`),
	{`[[ foo = bar ]]`, `[[ foo == bar ]]`},
	noSimple(`[[ foo =~ "$bar" ]]`),
	{`[[ "$foo" =~ bar ]]`, `[[ $foo =~ bar ]]`},

	// joined test clauses
	{"[[ a ]] || [[ b ]]", "[[ a || b ]]"},
	{"[[ a ]] || [[ b ]] || [[ c ]]", "[[ a || b || c ]]"},
	{"[[ a ]] || [[ b || c ]]", "[[ a || b || c ]]"},
	{"[[ a && b ]] || [[ c && d ]]", "[[ a && b || c && d ]]"},
	{"[[ (a && b) ]] || [[ (c) ]]", "[[ a && b || c ]]"},
	{`[[ "$a" == x ]] || [[ ! -n $b ]]`, `[[ $a == x || -z $b ]]`},
	{`[[ "$a" ]] || [[ "$b" ]]`, `[[ $a || $b ]]`},
	{"[[ a ||\n\tb ]] || [[ c ]]", "[[ a ||\n\tb || c ]]"},
	// "set -e" exits when the last clause of an "&&" list fails, but not the others.
	noSimple("[[ a ]] && [[ b ]]"),
	{"[[ a ]] && [[ b ]] && [[ c ]]", "[[ a && b ]] && [[ c ]]"},
	{"[[ a ]] && [[ b ]] || c", "[[ a && b ]] || c"},
	{"[[ a ]] && [[ b ]] || [[ c ]]", "[[ a && b || c ]]"},
	{"[[ a ]] || [[ b ]] && [[ c ]] || [[ d ]]", "[[ (a || b) && c || d ]]"},
	{"if [[ a ]] && [[ b ]]; then c; fi", "if [[ a && b ]]; then c; fi"},
	{"if x; then y; elif [[ a ]] && [[ b ]]; then c; fi", "if x; then y; elif [[ a && b ]]; then c; fi"},
	{"while [[ a ]] && [[ b ]]; do c; done", "while [[ a && b ]]; do c; done"},
	{"if [[ a || b ]] && [[ c || d ]]; then e; fi", "if [[ (a || b) && (c || d) ]]; then e; fi"},
	{"if [[ (a || b) ]] && [[ c ]]; then d; fi", "if [[ (a || b) && c ]]; then d; fi"},
	{"if [[ a ]] && [[ b && c ]]; then d; fi", "if [[ a && b && c ]]; then d; fi"},
	{"if [[ (a && b) || c ]] && [[ d ]]; then e; fi", "if [[ ( (a && b) || c) && d ]]; then e; fi"},
	noSimple("if c && [[ a ]] && [[ b ]]; then d; fi"),
	// Line breaks and comments are kept.
	{"[[ a ]] ||\n\t[[ b ]]", "[[ a ||\n\tb ]]"},
	{"[[ a ]] || [[\n\tb ]]", "[[ a ||\n\tb ]]"},
	{"[[ a ]] \\\n\t|| [[ b ]]", "[[ a ||\n\tb ]]"},
	{"if [[ a ]] &&\n\t[[ b || c ]]; then d; fi", "if [[ a &&\n\t(b || c) ]]; then d; fi"},
	{
		"# 1\n[[ a ]] || # 2\n\t# 3\n\t[[ b ]] || # 4\n\t[[ c ]] # 5",
		"# 1\n[[ a || # 2\n\t# 3\n\tb || # 4\n\tc ]] # 5",
	},
	{"[[ a ]] && # 1\n\t[[ b ]] || c", "[[ a && # 1\n\tb ]] || c"},
	{"[[ (a) # 1\n]] || [[ b ]]", "[[ (a) # 1\n\t|| b ]]"},
	// Bash and mksh reject a newline after a lone word, which a comment needs.
	noSimple("[[ (a) # 1\n]]"),
	noSimple("[[ (a) # 1\n]] | b"),
	{"[[ ((a)) # 1\n]]", "[[ (a) # 1\n]]"},
	noSimple("[[ (b && a) # 1\n]]"),
	noSimple("[[ ! ( (a) # 1\n\t) ]]"),
	{"[[ b ]] || [[ (a) # 1\n]]", "[[ b || (a) # 1\n]]"},
	{"[[ (a) ]] # 1", "[[ a ]] # 1"},
	{"[[ (-n a) # 1\n]]", "[[ -n a # 1\n]]"},
	{"[[ ( # 1\n\ta) ]]", "[[ # 1\n\ta ]]"},
	// The second clause reads the exit status of the first.
	noSimple("[[ a ]] || [[ $? -eq 1 ]]"),
	noSimple("[[ a ]] || [[ $(echo $?) == 1 ]]"),
	noSimple("[[ a ]] || [[ ${PIPESTATUS[0]} -eq 1 ]]"),
	noSimple("[[ a ]] || [[ PIPESTATUS -eq 1 ]]"),
	{"[[ $? -eq 1 ]] || [[ a ]]", "[[ $? -eq 1 || a ]]"},
	// Any literal "status" counts, as Zsh has it as an alias for "?".
	noSimple("[[ a == start ]] || [[ a == status ]]"),
	noSimple("! [[ a ]] || [[ b ]]"),
	noSimple("[[ a ]] || ! [[ b ]]"),
	noSimple("[[ a ]] || [[ b ]] >f"),
	noSimple("[[ a ]] || c || [[ b ]]"),
	noSimple("c || [[ a ]] || [[ b ]]"),
	noSimple("[[ a ]] || [[ b ]] | c"),

	// stmts
	{"$( (sts))", "$(sts)"},
	{"( ( (sts)))", "(sts)"},
	// The comments around the statements in the inner subshell are lost.
	{"(\n\t(\n\t\tsts # 1\n\t) # 2\n)", "(\n\n\tsts # 1\n\n)"},
	{"(\n\t# 1\n\t(sts)\n)", "(\n\n\tsts\n)"},
	{"( (\n\tsts\n\t# 1\n) )", "(\n\tsts\n\n)"},
	{"$(\n\t(sts) # 1\n)", "$(\n\tsts\n)"},
	{"(\n\t(sts)\n\t# 1\n)", "(\n\tsts\n\t# 1\n)"},
	noSimple("( (sts) >f)"),
	noSimple("(\n\tx\n\t(sts)\n)"),

	// strings
	noSimple(`"foo"`),
	noSimple(`"foo$bar"`),
	noSimple(`"$bar"`),
	noSimple(`"f'o\\o"`),
	noSimple(`"fo\'o"`),
	noSimple(`"fo\\'o"`),
	noSimple(`"fo\no"`),
	{`"fo\$o"`, `'fo$o'`},
	// Dollar single quotes give backslashes a meaning, and are not translated.
	noSimple(`$"fo\\no"`),
	noSimple(`$"fo\$o"`),
	{`"fo\"o"`, `'fo"o'`},
	{"\"fo\\`o\"", "'fo`o'"},
	noSimple(`fo"o"bar`),
	noSimple(`foo""bar`),
}

var simplifyTestsZsh = [...]simplifyTest{
	{"${a[1][$(((x)))]}", "${a[1][$((x))]}"},
	noSimple("${a[1][x,$b]}"),
	noSimple("echo $((f($i + 1, ($j))))"),
	noSimple("${h[f($i + 1)]}"),
	{"echo $((f(x) + $y))", "echo $((f(x) + y))"},
	noSimple("[[ a ]] || [[ $status -eq 1 ]]"),
	noSimple("[[ a ]] || [[ status -eq 1 ]]"),
	{"[[ a ]] || [[ $(($status)) -eq 1 ]]", "[[ a ]] || [[ $((status)) -eq 1 ]]"},
	noSimple("[[ a ]] || [[ ${pipestatus[1]} -eq 1 ]]"),
}

func TestSimplify(t *testing.T) {
	t.Parallel()
	printer := NewPrinter()
	for lang, tests := range map[LangVariant][]simplifyTest{
		LangBash: simplifyTests[:],
		LangZsh:  simplifyTestsZsh[:],
	} {
		parser := NewParser(Variant(lang), KeepComments(true))
		for _, tc := range tests {
			t.Run("", func(t *testing.T) {
				comment := qt.Commentf("input: %q", tc.in)
				prog, err := parser.Parse(strings.NewReader(tc.in), "")
				qt.Assert(t, qt.IsNil(err), comment)
				simplified := Simplify(prog)
				got, err := strPrint(printer, prog)
				qt.Assert(t, qt.IsNil(err), comment)
				qt.Assert(t, qt.Equals(got, tc.want+"\n"), comment)
				qt.Assert(t, qt.Equals(simplified, tc.in != tc.want), qt.Commentf("Simplify return value for %q", tc.in))
				// Simplify leaves nothing to simplify.
				qt.Assert(t, qt.IsFalse(Simplify(prog)), comment)
				// The simplified tree is the one its printed output parses as.
				_, err = checkPrint(parser, printer, tc.in, prog, true)
				qt.Assert(t, qt.IsNil(err), comment)
			})
		}
	}
}
