// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func lit(s string) *Lit { return &Lit{Value: s} }
func lits(strs ...string) []*Lit {
	l := make([]*Lit, 0, len(strs))
	for _, s := range strs {
		l = append(l, lit(s))
	}
	return l
}
func word(ps ...WordPart) *Word { return &Word{Parts: ps} }
func litWord(s string) *Word    { return word(lit(s)) }
func litWords(strs ...string) []*Word {
	l := make([]*Word, 0, len(strs))
	for _, s := range strs {
		l = append(l, litWord(s))
	}
	return l
}

func litAssigns(pairs ...string) []*Assign {
	l := make([]*Assign, len(pairs))
	for i, pair := range pairs {
		name, val, ok := strings.Cut(pair, "=")
		if !ok {
			l[i] = &Assign{Naked: true, Name: lit(name)}
		} else if val == "" {
			l[i] = &Assign{Name: lit(name)}
		} else {
			l[i] = &Assign{Name: lit(name), Value: litWord(val)}
		}
	}
	return l
}

func call(words ...*Word) *CallExpr    { return &CallExpr{Args: words} }
func litCall(strs ...string) *CallExpr { return call(litWords(strs...)...) }

func stmt(cmd Command) *Stmt { return &Stmt{Cmd: cmd} }
func stmts(cmds ...Command) []*Stmt {
	l := make([]*Stmt, len(cmds))
	for i, cmd := range cmds {
		l[i] = stmt(cmd)
	}
	return l
}

func litStmt(strs ...string) *Stmt { return stmt(litCall(strs...)) }
func litStmts(strs ...string) []*Stmt {
	l := make([]*Stmt, len(strs))
	for i, s := range strs {
		l[i] = litStmt(s)
	}
	return l
}

func sglQuoted(s string) *SglQuoted        { return &SglQuoted{Value: s} }
func sglDQuoted(s string) *SglQuoted       { return &SglQuoted{Dollar: true, Value: s} }
func dblQuoted(ps ...WordPart) *DblQuoted  { return &DblQuoted{Parts: ps} }
func dblDQuoted(ps ...WordPart) *DblQuoted { return &DblQuoted{Dollar: true, Parts: ps} }
func block(sts ...*Stmt) *Block            { return &Block{Stmts: sts} }
func subshell(sts ...*Stmt) *Subshell      { return &Subshell{Stmts: sts} }
func arithmExp(e ArithmExpr) *ArithmExp    { return &ArithmExp{X: e} }
func arithmExpBr(e ArithmExpr) *ArithmExp  { return &ArithmExp{Bracket: true, X: e} }
func arithmCmd(e ArithmExpr) *ArithmCmd    { return &ArithmCmd{X: e} }
func parenArit(e ArithmExpr) *ParenArithm  { return &ParenArithm{X: e} }
func parenTest(e TestExpr) *ParenTest      { return &ParenTest{X: e} }

func cmdSubst(sts ...*Stmt) *CmdSubst { return &CmdSubst{Stmts: sts} }
func litParamExp(s string) *ParamExp {
	return &ParamExp{Short: true, Param: lit(s)}
}

func letClause(exps ...ArithmExpr) *LetClause {
	return &LetClause{Exprs: exps}
}

func arrValues(words ...*Word) *ArrayExpr {
	ae := &ArrayExpr{}
	for _, w := range words {
		ae.Elems = append(ae.Elems, &ArrayElem{Value: w})
	}
	return ae
}

func fullProg(v any) *File {
	f := &File{}
	switch v := v.(type) {
	case *File:
		return v
	case []*Stmt:
		f.Stmts = v
		return f
	case *Stmt:
		f.Stmts = append(f.Stmts, v)
		return f
	case []Command:
		for _, cmd := range v {
			f.Stmts = append(f.Stmts, stmt(cmd))
		}
		return f
	case *Word:
		return fullProg(call(v))
	case WordPart:
		return fullProg(word(v))
	case Command:
		return fullProg(stmt(v))
	case nil:
	default:
		panic(reflect.TypeOf(v))
	}
	return nil
}

type fileTestCase struct {
	group string // set via [fileTestGroup]

	inputs []string // input sources; the first is the canonical formatting

	// printedAs is the canonical formatting when it differs from inputs[0],
	// such as a lone trailing backslash being escaped by the printer.
	printedAs string

	// Each language in [langResolvedVariants] has an entry:
	// - nil:    tested by another case
	// - *File:  parse as the given syntax tree
	// - string: parse error with the given string, substituting LANG;
	//           empty for any parse error
	byLangIndex [langResolvedVariantsCount]any

	// The real shells where testing the input succeeds or fails in the opposite way.
	flipConfirmSet LangVariant

	// printFile is the syntax tree which inputs[0] or printedAs is the canonical formatting of,
	// which is the first one given via [langFile].
	printFile *File
}

// flipConfirm marks the real shells which accept the input when we expect an error,
// or reject it when we expect a syntax tree, with the reason for the divergence.
func flipConfirm(langSet LangVariant, reason string) func(*fileTestCase) {
	if reason == "" {
		panic("flipConfirm requires a reason")
	}
	return func(c *fileTestCase) { c.flipConfirmSet |= langSet }
}

// Divergences shared by many cases.
var (
	flipConfirmBytes           = flipConfirm(langResolvedVariants, "common shells use bytes")
	flipConfirmUnclosedHeredoc = flipConfirm(LangPOSIX, "yash rejects a heredoc not closed by the end of input, which POSIX only recommends treating as a redirection error")
	flipConfirmSelectCmd       = flipConfirm(LangPOSIX, "yash runs `select` as a command")
)

// index is the position of a single language in [fileTestCase.byLangIndex].
func (l LangVariant) index() int {
	return bits.TrailingZeros32(uint32(l))
}

func (c *fileTestCase) setForLangs(val any, langSets ...LangVariant) {
	// The parameter is a slice to allow omitting the argument.
	switch len(langSets) {
	case 0:
		for i := range c.byLangIndex {
			c.byLangIndex[i] = val
		}
		return
	case 1:
		for lang := range langSets[0].bits() {
			c.byLangIndex[lang.index()] = val
		}
	default:
		panic("use a LangVariant bitset")
	}
}

func fileTest(in []string, opts ...func(*fileTestCase)) fileTestCase {
	c := fileTestCase{inputs: in}
	for _, o := range opts {
		o(&c)
	}
	// Bats extends Bash, so it parses like Bash unless given otherwise.
	if c.byLangIndex[LangBats.index()] == nil {
		c.byLangIndex[LangBats.index()] = c.byLangIndex[LangBash.index()]
	}
	return c
}

// fileTestGroup names a group of test cases, used in their subtest names.
func fileTestGroup(name string, cases []fileTestCase) []fileTestCase {
	for i := range cases {
		cases[i].group = name
	}
	return cases
}

func printsAs(s string) func(*fileTestCase) {
	return func(c *fileTestCase) { c.printedAs = s }
}

func langFile(wantNode any, langSets ...LangVariant) func(*fileTestCase) {
	return func(c *fileTestCase) {
		f := fullProg(wantNode)
		if c.printFile == nil {
			c.printFile = f
		}
		c.setForLangs(f, langSets...)
	}
}

func langErr(wantErr string, langSets ...LangVariant) func(*fileTestCase) {
	if wantErr == "" {
		panic("use langErrAny")
	}
	return func(c *fileTestCase) { c.setForLangs(wantErr, langSets...) }
}

// langErrAny is like [langErr] for inputs which fail in different ways,
// such as syntax for another language with variations in spacing.
func langErrAny(langSets ...LangVariant) func(*fileTestCase) {
	return func(c *fileTestCase) { c.setForLangs("", langSets...) }
}

func init() {
	// Each input should be tested exactly once per dialect.
	seen := make(map[string]LangVariant)
	for _, c := range fileTests {
		for lang := range langResolvedVariants.bits() {
			if c.byLangIndex[lang.index()] == nil {
				continue
			}
			for _, in := range c.inputs {
				if lang.in(seen[in]) {
					panic(fmt.Sprintf("duplicate input for %s: %q", lang, in))
				}
				seen[in] |= lang
			}
		}
	}
	for _, c := range fileTests {
		for _, in := range c.inputs {
			for lang := range (langResolvedVariants &^ seen[in]).bits() {
				panic(fmt.Sprintf("no expectation for %s: %q", lang, in))
			}
		}
	}
}

// fileTests holds the parse test cases, grouped by feature.
var fileTests = slices.Concat(
	fileTestGroup("words", fileTestsWords),
	fileTestGroup("quoting", fileTestsQuoting),
	fileTestGroup("params", fileTestsParams),
	fileTestGroup("substitutions", fileTestsSubstitutions),
	fileTestGroup("arithmetic", fileTestsArithmetic),
	fileTestGroup("assignments", fileTestsAssignments),
	fileTestGroup("arrays", fileTestsArrays),
	fileTestGroup("declarations", fileTestsDeclarations),
	fileTestGroup("redirects", fileTestsRedirects),
	fileTestGroup("heredoc", fileTestsHeredoc),
	fileTestGroup("lists", fileTestsLists),
	fileTestGroup("blocks", fileTestsBlocks),
	fileTestGroup("reserved", fileTestsReserved),
	fileTestGroup("conditionals", fileTestsConditionals),
	fileTestGroup("loops", fileTestsLoops),
	fileTestGroup("functions", fileTestsFunctions),
	fileTestGroup("test", fileTestsTest),
	fileTestGroup("time", fileTestsTime),
	fileTestGroup("coproc", fileTestsCoproc),
	fileTestGroup("globs", fileTestsGlobs),
	fileTestGroup("encoding", fileTestsEncoding),
	fileTestGroup("bats", fileTestsBats),
)

// fileTestsWords covers literal words, escapes, and comments.
var fileTestsWords = []fileTestCase{
	fileTest(
		[]string{"", " ", "\t", "\n \n", "\r \r\n", "# foo", "# foo ( bar", "# foo'bar"},
		langFile(&File{}),
	),
	fileTest(
		[]string{"foo", "foo ", " foo", "foo # bar", "foo \\\n", "foo \\\r\n", "foo\\\n", "foo\\\r\n"},
		langFile(litWord("foo")),
	),
	fileTest(
		// A backslash does not continue a comment onto the next line.
		[]string{"foo #\\\nbar", "foo #\\\r\nbar"},
		langFile(litStmts("foo", "bar")),
	),
	fileTest(
		[]string{`\`},
		printsAs(`\\`),
		langFile(litWord(`\`)),
	),
	fileTest(
		[]string{`foo\`, "f\\\noo\\"},
		printsAs(`foo\\`),
		langFile(litWord(`foo\`)),
	),
	fileTest(
		[]string{`foo\\`},
		langFile(litWord(`foo\\`)),
	),
	fileTest(
		[]string{`foo\\\`},
		printsAs(`foo\\\\`),
		langFile(litWord(`foo\\\`)),
	),
	fileTest(
		[]string{`foo\a`, "f\\\noo\\a"},
		langFile(litWord(`foo\a`)),
	),
	fileTest(
		[]string{"foo a b", " foo  a  b ", "foo \\\n a b", "foo \\\r\n a b", "foo\\\n a\\\n\\\n b", "foo\\\r\n a b"},
		langFile(litCall("foo", "a", "b")),
	),
	fileTest(
		[]string{"foobar", "foo\\\nbar", "foo\\\nba\\\nr"},
		langFile(litWord("foobar")),
	),
	fileTest(
		[]string{"=a s{s s=s"},
		langFile(litCall("=a", "s{s", "s=s")),
	),
	fileTest(
		[]string{"foo#bar"},
		langFile(litWord("foo#bar")),
	),
	fileTest(
		[]string{"$foo#bar foo#$bar"},
		langFile(call(
			word(litParamExp("foo"), lit("#bar")),
			word(lit("foo#"), litParamExp("bar")),
		)),
	),
	fileTest(
		[]string{"$(foo)#bar", "`foo`#bar"},
		langFile(call(
			word(cmdSubst(litStmt("foo")), lit("#bar")),
		)),
	),
	fileTest(
		[]string{"$(foo $bar#baz)"},
		langFile(cmdSubst(stmt(call(
			litWord("foo"),
			word(litParamExp("bar"), lit("#baz")),
		)))),
	),
	fileTest(
		[]string{"${ foo $bar#baz;}"},
		langFile(&CmdSubst{
			Stmts: stmts(call(
				litWord("foo"),
				word(litParamExp("bar"), lit("#baz")),
			)),
			TempFile: true,
		}, LangBash|LangMirBSDKorn),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"a=($foo#bar b)"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: arrValues(
				word(litParamExp("foo"), lit("#bar")),
				litWord("b"),
			),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`{foo}`},
		langFile(litWord(`{foo}`)),
		langFile(block(litStmt("foo")), LangZsh),
	),
	fileTest(
		[]string{`!foo`},
		langFile(litWord(`!foo`)),
	),
	fileTest(
		[]string{"foo$", "foo$\n", "foo$\\\n", "foo$\\\r\n"},
		langFile(word(lit("foo"), lit("$"))),
	),
	fileTest(
		[]string{"a]b"},
		langFile(litStmt("a]b")),
	),
	fileTest(
		[]string{"echo a[b c[de]f"},
		langFile(call(litWord("echo"),
			word(lit("a"), lit("[b")),
			litWord("c[de]f"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("echo", "a[b", "c[de]f"), LangPOSIX),
	),
}

// fileTestsQuoting covers single, double, and dollar quotes.
var fileTestsQuoting = []fileTestCase{
	fileTest(
		[]string{"foo'bar'"},
		langFile(word(lit("foo"), sglQuoted("bar"))),
	),
	fileTest(
		[]string{`' ' "foo bar"`},
		langFile(call(
			word(sglQuoted(" ")),
			word(dblQuoted(lit("foo bar"))),
		)),
	),
	fileTest(
		[]string{`"foo \" bar"`},
		langFile(word(dblQuoted(lit(`foo \" bar`)))),
	),
	fileTest(
		[]string{"\">foo\" \"\nbar\""},
		langFile(call(
			word(dblQuoted(lit(">foo"))),
			word(dblQuoted(lit("\nbar"))),
		)),
	),
	fileTest(
		[]string{`foo \" bar`},
		langFile(litCall(`foo`, `\"`, `bar`)),
	),
	fileTest(
		[]string{`'"'`},
		langFile(sglQuoted(`"`)),
	),
	fileTest(
		[]string{"'`'"},
		langFile(sglQuoted("`")),
	),
	fileTest(
		[]string{`"'"`},
		langFile(dblQuoted(lit("'"))),
	),
	fileTest(
		[]string{`""`},
		langFile(dblQuoted()),
	),
	fileTest(
		[]string{"\"foo\\\nbar\""},
		langFile(dblQuoted(lit("foo"), lit("bar"))),
	),
	fileTest(
		[]string{"'foo\\\nbar'", "'foo\\\r\nbar'"},
		langFile(sglQuoted("foo\\\nbar")),
	),
	fileTest(
		[]string{`{"foo"`},
		langFile(word(lit("{"), dblQuoted(lit("foo")))),
		langErr("1:1: reached EOF without matching `{` with `}`", LangZsh),
	),
	fileTest(
		[]string{`foo"bar"`, "fo\\\no\"bar\"", "fo\\\r\no\"bar\""},
		langFile(word(lit("foo"), dblQuoted(lit("bar")))),
	),
	fileTest(
		[]string{`"#foo"`},
		langFile(dblQuoted(lit("#foo"))),
	),
	fileTest(
		[]string{`"(foo)"`},
		langFile(dblQuoted(lit("(foo)"))),
	),
	fileTest(
		[]string{`'${foo}'`},
		langFile(sglQuoted("${foo}")),
	),
	fileTest(
		[]string{`$''`},
		langFile(sglDQuoted("")),
	),
	fileTest(
		[]string{`$""`},
		langFile(dblDQuoted(), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted()), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`$'foo'`},
		langFile(sglDQuoted("foo")),
	),
	fileTest(
		[]string{`$'f+oo${'`},
		langFile(sglDQuoted("f+oo${")),
	),
	fileTest(
		[]string{"$'foo bar`'"},
		langFile(sglDQuoted("foo bar`")),
	),
	fileTest(
		[]string{"$'a ${b} c'"},
		langFile(sglDQuoted("a ${b} c")),
	),
	fileTest(
		[]string{`$"a ${b} c"`},
		langFile(dblDQuoted(
			lit("a "),
			&ParamExp{Param: lit("b")},
			lit(" c"),
		), LangBash|LangMirBSDKorn),
		langFile(word(
			lit("$"),
			dblQuoted(lit("a "), &ParamExp{Param: lit("b")}, lit(" c")),
		), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`"a $b c"`},
		langFile(dblQuoted(lit("a "), litParamExp("b"), lit(" c"))),
	),
	fileTest(
		[]string{`$"a $b c"`},
		langFile(dblDQuoted(
			lit("a "),
			litParamExp("b"),
			lit(" c"),
		), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted(lit("a "), litParamExp("b"), lit(" c"))), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$'f\\'oo\n'"},
		langFile(sglDQuoted("f\\'oo\n")),
	),
	fileTest(
		[]string{`$"foo"`},
		langFile(dblDQuoted(lit("foo")), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted(lit("foo"))), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`$"foo$"`},
		langFile(dblDQuoted(lit("foo"), lit("$")), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted(lit("foo"), lit("$"))), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`$"foo bar"`},
		langFile(dblDQuoted(lit("foo bar")), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted(lit("foo bar"))), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`$'f\'oo'`},
		langFile(sglDQuoted(`f\'oo`)),
	),
	fileTest(
		[]string{`$"f\"oo"`},
		langFile(dblDQuoted(lit(`f\"oo`)), LangBash|LangMirBSDKorn),
		langFile(word(lit("$"), dblQuoted(lit(`f\"oo`))), LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`"foo$"`},
		langFile(dblQuoted(lit("foo"), lit("$"))),
	),
	fileTest(
		[]string{`"foo$$"`, "\"foo$\\\n$\""},
		langFile(dblQuoted(lit("foo"), litParamExp("$"))),
	),
	fileTest(
		[]string{`"a $\"b\" c"`},
		langFile(dblQuoted(lit(`a `), lit(`$`), lit(`\"b\" c`))),
	),
	fileTest(
		[]string{"'foo${bar'"},
		langFile(sglQuoted("foo${bar")),
	),
	fileTest(
		[]string{`"^$1[[:space:]]"`},
		langFile(dblQuoted(
			lit("^"),
			litParamExp("1"),
			lit("[[:space:]]"),
		)),
	),
	fileTest(
		[]string{"'"},
		langErr("1:1: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{`"`},
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{`'\''`},
		langErr("1:4: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{"foo'"},
		langErr("1:4: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{`foo"`},
		langErr("1:4: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{`"foo`},
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{`"foobar\`},
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{`"foo\a`},
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{"'foo' '"},
		langErr("1:7: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{"'foo\n' '"},
		langErr("2:3: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{"echo $'"},
		langErr("1:6: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{`echo $"`},
		langErr("1:6: reached EOF without closing quote `\"`", LangBash|LangMirBSDKorn),
		langErr("1:7: reached EOF without closing quote `\"`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"a=$c\n'"},
		langErr("2:1: reached EOF without closing quote `'`"),
	),
}

// fileTestsParams covers parameter expansions.
var fileTestsParams = []fileTestCase{
	fileTest(
		[]string{`"$foo"`},
		langFile(dblQuoted(litParamExp("foo"))),
	),
	fileTest(
		[]string{`$2foo $3[bar] "ba$4z"`},
		langFile(call(
			word(litParamExp("2"), lit("foo")),
			word(litParamExp("3"), lit("[bar]")),
			word(dblQuoted(lit("ba"), litParamExp("4"), lit("z"))),
		)),
	),
	fileTest(
		[]string{`$@a $*a $#a $$a $?a $!a $-a $0a $30a $_a`},
		langFile(call(
			word(litParamExp("@"), lit("a")),
			word(litParamExp("*"), lit("a")),
			word(litParamExp("#"), lit("a")),
			word(litParamExp("$"), lit("a")),
			word(litParamExp("?"), lit("a")),
			word(litParamExp("!"), lit("a")),
			word(litParamExp("-"), lit("a")),
			word(litParamExp("0"), lit("a")),
			word(litParamExp("3"), lit("0a")),
			word(litParamExp("_a")),
		)),
		// zsh reads $#a as the length of a, and $30 as one parameter.
		langFile(call(
			word(litParamExp("@"), lit("a")),
			word(litParamExp("*"), lit("a")),
			word(&ParamExp{Short: true, Length: true, Param: lit("a")}),
			word(litParamExp("$"), lit("a")),
			word(litParamExp("?"), lit("a")),
			word(litParamExp("!"), lit("a")),
			word(litParamExp("-"), lit("a")),
			word(litParamExp("0"), lit("a")),
			word(litParamExp("30"), lit("a")),
			word(litParamExp("_a")),
		), LangZsh),
	),
	fileTest(
		[]string{`$1[2] $01[2] $30[2] $0[2] 1 $@[2]`},
		langFile(call(
			word(litParamExp("1"), lit("[2]")),
			word(litParamExp("0"), lit("1[2]")),
			word(litParamExp("3"), lit("0[2]")),
			word(litParamExp("0"), lit("[2]")),
			litWord("1"),
			word(litParamExp("@"), lit("[2]")),
		)),
		// zsh does not index positional parameters in the short form,
		// but it does index $0 and special parameters.
		langFile(call(
			word(litParamExp("1"), lit("[2]")),
			word(litParamExp("01"), lit("[2]")),
			word(litParamExp("30"), lit("[2]")),
			word(&ParamExp{Short: true, Param: lit("0"), Index: litWord("2")}),
			litWord("1"),
			word(&ParamExp{Short: true, Param: lit("@"), Index: litWord("2")}),
		), LangZsh),
	),
	fileTest(
		[]string{"$1\\\n0"},
		printsAs("$10"),
		langFile(word(litParamExp("1"), lit("0"))),
		langFile(word(litParamExp("10")), LangZsh),
	),
	fileTest(
		[]string{"\"$1\\\n0\""},
		langFile(dblQuoted(litParamExp("1"), lit("0"))),
		langFile(dblQuoted(litParamExp("10")), LangZsh),
	),
	fileTest(
		[]string{`"$!"`},
		langFile(dblQuoted(litParamExp("!"))),
	),
	fileTest(
		[]string{`"$#" $#"$foo" $#`},
		langFile(call(
			word(dblQuoted(litParamExp("#"))),
			word(litParamExp("#"), dblQuoted(litParamExp("foo"))),
			word(litParamExp("#")),
		)),
	),
	fileTest(
		[]string{`"$+" $+"$foo" $+`},
		langFile(call(
			word(dblQuoted(lit("$"), lit("+"))),
			word(lit("$"), lit("+"), dblQuoted(litParamExp("foo"))),
			word(lit("$"), lit("+")),
		)),
	),
	fileTest(
		[]string{`"$%" $%"$foo" $%foo`},
		langFile(call(
			word(dblQuoted(lit("$"), lit("%"))),
			word(lit("$"), lit("%"), dblQuoted(litParamExp("foo"))),
			word(lit("$"), lit("%foo")),
		)),
	),
	fileTest(
		[]string{`$="$foo" $~"$foo" $^"$foo"`},
		langFile(call(
			word(lit("$"), lit("="), dblQuoted(litParamExp("foo"))),
			word(lit("$"), lit("~"), dblQuoted(litParamExp("foo"))),
			word(lit("$"), lit("^"), dblQuoted(litParamExp("foo"))),
		)),
	),
	fileTest(
		[]string{`$`, `$ #`},
		langFile(litWord("$")),
	),
	fileTest(
		[]string{`${@} ${*} ${#} ${$} ${?} ${!} ${0} ${29} ${-}`},
		langFile(call(
			word(&ParamExp{Param: lit("@")}),
			word(&ParamExp{Param: lit("*")}),
			word(&ParamExp{Param: lit("#")}),
			word(&ParamExp{Param: lit("$")}),
			word(&ParamExp{Param: lit("?")}),
			word(&ParamExp{Param: lit("!")}),
			word(&ParamExp{Param: lit("0")}),
			word(&ParamExp{Param: lit("29")}),
			word(&ParamExp{Param: lit("-")}),
		)),
	),
	fileTest(
		[]string{`${#$} ${#@} ${#*} ${##}`},
		langFile(call(
			word(&ParamExp{Length: true, Param: lit("$")}),
			word(&ParamExp{Length: true, Param: lit("@")}),
			word(&ParamExp{Length: true, Param: lit("*")}),
			word(&ParamExp{Length: true, Param: lit("#")}),
		)),
	),
	fileTest(
		[]string{`${foo}`},
		langFile(&ParamExp{Param: lit("foo")}),
	),
	fileTest(
		[]string{"${@}", "${\\\n@}"},
		langFile(&ParamExp{Param: lit("@")}),
	),
	fileTest(
		[]string{`${}`},
		langErr("1:3: invalid parameter name"),
		langFile(&ParamExp{}, LangZsh),
	),
	fileTest(
		[]string{`${foo}"bar"`},
		langFile(word(
			&ParamExp{Param: lit("foo")},
			dblQuoted(lit("bar")),
		)),
	),
	fileTest(
		[]string{`$a/b $a-b $a:b $a}b $a]b $a.b $a,b $a*b $a_b $a2b`},
		langFile(call(
			word(litParamExp("a"), lit("/b")),
			word(litParamExp("a"), lit("-b")),
			word(litParamExp("a"), lit(":b")),
			word(litParamExp("a"), lit("}b")),
			word(litParamExp("a"), lit("]b")),
			word(litParamExp("a"), lit(".b")),
			word(litParamExp("a"), lit(",b")),
			word(litParamExp("a"), lit("*b")),
			word(litParamExp("a_b")),
			word(litParamExp("a2b")),
		)),
	),
	fileTest(
		[]string{`$aàb $àb $,b`},
		langFile(call(
			word(litParamExp("a"), lit("àb")),
			word(lit("$"), lit("àb")),
			word(lit("$"), lit(",b")),
		)),
	),
	fileTest(
		[]string{"$à", "$\\\nà", "$\\\r\nà"},
		langFile(word(lit("$"), lit("à"))),
	),
	fileTest(
		[]string{"$foobar", "$foo\\\nbar"},
		langFile(call(
			word(litParamExp("foobar")),
		)),
	),
	fileTest(
		[]string{"$foo\\bar"},
		langFile(call(
			word(litParamExp("foo"), lit("\\bar")),
		)),
	),
	fileTest(
		[]string{`echo -e "$foo\nbar"`},
		langFile(call(
			litWord("echo"), litWord("-e"),
			word(dblQuoted(
				litParamExp("foo"), lit(`\nbar`),
			)),
		)),
	),
	fileTest(
		[]string{`${foo-bar}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op:   DefaultUnset,
				Word: litWord("bar"),
			},
		}),
	),
	fileTest(
		[]string{`${foo+}"bar"`},
		langFile(word(
			&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: AlternateUnset},
			},
			dblQuoted(lit("bar")),
		)),
	),
	fileTest(
		[]string{`${foo:=<"bar"}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op:   AssignUnsetOrNull,
				Word: word(lit("<"), dblQuoted(lit("bar"))),
			},
		}),
	),
	fileTest(
		[]string{
			"${foo:=b${c}$(d)}",
			"${foo:=b${c}`d`}",
		},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op: AssignUnsetOrNull,
				Word: word(
					lit("b"),
					&ParamExp{Param: lit("c")},
					cmdSubst(litStmt("d")),
				),
			},
		}),
	),
	fileTest(
		[]string{`${foo?"${bar}"}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op: ErrorUnset,
				Word: word(dblQuoted(
					&ParamExp{Param: lit("bar")},
				)),
			},
		}),
	),
	fileTest(
		[]string{`${foo:?bar1 bar2}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op:   ErrorUnsetOrNull,
				Word: litWord("bar1 bar2"),
			},
		}),
	),
	fileTest(
		[]string{`${a:+b}${a:-b}${a=b}`},
		langFile(word(
			&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   AlternateUnsetOrNull,
					Word: litWord("b"),
				},
			},
			&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   DefaultUnsetOrNull,
					Word: litWord("b"),
				},
			},
			&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   AssignUnset,
					Word: litWord("b"),
				},
			},
		)),
	),
	fileTest(
		[]string{`${3:-'$x'}`},
		langFile(&ParamExp{
			Param: lit("3"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(sglQuoted("$x")),
			},
		}),
	),
	fileTest(
		[]string{`"${3:-'$x'}"`},
		langFile(dblQuoted(&ParamExp{
			Param: lit("3"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(lit("'"), litParamExp("x"), lit("'")),
			},
		})),
	),
	fileTest(
		[]string{`"${a:-'}'}"`},
		langFile(dblQuoted(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: litWord("'"),
			},
		}, lit("'}"))),
	),
	fileTest(
		[]string{`"${a#'x'}"`},
		langFile(dblQuoted(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   RemSmallPrefix,
				Word: word(sglQuoted("x")),
			},
		})),
	),
	fileTest(
		[]string{`"${a#$'x'}"`},
		langFile(dblQuoted(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   RemSmallPrefix,
				Word: word(sglDQuoted("x")),
			},
		})),
	),
	fileTest(
		[]string{`"${a:-$'x'}"`},
		langFile(dblQuoted(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(sglDQuoted("x")),
			},
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(dblQuoted(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(lit("$"), lit("'x'")),
			},
		}), LangPOSIX),
	),
	fileTest(
		[]string{`${@:-$x}`},
		langFile(&ParamExp{
			Param: lit("@"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(litParamExp("x")),
			},
		}),
	),
	fileTest(
		[]string{`${var#*'="'}`},
		langFile(&ParamExp{
			Param: lit("var"),
			Exp: &Expansion{
				Op:   RemSmallPrefix,
				Word: word(lit("*"), sglQuoted(`="`)),
			},
		}),
	),
	fileTest(
		[]string{`${var/'a'/b'c'd}`},
		langFile(&ParamExp{
			Param: lit("var"),
			Repl: &Replace{
				Orig: word(sglQuoted("a")),
				With: word(lit("b"), sglQuoted("c"), lit("d")),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo%bar}${foo%%bar*}`},
		langFile(word(
			&ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   RemSmallSuffix,
					Word: litWord("bar"),
				},
			},
			&ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   RemLargeSuffix,
					Word: litWord("bar*"),
				},
			},
		)),
	),
	fileTest(
		[]string{`${3#bar}${-##bar*}`},
		langFile(word(
			&ParamExp{
				Param: lit("3"),
				Exp: &Expansion{
					Op:   RemSmallPrefix,
					Word: litWord("bar"),
				},
			},
			&ParamExp{
				Param: lit("-"),
				Exp: &Expansion{
					Op:   RemLargePrefix,
					Word: litWord("bar*"),
				},
			},
		)),
	),
	fileTest(
		[]string{`${foo%?}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Exp: &Expansion{
				Op:   RemSmallSuffix,
				Word: litWord("?"),
			},
		}),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:#bar}"},
		langErr("2:11: ${name:#arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			&CallExpr{Assigns: litAssigns("foo=force_expansion")},
			call(litWord("echo"), word(&ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   MatchEmpty,
					Word: litWord("bar"),
				},
			})),
		), LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh ignores a colon before #, ##, %, and %%"),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:|bar}"},
		langErr("2:11: ${name:|arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			&CallExpr{Assigns: litAssigns("foo=force_expansion")},
			call(litWord("echo"), word(&ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   ArrayExclude,
					Word: litWord("bar"),
				},
			})),
		), LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:*bar}"},
		langErr("2:11: ${name:*arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			&CallExpr{Assigns: litAssigns("foo=force_expansion")},
			call(litWord("echo"), word(&ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   ArrayIntersect,
					Word: litWord("bar"),
				},
			})),
		), LangZsh),
	),
	fileTest(
		[]string{`${foo[1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("1"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[ 1 ]}`},
		printsAs(`${foo[1]}`),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("1"),
		}, LangBash|LangMirBSDKorn),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord(" 1 "),
		}, LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$foo[1]`},
		langFile(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: litWord("1"),
		}, LangZsh),
		langFile(word(litParamExp("foo"), lit("[1]")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`a$foo[1]b`},
		langFile(word(lit("a"), litParamExp("foo"), lit("[1]b"))),
		langFile(word(
			lit("a"),
			&ParamExp{
				Short: true,
				Param: lit("foo"),
				Index: litWord("1"),
			},
			lit("b"),
		), LangZsh),
	),
	fileTest(
		[]string{`"a$foo[1]b"`},
		langFile(dblQuoted(
			lit("a"),
			&ParamExp{
				Short: true,
				Param: lit("foo"),
				Index: litWord("1"),
			},
			lit("b"),
		), LangZsh),
		langFile(dblQuoted(lit("a"), litParamExp("foo"), lit("[1]b")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${foo[1,3]}`, `${foo[ 1 , 3 ]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Comma,
				X:  litWord("1"),
				Y:  litWord("3"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[1,3]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("1,3"),
		}, LangZsh),
	),
	fileTest(
		[]string{`${foo[ 1 , 3 ]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord(" 1 , 3 "),
		}, LangZsh),
	),
	fileTest(
		[]string{`${var[1][2]}`},
		langFile(&ParamExp{
			Param:      lit("var"),
			Index:      litWord("1"),
			Subscripts: []ArithmExpr{litWord("2")},
		}, LangZsh),
		langErr("1:9: multiple subscripts are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${var[(r)f*][1,2][-1]:-x}`},
		langFile(&ParamExp{
			Param: lit("var"),
			Index: &FlagsArithm{
				Flags: lit("r"),
				X:     litWord("f*"),
			},
			Subscripts: []ArithmExpr{litWord("1,2"), litWord("-1")},
			Exp:        &Expansion{Op: DefaultUnsetOrNull, Word: litWord("x")},
		}, LangZsh),
		langErr("1:7: subscript flags are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${var[1][2]:u}`},
		langFile(&ParamExp{
			Param:      lit("var"),
			Index:      litWord("1"),
			Subscripts: []ArithmExpr{litWord("2")},
			Modifiers:  []*Lit{lit("u")},
		}, LangZsh),
		langErr("1:9: multiple subscripts are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${a:(1):(2)}`},
		langFile(&ParamExp{
			Param: lit("a"),
			Slice: &Slice{
				Offset: parenArit(litWord("1")),
				Length: parenArit(litWord("2")),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:4: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${args[cmd,#]}`},
		langFile(&ParamExp{
			Param: lit("args"),
			Index: &BinaryArithm{
				Op: Comma,
				X:  litWord("cmd"),
				Y:  litWord("#"),
			},
		}, LangBash|LangMirBSDKorn),
		langFile(&ParamExp{
			Param: lit("args"),
			Index: litWord("cmd,#"),
		}, LangZsh),
		langErr("1:7: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[1,-1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Comma,
				X:  litWord("1"),
				Y: &UnaryArithm{
					Op: Minus,
					X:  litWord("1"),
				},
			},
		}, LangBash|LangMirBSDKorn),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("1,-1"),
		}, LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${@[-1]}`},
		langFile(&ParamExp{
			Param: lit("@"),
			Index: litWord("-1"),
		}, LangZsh),
		langErr("1:4: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:4: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${*[-1]}`},
		langFile(&ParamExp{
			Param: lit("*"),
			Index: litWord("-1"),
		}, LangZsh),
		langErr("1:4: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:4: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$foo[1,3]`},
		langFile(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: litWord("1,3"),
		}, LangZsh),
		langFile(word(litParamExp("foo"), lit("[1,3]")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${signals[(i)QUIT]}`},
		langFile(&ParamExp{
			Param: lit("signals"),
			Index: &FlagsArithm{
				Flags: lit("i"),
				X:     litWord("QUIT"),
			},
		}, LangZsh),
		langErr("1:11: subscript flags are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:10: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${ZSH_VERSION[(s:.:w)2]}`},
		langFile(&ParamExp{
			Param: lit("ZSH_VERSION"),
			Index: &FlagsArithm{
				Flags: lit("s:.:w"),
				X:     litWord("2"),
			},
		}, LangZsh),
		langErr("1:15: reached `:` without matching `(` with `)`", LangBash|LangMirBSDKorn),
		langErr("1:14: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$foo[(r)pattern]`},
		langFile(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: &FlagsArithm{
				Flags: lit("r"),
				X:     litWord("pattern"),
			},
		}, LangZsh),
		langErr("1:1: invalid func name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${array[(i)]}`},
		langFile(&ParamExp{
			Param: lit("array"),
			Index: &FlagsArithm{
				Flags: lit("i"),
			},
		}, LangZsh),
		langFile(&ParamExp{Param: lit("array"), Index: parenArit(litWord("i"))}, LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${array[(i)--]}`},
		langFile(&ParamExp{
			Param: lit("array"),
			Index: &FlagsArithm{
				Flags: lit("i"),
				X:     litWord("--"),
			},
		}, LangZsh),
		langErr("1:12: `--` must follow a name", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh only checks the subscript when expanding it"),
	),
	fileTest(
		[]string{`${array[(R)/*]}`},
		langFile(&ParamExp{
			Param: lit("array"),
			Index: &FlagsArithm{
				Flags: lit("R"),
				X:     litWord("/*"),
			},
		}, LangZsh),
		langErr("1:12: `/` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${array[(i)&]}`},
		langFile(&ParamExp{
			Param: lit("array"),
			Index: &FlagsArithm{
				Flags: lit("i"),
				X:     litWord("&"),
			},
		}, LangZsh),
		langErr("1:12: `&` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(r)ab,(r)cd]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &FlagsArithm{
				Flags: lit("r"),
				X:     litWord("ab,(r)cd"),
			},
		}, LangZsh),
		langErr("1:7: subscript flags are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(n:2:)4]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &FlagsArithm{
				Flags: lit("n:2:"),
				X:     litWord("4"),
			},
		}, LangZsh),
		langErr("1:7: reached `:` without matching `(` with `)`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(1+1)*2]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("(1+1)*2"),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Mul,
				X:  parenArit(&BinaryArithm{Op: Add, X: litWord("1"), Y: litWord("1")}),
				Y:  litWord("2"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(1+1)*$x]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(lit("(1+1)*"), litParamExp("x")),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Mul,
				X:  parenArit(&BinaryArithm{Op: Add, X: litWord("1"), Y: litWord("1")}),
				Y:  word(litParamExp("x")),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"${foo[a\\\nb]}"},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(lit("a"), lit("b")),
		}, LangZsh),
		langFile(&ParamExp{Param: lit("foo"), Index: litWord("ab")}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(e)*]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &FlagsArithm{
				Flags: lit("e"),
				X:     litWord("*"),
			},
		}, LangZsh),
		langErr("1:10: `*` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[-1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &UnaryArithm{
				Op: Minus,
				X:  litWord("1"),
			},
		}, LangBash|LangMirBSDKorn),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("-1"),
		}, LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[i + 1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("i + 1"),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{Op: Add, X: litWord("i"), Y: litWord("1")},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[foo-bar]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("foo-bar"),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{Op: Sub, X: litWord("foo"), Y: litWord("bar")},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$foo[foo-bar]`},
		langFile(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: litWord("foo-bar"),
		}, LangZsh),
		langFile(word(litParamExp("foo"), lit("[foo-bar]")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${foo[foo:bar]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("foo:bar"),
		}, LangZsh),
		langErr("1:10: ternary operator missing `?` before `:`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[foo bar]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("foo bar"),
		}, LangZsh),
		langErr("1:11: not a valid arithmetic operator: `bar`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		// A period can be part of an associative array key.
		[]string{`${foo[a.b]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("a.b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[.a]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord(".a"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo[a.b]=1"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("foo"),
			Index: litWord("a.b"),
			Value: litWord("1"),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("foo[a.b]=1"), LangPOSIX),
	),
	fileTest(
		[]string{`${foo[x?y!z]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("x?y!z"),
		}, LangZsh),
		langErr("1:8: ternary operator missing `:` after `?`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[a\]b]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord(`a\]b`),
		}, LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[a[b]c]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("a[b]c"),
		}, LangZsh),
		langErr("1:11: not a valid arithmetic operator: `c`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo["k"]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord(`"k"`),
		}, LangZsh),
		langFile(&ParamExp{Param: lit("foo"), Index: word(dblQuoted(lit("k")))}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$k-1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(litParamExp("k"), lit("-1")),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{Op: Sub, X: word(litParamExp("k")), Y: litWord("1")},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[${k}-1]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(&ParamExp{Param: lit("k")}, lit("-1")),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Sub,
				X:  word(&ParamExp{Param: lit("k")}),
				Y:  litWord("1"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$(cmd)-x]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(cmdSubst(litStmt("cmd")), lit("-x")),
		}, LangZsh),
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: &BinaryArithm{
				Op: Sub,
				X:  word(cmdSubst(litStmt("cmd"))),
				Y:  litWord("x"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$bar[1]]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(&ParamExp{
				Short: true,
				Param: lit("bar"),
				Index: litWord("1"),
			}),
		}, LangZsh),
		langErr("1:11: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[@]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("@"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[*]-etc}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("*"),
			Exp: &Expansion{
				Op:   DefaultUnset,
				Word: litWord("etc"),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[bar]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: litWord("bar"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$bar]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(litParamExp("bar")),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[${bar}]}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Index: word(&ParamExp{Param: lit("bar")}),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo:1}`, `${foo: 1 }`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{Offset: litWord("1")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo:1:2}`, `${foo: 1 : 2 }`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: litWord("1"),
				Length: litWord("2"),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo:a:b}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: litWord("a"),
				Length: litWord("b"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&ParamExp{Param: lit("foo"), Modifiers: lits("a", "b")}, LangZsh),
		flipConfirm(LangZsh, "zsh reads `:a` as a modifier"),
	),
	fileTest(
		[]string{`${foo:1:-2}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: litWord("1"),
				Length: &UnaryArithm{Op: Minus, X: litWord("2")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX), // TODO: zsh -n is buggy here
		flipConfirm(LangZsh, "zsh -n still evaluates the slice, failing as foo is unset"),
	),
	fileTest(
		[]string{`${foo::+3}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Length: &UnaryArithm{Op: Plus, X: litWord("3")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo: -1}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: &UnaryArithm{Op: Minus, X: litWord("1")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo: +2+3}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: &BinaryArithm{
					Op: Add,
					X:  &UnaryArithm{Op: Plus, X: litWord("2")},
					Y:  litWord("3"),
				},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo:a?1:2:3}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: &BinaryArithm{
					Op: TernQuest,
					X:  litWord("a"),
					Y: &BinaryArithm{
						Op: TernColon,
						X:  litWord("1"),
						Y:  litWord("2"),
					},
				},
				Length: litWord("3"),
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&ParamExp{Param: lit("foo"), Modifiers: lits("a?1", "2", "3")}, LangZsh),
		flipConfirm(LangZsh, "zsh reads `:a` as a modifier"),
	),
	fileTest(
		[]string{`${foo/a/b}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{Orig: litWord("a"), With: litWord("b")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"${foo/ /\t}"},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{Orig: litWord(" "), With: litWord("\t")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo/[/]-}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{Orig: litWord("["), With: litWord("]-")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX), // zsh -n reports the unmatched [ as a bad pattern
		flipConfirm(LangZsh, "zsh reads `[/]` in the pattern as a bracket expression"),
	),
	fileTest(
		[]string{`${foo/bar/b/a/r}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl: &Replace{
				Orig: litWord("bar"),
				With: litWord("b/a/r"),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo/$a/$'\''}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl: &Replace{
				Orig: word(litParamExp("a")),
				With: word(sglDQuoted(`\'`)),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo//b1/b2}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl: &Replace{
				All:  true,
				Orig: litWord("b1"),
				With: litWord("b2"),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo//}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo///}`},
		printsAs(`${foo////}`),
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true, Orig: litWord("/")},
		}, LangBash),
	),
	fileTest(
		[]string{`${foo///}`},
		printsAs(`${foo//}`),
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true},
		}, LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo///b/c}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true, Orig: litWord("/b"), With: litWord("c")},
		}, LangBash),
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true, With: litWord("b/c")},
		}, LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo/-//}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{Orig: litWord("-"), With: litWord("/")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo//#/}`, `${foo//#}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true, Orig: litWord("#")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo//[42]/}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Repl:  &Replace{All: true, Orig: litWord("[42]")},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${a^b} ${a^^b} ${a,b} ${a,,b}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   UpperFirst,
					Word: litWord("b"),
				},
			}),
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   UpperAll,
					Word: litWord("b"),
				},
			}),
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   LowerFirst,
					Word: litWord("b"),
				},
			}),
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   LowerAll,
					Word: litWord("b"),
				},
			}),
		), LangBash),
		langErr("1:4: this expansion operator is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{`${a@E} ${b@a} ${@@Q} ${!ref@P}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("E"),
				},
			}),
			word(&ParamExp{
				Param: lit("b"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("a"),
				},
			}),
			word(&ParamExp{
				Param: lit("@"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("Q"),
				},
			}),
			word(&ParamExp{
				Excl:  true,
				Param: lit("ref"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("P"),
				},
			}),
		), LangBash),
		langErr("1:4: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langErr("1:5: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`${a@K} ${b@k}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("K"),
				},
			}),
			word(&ParamExp{
				Param: lit("b"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("k"),
				},
			}),
		), LangBash),
		langErr("1:4: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langErr("1:5: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`${a@Q} ${b@#}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("a"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("Q"),
				},
			}),
			word(&ParamExp{
				Param: lit("b"),
				Exp: &Expansion{
					Op:   OtherParamOps,
					Word: litWord("#"),
				},
			}),
		), LangMirBSDKorn),
		langErr("1:12: this expansion operator is a mksh feature; tried parsing as LANG", LangBash),
		langErr("1:4: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangBash, "bash only rejects `${b@#}` when b is set"),
	),
	fileTest(
		[]string{`${#foo}`},
		langFile(&ParamExp{
			Length: true,
			Param:  lit("foo"),
		}),
	),
	fileTest(
		[]string{`${%foo}`},
		langFile(&ParamExp{
			Width: true,
			Param: lit("foo"),
		}, LangMirBSDKorn),
		langErr("1:1: `${%foo}` is a mksh feature; tried parsing as LANG", LangBash|LangPOSIX|LangZsh),
		flipConfirm(LangZsh, "zsh expands `${%foo}` to nothing rather than failing"),
	),
	fileTest(
		[]string{`${!foo} ${!bar[@]}`},
		langFile(call(
			word(&ParamExp{
				Excl:  true,
				Param: lit("foo"),
			}),
			word(&ParamExp{
				Excl:  true,
				Param: lit("bar"),
				Index: litWord("@"),
			}),
		), LangBash|LangMirBSDKorn),
		langErr("1:1: `${!foo}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${!foo*} ${!bar@}`},
		langFile(call(
			word(&ParamExp{
				Excl:  true,
				Param: lit("foo"),
				Names: NamesPrefix,
			}),
			word(&ParamExp{
				Excl:  true,
				Param: lit("bar"),
				Names: NamesPrefixWords,
			}),
		), LangBash),
		langErr("1:1: `${!foo}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langErr("1:1: `${!foo*}` is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`${#?}`},
		langFile(call(
			word(&ParamExp{Length: true, Param: lit("?")}),
		)),
	),
	fileTest(
		[]string{`${#-foo} ${#?bar}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("#"),
				Exp: &Expansion{
					Op:   DefaultUnset,
					Word: litWord("foo"),
				},
			}),
			word(&ParamExp{
				Param: lit("#"),
				Exp: &Expansion{
					Op:   ErrorUnset,
					Word: litWord("bar"),
				},
			}),
		)),
		langErr("1:5: `-` cannot be followed by a word", LangZsh),
	),
	fileTest(
		[]string{`${#-:-x} ${#?/0/ab} $#-x $#?x`},
		langFile(call(
			word(&ParamExp{Param: lit("#"), Exp: &Expansion{Op: DefaultUnset, Word: litWord(":-x")}}),
			word(&ParamExp{Param: lit("#"), Exp: &Expansion{Op: ErrorUnset, Word: litWord("/0/ab")}}),
			word(&ParamExp{Short: true, Param: lit("#")}, lit("-x")),
			word(&ParamExp{Short: true, Param: lit("#")}, lit("?x")),
		), LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(
			word(&ParamExp{Length: true, Param: lit("-"), Exp: &Expansion{Op: DefaultUnsetOrNull, Word: litWord("x")}}),
			word(&ParamExp{Length: true, Param: lit("?"), Repl: &Replace{Orig: litWord("0"), With: litWord("ab")}}),
			word(&ParamExp{Short: true, Length: true, Param: lit("-")}, lit("x")),
			word(&ParamExp{Short: true, Length: true, Param: lit("?")}, lit("x")),
		), LangZsh),
	),
	fileTest(
		[]string{`${=#a} ${~#a} ${^#a} ${=+a}`},
		langErr("1:3: invalid parameter name", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(
			word(&ParamExp{Split: OptOn, Length: true, Param: lit("a")}),
			word(&ParamExp{GlobSubst: OptOn, Length: true, Param: lit("a")}),
			word(&ParamExp{RcExpand: OptOn, Length: true, Param: lit("a")}),
			word(&ParamExp{Split: OptOn, IsSet: true, Param: lit("a")}),
		), LangZsh),
	),
	fileTest(
		[]string{`${##x} ${###} ${##-}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("#"),
				Exp:   &Expansion{Op: RemSmallPrefix, Word: litWord("x")},
			}),
			word(&ParamExp{
				Param: lit("#"),
				Exp:   &Expansion{Op: RemLargePrefix},
			}),
			word(&ParamExp{
				Param: lit("#"),
				Exp:   &Expansion{Op: RemSmallPrefix, Word: litWord("-")},
			}),
		)),
	),
	// `$!` with an operator, as POSIX has no `${!name}`;
	// bash reads `${!#}` as `${!foo}`, and rejects `${!?x}` and `${!#x}`.
	fileTest(
		[]string{`${!-x} ${!-}`},
		langFile(call(
			word(&ParamExp{
				Param: lit("!"),
				Exp:   &Expansion{Op: DefaultUnset, Word: litWord("x")},
			}),
			word(&ParamExp{
				Param: lit("!"),
				Exp:   &Expansion{Op: DefaultUnset},
			}),
		)),
	),
	fileTest(
		[]string{`${!?x} ${!#x}`},
		langErr("1:5: `?` cannot be followed by a word", LangBash),
		langFile(call(
			word(&ParamExp{
				Param: lit("!"),
				Exp:   &Expansion{Op: ErrorUnset, Word: litWord("x")},
			}),
			word(&ParamExp{
				Param: lit("!"),
				Exp:   &Expansion{Op: RemSmallPrefix, Word: litWord("x")},
			}),
		), LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{`${!#}`},
		langFile(&ParamExp{Excl: true, Param: lit("#")}, LangBash),
		langFile(&ParamExp{
			Param: lit("!"),
			Exp:   &Expansion{Op: RemSmallPrefix},
		}, LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{`"${foo}"`},
		langFile(dblQuoted(&ParamExp{Param: lit("foo")})),
	),
	fileTest(
		[]string{`"${foo}>"`},
		langFile(dblQuoted(
			&ParamExp{Param: lit("foo")},
			lit(">"),
		)),
	),
	fileTest(
		[]string{"foo$bar"},
		langFile(word(lit("foo"), litParamExp("bar"))),
	),
	fileTest(
		[]string{"foo${bar}"},
		langFile(word(lit("foo"), &ParamExp{Param: lit("bar")})),
	),
	fileTest(
		[]string{`echo ${a["x y"]}`},
		langFile(call(litWord("echo"), word(&ParamExp{
			Param: lit("a"),
			Index: word(dblQuoted(lit("x y"))),
		})), LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("a"), Index: litWord(`"x y"`)}),
		), LangZsh),
	),
	fileTest(
		[]string{"${+foo}"},
		langFile(&ParamExp{
			IsSet: true,
			Param: lit("foo"),
		}, LangZsh),
		langErr("1:1: `${+foo}` is a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$+foo $#bar"},
		langFile(call(
			word(&ParamExp{
				Short: true,
				IsSet: true,
				Param: lit("foo"),
			}),
			word(&ParamExp{
				Short:  true,
				Length: true,
				Param:  lit("bar"),
			}),
		), LangZsh),
		langFile(call(word(lit("$"), lit("+foo")), word(litParamExp("#"), lit("bar"))), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${${foo#head}%tail}"},
		langFile(&ParamExp{
			NestedParam: &ParamExp{
				Param: lit("foo"),
				Exp: &Expansion{
					Op:   RemSmallPrefix,
					Word: litWord("head"),
				},
			},
			Exp: &Expansion{
				Op:   RemSmallSuffix,
				Word: litWord("tail"),
			},
		}, LangZsh),
		langErr("1:3: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${#"${foo}"}`},
		langFile(&ParamExp{
			Length:      true,
			NestedParam: dblQuoted(&ParamExp{Param: lit("foo")}),
		}, LangZsh),
		langErr("1:5: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh only reads # as the length flag before a name or $, not a quote"),
	),
	fileTest(
		[]string{"${$(echo footail)%tail}"},
		langFile(&ParamExp{
			NestedParam: cmdSubst(litStmt("echo", "footail")),
			Exp: &Expansion{
				Op:   RemSmallSuffix,
				Word: litWord("tail"),
			},
		}, LangZsh),
		langErr("1:3: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${foo:u}"},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{Offset: litWord("u")},
		}, LangBash|LangMirBSDKorn),
		langFile(&ParamExp{
			Param:     lit("foo"),
			Modifiers: lits("u"),
		}, LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"${foo:t5:h2:l}"},
		langFile(&ParamExp{
			Param:     lit("foo"),
			Modifiers: lits("t5", "h2", "l"),
		}, LangZsh),
		langErr("1:12: ternary operator missing `?` before `:`", LangBash|LangMirBSDKorn),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash, "bash only evaluates the offset when foo is set"),
	),
	fileTest(
		[]string{"$${foo}"},
		langFile(word(
			litParamExp("$"),
			lit("{foo}"),
		)),
	),
	fileTest(
		[]string{"${=foo}"},
		langFile(&ParamExp{
			Split: OptOn,
			Param: lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${~foo}"},
		langFile(&ParamExp{
			GlobSubst: OptOn,
			Param:     lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${^foo}"},
		langFile(&ParamExp{
			RcExpand: OptOn,
			Param:    lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${==foo}"},
		langFile(&ParamExp{
			Split: OptOff,
			Param: lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${~~foo}"},
		langFile(&ParamExp{
			GlobSubst: OptOff,
			Param:     lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${^^foo}"},
		langFile(&ParamExp{
			RcExpand: OptOff,
			Param:    lit("foo"),
		}, LangZsh),
		langErr("1:3: invalid parameter name", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$=foo $^bar $~baz"},
		langFile(call(
			word(&ParamExp{
				Short: true,
				Split: OptOn,
				Param: lit("foo"),
			}),
			word(&ParamExp{
				Short:    true,
				RcExpand: OptOn,
				Param:    lit("bar"),
			}),
			word(&ParamExp{
				Short:     true,
				GlobSubst: OptOn,
				Param:     lit("baz"),
			}),
		), LangZsh),
		langFile(call(
			word(lit("$"), lit("=foo")),
			word(lit("$"), lit("^bar")),
			word(lit("$"), lit("~baz")),
		), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${(o)=items}"},
		langFile(&ParamExp{
			Flags: lit("o"),
			Split: OptOn,
			Param: lit("items"),
		}, LangZsh),
		langErr("1:1: parameter expansion flags are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${(aO)foo} ${(s/x/)foo}"},
		langFile(call(
			word(&ParamExp{
				Flags: lit("aO"),
				Param: lit("foo"),
			}),
			word(&ParamExp{
				Flags: lit("s/x/"),
				Param: lit("foo"),
			}),
		), LangZsh),
		langErr("1:1: parameter expansion flags are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`${:-word}`},
		langErr("1:3: invalid parameter name"),
		langFile(&ParamExp{
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: litWord("word"),
			},
		}, LangZsh),
	),
	fileTest(
		[]string{`${:+word}`},
		langErr("1:3: invalid parameter name"),
		langFile(&ParamExp{
			Exp: &Expansion{
				Op:   AlternateUnsetOrNull,
				Word: litWord("word"),
			},
		}, LangZsh),
	),
	fileTest(
		[]string{`${(%):-%N}`},
		langFile(&ParamExp{
			Flags: lit("%"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: word(lit("%N")),
			},
		}, LangZsh),
		langErr("1:1: parameter expansion flags are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${foo"},
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	fileTest(
		[]string{"echo ${à}"},
		langErr("1:8: invalid parameter name"),
		langErr("1:8: not a valid parameter expansion operator: `à`", LangZsh), // not great, but seems like an edge case
		flipConfirm(LangZsh, "zsh allows non-ASCII letters in names"),
	),
	fileTest(
		[]string{"echo ${1a}"},
		langErr("1:8: invalid parameter name"),
		flipConfirm(LangPOSIX, "yash expands `${1a}` to nothing"),
	),
	fileTest(
		[]string{"echo ${foo-bar"},
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	fileTest(
		[]string{`echo "foo${bar"`},
		langErr("1:15: not a valid parameter expansion operator: `\"`"),
	),
	fileTest(
		[]string{"echo ${%"},
		langErr("1:6: `${%foo}` is a mksh feature; tried parsing as LANG"),
		langErr("1:9: invalid parameter name", LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${+"},
		langErr("1:6: `${+foo}` is a zsh feature; tried parsing as LANG"),
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh),
	),
	fileTest(
		[]string{"echo ${#${"},
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG"),
		langErr("1:9: reached EOF without matching `${` with `}`", LangZsh),
	),
	fileTest(
		[]string{"echo ${#$("},
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG"),
		langErr("1:9: reached EOF without matching `$(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"echo ${("},
		langErr("1:6: parameter expansion flags are a zsh feature; tried parsing as LANG"),
		langErr("1:8: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"echo $$(foo)"},
		langErr("1:8: a command can only contain words and redirects; encountered `(`", LangPOSIX|LangBash|LangMirBSDKorn),
		langFile(call(litWord("echo"), word(litParamExp("$"), lit("(foo)"))), LangZsh),
	),
	fileTest(
		[]string{"echo ${##"},
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	fileTest(
		[]string{"echo ${#<}"},
		langErr("1:9: not a valid parameter expansion operator: `<`"),
	),
	fileTest(
		[]string{"echo ${%<}"},
		langErr("1:8: invalid parameter name", LangMirBSDKorn|LangBash|LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Exp: &Expansion{Op: RemSmallSuffix, Word: litWord("<")}}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${!<}"},
		langErr("1:9: not a valid parameter expansion operator: `<`", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${@foo}"},
		langErr("1:9: `@` cannot be followed by a word"),
	),
	fileTest(
		[]string{"echo ${$needbraces}"},
		langErr("1:9: `$` cannot be followed by a word"),
	),
	fileTest(
		[]string{"echo ${?foo}"},
		langErr("1:9: `?` cannot be followed by a word"),
	),
	fileTest(
		[]string{"echo ${-foo}"},
		langErr("1:9: `-` cannot be followed by a word"),
	),
	fileTest(
		[]string{`echo ${"bad"}`},
		langErr("1:6: invalid nested parameter expansion", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`echo ${"$needbraces"}`},
		langErr("1:10: `$` cannot be followed by a word", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`echo ${"${foo}}`},
		langErr("1:8: reached `}` without closing quote `\"`", LangZsh),
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`echo ${"${foo}bad"}`},
		langErr("1:6: invalid nested parameter expansion", LangZsh),
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${${nested}foo}"},
		langErr("1:17: nested parameter expansion cannot be followed by a word", LangZsh),
		langErr("1:8: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${@[@]} ${@[*]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("@"), Index: litWord("@")}),
			word(&ParamExp{Param: lit("@"), Index: litWord("*")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${${nested}[@]"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh),
		langErr("1:8: nested parameter expansions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${*[@]} ${*[*]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("*"), Index: litWord("@")}),
			word(&ParamExp{Param: lit("*"), Index: litWord("*")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${#[x]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("#"), Index: litWord("x")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${$[0]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("$"), Index: litWord("0")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${?[@]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("?"), Index: litWord("@")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${2[@]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("2"), Index: litWord("@")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${foo*}"},
		langErr("1:11: not a valid parameter expansion operator: `*`", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo;}"},
		langErr("1:11: not a valid parameter expansion operator: `;`", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo!}"},
		langErr("1:11: not a valid parameter expansion operator: `!`", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${#foo:-bar}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length: true,
			Param:  lit("foo"),
			Exp:    &Expansion{Op: DefaultUnsetOrNull, Word: litWord("bar")},
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${#foo:#bar}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length: true,
			Param:  lit("foo"),
			Exp:    &Expansion{Op: MatchEmpty, Word: litWord("bar")},
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${#foo/a/b}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length: true,
			Param:  lit("foo"),
			Repl:   &Replace{Orig: litWord("a"), With: litWord("b")},
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${#foo:1:2}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length: true,
			Param:  lit("foo"),
			Slice:  &Slice{Offset: litWord("1"), Length: litWord("2")},
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${#foo:t}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length:    true,
			Param:     lit("foo"),
			Modifiers: lits("t"),
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${%foo:1:3}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangMirBSDKorn),
		langErr("1:6: `${%foo}` is a mksh feature; tried parsing as LANG", LangBash|LangPOSIX|LangZsh),
		flipConfirm(LangZsh, "zsh expands `${%foo}` to nothing rather than failing"),
	),
	fileTest(
		[]string{"echo ${#foo%x}"},
		langErr("1:12: cannot combine multiple parameter expansion operators", LangMirBSDKorn|LangBash|LangPOSIX),
		langFile(call(litWord("echo"), word(&ParamExp{
			Length: true,
			Param:  lit("foo"),
			Exp:    &Expansion{Op: RemSmallSuffix, Word: litWord("x")},
		})), LangZsh),
	),
	fileTest(
		[]string{"echo ${foo[1 2]}"},
		langErr("1:14: not a valid arithmetic operator: `2`", LangBash|LangMirBSDKorn),
		langErr("1:11: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Param: lit("foo"), Index: litWord("1 2")}),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${foo[}"},
		langErr("1:11: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:11: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:11: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo[a[b]}"},
		langErr("1:11: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:11: reached `}` without matching `[` with `]`", LangBash|LangMirBSDKorn),
		langErr("1:11: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo]}"},
		langErr("1:11: not a valid parameter expansion operator: `]`", LangBash|LangMirBSDKorn|LangZsh|LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo[]}"},
		langErr("1:11: `[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh evaluates an empty subscript as 0"),
	),
	fileTest(
		[]string{"echo ${a/\n"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:9: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${a/''"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:9: search and replace is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${a-\n"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo:"},
		langErr("1:11: `:` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo:1 2}"},
		langErr("1:35: not a valid arithmetic operator: `2`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:32: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo:1"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo:1:"},
		langErr("1:13: `:` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo:1:2"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		// A slice is always arithmetic, unlike a subscript such as ${foo[1,#]}.
		[]string{"echo ${foo:1:#2}"},
		langErr("1:13: `:` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "bash, mksh, and zsh only fail at expansion time"),
	),
	fileTest(
		[]string{"echo ${foo:h"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:11: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo ${foo,"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash),
		langErr("1:11: this expansion operator is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@"},
		langErr("1:11: @ expansion operator requires a literal", LangBash|LangMirBSDKorn),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo@}"},
		langErr("1:33: @ expansion operator requires a literal", LangBash|LangMirBSDKorn),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@Q"},
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo@bar}"},
		langErr("1:33: invalid @ expansion operator `bar`", LangBash|LangMirBSDKorn),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{
			"foo=force_expansion; echo ${foo@Q$}",
			"foo=force_expansion; echo ${foo@Q$x}",
			"foo=force_expansion; echo ${foo@Q\"x\"}",
		},
		langErr("1:33: @ expansion operator requires a literal", LangBash|LangMirBSDKorn),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh ignores anything after the operator"),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo@'Q'}"},
		langErr("1:33: @ expansion operator requires a literal", LangBash|LangMirBSDKorn),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${!foo[@]}"},
		langErr("1:6: `${!foo}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{Excl: true, Param: lit("foo"), Index: litWord("@")}),
		), LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${foo,bar}"},
		langErr("1:11: this expansion operator is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: LowerFirst, Word: litWord("bar")},
			}),
		), LangBash),
	),
	fileTest(
		[]string{"echo ${foo@Q}"},
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("Q")},
			}),
		), LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${foo@a}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("a")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@u}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("u")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@A}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("A")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@E}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("E")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@K}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("K")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@k}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("k")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@L}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("L")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@P}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("P")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@U}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(&ParamExp{
				Param: lit("foo"),
				Exp:   &Expansion{Op: OtherParamOps, Word: litWord("U")},
			}),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo@#}"},
		langErr("1:33: this expansion operator is a mksh feature; tried parsing as LANG", LangBash),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		printsAs("foo=force_expansion\necho ${foo@#}"),
		langFile(stmts(
			&CallExpr{
				Assigns: []*Assign{{Name: lit("foo"), Value: litWord("force_expansion")}},
			},
			call(
				litWord("echo"),
				word(&ParamExp{
					Param: lit("foo"),
					Exp:   &Expansion{Op: OtherParamOps, Word: litWord("#")},
				}),
			),
		), LangMirBSDKorn),
	),
}

// fileTestsSubstitutions covers command and process substitutions.
var fileTestsSubstitutions = []fileTestCase{
	fileTest(
		[]string{"$(<foo)", "`<foo`"},
		langFile(cmdSubst(&Stmt{
			Redirs: []*Redirect{{
				Op:   RdrIn,
				Word: litWord("foo"),
			}},
		})),
	),
	fileTest(
		[]string{"foo >(foo)"},
		langFile(call(
			litWord("foo"),
			word(&ProcSubst{
				Op:    CmdOut,
				Stmts: litStmts("foo"),
			}),
		), LangBash|LangZsh),
		langErr("1:5: `>` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo < <(foo)"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op: RdrIn,
				Word: word(&ProcSubst{
					Op:    CmdIn,
					Stmts: litStmts("foo"),
				}),
			}},
		}, LangBash|LangZsh),
		langErr("1:5: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"a<(b) c>(d)"},
		langFile(call(
			word(lit("a"), &ProcSubst{
				Op:    CmdIn,
				Stmts: litStmts("b"),
			}),
			word(lit("c"), &ProcSubst{
				Op:    CmdOut,
				Stmts: litStmts("d"),
			}),
		), LangBash|LangZsh),
		langErr("1:2: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"a <(b)>(c) $(d)<(e)"},
		langFile(call(
			litWord("a"),
			word(
				&ProcSubst{Op: CmdIn, Stmts: litStmts("b")},
				&ProcSubst{Op: CmdOut, Stmts: litStmts("c")},
			),
			word(
				cmdSubst(litStmt("d")),
				&ProcSubst{Op: CmdIn, Stmts: litStmts("e")},
			),
		), LangBash|LangZsh),
		langErr("1:3: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo =(bar)"},
		langErr("1:5: `=(` process substitutions are a zsh feature; tried parsing as LANG"),
		langFile(call(
			litWord("foo"), word(&ProcSubst{
				Op:    CmdInTemp,
				Stmts: litStmts("bar"),
			}),
		), LangZsh),
	),
	fileTest(
		[]string{"$({ foo; })"},
		langFile(cmdSubst(stmt(
			block(litStmt("foo")),
		))),
	),
	fileTest(
		[]string{
			"$( (echo foo bar) )",
			"$( (echo foo bar))",
			"`(echo foo bar)`",
		},
		langFile(cmdSubst(stmt(
			subshell(litStmt("echo", "foo", "bar")),
		))),
	),
	fileTest(
		[]string{"$()"},
		langFile(cmdSubst()),
	),
	fileTest(
		[]string{
			"$(\n\t(a)\n\tb\n)",
			"$( (a); b)",
			"`(a); b`",
		},
		langFile(cmdSubst(
			stmt(subshell(litStmt("a"))),
			litStmt("b"),
		)),
	),
	fileTest(
		[]string{
			`$(echo \')`,
			"`" + `echo \\'` + "`",
		},
		langFile(cmdSubst(litStmt("echo", `\'`))),
	),
	fileTest(
		[]string{
			`$(echo \\)`,
			"`" + `echo \\\\` + "`",
		},
		langFile(cmdSubst(litStmt("echo", `\\`))),
	),
	fileTest(
		// The read buffer ends right after the seventh backslash.
		[]string{strings.Repeat("a", bufSize-14) + " `" + `echo \\\\\\\\` + "`"},
		langFile(call(
			litWord(strings.Repeat("a", bufSize-14)),
			word(cmdSubst(litStmt("echo", `\\\\`))),
		)),
		printsAs(strings.Repeat("a", bufSize-14)+` $(echo \\\\)`),
	),
	fileTest(
		[]string{
			`$(echo '\' 'a\b' "\\" "a\a")`,
			"`" + `echo '\' 'a\\b' "\\\\" "a\a"` + "`",
		},
		langFile(cmdSubst(stmt(call(
			litWord("echo"),
			word(sglQuoted(`\`)),
			word(sglQuoted(`a\b`)),
			word(dblQuoted(lit(`\\`))),
			word(dblQuoted(lit(`a\a`))),
		)))),
	),
	fileTest(
		[]string{
			"$(echo $(x))",
			"`echo \\`x\\``",
		},
		langFile(cmdSubst(stmt(call(
			litWord("echo"),
			word(cmdSubst(litStmt("x"))),
		)))),
	),
	fileTest(
		[]string{
			"$(echo a$(b))",
			"`echo a\\`b\\``",
		},
		langFile(cmdSubst(stmt(call(
			litWord("echo"),
			word(lit("a"), cmdSubst(litStmt("b"))),
		)))),
	),
	fileTest(
		[]string{
			"$($(foo bar))",
			"`\\`foo bar\\``",
		},
		langFile(cmdSubst(stmt(call(
			word(cmdSubst(litStmt("foo", "bar"))),
		)))),
	),
	fileTest(
		[]string{
			"$(case a in b) c ;; esac)",
			"`case a in b) c; esac`",
		},
		langFile(cmdSubst(stmt(&CaseClause{
			Word: litWord("a"),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("b"),
				Stmts:    litStmts("c"),
			}},
		}))),
	),
	// In a backquote command substitution within double quotes,
	// backslashes escape double quotes as well. See issue #1083.
	fileTest(
		[]string{
			`"$(echo "foobar")"`,
			"\"`echo \\\"foobar\\\"`\"",
		},
		langFile(word(dblQuoted(cmdSubst(stmt(call(
			litWord("echo"),
			word(dblQuoted(lit("foobar"))),
		)))))),
	),
	fileTest(
		[]string{
			`"$(echo '"')"`,
			"\"`echo '\\\"'`\"",
		},
		langFile(word(dblQuoted(cmdSubst(stmt(call(
			litWord("echo"),
			word(sglQuoted(`"`)),
		)))))),
	),
	fileTest(
		[]string{"`echo 'a\\\\\\\nb'`"},
		printsAs("$(echo 'a\\b')"),
		langFile(cmdSubst(stmt(call(
			litWord("echo"),
			word(sglQuoted(`a\b`)),
		)))),
	),
	fileTest(
		[]string{"$( (a) | b)"},
		langFile(cmdSubst(
			stmt(&BinaryCmd{
				Op: Pipe,
				X:  stmt(subshell(litStmt("a"))),
				Y:  litStmt("b"),
			}),
		)),
	),
	fileTest(
		[]string{`"$( (foo) )"`},
		langFile(dblQuoted(cmdSubst(stmt(
			subshell(litStmt("foo")),
		)))),
	),
	fileTest(
		[]string{"$({ echo; })", "`{ echo; }`"},
		langFile(cmdSubst(stmt(
			block(litStmt("echo")),
		))),
	),
	fileTest(
		[]string{"$(foo bar)", "`foo bar`"},
		langFile(cmdSubst(litStmt("foo", "bar"))),
	),
	fileTest(
		[]string{"$(foo | bar)", "`foo | bar`"},
		langFile(cmdSubst(
			stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			}),
		)),
	),
	fileTest(
		[]string{"$(foo | >f)", "`foo | >f`"},
		langFile(cmdSubst(
			stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y: &Stmt{Redirs: []*Redirect{{
					Op:   RdrOut,
					Word: litWord("f"),
				}}},
			}),
		)),
	),
	fileTest(
		[]string{"$(foo $(b1 b2))"},
		langFile(cmdSubst(stmt(call(
			litWord("foo"),
			word(cmdSubst(litStmt("b1", "b2"))),
		)))),
	),
	fileTest(
		[]string{"$(foo)", "`fo\\\no`"},
		langFile(cmdSubst(litStmt("foo"))),
	),
	fileTest(
		[]string{"foo $(bar)", "foo `bar`"},
		langFile(call(
			litWord("foo"),
			word(cmdSubst(litStmt("bar"))),
		)),
	),
	fileTest(
		[]string{"$(foo 'bar')", "`foo 'bar'`"},
		langFile(cmdSubst(stmt(call(
			litWord("foo"),
			word(sglQuoted("bar")),
		)))),
	),
	fileTest(
		[]string{`$(foo "bar")`, "`foo \"bar\"`"},
		langFile(cmdSubst(stmt(call(
			litWord("foo"),
			word(dblQuoted(lit("bar"))),
		)))),
	),
	fileTest(
		[]string{`"$(foo "bar")"`, "\"`foo \"bar\"`\""},
		langFile(dblQuoted(cmdSubst(stmt(call(
			litWord("foo"),
			word(dblQuoted(lit("bar"))),
		))))),
	),
	fileTest(
		[]string{"${ foo;}", "${\nfoo; }", "${\n\tfoo; }", "${\tfoo;}"},
		langFile(&CmdSubst{
			Stmts:    litStmts("foo"),
			TempFile: true,
		}, LangBash|LangMirBSDKorn),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"${\n\tfoo\n\tbar\n}", "${ foo; bar;}"},
		langFile(&CmdSubst{
			Stmts:    litStmts("foo", "bar"),
			TempFile: true,
		}, LangBash|LangMirBSDKorn),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"${|foo;}", "${| foo; }"},
		langFile(&CmdSubst{
			Stmts:    litStmts("foo"),
			ReplyVar: true,
		}, LangBash|LangMirBSDKorn),
		langErr("1:1: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"${|\n\tfoo\n\tbar\n}", "${|foo; bar;}"},
		langFile(&CmdSubst{
			Stmts:    litStmts("foo", "bar"),
			ReplyVar: true,
		}, LangBash|LangMirBSDKorn),
		langErr("1:1: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`"${ foo;}"`, `"${ foo; }"`},
		langFile(dblQuoted(&CmdSubst{
			Stmts:    litStmts("foo"),
			TempFile: true,
		}), LangBash|LangMirBSDKorn),
		langErr("1:2: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`"${|foo;}"`, `"${| foo; }"`},
		langFile(dblQuoted(&CmdSubst{
			Stmts:    litStmts("foo"),
			ReplyVar: true,
		}), LangBash|LangMirBSDKorn),
		langErr("1:2: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${ foo;}bar`},
		langFile(word(&CmdSubst{
			Stmts:    litStmts("foo"),
			TempFile: true,
		}, lit("bar")), LangBash|LangMirBSDKorn),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`"$(foo)"`, "\"`foo`\""},
		langFile(dblQuoted(cmdSubst(litStmt("foo")))),
	),
	fileTest(
		[]string{
			`"$(foo bar)"`,
			`"$(foo  bar)"`,
			"\"`foo bar`\"",
			"\"`foo  bar`\"",
		},
		langFile(dblQuoted(cmdSubst(litStmt("foo", "bar")))),
	),
	fileTest(
		[]string{"$(foo$)", "`foo$`"},
		langFile(cmdSubst(
			stmt(call(word(lit("foo"), lit("$")))),
		)),
	),
	fileTest(
		[]string{"foo$(bar)"},
		langFile(word(lit("foo"), cmdSubst(litStmt("bar")))),
	),
	fileTest(
		[]string{`"a$("")"`, "\"a`\"\"`\""},
		langFile(dblQuoted(
			lit("a"),
			cmdSubst(stmt(call(
				word(dblQuoted()),
			))),
		)),
	),
	fileTest(
		[]string{`${ `},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${ foo;`},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${ foo }`},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh closes on `}` without a preceding `;`"),
	),
	fileTest(
		[]string{`${|`},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${|foo;`},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{`${|foo }`},
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn|LangBash),
		langErr("1:1: `${|stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh closes on `}` without a preceding `;`"),
	),
	fileTest(
		[]string{`${ { foo; }bar; }`},
		langErr("1:12: statements must be separated by &, ; or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"`"},
		langErr("1:1: reached EOF without closing quote \"`\""),
	),
	fileTest(
		[]string{"`echo &&`"},
		langErr("1:7: `&&` must be followed by a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"`echo |`"},
		langErr("1:7: `|` must be followed by a statement"),
	),
	fileTest(
		[]string{"echo $(foo"},
		langErr("1:6: reached EOF without matching `$(` with `)`"),
	),
	fileTest(
		[]string{"\"`\""},
		langErr("1:3: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{"`\"`"},
		langErr("1:2: reached \"`\" without closing quote `\"`"),
	),
	fileTest(
		[]string{"`\\```"},
		langErr("1:3: reached EOF without closing quote \"`\""),
	),
	fileTest(
		[]string{"`{\nfoo`"},
		langErr("1:2: reached \"`\" without matching `{` with `}`"),
	),
	fileTest(
		[]string{"echo \"`)`\""},
		langErr("1:8: `)` can only be used to close a subshell"),
		flipConfirm(LangPOSIX, "yash -n does not parse backquotes in double quotes"),
	),
	fileTest(
		[]string{"echo <("},
		langErr("1:6: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
		langErr("1:6: reached EOF without matching `<(` with `)`", LangBash|LangZsh),
	),
	fileTest(
		[]string{"echo >("},
		langErr("1:6: `>` must be followed by a word", LangPOSIX|LangMirBSDKorn),
		langErr("1:6: reached EOF without matching `>(` with `)`", LangBash|LangZsh),
	),
	fileTest(
		[]string{"`\"`\\"},
		langErr("1:2: reached \"`\" without closing quote `\"`"),
	),
}

// fileTestsArithmetic covers arithmetic expansions and commands, and `let`.
var fileTestsArithmetic = []fileTestCase{
	// Like in Bash, "((" is nested subshells when the first unbalanced ")"
	// which follows it is not followed by another ")".
	fileTest(
		[]string{"((foo) )", "((foo)\n)", "((foo)\\\n)", "((foo);)"},
		printsAs("( (foo) )"),
		langFile(subshell(stmt(subshell(litStmt("foo"))))),
	),
	fileTest(
		[]string{"((echo a); (echo b))", "((echo a)\n(echo b))"},
		printsAs("(\n\t(echo a)\n\t(echo b)\n)"),
		langFile(subshell(
			stmt(subshell(litStmt("echo", "a"))),
			stmt(subshell(litStmt("echo", "b"))),
		)),
	),
	fileTest(
		[]string{"((foo) || (bar))"},
		printsAs("( (foo) || (bar) )"),
		langFile(subshell(stmt(&BinaryCmd{
			Op: OrStmt,
			X:  stmt(subshell(litStmt("foo"))),
			Y:  stmt(subshell(litStmt("bar"))),
		}))),
	),
	fileTest(
		[]string{"((echo 'a)') )"},
		printsAs("( (echo 'a)') )"),
		langFile(subshell(stmt(subshell(stmt(call(
			litWord("echo"),
			word(sglQuoted("a)")),
		)))))),
	),
	fileTest(
		[]string{`((echo $'\'') )`},
		printsAs(`( (echo $'\'') )`),
		langFile(subshell(stmt(subshell(stmt(call(
			litWord("echo"),
			word(sglDQuoted(`\'`)),
		)))))),
	),
	fileTest(
		[]string{`((echo \$'(') )`},
		printsAs(`( (echo \$'(') )`),
		langFile(subshell(stmt(subshell(stmt(call(
			litWord("echo"),
			word(lit(`\$`), sglQuoted("(")),
		)))))),
	),
	fileTest(
		[]string{`((echo a\)) )`},
		printsAs(`( (echo a\)) )`),
		langFile(subshell(stmt(subshell(litStmt("echo", `a\)`))))),
	),
	fileTest(
		[]string{"((foo #)\n))"},
		printsAs("( (\n\tfoo #)\n) )"),
		langFile(subshell(stmt(subshell(litStmt("foo"))))),
	),
	fileTest(
		[]string{"((foo\n) )"},
		printsAs("( (\n\tfoo\n) )"),
		langFile(subshell(stmt(subshell(litStmt("foo"))))),
	),
	// Unlike in Bash, not when that ")" is over a kilobyte ahead.
	fileTest(
		[]string{"((foo" + strings.Repeat(" ", 2*bufSize) + ") )"},
		printsAs("( (foo) )"),
		langFile(subshell(stmt(subshell(litStmt("foo")))), LangPOSIX),
		langErr("1:1: reached `)` without matching `((` with `))`", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells look further ahead for the closing `)`"),
	),
	fileTest(
		[]string{"( ((foo)) )", "( ((foo)))"},
		langFile(subshell(stmt(arithmCmd(litWord("foo")))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(stmt(subshell(litStmt("foo")))))), LangPOSIX),
	),
	fileTest(
		[]string{`((a == 2))`},
		langFile(arithmCmd(&BinaryArithm{
			Op: Eql,
			X:  litWord("a"),
			Y:  litWord("2"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a", "==", "2")))), LangPOSIX),
	),
	fileTest(
		[]string{
			"((a + (b)))", "(( a + ( b ) ))",
			"((a + (b" + strings.Repeat(" ", 2*bufSize) + ")))",
		},
		langFile(arithmCmd(&BinaryArithm{
			Op: Add,
			X:  litWord("a"),
			Y:  parenArit(litWord("b")),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{"(((a) + b))", "(( (a) + b ))"},
		langFile(arithmCmd(&BinaryArithm{
			Op: Add,
			X:  parenArit(litWord("a")),
			Y:  litWord("b"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{
			"(($(date -u) > DATE))",
			"((`date -u` > DATE))",
		},
		langFile(arithmCmd(&BinaryArithm{
			Op: Gtr,
			X:  word(cmdSubst(litStmt("date", "-u"))),
			Y:  litWord("DATE"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(&Stmt{
			Cmd:    call(word(cmdSubst(litStmt("date", "-u")))),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("DATE")}},
		}))), LangPOSIX),
	),
	fileTest(
		[]string{": $((0x$foo == 10))"},
		langFile(call(
			litWord(":"),
			word(arithmExp(&BinaryArithm{
				Op: Eql,
				X:  word(lit("0x"), litParamExp("foo")),
				Y:  litWord("10"),
			})),
		)),
	),
	fileTest(
		[]string{"((# 1 + 2))", "(( # 1 + 2 ))"},
		langFile(&ArithmCmd{
			X: &BinaryArithm{
				Op: Add,
				X:  litWord("1"),
				Y:  litWord("2"),
			},
			Unsigned: true,
		}, LangMirBSDKorn),
		langErr("1:1: unsigned expressions are a mksh feature; tried parsing as LANG", LangBash|LangZsh),
		langErr("1:2: `(` must be followed by a statement list", LangPOSIX),
	),
	fileTest(
		[]string{"$((# 1 + 2))", "$(( # 1 + 2 ))"},
		langFile(&ArithmExp{
			X: &BinaryArithm{
				Op: Add,
				X:  litWord("1"),
				Y:  litWord("2"),
			},
			Unsigned: true,
		}, LangMirBSDKorn),
		langErr("1:1: unsigned expressions are a mksh feature; tried parsing as LANG", LangBash|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"((3#20))"},
		langFile(arithmCmd(litWord("3#20")), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("3#20")))), LangPOSIX),
	),
	fileTest(
		// Outside of zsh, floating point numbers only fail when evaluated.
		[]string{"((1.2 > 0.3))"},
		langFile(arithmCmd(&BinaryArithm{
			Op: Gtr,
			X:  litWord("1.2"),
			Y:  litWord("0.3"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(&Stmt{
			Cmd:    litCall("1.2"),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("0.3")}},
		}))), LangPOSIX),
	),
	fileTest(
		[]string{"$((.5 + 1))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Add,
			X:  litWord(".5"),
			Y:  litWord("1"),
		})),
	),
	fileTest(
		[]string{"$(($x.5 + 1))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Add,
			X:  word(litParamExp("x"), lit(".5")),
			Y:  litWord("1"),
		})),
	),
	fileTest(
		[]string{"$((abs(-5)))"},
		langFile(arithmExp(&CallArithm{
			Name: lit("abs"),
			Args: []ArithmExpr{&UnaryArithm{Op: Minus, X: litWord("5")}},
		}), LangZsh),
		langErr("1:7: math function calls are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((atan(1.0, x) * 4))", "$(( atan( 1.0 ,x )*4 ))", "$((atan(\n1.0,\nx\n)*4))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Mul,
			X: &CallArithm{
				Name: lit("atan"),
				Args: []ArithmExpr{litWord("1.0"), litWord("x")},
			},
			Y: litWord("4"),
		}), LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"((f()))", "(( f( ) ))"},
		langFile(arithmCmd(&CallArithm{Name: lit("f")}), LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((f(a = g(1), (b, c))))"},
		langFile(arithmExp(&CallArithm{
			Name: lit("f"),
			Args: []ArithmExpr{
				&BinaryArithm{
					Op: Assgn,
					X:  litWord("a"),
					Y: &CallArithm{
						Name: lit("g"),
						Args: []ArithmExpr{litWord("1")},
					},
				},
				parenArit(&BinaryArithm{
					Op: Comma,
					X:  litWord("b"),
					Y:  litWord("c"),
				}),
			},
		}), LangZsh),
		langErr("1:5: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${a[abs(-2)]}"},
		langFile(&ParamExp{
			Param: lit("a"),
			Index: litWord("abs(-2)"),
		}, LangZsh),
		langErr("1:8: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:4: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// Like in Bash, "$((" is a command substitution starting with a subshell
	// when the first unbalanced ")" which follows it is not followed by
	// another ")". POSIX allows this, but dash requires "$( (".
	fileTest(
		[]string{"$((foo) )", "$((foo)\n)", "$((foo);)"},
		printsAs("$( (foo) )"),
		langFile(cmdSubst(stmt(subshell(litStmt("foo"))))),
	),
	fileTest(
		[]string{"$((echo a); (echo b))", "$((echo a)\n(echo b))"},
		printsAs("$(\n\t(echo a)\n\t(echo b)\n)"),
		langFile(cmdSubst(
			stmt(subshell(litStmt("echo", "a"))),
			stmt(subshell(litStmt("echo", "b"))),
		)),
	),
	fileTest(
		[]string{"$((a) | b)"},
		printsAs("$( (a) | b)"),
		langFile(cmdSubst(stmt(&BinaryCmd{
			Op: Pipe,
			X:  stmt(subshell(litStmt("a"))),
			Y:  litStmt("b"),
		}))),
	),
	fileTest(
		[]string{`"$((foo) )"`},
		printsAs(`"$( (foo) )"`),
		langFile(dblQuoted(cmdSubst(stmt(subshell(litStmt("foo")))))),
	),
	fileTest(
		[]string{"$(((3)) )"},
		printsAs("$( ((3)) )"),
		langFile(cmdSubst(stmt(arithmCmd(litWord("3")))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(cmdSubst(stmt(subshell(stmt(subshell(litStmt("3")))))), LangPOSIX),
	),
	fileTest(
		[]string{"$((foo\n) )"},
		printsAs("$( (\n\tfoo\n) )"),
		langFile(cmdSubst(stmt(subshell(litStmt("foo"))))),
	),
	// Unlike in Bash, not when that ")" is over a kilobyte ahead.
	fileTest(
		[]string{"$((foo" + strings.Repeat(" ", 2*bufSize) + ") )"},
		langErr("1:1: reached `)` without matching `$((` with `))`"),
		flipConfirm(LangBash|LangPOSIX|LangMirBSDKorn|LangZsh, "the shells look further ahead for the closing `)`"),
	),
	fileTest(
		[]string{`((foo[foo-bar]))`},
		langFile(arithmCmd(word(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: litWord("foo-bar"),
		})), LangZsh),
		langFile(arithmCmd(word(&ParamExp{
			Short: true,
			Param: lit("foo"),
			Index: &BinaryArithm{Op: Sub, X: litWord("foo"), Y: litWord("bar")},
		})), LangBash|LangMirBSDKorn),
		langFile(subshell(stmt(subshell(litStmt("foo[foo-bar]")))), LangPOSIX),
	),
	fileTest(
		[]string{"$((1))"},
		langFile(arithmExp(litWord("1"))),
	),
	fileTest(
		[]string{"$((1 + 3))", "$((1+3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Add,
			X:  litWord("1"),
			Y:  litWord("3"),
		})),
	),
	fileTest(
		[]string{"$(())", "$(( ))", "$((\n))"},
		langFile(arithmExp(nil)),
	),
	fileTest(
		[]string{"(())", "(( ))", "((\n))"},
		langFile(arithmCmd(nil), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{`"$((foo))"`},
		langFile(dblQuoted(arithmExp(
			litWord("foo"),
		))),
	),
	fileTest(
		[]string{`$[foo]`},
		langFile(word(lit("$"), lit("[foo]")), LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(arithmExpBr(litWord("foo")), LangBash),
	),
	fileTest(
		[]string{`"$[foo]"`},
		langFile(dblQuoted(lit("$"), lit("[foo]")), LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(dblQuoted(arithmExpBr(litWord("foo"))), LangBash),
	),
	fileTest(
		[]string{`"$[1 + 3]"`},
		langFile(dblQuoted(lit("$"), lit("[1 + 3]")), LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(dblQuoted(arithmExpBr(&BinaryArithm{
			Op: Add,
			X:  litWord("1"),
			Y:  litWord("3"),
		})), LangBash),
	),
	fileTest(
		[]string{`$[ ]`},
		langFile(call(word(lit("$"), lit("[")), litWord("]")), LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(arithmExpBr(nil), LangBash),
	),
	fileTest(
		[]string{`$[]`},
		langFile(word(lit("$"), lit("[]")), LangPOSIX|LangMirBSDKorn|LangZsh),
		langFile(arithmExpBr(nil), LangBash),
	),
	fileTest(
		[]string{`$((a)) b`},
		langFile(call(
			word(arithmExp(litWord("a"))),
			litWord("b"),
		)),
	),
	fileTest(
		[]string{`$((arr[0]++))`},
		langFile(arithmExp(&UnaryArithm{
			Op: Inc, Post: true,
			X: word(&ParamExp{
				Short: true,
				Param: lit("arr"),
				Index: litWord("0"),
			}),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:7: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$((++arr[0]))`},
		langFile(arithmExp(&UnaryArithm{
			Op: Inc,
			X: word(&ParamExp{
				Short: true,
				Param: lit("arr"),
				Index: litWord("0"),
			}),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`$((${a:-1}))`},
		langFile(arithmExp(word(&ParamExp{
			Param: lit("a"),
			Exp: &Expansion{
				Op:   DefaultUnsetOrNull,
				Word: litWord("1"),
			},
		})), LangBash|LangMirBSDKorn|LangZsh|LangPOSIX),
	),
	fileTest(
		[]string{"$((5 * 2 - 1))", "$((5*2-1))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Sub,
			X: &BinaryArithm{
				Op: Mul,
				X:  litWord("5"),
				Y:  litWord("2"),
			},
			Y: litWord("1"),
		})),
	),
	fileTest(
		[]string{"$((i | 13))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Or,
			X:  litWord("i"),
			Y:  litWord("13"),
		})),
	),
	fileTest(
		[]string{
			"$(((a) + ((b))))",
			"$((\n(a) + \n(\n(b)\n)\n))",
		},
		langFile(arithmExp(&BinaryArithm{
			Op: Add,
			X:  parenArit(litWord("a")),
			Y:  parenArit(parenArit(litWord("b"))),
		})),
	),
	fileTest(
		[]string{
			"$((3 % 7))",
			"$((3\n% 7))",
			"$((3\\\n % 7))",
			"$((3\\\r\n % 7))",
		},
		langFile(arithmExp(&BinaryArithm{
			Op: Rem,
			X:  litWord("3"),
			Y:  litWord("7"),
		})),
	),
	fileTest(
		[]string{`"$((1 / 3))"`},
		langFile(dblQuoted(arithmExp(&BinaryArithm{
			Op: Quo,
			X:  litWord("1"),
			Y:  litWord("3"),
		}))),
	),
	fileTest(
		[]string{"$((2 ** 10))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Pow,
			X:  litWord("2"),
			Y:  litWord("10"),
		})),
	),
	fileTest(
		[]string{`$(((1) ^ 3))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Xor,
			X:  parenArit(litWord("1")),
			Y:  litWord("3"),
		})),
	),
	fileTest(
		[]string{`$((1 >> (3 << 2)))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Shr,
			X:  litWord("1"),
			Y: parenArit(&BinaryArithm{
				Op: Shl,
				X:  litWord("3"),
				Y:  litWord("2"),
			}),
		})),
	),
	fileTest(
		[]string{`$((-(1)))`},
		langFile(arithmExp(&UnaryArithm{
			Op: Minus,
			X:  parenArit(litWord("1")),
		})),
	),
	fileTest(
		[]string{`$((i++))`},
		langFile(arithmExp(&UnaryArithm{
			Op:   Inc,
			Post: true,
			X:    litWord("i"),
		})),
	),
	fileTest(
		[]string{`$((--i))`},
		langFile(arithmExp(&UnaryArithm{Op: Dec, X: litWord("i")})),
	),
	fileTest(
		[]string{`$((! i))`, `$((!i))`},
		langFile(arithmExp(&UnaryArithm{Op: Not, X: litWord("i")})),
	),
	fileTest(
		[]string{`$((~i))`},
		langFile(arithmExp(&UnaryArithm{Op: BitNegation, X: litWord("i")})),
	),
	fileTest(
		[]string{`$((-! +i))`, `$((-!+i))`},
		langFile(arithmExp(&UnaryArithm{
			Op: Minus,
			X: &UnaryArithm{
				Op: Not,
				X:  &UnaryArithm{Op: Plus, X: litWord("i")},
			},
		})),
	),
	fileTest(
		[]string{`$((! ! i))`, `$((!!i))`},
		langFile(arithmExp(&UnaryArithm{
			Op: Not,
			X:  &UnaryArithm{Op: Not, X: litWord("i")},
		})),
	),
	fileTest(
		[]string{`$((~~i))`},
		langFile(arithmExp(&UnaryArithm{
			Op: BitNegation,
			X:  &UnaryArithm{Op: BitNegation, X: litWord("i")},
		})),
	),
	fileTest(
		[]string{`$((1 < 3))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Lss,
			X:  litWord("1"),
			Y:  litWord("3"),
		})),
	),
	fileTest(
		[]string{`$((i = 2))`, `$((i=2))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Assgn,
			X:  litWord("i"),
			Y:  litWord("2"),
		})),
	),
	fileTest(
		[]string{`((a[i] = 4))`},
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X: word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: litWord("i"),
			}),
			Y: litWord("4"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a[i]", "=", "4")))), LangPOSIX),
	),
	fileTest(
		[]string{`((a[i]=4))`},
		printsAs("((a[i] = 4))"),
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X:  word(&ParamExp{Short: true, Param: lit("a"), Index: litWord("i")}),
			Y:  litWord("4"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a[i]=4")))), LangPOSIX),
	),
	fileTest(
		[]string{"$((a += 2, b -= 3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Comma,
			X: &BinaryArithm{
				Op: AddAssgn,
				X:  litWord("a"),
				Y:  litWord("2"),
			},
			Y: &BinaryArithm{
				Op: SubAssgn,
				X:  litWord("b"),
				Y:  litWord("3"),
			},
		})),
	),
	fileTest(
		[]string{"$((a >>= 2, b <<= 3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Comma,
			X: &BinaryArithm{
				Op: ShrAssgn,
				X:  litWord("a"),
				Y:  litWord("2"),
			},
			Y: &BinaryArithm{
				Op: ShlAssgn,
				X:  litWord("b"),
				Y:  litWord("3"),
			},
		})),
	),
	fileTest(
		[]string{"$((a ^^ 2))"},
		langFile(arithmExp(&BinaryArithm{
			Op: XorBool,
			X:  litWord("a"),
			Y:  litWord("2"),
		}), LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a ^^= 2, b **= 3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Comma,
			X: &BinaryArithm{
				Op: XorBoolAssgn,
				X:  litWord("a"),
				Y:  litWord("2"),
			},
			Y: &BinaryArithm{
				Op: PowAssgn,
				X:  litWord("b"),
				Y:  litWord("3"),
			},
		}), LangZsh),
		langErr("1:6: `^^` must be followed by an expression", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a &&= 2, b ||= 3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Comma,
			X: &BinaryArithm{
				Op: AndBoolAssgn,
				X:  litWord("a"),
				Y:  litWord("2"),
			},
			Y: &BinaryArithm{
				Op: OrBoolAssgn,
				X:  litWord("b"),
				Y:  litWord("3"),
			},
		}), LangZsh),
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a == b && c > d))"},
		langFile(arithmExp(&BinaryArithm{
			Op: AndArit,
			X: &BinaryArithm{
				Op: Eql,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: &BinaryArithm{
				Op: Gtr,
				X:  litWord("c"),
				Y:  litWord("d"),
			},
		})),
	),
	fileTest(
		[]string{"$((a != b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Neq,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((a &= b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: AndAssgn,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((a |= b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: OrAssgn,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((a %= b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: RemAssgn,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((a /= b))", "$((a/=b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: QuoAssgn,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((a ^= b))"},
		langFile(arithmExp(&BinaryArithm{
			Op: XorAssgn,
			X:  litWord("a"),
			Y:  litWord("b"),
		})),
	),
	fileTest(
		[]string{"$((i *= 3))"},
		langFile(arithmExp(&BinaryArithm{
			Op: MulAssgn,
			X:  litWord("i"),
			Y:  litWord("3"),
		})),
	),
	fileTest(
		[]string{"$((2 >= 10))"},
		langFile(arithmExp(&BinaryArithm{
			Op: Geq,
			X:  litWord("2"),
			Y:  litWord("10"),
		})),
	),
	fileTest(
		[]string{"$((foo ? b1 : b2))"},
		langFile(arithmExp(&BinaryArithm{
			Op: TernQuest,
			X:  litWord("foo"),
			Y: &BinaryArithm{
				Op: TernColon,
				X:  litWord("b1"),
				Y:  litWord("b2"),
			},
		})),
	),
	fileTest(
		[]string{`$((a <= (1 || 2)))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Leq,
			X:  litWord("a"),
			Y: parenArit(&BinaryArithm{
				Op: OrArit,
				X:  litWord("1"),
				Y:  litWord("2"),
			}),
		})),
	),
	fileTest(
		[]string{`let i++`},
		langFile(letClause(
			&UnaryArithm{Op: Inc, Post: true, X: litWord("i")},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("let", "i++"), LangPOSIX),
	),
	fileTest(
		[]string{`let a++ b++ c +d`},
		langFile(letClause(
			&UnaryArithm{Op: Inc, Post: true, X: litWord("a")},
			&UnaryArithm{Op: Inc, Post: true, X: litWord("b")},
			litWord("c"),
			&UnaryArithm{Op: Plus, X: litWord("d")},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "a++", "b++", "c", "+d"), LangPOSIX),
	),
	fileTest(
		[]string{`let ++i >/dev/null`},
		langFile(&Stmt{
			Cmd:    letClause(&UnaryArithm{Op: Inc, X: litWord("i")}),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("/dev/null")}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&Stmt{
			Cmd:    litCall("let", "++i"),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("/dev/null")}},
		}, LangPOSIX),
	),
	// let arguments are regular words, so unquoted shell metacharacters end them.
	fileTest(
		[]string{"let a|b"},
		printsAs("let a | b"),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  stmt(letClause(litWord("a"))),
			Y:  litStmt("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&BinaryCmd{Op: Pipe, X: litStmt("let", "a"), Y: litStmt("b")}, LangPOSIX),
	),
	fileTest(
		[]string{"let a&&b||c"},
		printsAs("let a && b || c"),
		langFile(&BinaryCmd{
			Op: OrStmt,
			X: stmt(&BinaryCmd{
				Op: AndStmt,
				X:  stmt(letClause(litWord("a"))),
				Y:  litStmt("b"),
			}),
			Y: litStmt("c"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&BinaryCmd{
			Op: OrStmt,
			X:  stmt(&BinaryCmd{Op: AndStmt, X: litStmt("let", "a"), Y: litStmt("b")}),
			Y:  litStmt("c"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"let a&b"},
		printsAs("let a &\nb"),
		langFile([]*Stmt{
			{
				Cmd:        letClause(litWord("a")),
				Background: true,
			},
			litStmt("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("let", "a"), Background: true},
			litStmt("b"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"let a>b<c"},
		printsAs("let a >b <c"),
		langFile(&Stmt{
			Cmd: letClause(litWord("a")),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("b")},
				{Op: RdrIn, Word: litWord("c")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&Stmt{
			Cmd: litCall("let", "a"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("b")},
				{Op: RdrIn, Word: litWord("c")},
			},
		}, LangPOSIX),
	),
	// A word before a redirect operator can be its file descriptor.
	fileTest(
		[]string{"let a=1 2>f"},
		langFile(&Stmt{
			Cmd:    letClause(&BinaryArithm{Op: Assgn, X: litWord("a"), Y: litWord("1")}),
			Redirs: []*Redirect{{Op: RdrOut, N: lit("2"), Word: litWord("f")}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&Stmt{
			Cmd:    litCall("let", "a=1"),
			Redirs: []*Redirect{{Op: RdrOut, N: lit("2"), Word: litWord("f")}},
		}, LangPOSIX),
	),
	fileTest(
		[]string{"let a=1 {fd}>f"},
		langFile(&Stmt{
			Cmd:    letClause(&BinaryArithm{Op: Assgn, X: litWord("a"), Y: litWord("1")}),
			Redirs: []*Redirect{{Op: RdrOut, N: lit("{fd}"), Word: litWord("f")}},
		}, LangBash|LangZsh),
		langErr("1:9: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn|LangPOSIX),
	),
	// A '#' starting a let argument begins a comment.
	fileTest(
		[]string{"let x=1 # one", "let x=1 #one\n"},
		langFile(letClause(&BinaryArithm{
			Op: Assgn,
			X:  litWord("x"),
			Y:  litWord("1"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "x=1"), LangPOSIX),
	),
	fileTest(
		[]string{"let x=16#ff #one\nfoo"},
		langFile(stmts(
			letClause(&BinaryArithm{
				Op: Assgn,
				X:  litWord("x"),
				Y:  litWord("16#ff"),
			}),
			litCall("foo"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(stmts(litCall("let", "x=16#ff"), litCall("foo")), LangPOSIX),
	),
	fileTest(
		[]string{
			`let a=(1 + 2) b=3+4`,
			`let a=(1+2) b=3+4`,
		},
		langFile(letClause(
			&BinaryArithm{
				Op: Assgn,
				X:  litWord("a"),
				Y: parenArit(&BinaryArithm{
					Op: Add,
					X:  litWord("1"),
					Y:  litWord("2"),
				}),
			},
			&BinaryArithm{
				Op: Assgn,
				X:  litWord("b"),
				Y: &BinaryArithm{
					Op: Add,
					X:  litWord("3"),
					Y:  litWord("4"),
				},
			},
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:7: the `let` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh parses the arguments to `let` as words"),
	),
	fileTest(
		[]string{
			`let a=$(echo 3)`,
			"let a=`echo 3`",
		},
		langFile(letClause(
			&BinaryArithm{
				Op: Assgn,
				X:  litWord("a"),
				Y:  word(cmdSubst(litStmt("echo", "3"))),
			},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(lit("a="), cmdSubst(litStmt("echo", "3")))), LangPOSIX),
	),
	fileTest(
		[]string{
			"$(let a=1+$(echo 3))",
			"`let a=1+\\`echo 3\\``",
		},
		langFile(cmdSubst(stmt(letClause(&BinaryArithm{
			Op: Assgn,
			X:  litWord("a"),
			Y: &BinaryArithm{
				Op: Add,
				X:  litWord("1"),
				Y:  word(cmdSubst(litStmt("echo", "3"))),
			},
		}))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(cmdSubst(stmt(call(
			litWord("let"),
			word(lit("a=1+"), cmdSubst(litStmt("echo", "3"))),
		))), LangPOSIX),
	),
	fileTest(
		[]string{
			"let i++\nbar",
			"let i++ \nbar",
			"let i++; bar",
		},
		langFile(stmts(
			letClause(&UnaryArithm{
				Op:   Inc,
				Post: true,
				X:    litWord("i"),
			}),
			litCall("bar"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(stmts(litCall("let", "i++"), litCall("bar")), LangPOSIX),
	),
	fileTest(
		[]string{
			"let i++\nfoo=(bar)",
			"let i++; foo=(bar)",
			"let i++; foo=(bar)\n",
		},
		langFile(stmts(
			letClause(&UnaryArithm{
				Op:   Inc,
				Post: true,
				X:    litWord("i"),
			}),
			&CallExpr{Assigns: []*Assign{{
				Name:  lit("foo"),
				Array: arrValues(litWord("bar")),
			}}},
		), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{
			"case a in b) let i++ ;; esac",
			"case a in b) let i++;; esac",
		},
		langFile(&CaseClause{
			Word: word(lit("a")),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("b"),
				Stmts: stmts(letClause(&UnaryArithm{
					Op:   Inc,
					Post: true,
					X:    litWord("i"),
				})),
			}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&CaseClause{
			Word: litWord("a"),
			Items: []*CaseItem{
				{
					Op:       Break,
					Patterns: litWords("b"),
					Stmts:    stmts(litCall("let", "i++")),
				},
			},
		}, LangPOSIX),
	),
	fileTest(
		[]string{`$((a + "b + $c"))`},
		langFile(arithmExp(&BinaryArithm{
			Op: Add,
			X:  litWord("a"),
			Y: word(dblQuoted(
				lit("b + "),
				litParamExp("c"),
			)),
		})),
	),
	fileTest(
		[]string{`let 'i++'`},
		langFile(letClause(word(sglQuoted("i++"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(sglQuoted("i++"))), LangPOSIX),
	),
	fileTest(
		[]string{`((a["x y"] = b))`},
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X: word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: word(dblQuoted(lit("x y"))),
			}),
			Y: litWord("b"),
		}), LangBash|LangMirBSDKorn),
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X: word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: litWord(`"x y"`),
			}),
			Y: litWord("b"),
		}), LangZsh),
		langFile(subshell(stmt(subshell(stmt(call(
			word(lit("a["), dblQuoted(lit("x y")), lit("]")),
			litWord("="),
			litWord("b"),
		))))), LangPOSIX),
	),
	fileTest(
		[]string{`((a["x y"]=b))`},
		printsAs(`((a["x y"] = b))`),
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X: word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: word(dblQuoted(lit("x y"))),
			}),
			Y: litWord("b"),
		}), LangBash|LangMirBSDKorn),
		langFile(arithmCmd(&BinaryArithm{
			Op: Assgn,
			X:  word(&ParamExp{Short: true, Param: lit("a"), Index: litWord(`"x y"`)}),
			Y:  litWord("b"),
		}), LangZsh),
		langFile(subshell(stmt(subshell(stmt(call(word(lit("a["), dblQuoted(lit("x y")), lit("]=b"))))))), LangPOSIX),
	),
	fileTest(
		[]string{"echo $((foo"},
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	fileTest(
		[]string{`echo $((\`},
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	fileTest(
		[]string{`echo $((o\`},
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	fileTest(
		[]string{`echo $((foo\a`},
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	fileTest(
		[]string{`echo $(($(a"`},
		langErr("1:12: reached EOF without closing quote `\"`"),
	),
	fileTest(
		[]string{"echo $((`echo 0`"},
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	fileTest(
		[]string{`echo $((& $(`},
		langErr("1:9: `&` must follow an expression"),
	),
	fileTest(
		[]string{`echo $((a'`},
		langErr("1:10: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{`echo $((a b"`},
		langErr("1:11: not a valid arithmetic operator: `b`"),
	),
	fileTest(
		[]string{"echo $((()))"},
		langErr("1:9: `(` must be followed by an expression"),
	),
	fileTest(
		[]string{"echo $(((3))"},
		langErr("1:6: reached EOF without matching `$(` with `)`"),
	),
	fileTest(
		[]string{"echo $((+))"},
		langErr("1:9: `+` must be followed by an expression"),
	),
	fileTest(
		[]string{"echo $((a b c))"},
		langErr("1:11: not a valid arithmetic operator: `b`"),
	),
	fileTest(
		[]string{"echo $((a ; c))"},
		langErr("1:11: not a valid arithmetic operator: `;`"),
	),
	fileTest(
		[]string{"echo $((abs (1)))"},
		langErr("1:13: not a valid arithmetic operator: `(`", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $((f(,1)))"},
		langErr("1:10: `(` must be followed by an expression", LangZsh),
		langErr("1:10: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $((f(1,)))"},
		langErr("1:12: `,` must be followed by an expression", LangZsh),
		langErr("1:10: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $((f(1 2)))"},
		langErr("1:10: reached LitWord without matching `(` with `)`", LangZsh),
		langErr("1:10: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $((f(1"},
		langErr("1:10: reached EOF without matching `(` with `)`", LangZsh),
		langErr("1:10: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $((a *))"},
		langErr("1:11: `*` must be followed by an expression"),
	),
	fileTest(
		[]string{"echo $((++))"},
		langErr("1:9: `++` must be followed by a literal"),
	),
	fileTest(
		[]string{"echo $((a ? b))"},
		langErr("1:11: ternary operator missing `:` after `?`"),
	),
	fileTest(
		[]string{"echo $((a : b))"},
		langErr("1:11: ternary operator missing `?` before `:`"),
	),
	fileTest(
		[]string{"echo $((/"},
		langErr("1:9: `/` must follow an expression"),
	),
	fileTest(
		[]string{"echo $((:"},
		langErr("1:9: ternary operator missing `?` before `:`"),
	),
	fileTest(
		[]string{"echo $(((a)+=b))"},
		langErr("1:12: `+=` must follow a name"),
		flipConfirm(LangPOSIX|LangMirBSDKorn|LangZsh, "mksh, yash, and zsh assign to a parenthesized name"),
	),
	fileTest(
		[]string{"echo $((1=2))"},
		langErr("1:10: `=` must follow a name"),
	),
	fileTest(
		[]string{"echo $(($0=2))"},
		langErr("1:11: `=` must follow a name"),
		flipConfirm(langResolvedVariants, "the shells expand `$0` to a name at run time"),
	),
	fileTest(
		[]string{"echo $(($(a)=2))"},
		langErr("1:13: `=` must follow a name"),
		flipConfirm(langResolvedVariants, "the shells expand `$(a)` at run time"),
	),
	fileTest(
		[]string{"echo $((1'2`))"},
		langErr("1:10: reached EOF without closing quote `'`"),
	),
	fileTest(
		[]string{"((foo"},
		langErr("1:1: reached EOF without matching `((` with `))`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:2: reached EOF without matching `(` with `)`", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh closes `((` at EOF"),
	),
	fileTest(
		[]string{"echo ((foo"},
		langErr("1:6: `((` can only be used to open an arithmetic cmd", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"let"},
		langErr("1:1: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("let"), LangPOSIX),
	),
	fileTest(
		[]string{"let a+ b"},
		langErr("1:6: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "a+", "b"), LangPOSIX),
	),
	fileTest(
		[]string{"let + a"},
		langErr("1:5: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "+", "a"), LangPOSIX),
	),
	fileTest(
		[]string{"let a ++"},
		langErr("1:7: `++` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "a", "++"), LangPOSIX),
	),
	fileTest(
		[]string{"let (a)++"},
		langErr("1:8: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"let 1++"},
		langErr("1:6: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "1++"), LangPOSIX),
	),
	fileTest(
		[]string{"let $0++"},
		langErr("1:7: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(litParamExp("0"), lit("++"))), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "`$0` expands to a name at run time"),
	),
	fileTest(
		[]string{"let --(a)"},
		langErr("1:5: `--` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:7: the `let` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"let --$a"},
		langErr("1:5: `--` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(lit("--"), litParamExp("a"))), LangPOSIX),
	),
	fileTest(
		[]string{"let a+\n"},
		langErr("1:6: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		printsAs("let a+"),
		langFile(litCall("let", "a+"), LangPOSIX),
	),
	fileTest(
		[]string{"let ))"},
		langErr("1:1: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:5: the `let` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"`let !`"},
		langErr("1:6: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		printsAs("$(let !)"),
		langFile(cmdSubst(litStmt("let", "!")), LangPOSIX),
	),
	fileTest(
		[]string{"let a:b"},
		langErr("1:6: ternary operator missing `?` before `:`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "a:b"), LangPOSIX),
	),
	fileTest(
		[]string{"let a+b=c"},
		langErr("1:8: `=` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "a+b=c"), LangPOSIX),
	),
	fileTest(
		[]string{"`let` { foo; }"},
		langErr("1:2: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:14: `}` can only be used to close a block", LangPOSIX),
	),
	fileTest(
		[]string{"$(let)"},
		langErr("1:3: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langFile(cmdSubst(litStmt("let")), LangPOSIX),
	),
	fileTest(
		[]string{"echo $((a[))"},
		langErr("1:10: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:10: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:10: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo $((a[b))"},
		langErr("1:10: reached `)` without matching `[` with `]`", LangBash|LangMirBSDKorn),
		langErr("1:10: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:10: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo $((a[]))"},
		langErr("1:10: `[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:10: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn|LangZsh, "mksh evaluates an empty subscript as 0, and zsh only rejects it at run time"),
	),
	fileTest(
		[]string{"echo $((x$t["},
		langErr("1:12: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn|LangPOSIX),
		langErr("1:12: reached EOF without matching `[` with `]`", LangZsh),
	),
	fileTest(
		[]string{"echo $[foo"},
		langErr("1:6: reached EOF without matching `$[` with `]`", LangBash),
		langFile(call(litWord("echo"), word(lit("$"), lit("[foo"))), LangPOSIX|LangMirBSDKorn|LangZsh),
		flipConfirm(LangZsh, "zsh also supports `$[`"),
	),
	fileTest(
		[]string{"((@("},
		langErr("1:4: not a valid arithmetic operator: `(`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
}

// fileTestsAssignments covers assignments.
var fileTestsAssignments = []fileTestCase{
	fileTest(
		[]string{"a=b foo=$bar foo=start$bar"},
		langFile(&CallExpr{
			Assigns: []*Assign{
				{Name: lit("a"), Value: litWord("b")},
				{Name: lit("foo"), Value: word(litParamExp("bar"))},
				{Name: lit("foo"), Value: word(
					lit("start"),
					litParamExp("bar"),
				)},
			},
		}),
	),
	fileTest(
		[]string{"a=\"\nbar\""},
		langFile(&CallExpr{
			Assigns: []*Assign{{
				Name:  lit("a"),
				Value: word(dblQuoted(lit("\nbar"))),
			}},
		}),
	),
	fileTest(
		[]string{"A_3a= foo"},
		langFile(&CallExpr{
			Assigns: litAssigns("A_3a="),
			Args:    litWords("foo"),
		}),
	),
	fileTest(
		[]string{"a=b=c"},
		langFile(&CallExpr{
			Assigns: litAssigns("a=b=c"),
		}),
	),
	fileTest(
		[]string{"à=b foo"},
		langFile(litStmt("à=b", "foo")),
	),
	fileTest(
		[]string{"a=b\nc=d", "a=b; c=d"},
		langFile([]Command{
			&CallExpr{Assigns: litAssigns("a=b")},
			&CallExpr{Assigns: litAssigns("c=d")},
		}),
	),
	fileTest(
		[]string{"eval a=b foo"},
		langFile(litStmt("eval", "a=b", "foo")),
	),
	fileTest(
		[]string{"a+=1"},
		langFile(&CallExpr{
			Assigns: []*Assign{{
				Append: true,
				Name:   lit("a"),
				Value:  litWord("1"),
			}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("a+=1"), LangPOSIX),
	),
}

// fileTestsArrays covers arrays and assignments to their elements.
var fileTestsArrays = []fileTestCase{
	fileTest(
		[]string{"foo=([)"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("foo"),
			Array: arrValues(litWord("[")),
		}}}, LangMirBSDKorn),
		langErr("1:6: `[` must be followed by an expression", LangBash),
		langErr("1:5: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: reached EOF without matching `[` with `]`", LangZsh),
		flipConfirm(LangZsh, "zsh treats an unmatched `[` as a literal"),
	),
	fileTest(
		[]string{
			"a && b=(c)\nd",
			"a && b=(c); d",
		},
		langFile(stmts(
			&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("a"),
				Y: stmt(&CallExpr{Assigns: []*Assign{{
					Name:  lit("b"),
					Array: arrValues(litWord("c")),
				}}}),
			},
			litCall("d"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"b+=(2 3)"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Append: true,
			Name:   lit("b"),
			Array:  arrValues(litWords("2", "3")...),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"a[1]=(b c)"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Index: litWord("1"),
			Array: arrValues(litWords("b", "c")...),
		}}}, LangZsh),
		langErr("1:5: arrays cannot be nested", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"a[2]=b c[3]= d[x]+=e"},
		langFile(&CallExpr{Assigns: []*Assign{
			{
				Name:  lit("a"),
				Index: litWord("2"),
				Value: litWord("b"),
			},
			{
				Name:  lit("c"),
				Index: litWord("3"),
			},
			{
				Name:   lit("d"),
				Index:  litWord("x"),
				Append: true,
				Value:  litWord("e"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("a[2]=b", "c[3]=", "d[x]+=e"), LangPOSIX),
	),
	fileTest(
		[]string{"a[foo-bar]=b"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Index: litWord("foo-bar"),
			Value: litWord("b"),
		}}}, LangZsh),
		langFile(litStmt("a[foo-bar]=b"), LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Index: &BinaryArithm{Op: Sub, X: litWord("foo"), Y: litWord("bar")},
					Value: litWord("b"),
				},
			},
		}, LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"typeset -A a=([foo-bar]=b)"},
		langFile(&DeclClause{
			Variant: lit("typeset"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-A")},
				{
					Name: lit("a"),
					Array: &ArrayExpr{Elems: []*ArrayElem{{
						Index: litWord("foo-bar"),
						Value: litWord("b"),
					}}},
				},
			},
		}, LangZsh),
		langFile(&DeclClause{
			Variant: lit("typeset"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-A")},
				{
					Name: lit("a"),
					Array: &ArrayExpr{
						Elems: []*ArrayElem{
							{
								Index: &BinaryArithm{Op: Sub, X: litWord("foo"), Y: litWord("bar")},
								Value: litWord("b"),
							},
						},
					},
				},
			},
		}, LangBash),
		langErr("1:14: the `typeset` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		langFile(&DeclClause{
			Variant: lit("typeset"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-A")},
				{Name: lit("a"), Array: arrValues(litWord("[foo-bar]=b"))},
			},
		}, LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn, "mksh does not allow arrays in declaration builtins"),
	),
	fileTest(
		[]string{"*[i]=x"},
		langFile(lit("*[i]=x")),
	),
	fileTest(
		[]string{"a[b] c"},
		langFile(litCall("a[b]", "c")),
	),
	fileTest(
		[]string{"x=y a[b]"},
		langFile(&CallExpr{
			Assigns: litAssigns("x=y"),
			Args:    litWords("a[b]"),
		}),
	),
	fileTest(
		[]string{"a[]"},
		langFile(lit("a[]")),
	),
	fileTest(
		[]string{"a[i]+"},
		langFile(lit("a[i]+")),
	),
	fileTest(
		[]string{"a[b]=c d[e]+=f", "a[b]\\\n=c d[e]\\\n+=f"},
		langFile(&CallExpr{Assigns: []*Assign{
			{Name: lit("a"), Index: litWord("b"), Value: litWord("c")},
			{Name: lit("d"), Index: litWord("e"), Append: true, Value: litWord("f")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("a[b]=c", "d[e]+=f"), LangPOSIX),
	),
	fileTest(
		// The lookahead for '=' after the index reaches the end of the read buffer.
		[]string{"a[" + strings.Repeat("1", bufSize-1) + "]+=x"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:   lit("a"),
			Index:  litWord(strings.Repeat("1", bufSize-1)),
			Append: true,
			Value:  litWord("x"),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("a[111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111]+=x"), LangPOSIX),
	),
	fileTest(
		[]string{"a[b] +=c"},
		langFile(litCall("a[b]", "+=c")),
	),
	fileTest(
		[]string{"arr[0,1]=x"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("arr"),
			Index: litWord("0,1"),
			Value: litWord("x"),
		}}}, LangZsh),
		langFile(lit("arr[0,1]=x"), LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("arr"),
					Index: &BinaryArithm{Op: Comma, X: litWord("0"), Y: litWord("1")},
					Value: litWord("x"),
				},
			},
		}, LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"b[i]+=2"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Append: true,
			Name:   lit("b"),
			Index:  litWord("i"),
			Value:  litWord("2"),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("b[i]+=2"), LangPOSIX),
	),
	fileTest(
		[]string{"b[ i ]+=2"},
		printsAs("b[i]+=2"),
		langFile(&CallExpr{Assigns: []*Assign{{
			Append: true,
			Name:   lit("b"),
			Index:  litWord("i"),
			Value:  litWord("2"),
		}}}, LangBash|LangMirBSDKorn),
		langFile(litCall("b[", "i", "]+=2"), LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Append: true,
					Name:   lit("b"),
					Index:  litWord(" i "),
					Value:  litWord("2"),
				},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{`a[$"x y"]=b`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Index: word(&DblQuoted{Dollar: true, Parts: []WordPart{
				lit("x y"),
			}}),
			Value: litWord("b"),
		}}}, LangBash|LangMirBSDKorn),
		langFile(word(lit("a["), lit("$"), dblQuoted(lit("x y")), lit("]=b")), LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Index: word(lit("$"), lit(`"x y"`)),
					Value: litWord("b"),
				},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{`a[ $"x y" ]=b`},
		printsAs(`a[$"x y"]=b`),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Index: word(dblDQuoted(lit("x y"))),
					Value: litWord("b"),
				},
			},
		}, LangBash|LangMirBSDKorn),
		langFile(call(
			litWord("a["),
			word(lit("$"), dblQuoted(lit("x y"))),
			litWord("]=b"),
		), LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Index: word(lit(" "), lit("$"), lit(`"x y" `)),
					Value: litWord("b"),
				},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{`a=(["x y"]=b)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{{
				Index: word(dblQuoted(lit("x y"))),
				Value: litWord("b"),
			}}},
		}}}, LangBash),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Array: arrValues(word(lit("["), dblQuoted(lit("x y")), lit("]=b"))),
				},
			},
		}, LangMirBSDKorn),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name: lit("a"),
					Array: &ArrayExpr{
						Elems: []*ArrayElem{{Index: litWord(`"x y"`), Value: litWord("b")}},
					},
				},
			},
		}, LangZsh),
		flipConfirm(LangZsh, "zsh requires numeric subscripts unless the array is associative"),
	),
	fileTest(
		[]string{`a=( [ "x y" ]=b)`},
		printsAs(`a=(["x y"]=b)`),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name: lit("a"),
					Array: &ArrayExpr{
						Elems: []*ArrayElem{
							{Index: word(dblQuoted(lit("x y"))), Value: litWord("b")},
						},
					},
				},
			},
		}, LangBash),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Array: arrValues(litWord("["), word(dblQuoted(lit("x y"))), litWord("]=b")),
				},
			},
		}, LangMirBSDKorn),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name: lit("a"),
					Array: &ArrayExpr{
						Elems: []*ArrayElem{{Index: litWord(` "x y" `), Value: litWord("b")}},
					},
				},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{
			"a=([x]= [y]=)",
			"a=(\n[x]=\n[y]=\n)",
		},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("x")},
				{Index: litWord("y")},
			}},
		}}}, LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Array: arrValues(litWord("[x]="), litWord("[y]=")),
				},
			},
		}, LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh requires numeric subscripts unless the array is associative"),
	),
	// A space after the `=` ends the element with an empty value.
	fileTest(
		[]string{"a=([1]= y)"},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("1")},
				{Value: litWord("y")},
			}},
		}}}, LangBash|LangZsh),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(litWords("[1]=", "y")...),
		}}}, LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"a=([1] =y)"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(litWords("[1]", "=y")...),
		}}}, LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "without \"=\", the element is a glob word"),
	),
	fileTest(
		[]string{"a=([1]+=y)"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(litWord("[1]+=y")),
		}}}, LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "TODO: support appending to array elements"),
	),
	fileTest(
		[]string{`a=(foo[0-9])`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Value: litWord("foo[0-9]")},
			}},
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=("foo"[0-9])`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Value: word(dblQuoted(lit("foo")), lit("[0-9]"))},
			}},
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// Only the `=` right after an element's subscript is an operator.
	fileTest(
		[]string{`a=(-D$k=v)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(word(lit("-D"), litParamExp("k"), lit("=v"))),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=("k"=v)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(word(dblQuoted(lit("k")), lit("=v"))),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=(x = y)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(litWords("x", "=", "y")...),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=(=v x ==w)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(litWords("=v", "x", "==w")...),
		}}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=([x]==v [y]=$k=w)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("x"), Value: litWord("=v")},
				{Index: litWord("y"), Value: word(litParamExp("k"), lit("=w"))},
			}},
		}}}, LangBash|LangZsh),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: arrValues(
				litWord("[x]==v"),
				word(lit("[y]="), litParamExp("k"), lit("=w")),
			),
		}}}, LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=($x[1]=v)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(word(litParamExp("x"), lit("[1]=v"))),
		}}}, LangBash|LangMirBSDKorn),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name: lit("a"),
			Array: arrValues(word(
				&ParamExp{Short: true, Param: lit("x"), Index: litWord("1")},
				lit("=v"),
			)),
		}}}, LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=($[1]=v)`},
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(word(lit("$"), lit("[1]=v"))),
		}}}, LangMirBSDKorn|LangZsh),
		langFile(&CallExpr{Assigns: []*Assign{{
			Name:  lit("a"),
			Array: arrValues(word(arithmExpBr(litWord("1")), lit("=v"))),
		}}}, LangBash),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"a[$i] b"},
		langErr("1:1: `a[b]` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(word(lit("a["), litParamExp("i"), lit("]")), litWord("b")), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[$i]` as a command"),
	),
	fileTest(
		[]string{`a["="]$b`},
		langErr("1:1: `a[b]` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(word(lit("a["), dblQuoted(lit("=")), lit("]"), litParamExp("b"))), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[=]$b` as a command"),
	),
	fileTest(
		[]string{`a["+="]$b`},
		langErr("1:1: `a[b]` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(word(lit("a["), dblQuoted(lit("+=")), lit("]"), litParamExp("b"))), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[+=]$b` as a command"),
	),
	fileTest(
		[]string{"a[$i=]$b"},
		langErr("1:5: `=` must follow a name", LangBash|LangMirBSDKorn),
		langErr("1:1: `a[b]` must be followed by `=`", LangZsh),
		langFile(call(word(lit("a["), litParamExp("i"), lit("=]"), litParamExp("b"))), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[$i=]$b` as a command"),
	),
	fileTest(
		[]string{"a[$i]+ b"},
		langErr("1:1: `a[b]+` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(word(lit("a["), litParamExp("i"), lit("]+")), litWord("b")), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[$i]` as a command"),
	),
	fileTest(
		[]string{"a=(<)"},
		langErr("1:4: array element values must be words", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"a=([)"},
		langErr("1:4: `[` must be followed by an expression", LangBash),
		langErr("1:4: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{{Name: lit("a"), Array: arrValues(litWord("["))}},
		}, LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh treats an unmatched `[` as a literal"),
	),
	fileTest(
		[]string{"a=([i)"},
		langErr("1:4: reached `)` without matching `[` with `]`", LangBash),
		langErr("1:4: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{{Name: lit("a"), Array: arrValues(litWord("[i"))}},
		}, LangMirBSDKorn),
	),
	fileTest(
		[]string{"a=([i])"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{{Name: lit("a"), Array: arrValues(litWord("[i]"))}},
		}, LangMirBSDKorn),
		flipConfirm(LangBash|LangZsh, "without \"=\", the element is a glob word"),
	),
	fileTest(
		[]string{"a[i]=(y)"},
		langErr("1:5: arrays cannot be nested", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{
					Name:  lit("a"),
					Index: litWord("i"),
					Array: arrValues(litWord("y")),
				},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{"a=([i]=(y))"},
		langErr("1:7: arrays cannot be nested", LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:8: array element values must be words", LangMirBSDKorn),
	),
	fileTest(
		[]string{"o=([0]=#"},
		langErr("1:8: array element values must be words", LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:3: reached EOF without matching `(` with `)`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"a=(x y) foo"},
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh|LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "the shells assign the array as a string"),
	),
	fileTest(
		[]string{"a[2]=x foo"},
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh|LangMirBSDKorn),
		langFile(litCall("a[2]=x", "foo"), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells assign the array as a string"),
	),
	fileTest(
		[]string{"a["},
		langErr("1:2: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:2: reached EOF without matching `[` with `]`", LangZsh),
		langFile(litWord("a["), LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh runs `a[` as a command"),
	),
	fileTest(
		[]string{"a[b"},
		langErr("1:2: reached EOF without matching `[` with `]`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("a[b"), LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh runs `a[` as a command"),
	),
	fileTest(
		[]string{"a[["},
		langErr("1:3: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn),
		langErr("1:2: reached EOF without matching `[` with `]`", LangZsh),
		langFile(litWord("a[["), LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh runs `a[` as a command"),
	),
	fileTest(
		[]string{"foo=(1 2)"},
		langErr("1:5: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&CallExpr{
			Assigns: []*Assign{
				{Name: lit("foo"), Array: arrValues(litWord("1"), litWord("2"))},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
}

// fileTestsDeclarations covers declaration builtins such as `declare` and `local`.
var fileTestsDeclarations = []fileTestCase{
	fileTest(
		[]string{"declare -f func"},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-f")},
				{Naked: true, Name: lit("func")},
			},
		}, LangBash|LangZsh),
		langFile(litStmt("declare", "-f", "func"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"(local bar)"},
		langFile(subshell(stmt(&DeclClause{
			Variant: lit("local"),
			Args:    litAssigns("bar"),
		})), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(litStmt("local", "bar")), LangPOSIX),
	),
	fileTest(
		[]string{"local {a,b}_c=1"},
		langFile(&DeclClause{
			Variant: lit("local"),
			Args:    []*Assign{{Naked: true, Value: litWord("{a,b}_c=1")}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("local", "{a,b}_c=1"), LangPOSIX),
	),
	fileTest(
		[]string{"typeset"},
		langFile(&DeclClause{Variant: lit("typeset")}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("typeset"), LangPOSIX),
	),
	fileTest(
		[]string{"export bar"},
		langFile(&DeclClause{
			Variant: lit("export"),
			Args:    litAssigns("bar"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("export", "bar"), LangPOSIX),
	),
	fileTest(
		[]string{"readonly -n"},
		langFile(&DeclClause{
			Variant: lit("readonly"),
			Args:    []*Assign{{Naked: true, Value: litWord("-n")}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("readonly", "-n"), LangPOSIX),
	),
	fileTest(
		[]string{"nameref bar="},
		langFile(&DeclClause{
			Variant: lit("nameref"),
			Args: []*Assign{{
				Name: lit("bar"),
			}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("nameref", "bar="), LangPOSIX),
	),
	fileTest(
		[]string{"declare -a +n -b$o foo=bar"},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-a")},
				{Naked: true, Value: litWord("+n")},
				{Naked: true, Value: word(lit("-b"), litParamExp("o"))},
				{Name: lit("foo"), Value: litWord("bar")},
			},
		}, LangBash|LangZsh),
		langFile(call(
			litWord("declare"),
			litWord("-a"),
			litWord("+n"),
			word(lit("-b"), litParamExp("o")),
			litWord("foo=bar"),
		), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"declare -a foo=(b1 $(b2))",
			"declare -a foo=(b1 `b2`)",
		},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-a")},
				{
					Name: lit("foo"),
					Array: arrValues(
						litWord("b1"),
						word(cmdSubst(litStmt("b2"))),
					),
				},
			},
		}, LangBash|LangZsh),
		langErr("1:16: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"local -a foo=(b1)"},
		langFile(&DeclClause{
			Variant: lit("local"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-a")},
				{
					Name:  lit("foo"),
					Array: arrValues(litWord("b1")),
				},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:14: the `local` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh does not allow arrays in declaration builtins"),
	),
	fileTest(
		[]string{"a=b local c"},
		langFile(&DeclClause{
			Variant: lit("local"),
			Args:    litAssigns("c"),
			Assigns: litAssigns("a=b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&CallExpr{
			Assigns: litAssigns("a=b"),
			Args:    litWords("local", "c"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"IFS=: local x=($(echo a:b))"},
		langFile(&DeclClause{
			Variant: lit("local"),
			Args: []*Assign{{
				Name:  lit("x"),
				Array: arrValues(word(cmdSubst(litStmt("echo", "a:b")))),
			}},
			Assigns: litAssigns("IFS=:"),
		}, LangBash|LangZsh|LangMirBSDKorn),
		langErr("1:15: the `local` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh does not allow arrays in declaration builtins"),
	),
	fileTest(
		[]string{"declare -A foo=([a]=b)"},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{
				{Naked: true, Value: litWord("-A")},
				{
					Name: lit("foo"),
					Array: &ArrayExpr{Elems: []*ArrayElem{{
						Index: litWord("a"),
						Value: litWord("b"),
					}}},
				},
			},
		}, LangBash|LangZsh),
		langErr("1:16: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare foo[a]="},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{{
				Name:  lit("foo"),
				Index: litWord("a"),
			}},
		}, LangBash|LangZsh),
		langFile(litCall("declare", "foo[a]="), LangPOSIX),
		langFile(call(litWord("declare"), word(lit("foo"), lit("[a]="))), LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare foo[*]"},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{{
				Name:  lit("foo"),
				Index: litWord("*"),
				Naked: true,
			}},
		}, LangBash|LangZsh),
		langFile(litCall("declare", "foo[*]"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`declare foo["x y"]`},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{{
				Name:  lit("foo"),
				Index: word(dblQuoted(lit("x y"))),
				Naked: true,
			}},
		}, LangBash),
		langFile(call(
			litWord("declare"),
			word(lit("foo["), dblQuoted(lit("x y")), lit("]")),
		), LangPOSIX),
		langFile(call(
			litWord("declare"),
			word(lit("foo"), lit("["), dblQuoted(lit("x y")), lit("]")),
		), LangMirBSDKorn),
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args:    []*Assign{{Naked: true, Name: lit("foo"), Index: litWord(`"x y"`)}},
		}, LangZsh),
	),
	fileTest(
		[]string{`declare foo['x y']`},
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args: []*Assign{{
				Name:  lit("foo"),
				Index: word(sglQuoted("x y")),
				Naked: true,
			}},
		}, LangBash),
		langFile(call(
			litWord("declare"),
			word(lit("foo["), sglQuoted("x y"), lit("]")),
		), LangPOSIX),
		langFile(call(
			litWord("declare"),
			word(lit("foo"), lit("["), sglQuoted("x y"), lit("]")),
		), LangMirBSDKorn),
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args:    []*Assign{{Naked: true, Name: lit("foo"), Index: litWord("'x y'")}},
		}, LangZsh),
	),
	fileTest(
		[]string{"declare -f $func >/dev/null"},
		langFile(&Stmt{
			Cmd: &DeclClause{
				Variant: lit("declare"),
				Args: []*Assign{
					{Naked: true, Value: litWord("-f")},
					{
						Naked: true,
						Value: word(litParamExp("func")),
					},
				},
			},
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("/dev/null")},
			},
		}, LangBash|LangZsh),
		langFile(&Stmt{
			Cmd:    call(litWord("declare"), litWord("-f"), word(litParamExp("func"))),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("/dev/null")}},
		}, LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare a\n{ x; }"},
		langFile(stmts(
			&DeclClause{
				Variant: lit("declare"),
				Args:    litAssigns("a"),
			},
			block(litStmt("x")),
		), LangBash|LangZsh),
		langFile(stmts(litCall("declare", "a"), block(litStmt("x"))), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"local a=$(b[c]) d[e]"},
		langFile(&DeclClause{
			Variant: lit("local"),
			Args: []*Assign{
				{Name: lit("a"), Value: word(cmdSubst(litStmt("b[c]")))},
				{Naked: true, Name: lit("d"), Index: litWord("e")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(
			litWord("local"),
			word(lit("a="), cmdSubst(litStmt("b[c]"))),
			litWord("d[e]"),
		), LangPOSIX),
	),
	fileTest(
		[]string{"local ("},
		langErr("1:7: `local` must be followed by names or assignments", LangBash|LangMirBSDKorn),
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"declare 0=${o}"},
		langErr("1:9: invalid var name", LangBash|LangZsh),
		langFile(call(litWord("declare"), word(lit("0="), &ParamExp{Param: lit("o")})), LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh can assign to positional parameters"),
	),
	fileTest(
		[]string{"declare ab=${o})"},
		langErr("1:16: statements must be separated by &, ; or a newline", LangBash|LangZsh),
		langErr("1:16: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"export ab=$0("},
		langErr("1:13: `export` must be followed by names or assignments", LangBash|LangMirBSDKorn),
		langErr("1:13: reached EOF without matching `(` with `)`", LangZsh),
		langErr("1:13: the `export` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangZsh, "zsh treats an unmatched `(` as a literal"),
	),
	fileTest(
		[]string{"declare {x,y}=(1 2)"},
		langErr("1:15: `declare` must be followed by names or assignments", LangBash),
		langErr("1:15: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		langFile(&DeclClause{
			Variant: lit("declare"),
			Args:    []*Assign{{Naked: true, Value: word(lit("{x,y}="), lit("(1 2)"))}},
		}, LangZsh),
	),
	fileTest(
		[]string{"a=(x y) local foo"},
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh|LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "the shells assign the array as a string"),
	),
}

// fileTestsRedirects covers redirects and herestrings.
var fileTestsRedirects = []fileTestCase{
	fileTest(
		[]string{
			"foo >a >>b <c",
			"foo > a >> b < c",
			">a >>b <c foo",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("a")},
				{Op: AppOut, Word: litWord("b")},
				{Op: RdrIn, Word: litWord("c")},
			},
		}),
	),
	fileTest(
		[]string{
			"foo bar >a",
			"foo >a bar",
		},
		langFile(&Stmt{
			Cmd: litCall("foo", "bar"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("a")},
			},
		}),
	),
	fileTest(
		[]string{`>a >\b`},
		langFile(&Stmt{
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("a")},
				{Op: RdrOut, Word: litWord(`\b`)},
			},
		}),
	),
	fileTest(
		[]string{">a\n>b", ">a; >b"},
		langFile([]*Stmt{
			{Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("a")},
			}},
			{Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("b")},
			}},
		}),
	),
	fileTest(
		[]string{"foo1\nfoo2 >r2", "foo1; >r2 foo2"},
		langFile([]*Stmt{
			litStmt("foo1"),
			{
				Cmd: litCall("foo2"),
				Redirs: []*Redirect{
					{Op: RdrOut, Word: litWord("r2")},
				},
			},
		}),
	),
	fileTest(
		[]string{"foo >bar$(etc)", "foo >b\\\nar`etc`"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: word(
					lit("bar"),
					cmdSubst(litStmt("etc")),
				)},
			},
		}),
	),
	fileTest(
		[]string{
			"a=b c=d foo >x <y",
			"a=b c=d >x <y foo",
			">x a=b c=d <y foo",
			">x <y a=b c=d foo",
			"a=b >x c=d foo <y",
		},
		langFile(&Stmt{
			Cmd: &CallExpr{
				Assigns: litAssigns("a=b", "c=d"),
				Args:    litWords("foo"),
			},
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("x")},
				{Op: RdrIn, Word: litWord("y")},
			},
		}),
	),
	fileTest(
		[]string{"foo >&2 <&0 2>file 345>file <>f2"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: DplOut, Word: litWord("2")},
				{Op: DplIn, Word: litWord("0")},
				{Op: RdrOut, N: lit("2"), Word: litWord("file")},
				{Op: RdrOut, N: lit("345"), Word: litWord("file")},
				{Op: RdrInOut, Word: litWord("f2")},
			},
		}),
	),
	fileTest(
		[]string{
			"foo bar >file",
			"foo bar>file",
		},
		langFile(&Stmt{
			Cmd: litCall("foo", "bar"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("file")},
			},
		}),
	),
	fileTest(
		[]string{"true &>a"},
		langFile(&Stmt{
			Cmd: litCall("true"),
			Redirs: []*Redirect{
				{Op: RdrAll, Word: litWord("a")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: `&>` redirects are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangPOSIX, "POSIX shells tend to parse &> as & > hence it runs as two commands"),
	),
	fileTest(
		[]string{"true &>>b"},
		langFile(&Stmt{
			Cmd: litCall("true"),
			Redirs: []*Redirect{
				{Op: AppAll, Word: litWord("b")},
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: `&>>` redirects are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangPOSIX, "POSIX shells tend to parse &> as & > hence it runs as two commands"),
	),
	fileTest(
		[]string{"foo 2>file bar", "2>file foo bar"},
		langFile(&Stmt{
			Cmd: litCall("foo", "bar"),
			Redirs: []*Redirect{
				{Op: RdrOut, N: lit("2"), Word: litWord("file")},
			},
		}),
	),
	fileTest(
		[]string{"a >f1\nb >f2", "a >f1; b >f2"},
		langFile([]*Stmt{
			{
				Cmd:    litCall("a"),
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f1")}},
			},
			{
				Cmd:    litCall("b"),
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f2")}},
			},
		}),
	),
	fileTest(
		[]string{"foo >|bar"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrClob, Word: litWord("bar")},
			},
		}),
	),
	fileTest(
		[]string{"foo >>|a &>|b &>>|c"},
		langErr("1:5: `>>|` redirects are a zsh feature; tried parsing as LANG"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: AppClob, Word: litWord("a")},
				{Op: RdrAllClob, Word: litWord("b")},
				{Op: AppAllClob, Word: litWord("c")},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{"foo >|a >>|b &>|c &>>|d"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrClob, Word: litWord("a")},
				{Op: AppClob, Word: litWord("b")},
				{Op: RdrAllClob, Word: litWord("c")},
				{Op: AppAllClob, Word: litWord("d")},
			},
		}, LangZsh),
		langErr("1:9: `>>|` redirects are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo >!a >>!b &>!c &>>!d"},
		printsAs("foo >|a >>|b &>|c &>>|d"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrClob, Word: litWord("a")},
				{Op: AppClob, Word: litWord("b")},
				{Op: RdrAllClob, Word: litWord("c")},
				{Op: AppAllClob, Word: litWord("d")},
			},
		}, LangZsh),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("!a")},
				{Op: AppOut, Word: litWord("!b")},
				{Op: RdrAll, Word: litWord("!c")},
				{Op: AppAll, Word: litWord("!d")},
			},
		}, LangBash|LangMirBSDKorn),
		langErr("1:14: `&>` redirects are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangPOSIX, "POSIX shells tend to parse &> as & > hence it runs as two commands"),
	),
	fileTest(
		[]string{
			"foo &>|a &>>c &>>|d",
			"foo >&|a >>&c >>&|d",
			"foo &>!a >>&c >>&!d",
			"foo >&!a >>&c >>&!d",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrAllClob, Word: litWord("a")},
				{Op: AppAll, Word: litWord("c")},
				{Op: AppAllClob, Word: litWord("d")},
			},
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"foo <<<input",
			"foo <<< input",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   WordHdoc,
				Word: litWord("input"),
			}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:5: herestrings are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			`foo <<<"spaced input"`,
			`foo <<< "spaced input"`,
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   WordHdoc,
				Word: word(dblQuoted(lit("spaced input"))),
			}},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:5: herestrings are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo {fd}<f"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrIn, N: lit("{fd}"), Word: litWord("f")},
			},
		}, LangBash|LangZsh),
		langErr("1:5: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	// Only bash allows an array element as the fd variable. See issue #719.
	fileTest(
		[]string{"foo {fds[3]}<f"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{Op: RdrIn, N: lit("{fds[3]}"), Word: litWord("f")},
			},
		}, LangBash),
		langErr("1:5: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		langFile(&Stmt{
			Cmd:    litCall("foo", "{fds[3]}"),
			Redirs: []*Redirect{{Op: RdrIn, Word: litWord("f")}},
		}, LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh treats `{fds[3]}` as an argument; we are stricter so that users do not expect it to work"),
	),
	fileTest(
		[]string{"if foo; then bar; fi >/dev/null"},
		langFile(&Stmt{
			Cmd: &IfClause{
				Cond: litStmts("foo"),
				Then: litStmts("bar"),
			},
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("/dev/null")},
			},
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">/dev/null if foo; then bar; fi"},
		printsAs("if foo; then bar; fi >/dev/null"),
		langFile(&Stmt{
			Cmd:    &IfClause{Cond: litStmts("foo"), Then: litStmts("bar")},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("/dev/null")}},
		}, LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo >f | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: &Stmt{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{
					{Op: RdrOut, Word: litWord("f")},
				},
			},
			Y: litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"(foo) >f | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: &Stmt{
				Cmd: subshell(litStmt("foo")),
				Redirs: []*Redirect{
					{Op: RdrOut, Word: litWord("f")},
				},
			},
			Y: litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"foo | >f"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y: &Stmt{Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("f")},
			}},
		}),
	),
	fileTest(
		// <2-3 is a redirect, not a numeric range glob (no closing >).
		[]string{"echo <2-3"},
		langFile(&Stmt{
			Cmd:    litCall("echo"),
			Redirs: []*Redirect{{Op: RdrIn, Word: litWord("2-3")}},
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">f { foo; }"},
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		printsAs("{ foo; } >f"),
		langFile(&Stmt{
			Cmd:    block(litStmt("foo")),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangZsh),
	),
	fileTest(
		[]string{"echo >"},
		langErr("1:6: `>` must be followed by a word"),
	),
	fileTest(
		[]string{"echo >>"},
		langErr("1:6: `>>` must be followed by a word"),
	),
	fileTest(
		[]string{"echo <"},
		langErr("1:6: `<` must be followed by a word"),
	),
	fileTest(
		[]string{"echo 2>"},
		langErr("1:7: `>` must be followed by a word"),
	),
	fileTest(
		[]string{"echo <\nbar"},
		langErr("1:6: `<` must be followed by a word"),
	),
	fileTest(
		[]string{"echo | < #bar"},
		langErr("1:8: `<` must be followed by a word"),
	),
	fileTest(
		[]string{"echo && > #"},
		langErr("1:9: `>` must be followed by a word"),
	),
	fileTest(
		[]string{"echo <<<"},
		langErr("1:6: `<<<` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: herestrings are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo {var}>foo"},
		langErr("1:6: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		langFile(&Stmt{
			Cmd:    litCall("echo"),
			Redirs: []*Redirect{{Op: RdrOut, N: lit("{var}"), Word: litWord("foo")}},
		}, LangBash|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh treats `{var}` as an argument; we are stricter so that users do not expect it to work"),
	),
}

// fileTestsHeredoc covers heredocs.
var fileTestsHeredoc = []fileTestCase{
	fileTest(
		[]string{
			"foo <<EOF\nbar\nEOF",
			"foo <<EOF \nbar\nEOF",
			"foo <<EOF\t\nbar\nEOF",
			"foo <<EOF\r\nbar\r\nEOF\r\n",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\n\nbar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("\nbar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\nbar\n\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\n1\n2\n3\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("1\n2\n3\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<ÉOF\nbar\nÉOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("ÉOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<ÉOF\nÉOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("ÉOF"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<'ÉOF'\nbar\nÉOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("ÉOF")),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"a <<EOF\nfoo$bar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit("foo"),
					litParamExp("bar"),
					lit("\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{"a <<EOF\n\"$bar\"\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit(`"`),
					litParamExp("bar"),
					lit("\"\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{"a <<EOF\n$''$bar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit("$"),
					lit("''"),
					litParamExp("bar"),
					lit("\n"),
				),
			}},
		}, LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{
			"a <<EOF\n$(b)\nc\nEOF",
			"a <<EOF\n`b`\nc\nEOF",
		},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					cmdSubst(litStmt("b")),
					lit("\nc\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{
			"a <<EOF\nfoo$(bar)baz\nEOF",
			"a <<EOF\nfoo`bar`baz\nEOF",
		},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit("foo"),
					cmdSubst(litStmt("bar")),
					lit("baz\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{"a <<EOF\n\\${\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("a"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("\\${\n"),
			}},
		}),
	),
	fileTest(
		[]string{
			"{\n\tfoo <<EOF\nbar\nEOF\n}",
			"{ foo <<EOF\nbar\nEOF\n}",
		},
		langFile(block(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		})),
	),
	fileTest(
		[]string{
			"$(\n\tfoo <<EOF\nbar\nEOF\n)",
			"$(foo <<EOF\nbar\nEOF\n)",
			"`\nfoo <<EOF\nbar\nEOF\n`",
			"`foo <<EOF\nbar\nEOF`",
		},
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		})),
	),
	fileTest(
		[]string{
			"foo <<EOF\nbar\nEOF$(oops)\nEOF",
			"foo <<EOF\nbar\nEOF`oops`\nEOF",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit("bar\nEOF"),
					cmdSubst(litStmt("oops")),
					lit("\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{
			"foo <<EOF\nbar\nNOTEOF$(oops)\nEOF",
			"foo <<EOF\nbar\nNOTEOF`oops`\nEOF",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(
					lit("bar\nNOTEOF"),
					cmdSubst(litStmt("oops")),
					lit("\n"),
				),
			}},
		}),
	),
	fileTest(
		[]string{
			"$(\n\tfoo <<'EOF'\nbar\nEOF\n)",
			"$(foo <<'EOF'\nbar\nEOF\n)",
			"`\nfoo <<'EOF'\nbar\nEOF\n`",
			"`foo <<'EOF'\nbar\nEOF`",
		},
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar\n"),
			}},
		})),
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\nEOF`oops`\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar\nEOF`oops`\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\nNOTEOF`oops`\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar\nNOTEOF`oops`\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF >f\nbar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{
				{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("bar\n"),
				},
				{Op: RdrOut, Word: litWord("f")},
			},
		}),
	),
	fileTest(
		[]string{"foo <<EOF && {\nbar\nEOF\n\tetc\n}"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: &Stmt{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("bar\n"),
				}},
			},
			Y: stmt(block(litStmt("etc"))),
		}),
	),
	fileTest(
		[]string{"foo <<EOF && (\nbar\nEOF\n\tetc\n)"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: &Stmt{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("bar\n"),
				}},
			},
			Y: stmt(subshell(litStmt("etc"))),
		}),
	),
	fileTest(
		// The heredoc body starts at the first newline, inside the subshell.
		[]string{"foo <<EOF && (\n\tetc\n)\nbar\nEOF"},
		langErr("1:14: `(` must be followed by a statement list", LangPOSIX|LangBash),
		langErr("1:14: reached EOF without matching `(` with `)`", LangMirBSDKorn|LangZsh),
	),
	fileTest(
		// dash does not accept this one
		[]string{"<<EOF $(\n\tfoo\n)\nbar\nEOF"},
		printsAs("$(\n\tfoo\n) <<EOF\nbar\nEOF"),
		langFile(&Stmt{
			Cmd: call(word(cmdSubst(litStmt("foo")))),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}, LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{
			"$(\n\tfoo\n) <<EOF\nbar\nEOF",
			"`\n\tfoo\n` <<EOF\nbar\nEOF",
			"<<EOF `\n\tfoo\n`\nbar\nEOF",
		},
		langFile(&Stmt{
			Cmd: call(word(cmdSubst(litStmt("foo")))),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{
			"$((foo)) <<EOF\nbar\nEOF",
			"<<EOF $((\n\tfoo\n))\nbar\nEOF",
		},
		langFile(&Stmt{
			Cmd: call(word(arithmExp(litWord("foo")))),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	// The closing line's leading tabs are not part of the body.
	fileTest(
		[]string{"if true; then\n\tfoo <<-EOF\n\t\tbar\n\tEOF\nfi"},
		langFile(&IfClause{
			Cond: litStmts("true"),
			Then: []*Stmt{{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   DashHdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("\t\tbar\n"),
				}},
			}},
		}),
	),
	fileTest(
		[]string{"if true; then\n\tfoo <<-EOF\n\tEOF\nfi"},
		langFile(&IfClause{
			Cond: litStmts("true"),
			Then: []*Stmt{{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   DashHdoc,
					Word: litWord("EOF"),
				}},
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\nEOF_body\nEOF\nfoo2"},
		langFile([]*Stmt{
			{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("EOF_body\n"),
				}},
			},
			litStmt("foo2"),
		}),
	),
	fileTest(
		[]string{"foo <<FOOBAR\nbar\nFOOBAR"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("FOOBAR"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<\"EOF\"\nbar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(dblQuoted(lit("EOF"))),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'\nEOF_body\nEOF\nfoo2"},
		langFile([]*Stmt{
			{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: word(sglQuoted("EOF")),
					Hdoc: litWord("EOF_body\n"),
				}},
			},
			litStmt("foo2"),
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'\n${\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("${\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<\"EOF\"2\n$bar\nEOF2"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(dblQuoted(lit("EOF")), lit("2")),
				Hdoc: litWord("$bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'2\n$bar\nEOF2"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF"), lit("2")),
				Hdoc: litWord("$bar\n"),
			}},
		}),
	),
	fileTest(
		// Within double quotes, a backslash only escapes $, `, ", or \.
		[]string{"foo <<\"EOF\\$\\`\\\"\\\\\\q\"\nbar\nEOF$`\"\\\\q\nEOF\\$\\`\\\"\\\\\\q"},
		langFile([]*Stmt{
			{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: word(dblQuoted(lit("EOF\\$\\`\\\"\\\\\\q"))),
					Hdoc: litWord("bar\n"),
				}},
			},
			litStmt("EOF\\$\\`\\\"\\\\\\q"),
		}),
	),
	fileTest(
		[]string{"foo <<\\EOF\nbar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("\\EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\nbar\\\nbaz\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(lit("bar"), lit("baz\n")),
			}},
		}),
	),
	fileTest(
		[]string{
			"foo <<'EOF'\nbar\\\nEOF",
			"foo <<'EOF'\nbar\\\r\nEOF",
			"foo <<'EOF'\nbar\\\r\nEOF\r\n",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar\\\n"),
			}},
		}),
	),
	fileTest(
		[]string{
			"foo <<-EOF\n\tbar\nEOF",
			"foo <<-EOF\r\n\tbar\r\nEOF\r\n",
		},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("\tbar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<-EOF\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
			}},
		}),
	),
	// The closing line's leading tabs are not part of the body.
	fileTest(
		[]string{"foo <<-EOF\n\t$bar\n\t\tEOF"},
		printsAs("foo <<-EOF\n\t$bar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
				Hdoc: word(lit("\t"), litParamExp("bar"), lit("\n")),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tbar\n\t\tEOF"},
		printsAs("foo <<-'EOF'\n\tbar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("\tbar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tEOF"},
		printsAs("foo <<-'EOF'\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: word(sglQuoted("EOF")),
			}},
		}),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tbar\nEOF"},
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("\tbar\n"),
			}},
		}),
	),
	// Only mksh rejects heredocs ending at EOF or at a closing backquote;
	// the printer adds their missing closing lines.
	fileTest(
		[]string{"foo <<EOF", "foo <<EOF\n", "foo <<EOF\n\\\n"},
		printsAs("foo <<EOF\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar", "foo <<EOF\nbar\\\n"},
		printsAs("foo <<EOF\nbar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar"),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar\n"},
		printsAs("foo <<EOF\nbar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\n$bar"},
		printsAs("foo <<EOF\n$bar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: word(litParamExp("bar")),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar\\"},
		printsAs("foo <<EOF\nbar\\\\\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord(`bar\`),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\\"},
		printsAs("foo <<'EOF'\nbar\\\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord(`bar\`),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n\tbar"},
		printsAs("foo <<-EOF\n\tbar\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("\tbar"),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n\tbar\n\t"},
		printsAs("foo <<-EOF\n\tbar\n\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("\tbar\n\t"),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n$bar\t"},
		printsAs("foo <<-EOF\n\t$bar\t\nEOF"),
		langFile(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: litWord("EOF"),
				Hdoc: word(litParamExp("bar"), lit("\t")),
			}},
		}),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF || bar <<EOF\nbaz\nEOF"},
		printsAs("foo <<EOF || bar <<EOF\nbaz\nEOF\nEOF"),
		langFile(&BinaryCmd{
			Op: OrStmt,
			X: &Stmt{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("baz\n"),
				}},
			},
			Y: &Stmt{
				Cmd: litCall("bar"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
				}},
			},
		}),
		langErr("1:18: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"`foo <<EOF\nbar`"},
		printsAs("$(\n\tfoo <<EOF\nbar\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar"),
			}},
		})),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<'EOF'\nbar`"},
		printsAs("$(\n\tfoo <<'EOF'\nbar\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar"),
			}},
		})),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<EOF`"},
		printsAs("$(\n\tfoo <<EOF\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
			}},
		})),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<EOF`\nbar\nEOF"},
		printsAs("$(\n\tfoo <<EOF\nEOF\n)\nbar\nEOF"),
		langFile([]*Stmt{
			stmt(call(word(cmdSubst(&Stmt{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
				}},
			})))),
			litStmt("bar"),
			litStmt("EOF"),
		}),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"f1 <<EOF1\nh1\nEOF1\nf2 <<EOF2\nh2\nEOF2",
			"f1 <<EOF1; f2 <<EOF2\nh1\nEOF1\nh2\nEOF2",
		},
		langFile([]*Stmt{
			{
				Cmd: litCall("f1"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF1"),
					Hdoc: litWord("h1\n"),
				}},
			},
			{
				Cmd: litCall("f2"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF2"),
					Hdoc: litWord("h2\n"),
				}},
			},
		}),
	),
	fileTest(
		[]string{
			"a <<EOF\nfoo\nEOF\nb\nb\nb\nb\nb\nb\nb\nb\nb",
			"a <<EOF;b;b;b;b;b;b;b;b;b\nfoo\nEOF",
		},
		langFile([]*Stmt{
			{
				Cmd: litCall("a"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("foo\n"),
				}},
			},
			litStmt("b"), litStmt("b"), litStmt("b"),
			litStmt("b"), litStmt("b"), litStmt("b"),
			litStmt("b"), litStmt("b"), litStmt("b"),
		}),
	),
	fileTest(
		[]string{
			"foo \"\narg\" <<EOF\nbar\nEOF",
			"foo <<EOF \"\narg\"\nbar\nEOF",
		},
		langFile(&Stmt{
			Cmd: call(
				litWord("foo"),
				word(dblQuoted(lit("\narg"))),
			),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}),
	),
	fileTest(
		[]string{"case $i in 1) cat <<EOF ;;\nfoo\nEOF\nesac"},
		langFile(&CaseClause{
			Word: word(litParamExp("i")),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("1"),
				Stmts: []*Stmt{{
					Cmd: litCall("cat"),
					Redirs: []*Redirect{{
						Op:   Hdoc,
						Word: litWord("EOF"),
						Hdoc: litWord("foo\n"),
					}},
				}},
			}},
		}),
	),
	fileTest(
		[]string{"<<EOF | b\nfoo\nEOF"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: &Stmt{Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("foo\n"),
			}}},
			Y: litStmt("b"),
		}),
	),
	fileTest(
		[]string{"<<EOF1 <<EOF2 | c && d\nEOF1\nEOF2"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&BinaryCmd{
				Op: Pipe,
				X: &Stmt{Redirs: []*Redirect{
					{Op: Hdoc, Word: litWord("EOF1")},
					{Op: Hdoc, Word: litWord("EOF2")},
				}},
				Y: litStmt("c"),
			}),
			Y: litStmt("d"),
		}),
	),
	fileTest(
		[]string{
			"<<EOF && { bar; }\nhdoc\nEOF",
			"<<EOF &&\nhdoc\nEOF\n{ bar; }",
		},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: &Stmt{Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("hdoc\n"),
			}}},
			Y: stmt(block(litStmt("bar"))),
		}),
	),
	fileTest(
		[]string{"foo() {\n\t<<EOF && { bar; }\nhdoc\nEOF\n}"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body: stmt(block(stmt(&BinaryCmd{
				Op: AndStmt,
				X: &Stmt{Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("hdoc\n"),
				}}},
				Y: stmt(block(litStmt("bar"))),
			}))),
		}),
	),
	fileTest(
		[]string{"<<"},
		langErr("1:1: `<<` must be followed by a word"),
	),
	fileTest(
		[]string{"`<<`"},
		langErr("1:2: `<<` must be followed by a word"),
	),
	fileTest(
		[]string{"echo `cat <<"},
		langErr("1:11: `<<` must be followed by a word"),
	),
	fileTest(
		[]string{"<<EOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\nEOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: Hdoc, Word: litWord("EOF")}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\n\\"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\n\\\\\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{{Op: Hdoc, Word: litWord("EOF"), Hdoc: litWord(`\`)}},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\n\\\n"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\nEOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: Hdoc, Word: litWord("EOF")}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\nfoo\\\nEOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\nfoo\\\nEOF\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{
				{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: word(lit("foo"), lit("EOF")),
				},
			},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<'EOF'\n\\\n"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<'EOF'\n\\\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{
				{
					Op:   Hdoc,
					Word: word(sglQuoted("EOF")),
					Hdoc: litWord("\\\n"),
				},
			},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF <`\n#\n`\n``"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF <$(\n\t#\n)\n$()\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{
				{Op: Hdoc, Word: litWord("EOF"), Hdoc: word(cmdSubst())},
				{Op: RdrIn, Word: word(cmdSubst())},
			},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<'EOF'"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<'EOF'\nEOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: Hdoc, Word: word(sglQuoted("EOF"))}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<\\EOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<\\EOF\nEOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: Hdoc, Word: litWord(`\EOF`)}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<\\\\EOF"},
		langErr("1:1: unclosed here-document `\\EOF`", LangMirBSDKorn),
		printsAs("<<\\\\EOF\n\\EOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: Hdoc, Word: litWord(`\\EOF`)}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-EOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-EOF\nEOF"),
		langFile(&Stmt{Redirs: []*Redirect{{Op: DashHdoc, Word: litWord("EOF")}}}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-EOF\n\t"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-EOF\n\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{{Op: DashHdoc, Word: litWord("EOF"), Hdoc: litWord("\t")}},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-'EOF'\n\t"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-'EOF'\n\nEOF"),
		langFile(&Stmt{
			Redirs: []*Redirect{
				{
					Op:   DashHdoc,
					Word: word(sglQuoted("EOF")),
					Hdoc: litWord("\t"),
				},
			},
		}, LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<\nEOF\nbar\nEOF"},
		langErr("1:1: `<<` must be followed by a word"),
	),
	fileTest(
		[]string{"$(<<EOF\nNOTEOF)"},
		langErr("1:1: reached EOF without matching `$(` with `)`", LangBash|LangPOSIX|LangZsh),
		langErr("1:3: unclosed here-document `EOF`", LangMirBSDKorn),
		// Note that this fails on external shells as they treat ")" as part of the heredoc.
	),
	// Bash and mksh let the `)` ending a substitution follow the closing word.
	fileTest(
		[]string{"$(foo <<EOF\nbar\nEOF)"},
		printsAs("$(foo <<EOF\nbar\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$(foo <<'EOF'\nbar)EOF\nEOF)"},
		printsAs("$(foo <<'EOF'\nbar)EOF\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(sglQuoted("EOF")),
				Hdoc: litWord("bar)EOF\n"),
			}},
		}), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$(foo <<-a$\n\tbar\n\ta$)"},
		printsAs("$(foo <<-a$\n\tbar\na$\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: word(lit("a"), lit("$")),
				Hdoc: litWord("\tbar\n"),
			}},
		}), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$( (foo <<EOF\nbar\nEOF))"},
		printsAs("$( (foo <<EOF\nbar\nEOF\n) )"),
		langFile(cmdSubst(stmt(subshell(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}))), LangBash|LangMirBSDKorn),
		langErr("1:4: reached EOF without matching `(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"<(foo <<EOF\nbar\nEOF)"},
		printsAs("<(foo <<EOF\nbar\nEOF\n)"),
		langFile(&ProcSubst{
			Op: CmdIn,
			Stmts: []*Stmt{{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("bar\n"),
				}},
			}},
		}, LangBash),
		langErr("1:1: reached EOF without matching `<(` with `)`", LangZsh),
		langErr("1:1: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$(foo <<EOF\nEOF)\nEOF\n)"},
		langErr("4:1: `)` can only be used to close a subshell", LangBash|LangMirBSDKorn),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("EOF)\n"),
			}},
		}), LangPOSIX|LangZsh),
	),
	// Outside of a substitution, the closing word must be alone in its line.
	fileTest(
		[]string{"foo $(bar) <<EOF\nEOF)\nEOF"},
		langFile(&Stmt{
			Cmd: call(litWord("foo"), word(cmdSubst(litStmt("bar")))),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("EOF)\n"),
			}},
		}),
	),
	fileTest(
		[]string{"$(${ foo <<EOF\nEOF)\nEOF\n})"},
		langFile(cmdSubst(stmt(call(word(&CmdSubst{
			TempFile: true,
			Stmts: []*Stmt{{
				Cmd: litCall("foo"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("EOF)\n"),
				}},
			}},
		})))), LangBash|LangMirBSDKorn),
		langErr("1:3: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh also ends the heredoc at `EOF)` inside `${ stmts;}`"),
	),
	// A literal `$` in the delimiter, as in `a$` or `$/b`.
	fileTest(
		[]string{"$(cat <<a$\nfoo\na$\n)", "`cat <<a$\nfoo\na$`"},
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("cat"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: word(lit("a"), lit("$")),
				Hdoc: litWord("foo\n"),
			}},
		})),
	),
	fileTest(
		[]string{"$(cat <<-$/b\n\t$/b\n)"},
		printsAs("$(cat <<-$/b\n$/b\n)"),
		langFile(cmdSubst(&Stmt{
			Cmd: litCall("cat"),
			Redirs: []*Redirect{{
				Op:   DashHdoc,
				Word: word(lit("$"), lit("/b")),
			}},
		})),
	),
	fileTest(
		[]string{"cat <<$\n$x\n$\nfoo"},
		langFile([]*Stmt{
			{
				Cmd: litCall("cat"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("$"),
					Hdoc: word(litParamExp("x"), lit("\n")),
				}},
			},
			litStmt("foo"),
		}),
	),
	fileTest(
		[]string{"`<<EOF\nNOTEOF`"},
		langErr("1:2: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("$(\n\t<<EOF\nNOTEOF\nEOF\n)"),
		langFile(cmdSubst(&Stmt{
			Redirs: []*Redirect{{Op: Hdoc, Word: litWord("EOF"), Hdoc: litWord("NOTEOF")}},
		}), LangBash|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"<<EOF\n$(()a"},
		langErr("2:3: anonymous functions are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash),
		langErr("2:5: statements must be separated by &, ; or a newline", LangMirBSDKorn),
		langErr("2:1: reached EOF without matching `$(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"<<EOF\n`))"},
		langErr("2:2: `)` can only be used to close a subshell"),
	),
	fileTest(
		[]string{"<<$ <<0\n$(<<$<<"},
		langErr("2:6: `<<` must be followed by a word", LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"<<$bar\n$bar"},
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	fileTest(
		[]string{"<<${bar}\n${bar}"},
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	fileTest(
		[]string{"<<$(bar)\n$(bar)"},
		langErr("1:3: expansions not allowed in heredoc words", LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
		flipConfirm(LangBash|LangPOSIX|LangZsh, "we are stricter"),
	),
	fileTest(
		[]string{"<<$-\n$-"},
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	fileTest(
		[]string{"<<`bar`\n`bar`"},
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	fileTest(
		[]string{"<<\"$bar\"\n$bar"},
		langErr("1:4: expansions not allowed in heredoc words"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	fileTest(
		[]string{"<<a <<0\n$(<<$<<"},
		langErr("2:6: `<<` must be followed by a word"),
	),
	fileTest(
		[]string{"foo << < bar"},
		langErr("1:5: `<<` must be followed by a word", LangPOSIX|LangBash|LangMirBSDKorn|LangZsh),
	),
}

// fileTestsLists covers pipelines, lists, negation, and backgrounding.
var fileTestsLists = []fileTestCase{
	fileTest(
		[]string{
			"foo\nbar",
			"foo; bar;",
			"foo;bar;",
			"\nfoo\nbar\n",
			"foo\r\nbar\r\n",
		},
		langFile(litStmts("foo", "bar")),
	),
	fileTest(
		[]string{"foo && bar", "foo&&bar", "foo &&\nbar"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"foo &&\n\tbar"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"foo || bar", "foo||bar", "foo ||\nbar"},
		langFile(&BinaryCmd{
			Op: OrStmt,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"if a; then b; fi || while a; do b; done"},
		langFile(&BinaryCmd{
			Op: OrStmt,
			X: stmt(&IfClause{
				Cond: litStmts("a"),
				Then: litStmts("b"),
			}),
			Y: stmt(&WhileClause{
				Cond: litStmts("a"),
				Do:   litStmts("b"),
			}),
		}),
	),
	fileTest(
		[]string{"foo && bar1 || bar2"},
		langFile(&BinaryCmd{
			Op: OrStmt,
			X: stmt(&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("foo"),
				Y:  litStmt("bar1"),
			}),
			Y: litStmt("bar2"),
		}),
	),
	fileTest(
		[]string{"a || b || c || d"},
		langFile(&BinaryCmd{
			Op: OrStmt,
			X: stmt(&BinaryCmd{
				Op: OrStmt,
				X: stmt(&BinaryCmd{
					Op: OrStmt,
					X:  litStmt("a"),
					Y:  litStmt("b"),
				}),
				Y: litStmt("c"),
			}),
			Y: litStmt("d"),
		}),
	),
	fileTest(
		[]string{"foo | bar", "foo|bar", "foo |\n#etc\nbar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"foo | bar | extra"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			}),
			Y: litStmt("extra"),
		}),
	),
	fileTest(
		[]string{"foo | a=b bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y: stmt(&CallExpr{
				Assigns: litAssigns("a=b"),
				Args:    litWords("bar"),
			}),
		}),
	),
	fileTest(
		[]string{"foo |&"},
		langFile(&Stmt{Cmd: litCall("foo"), Coprocess: true}, LangMirBSDKorn),
		langErr("1:5: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("1:5: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo \\\n\t|&"},
		langFile(&Stmt{Cmd: litCall("foo"), Coprocess: true}, LangMirBSDKorn),
		langErr("2:2: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("2:2: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo |& bar"},
		langFile(&BinaryCmd{
			Op: PipeAll,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}, LangBash|LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Coprocess: true},
			litStmt("bar"),
		}, LangMirBSDKorn),
		langErr("1:5: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo|&bar"},
		printsAs("foo |& bar"),
		langFile(&BinaryCmd{
			Op: PipeAll,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		}, LangBash|LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Coprocess: true},
			litStmt("bar"),
		}, LangMirBSDKorn),
		langErr("1:4: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo &|"},
		langFile(&Stmt{Cmd: litCall("foo"), Disown: true}, LangZsh),
		langErr("1:6: `|` can only immediately follow a statement", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo &!"},
		printsAs("foo &|"),
		langFile(&Stmt{Cmd: litCall("foo"), Disown: true}, LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Background: true},
			{Negated: true},
		}, LangBash),
		langErr("1:6: `!` cannot form a statement alone", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo &|\nbar"},
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Disown: true},
			litStmt("bar"),
		}, LangZsh),
		langErr("1:6: `|` can only immediately follow a statement", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"! foo"},
		langFile(&Stmt{
			Negated: true,
			Cmd:     litCall("foo"),
		}),
	),
	// A lone `!` negates nothing, so it exits with status 1.
	fileTest(
		[]string{"!", "!;", "!\n"},
		langFile(&Stmt{Negated: true}, LangBash|LangZsh),
		langErr("1:1: `!` cannot form a statement alone", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ !; }", "{ ! ; }", "{ !\n}"},
		langFile(block(&Stmt{Negated: true}), LangBash|LangZsh),
		langErr("1:3: `!` cannot form a statement alone", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"! &"},
		langFile(&Stmt{Negated: true, Background: true}, LangBash),
		langErr("1:1: `!` cannot form a statement alone", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"(!)"},
		printsAs("(!;)"),
		langFile(subshell(&Stmt{Negated: true}), LangZsh),
		langErr("1:2: `!` cannot form a statement alone", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ ! && foo; }"},
		langFile(block(stmt(&BinaryCmd{
			Op: AndStmt,
			X:  &Stmt{Negated: true},
			Y:  litStmt("foo"),
		})), LangZsh),
		langErr("1:3: `!` cannot form a statement alone", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"time !"},
		langFile(&TimeClause{Stmt: &Stmt{Negated: true}}, LangBash|LangZsh),
		langFile(litStmt("time", "!"), LangPOSIX),
		langErr("1:6: `!` cannot form a statement alone", LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo &\nbar", "foo & bar", "foo&bar"},
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Background: true},
			litStmt("bar"),
		}),
	),
	fileTest(
		[]string{
			"! if foo; then bar; fi >/dev/null &",
			"! if foo; then bar; fi>/dev/null&",
		},
		langFile(&Stmt{
			Negated: true,
			Cmd: &IfClause{
				Cond: litStmts("foo"),
				Then: litStmts("bar"),
			},
			Redirs: []*Redirect{
				{Op: RdrOut, Word: litWord("/dev/null")},
			},
			Background: true,
		}),
	),
	fileTest(
		[]string{"! foo && bar"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: &Stmt{
				Cmd:     litCall("foo"),
				Negated: true,
			},
			Y: litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"! foo | bar"},
		langFile(&Stmt{
			Cmd: &BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			},
			Negated: true,
		}),
	),
	fileTest(
		[]string{
			"a && b &\nc",
			"a && b & c",
		},
		langFile([]*Stmt{
			{
				Cmd: &BinaryCmd{
					Op: AndStmt,
					X:  litStmt("a"),
					Y:  litStmt("b"),
				},
				Background: true,
			},
			litStmt("c"),
		}),
	),
	fileTest(
		[]string{"a | b &"},
		langFile(&Stmt{
			Cmd: &BinaryCmd{
				Op: Pipe,
				X:  litStmt("a"),
				Y:  litStmt("b"),
			},
			Background: true,
		}),
	),
	fileTest(
		[]string{"foo && write | read"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  litStmt("foo"),
			Y: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("write"),
				Y:  litStmt("read"),
			}),
		}),
	),
	fileTest(
		[]string{"write | read && bar"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("write"),
				Y:  litStmt("read"),
			}),
			Y: litStmt("bar"),
		}),
	),
	fileTest(
		[]string{"! | foo"},
		langErr("1:1: `!` cannot form a statement alone"),
	),
	fileTest(
		[]string{"! !"},
		langErr("1:1: cannot negate a command multiple times"),
		flipConfirm(LangBash, "bash negates a lone `!`; we reject it like zsh"),
	),
	fileTest(
		[]string{"! ! foo"},
		langErr("1:1: cannot negate a command multiple times"),
		flipConfirm(LangBash|LangMirBSDKorn, "bash and mksh cancel out the two"),
	),
	fileTest(
		[]string{";"},
		langErr("1:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{";;"},
		langErr("1:1: `;;` can only be used in a case clause"),
	),
	fileTest(
		[]string{"&"},
		langErr("1:1: `&` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"|"},
		langErr("1:1: `|` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"&&"},
		langErr("1:1: `&&` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"||"},
		langErr("1:1: `||` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"foo; || bar"},
		langErr("1:6: `||` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"echo & || bar"},
		langErr("1:8: `||` can only immediately follow a statement"),
	),
	fileTest(
		[]string{"echo & ; bar"},
		langErr("1:8: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"foo;;"},
		langErr("1:4: `;;` can only be used in a case clause"),
	),
	fileTest(
		[]string{"echo &&"},
		langErr("1:6: `&&` must be followed by a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"echo |"},
		langErr("1:6: `|` must be followed by a statement"),
	),
	fileTest(
		[]string{"echo ||"},
		langErr("1:6: `||` must be followed by a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"echo | #bar"},
		langErr("1:6: `|` must be followed by a statement"),
	),
	fileTest(
		[]string{"echo && #bar"},
		langErr("1:6: `&&` must be followed by a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"echo | ! true"},
		langErr("1:8: `!` can only be used in full statements"),
		flipConfirm(LangMirBSDKorn, "mksh allows negating any command in a pipeline"),
	),
	fileTest(
		[]string{"echo foo &\n;"},
		langErr("2:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"echo foo\n;"},
		langErr("2:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"echo |&"},
		langErr("1:6: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("1:6: `|` must be followed by a statement", LangPOSIX),
		langFile(&Stmt{Cmd: litCall("echo"), Coprocess: true}, LangMirBSDKorn),
	),
	fileTest(
		[]string{"|& a"},
		langErr("1:1: `|&` is not a valid start for a statement", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `|` can only immediately follow a statement", LangPOSIX),
	),
	fileTest(
		[]string{"echo ;&"},
		langErr("1:6: `;&` can only be used in a case clause"),
	),
	fileTest(
		[]string{"echo ;;&"},
		langErr("1:6: `;;` can only be used in a case clause", LangPOSIX|LangMirBSDKorn|LangZsh),
		langErr("1:6: `;;&` can only be used in a case clause", LangBash),
	),
	fileTest(
		[]string{"echo ;|"},
		langErr("1:7: `|` can only immediately follow a statement", LangPOSIX|LangBash),
		langErr("1:6: `;|` can only be used in a case clause", LangMirBSDKorn|LangZsh),
	),
}

// fileTestsBlocks covers blocks and subshells,
// including zsh's `always` blocks and its splitting of `{` and `}` off words.
var fileTestsBlocks = []fileTestCase{
	fileTest(
		[]string{"(foo)", "(foo;)", "(\nfoo\n)"},
		langFile(subshell(litStmt("foo"))),
	),
	fileTest(
		[]string{"(\n\tfoo\n\tbar\n)", "(foo; bar)"},
		langFile(subshell(litStmt("foo"), litStmt("bar"))),
	),
	fileTest(
		[]string{"{ foo; }", "{\nfoo\n}"},
		langFile(block(litStmt("foo"))),
	),
	fileTest(
		[]string{"{ foo } }; }"},
		langFile(block(litStmt("foo", "}", "}"))),
		langErr("1:9: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		[]string{"foo {"},
		langFile(litStmt("foo", "{")),
	),
	fileTest(
		[]string{"foo }"},
		langFile(litStmt("foo", "}")),
		langErr("1:5: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		// TODO: should shfmt lean towards no semicolons in Zsh mode?
		[]string{"{ foo }"},
		printsAs("{ foo; }"),
		langFile(block(litStmt("foo")), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ }"},
		langErr("1:1: `{` must be followed by a statement list"),
		langFile(block(), LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{}"}, // Note that "{}" is a command in POSIX/Bash.
		printsAs("{ }"),
		langFile(block(), LangZsh),
		langFile(litWord("{}"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	// Zsh splits a leading `{` off a word in command position,
	// and an unmatched trailing `}` off any unquoted word.
	fileTest(
		[]string{"{foo; bar baz}"},
		langFile([]*Stmt{litStmt("{foo"), litStmt("bar", "baz}")}),
		langFile(block(litStmt("foo"), litStmt("bar", "baz")), LangZsh),
		printsAs("{foo\nbar baz}"),
	),
	fileTest(
		[]string{"{foo bar;}"},
		langErr("1:10: `}` can only be used to close a block"),
		langFile(block(litStmt("foo", "bar")), LangZsh),
		printsAs("{ foo bar; }"),
	),
	fileTest(
		[]string{"{foo bar }"},
		langFile(litStmt("{foo", "bar", "}")),
		langFile(block(litStmt("foo", "bar")), LangZsh),
	),
	fileTest(
		[]string{"{ foo bar}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(litStmt("foo", "bar")), LangZsh),
		printsAs("{ foo bar; }"),
	),
	fileTest(
		[]string{"{ foo $bar \"baz\"}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(call(
			litWord("foo"),
			word(litParamExp("bar")),
			word(dblQuoted(lit("baz"))),
		))), LangZsh),
		printsAs("{ foo $bar \"baz\"; }"),
	),
	fileTest(
		[]string{"{ foo {a,b} {$c,d} x{$(e),f}}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(call(
			litWord("foo"),
			litWord("{a,b}"),
			word(lit("{"), litParamExp("c"), lit(",d}")),
			word(lit("x{"), cmdSubst(litStmt("e")), lit(",f}")),
		))), LangZsh),
		printsAs("{ foo {a,b} {$c,d} x{$(e),f}; }"),
	),
	fileTest(
		[]string{"{foo,bar}"},
		langFile(litWord("{foo,bar}")),
		langFile(block(litStmt("foo,bar")), LangZsh),
	),
	fileTest(
		// In zsh, this is a block followed by a word, not a brace expansion.
		[]string{"{true,x} y"},
		langFile(litStmt("{true,x}", "y")),
		langErr("1:10: statements must be separated by &, ; or a newline", LangZsh),
	),
	fileTest(
		[]string{"echo a}"},
		langFile(litStmt("echo", "a}")),
		langErr("1:7: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		[]string{"echo {a} a}b }a"},
		langFile(litStmt("echo", "{a}", "a}b", "}a")),
	),
	fileTest(
		[]string{"{foo bar}}"},
		langFile(litStmt("{foo", "bar}}")),
		langErr("1:9: `}` ending a word before a closing `}` must be quoted or escaped", LangZsh),
		flipConfirm(LangZsh, "valid zsh, but `bar}` cannot be formatted"),
	),
	fileTest(
		// zsh only splits one `}` off the word, closing the inner block.
		[]string{"{{true}}"},
		langFile(litWord("{{true}}")),
		langErr("1:7: `}` ending a word before a closing `}` must be quoted or escaped", LangZsh),
	),
	fileTest(
		[]string{"{{true}} }"},
		langErr("1:7: `}` ending a word before a closing `}` must be quoted or escaped", LangZsh),
		langFile(litCall("{{true}}", "}"), LangBash|LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "valid zsh, but `true}` cannot be formatted"),
	),
	fileTest(
		[]string{"{{true} }"},
		langFile(block(stmt(block(litStmt("true")))), LangZsh),
		langFile(litCall("{{true}", "}"), LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ { true; }; }"),
	),
	fileTest(
		// A lone `}` is not kept in a word.
		[]string{"{ { true; }}"},
		langFile(block(stmt(block(litStmt("true")))), LangZsh),
		langErr("1:3: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ { true; }; }"),
	),
	fileTest(
		[]string{">f {true}"},
		langFile(&Stmt{
			Cmd:    block(litStmt("true")),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangZsh),
		langFile(&Stmt{
			Cmd:    litCall("{true}"),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ true; } >f"),
	),
	fileTest(
		// A numeric range glob continues the word.
		[]string{"echo a}<1-5>"},
		langFile(litStmt("echo", "a}<1-5>"), LangZsh),
		langErr("1:12: `>` must be followed by a word", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// Braces are counted separately within a command substitution.
		[]string{"{ a{$(b})}"},
		langErr("1:8: `}` can only be used to close a block", LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"`{foo bar}`"},
		langFile(cmdSubst(litStmt("{foo", "bar}"))),
		langFile(cmdSubst(stmt(block(litStmt("foo", "bar")))), LangZsh),
		printsAs("$({foo bar})"),
	),
	fileTest(
		[]string{"{ foo {a>f}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(&Stmt{
			Cmd:    litCall("foo", "{a"),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}), LangZsh),
		printsAs("{ foo {a >f; }"),
	),
	fileTest(
		[]string{"{ local a b=c }"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(&DeclClause{
			Variant: lit("local"),
			Args:    litAssigns("a", "b=c"),
		})), LangZsh),
		printsAs("{ local a b=c; }"),
	),
	fileTest(
		[]string{"{ local a}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(&DeclClause{
			Variant: lit("local"),
			Args:    litAssigns("a"),
		})), LangZsh),
		printsAs("{ local a; }"),
	),
	// Zsh does not split a `}` off an assignment.
	fileTest(
		[]string{"x=a}"},
		langFile(&CallExpr{Assigns: litAssigns("x=a}")}),
	),
	fileTest(
		[]string{"{ x=a} }"},
		langFile(block(stmt(&CallExpr{Assigns: litAssigns("x=a}")})), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ x=a}; }"),
	),
	fileTest(
		[]string{"{ local a=b}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
	),
	fileTest(
		[]string{"for i in a}; do true; done"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a}")},
			Do:   litStmts("true"),
		}),
		langErr("1:1: `for foo in words` must be followed by `;` or a newline", LangZsh),
	),
	fileTest(
		[]string{"case i in a}) true ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("a}"),
				Stmts:    litStmts("true"),
			}},
		}),
		langErr("1:12: case patterns must be separated with `|`", LangZsh),
	),
	fileTest(
		[]string{"case i in a) {foo};; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("a"),
				Stmts:    litStmts("{foo}"),
			}},
		}),
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("a"),
				Stmts:    stmts(block(litStmt("foo"))),
			}},
		}, LangZsh),
		printsAs("case i in a) {foo} ;; esac"),
	),
	fileTest(
		// Only assignments keep a trailing `}`, not arguments.
		[]string{"{ foo a=b}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(litStmt("foo", "a=b")), LangZsh),
		printsAs("{ foo a=b; }"),
	),
	fileTest(
		[]string{"{ x[1]=a} }"},
		langFile(block(stmt(&CallExpr{Assigns: []*Assign{{
			Name:  lit("x"),
			Index: litWord("1"),
			Value: litWord("a}"),
		}}})), LangZsh),
		langErr("1:3: inline variables cannot be arrays", LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `{` with `}`", LangPOSIX),
		printsAs("{ x[1]=a}; }"),
	),
	fileTest(
		[]string{"{ x[1]=a}"},
		langErr("1:1: reached EOF without matching `{` with `}`", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ local a=b} }"},
		langFile(block(stmt(&DeclClause{
			Variant: lit("local"),
			Args:    litAssigns("a=b}"),
		})), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ local a=b}; }"),
	),
	fileTest(
		[]string{"{ let x=1}"},
		langFile(block(stmt(letClause(&BinaryArithm{
			Op: Assgn,
			X:  litWord("x"),
			Y:  litWord("1"),
		}))), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ let x=1; }"),
	),
	fileTest(
		[]string{"`{ let x=1}`"},
		langFile(cmdSubst(stmt(block(stmt(letClause(&BinaryArithm{
			Op: Assgn,
			X:  litWord("x"),
			Y:  litWord("1"),
		}))))), LangZsh),
		langErr("1:2: reached \"`\" without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("$({ let x=1; })"),
	),
	fileTest(
		[]string{"`{ let \"x=1\"}`"},
		langFile(cmdSubst(stmt(block(stmt(letClause(
			word(dblQuoted(lit("x=1"))),
		))))), LangZsh),
		langErr("1:2: reached \"`\" without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("$({ let \"x=1\"; })"),
	),
	fileTest(
		[]string{"{ [[ a ]]}"},
		langFile(block(stmt(&TestClause{X: litWord("a")})), LangZsh),
		langErr("1:8: not a valid test operator: `]]}`", LangBash|LangMirBSDKorn),
		langErr("1:3: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("{ [[ a ]]; }"),
	),
	fileTest(
		[]string{"{ foo <<EOF}\nbar\nEOF"},
		langFile(block(&Stmt{
			Cmd: litCall("foo"),
			Redirs: []*Redirect{{
				Op:   Hdoc,
				Word: litWord("EOF"),
				Hdoc: litWord("bar\n"),
			}},
		}), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX),
		langErr("1:7: unclosed here-document `EOF}`", LangMirBSDKorn),
		printsAs("{ foo <<EOF; }\nbar\nEOF"),
	),
	fileTest(
		[]string{"{ foo; } always { bar; }", "{ foo; } always\n{ bar; }", "{ foo; } always ; ;\n{ bar; }"},
		langFile(&TryClause{
			Try:    block(litStmt("foo")),
			Always: block(litStmt("bar")),
		}, LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{foo} always {bar}"},
		langFile(&TryClause{
			Try:    block(litStmt("foo")),
			Always: block(litStmt("bar")),
		}, LangZsh),
		langFile(litCall("{foo}", "always", "{bar}"), LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ foo; } always { bar; }"),
	),
	fileTest(
		[]string{
			"{\n\tfoo\n} always {\n\tbar\n}",
			"{\nfoo\n} always {\nbar\n}",
		},
		langFile(&TryClause{
			Try:    block(litStmt("foo")),
			Always: block(litStmt("bar")),
		}, LangZsh),
		langErr("3:3: `always` blocks are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ } always { }", "{ } always\n{ }"},
		langFile(&TryClause{Try: block(), Always: block()}, LangZsh),
		langErr("1:1: `{` must be followed by a statement list", LangBash|LangPOSIX),
		langErr("1:5: `always` blocks are a zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"{} always {}"},
		printsAs("{ } always { }"),
		langFile(&TryClause{Try: block(), Always: block()}, LangZsh),
		langFile(litCall("{}", "always", "{}"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ foo; } always { bar; } >a | baz"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: &Stmt{
				Cmd: &TryClause{
					Try:    block(litStmt("foo")),
					Always: block(litStmt("bar")),
				},
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("a")}},
			},
			Y: litStmt("baz"),
		}, LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"( )"},
		langErr("1:1: `(` must be followed by a statement list"),
		langFile(subshell(), LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"()"},
		printsAs("( )"),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash),
		langErr("1:1: `foo()` must be followed by a statement", LangZsh),
		langFile(subshell(), LangMirBSDKorn),
	),
	fileTest(
		[]string{"(foo)\nbar", "(foo); bar"},
		langFile([]Command{
			subshell(litStmt("foo")),
			litCall("bar"),
		}),
	),
	fileTest(
		[]string{"foo\n(bar)", "foo; (bar)"},
		langFile([]Command{
			litCall("foo"),
			subshell(litStmt("bar")),
		}),
	),
	fileTest(
		[]string{"(foo-bar)"},
		langFile(subshell(litStmt("foo-bar"))),
	),
	fileTest(
		[]string{"}"},
		langErr("1:1: `}` can only be used to close a block"),
	),
	fileTest(
		[]string{"foo | }"},
		langErr("1:7: `}` can only be used to close a block"),
	),
	fileTest(
		[]string{"{ foo; } always"},
		langErr("1:10: `always` must be followed by `{`", LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ foo; } always foo"},
		langErr("1:10: `always` must be followed by `{`", LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ foo; } >a always { bar; }"},
		langErr("1:13: statements must be separated by &, ; or a newline"),
	),
	fileTest(
		[]string{"{ foo; }\nalways { bar; }"},
		langErr("2:15: `}` can only be used to close a block"),
	),
	fileTest(
		[]string{"f() { foo; } always { bar; }"},
		langErr("1:14: `always` cannot follow a function body", LangZsh),
		langErr("1:14: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"f() >g { foo; } always { bar; }"},
		langErr("1:17: `always` cannot follow a function body", LangZsh),
		langErr("1:17: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
		flipConfirm(LangZsh, "valid zsh, but we could not print it back with the redirect first"),
	),
	fileTest(
		[]string{"a=b { foo; }"},
		langErr("1:12: `}` can only be used to close a block"),
	),
	fileTest(
		[]string{"{ ; }"},
		langErr("1:1: `{` must be followed by a statement list"),
		printsAs("{ }"),
		langFile(block(), LangMirBSDKorn|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"{"},
		langErr("1:1: `{` must be followed by a statement list"),
		langErr("1:1: reached EOF without matching `{` with `}`", LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ foo;"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
	),
	fileTest(
		[]string{"{ foo; #}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
	),
	fileTest(
		[]string{"(x"},
		langErr("1:1: reached EOF without matching `(` with `)`"),
	),
	fileTest(
		[]string{")"},
		langErr("1:1: `)` can only be used to close a subshell"),
	),
	fileTest(
		[]string{"( foo;"},
		langErr("1:1: reached EOF without matching `(` with `)`"),
	),
	fileTest(
		[]string{"echo foo("},
		langErr("1:9: a command can only contain words and redirects; encountered `(`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:9: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"#foo\n{ bar;"},
		langErr("2:1: reached EOF without matching `{` with `}`"),
	),
	fileTest(
		[]string{"(foo) bar"},
		langErr("1:7: statements must be separated by &, ; or a newline"),
	),
	fileTest(
		[]string{"{ foo; } bar"},
		langErr("1:10: statements must be separated by &, ; or a newline"),
	),
}

// fileTestsReserved covers where words are reserved or not.
var fileTestsReserved = []fileTestCase{
	fileTest(
		[]string{"else"},
		langErr("1:1: `else` can only be used in an `if`"),
	),
	fileTest(
		[]string{"echo select"},
		langFile(litCall("echo", "select")),
	),
	fileTest(
		[]string{"echo if while"},
		langFile(litCall("echo", "if", "while")),
	),
	fileTest(
		[]string{"${foo}if"},
		langFile(word(&ParamExp{Param: lit("foo")}, lit("if"))),
	),
	fileTest(
		[]string{"$if'|'"},
		langFile(word(litParamExp("if"), sglQuoted("|"))),
	),
	fileTest(
		[]string{"echo [[ a ]]"},
		langFile(litCall("echo", "[[", "a", "]]")),
	),
	fileTest(
		[]string{"]] a"},
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:1: `]]` can only be used to close a test", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangPOSIX|LangMirBSDKorn, "mksh and yash run `]]` as a command"),
		flipConfirm(LangZsh, "zsh does not reserve `]]` outside of a test"),
	),
	// Words after a prefix are never reserved.
	fileTest(
		[]string{"x=1 [[ a ]]"},
		langFile(&CallExpr{
			Assigns: litAssigns("x=1"),
			Args:    litWords("[[", "a", "]]"),
		}, LangPOSIX|LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangZsh, "zsh reserves `[[` after an assignment"),
	),
	fileTest(
		[]string{">f [[ a ]]\n>f ]] a\n>f select x\n>f function foo"},
		langFile([]*Stmt{
			{Cmd: litCall("[[", "a", "]]"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("]]", "a"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("select", "x"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("function", "foo"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
		}, LangPOSIX),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("2:4: `]]` can only be used to close a test", LangZsh),
		flipConfirm(LangBash|LangMirBSDKorn, "the shells only reserve words at the start of a command, not after a redirect"),
		flipConfirm(LangZsh, "zsh does not reserve `]]` outside of a test"),
	),
	// Unlike zsh, other shells only reserve words which end or continue
	// a compound command when they start a command, so not after a redirect.
	fileTest(
		[]string{">f }\n>f then\n>f elif\n>f else\n>f fi\n>f do\n>f done\n>f esac\n>f in\n>f !"},
		langFile([]*Stmt{
			{Cmd: litCall("}"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("then"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("elif"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("else"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("fi"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("do"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("done"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("esac"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("in"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
			{Cmd: litCall("!"), Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
		}, LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:4: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		[]string{"then"},
		langErr("1:1: `then` can only be used in an `if`"),
	),
	fileTest(
		[]string{"elif"},
		langErr("1:1: `elif` can only be used in an `if`"),
	),
	fileTest(
		[]string{"fi"},
		langErr("1:1: `fi` can only be used to end an `if`"),
	),
	fileTest(
		[]string{"do"},
		langErr("1:1: `do` can only be used in a loop"),
	),
	fileTest(
		[]string{"done"},
		langErr("1:1: `done` can only be used to end a loop"),
	),
	fileTest(
		[]string{"esac"},
		langErr("1:1: `esac` can only be used to end a `case`"),
	),
	fileTest(
		[]string{"in"},
		langErr("1:1: `in` can only be used in a `for` or `case`", LangBash|LangPOSIX|LangMirBSDKorn),
		langFile(litCall("in"), LangZsh),
	),
	fileTest(
		[]string{"if done; then b; fi"},
		langErr("1:4: `done` can only be used to end a loop"),
	),
	fileTest(
		[]string{"]] )"},
		langErr("1:1: `]]` can only be used to close a test"),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
}

// fileTestsConditionals covers `if` and `case` clauses.
var fileTestsConditionals = []fileTestCase{
	fileTest(
		[]string{
			"{ if a; then b; fi; }",
			"{ if a; then b; fi }",
		},
		langFile(block(stmt(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("b"),
		}))),
	),
	fileTest(
		[]string{
			"if a; then b; fi",
			"if a\nthen\nb\nfi",
			"if a;\nthen\nb\nfi",
			"if a \nthen\nb\nfi",
			"if a; then b; f\\\ni",
		},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("b"),
		}),
	),
	fileTest(
		[]string{"if\x00 a; th\x00en b; \x00fi"},
		printsAs("if a; then b; fi"),
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("b"),
		}),
		flipConfirm(LangPOSIX, "yash does not ignore null bytes"),
	),
	fileTest(
		[]string{
			"if a; then b; else c; fi",
			"if a\nthen b\nelse\nc\nfi",
		},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("b"),
			Else: &IfClause{
				Then: litStmts("c"),
			},
		}),
	),
	fileTest(
		[]string{
			"if a; then a; elif b; then b; else c; fi",
		},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("a"),
			Else: &IfClause{
				Cond: litStmts("b"),
				Then: litStmts("b"),
				Else: &IfClause{
					Then: litStmts("c"),
				},
			},
		}),
	),
	fileTest(
		[]string{
			"if a; then a; elif b; then b; elif c; then c; else d; fi",
			"if a\nthen a\nelif b\nthen b\nelif c\nthen c\nelse\nd\nfi",
		},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: litStmts("a"),
			Else: &IfClause{
				Cond: litStmts("b"),
				Then: litStmts("b"),
				Else: &IfClause{
					Cond: litStmts("c"),
					Then: litStmts("c"),
					Else: &IfClause{
						Then: litStmts("d"),
					},
				},
			},
		}),
	),
	fileTest(
		[]string{
			"if\n\ta1\n\ta2 foo\n\ta3 bar\nthen b; fi",
			"if a1; a2 foo; a3 bar; then b; fi",
		},
		langFile(&IfClause{
			Cond: []*Stmt{
				litStmt("a1"),
				litStmt("a2", "foo"),
				litStmt("a3", "bar"),
			},

			Then: litStmts("b"),
		}),
	),
	fileTest(
		[]string{"if (($# > 2)); then b; fi"},
		langFile(&IfClause{
			Cond: stmts(arithmCmd(&BinaryArithm{
				Op: Gtr,
				X:  word(litParamExp("#")),
				Y:  litWord("2"),
			})),
			Then: litStmts("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&IfClause{
			Cond: stmts(subshell(stmt(subshell(&Stmt{
				Cmd:    call(word(litParamExp("#"))),
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("2")}},
			})))),
			Then: litStmts("b"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"if; then; fi"},
		langErr("1:1: `if` must be followed by a statement list"),
		langFile(&IfClause{}, LangZsh|LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"if foo; then; fi"},
		langErr("1:9: `then` must be followed by a statement list"),
		langFile(&IfClause{Cond: litStmts("foo")}, LangZsh|LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{
			"case $i in 1) foo ;; 2 | 3*) bar ;; esac",
			"case $i in 1) foo;; 2 | 3*) bar; esac",
			"case $i in (1) foo;; 2 | 3*) bar;; esac",
			"case $i in 1) foo ;; 2 | 3*) bar ;; es\\\nac",
			"case $i\nin\n#etc\n1)\nfoo\n;;\n2 | 3*)\nbar\n;;\nesac",
		},
		langFile(&CaseClause{
			Word: word(litParamExp("i")),
			Items: []*CaseItem{
				{
					Op:       Break,
					Patterns: litWords("1"),
					Stmts:    litStmts("foo"),
				},
				{
					Op:       Break,
					Patterns: litWords("2", "3*"),
					Stmts:    litStmts("bar"),
				},
			},
		}),
	),
	fileTest(
		[]string{"case i in 1) a ;& 2) ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{
				{
					Op:       Fallthrough,
					Patterns: litWords("1"),
					Stmts:    litStmts("a"),
				},
				{Op: Break, Patterns: litWords("2")},
			},
		}),
	),
	fileTest(
		[]string{"case i in 1) a ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("1"),
				Stmts:    litStmts("a"),
			}},
		}, LangMirBSDKorn|LangBash|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"case i { 1) a ;; }", "case i {\n1) a ;;\n}"},
		printsAs("case i in 1) a ;; esac"),
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{
				{Op: Break, Patterns: litWords("1"), Stmts: litStmts("a")},
			},
		}, LangMirBSDKorn|LangZsh),
		langErr("1:1: `case i {` is a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"case i in 1) a ;;& 2) b ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{
				{
					Op:       Resume,
					Patterns: litWords("1"),
					Stmts:    litStmts("a"),
				},
				{
					Op:       Break,
					Patterns: litWords("2"),
					Stmts:    litStmts("b"),
				},
			},
		}, LangBash),
		langErr("1:18: case patterns must consist of words", LangPOSIX|LangMirBSDKorn|LangZsh),
		flipConfirm(LangMirBSDKorn, "undocumented; mksh accepts `;;&` like `;|`"),
	),
	fileTest(
		[]string{"case i in 1) a ;| 2) b ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{
				{
					Op:       ResumeKorn,
					Patterns: litWords("1"),
					Stmts:    litStmts("a"),
				},
				{
					Op:       Break,
					Patterns: litWords("2"),
					Stmts:    litStmts("b"),
				},
			},
		}, LangMirBSDKorn|LangZsh),
		langErr("1:17: `|` can only immediately follow a statement", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"case $a in (#i)n(o|)) foo ;; (#i)(y(es|)|)) bar ;; esac"},
		langFile(&CaseClause{
			Word: word(litParamExp("a")),
			Items: []*CaseItem{
				{
					Op:       Break,
					Patterns: []*Word{word(lit("(#i)"), lit("n"), lit("(o|)"))},
					Stmts:    litStmts("foo"),
				},
				{
					Op:       Break,
					Patterns: []*Word{word(lit("(#i)"), lit("(y(es|)|)"))},
					Stmts:    litStmts("bar"),
				},
			},
		}, LangZsh),
		langErr("1:13: case patterns must consist of words", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"case i in (a|b)c) foo ;; (d)#) bar ;; (e)) baz ;; esac"},
		langFile(&CaseClause{
			Word: litWord("i"),
			Items: []*CaseItem{
				{Op: Break, Patterns: []*Word{word(lit("(a|b)"), lit("c"))}, Stmts: litStmts("foo")},
				{Op: Break, Patterns: []*Word{word(lit("(d)"), lit("#"))}, Stmts: litStmts("bar")},
				{Op: Break, Patterns: litWords("(e)"), Stmts: litStmts("baz")},
			},
		}, LangZsh),
		langErr("1:17: a command can only contain words and redirects; encountered `)`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// Not supported, unlike `(a)b)` or `(a))`.
		[]string{"case i in (a)|b) foo ;; esac"},
		langErr("1:14: `|` can only immediately follow a statement", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh reads `(a)|b` as a pattern"),
	),
	fileTest(
		[]string{"if a; then b=; fi", "if a; then b=\nfi"},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: stmts(&CallExpr{Assigns: litAssigns("b=")}),
		}),
	),
	fileTest(
		[]string{"if a; then >f; fi", "if a; then >f\nfi"},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: []*Stmt{{
				Redirs: []*Redirect{
					{Op: RdrOut, Word: litWord("f")},
				},
			}},
		}),
	),
	fileTest(
		[]string{"if a; then (a); fi", "if a; then (a) fi"},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: stmts(subshell(litStmt("a"))),
		}),
	),
	fileTest(
		[]string{"a=b if foo; then bar; fi"},
		langErr("1:13: `then` can only be used in an `if`"),
	),
	fileTest(
		[]string{">f if foo; then bar; fi"},
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		printsAs("if foo; then bar; fi >f"),
		langFile(&Stmt{
			Cmd:    &IfClause{Cond: litStmts("foo"), Then: litStmts("bar")},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangZsh),
	),
	fileTest(
		[]string{"if"},
		langErr("1:1: `if` must be followed by a statement list"),
		langErr("1:1: `if <cond>` must be followed by `then`", LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"if true;"},
		langErr("1:1: `if <cond>` must be followed by `then`"),
	),
	fileTest(
		[]string{"if true then"},
		langErr("1:1: `if <cond>` must be followed by `then`"),
	),
	fileTest(
		[]string{"if true; then bar;"},
		langErr("1:1: `if` statement must end with `fi`"),
	),
	fileTest(
		[]string{"if true; then bar; fi#etc"},
		langErr("1:1: `if` statement must end with `fi`"),
	),
	fileTest(
		[]string{"if a; then b; elif c;"},
		langErr("1:15: `elif <cond>` must be followed by `then`"),
	),
	fileTest(
		[]string{"if foo; then bar; fi bar"},
		langErr("1:22: statements must be separated by &, ; or a newline"),
	),
	fileTest(
		[]string{"case"},
		langErr("1:1: `case` must be followed by a word"),
	),
	fileTest(
		[]string{"case i"},
		langErr("1:1: `case x` must be followed by `in`"),
	),
	fileTest(
		[]string{"case i in 3) foo;"},
		langErr("1:1: `case` statement must end with `esac`"),
	),
	fileTest(
		[]string{"case i in 3) foo; 4) bar; esac"},
		langErr("1:20: a command can only contain words and redirects; encountered `)`"),
	),
	fileTest(
		[]string{"case i in 3&) foo;"},
		langErr("1:12: case patterns must be separated with `|`"),
	),
	fileTest(
		[]string{"case $i in &) foo;"},
		langErr("1:12: case patterns must consist of words"),
	),
	fileTest(
		[]string{"case i in ("},
		langErr("1:11: case patterns must consist of words"),
	),
	fileTest(
		[]string{"case i {"},
		langErr("1:1: `case i {` is a mksh/zsh feature; tried parsing as LANG"),
		langErr("1:1: `case` statement must end with `}`", LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"case i { x) y ;;"},
		langErr("1:1: `case` statement must end with `}`", LangMirBSDKorn|LangZsh),
		langErr("1:1: `case i {` is a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
}

// fileTestsLoops covers `for`, `while`, `until`, `select`, `repeat`, and `foreach` loops.
var fileTestsLoops = []fileTestCase{
	fileTest(
		[]string{
			"while a; do b; done",
			"wh\\\nile a; do b; done",
			"wh\\\r\nile a; do b; done",
			"while a; do b; do\\\nne",
			"while a\ndo\nb\ndone",
			"while a;\ndo\nb\ndone",
		},
		langFile(&WhileClause{
			Cond: litStmts("a"),
			Do:   litStmts("b"),
		}),
	),
	fileTest(
		[]string{"while { a; }; do b; done", "while { a; } do b; done"},
		langFile(&WhileClause{
			Cond: stmts(block(litStmt("a"))),
			Do:   litStmts("b"),
		}),
	),
	fileTest(
		[]string{"while (a); do b; done", "while (a) do b; done"},
		langFile(&WhileClause{
			Cond: stmts(subshell(litStmt("a"))),
			Do:   litStmts("b"),
		}),
	),
	fileTest(
		[]string{"while ((1 > 2)); do b; done"},
		langFile(&WhileClause{
			Cond: stmts(arithmCmd(&BinaryArithm{
				Op: Gtr,
				X:  litWord("1"),
				Y:  litWord("2"),
			})),
			Do: litStmts("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&WhileClause{
			Cond: stmts(subshell(stmt(subshell(&Stmt{
				Cmd:    litCall("1"),
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("2")}},
			})))),
			Do: litStmts("b"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"until a; do b; done", "until a\ndo\nb\ndone"},
		langFile(&WhileClause{
			Until: true,
			Cond:  litStmts("a"),
			Do:    litStmts("b"),
		}),
	),
	fileTest(
		[]string{
			"for i; do foo; done",
			"for i do foo; done",
			"for i\ndo foo\ndone",
			"for i;\ndo foo\ndone",
			"for i in; do foo; done",
			"for i; do foo; do\\\nne",
		},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i")},
			Do:   litStmts("foo"),
		}),
	),
	fileTest(
		[]string{
			"for i in 1 2 3; do echo $i; done",
			"for i in 1 2 3\ndo echo $i\ndone",
			"for i in 1 2 3;\ndo echo $i\ndone",
			"for i in 1 2 3 #foo\ndo echo $i\ndone",
		},
		langFile(&ForClause{
			Loop: &WordIter{
				Name:  lit("i"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}),
	),
	fileTest(
		[]string{
			"for i in \\\n\t1 2 3; do #foo\n\techo $i\ndone",
			"for i #foo\n\tin 1 2 3; do\n\techo $i\ndone",
		},
		langFile(&ForClause{
			Loop: &WordIter{
				Name:  lit("i"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}),
	),
	fileTest(
		[]string{"for i; { foo; }"},
		printsAs("for i; do foo; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i")},
			Do:   litStmts("foo"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:8: for loops with braces are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"for i in 1 2 3; { echo $i; }"},
		printsAs("for i in 1 2 3; do echo $i; done"),
		langFile(&ForClause{
			Loop: &WordIter{
				Name:  lit("i"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:17: for loops with braces are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"for a b c; do foo; done",
			"for a b c do foo; done",
			"for a b c\ndo foo\ndone",
			"for a b c in; do foo; done",
		},
		langFile(&ForClause{
			Loop: &WordIter{Names: lits("a", "b", "c")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"for a b in 1 2 3; do echo $a $b; done",
			"for a b #foo\n\tin 1 2 3\ndo echo $a $b\ndone",
		},
		langFile(&ForClause{
			Loop: &WordIter{
				Names: lits("a", "b"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("a")),
				word(litParamExp("b")),
			)),
		}, LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for a b \\\n\tc in x; do foo; done"},
		langFile(&ForClause{
			Loop: &WordIter{
				Names: lits("a", "b", "c"),
				Items: litWords("x"),
			},
			Do: litStmts("foo"),
		}, LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"for i (a b); do foo; done",
			"for i (a b) do foo; done",
			"for i (a\nb); do foo; done",
			"for i (a;b); do foo; done",
			"for i (a b) { foo }",
			"for i (a b) foo",
		},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"foreach i (a b) foo; end",
			"foreach i (a b) foo; e\\\nnd",
			"foreach i (a b); do foo; done",
		},
		printsAs("for i (a b); do foo; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:11: a command can only contain words and redirects; encountered `(`", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i in a b; do foo; done"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:   litStmts("foo"),
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i in a b; foo", "for i in a b\nfoo"},
		printsAs("for i in a b; do foo; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foreach i in a b; foo; end"},
		printsAs("for i in a b; do foo; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langFile(stmts(
			litCall("foreach", "i", "in", "a", "b"),
			litCall("foo"),
			litCall("end"),
		), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i; do bar; done"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i")},
			Do:   litStmts("bar"),
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i\nbar", "for i { bar }"},
		printsAs("for i; do bar; done"),
		langFile(&ForClause{Loop: &WordIter{Name: lit("i")}, Do: litStmts("bar")}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foreach i; bar; end"},
		printsAs("for i; do bar; done"),
		langFile(&ForClause{Loop: &WordIter{Name: lit("i")}, Do: litStmts("bar")}, LangZsh),
		langFile(stmts(litCall("foreach", "i"), litCall("bar"), litCall("end")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for a b (1 2 3 4); do foo; done", "for a b (1 2 3 4) foo"},
		langFile(&ForClause{
			Loop: &WordIter{Names: lits("a", "b"), Items: litWords("1", "2", "3", "4")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i ( ); do foo; done", "for i ( ) foo"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i")},
			Do:   litStmts("foo"),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// Like zsh, `()` starts an anonymous function as the body.
		[]string{"for i; do () foo; done", "for i () foo"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i")},
			Do:   stmts(&FuncDecl{Parens: true, Body: litStmt("foo")}),
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a); do foo | bar; done", "for i (a) foo | bar"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
			Do: stmts(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			}),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a); do foo; done &\nbar", "for i (a) foo & bar"},
		langFile([]*Stmt{
			{
				Cmd: &ForClause{
					Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
					Do:   litStmts("foo"),
				},
				Background: true,
			},
			litStmt("bar"),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a); do; done", "for i (a)", "foreach i (a) end"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a); do; done && foo", "for i (a) && foo"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&ForClause{
				Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
			}),
			Y: litStmt("foo"),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ for i (a); do; done; }", "{ for i (a) }"},
		langFile(block(stmt(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
		})), LangZsh),
		langErr("1:3: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a); do for j (b); do foo; done; done", "for i (a) for j (b) foo"},
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
			Do: stmts(&ForClause{
				Loop: &WordIter{Name: lit("j"), Items: litWords("b")},
				Do:   litStmts("foo"),
			}),
		}, LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for ((i = 0;;)) foo", "for ((i = 0;;)) { foo }"},
		printsAs("for ((i = 0; ; )); do foo; done"),
		langFile(&ForClause{
			Loop: &CStyleLoop{
				Init: &BinaryArithm{
					Op: Assgn,
					X:  litWord("i"),
					Y:  litWord("0"),
				},
			},
			Do: litStmts("foo"),
		}, LangZsh),
		langErrAny(LangBash),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while ((x)); do foo; done", "while ((x)) do foo; done"},
		langFile(&WhileClause{
			Cond: stmts(arithmCmd(litWord("x"))),
			Do:   litStmts("foo"),
		}, LangZsh|LangBash|LangMirBSDKorn),
		langFile(&WhileClause{
			Cond: stmts(subshell(stmt(subshell(litStmt("x"))))),
			Do:   litStmts("foo"),
		}, LangPOSIX),
	),
	fileTest(
		[]string{"while ((x)) { foo }", "while ((x)) foo"},
		printsAs("while ((x)); do foo; done"),
		langFile(&WhileClause{Cond: stmts(arithmCmd(litWord("x"))), Do: litStmts("foo")}, LangZsh),
		langErr("1:13: statements must be separated by &, ; or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"until [[ x ]]; do foo; done"},
		langFile(&WhileClause{
			Until: true,
			Cond:  stmts(&TestClause{X: litWord("x")}),
			Do:    litStmts("foo"),
		}, LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:7: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"until [[ x ]] { foo }", "until [[ x ]] foo"},
		printsAs("until [[ x ]]; do foo; done"),
		langFile(&WhileClause{
			Until: true,
			Cond:  stmts(&TestClause{X: litWord("x")}),
			Do:    litStmts("foo"),
		}, LangZsh),
		langErr("1:15: statements must be separated by &, ; or a newline", LangBash|LangMirBSDKorn),
		langErr("1:7: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"while (a) { b }", "while (a) b"},
		printsAs("while (a); do b; done"),
		langFile(&WhileClause{
			Cond: stmts(subshell(litStmt("a"))),
			Do:   litStmts("b"),
		}, LangZsh),
		langErr("1:11: statements must be separated by &, ; or a newline", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while { a } b"},
		printsAs("while { a; }; do b; done"),
		langFile(&WhileClause{
			Cond: stmts(block(litStmt("a"))),
			Do:   litStmts("b"),
		}, LangZsh),
		langErr("1:7: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while a && (b); do c; done"},
		langFile(&WhileClause{
			Cond: stmts(&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("a"),
				Y:  stmt(subshell(litStmt("b"))),
			}),
			Do: litStmts("c"),
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while a && (b) c"},
		printsAs("while a && (b); do c; done"),
		langFile(&WhileClause{
			Cond: stmts(&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("a"),
				Y:  stmt(subshell(litStmt("b"))),
			}),
			Do: litStmts("c"),
		}, LangZsh),
		langErr("1:16: statements must be separated by &, ; or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// A separator continues the condition, so a block after it is part of it.
		[]string{"while (a); { b; }; do; done"},
		langFile(&WhileClause{
			Cond: stmts(subshell(litStmt("a")), block(litStmt("b"))),
		}, LangZsh|LangMirBSDKorn),
		langErrAny(LangBash|LangPOSIX),
		printsAs("while\n\t(a)\n\t{ b; }\ndo; done"),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"while (a); { b }"},
		printsAs("while\n\t(a)\n\t{ b; }\ndo; done"),
		langFile(&WhileClause{Cond: stmts(subshell(litStmt("a")), block(litStmt("b")))}, LangZsh),
		langErrAny(LangBash|LangPOSIX),
		langErr("1:12: reached EOF without matching `{` with `}`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"while (a); do; done"},
		langFile(&WhileClause{
			Cond: stmts(subshell(litStmt("a"))),
		}, LangZsh|LangMirBSDKorn),
		langErrAny(LangBash|LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"while (a)"},
		printsAs("while (a); do; done"),
		langFile(&WhileClause{Cond: stmts(subshell(litStmt("a")))}, LangZsh),
		langErrAny(LangBash|LangPOSIX),
		langErr("1:1: `while <cond>` must be followed by `do`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"select i (a b); do foo; done", "select i (a b) foo"},
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:     litStmts("foo"),
		}, LangZsh),
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"select i in a b; foo"},
		printsAs("select i in a b; do foo; done"),
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i"), Items: litWords("a", "b")},
			Do:     litStmts("foo"),
		}, LangZsh),
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirmSelectCmd,
	),
	fileTest(
		// Only a reserved word with zsh.
		[]string{"foreach i x"},
		langFile(litCall("foreach", "i", "x")),
		langErr("1:1: `foreach foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
	),
	fileTest(
		[]string{
			"repeat 3; do foo; done",
			"repeat 3 do foo; done",
			"repeat 3\ndo foo\ndone",
			"repeat 3;\ndo foo\ndone",
			"repeat 3 #c\ndo foo\ndone",
			"repeat 3 { foo; }",
			"repeat 3 ; ;\n;do foo; done",
		},
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do:    litStmts("foo"),
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 { foo }"},
		printsAs("repeat 3; do foo; done"),
		langFile(&RepeatClause{Count: litWord("3"), Do: litStmts("foo")}, LangZsh),
		langFile(litCall("repeat", "3", "{", "foo", "}"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; { foo; }", "repeat 3\n{ foo; }"},
		printsAs("repeat 3; do foo; done"),
		langFile(&RepeatClause{Count: litWord("3"), Do: litStmts("foo")}, LangZsh),
		langFile(stmts(litCall("repeat", "3"), block(litStmt("foo"))), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; foo", "repeat 3\nfoo"},
		printsAs("repeat 3; do foo; done"),
		langFile(&RepeatClause{Count: litWord("3"), Do: litStmts("foo")}, LangZsh),
		langFile(stmts(litCall("repeat", "3"), litCall("foo")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do foo && bar | baz; done"},
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do: stmts(&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("foo"),
				Y: stmt(&BinaryCmd{
					Op: Pipe,
					X:  litStmt("bar"),
					Y:  litStmt("baz"),
				}),
			}),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 foo && bar | baz"},
		printsAs("repeat 3; do foo && bar | baz; done"),
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do: stmts(&BinaryCmd{
				Op: AndStmt,
				X:  litStmt("foo"),
				Y:  stmt(&BinaryCmd{Op: Pipe, X: litStmt("bar"), Y: litStmt("baz")}),
			}),
		}, LangZsh),
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  litStmt("repeat", "3", "foo"),
			Y:  stmt(&BinaryCmd{Op: Pipe, X: litStmt("bar"), Y: litStmt("baz")}),
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do foo; done &\nbar"},
		langFile([]*Stmt{
			{
				Cmd:        &RepeatClause{Count: litWord("3"), Do: litStmts("foo")},
				Background: true,
			},
			litStmt("bar"),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 foo &\nbar", "repeat 3 foo & bar"},
		printsAs("repeat 3; do foo; done &\nbar"),
		langFile([]*Stmt{
			{
				Cmd:        &RepeatClause{Count: litWord("3"), Do: litStmts("foo")},
				Background: true,
			},
			litStmt("bar"),
		}, LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("repeat", "3", "foo"), Background: true},
			litStmt("bar"),
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do repeat 2; do foo; done; done"},
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do: stmts(&RepeatClause{
				Count: litWord("2"),
				Do:    litStmts("foo"),
			}),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 repeat 2 foo"},
		printsAs("repeat 3; do repeat 2; do foo; done; done"),
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do:    stmts(&RepeatClause{Count: litWord("2"), Do: litStmts("foo")}),
		}, LangZsh),
		langFile(litCall("repeat", "3", "repeat", "2", "foo"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"repeat $((n + 1)); do\n\tfoo\n\tbar\ndone",
			"repeat $((n+1)) {\nfoo\nbar\n}",
		},
		langFile(&RepeatClause{
			Count: word(arithmExp(&BinaryArithm{
				Op: Add,
				X:  litWord("n"),
				Y:  litWord("1"),
			})),
			Do: litStmts("foo", "bar"),
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat \"$(\n\tfoo\n)\"\ndo\n\tbar\ndone", "repeat \"$(foo)\"; do bar; done"},
		langFile(&RepeatClause{
			Count: word(dblQuoted(cmdSubst(litStmt("foo")))),
			Do:    litStmts("bar"),
		}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do; done", "repeat 3 do\ndone"},
		langFile(&RepeatClause{Count: litWord("3")}, LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 { }"},
		printsAs("repeat 3; do; done"),
		langFile(&RepeatClause{Count: litWord("3")}, LangZsh),
		langFile(litCall("repeat", "3", "{", "}"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3", "repeat 3;"},
		printsAs("repeat 3; do; done"),
		langFile(&RepeatClause{Count: litWord("3")}, LangZsh),
		langFile(litCall("repeat", "3"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do; done && foo"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  stmt(&RepeatClause{Count: litWord("3")}),
			Y:  litStmt("foo"),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 && foo"},
		printsAs("repeat 3; do; done && foo"),
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  stmt(&RepeatClause{Count: litWord("3")}),
			Y:  litStmt("foo"),
		}, LangZsh),
		langFile(&BinaryCmd{Op: AndStmt, X: litStmt("repeat", "3"), Y: litStmt("foo")}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 & foo"},
		langErr("1:10: `&` can only immediately follow a statement", LangZsh),
		printsAs("repeat 3 &\nfoo"),
		langFile([]*Stmt{
			{Cmd: litCall("repeat", "3"), Background: true},
			litStmt("foo"),
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 &| foo"},
		langErr("1:10: `&|` can only immediately follow a statement", LangZsh),
		langErr("1:11: `|` can only immediately follow a statement", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 &! foo"},
		langErr("1:10: `&!` can only immediately follow a statement", LangZsh),
		printsAs("repeat 3 &\n! foo"),
		langFile([]*Stmt{
			{Cmd: litCall("repeat", "3"), Background: true},
			{Cmd: litCall("foo"), Negated: true},
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ repeat 3; do; done; }", "{ repeat 3 }"},
		langFile(block(stmt(&RepeatClause{Count: litWord("3")})), LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ repeat 3; }"},
		printsAs("{ repeat 3; do; done; }"),
		langFile(block(stmt(&RepeatClause{Count: litWord("3")})), LangZsh),
		langFile(block(litStmt("repeat", "3")), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while foo; do repeat 3; do; done; done"},
		langFile(&WhileClause{
			Cond: litStmts("foo"),
			Do:   stmts(&RepeatClause{Count: litWord("3")}),
		}, LangZsh),
		langErr("1:25: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while foo; do repeat 3; done"},
		printsAs("while foo; do repeat 3; do; done; done"),
		langFile(&WhileClause{
			Cond: litStmts("foo"),
			Do:   stmts(&RepeatClause{Count: litWord("3")}),
		}, LangZsh),
		langFile(&WhileClause{Cond: litStmts("foo"), Do: stmts(litCall("repeat", "3"))}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do foo; done >a | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: &Stmt{
				Cmd: &RepeatClause{
					Count: litWord("3"),
					Do:    litStmts("foo"),
				},
				Redirs: []*Redirect{{Op: RdrOut, Word: litWord("a")}},
			},
			Y: litStmt("bar"),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// Only a reserved word with zsh.
		[]string{"repeat 3 foo"},
		langFile(litCall("repeat", "3", "foo")),
		langFile(&RepeatClause{Count: litWord("3"), Do: litStmts("foo")}, LangZsh),
	),
	fileTest(
		[]string{
			"for ((i = 0; i < 10; i++)); do echo $i; done",
			"for ((i=0;i<10;i++)) do echo $i; done",
			"for (( i = 0 ; i < 10 ; i++ ))\ndo echo $i\ndone",
			"for (( i = 0 ; i < 10 ; i++ ));\ndo echo $i\ndone",
		},
		langFile(&ForClause{
			Loop: &CStyleLoop{
				Init: &BinaryArithm{
					Op: Assgn,
					X:  litWord("i"),
					Y:  litWord("0"),
				},
				Cond: &BinaryArithm{
					Op: Lss,
					X:  litWord("i"),
					Y:  litWord("10"),
				},
				Post: &UnaryArithm{
					Op:   Inc,
					Post: true,
					X:    litWord("i"),
				},
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}, LangBash|LangZsh),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"for (( ; ; )); do foo; done",
			"for ((;;)); do foo; done",
		},
		langFile(&ForClause{
			Loop: &CStyleLoop{},
			Do:   litStmts("foo"),
		}, LangBash|LangZsh),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"for ((i = 0; ; )); do foo; done",
			"for ((i = 0;;)); do foo; done",
		},
		langFile(&ForClause{
			Loop: &CStyleLoop{
				Init: &BinaryArithm{
					Op: Assgn,
					X:  litWord("i"),
					Y:  litWord("0"),
				},
			},
			Do: litStmts("foo"),
		}, LangBash|LangZsh),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"select i; do foo; done",
			"select i in; do foo; done",
		},
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i")},
			Do:     litStmts("foo"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"select i in 1 2 3; do echo $i; done",
			"select i in 1 2 3\ndo echo $i\ndone",
			"select i in 1 2 3 #foo\ndo echo $i\ndone",
		},
		langFile(&ForClause{
			Select: true,
			Loop: &WordIter{
				Name:  lit("i"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"select i in 1 2 3; { echo $i; }"},
		langFile(&ForClause{
			Select: true,
			Loop: &WordIter{
				Name:  lit("i"),
				Items: litWords("1", "2", "3"),
			},
			Do: stmts(call(
				litWord("echo"),
				word(litParamExp("i")),
			)),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("select i in 1 2 3; do echo $i; done"),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select foo bar"},
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh, "zsh reads `bar` as the body of a short loop"),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select i in a; do b; done"},
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i"), Items: litWords("a")},
			Do:     litStmts("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"while; do exit; done"},
		langErr("1:1: `while` must be followed by a statement list"),
		langFile(&WhileClause{Do: litStmts("exit")}, LangZsh|LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"while\ndo exit\ndone"},
		printsAs("while; do\n\texit\ndone"),
		langErr("1:1: `while` must be followed by a statement list"),
		langFile(&WhileClause{Do: litStmts("exit")}, LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while false; do; done"},
		langErr("1:14: `do` must be followed by a statement list"),
		langFile(&WhileClause{Cond: litStmts("false")}, LangZsh|LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn, "mksh does not allow `;` as an empty list"),
	),
	fileTest(
		[]string{"foo | while read a; do b; done"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y: stmt(&WhileClause{
				Cond: []*Stmt{litStmt("read", "a")},

				Do: litStmts("b"),
			}),
		}),
	),
	fileTest(
		[]string{"while read l; do foo || bar; done"},
		langFile(&WhileClause{
			Cond: []*Stmt{litStmt("read", "l")},
			Do: stmts(&BinaryCmd{
				Op: OrStmt,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			}),
		}),
	),
	fileTest(
		[]string{"while"},
		langErr("1:1: `while` must be followed by a statement list", LangPOSIX|LangBash),
		langErr("1:1: `while <cond>` must be followed by `do`", LangMirBSDKorn),
		printsAs("while; do; done"),
		langFile(&WhileClause{}, LangZsh),
	),
	fileTest(
		[]string{"while true;"},
		langErr("1:1: `while <cond>` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("while true; do; done"),
		langFile(&WhileClause{Cond: litStmts("true")}, LangZsh),
	),
	fileTest(
		[]string{"while true; do bar"},
		langErr("1:1: `while` statement must end with `done`"),
	),
	fileTest(
		[]string{"while true; do bar;"},
		langErr("1:1: `while` statement must end with `done`"),
	),
	fileTest(
		[]string{"until"},
		langErr("1:1: `until` must be followed by a statement list", LangPOSIX|LangBash),
		langErr("1:1: `until <cond>` must be followed by `do`", LangMirBSDKorn),
		printsAs("until; do; done"),
		langFile(&WhileClause{Until: true}, LangZsh),
	),
	fileTest(
		[]string{"until true;"},
		langErr("1:1: `until <cond>` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("until true; do; done"),
		langFile(&WhileClause{Until: true, Cond: litStmts("true")}, LangZsh),
	),
	fileTest(
		[]string{"until true; do bar"},
		langErr("1:1: `until` statement must end with `done`"),
	),
	fileTest(
		[]string{"until true; do bar;"},
		langErr("1:1: `until` statement must end with `done`"),
	),
	fileTest(
		[]string{"for"},
		langErr("1:1: `for` must be followed by a literal"),
	),
	fileTest(
		[]string{"for i"},
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh, "zsh allows a missing loop body at EOF"),
	),
	fileTest(
		[]string{"for i in;"},
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("for i in; do; done"),
		langFile(&ForClause{Loop: &WordIter{Name: lit("i")}}, LangZsh),
	),
	fileTest(
		[]string{"for i in 1 2 3;"},
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("for i in 1 2 3; do; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("1", "2", "3")},
		}, LangZsh),
	),
	fileTest(
		[]string{"for i in 1 2 &"},
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:1: `for foo in words` must be followed by `;` or a newline", LangZsh),
	),
	fileTest(
		[]string{"for i in 1 2"},
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:1: `for foo in words` must be followed by `;` or a newline", LangZsh),
	),
	fileTest(
		[]string{"for i in 1 2 ("},
		langErr("1:14: word list can only contain words"),
		langErr("1:14: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"for i in 1 2 3; do echo $i;"},
		langErr("1:1: `for` statement must end with `done`"),
	),
	fileTest(
		[]string{"for i in 1 2 3; echo $i;"},
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("for i in 1 2 3; do echo $i; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("1", "2", "3")},
			Do:   stmts(call(litWord("echo"), word(litParamExp("i")))),
		}, LangZsh),
	),
	fileTest(
		[]string{"for 'i' in 1 2 3; do echo $i; done"},
		langErr("1:1: `for` must be followed by a literal"),
	),
	fileTest(
		[]string{"for in 1 2 3; do echo $i; done"},
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh, "zsh reads `in 1 2 3` as the names of the loop variables"),
	),
	fileTest(
		[]string{"select"},
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select i"},
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangZsh, "zsh allows a missing loop body at EOF"),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select i in;"},
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("select i in; do; done"),
		langFile(&ForClause{Select: true, Loop: &WordIter{Name: lit("i")}}, LangZsh),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select i in 1 2 3;"},
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("select i in 1 2 3; do; done"),
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i"), Items: litWords("1", "2", "3")},
		}, LangZsh),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select i in 1 2 3; do echo $i;"},
		langErr("1:1: `select` statement must end with `done`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"select i in 1 2 3; echo $i;"},
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("select i in 1 2 3; do echo $i; done"),
		langFile(&ForClause{
			Select: true,
			Loop:   &WordIter{Name: lit("i"), Items: litWords("1", "2", "3")},
			Do:     stmts(call(litWord("echo"), word(litParamExp("i")))),
		}, LangZsh),
		flipConfirmSelectCmd,
	),
	fileTest(
		[]string{"select 'i' in 1 2 3; do echo $i; done"},
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"select in 1 2 3; do echo $i; done"},
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: `select` loops are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"for a repeat in 1 2; do echo $a; done"},
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for a typeset in 1 2; do echo $a; done"},
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat"},
		langErr("1:1: `repeat` must be followed by a word", LangZsh),
		langFile(litWord("repeat"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 fi"},
		langErr("1:10: `fi` can only be used to end an `if`", LangZsh),
		langFile(litCall("repeat", "3", "fi"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ repeat 3 else }"},
		langErr("1:12: `else` can only be used in an `if`", LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"end"},
		langErr("1:1: `end` can only be used to end a `foreach`", LangZsh),
		langFile(litWord("end"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foreach i (a) foo; end; end"},
		langErr("1:25: `end` can only be used to end a `foreach`", LangZsh),
		langErr("1:11: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while (a) { b; }"},
		langErr("1:11: statements must be separated by &, ; or a newline", LangPOSIX|LangBash|LangMirBSDKorn),
		printsAs("while (a); do b; done"),
		langFile(&WhileClause{Cond: stmts(subshell(litStmt("a"))), Do: litStmts("b")}, LangZsh),
		flipConfirm(LangMirBSDKorn, "undocumented; mksh only means to allow it in for loops"),
	),
	fileTest(
		[]string{"for i (a b"},
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a | b) foo"},
		langErr("1:10: word list can only contain words", LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i (a b) & foo"},
		langErr("1:13: `&` can only immediately follow a statement", LangZsh),
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foreach i (a b) foo"},
		langErr("1:1: `foreach` statement must end with `end`", LangZsh),
		langErr("1:11: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foreach i (a b) foo; done"},
		langErr("1:22: `done` can only be used to end a loop", LangZsh),
		langErr("1:11: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while ((x)) { foo"},
		langErr("1:1: `while` statement must end with `}`", LangZsh),
		langErr("1:13: statements must be separated by &, ; or a newline", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 foo; done"},
		langErr("1:15: `done` can only be used to end a loop", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3; do foo"},
		langErr("1:1: `repeat` statement must end with `done`", LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 { foo"},
		langErr("1:1: `repeat` statement must end with `}`", LangZsh),
		langFile(litCall("repeat", "3", "{", "foo"), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 { foo; done"},
		langErr("1:17: `done` can only be used to end a loop", LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for ((;;"},
		langErr("1:5: reached EOF without matching `((` with `))`", LangBash|LangZsh),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for ((;;0000000"},
		langErr("1:5: reached EOF without matching `((` with `))`", LangBash|LangZsh),
		langErr("1:5: c-style fors are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i in 1 2 3; { echo; }"},
		langErr("1:17: for loops with braces are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("for i in 1 2 3; do echo; done"),
		langFile(&ForClause{
			Loop: &WordIter{Name: lit("i"), Items: litWords("1", "2", "3")},
			Do:   litStmts("echo"),
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
}

// fileTestsFunctions covers function declarations.
var fileTestsFunctions = []fileTestCase{
	fileTest(
		[]string{"select() { a; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("select"),
			Body:   stmt(block(litStmt("a"))),
		}, LangPOSIX),
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{
			"foo() {\n\ta\n\tb\n}",
			"foo() { a; b; }",
			"foo()\n{\na\nb\n}",
		},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(block(litStmt("a"), litStmt("b"))),
		}),
	),
	fileTest(
		[]string{"foo ( ) {\na\nb\n}"},
		printsAs("foo() {\n\ta\n\tb\n}"),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(block(litStmt("a"), litStmt("b"))),
		}, LangBash|LangPOSIX|LangMirBSDKorn),
		langErr("4:1: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		[]string{"foo() { a; }\nbar", "foo() {\na\n}; bar"},
		langFile([]Command{
			&FuncDecl{
				Parens: true,
				Name:   lit("foo"),
				Body:   stmt(block(litStmt("a"))),
			},
			litCall("bar"),
		}),
	),
	fileTest(
		[]string{"foO_123() { a; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foO_123"),
			Body:   stmt(block(litStmt("a"))),
		}),
	),
	fileTest(
		[]string{"-foo_.,+-bar() { a; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("-foo_.,+-bar"),
			Body:   stmt(block(litStmt("a"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: invalid func name", LangPOSIX),
	),
	fileTest(
		[]string{"a[b]() { x; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("a[b]"),
			Body:   stmt(block(litStmt("x"))),
		}, LangBash|LangZsh),
		langErr("1:1: invalid func name", LangMirBSDKorn|LangPOSIX),
	),
	fileTest(
		[]string{"function a[b] { x; }"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Name:     lit("a[b]"),
			Body:     stmt(block(litStmt("x"))),
		}, LangBash|LangZsh),
		langErr("1:10: invalid func name", LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"function a[b]c() { x; }"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("a[b]c"),
			Body:     stmt(block(litStmt("x"))),
		}, LangBash|LangZsh),
		langErr("1:10: invalid func name", LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"function foo() {\n\ta\n\tb\n}",
			"function foo() { a; b; }",
		},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body:     stmt(block(litStmt("a"), litStmt("b"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"function foo {\n\ta\n\tb\n}",
			"function foo { a; b; }",
		},
		langFile(&FuncDecl{
			RsrvWord: true,
			Name:     lit("foo"),
			Body:     stmt(block(litStmt("a"), litStmt("b"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"function foo\n{\n\ta\n}"},
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("function foo {\n\ta\n}"),
		langFile(&FuncDecl{
			RsrvWord: true,
			Name:     lit("foo"),
			Body:     stmt(block(litStmt("a"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"function() { a; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("function"),
			Body:   stmt(block(litStmt("a"))),
		}, LangPOSIX),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Body:     stmt(block(litStmt("a"))),
		}, LangZsh),
		flipConfirm(LangPOSIX, "yash reserves `function`, which POSIX allows"),
	),
	fileTest(
		[]string{"function foo() (a)"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body:     stmt(subshell(litStmt("a"))),
		}, LangBash|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:16: `function` bodies other than blocks are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"function foo() { a; } && b"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body: stmt(&BinaryCmd{
				Op: AndStmt,
				X:  stmt(block(litStmt("a"))),
				Y:  litStmt("b"),
			}),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo() { a; } | b"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body: stmt(&BinaryCmd{
				Op: Pipe,
				X:  stmt(block(litStmt("a"))),
				Y:  litStmt("b"),
			}),
		}),
	),
	// Bash and POSIX require a function body to be a compound command,
	// while mksh and zsh also accept simple commands.
	fileTest(
		[]string{"foo() echo hi"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   litStmt("echo", "hi"),
		}, LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{`foo() "bar"`},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(call(word(dblQuoted(lit("bar"))))),
		}, LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() bar=1"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(&CallExpr{Assigns: litAssigns("bar=1")}),
		}, LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() >f"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   &Stmt{Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}}},
		}, LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() time { :; }"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(&TimeClause{Stmt: stmt(block(litStmt(":")))}),
		}, LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() coproc x"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   litStmt("coproc", "x"),
		}, LangMirBSDKorn),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   stmt(&CoprocClause{Stmt: litStmt("x")}),
		}, LangZsh),
		flipConfirm(LangZsh, "zsh does not allow `coproc` as a function body"),
	),
	fileTest(
		[]string{"function foo() echo hi"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body:     litStmt("echo", "hi"),
		}, LangZsh),
		langErr("1:16: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:16: `function` bodies other than blocks are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	// Only mksh accepts a negated body after `foo()`, and only zsh after
	// `function foo()`.
	fileTest(
		[]string{"foo() ! bar"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body:   &Stmt{Negated: true, Cmd: litCall("bar")},
		}, LangMirBSDKorn),
		langErr("1:7: negated function bodies are a mksh feature; tried parsing as LANG", LangPOSIX|LangBash|LangZsh),
	),
	fileTest(
		[]string{"function foo() ! bar"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body:     &Stmt{Negated: true, Cmd: litCall("bar")},
		}, LangZsh),
		langErr("1:16: negated function bodies are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// The same applies to a body which is a list with `&&` or `||`.
	fileTest(
		[]string{"foo() ! bar && baz"},
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo"),
			Body: stmt(&BinaryCmd{
				Op: AndStmt,
				X:  &Stmt{Negated: true, Cmd: litCall("bar")},
				Y:  litStmt("baz"),
			}),
		}, LangMirBSDKorn),
		langErr("1:7: negated function bodies are a mksh feature; tried parsing as LANG", LangPOSIX|LangBash|LangZsh),
	),
	fileTest(
		[]string{"function foo() ! bar || baz"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body: stmt(&BinaryCmd{
				Op: OrStmt,
				X:  &Stmt{Negated: true, Cmd: litCall("bar")},
				Y:  litStmt("baz"),
			}),
		}, LangZsh),
		langErr("1:16: negated function bodies are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"function f1 f2 f3() {\n\ta\n}"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Names:    lits("f1", "f2", "f3"),
			Body:     stmt(block(litStmt("a"))),
		}, LangZsh),
		langErr("1:1: multi-name functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"function {\n\ta\n}"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Body:     stmt(block(litStmt("a"))),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// Note that zsh also supports `f1 f2 f3 () { body; }`,
	// but it seems rare and hard to implement well,
	// so leave it out for now.
	fileTest(
		[]string{"() {\n\ta\n}"},
		langFile(&FuncDecl{
			Parens: true,
			Body:   stmt(block(litStmt("a"))),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"() a"},
		langFile(&FuncDecl{
			Parens: true,
			Body:   litStmt("a"),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"() { a; } b c", "() { a } b c", "() {\na\n} b c"},
		langFile(&FuncDecl{
			Parens: true,
			Body:   stmt(block(litStmt("a"))),
			Args:   litWords("b", "c"),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{`function { a; } "$@"`},
		langFile(&FuncDecl{
			RsrvWord: true,
			Body:     stmt(block(litStmt("a"))),
			Args:     []*Word{word(dblQuoted(litParamExp("@")))},
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`function { a } "$@"`},
		printsAs(`function { a; } "$@"`),
		langFile(&FuncDecl{
			RsrvWord: true,
			Body:     stmt(block(litStmt("a"))),
			Args:     []*Word{word(dblQuoted(litParamExp("@")))},
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"() (a) b"},
		langFile(&FuncDecl{
			Parens: true,
			Body:   stmt(subshell(litStmt("a"))),
			Args:   litWords("b"),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"() { a; } b c >d", "() { a; } b >d c"},
		langFile(&Stmt{
			Cmd: &FuncDecl{
				Parens: true,
				Body:   stmt(block(litStmt("a"))),
				Args:   litWords("b", "c"),
			},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("d")}},
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"function { a; } b >c"},
		langFile(&Stmt{
			Cmd: &FuncDecl{
				RsrvWord: true,
				Body:     stmt(block(litStmt("a"))),
				Args:     litWords("b"),
			},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("c")}},
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"() { a; } b && c", "() { a } b&&c"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&FuncDecl{
				Parens: true,
				Body:   stmt(block(litStmt("a"))),
				Args:   litWords("b"),
			}),
			Y: litStmt("c"),
		}, LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"{ () { a; } b; }", "{ () { a } b }"},
		langFile(block(stmt(&FuncDecl{
			Parens: true,
			Body:   stmt(block(litStmt("a"))),
			Args:   litWords("b"),
		})), LangZsh),
		langErr("1:3: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:6: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"a=b foo() { bar; }"},
		langErr("1:8: a command can only contain words and redirects; encountered `(`"),
	),
	fileTest(
		[]string{">f foo() { bar; }"},
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		printsAs("foo() { bar; } >f"),
		langFile(&Stmt{
			Cmd: &FuncDecl{
				Parens: true,
				Name:   lit("foo"),
				Body:   stmt(block(litStmt("bar"))),
			},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangZsh),
	),
	fileTest(
		[]string{`"foo"(){ :; }`},
		langErr("1:1: invalid func name"),
		flipConfirm(LangMirBSDKorn|LangZsh, "TODO: support non-literal func names"),
	),
	fileTest(
		[]string{`foo$bar(){ :; }`},
		langErr("1:1: invalid func name"),
		flipConfirm(LangZsh, "TODO: support non-literal func names"),
	),
	fileTest(
		[]string{"foo("},
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:4: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"foo(bar"},
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:4: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"à("},
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn),
		langErr("1:3: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"foo()"},
		langErr("1:1: `foo()` must be followed by a statement"),
		flipConfirm(LangMirBSDKorn, "mksh treats a missing body as an empty one"),
	),
	fileTest(
		[]string{"foo() {"},
		langErr("1:7: `{` must be followed by a statement list"),
		langErr("1:7: reached EOF without matching `{` with `}`", LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo() { bar;"},
		langErr("1:7: reached EOF without matching `{` with `}`"),
	),
	fileTest(
		[]string{"foo-bar() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foo-bar"),
			Body:   stmt(block(litStmt("x"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"foò() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("foò"),
			Body:   stmt(block(litStmt("x"))),
		}, LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"a]() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("a]"),
			Body:   stmt(block(litStmt("x"))),
		}, LangBash|LangZsh),
	),
	fileTest(
		[]string{"a*b() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
		langFile(&FuncDecl{
			Parens: true,
			Name:   lit("a*b"),
			Body:   stmt(block(litStmt("x"))),
		}, LangBash|LangZsh),
	),
	fileTest(
		[]string{`""()`},
		langErr("1:1: invalid func name"),
		flipConfirm(LangMirBSDKorn, "TODO: support non-literal func names, even empty ones?"),
	),
	fileTest(
		[]string{"function"},
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo()` must be followed by a statement", LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangZsh, "zsh allows a missing function body at EOF"),
	),
	fileTest(
		[]string{"function foo("},
		langErr("1:1: `function foo(` must be followed by `)`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"function `function"},
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:11: `foo()` must be followed by a statement", LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`function "foo"(){}`},
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:10: invalid func name", LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangZsh, "TODO: support non-literal func names"),
	),
	fileTest(
		[]string{"function foo()"},
		langErr("1:1: `foo()` must be followed by a statement", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangZsh, "zsh allows a missing function body at EOF"),
	),
	fileTest(
		[]string{">f function foo { a; }"},
		langErr("1:22: `}` can only be used to close a block", LangPOSIX),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		printsAs("function foo { a; } >f"),
		langFile(&Stmt{
			Cmd: &FuncDecl{
				RsrvWord: true,
				Name:     lit("foo"),
				Body:     stmt(block(litStmt("a"))),
			},
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangZsh),
	),
}

// fileTestsTest covers `[[ ]]` test clauses.
var fileTestsTest = []fileTestCase{
	fileTest(
		[]string{"[[ a ]]", "[[ a ]\\\n]"},
		langFile(&TestClause{X: litWord("a")}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo | [[ a ]]"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y:  stmt(&TestClause{X: litWord("a")}),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:7: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ]]\nb"},
		langFile(stmts(
			&TestClause{X: litWord("a")},
			litCall("b"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a > b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsAfter,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1 -nt 2 ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsNewer,
			X:  litWord("1"),
			Y:  litWord("2"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1 -eq 2 ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsEql,
			X:  litWord("1"),
			Y:  litWord("2"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -1 -eq -1 ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsEql,
			X:  litWord("-1"),
			Y:  litWord("-1"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ +3 -eq 1+2 ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsEql,
			X:  litWord("+3"),
			Y:  litWord("1+2"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ -R a ]]",
			"[[\n-R a\n]]",
		},
		langFile(&TestClause{X: &UnaryTest{
			Op: TsRefVar,
			X:  litWord("a"),
		}}, LangBash),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErrAny(LangMirBSDKorn|LangZsh),
	),
	fileTest(
		// '#' in the middle of a word inside [[ ]] continues the word.
		[]string{"[[ -n $foo#bar ]]"},
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNempStr,
			X:  word(litParamExp("foo"), lit("#bar")),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ "a"#b == $(c)#d ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsMatch,
			X:  word(dblQuoted(lit("a")), lit("#b")),
			Y:  word(cmdSubst(litStmt("c")), lit("#d")),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -n ./(../)#(.jj)(#qN/) ]]"},
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNempStr,
			X:  word(lit("./"), lit("(../)"), lit("#"), lit("(.jj)"), lit("(#qN/)")),
		}}, LangZsh),
		langErr("1:9: not a valid test operator: `(`", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// '#' after a newline or an operator inside [[ ]] starts a comment.
	fileTest(
		[]string{"[[ a ||\n# c\nb ]]"},
		printsAs("[[ a ||\n\t# c\n\tb ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a &&#c\nb ]]"},
		printsAs("[[ a && #c\n\tb ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[\n#c\na ]]"},
		printsAs("[[\n\t#c\n\ta ]]"),
		langFile(&TestClause{X: litWord("a")}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (#c\na)#c\n]]"},
		printsAs("[[ ( #c\n\ta) #c\n]]"),
		langFile(&TestClause{X: parenTest(litWord("a"))}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ||\n#c\nb ]] | x"},
		printsAs("[[ a ||\n\t#c\n\tb ]] | x"),
		langFile(&BinaryCmd{
			Op: Pipe,
			X: stmt(&TestClause{X: &BinaryTest{
				Op: OrTest,
				X:  litWord("a"),
				Y:  litWord("b"),
			}}),
			Y: litStmt("x"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ #c\nb ]]"},
		printsAs("[[ a =~ #c\n\tb ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangZsh),
		langErr("1:6: `=~` must be followed by a word", LangBash),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ #c ]]"},
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a <#c\nb ]]"},
		printsAs("[[ a < #c\n\tb ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: TsBefore,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangZsh),
		langErr("1:6: `<` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ b ]]", "[[ a =~ b ]];"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ " foo "$bar ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y: word(
				dblQuoted(lit(" foo ")),
				litParamExp("bar"),
			),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ foo"bar" ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y: word(
				lit("foo"),
				dblQuoted(lit("bar")),
			),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ [ab](c |d) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("[ab](c |d)"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ ( ]]<>;&) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("( ]]<>;&)"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a =~ ($foo) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("("), litParamExp("foo"), lit(")")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $x c) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("(b "), litParamExp("x"), lit(" c)")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ ( $x ) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("( "), litParamExp("x"), lit(" )")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b "$x" c) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("(b "), dblQuoted(litParamExp("x")), lit(" c)")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b ${x} c) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("(b "), &ParamExp{Param: lit("x")}, lit(" c)")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $(c d) e) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("(b "), cmdSubst(litStmt("c", "d")), lit(" e)")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $([[ c =~ (d) ]]) e) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y: word(
				lit("(b "),
				cmdSubst(stmt(&TestClause{X: &BinaryTest{
					Op: TsReMatch,
					X:  litWord("c"),
					Y:  litWord("(d)"),
				}})),
				lit(" e)"),
			),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $x;c) ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  word(lit("(b "), litParamExp("x"), lit(";c)")),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a =~ b\ c|d ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord(`b\ c|d`),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a == -n ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsMatch,
			X:  litWord("a"),
			Y:  litWord("-n"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a == (b|c)* ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsMatch,
			X:  litWord("a"),
			Y:  word(lit("(b|c)"), lit("*")),
		}}, LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a == (#i)bar ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsMatch,
			X:  litWord("a"),
			Y:  word(lit("(#i)"), lit("bar")),
		}}, LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a =~ -n ]]`},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("-n"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ b$ || c =~ d$ ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("a"),
				Y:  word(lit("b"), lit("$")),
			},
			Y: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("c"),
				Y:  word(lit("d"), lit("$")),
			},
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	// Like a blank, a newline ends a regular expression.
	fileTest(
		[]string{"[[ a =~ b$\n  || c ]]"},
		printsAs("[[ a =~ b$ ||\n\tc ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("a"),
				Y:  word(lit("b"), lit("$")),
			},
			Y: litWord("c"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ $b\n  || c ]]"},
		printsAs("[[ a =~ $b ||\n\tc ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("a"),
				Y:  word(litParamExp("b")),
			},
			Y: litWord("c"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ ${b}\n  || c ]]"},
		printsAs("[[ a =~ ${b} ||\n\tc ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("a"),
				Y:  word(&ParamExp{Param: lit("b")}),
			},
			Y: litWord("c"),
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	// An operator ends a regular expression, too.
	fileTest(
		[]string{`[[ a =~ "b"&& (c) ]]`},
		printsAs(`[[ a =~ "b" && (c) ]]`),
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X: &BinaryTest{
				Op: TsReMatch,
				X:  litWord("a"),
				Y:  word(dblQuoted(lit("b"))),
			},
			Y: &ParenTest{X: litWord("c")},
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ -n $a ]]"},
		langFile(&TestClause{
			X: &UnaryTest{Op: TsNempStr, X: word(litParamExp("a"))},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! $a < 'b' ]]"},
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNot,
			X: &BinaryTest{
				Op: TsBefore,
				X:  word(litParamExp("a")),
				Y:  word(sglQuoted("b")),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ ! -e $a ]]",
			"[[ ! -a $a ]]",
		},
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNot,
			X:  &UnaryTest{Op: TsExists, X: word(litParamExp("a"))},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[\n!\n-a $a\n]]"},
		printsAs("[[\n\t! -e $a ]]"),
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNot,
			X:  &UnaryTest{Op: TsExists, X: word(litParamExp("a"))},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ a && b ]]",
			"[[\na &&\nb ]]",
			"[[\n\na &&\n\nb ]]",
		},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -n\na ]]"},
		printsAs("[[ -n a ]]"),
		langFile(&TestClause{X: &UnaryTest{
			Op: TsNempStr,
			X:  litWord("a"),
		}}, LangZsh),
		langErr("1:4: `-n` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ef\nb ]]"},
		printsAs("[[ a -ef b ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: TsDevIno,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangZsh),
		langErr("1:6: `-ef` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ==\nb ]]", "[[ a ==\n\nb ]]", "[[ a ==\n#c\nb ]]"},
		printsAs("[[ a == b ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: TsMatch,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~\nb ]]", "[[ a =~\n#c\nb ]]"},
		printsAs("[[ a =~ b ]]"),
		langFile(&TestClause{X: &BinaryTest{
			Op: TsReMatch,
			X:  litWord("a"),
			Y:  litWord("b"),
		}}, LangZsh),
		langErr("1:6: `=~` must be followed by a word", LangBash),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as mksh", LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (a && b) ]]"},
		langFile(&TestClause{X: parenTest(&BinaryTest{
			Op: AndTest,
			X:  litWord("a"),
			Y:  litWord("b"),
		})}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ a && (b) ]]",
			"[[ a &&\n(\nb) ]]",
		},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  litWord("a"),
			Y:  parenTest(litWord("b")),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (a && b) || -f c ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: parenTest(&BinaryTest{
				Op: AndTest,
				X:  litWord("a"),
				Y:  litWord("b"),
			}),
			Y: &UnaryTest{Op: TsRegFile, X: litWord("c")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// `!` binds tighter than `&&`, which binds tighter than `||`.
	fileTest(
		[]string{"[[ a && b || c ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &BinaryTest{
				Op: AndTest,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: litWord("c"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a || b && c ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X:  litWord("a"),
			Y: &BinaryTest{
				Op: AndTest,
				X:  litWord("b"),
				Y:  litWord("c"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! a && b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsNot, X: litWord("a")},
			Y:  litWord("b"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! a == b || c ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: OrTest,
			X: &UnaryTest{Op: TsNot, X: &BinaryTest{
				Op: TsMatch,
				X:  litWord("a"),
				Y:  litWord("b"),
			}},
			Y: litWord("c"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ -S a && -L b ]]",
			"[[ -S a && -h b ]]",
		},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsSocket, X: litWord("a")},
			Y:  &UnaryTest{Op: TsSmbLink, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -k a && -N b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsSticky, X: litWord("a")},
			Y:  &UnaryTest{Op: TsModif, X: litWord("b")},
		}}, LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:15: not a valid test operator: `b`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ -G a && -O b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsGrpOwn, X: litWord("a")},
			Y:  &UnaryTest{Op: TsUsrOwn, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -d a && -c b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsDirect, X: litWord("a")},
			Y:  &UnaryTest{Op: TsCharSp, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -b a && -p b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsBlckSp, X: litWord("a")},
			Y:  &UnaryTest{Op: TsNmPipe, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -g a && -u b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsGIDSet, X: litWord("a")},
			Y:  &UnaryTest{Op: TsUIDSet, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -r a && -w b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsRead, X: litWord("a")},
			Y:  &UnaryTest{Op: TsWrite, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -x a && -s b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsExec, X: litWord("a")},
			Y:  &UnaryTest{Op: TsNoEmpty, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -t a && -z b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsFdTerm, X: litWord("a")},
			Y:  &UnaryTest{Op: TsEmpStr, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -o a && -v b ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X:  &UnaryTest{Op: TsOptSet, X: litWord("a")},
			Y:  &UnaryTest{Op: TsVarSet, X: litWord("b")},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ot b && c -ef d ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X: &BinaryTest{
				Op: TsOlder,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: &BinaryTest{
				Op: TsDevIno,
				X:  litWord("c"),
				Y:  litWord("d"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a = b && c != d ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X: &BinaryTest{
				Op: TsMatchShort,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: &BinaryTest{
				Op: TsNoMatch,
				X:  litWord("c"),
				Y:  litWord("d"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ne b && c -le d ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X: &BinaryTest{
				Op: TsNeq,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: &BinaryTest{
				Op: TsLeq,
				X:  litWord("c"),
				Y:  litWord("d"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ c -ge d ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsGeq,
			X:  litWord("c"),
			Y:  litWord("d"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -lt b && c -gt d ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: AndTest,
			X: &BinaryTest{
				Op: TsLss,
				X:  litWord("a"),
				Y:  litWord("b"),
			},
			Y: &BinaryTest{
				Op: TsGtr,
				X:  litWord("c"),
				Y:  litWord("d"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1.2 -gt 0.3 ]]"},
		langFile(&TestClause{X: &BinaryTest{
			Op: TsGtr,
			X:  litWord("1.2"),
			Y:  litWord("0.3"),
		}}, LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[["},
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ]]"},
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a"},
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ||"},
		langErr("1:6: `||` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a && &&"},
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a && ]]"},
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =="},
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~"},
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -f a"},
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -nt b"},
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ b"},
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a b c ]]"},
		langErr("1:6: not a valid test operator: `b`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a b$x c ]]"},
		langErr("1:6: test operator words must consist of a single literal", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a & b ]]"},
		langErr("1:6: not a valid test operator: `&`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ true && () ]]"},
		langErr("1:12: `(` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ true && (&& ]]"},
		langErr("1:12: `(` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a == ! b ]]"},
		langErr("1:11: not a valid test operator: `b`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (! ) ]]"},
		langErr("1:5: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! && ]]"},
		langErr("1:4: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (-e ) ]]"},
		langErr("1:5: `-e` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (a) == b ]]"},
		langErr("1:8: expected `&&`, `||` or `]]` after complex expr", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ ; ]]"},
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ )"},
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ ())"},
		langErr("1:1: reached `)` without matching `[[` with `]]`", LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ >"},
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
}

// fileTestsTime covers `time` clauses.
var fileTestsTime = []fileTestCase{
	fileTest(
		[]string{"time", "time\n"},
		langFile(&TimeClause{}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("time"), LangPOSIX),
	),
	fileTest(
		[]string{"time -p"},
		langFile(&TimeClause{PosixFormat: true}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("time", "-p"), LangPOSIX),
	),
	fileTest(
		[]string{"time -a"},
		langFile(&TimeClause{Stmt: litStmt("-a")}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("time", "-a"), LangPOSIX),
	),
	// Bash takes `--` after `time` or `time -p` as part of the keyword, while
	// mksh and zsh take it as a word.
	fileTest(
		[]string{"time --", "time  --", "time \\\n--"},
		langFile(&TimeClause{}, LangBash),
		langFile(litStmt("time", "--"), LangPOSIX),
		langFile(&TimeClause{Stmt: litStmt("--")}, LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"time -p --", "time -p\t--", "time  -p \\\n --"},
		langFile(&TimeClause{PosixFormat: true}, LangBash),
		langFile(litStmt("time", "-p", "--"), LangPOSIX),
		langFile(&TimeClause{PosixFormat: true, Stmt: litStmt("--")}, LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"time -p -- foo"},
		langFile(&TimeClause{
			PosixFormat: true,
			Stmt:        litStmt("foo"),
		}, LangBash),
		langFile(&TimeClause{
			PosixFormat: true,
			Stmt:        litStmt("--", "foo"),
		}, LangMirBSDKorn|LangZsh),
		langFile(litCall("time", "-p", "--", "foo"), LangPOSIX),
	),
	fileTest(
		[]string{"time -- ! foo"},
		langFile(&TimeClause{
			Stmt: &Stmt{Negated: true, Cmd: litCall("foo")},
		}, LangBash),
		langFile(&TimeClause{Stmt: litStmt("--", "!", "foo")}, LangMirBSDKorn|LangZsh),
		langFile(litCall("time", "--", "!", "foo"), LangPOSIX),
	),
	fileTest(
		[]string{"time foo"},
		langFile(&TimeClause{Stmt: litStmt("foo")}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("time", "foo"), LangPOSIX),
	),
	fileTest(
		[]string{"time { foo; }"},
		langFile(&TimeClause{Stmt: stmt(block(litStmt("foo")))}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:13: `}` can only be used to close a block", LangPOSIX),
	),
	fileTest(
		[]string{"time ! foo"},
		langFile(&TimeClause{Stmt: &Stmt{
			Negated: true,
			Cmd:     litCall("foo"),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("time", "!", "foo"), LangPOSIX),
	),
	fileTest(
		[]string{"time ! foo | bar"},
		langFile(&TimeClause{Stmt: &Stmt{
			Negated: true,
			Cmd: &BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			},
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("time", "!", "foo"),
			Y:  litStmt("bar"),
		}, LangPOSIX),
	),
	// mksh and zsh time the rest of the pipeline after `|`, while Bash runs
	// `time` as a command name there.
	fileTest(
		[]string{"foo | time bar | baz"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("time", "bar"),
			}),
			Y: litStmt("baz"),
		}, LangPOSIX|LangBash),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y: stmt(&TimeClause{Stmt: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("bar"),
				Y:  litStmt("baz"),
			})}),
		}, LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"time\nfoo"},
		langFile([]*Stmt{
			stmt(&TimeClause{}),
			litStmt("foo"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmts("time", "foo"), LangPOSIX),
	),
	// Bash only accepts `time` without a command where a whole list may end.
	fileTest(
		[]string{"(time)"},
		printsAs("(time;)"),
		langFile(subshell(stmt(&TimeClause{})), LangMirBSDKorn|LangZsh),
		langErr("1:2: `time` cannot form a statement alone", LangBash),
		langFile(subshell(litStmt("time")), LangPOSIX),
	),
	fileTest(
		[]string{"(time --)"},
		langErr("1:2: `time` cannot form a statement alone", LangBash),
		langFile(subshell(litStmt("time", "--")), LangPOSIX),
		langFile(subshell(stmt(&TimeClause{Stmt: litStmt("--")})), LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"time -p && foo"},
		langErr("1:1: `time` cannot form a statement alone", LangBash),
		langFile(&BinaryCmd{Op: AndStmt, X: litStmt("time", "-p"), Y: litStmt("foo")}, LangPOSIX),
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  stmt(&TimeClause{PosixFormat: true}),
			Y:  litStmt("foo"),
		}, LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"case x in x) time ;; esac"},
		langErr("1:14: `time` cannot form a statement alone", LangBash),
		langFile(&CaseClause{
			Word: litWord("x"),
			Items: []*CaseItem{
				{Op: Break, Patterns: litWords("x"), Stmts: litStmts("time")},
			},
		}, LangPOSIX),
		langFile(&CaseClause{
			Word: litWord("x"),
			Items: []*CaseItem{
				{
					Op:       Break,
					Patterns: litWords("x"),
					Stmts:    stmts(&TimeClause{}),
				},
			},
		}, LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"time { foo;"},
		langErr("1:6: reached EOF without matching `{` with `}`", LangBash|LangMirBSDKorn|LangZsh),
		printsAs("time { foo"),
		langFile(litCall("time", "{", "foo"), LangPOSIX),
	),
	fileTest(
		[]string{"time ! ! true"},
		langErr("1:6: cannot negate a command multiple times", LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("time", "!", "!", "true"), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn, "bash and mksh cancel out the two"),
	),
}

// fileTestsCoproc covers coprocesses.
var fileTestsCoproc = []fileTestCase{
	fileTest(
		[]string{"coproc foo bar"},
		langFile(&CoprocClause{Stmt: litStmt("foo", "bar")}, LangBash|LangZsh),
		langFile(litStmt("coproc", "foo", "bar"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc name { foo; }"},
		langFile(&CoprocClause{
			Name: litWord("name"),
			Stmt: stmt(block(litStmt("foo"))),
		}, LangBash),
		langErr("1:20: `}` can only be used to close a block", LangZsh|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc $namevar { foo; }"},
		langFile(&CoprocClause{
			Name: word(litParamExp("namevar")),
			Stmt: stmt(block(litStmt("foo"))),
		}, LangBash),
		langErr("1:24: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"coproc foo", "coproc foo;"},
		langFile(&CoprocClause{Stmt: litStmt("foo")}, LangBash|LangZsh),
		langFile(litCall("coproc", "foo"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc { foo; }"},
		langFile(&CoprocClause{
			Stmt: stmt(block(litStmt("foo"))),
		}, LangBash|LangZsh),
		langErr("1:15: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc select i in a; do break; done"},
		langFile(&CoprocClause{
			Stmt: stmt(&ForClause{
				Select: true,
				Loop:   &WordIter{Name: lit("i"), Items: litWords("a")},
				Do:     litStmts("break"),
			}),
		}, LangBash|LangZsh),
		langErr("1:23: `do` can only be used in a loop", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc (foo)"},
		langFile(&CoprocClause{
			Stmt: stmt(subshell(litStmt("foo"))),
		}, LangBash|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// Bash's coprocess is a single command, piped into the rest.
		[]string{"coproc name foo | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  stmt(&CoprocClause{Stmt: litStmt("name", "foo")}),
			Y:  litStmt("bar"),
		}, LangBash),
		langFile(&CoprocClause{Stmt: stmt(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("name", "foo"),
			Y:  litStmt("bar"),
		})}, LangZsh),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("coproc", "name", "foo"),
			Y:  litStmt("bar"),
		}, LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc { foo; } | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  stmt(&CoprocClause{Stmt: stmt(block(litStmt("foo")))}),
			Y:  litStmt("bar"),
		}, LangBash),
		langFile(&CoprocClause{Stmt: stmt(&BinaryCmd{
			Op: Pipe,
			X:  stmt(block(litStmt("foo"))),
			Y:  litStmt("bar"),
		})}, LangZsh),
		langErr("1:15: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc name { foo; } >f | bar"},
		langFile(&BinaryCmd{
			Op: Pipe,
			X: stmt(&CoprocClause{
				Name: litWord("name"),
				Stmt: &Stmt{
					Cmd:    block(litStmt("foo")),
					Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
				},
			}),
			Y: litStmt("bar"),
		}, LangBash),
		langErr("1:20: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"coproc foo | bar && baz", "coproc foo |\nbar &&\nbaz"},
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&BinaryCmd{
				Op: Pipe,
				X:  stmt(&CoprocClause{Stmt: litStmt("foo")}),
				Y:  litStmt("bar"),
			}),
			Y: litStmt("baz"),
		}, LangBash),
		langFile(&BinaryCmd{
			Op: AndStmt,
			X: stmt(&CoprocClause{Stmt: stmt(&BinaryCmd{
				Op: Pipe,
				X:  litStmt("foo"),
				Y:  litStmt("bar"),
			})}),
			Y: litStmt("baz"),
		}, LangZsh),
		langFile(&BinaryCmd{
			Op: AndStmt,
			X:  stmt(&BinaryCmd{Op: Pipe, X: litStmt("coproc", "foo"), Y: litStmt("bar")}),
			Y:  litStmt("baz"),
		}, LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc foo |& bar"},
		langFile(&CoprocClause{Stmt: stmt(&BinaryCmd{
			Op: PipeAll,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		})}, LangZsh),
		langFile(&BinaryCmd{
			Op: PipeAll,
			X:  stmt(&CoprocClause{Stmt: litStmt("foo")}),
			Y:  litStmt("bar"),
		}, LangBash),
		langErr("1:12: `|` must be followed by a statement", LangPOSIX),
		langFile([]*Stmt{
			{Cmd: litCall("coproc", "foo"), Coprocess: true},
			litStmt("bar"),
		}, LangMirBSDKorn),
	),
	fileTest(
		[]string{"time coproc foo | bar"},
		langFile(&TimeClause{Stmt: stmt(&CoprocClause{Stmt: stmt(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y:  litStmt("bar"),
		})})}, LangZsh),
		langFile(&TimeClause{
			Stmt: stmt(&BinaryCmd{
				Op: Pipe,
				X:  stmt(&CoprocClause{Stmt: litStmt("foo")}),
				Y:  litStmt("bar"),
			}),
		}, LangBash),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("time", "coproc", "foo"),
			Y:  litStmt("bar"),
		}, LangPOSIX),
		langFile(&TimeClause{
			Stmt: stmt(&BinaryCmd{Op: Pipe, X: litStmt("coproc", "foo"), Y: litStmt("bar")}),
		}, LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc $()", "coproc ``"},
		langFile(&CoprocClause{Stmt: stmt(call(
			word(cmdSubst()),
		))}, LangBash|LangZsh),
		langFile(call(litWord("coproc"), word(cmdSubst())), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc"},
		langErr("1:1: coproc clause requires a command", LangBash|LangZsh),
		langFile(litWord("coproc"), LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh runs an empty coprocess"),
	),
	fileTest(
		[]string{"coproc\n$"},
		langErr("1:1: coproc clause requires a command", LangBash|LangZsh),
		langFile(litStmts("coproc", "$"), LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh runs an empty coprocess"),
	),
	fileTest(
		[]string{"foo | coproc bar"},
		langErr("1:7: `coproc` can only be used to start a pipeline", LangZsh),
		langFile(&BinaryCmd{
			Op: Pipe,
			X:  litStmt("foo"),
			Y:  stmt(&CoprocClause{Stmt: litStmt("bar")}),
		}, LangBash),
		langFile(&BinaryCmd{Op: Pipe, X: litStmt("foo"), Y: litStmt("coproc", "bar")}, LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">f coproc foo"},
		langErr("1:4: `coproc` can only be used to start a pipeline", LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash),
		langFile(&Stmt{
			Cmd:    litCall("coproc", "foo"),
			Redirs: []*Redirect{{Op: RdrOut, Word: litWord("f")}},
		}, LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangBash, "bash only reserves words at the start of a command, not after a redirect"),
	),
	fileTest(
		[]string{"coproc coproc foo"},
		langErr("1:8: `coproc` can only be used to start a pipeline", LangZsh),
		langFile(&CoprocClause{Stmt: stmt(&CoprocClause{Stmt: litStmt("foo")})}, LangBash),
		langFile(litCall("coproc", "coproc", "foo"), LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangBash, "bash does not allow nested `coproc`"),
	),
	fileTest(
		[]string{"! coproc foo"},
		langErr("1:3: `coproc` cannot be negated", LangZsh),
		langFile(&Stmt{Cmd: &CoprocClause{Stmt: litStmt("foo")}, Negated: true}, LangBash),
		langFile(&Stmt{Cmd: litCall("coproc", "foo"), Negated: true}, LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc ! foo"},
		langErr("1:8: `!` can only be used in full statements", LangZsh),
		langFile(&CoprocClause{Stmt: litStmt("!", "foo")}, LangBash),
		langFile(litCall("coproc", "!", "foo"), LangPOSIX|LangMirBSDKorn),
		flipConfirm(LangBash, "bash does not allow `!` after `coproc`"),
	),
	fileTest(
		[]string{"coproc declare ("},
		langErr("1:16: `declare` must be followed by names or assignments", LangBash),
		langErr("1:16: the `coproc` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		langErr("1:16: reached EOF without matching `(` with `)`", LangZsh),
	),
}

// fileTestsGlobs covers extended globs and zsh glob qualifiers.
var fileTestsGlobs = []fileTestCase{
	fileTest(
		[]string{`echo (foo|bar).baz`},
		langFile(call(litWord("echo"), word(lit("(foo|bar)"), lit(".baz"))), LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`ls (#i)*.mod`},
		langFile(call(litWord("ls"), word(lit("(#i)"), lit("*.mod"))), LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`echo (y(es|)|\()`},
		langFile(call(litWord("echo"), litWord(`(y(es|)|\()`)), LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ?(b)*(c)+(d)@(e)!(f)"},
		langFile(call(litWord("echo"), word(
			&ExtGlob{Op: GlobZeroOrOne, Pattern: lit("b")},
			&ExtGlob{Op: GlobZeroOrMore, Pattern: lit("c")},
			&ExtGlob{Op: GlobOneOrMore, Pattern: lit("d")},
			&ExtGlob{Op: GlobOne, Pattern: lit("e")},
			&ExtGlob{Op: GlobExcept, Pattern: lit("f")},
		)), LangBash|LangMirBSDKorn),
		langFile(call(litWord("echo"), word(
			lit("?"), lit("(b)"),
			lit("*"), lit("(c)"),
			lit("+"), lit("(d)"),
			lit("@"), lit("(e)"),
			lit("!"), lit("(f)"),
		)), LangZsh),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo function @(a)"},
		langFile(call(
			litWord("echo"),
			litWord("function"),
			word(&ExtGlob{Op: GlobOne, Pattern: lit("a")}),
		), LangBash|LangMirBSDKorn),
		langErr("1:15: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			litWord("function"),
			word(lit("@"), lit("(a)")),
		), LangZsh),
	),
	fileTest(
		[]string{"echo foo@(b*(c|d))bar"},
		langFile(call(litWord("echo"), word(
			lit("foo"),
			&ExtGlob{Op: GlobOne, Pattern: lit("b*(c|d)")},
			lit("bar"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:9: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(litWord("echo"), word(lit("foo@"), lit("(b*(c|d))"), lit("bar"))), LangZsh),
	),
	fileTest(
		[]string{`echo @(a\)b|c d)`},
		langFile(call(litWord("echo"), word(
			&ExtGlob{Op: GlobOne, Pattern: lit(`a\)b|c d`)},
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(litWord("echo"), word(lit("@"), lit(`(a\)b|c d)`))), LangZsh),
	),
	fileTest(
		[]string{`echo @(a$|b)`},
		langFile(call(litWord("echo"), word(
			&ExtGlob{Op: GlobOne, Pattern: lit(`a$|b`)},
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(litWord("echo"), word(lit("@"), lit("(a$|b)"))), LangZsh),
	),
	// Quotes and expansions in an extended glob are word parts,
	// with the rest of the extended glob as literal text around them.
	fileTest(
		[]string{`echo foo@($x|"b")bar`},
		langFile(call(litWord("echo"), word(
			lit("foo@("),
			litParamExp("x"),
			lit("|"),
			dblQuoted(lit("b")),
			lit(")bar"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:9: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(litWord("echo"), word(lit("foo@"), lit(`($x|"b")`), lit("bar"))), LangZsh),
	),
	fileTest(
		[]string{`echo @(")"|'(')`},
		langFile(call(litWord("echo"), word(
			lit("@("),
			dblQuoted(lit(")")),
			lit("|"),
			sglQuoted("("),
			lit(")"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:10: reached EOF without closing quote `\"`", LangZsh),
	),
	fileTest(
		[]string{`echo x@(a|$(echo b)|$((1)))y`},
		langFile(call(litWord("echo"), word(
			lit("x@(a|"),
			cmdSubst(litStmt("echo", "b")),
			lit("|"),
			arithmExp(litWord("1")),
			lit(")y"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:7: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(lit("x@"), lit("(a|$(echo b)|$((1)))"), lit("y")),
		), LangZsh),
	),
	fileTest(
		[]string{`echo @(@($x))`},
		langFile(call(litWord("echo"), word(
			lit("@(@("),
			litParamExp("x"),
			lit("))"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(litWord("echo"), word(lit("@"), lit("(@($x))"))), LangZsh),
	),
	fileTest(
		[]string{"echo $a@(b)$c?(d)$e*(f)$g+(h)$i!(j)$k"},
		langFile(call(litWord("echo"), word(
			litParamExp("a"),
			&ExtGlob{Op: GlobOne, Pattern: lit("b")},
			litParamExp("c"),
			&ExtGlob{Op: GlobZeroOrOne, Pattern: lit("d")},
			litParamExp("e"),
			&ExtGlob{Op: GlobZeroOrMore, Pattern: lit("f")},
			litParamExp("g"),
			&ExtGlob{Op: GlobOneOrMore, Pattern: lit("h")},
			litParamExp("i"),
			&ExtGlob{Op: GlobExcept, Pattern: lit("j")},
			litParamExp("k"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:8: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(
				litParamExp("a"),
				lit("@"),
				lit("(b)"),
				litParamExp("c"),
				lit("?"),
				lit("(d)"),
				litParamExp("e"),
				lit("*"),
				lit("(f)"),
				litParamExp("g"),
				lit("+"),
				lit("(h)"),
				litParamExp("i"),
				lit("!"),
				lit("(j)"),
				litParamExp("k"),
			),
		), LangZsh),
	),
	// Zsh glob qualifiers are parsed as part of the word.
	fileTest(
		[]string{"echo *(.)"},
		langFile(call(litWord("echo"), word(lit("*"), lit("(.)"))), LangZsh),
		langFile(call(
			litWord("echo"),
			word(&ExtGlob{Op: GlobZeroOrMore, Pattern: lit(".")}),
		), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo **(/)"},
		langFile(call(litWord("echo"), word(lit("**"), lit("(/)"))), LangZsh),
		langFile(call(
			litWord("echo"),
			word(lit("*"), &ExtGlob{Op: GlobZeroOrMore, Pattern: lit("/")}),
		), LangBash|LangMirBSDKorn),
		langErr("1:7: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo *.txt(@)"},
		langFile(call(litWord("echo"), word(lit("*.txt"), lit("(@)"))), LangZsh),
		langErr("1:11: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo *(om[1,5])"},
		langFile(call(litWord("echo"), word(lit("*"), lit("(om[1,5])"))), LangZsh),
		langFile(call(
			litWord("echo"),
			word(&ExtGlob{Op: GlobZeroOrMore, Pattern: lit("om[1,5]")}),
		), LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo /bin/sh(:t)"},
		langFile(call(litWord("echo"), word(lit("/bin/sh"), lit("(:t)"))), LangZsh),
		langErr("1:13: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	// Zsh glob qualifiers on words without glob metacharacters or slashes.
	fileTest(
		[]string{"echo .(:a)"},
		langFile(call(litWord("echo"), word(lit("."), lit("(:a)"))), LangZsh),
		langErr("1:7: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ~(:t)"},
		langFile(call(litWord("echo"), word(lit("~"), lit("(:t)"))), LangZsh),
		langErr("1:7: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`echo {go.mod,shfmt}(N*)`},
		langFile(call(litWord("echo"), word(lit("{go.mod,shfmt}"), lit("(N*)"))), LangZsh),
		langErr("1:20: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo $var(Nms-3)"},
		langFile(call(litWord("echo"), word(litParamExp("var"), lit("(Nms-3)"))), LangZsh),
		langErr("1:10: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo a(A) b(B)"},
		langFile(call(litWord("echo"), word(lit("a"), lit("(A)")), word(lit("b"), lit("(B)"))), LangZsh),
		langErr("1:7: a command can only contain words and redirects; encountered `(`", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	// Zsh numeric range globs.
	fileTest(
		[]string{"echo <->"},
		langFile(litCall("echo", "<->"), LangZsh),
		langErr("1:8: `>` must be followed by a word", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo <5-10>"},
		langFile(litCall("echo", "<5-10>"), LangZsh),
		langErr("1:11: `>` must be followed by a word", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo foo<->.txt"},
		langFile(litCall("echo", "foo<->.txt"), LangZsh),
		langFile(&Stmt{
			Cmd: litCall("echo", "foo"),
			Redirs: []*Redirect{
				{Op: RdrIn, Word: litWord("-")},
				{Op: RdrOut, Word: litWord(".txt")},
			},
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo <5->.*"},
		langFile(litCall("echo", "<5->.*"), LangZsh),
		langFile(&Stmt{
			Cmd: litCall("echo"),
			Redirs: []*Redirect{
				{Op: RdrIn, Word: litWord("5-")},
				{Op: RdrOut, Word: litWord(".*")},
			},
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// The read buffer ends right after `<1`.
		[]string{"echo " + strings.Repeat("a", bufSize-8) + " <1-5> x"},
		langFile(litCall("echo", strings.Repeat("a", bufSize-8), "<1-5>", "x"), LangZsh),
		langFile(&Stmt{
			Cmd: litCall(
				"echo",
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			),
			Redirs: []*Redirect{
				{Op: RdrIn, Word: litWord("1-5")},
				{Op: RdrOut, Word: litWord("x")},
			},
		}, LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo @("},
		langErr("1:6: reached EOF without matching `@(` with `)`", LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"echo @(a"},
		langErr("1:6: reached EOF without matching `@(` with `)`", LangBash|LangMirBSDKorn),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
	),
	fileTest(
		[]string{"echo @([abc)])"},
		langErr("1:14: a command can only contain words and redirects; encountered `)`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"echo !(a)"},
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(&ExtGlob{Op: GlobExcept, Pattern: lit("a")}),
		), LangBash|LangMirBSDKorn),
		langFile(call(litWord("echo"), word(lit("!"), lit("(a)"))), LangZsh),
	),
	fileTest(
		[]string{"echo $a@(b)"},
		langErr("1:8: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(litParamExp("a"), &ExtGlob{Op: GlobOne, Pattern: lit("b")}),
		), LangBash|LangMirBSDKorn),
		langFile(call(litWord("echo"), word(litParamExp("a"), lit("@"), lit("(b)"))), LangZsh),
	),
}

// fileTestsEncoding covers invalid UTF-8.
var fileTestsEncoding = []fileTestCase{
	fileTest(
		[]string{"echo \x80"},
		langErr("1:6: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"\necho \x80"},
		langErr("2:6: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"echo foo\x80bar"},
		langErr("1:9: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"echo foo\xc3"},
		langErr("1:9: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"#foo\xc3"},
		langErr("1:5: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"echo a\x80"},
		langErr("1:7: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"<<$\xc8\n$\xc8"},
		langErr("1:4: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"cat <<EOF\n\\\n\xff\nEOF"},
		langErr("3:1: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"cat <<EOF\nfoo\\\n\xff\nEOF"},
		langErr("3:1: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"echo \"\\\n\xff\""},
		langErr("2:1: invalid UTF-8 encoding"),
		flipConfirmBytes,
	),
	fileTest(
		[]string{"echo $((foo\x80bar"},
		langErr("1:12: invalid UTF-8 encoding"),
	),
	fileTest(
		[]string{"z=($\\\n#\\\n\\\n$#\x91\\\n"},
		langErr("4:3: invalid UTF-8 encoding", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"((foo\x80bar"},
		langErr("1:6: invalid UTF-8 encoding"),
	),
	fileTest(
		[]string{";\x80"},
		langErr("1:2: invalid UTF-8 encoding"),
		flipConfirm(LangZsh, "zsh allows empty commands"),
	),
	fileTest(
		[]string{"${a\x80"},
		langErr("1:4: invalid UTF-8 encoding"),
	),
	fileTest(
		[]string{"${a#\x80"},
		langErr("1:5: invalid UTF-8 encoding"),
	),
	fileTest(
		[]string{"${a-'\x80"},
		langErr("1:6: invalid UTF-8 encoding"),
	),
	fileTest(
		[]string{"echo $((a |\x80"},
		langErr("1:12: invalid UTF-8 encoding"),
	),
}

// fileTestsBats covers Bats test declarations.
var fileTestsBats = []fileTestCase{
	fileTest(
		[]string{"@test \"desc\" { body; }"},
		langFile(&TestDecl{
			Description: word(dblQuoted(lit("desc"))),
			Body:        stmt(block(litStmt("body"))),
		}, LangBats),
		langErr("1:22: `}` can only be used to close a block", LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"@test 'desc' {\n\tmultiple\n\tstatements\n}"},
		langFile(&TestDecl{
			Description: word(sglQuoted("desc")),
			Body:        stmt(block(litStmts("multiple", "statements")...)),
		}, LangBats),
		langErr("4:1: `}` can only be used to close a block", LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"@test"},
		langErr("1:1: `@test` must be followed by a description word", LangBats),
		langFile(litWord("@test"), LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"@test 'desc'"},
		langErr("1:1: `@test \"desc\"` must be followed by a statement", LangBats),
		langFile(call(litWord("@test"), word(sglQuoted("desc"))), LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
}

// these parse with comments
var fileTestsKeepComments = []fileTestCase{
	fileTest(
		[]string{"# foo\ncmd\n# bar"},
		langFile(&File{
			Stmts: []*Stmt{{
				Comments: []Comment{{Text: " foo"}},
				Cmd:      litCall("cmd"),
			}},
			Last: []Comment{{Text: " bar"}},
		}),
	),
	fileTest(
		[]string{
			"foo # bar",
			"foo \\\n# bar",
			"foo \\\n\t# bar\n",
			"foo \\\n\\\n# bar",
		},
		langFile(&File{
			Stmts: []*Stmt{{
				Comments: []Comment{{Text: " bar"}},
				Cmd:      litCall("foo"),
			}},
		}),
	),
	fileTest(
		[]string{"foo #\\\nbar"},
		langFile(&File{
			Stmts: []*Stmt{
				{
					Comments: []Comment{{Text: `\`}},
					Cmd:      litCall("foo"),
				},
				{
					Comments: []Comment{},
					Cmd:      litCall("bar"),
				},
			},
		}),
	),
	fileTest(
		[]string{
			"foo bar <<EOF # c\nbody\nEOF",
			"foo <<EOF bar # c\nbody\nEOF",
			"foo <<EOF \\\n\tbar \\\n\t# c\nbody\nEOF",
		},
		langFile(&File{
			Stmts: []*Stmt{{
				Comments: []Comment{{Text: " c"}},
				Cmd:      litCall("foo", "bar"),
				Redirs: []*Redirect{{
					Op:   Hdoc,
					Word: litWord("EOF"),
					Hdoc: litWord("body\n"),
				}},
			}},
		}),
	),
	fileTest(
		[]string{"foo &&\n\t# bar\n\tbaz", "foo &&\n# bar\nbaz"},
		langFile(&File{
			Stmts: []*Stmt{{
				Cmd: &BinaryCmd{
					Op: AndStmt,
					X:  litStmt("foo"),
					Y: &Stmt{
						Comments: []Comment{{Text: " bar"}},
						Cmd:      litCall("baz"),
					},
				},
			}},
		}),
	),
	fileTest(
		[]string{"foo # bar # baz"},
		langFile(&File{
			Stmts: []*Stmt{{
				Comments: []Comment{{Text: " bar # baz"}},
				Cmd:      litCall("foo"),
			}},
		}),
	),
	fileTest(
		[]string{"{ foo; } always { # c\n}", "{ foo; } always # c\n{}", "{ foo; } always # c\n{ }"},
		langFile(&TryClause{
			Try:    block(litStmt("foo")),
			Always: &Block{Last: []Comment{{Text: " c"}}},
		}, LangZsh),
	),
	fileTest(
		[]string{"{ foo; } always { # c\n\tbar\n}", "{ foo; } always # c\n{ bar; }"},
		langFile(&TryClause{
			Try: block(litStmt("foo")),
			Always: block(&Stmt{
				Comments: []Comment{{Text: " c"}},
				Cmd:      litCall("bar"),
			}),
		}, LangZsh),
	),
	fileTest(
		[]string{
			"$(\n\t# foo\n)",
			"`\n\t# foo\n`",
			"`# foo\n`",
		},
		langFile(&CmdSubst{
			Last: []Comment{{Text: " foo"}},
		}),
	),
	fileTest(
		[]string{
			"`# foo`",
			"` # foo`",
		},
		langFile(&CmdSubst{
			Last: []Comment{{Text: " foo"}},
		}),
	),
	fileTest(
		[]string{"if foo; then\n\t# bar\nfi"},
		langFile(&IfClause{
			Cond:     litStmts("foo"),
			ThenLast: []Comment{{Text: " bar"}},
			Last:     []Comment{},
		}, LangZsh),
	),
	fileTest(
		[]string{"if foo; then\n\tbar\nelif baz; then\n\t# c\nelse\n\t# d\nfi"},
		langFile(&IfClause{
			Cond: litStmts("foo"),
			Then: litStmts("bar"),
			Else: &IfClause{
				Cond:     litStmts("baz"),
				ThenLast: []Comment{{Text: " c"}},
				Else: &IfClause{
					ThenLast: []Comment{{Text: " d"}},
					Last:     []Comment{},
				},
				Last: []Comment{},
			},
		}, LangZsh),
	),
	fileTest(
		[]string{"while foo; do\n\t# bar\ndone"},
		langFile(&WhileClause{
			Cond:   litStmts("foo"),
			DoLast: []Comment{{Text: " bar"}},
		}, LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"for i; do\n\t# bar\ndone"},
		langFile(&ForClause{
			Loop:   &WordIter{Name: lit("i")},
			DoLast: []Comment{{Text: " bar"}},
		}, LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"{\n\t# foo\n}"},
		langFile(&Block{
			Last: []Comment{{Text: " foo"}},
		}, LangZsh|LangMirBSDKorn),
	),
	fileTest(
		[]string{"(\n\t# foo\n)"},
		langFile(&Subshell{
			Last: []Comment{{Text: " foo"}},
		}, LangZsh|LangMirBSDKorn),
	),
}

type sanityChecker struct {
	tb   testing.TB
	src  string
	file *File // nil if not checking a whole file
	lang LangVariant
}

// checkLoopBody checks the positions of a loop body according to its form.
func (c sanityChecker) checkLoopBody(node Node, braces, foreach, short bool, doPos, donePos, doneEnd Pos) {
	switch {
	case short:
		if braces || foreach || doPos.IsValid() || donePos.IsValid() || doneEnd.IsValid() {
			c.tb.Errorf("short %T has a closing word or valid DoPos, DonePos, or DoneEnd", node)
		}
	case braces:
		c.checkPos(node, doPos, "{")
		c.checkRsrv(node, donePos, doneEnd, "}")
	case foreach:
		if doPos.IsValid() {
			c.tb.Errorf("foreach %T has a valid DoPos", node)
		}
		c.checkRsrv(node, donePos, doneEnd, "end")
	default:
		c.checkPos(node, doPos, "do")
		c.checkRsrv(node, donePos, doneEnd, "done")
	}
}

// checkLineCol checks that the line and column of pos match its offset.
func (c sanityChecker) checkLineCol(node Node, pos Pos) {
	offs := int(pos.Offset())
	if !pos.IsValid() || offs > len(c.src) {
		return
	}
	before := c.src[:offs]
	line := uint(1 + strings.Count(before, "\n"))
	col := uint(offs - strings.LastIndexByte(before, '\n'))
	if pos.Line() != line || pos.Col() != col {
		c.tb.Errorf("Pos %s in %T at offset %d should be %d:%d in %q",
			pos, node, offs, line, col, c.src)
	}
}

func (c sanityChecker) checkPos(node Node, pos Pos, strs ...string) {
	if !pos.IsValid() {
		c.tb.Fatalf("invalid Pos in %T", node)
	}
	offs := pos.Offset()
	if offs > uint(len(c.src)) {
		c.tb.Errorf("Pos offset %d in %T is out of bounds in %q",
			offs, node, c.src)
		return
	}
	if len(strs) == 0 {
		return
	}
	if strings.Contains(c.src, "<<-") {
		// since the tab indentation in <<- heredoc bodies
		// aren't part of the final literals
		return
	}
	var gotErr string
	for i, want := range strs {
		got := c.src[offs:]
		if i == 0 {
			gotErr = got
		}
		got = normalizeSrc(got)
		if strings.HasPrefix(got, want) {
			return
		}
		// Hack to let "foobar" match the input "foo\\\nbar".
		got = strings.ReplaceAll(got, "\\\n", "")
		if strings.HasPrefix(got, want) {
			return
		}
	}
	c.tb.Errorf("Expected one of %q at %s in %q, found %q",
		strs, pos, c.src, gotErr)
}

// normalizeSrc drops the null bytes and carriage returns which the parser skips.
func normalizeSrc(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// checkRsrv checks that the source from pos to end is the reserved word str,
// ignoring escaped newlines.
func (c sanityChecker) checkRsrv(node Node, pos, end Pos, str string) {
	c.checkPos(node, pos)
	c.checkPos(node, end)
	if strings.Contains(c.src, "<<-") || pos.After(end) || end.Offset() > uint(len(c.src)) {
		return // see [sanityChecker.checkPos]
	}
	src := c.src[pos.Offset():end.Offset()]
	if got := strings.ReplaceAll(normalizeSrc(src), "\\\n", ""); got != str {
		c.tb.Errorf("Expected %q from %s to %s in %q, found %q",
			str, pos, end, c.src, src)
	}
}

func (c sanityChecker) visit(node Node) bool {
	if node == nil {
		return true
	}
	if f := c.file; f != nil {
		if !node.Pos().IsValid() && len(f.Stmts) > 0 {
			c.tb.Fatalf("Invalid Pos")
		}
	}
	if node.Pos().After(node.End()) {
		c.tb.Errorf("Found End() before Pos() in %T", node)
	}
	c.checkLineCol(node, node.Pos())
	c.checkLineCol(node, node.End())
	switch node := node.(type) {
	case *Comment:
		if f := c.file; f != nil {
			if f.Pos().After(node.Pos()) {
				c.tb.Fatalf("A Comment is before its File")
			}
			if node.End().After(f.End()) {
				c.tb.Fatalf("A Comment is after its File")
			}
		}
		c.checkPos(node, node.Hash, "#"+node.Text)
	case *Stmt:
		endOff := int(node.End().Offset())
		if endOff < len(c.src) {
			end := c.src[endOff]
			switch {
			case end == ' ', end == '\n', end == '\t', end == '\r':
				// ended by whitespace
			case regOps(rune(end)):
				// ended by end character
			case endOff > 0 && c.src[endOff-1] == ';':
				// ended by semicolon
			case endOff > 0 && c.src[endOff-1] == '&':
				// ended by & or |&
			case end == '\\' && c.src[endOff+1] == '`':
				// ended by an escaped backquote
			case strings.HasPrefix(c.src[endOff:], "\\\n"), strings.HasPrefix(c.src[endOff:], "\\\r\n"):
				// ended by an escaped newline
			case end == '}' && c.lang.in(LangZsh):
				// ended by a zsh closing brace, as in `{ foo}`
			default:
				c.tb.Errorf("Unexpected Stmt.End() %d %q in %q",
					endOff, end, c.src)
			}
		}
		if c.src[node.Position.Offset()] == '#' {
			c.tb.Errorf("Stmt.Pos() should not be a comment")
		}
		c.checkPos(node, node.Position)
		if node.Semicolon.IsValid() {
			c.checkPos(node, node.Semicolon, ";", "&", "|&")
		}
		for _, r := range node.Redirs {
			strs := []string{r.Op.String()}
			// Zsh supports alternate forms of redirect operators:
			// ! instead of |, and >& or >>& prefixes instead of &> and &>>.
			switch r.Op {
			case RdrClob:
				strs = append(strs, ">!")
			case AppClob:
				strs = append(strs, ">>!")
			case RdrAllClob:
				strs = append(strs, "&>!", ">&|", ">&!")
			case AppAll:
				strs = append(strs, ">>&")
			case AppAllClob:
				strs = append(strs, "&>>!", ">>&|", ">>&!")
			}
			c.checkPos(node, r.OpPos, strs...)
			if r.ClosePos.IsValid() {
				stop, _ := unquotedWordBytes(r.Word)
				c.checkPos(node, r.ClosePos, string(stop))
			}
		}
	case *Lit:
		pos, end := int(node.Pos().Offset()), int(node.End().Offset())
		want := pos + len(node.Value)
		val := node.Value
		posLine := node.Pos().Line()
		endLine := node.End().Line()
		// Trailing escaped newlines are not part of a literal,
		// unless its value keeps them, as in quoted heredocs.
		if pos <= end && end <= len(c.src) && !strings.HasSuffix(val, "\\\n") {
			if span := c.src[pos:end]; strings.HasSuffix(span, "\\\n") || strings.HasSuffix(span, "\\\r\n") {
				c.tb.Errorf("Lit %q ends with an escaped newline in %q", val, c.src)
			}
		}
		switch {
		case strings.Contains(c.src, "\\\n"), strings.Contains(c.src, "\\\r\n"):
		case !strings.Contains(node.Value, "\n") && posLine != endLine:
			c.tb.Errorf("Lit without newlines has Pos/End lines %d and %d",
				posLine, endLine)
		case strings.Contains(c.src, "`") && strings.Contains(c.src, "\\"):
			// removed backslashes inside backquote cmd substs
			val = ""
		case end < len(c.src) && (c.src[end] == '\n' || c.src[end] == '`'):
			// heredoc literals that end with the
			// stop word and a newline or closing backquote
		case end < len(c.src) && c.src[end] == ')' && strings.HasSuffix(node.Value, "\n"):
			// same as above, but with a closing parenthesis
		case end == len(c.src):
			// same as above, but with word and EOF
		case end != want:
			c.tb.Errorf("Unexpected Lit %q End() %d (wanted %d for pos %d) in %q",
				val, end, want, pos, c.src)
		}
		c.checkPos(node, node.ValuePos, val)
		c.checkPos(node, node.ValueEnd)
	case *Subshell:
		c.checkPos(node, node.Lparen, "(")
		c.checkPos(node, node.Rparen, ")")
	case *Block:
		c.checkPos(node, node.Lbrace, "{")
		c.checkPos(node, node.Rbrace, "}")
	case *TryClause:
		c.checkPos(node, node.AlwaysPos, "always")
	case *IfClause:
		if node.ThenPos.IsValid() {
			c.checkPos(node, node.Position, "if", "elif")
			c.checkPos(node, node.ThenPos, "then")
		} else {
			c.checkPos(node, node.Position, "else")
		}
		c.checkRsrv(node, node.FiPos, node.FiEnd, "fi")
	case *WhileClause:
		rsrv := "while"
		if node.Until {
			rsrv = "until"
		}
		c.checkPos(node, node.WhilePos, rsrv)
		c.checkLoopBody(node, node.Braces, false, node.Short, node.DoPos, node.DonePos, node.DoneEnd)
		// Zero out Braces and Short, to not duplicate all the test cases.
		node.Braces, node.Short = false, false
	case *ForClause:
		switch {
		case node.Select:
			c.checkPos(node, node.ForPos, "select")
		case node.Foreach:
			c.checkPos(node, node.ForPos, "foreach")
		default:
			c.checkPos(node, node.ForPos, "for")
		}
		c.checkLoopBody(node, node.Braces, node.Foreach, node.Short, node.DoPos, node.DonePos, node.DoneEnd)
		// Zero out Braces, Foreach, and Short, to not duplicate all the test cases.
		node.Braces, node.Foreach, node.Short = false, false, false
	case *RepeatClause:
		c.checkPos(node, node.RepeatPos, "repeat")
		c.checkLoopBody(node, node.Braces, false, node.Short, node.DoPos, node.DonePos, node.DoneEnd)
		// Zero out Braces and Short, to not duplicate all the test cases.
		node.Braces, node.Short = false, false
	case *WordIter:
		if node.InPos.IsValid() {
			c.checkPos(node, node.InPos, "in")
		}
		if node.Lparen.IsValid() {
			c.checkPos(node, node.Lparen, "(")
			c.checkPos(node, node.Rparen, ")")
		}
	case *CStyleLoop:
		c.checkPos(node, node.Lparen, "((")
		c.checkPos(node, node.Rparen, "))")
	case *SglQuoted:
		c.checkPos(node, posAddCol(node.End(), -1), "'")
		valuePos := posAddCol(node.Left, 1)
		if node.Dollar {
			valuePos = posAddCol(valuePos, 1)
		}
		val := node.Value
		if strings.Contains(c.src, "`") && strings.Contains(c.src, "\\") {
			// removed backslashes inside backquote cmd substs
			val = ""
		}
		c.checkPos(node, valuePos, val)
		if node.Dollar {
			c.checkPos(node, node.Left, "$'")
		} else {
			c.checkPos(node, node.Left, "'")
		}
		c.checkPos(node, node.Right, "'")
	case *DblQuoted:
		c.checkPos(node, posAddCol(node.End(), -1), `"`)
		if node.Dollar {
			c.checkPos(node, node.Left, `$"`)
		} else {
			c.checkPos(node, node.Left, `"`)
		}
		c.checkPos(node, node.Right, `"`)
	case *UnaryArithm:
		c.checkPos(node, node.OpPos, node.Op.String())
	case *UnaryTest:
		strs := []string{node.Op.String()}
		switch node.Op {
		case TsExists:
			strs = append(strs, "-a")
		case TsSmbLink:
			strs = append(strs, "-h")
		}
		c.checkPos(node, node.OpPos, strs...)
	case *BinaryCmd:
		c.checkPos(node, node.OpPos, node.Op.String())
	case *BinaryArithm:
		c.checkPos(node, node.OpPos, node.Op.String())
	case *BinaryTest:
		strs := []string{node.Op.String()}
		switch node.Op {
		case TsMatch:
			strs = append(strs, "=")
		}
		c.checkPos(node, node.OpPos, strs...)
	case *ParenArithm:
		c.checkPos(node, node.Lparen, "(")
		c.checkPos(node, node.Rparen, ")")
	case *FlagsArithm:
	case *CallArithm:
		c.checkPos(node, node.Lparen, "(")
		c.checkPos(node, node.Rparen, ")")
	case *ParenTest:
		c.checkPos(node, node.Lparen, "(")
		c.checkPos(node, node.Rparen, ")")
	case *FuncDecl:
		if node.RsrvWord {
			c.checkPos(node, node.Position, "function")
		} else {
			c.checkPos(node, node.Position)
		}
	case *ParamExp:
		if node.nakedIndex() {
			// Dollar is unset; Pos falls back to Param.
		} else {
			c.checkPos(node, node.Dollar, "$")
		}
		if !node.Short {
			c.checkPos(node, node.Rbrace, "}")
		} else if node.nakedIndex() {
			c.checkPos(node, posAddCol(node.End(), -1), "]")
		}
	case *ArithmExp:
		if node.Bracket {
			// deprecated $(( form
			c.checkPos(node, node.Left, "$[")
			c.checkPos(node, node.Right, "]")
		} else {
			c.checkPos(node, node.Left, "$((")
			c.checkPos(node, node.Right, "))")
		}
	case *ArithmCmd:
		c.checkPos(node, node.Left, "((")
		c.checkPos(node, node.Right, "))")
	case *CmdSubst:
		switch {
		case node.TempFile:
			c.checkPos(node, node.Left, "${ ", "${\t", "${\n")
			c.checkPos(node, node.Right, "}")
		case node.ReplyVar:
			c.checkPos(node, node.Left, "${|")
			c.checkPos(node, node.Right, "}")
		case node.Backquotes:
			c.checkPos(node, node.Left, "`", "\\`")
			c.checkPos(node, node.Right, "`", "\\`")
			// Zero out Backquotes, to not duplicate all the test
			// cases. The printer ignores the field anyway.
			node.Backquotes = false
		default:
			c.checkPos(node, node.Left, "$(")
			c.checkPos(node, node.Right, ")")
		}
	case *CaseClause:
		c.checkPos(node, node.Case, "case")
		if node.Braces {
			c.checkPos(node, node.In, "{")
			c.checkRsrv(node, node.Esac, node.EsacEnd, "}")
			// Zero out Braces, to not duplicate all the test cases.
			// The printer ignores the field anyway.
			node.Braces = false
		} else {
			c.checkPos(node, node.In, "in")
			c.checkRsrv(node, node.Esac, node.EsacEnd, "esac")
		}
	case *CaseItem:
		if node.Lparen.IsValid() {
			c.checkPos(node, node.Lparen, "(")
		}
		c.checkPos(node, node.Rparen, ")")
		if node.OpPos.IsValid() {
			c.checkPos(node, node.OpPos, node.Op.String(), "esac")
		}
	case *TestClause:
		c.checkPos(node, node.Left, "[[")
		c.checkRsrv(node, node.Right, node.RightEnd, "]]")
	case *TimeClause:
		c.checkPos(node, node.Time, "time")
		if node.DashDash.IsValid() {
			c.checkPos(node, node.DashDash, "--")
		}
	case *CoprocClause:
		c.checkPos(node, node.Coproc, "coproc")
	case *LetClause:
		c.checkPos(node, node.Let, "let")
	case *TestDecl:
		c.checkPos(node, node.Position, "@test")
	case *ArrayExpr:
		c.checkPos(node, node.Lparen, "(")
		c.checkPos(node, node.Rparen, ")")
	case *ExtGlob:
		c.checkPos(node, node.OpPos, node.Op.String())
		c.checkPos(node, posAddCol(node.End(), -1), ")")
	case *ProcSubst:
		c.checkPos(node, node.OpPos, node.Op.String())
		c.checkPos(node, node.Rparen, ")")
	}
	return true
}
