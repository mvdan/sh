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

func redirStmt(cmd Command, redirs ...*Redirect) *Stmt { return &Stmt{Cmd: cmd, Redirs: redirs} }
func redir(op RedirOperator, word *Word) *Redirect     { return &Redirect{Op: op, Word: word} }
func heredoc(op RedirOperator, word, body *Word) *Redirect {
	return &Redirect{Op: op, Word: word, Hdoc: body}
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

func binCmd(op BinCmdOperator, x, y *Stmt) *BinaryCmd { return &BinaryCmd{Op: op, X: x, Y: y} }
func binArithm(op BinAritOperator, x, y ArithmExpr) *BinaryArithm {
	return &BinaryArithm{Op: op, X: x, Y: y}
}
func testClause(x TestExpr) *TestClause { return &TestClause{X: x} }
func binTest(op BinTestOperator, x, y TestExpr) *BinaryTest {
	return &BinaryTest{Op: op, X: x, Y: y}
}

func paramExpOp(name string, op ParExpOperator, word *Word) *ParamExp {
	return &ParamExp{Param: lit(name), Exp: &Expansion{Op: op, Word: word}}
}
func paramExpIndex(name string, index ArithmExpr) *ParamExp {
	return &ParamExp{Param: lit(name), Index: index}
}

func assigns(as ...*Assign) *CallExpr { return &CallExpr{Assigns: as} }
func declClause(variant string, args ...*Assign) *DeclClause {
	return &DeclClause{Variant: lit(variant), Args: args}
}
func funcDecl(name string, body *Stmt) *FuncDecl {
	return &FuncDecl{Parens: true, Name: lit(name), Body: body}
}

func arrValues(words ...*Word) *ArrayExpr {
	ae := &ArrayExpr{}
	for _, w := range words {
		ae.Elems = append(ae.Elems, &ArrayElem{Value: w})
	}
	return ae
}

func fullProg(v any) *File {
	switch v := v.(type) {
	case *File:
		return v
	case []*Stmt:
		return &File{Stmts: v}
	case *Stmt:
		return &File{Stmts: []*Stmt{v}}
	case []Command:
		return &File{Stmts: stmts(v...)}
	case *Word:
		return fullProg(call(v))
	case WordPart:
		return fullProg(word(v))
	case Command:
		return fullProg(stmt(v))
	default:
		panic(reflect.TypeOf(v))
	}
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
		langFile(word(cmdSubst(litStmt("foo")), lit("#bar"))),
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
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: arrValues(
				word(litParamExp("foo"), lit("#bar")),
				litWord("b"),
			),
		}), LangBash|LangMirBSDKorn|LangZsh),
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
		langFile(dblQuoted(lit(`foo \" bar`))),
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
		langFile(litParamExp("10"), LangZsh),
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
		langFile(litParamExp("foobar")),
	),
	fileTest(
		[]string{"$foo\\bar"},
		langFile(word(litParamExp("foo"), lit("\\bar"))),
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
		langFile(paramExpOp("foo", DefaultUnset, litWord("bar"))),
	),
	fileTest(
		[]string{`${foo+}"bar"`},
		langFile(word(
			paramExpOp("foo", AlternateUnset, nil),
			dblQuoted(lit("bar")),
		)),
	),
	fileTest(
		[]string{`${foo:=<"bar"}`},
		langFile(paramExpOp("foo", AssignUnsetOrNull, word(lit("<"), dblQuoted(lit("bar"))))),
	),
	fileTest(
		[]string{
			"${foo:=b${c}$(d)}",
			"${foo:=b${c}`d`}",
		},
		langFile(paramExpOp("foo", AssignUnsetOrNull, word(
			lit("b"),
			&ParamExp{Param: lit("c")},
			cmdSubst(litStmt("d")),
		))),
	),
	fileTest(
		[]string{`${foo?"${bar}"}`},
		langFile(paramExpOp("foo", ErrorUnset, word(dblQuoted(
			&ParamExp{Param: lit("bar")},
		)))),
	),
	fileTest(
		[]string{`${foo:?bar1 bar2}`},
		langFile(paramExpOp("foo", ErrorUnsetOrNull, litWord("bar1 bar2"))),
	),
	fileTest(
		[]string{`${a:+b}${a:-b}${a=b}`},
		langFile(word(
			paramExpOp("a", AlternateUnsetOrNull, litWord("b")),
			paramExpOp("a", DefaultUnsetOrNull, litWord("b")),
			paramExpOp("a", AssignUnset, litWord("b")),
		)),
	),
	fileTest(
		[]string{`${3:-'$x'}`},
		langFile(paramExpOp("3", DefaultUnsetOrNull, word(sglQuoted("$x")))),
	),
	fileTest(
		[]string{`"${3:-'$x'}"`},
		langFile(dblQuoted(paramExpOp("3", DefaultUnsetOrNull, word(lit("'"), litParamExp("x"), lit("'"))))),
	),
	fileTest(
		[]string{`"${a:-'}'}"`},
		langFile(dblQuoted(paramExpOp("a", DefaultUnsetOrNull, litWord("'")), lit("'}"))),
	),
	fileTest(
		[]string{`"${a#'x'}"`},
		langFile(dblQuoted(paramExpOp("a", RemSmallPrefix, word(sglQuoted("x"))))),
	),
	fileTest(
		[]string{`"${a#$'x'}"`},
		langFile(dblQuoted(paramExpOp("a", RemSmallPrefix, word(sglDQuoted("x"))))),
	),
	fileTest(
		[]string{`"${a:-$'x'}"`},
		langFile(dblQuoted(paramExpOp("a", DefaultUnsetOrNull, word(sglDQuoted("x")))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(dblQuoted(paramExpOp("a", DefaultUnsetOrNull, word(lit("$"), lit("'x'")))), LangPOSIX),
	),
	fileTest(
		[]string{`${@:-$x}`},
		langFile(paramExpOp("@", DefaultUnsetOrNull, word(litParamExp("x")))),
	),
	fileTest(
		[]string{`${var#*'="'}`},
		langFile(paramExpOp("var", RemSmallPrefix, word(lit("*"), sglQuoted(`="`)))),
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
			paramExpOp("foo", RemSmallSuffix, litWord("bar")),
			paramExpOp("foo", RemLargeSuffix, litWord("bar*")),
		)),
	),
	fileTest(
		[]string{`${3#bar}${-##bar*}`},
		langFile(word(
			paramExpOp("3", RemSmallPrefix, litWord("bar")),
			paramExpOp("-", RemLargePrefix, litWord("bar*")),
		)),
	),
	fileTest(
		[]string{`${foo%?}`},
		langFile(paramExpOp("foo", RemSmallSuffix, litWord("?"))),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:#bar}"},
		langErr("2:11: ${name:#arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			assigns(litAssigns("foo=force_expansion")...),
			call(litWord("echo"), word(paramExpOp("foo", MatchEmpty, litWord("bar")))),
		), LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh ignores a colon before #, ##, %, and %%"),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:|bar}"},
		langErr("2:11: ${name:|arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			assigns(litAssigns("foo=force_expansion")...),
			call(litWord("echo"), word(paramExpOp("foo", ArrayExclude, litWord("bar")))),
		), LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion\necho ${foo:*bar}"},
		langErr("2:11: ${name:*arg} is a zsh feature; tried parsing as LANG"),
		langFile(stmts(
			assigns(litAssigns("foo=force_expansion")...),
			call(litWord("echo"), word(paramExpOp("foo", ArrayIntersect, litWord("bar")))),
		), LangZsh),
	),
	fileTest(
		[]string{`${foo[1]}`},
		langFile(paramExpIndex("foo", litWord("1")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[ 1 ]}`},
		printsAs(`${foo[1]}`),
		langFile(paramExpIndex("foo", litWord("1")), LangBash|LangMirBSDKorn),
		langFile(paramExpIndex("foo", litWord(" 1 ")), LangZsh),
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
		langFile(paramExpIndex("foo", binArithm(Comma, litWord("1"), litWord("3"))), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[1,3]}`},
		langFile(paramExpIndex("foo", litWord("1,3")), LangZsh),
	),
	fileTest(
		[]string{`${foo[ 1 , 3 ]}`},
		langFile(paramExpIndex("foo", litWord(" 1 , 3 ")), LangZsh),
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
		langFile(paramExpIndex("args", binArithm(Comma, litWord("cmd"), litWord("#"))), LangBash|LangMirBSDKorn),
		langFile(paramExpIndex("args", litWord("cmd,#")), LangZsh),
		langErr("1:7: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[1,-1]}`},
		langFile(paramExpIndex("foo", binArithm(Comma,
			litWord("1"),
			&UnaryArithm{
				Op: Minus,
				X:  litWord("1"),
			},
		)), LangBash|LangMirBSDKorn),
		langFile(paramExpIndex("foo", litWord("1,-1")), LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${@[-1]}`},
		langFile(paramExpIndex("@", litWord("-1")), LangZsh),
		langErr("1:4: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:4: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${*[-1]}`},
		langFile(paramExpIndex("*", litWord("-1")), LangZsh),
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
		langFile(paramExpIndex("signals", &FlagsArithm{
			Flags: lit("i"),
			X:     litWord("QUIT"),
		}), LangZsh),
		langErr("1:11: subscript flags are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:10: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${ZSH_VERSION[(s:.:w)2]}`},
		langFile(paramExpIndex("ZSH_VERSION", &FlagsArithm{
			Flags: lit("s:.:w"),
			X:     litWord("2"),
		}), LangZsh),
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
		langFile(paramExpIndex("array", &FlagsArithm{
			Flags: lit("i"),
		}), LangZsh),
		langFile(paramExpIndex("array", parenArit(litWord("i"))), LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${array[(i)--]}`},
		langFile(paramExpIndex("array", &FlagsArithm{
			Flags: lit("i"),
			X:     litWord("--"),
		}), LangZsh),
		langErr("1:12: `--` must follow a name", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangMirBSDKorn, "mksh only checks the subscript when expanding it"),
	),
	fileTest(
		[]string{`${array[(R)/*]}`},
		langFile(paramExpIndex("array", &FlagsArithm{
			Flags: lit("R"),
			X:     litWord("/*"),
		}), LangZsh),
		langErr("1:12: `/` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${array[(i)&]}`},
		langFile(paramExpIndex("array", &FlagsArithm{
			Flags: lit("i"),
			X:     litWord("&"),
		}), LangZsh),
		langErr("1:12: `&` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(r)ab,(r)cd]}`},
		langFile(paramExpIndex("foo", &FlagsArithm{
			Flags: lit("r"),
			X:     litWord("ab,(r)cd"),
		}), LangZsh),
		langErr("1:7: subscript flags are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(n:2:)4]}`},
		langFile(paramExpIndex("foo", &FlagsArithm{
			Flags: lit("n:2:"),
			X:     litWord("4"),
		}), LangZsh),
		langErr("1:7: reached `:` without matching `(` with `)`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(1+1)*2]}`},
		langFile(paramExpIndex("foo", litWord("(1+1)*2")), LangZsh),
		langFile(paramExpIndex("foo", binArithm(Mul,
			parenArit(binArithm(Add, litWord("1"), litWord("1"))),
			litWord("2"),
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(1+1)*$x]}`},
		langFile(paramExpIndex("foo", word(lit("(1+1)*"), litParamExp("x"))), LangZsh),
		langFile(paramExpIndex("foo", binArithm(Mul,
			parenArit(binArithm(Add, litWord("1"), litWord("1"))),
			word(litParamExp("x")),
		)), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"${foo[a\\\nb]}"},
		langFile(paramExpIndex("foo", word(lit("a"), lit("b"))), LangZsh),
		langFile(paramExpIndex("foo", litWord("ab")), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[(e)*]}`},
		langFile(paramExpIndex("foo", &FlagsArithm{
			Flags: lit("e"),
			X:     litWord("*"),
		}), LangZsh),
		langErr("1:10: `*` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[-1]}`},
		langFile(paramExpIndex("foo", &UnaryArithm{
			Op: Minus,
			X:  litWord("1"),
		}), LangBash|LangMirBSDKorn),
		langFile(paramExpIndex("foo", litWord("-1")), LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[i + 1]}`},
		langFile(paramExpIndex("foo", litWord("i + 1")), LangZsh),
		langFile(paramExpIndex("foo", binArithm(Add, litWord("i"), litWord("1"))), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[foo-bar]}`},
		langFile(paramExpIndex("foo", litWord("foo-bar")), LangZsh),
		langFile(paramExpIndex("foo", binArithm(Sub, litWord("foo"), litWord("bar"))), LangBash|LangMirBSDKorn),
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
		langFile(paramExpIndex("foo", litWord("foo:bar")), LangZsh),
		langErr("1:10: ternary operator missing `?` before `:`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[foo bar]}`},
		langFile(paramExpIndex("foo", litWord("foo bar")), LangZsh),
		langErr("1:11: not a valid arithmetic operator: `bar`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		// A period can be part of an associative array key.
		[]string{`${foo[a.b]}`},
		langFile(paramExpIndex("foo", litWord("a.b")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[.a]}`},
		langFile(paramExpIndex("foo", litWord(".a")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo[a.b]=1"},
		langFile(assigns(&Assign{
			Name:  lit("foo"),
			Index: litWord("a.b"),
			Value: litWord("1"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("foo[a.b]=1"), LangPOSIX),
	),
	fileTest(
		[]string{`${foo[x?y!z]}`},
		langFile(paramExpIndex("foo", litWord("x?y!z")), LangZsh),
		langErr("1:8: ternary operator missing `:` after `?`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[a\]b]}`},
		langFile(paramExpIndex("foo", litWord(`a\]b`)), LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[a[b]c]}`},
		langFile(paramExpIndex("foo", litWord("a[b]c")), LangZsh),
		langErr("1:11: not a valid arithmetic operator: `c`", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo["k"]}`},
		langFile(paramExpIndex("foo", litWord(`"k"`)), LangZsh),
		langFile(paramExpIndex("foo", word(dblQuoted(lit("k")))), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$k-1]}`},
		langFile(paramExpIndex("foo", word(litParamExp("k"), lit("-1"))), LangZsh),
		langFile(paramExpIndex("foo", binArithm(Sub, word(litParamExp("k")), litWord("1"))), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[${k}-1]}`},
		langFile(paramExpIndex("foo", word(&ParamExp{Param: lit("k")}, lit("-1"))), LangZsh),
		langFile(paramExpIndex("foo",
			binArithm(Sub, word(&ParamExp{Param: lit("k")}), litWord("1")),
		), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$(cmd)-x]}`},
		langFile(paramExpIndex("foo", word(cmdSubst(litStmt("cmd")), lit("-x"))), LangZsh),
		langFile(paramExpIndex("foo",
			binArithm(Sub, word(cmdSubst(litStmt("cmd"))), litWord("x")),
		), LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$bar[1]]}`},
		langFile(paramExpIndex("foo", word(&ParamExp{
			Short: true,
			Param: lit("bar"),
			Index: litWord("1"),
		})), LangZsh),
		langErr("1:11: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[@]}`},
		langFile(paramExpIndex("foo", litWord("@")), LangBash|LangMirBSDKorn|LangZsh),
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
		langFile(paramExpIndex("foo", litWord("bar")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[$bar]}`},
		langFile(paramExpIndex("foo", word(litParamExp("bar"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo[${bar}]}`},
		langFile(paramExpIndex("foo", word(&ParamExp{Param: lit("bar")})), LangBash|LangMirBSDKorn|LangZsh),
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
				Offset: binArithm(Add, &UnaryArithm{Op: Plus, X: litWord("2")}, litWord("3")),
			},
		}, LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: slicing is a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`${foo:a?1:2:3}`},
		langFile(&ParamExp{
			Param: lit("foo"),
			Slice: &Slice{
				Offset: binArithm(TernQuest,
					litWord("a"),
					binArithm(TernColon, litWord("1"), litWord("2")),
				),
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
			word(paramExpOp("a", UpperFirst, litWord("b"))),
			word(paramExpOp("a", UpperAll, litWord("b"))),
			word(paramExpOp("a", LowerFirst, litWord("b"))),
			word(paramExpOp("a", LowerAll, litWord("b"))),
		), LangBash),
		langErr("1:4: this expansion operator is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{`${a@E} ${b@a} ${@@Q} ${!ref@P}`},
		langFile(call(
			word(paramExpOp("a", OtherParamOps, litWord("E"))),
			word(paramExpOp("b", OtherParamOps, litWord("a"))),
			word(paramExpOp("@", OtherParamOps, litWord("Q"))),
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
			word(paramExpOp("a", OtherParamOps, litWord("K"))),
			word(paramExpOp("b", OtherParamOps, litWord("k"))),
		), LangBash),
		langErr("1:4: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langErr("1:5: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`${a@Q} ${b@#}`},
		langFile(call(
			word(paramExpOp("a", OtherParamOps, litWord("Q"))),
			word(paramExpOp("b", OtherParamOps, litWord("#"))),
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
		langFile(&ParamExp{Length: true, Param: lit("?")}),
	),
	fileTest(
		[]string{`${#-foo} ${#?bar}`},
		langFile(call(
			word(paramExpOp("#", DefaultUnset, litWord("foo"))),
			word(paramExpOp("#", ErrorUnset, litWord("bar"))),
		)),
		langErr("1:5: `-` cannot be followed by a word", LangZsh),
	),
	fileTest(
		[]string{`${#-:-x} ${#?/0/ab} $#-x $#?x`},
		langFile(call(
			word(paramExpOp("#", DefaultUnset, litWord(":-x"))),
			word(paramExpOp("#", ErrorUnset, litWord("/0/ab"))),
			word(litParamExp("#"), lit("-x")),
			word(litParamExp("#"), lit("?x")),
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
			word(paramExpOp("#", RemSmallPrefix, litWord("x"))),
			word(paramExpOp("#", RemLargePrefix, nil)),
			word(paramExpOp("#", RemSmallPrefix, litWord("-"))),
		)),
	),
	// `$!` with an operator, as POSIX has no `${!name}`;
	// bash reads `${!#}` as `${!foo}`, and rejects `${!?x}` and `${!#x}`.
	fileTest(
		[]string{`${!-x} ${!-}`},
		langFile(call(
			word(paramExpOp("!", DefaultUnset, litWord("x"))),
			word(paramExpOp("!", DefaultUnset, nil)),
		)),
	),
	fileTest(
		[]string{`${!?x} ${!#x}`},
		langErr("1:5: `?` cannot be followed by a word", LangBash),
		langFile(call(
			word(paramExpOp("!", ErrorUnset, litWord("x"))),
			word(paramExpOp("!", RemSmallPrefix, litWord("x"))),
		), LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{`${!#}`},
		langFile(&ParamExp{Excl: true, Param: lit("#")}, LangBash),
		langFile(paramExpOp("!", RemSmallPrefix, nil), LangPOSIX|LangMirBSDKorn|LangZsh),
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
		langFile(call(litWord("echo"), word(paramExpIndex("a", word(dblQuoted(lit("x y")))))), LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(paramExpIndex("a", litWord(`"x y"`))),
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
			NestedParam: paramExpOp("foo", RemSmallPrefix, litWord("head")),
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
			word(paramExpIndex("@", litWord("@"))),
			word(paramExpIndex("@", litWord("*"))),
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
			word(paramExpIndex("*", litWord("@"))),
			word(paramExpIndex("*", litWord("*"))),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${#[x]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(paramExpIndex("#", litWord("x"))),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${$[0]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(paramExpIndex("$", litWord("0"))),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${?[@]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(paramExpIndex("?", litWord("@"))),
		), LangZsh),
	),
	fileTest(
		[]string{"echo ${2[@]}"},
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
		langErr("1:9: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(call(
			litWord("echo"),
			word(paramExpIndex("2", litWord("@"))),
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
			word(paramExpIndex("foo", litWord("1 2"))),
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
			word(paramExpOp("foo", LowerFirst, litWord("bar"))),
		), LangBash),
	),
	fileTest(
		[]string{"echo ${foo@Q}"},
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("Q"))),
		), LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo ${foo@a}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("a"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@u}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("u"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@A}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("A"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@E}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("E"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@K}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("K"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@k}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("k"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@L}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("L"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@P}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("P"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"echo ${foo@U}"},
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
		langFile(call(
			litWord("echo"),
			word(paramExpOp("foo", OtherParamOps, litWord("U"))),
		), LangBash),
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"foo=force_expansion; echo ${foo@#}"},
		langErr("1:33: this expansion operator is a mksh feature; tried parsing as LANG", LangBash),
		langErr("1:32: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		printsAs("foo=force_expansion\necho ${foo@#}"),
		langFile(stmts(
			assigns(litAssigns("foo=force_expansion")...),
			call(
				litWord("echo"),
				word(paramExpOp("foo", OtherParamOps, litWord("#"))),
			),
		), LangMirBSDKorn),
	),
}

// fileTestsSubstitutions covers command and process substitutions.
var fileTestsSubstitutions = []fileTestCase{
	fileTest(
		[]string{"$(<foo)", "`<foo`"},
		langFile(cmdSubst(redirStmt(nil, redir(RdrIn, litWord("foo"))))),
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
		langFile(redirStmt(litCall("foo"), redir(RdrIn, word(&ProcSubst{
			Op:    CmdIn,
			Stmts: litStmts("foo"),
		}))), LangBash|LangZsh),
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
		langFile(dblQuoted(cmdSubst(stmt(call(
			litWord("echo"),
			word(dblQuoted(lit("foobar"))),
		))))),
	),
	fileTest(
		[]string{
			`"$(echo '"')"`,
			"\"`echo '\\\"'`\"",
		},
		langFile(dblQuoted(cmdSubst(stmt(call(
			litWord("echo"),
			word(sglQuoted(`"`)),
		))))),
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
			stmt(binCmd(Pipe, stmt(subshell(litStmt("a"))), litStmt("b"))),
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
			stmt(binCmd(Pipe, litStmt("foo"), litStmt("bar"))),
		)),
	),
	fileTest(
		[]string{"$(foo | >f)", "`foo | >f`"},
		langFile(cmdSubst(
			stmt(binCmd(Pipe, litStmt("foo"), redirStmt(nil, redir(RdrOut, litWord("f"))))),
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
		langFile(subshell(stmt(binCmd(OrStmt, stmt(subshell(litStmt("foo"))), stmt(subshell(litStmt("bar"))))))),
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
		langFile(arithmCmd(binArithm(Eql, litWord("a"), litWord("2"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a", "==", "2")))), LangPOSIX),
	),
	fileTest(
		[]string{
			"((a + (b)))", "(( a + ( b ) ))",
			"((a + (b" + strings.Repeat(" ", 2*bufSize) + ")))",
		},
		langFile(arithmCmd(binArithm(Add, litWord("a"), parenArit(litWord("b")))), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{"(((a) + b))", "(( (a) + b ))"},
		langFile(arithmCmd(binArithm(Add, parenArit(litWord("a")), litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErrAny(LangPOSIX),
	),
	fileTest(
		[]string{
			"(($(date -u) > DATE))",
			"((`date -u` > DATE))",
		},
		langFile(arithmCmd(binArithm(Gtr, word(cmdSubst(litStmt("date", "-u"))), litWord("DATE"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(redirStmt(call(word(cmdSubst(litStmt("date", "-u")))),
			redir(RdrOut, litWord("DATE")),
		)))), LangPOSIX),
	),
	fileTest(
		[]string{": $((0x$foo == 10))"},
		langFile(call(
			litWord(":"),
			word(arithmExp(binArithm(Eql, word(lit("0x"), litParamExp("foo")), litWord("10")))),
		)),
	),
	fileTest(
		[]string{"((# 1 + 2))", "(( # 1 + 2 ))"},
		langFile(&ArithmCmd{
			X:        binArithm(Add, litWord("1"), litWord("2")),
			Unsigned: true,
		}, LangMirBSDKorn),
		langErr("1:1: unsigned expressions are a mksh feature; tried parsing as LANG", LangBash|LangZsh),
		langErr("1:2: `(` must be followed by a statement list", LangPOSIX),
	),
	fileTest(
		[]string{"$((# 1 + 2))", "$(( # 1 + 2 ))"},
		langFile(&ArithmExp{
			X:        binArithm(Add, litWord("1"), litWord("2")),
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
		langFile(arithmCmd(binArithm(Gtr, litWord("1.2"), litWord("0.3"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(redirStmt(litCall("1.2"), redir(RdrOut, litWord("0.3")))))), LangPOSIX),
	),
	fileTest(
		[]string{"$((.5 + 1))"},
		langFile(arithmExp(binArithm(Add, litWord(".5"), litWord("1")))),
	),
	fileTest(
		[]string{"$(($x.5 + 1))"},
		langFile(arithmExp(binArithm(Add, word(litParamExp("x"), lit(".5")), litWord("1")))),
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
		langFile(arithmExp(binArithm(Mul,
			&CallArithm{
				Name: lit("atan"),
				Args: []ArithmExpr{litWord("1.0"), litWord("x")},
			},
			litWord("4"),
		)), LangZsh),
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
				binArithm(Assgn,
					litWord("a"),
					&CallArithm{
						Name: lit("g"),
						Args: []ArithmExpr{litWord("1")},
					},
				),
				parenArit(binArithm(Comma, litWord("b"), litWord("c"))),
			},
		}), LangZsh),
		langErr("1:5: math function calls are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"${a[abs(-2)]}"},
		langFile(paramExpIndex("a", litWord("abs(-2)")), LangZsh),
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
		langFile(cmdSubst(stmt(binCmd(Pipe, stmt(subshell(litStmt("a"))), litStmt("b"))))),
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
			Index: binArithm(Sub, litWord("foo"), litWord("bar")),
		})), LangBash|LangMirBSDKorn),
		langFile(subshell(stmt(subshell(litStmt("foo[foo-bar]")))), LangPOSIX),
	),
	fileTest(
		[]string{"$((1))"},
		langFile(arithmExp(litWord("1"))),
	),
	fileTest(
		[]string{"$((1 + 3))", "$((1+3))"},
		langFile(arithmExp(binArithm(Add, litWord("1"), litWord("3")))),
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
		langFile(dblQuoted(arithmExpBr(binArithm(Add, litWord("1"), litWord("3")))), LangBash),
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
		langFile(arithmExp(word(paramExpOp("a", DefaultUnsetOrNull, litWord("1")))), LangBash|LangMirBSDKorn|LangZsh|LangPOSIX),
	),
	fileTest(
		[]string{"$((5 * 2 - 1))", "$((5*2-1))"},
		langFile(arithmExp(binArithm(Sub, binArithm(Mul, litWord("5"), litWord("2")), litWord("1")))),
	),
	fileTest(
		[]string{"$((i | 13))"},
		langFile(arithmExp(binArithm(Or, litWord("i"), litWord("13")))),
	),
	fileTest(
		[]string{
			"$(((a) + ((b))))",
			"$((\n(a) + \n(\n(b)\n)\n))",
		},
		langFile(arithmExp(binArithm(Add, parenArit(litWord("a")), parenArit(parenArit(litWord("b")))))),
	),
	fileTest(
		[]string{
			"$((3 % 7))",
			"$((3\n% 7))",
			"$((3\\\n % 7))",
			"$((3\\\r\n % 7))",
		},
		langFile(arithmExp(binArithm(Rem, litWord("3"), litWord("7")))),
	),
	fileTest(
		[]string{`"$((1 / 3))"`},
		langFile(dblQuoted(arithmExp(binArithm(Quo, litWord("1"), litWord("3"))))),
	),
	fileTest(
		[]string{"$((2 ** 10))"},
		langFile(arithmExp(binArithm(Pow, litWord("2"), litWord("10")))),
	),
	fileTest(
		[]string{`$(((1) ^ 3))`},
		langFile(arithmExp(binArithm(Xor, parenArit(litWord("1")), litWord("3")))),
	),
	fileTest(
		[]string{`$((1 >> (3 << 2)))`},
		langFile(arithmExp(binArithm(Shr,
			litWord("1"),
			parenArit(binArithm(Shl, litWord("3"), litWord("2"))),
		))),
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
		langFile(arithmExp(binArithm(Lss, litWord("1"), litWord("3")))),
	),
	fileTest(
		[]string{`$((i = 2))`, `$((i=2))`},
		langFile(arithmExp(binArithm(Assgn, litWord("i"), litWord("2")))),
	),
	fileTest(
		[]string{`((a[i] = 4))`},
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: litWord("i"),
			}),
			litWord("4"),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a[i]", "=", "4")))), LangPOSIX),
	),
	fileTest(
		[]string{`((a[i]=4))`},
		printsAs("((a[i] = 4))"),
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{Short: true, Param: lit("a"), Index: litWord("i")}),
			litWord("4"),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(stmt(subshell(litStmt("a[i]=4")))), LangPOSIX),
	),
	fileTest(
		[]string{"$((a += 2, b -= 3))"},
		langFile(arithmExp(binArithm(Comma,
			binArithm(AddAssgn, litWord("a"), litWord("2")),
			binArithm(SubAssgn, litWord("b"), litWord("3")),
		))),
	),
	fileTest(
		[]string{"$((a >>= 2, b <<= 3))"},
		langFile(arithmExp(binArithm(Comma,
			binArithm(ShrAssgn, litWord("a"), litWord("2")),
			binArithm(ShlAssgn, litWord("b"), litWord("3")),
		))),
	),
	fileTest(
		[]string{"$((a ^^ 2))"},
		langFile(arithmExp(binArithm(XorBool, litWord("a"), litWord("2"))), LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a ^^= 2, b **= 3))"},
		langFile(arithmExp(binArithm(Comma,
			binArithm(XorBoolAssgn, litWord("a"), litWord("2")),
			binArithm(PowAssgn, litWord("b"), litWord("3")),
		)), LangZsh),
		langErr("1:6: `^^` must be followed by an expression", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a &&= 2, b ||= 3))"},
		langFile(arithmExp(binArithm(Comma,
			binArithm(AndBoolAssgn, litWord("a"), litWord("2")),
			binArithm(OrBoolAssgn, litWord("b"), litWord("3")),
		)), LangZsh),
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$((a == b && c > d))"},
		langFile(arithmExp(binArithm(AndArit,
			binArithm(Eql, litWord("a"), litWord("b")),
			binArithm(Gtr, litWord("c"), litWord("d")),
		))),
	),
	fileTest(
		[]string{"$((a != b))"},
		langFile(arithmExp(binArithm(Neq, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((a &= b))"},
		langFile(arithmExp(binArithm(AndAssgn, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((a |= b))"},
		langFile(arithmExp(binArithm(OrAssgn, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((a %= b))"},
		langFile(arithmExp(binArithm(RemAssgn, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((a /= b))", "$((a/=b))"},
		langFile(arithmExp(binArithm(QuoAssgn, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((a ^= b))"},
		langFile(arithmExp(binArithm(XorAssgn, litWord("a"), litWord("b")))),
	),
	fileTest(
		[]string{"$((i *= 3))"},
		langFile(arithmExp(binArithm(MulAssgn, litWord("i"), litWord("3")))),
	),
	fileTest(
		[]string{"$((2 >= 10))"},
		langFile(arithmExp(binArithm(Geq, litWord("2"), litWord("10")))),
	),
	fileTest(
		[]string{"$((foo ? b1 : b2))"},
		langFile(arithmExp(binArithm(TernQuest,
			litWord("foo"),
			binArithm(TernColon, litWord("b1"), litWord("b2")),
		))),
	),
	fileTest(
		[]string{`$((a <= (1 || 2)))`},
		langFile(arithmExp(binArithm(Leq,
			litWord("a"),
			parenArit(binArithm(OrArit, litWord("1"), litWord("2"))),
		))),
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
		langFile(redirStmt(letClause(&UnaryArithm{Op: Inc, X: litWord("i")}),
			redir(RdrOut, litWord("/dev/null")),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(redirStmt(litCall("let", "++i"), redir(RdrOut, litWord("/dev/null"))), LangPOSIX),
	),
	// let arguments are regular words, so unquoted shell metacharacters end them.
	fileTest(
		[]string{"let a|b"},
		printsAs("let a | b"),
		langFile(binCmd(Pipe, stmt(letClause(litWord("a"))), litStmt("b")), LangBash|LangMirBSDKorn|LangZsh),
		langFile(binCmd(Pipe, litStmt("let", "a"), litStmt("b")), LangPOSIX),
	),
	fileTest(
		[]string{"let a&&b||c"},
		printsAs("let a && b || c"),
		langFile(binCmd(OrStmt,
			stmt(binCmd(AndStmt, stmt(letClause(litWord("a"))), litStmt("b"))),
			litStmt("c"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(binCmd(OrStmt,
			stmt(binCmd(AndStmt, litStmt("let", "a"), litStmt("b"))),
			litStmt("c"),
		), LangPOSIX),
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
		langFile(redirStmt(letClause(litWord("a")),
			redir(RdrOut, litWord("b")),
			redir(RdrIn, litWord("c")),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(redirStmt(litCall("let", "a"),
			redir(RdrOut, litWord("b")),
			redir(RdrIn, litWord("c")),
		), LangPOSIX),
	),
	// A word before a redirect operator can be its file descriptor.
	fileTest(
		[]string{"let a=1 2>f"},
		langFile(redirStmt(letClause(binArithm(Assgn, litWord("a"), litWord("1"))),
			&Redirect{Op: RdrOut, N: lit("2"), Word: litWord("f")},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(redirStmt(litCall("let", "a=1"),
			&Redirect{Op: RdrOut, N: lit("2"), Word: litWord("f")},
		), LangPOSIX),
	),
	fileTest(
		[]string{"let a=1 {fd}>f"},
		langFile(redirStmt(letClause(binArithm(Assgn, litWord("a"), litWord("1"))),
			&Redirect{Op: RdrOut, N: lit("{fd}"), Word: litWord("f")},
		), LangBash|LangZsh),
		langErr("1:9: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn|LangPOSIX),
	),
	// A '#' starting a let argument begins a comment.
	fileTest(
		[]string{"let x=1 # one", "let x=1 #one\n"},
		langFile(letClause(binArithm(Assgn, litWord("x"), litWord("1"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("let", "x=1"), LangPOSIX),
	),
	fileTest(
		[]string{"let x=16#ff #one\nfoo"},
		langFile(stmts(
			letClause(binArithm(Assgn, litWord("x"), litWord("16#ff"))),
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
			binArithm(Assgn,
				litWord("a"),
				parenArit(binArithm(Add, litWord("1"), litWord("2"))),
			),
			binArithm(Assgn, litWord("b"), binArithm(Add, litWord("3"), litWord("4"))),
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
			binArithm(Assgn, litWord("a"), word(cmdSubst(litStmt("echo", "3")))),
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(lit("a="), cmdSubst(litStmt("echo", "3")))), LangPOSIX),
	),
	fileTest(
		[]string{
			"$(let a=1+$(echo 3))",
			"`let a=1+\\`echo 3\\``",
		},
		langFile(cmdSubst(stmt(letClause(binArithm(Assgn,
			litWord("a"),
			binArithm(Add, litWord("1"), word(cmdSubst(litStmt("echo", "3")))),
		)))), LangBash|LangMirBSDKorn|LangZsh),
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
			assigns(&Assign{
				Name:  lit("foo"),
				Array: arrValues(litWord("bar")),
			}),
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
		langFile(arithmExp(binArithm(Add,
			litWord("a"),
			word(dblQuoted(
				lit("b + "),
				litParamExp("c"),
			)),
		))),
	),
	fileTest(
		[]string{`let 'i++'`},
		langFile(letClause(word(sglQuoted("i++"))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(call(litWord("let"), word(sglQuoted("i++"))), LangPOSIX),
	),
	fileTest(
		[]string{`((a["x y"] = b))`},
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: word(dblQuoted(lit("x y"))),
			}),
			litWord("b"),
		)), LangBash|LangMirBSDKorn),
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: litWord(`"x y"`),
			}),
			litWord("b"),
		)), LangZsh),
		langFile(subshell(stmt(subshell(stmt(call(
			word(lit("a["), dblQuoted(lit("x y")), lit("]")),
			litWord("="),
			litWord("b"),
		))))), LangPOSIX),
	),
	fileTest(
		[]string{`((a["x y"]=b))`},
		printsAs(`((a["x y"] = b))`),
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{
				Short: true,
				Param: lit("a"),
				Index: word(dblQuoted(lit("x y"))),
			}),
			litWord("b"),
		)), LangBash|LangMirBSDKorn),
		langFile(arithmCmd(binArithm(Assgn,
			word(&ParamExp{Short: true, Param: lit("a"), Index: litWord(`"x y"`)}),
			litWord("b"),
		)), LangZsh),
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
		langFile(assigns(
			&Assign{Name: lit("a"), Value: litWord("b")},
			&Assign{Name: lit("foo"), Value: word(litParamExp("bar"))},
			&Assign{Name: lit("foo"), Value: word(lit("start"), litParamExp("bar"))},
		)),
	),
	fileTest(
		[]string{"a=\"\nbar\""},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Value: word(dblQuoted(lit("\nbar"))),
		})),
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
		langFile(assigns(litAssigns("a=b=c")...)),
	),
	fileTest(
		[]string{"à=b foo"},
		langFile(litStmt("à=b", "foo")),
	),
	fileTest(
		[]string{"a=b\nc=d", "a=b; c=d"},
		langFile([]Command{
			assigns(litAssigns("a=b")...),
			assigns(litAssigns("c=d")...),
		}),
	),
	fileTest(
		[]string{"eval a=b foo"},
		langFile(litStmt("eval", "a=b", "foo")),
	),
	fileTest(
		[]string{"a+=1"},
		langFile(assigns(&Assign{
			Append: true,
			Name:   lit("a"),
			Value:  litWord("1"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("a+=1"), LangPOSIX),
	),
}

// fileTestsArrays covers arrays and assignments to their elements.
var fileTestsArrays = []fileTestCase{
	fileTest(
		[]string{"foo=([)"},
		langFile(assigns(&Assign{
			Name:  lit("foo"),
			Array: arrValues(litWord("[")),
		}), LangMirBSDKorn),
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
			binCmd(AndStmt,
				litStmt("a"),
				stmt(assigns(&Assign{
					Name:  lit("b"),
					Array: arrValues(litWord("c")),
				})),
			),
			litCall("d"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:8: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"b+=(2 3)"},
		langFile(assigns(&Assign{
			Append: true,
			Name:   lit("b"),
			Array:  arrValues(litWords("2", "3")...),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"a[1]=(b c)"},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: litWord("1"),
			Array: arrValues(litWords("b", "c")...),
		}), LangZsh),
		langErr("1:5: arrays cannot be nested", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	fileTest(
		[]string{"a[2]=b c[3]= d[x]+=e"},
		langFile(assigns(
			&Assign{
				Name:  lit("a"),
				Index: litWord("2"),
				Value: litWord("b"),
			},
			&Assign{
				Name:  lit("c"),
				Index: litWord("3"),
			},
			&Assign{
				Name:   lit("d"),
				Index:  litWord("x"),
				Append: true,
				Value:  litWord("e"),
			},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("a[2]=b", "c[3]=", "d[x]+=e"), LangPOSIX),
	),
	fileTest(
		[]string{"a[foo-bar]=b"},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: litWord("foo-bar"),
			Value: litWord("b"),
		}), LangZsh),
		langFile(litStmt("a[foo-bar]=b"), LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: binArithm(Sub, litWord("foo"), litWord("bar")),
			Value: litWord("b"),
		}), LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"typeset -A a=([foo-bar]=b)"},
		langFile(declClause("typeset", &Assign{Naked: true, Value: litWord("-A")}, &Assign{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{{
				Index: litWord("foo-bar"),
				Value: litWord("b"),
			}}},
		}), LangZsh),
		langFile(declClause("typeset", &Assign{Naked: true, Value: litWord("-A")}, &Assign{
			Name: lit("a"),
			Array: &ArrayExpr{
				Elems: []*ArrayElem{
					{
						Index: binArithm(Sub, litWord("foo"), litWord("bar")),
						Value: litWord("b"),
					},
				},
			},
		}), LangBash),
		langErr("1:14: the `typeset` builtin is a bash feature; tried parsing as LANG", LangPOSIX),
		langFile(declClause("typeset",
			&Assign{Naked: true, Value: litWord("-A")},
			&Assign{Name: lit("a"), Array: arrValues(litWord("[foo-bar]=b"))},
		), LangMirBSDKorn),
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
		langFile(assigns(
			&Assign{Name: lit("a"), Index: litWord("b"), Value: litWord("c")},
			&Assign{Name: lit("d"), Index: litWord("e"), Append: true, Value: litWord("f")},
		), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litCall("a[b]=c", "d[e]+=f"), LangPOSIX),
	),
	fileTest(
		// The lookahead for '=' after the index reaches the end of the read buffer.
		[]string{"a[" + strings.Repeat("1", bufSize-1) + "]+=x"},
		langFile(assigns(&Assign{
			Name:   lit("a"),
			Index:  litWord(strings.Repeat("1", bufSize-1)),
			Append: true,
			Value:  litWord("x"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("a[111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111111]+=x"), LangPOSIX),
	),
	fileTest(
		[]string{"a[b] +=c"},
		langFile(litCall("a[b]", "+=c")),
	),
	fileTest(
		[]string{"arr[0,1]=x"},
		langFile(assigns(&Assign{
			Name:  lit("arr"),
			Index: litWord("0,1"),
			Value: litWord("x"),
		}), LangZsh),
		langFile(lit("arr[0,1]=x"), LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("arr"),
			Index: binArithm(Comma, litWord("0"), litWord("1")),
			Value: litWord("x"),
		}), LangBash|LangMirBSDKorn),
	),
	fileTest(
		[]string{"b[i]+=2"},
		langFile(assigns(&Assign{
			Append: true,
			Name:   lit("b"),
			Index:  litWord("i"),
			Value:  litWord("2"),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litWord("b[i]+=2"), LangPOSIX),
	),
	fileTest(
		[]string{"b[ i ]+=2"},
		printsAs("b[i]+=2"),
		langFile(assigns(&Assign{
			Append: true,
			Name:   lit("b"),
			Index:  litWord("i"),
			Value:  litWord("2"),
		}), LangBash|LangMirBSDKorn),
		langFile(litCall("b[", "i", "]+=2"), LangPOSIX),
		langFile(assigns(&Assign{
			Append: true,
			Name:   lit("b"),
			Index:  litWord(" i "),
			Value:  litWord("2"),
		}), LangZsh),
	),
	fileTest(
		[]string{`a[$"x y"]=b`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: word(dblDQuoted(lit("x y"))),
			Value: litWord("b"),
		}), LangBash|LangMirBSDKorn),
		langFile(word(lit("a["), lit("$"), dblQuoted(lit("x y")), lit("]=b")), LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: word(lit("$"), lit(`"x y"`)),
			Value: litWord("b"),
		}), LangZsh),
	),
	fileTest(
		[]string{`a[ $"x y" ]=b`},
		printsAs(`a[$"x y"]=b`),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: word(dblDQuoted(lit("x y"))),
			Value: litWord("b"),
		}), LangBash|LangMirBSDKorn),
		langFile(call(
			litWord("a["),
			word(lit("$"), dblQuoted(lit("x y"))),
			litWord("]=b"),
		), LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: word(lit(" "), lit("$"), lit(`"x y" `)),
			Value: litWord("b"),
		}), LangZsh),
	),
	fileTest(
		[]string{`a=(["x y"]=b)`},
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{{
				Index: word(dblQuoted(lit("x y"))),
				Value: litWord("b"),
			}}},
		}), LangBash),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(lit("["), dblQuoted(lit("x y")), lit("]=b"))),
		}), LangMirBSDKorn),
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{
				Elems: []*ArrayElem{{Index: litWord(`"x y"`), Value: litWord("b")}},
			},
		}), LangZsh),
		flipConfirm(LangZsh, "zsh requires numeric subscripts unless the array is associative"),
	),
	fileTest(
		[]string{`a=( [ "x y" ]=b)`},
		printsAs(`a=(["x y"]=b)`),
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{
				Elems: []*ArrayElem{
					{Index: word(dblQuoted(lit("x y"))), Value: litWord("b")},
				},
			},
		}), LangBash),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWord("["), word(dblQuoted(lit("x y"))), litWord("]=b")),
		}), LangMirBSDKorn),
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{
				Elems: []*ArrayElem{{Index: litWord(` "x y" `), Value: litWord("b")}},
			},
		}), LangZsh),
	),
	fileTest(
		[]string{
			"a=([x]= [y]=)",
			"a=(\n[x]=\n[y]=\n)",
		},
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("x")},
				{Index: litWord("y")},
			}},
		}), LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWord("[x]="), litWord("[y]=")),
		}), LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh requires numeric subscripts unless the array is associative"),
	),
	// A space after the `=` ends the element with an empty value.
	fileTest(
		[]string{"a=([1]= y)"},
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("1")},
				{Value: litWord("y")},
			}},
		}), LangBash|LangZsh),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWords("[1]=", "y")...),
		}), LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"a=([1] =y)"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWords("[1]", "=y")...),
		}), LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "without \"=\", the element is a glob word"),
	),
	fileTest(
		[]string{"a=([1]+=y)"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWord("[1]+=y")),
		}), LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangBash|LangZsh, "TODO: support appending to array elements"),
	),
	fileTest(
		[]string{`a=(foo[0-9])`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWord("foo[0-9]")),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=("foo"[0-9])`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(dblQuoted(lit("foo")), lit("[0-9]"))),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// Only the `=` right after an element's subscript is an operator.
	fileTest(
		[]string{`a=(-D$k=v)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(lit("-D"), litParamExp("k"), lit("=v"))),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=("k"=v)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(dblQuoted(lit("k")), lit("=v"))),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=(x = y)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWords("x", "=", "y")...),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=(=v x ==w)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(litWords("=v", "x", "==w")...),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=([x]==v [y]=$k=w)`},
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: &ArrayExpr{Elems: []*ArrayElem{
				{Index: litWord("x"), Value: litWord("=v")},
				{Index: litWord("y"), Value: word(litParamExp("k"), lit("=w"))},
			}},
		}), LangBash|LangZsh),
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: arrValues(
				litWord("[x]==v"),
				word(lit("[y]="), litParamExp("k"), lit("=w")),
			),
		}), LangMirBSDKorn),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=($x[1]=v)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(litParamExp("x"), lit("[1]=v"))),
		}), LangBash|LangMirBSDKorn),
		langFile(assigns(&Assign{
			Name: lit("a"),
			Array: arrValues(word(
				&ParamExp{Short: true, Param: lit("x"), Index: litWord("1")},
				lit("=v"),
			)),
		}), LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`a=($[1]=v)`},
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(lit("$"), lit("[1]=v"))),
		}), LangMirBSDKorn|LangZsh),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Array: arrValues(word(arithmExpBr(litWord("1")), lit("=v"))),
		}), LangBash),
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
		langFile(word(lit("a["), dblQuoted(lit("=")), lit("]"), litParamExp("b")), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[=]$b` as a command"),
	),
	fileTest(
		[]string{`a["+="]$b`},
		langErr("1:1: `a[b]` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		langFile(word(lit("a["), dblQuoted(lit("+=")), lit("]"), litParamExp("b")), LangPOSIX),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "the shells run `a[+=]$b` as a command"),
	),
	fileTest(
		[]string{"a[$i=]$b"},
		langErr("1:5: `=` must follow a name", LangBash|LangMirBSDKorn),
		langErr("1:1: `a[b]` must be followed by `=`", LangZsh),
		langFile(word(lit("a["), litParamExp("i"), lit("=]"), litParamExp("b")), LangPOSIX),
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
		langFile(assigns(&Assign{Name: lit("a"), Array: arrValues(litWord("["))}), LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh treats an unmatched `[` as a literal"),
	),
	fileTest(
		[]string{"a=([i)"},
		langErr("1:4: reached `)` without matching `[` with `]`", LangBash),
		langErr("1:4: reached EOF without matching `[` with `]`", LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(assigns(&Assign{Name: lit("a"), Array: arrValues(litWord("[i"))}), LangMirBSDKorn),
	),
	fileTest(
		[]string{"a=([i])"},
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		langErr("1:3: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langFile(assigns(&Assign{Name: lit("a"), Array: arrValues(litWord("[i]"))}), LangMirBSDKorn),
		flipConfirm(LangBash|LangZsh, "without \"=\", the element is a glob word"),
	),
	fileTest(
		[]string{"a[i]=(y)"},
		langErr("1:5: arrays cannot be nested", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
		langFile(assigns(&Assign{
			Name:  lit("a"),
			Index: litWord("i"),
			Array: arrValues(litWord("y")),
		}), LangZsh),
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
		langFile(assigns(&Assign{Name: lit("foo"), Array: arrValues(litWord("1"), litWord("2"))}), LangBash|LangMirBSDKorn|LangZsh),
	),
}

// fileTestsDeclarations covers declaration builtins such as `declare` and `local`.
var fileTestsDeclarations = []fileTestCase{
	fileTest(
		[]string{"declare -f func"},
		langFile(declClause("declare",
			&Assign{Naked: true, Value: litWord("-f")},
			&Assign{Naked: true, Name: lit("func")},
		), LangBash|LangZsh),
		langFile(litStmt("declare", "-f", "func"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"(local bar)"},
		langFile(subshell(stmt(declClause("local", litAssigns("bar")...))), LangBash|LangMirBSDKorn|LangZsh),
		langFile(subshell(litStmt("local", "bar")), LangPOSIX),
	),
	fileTest(
		[]string{"local {a,b}_c=1"},
		langFile(declClause("local", &Assign{Naked: true, Value: litWord("{a,b}_c=1")}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("local", "{a,b}_c=1"), LangPOSIX),
	),
	fileTest(
		[]string{"typeset"},
		langFile(declClause("typeset"), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("typeset"), LangPOSIX),
	),
	fileTest(
		[]string{"export bar"},
		langFile(declClause("export", litAssigns("bar")...), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("export", "bar"), LangPOSIX),
	),
	fileTest(
		[]string{"readonly -n"},
		langFile(declClause("readonly", &Assign{Naked: true, Value: litWord("-n")}), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("readonly", "-n"), LangPOSIX),
	),
	fileTest(
		[]string{"nameref bar="},
		langFile(declClause("nameref", litAssigns("bar=")...), LangBash|LangMirBSDKorn|LangZsh),
		langFile(litStmt("nameref", "bar="), LangPOSIX),
	),
	fileTest(
		[]string{"declare -a +n -b$o foo=bar"},
		langFile(declClause("declare",
			&Assign{Naked: true, Value: litWord("-a")},
			&Assign{Naked: true, Value: litWord("+n")},
			&Assign{Naked: true, Value: word(lit("-b"), litParamExp("o"))},
			&Assign{Name: lit("foo"), Value: litWord("bar")},
		), LangBash|LangZsh),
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
		langFile(declClause("declare", &Assign{Naked: true, Value: litWord("-a")}, &Assign{
			Name: lit("foo"),
			Array: arrValues(
				litWord("b1"),
				word(cmdSubst(litStmt("b2"))),
			),
		}), LangBash|LangZsh),
		langErr("1:16: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"local -a foo=(b1)"},
		langFile(declClause("local", &Assign{Naked: true, Value: litWord("-a")}, &Assign{
			Name:  lit("foo"),
			Array: arrValues(litWord("b1")),
		}), LangBash|LangMirBSDKorn|LangZsh),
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
		langFile(declClause("declare", &Assign{Naked: true, Value: litWord("-A")}, &Assign{
			Name: lit("foo"),
			Array: &ArrayExpr{Elems: []*ArrayElem{{
				Index: litWord("a"),
				Value: litWord("b"),
			}}},
		}), LangBash|LangZsh),
		langErr("1:16: the `declare` builtin is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare foo[a]="},
		langFile(declClause("declare", &Assign{
			Name:  lit("foo"),
			Index: litWord("a"),
		}), LangBash|LangZsh),
		langFile(litCall("declare", "foo[a]="), LangPOSIX),
		langFile(call(litWord("declare"), word(lit("foo"), lit("[a]="))), LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare foo[*]"},
		langFile(declClause("declare", &Assign{
			Name:  lit("foo"),
			Index: litWord("*"),
			Naked: true,
		}), LangBash|LangZsh),
		langFile(litCall("declare", "foo[*]"), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{`declare foo["x y"]`},
		langFile(declClause("declare", &Assign{
			Name:  lit("foo"),
			Index: word(dblQuoted(lit("x y"))),
			Naked: true,
		}), LangBash),
		langFile(call(
			litWord("declare"),
			word(lit("foo["), dblQuoted(lit("x y")), lit("]")),
		), LangPOSIX),
		langFile(call(
			litWord("declare"),
			word(lit("foo"), lit("["), dblQuoted(lit("x y")), lit("]")),
		), LangMirBSDKorn),
		langFile(declClause("declare",
			&Assign{Naked: true, Name: lit("foo"), Index: litWord(`"x y"`)},
		), LangZsh),
	),
	fileTest(
		[]string{`declare foo['x y']`},
		langFile(declClause("declare", &Assign{
			Name:  lit("foo"),
			Index: word(sglQuoted("x y")),
			Naked: true,
		}), LangBash),
		langFile(call(
			litWord("declare"),
			word(lit("foo["), sglQuoted("x y"), lit("]")),
		), LangPOSIX),
		langFile(call(
			litWord("declare"),
			word(lit("foo"), lit("["), sglQuoted("x y"), lit("]")),
		), LangMirBSDKorn),
		langFile(declClause("declare",
			&Assign{Naked: true, Name: lit("foo"), Index: litWord("'x y'")},
		), LangZsh),
	),
	fileTest(
		[]string{"declare -f $func >/dev/null"},
		langFile(redirStmt(
			declClause("declare", &Assign{Naked: true, Value: litWord("-f")}, &Assign{
				Naked: true,
				Value: word(litParamExp("func")),
			}),
			redir(RdrOut, litWord("/dev/null")),
		), LangBash|LangZsh),
		langFile(redirStmt(call(litWord("declare"), litWord("-f"), word(litParamExp("func"))),
			redir(RdrOut, litWord("/dev/null")),
		), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"declare a\n{ x; }"},
		langFile(stmts(
			declClause("declare", litAssigns("a")...),
			block(litStmt("x")),
		), LangBash|LangZsh),
		langFile(stmts(litCall("declare", "a"), block(litStmt("x"))), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"local a=$(b[c]) d[e]"},
		langFile(declClause("local",
			&Assign{Name: lit("a"), Value: word(cmdSubst(litStmt("b[c]")))},
			&Assign{Naked: true, Name: lit("d"), Index: litWord("e")},
		), LangBash|LangMirBSDKorn|LangZsh),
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
		langFile(declClause("declare",
			&Assign{Naked: true, Value: word(lit("{x,y}="), lit("(1 2)"))},
		), LangZsh),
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
		langFile(redirStmt(litCall("foo"),
			redir(RdrOut, litWord("a")),
			redir(AppOut, litWord("b")),
			redir(RdrIn, litWord("c")),
		)),
	),
	fileTest(
		[]string{
			"foo bar >a",
			"foo >a bar",
		},
		langFile(redirStmt(litCall("foo", "bar"), redir(RdrOut, litWord("a")))),
	),
	fileTest(
		[]string{`>a >\b`},
		langFile(redirStmt(nil, redir(RdrOut, litWord("a")), redir(RdrOut, litWord(`\b`)))),
	),
	fileTest(
		[]string{">a\n>b", ">a; >b"},
		langFile([]*Stmt{
			redirStmt(nil, redir(RdrOut, litWord("a"))),
			redirStmt(nil, redir(RdrOut, litWord("b"))),
		}),
	),
	fileTest(
		[]string{"foo1\nfoo2 >r2", "foo1; >r2 foo2"},
		langFile([]*Stmt{
			litStmt("foo1"),
			redirStmt(litCall("foo2"), redir(RdrOut, litWord("r2"))),
		}),
	),
	fileTest(
		[]string{"foo >bar$(etc)", "foo >b\\\nar`etc`"},
		langFile(redirStmt(litCall("foo"), redir(RdrOut, word(
			lit("bar"),
			cmdSubst(litStmt("etc")),
		)))),
	),
	fileTest(
		[]string{
			"a=b c=d foo >x <y",
			"a=b c=d >x <y foo",
			">x a=b c=d <y foo",
			">x <y a=b c=d foo",
			"a=b >x c=d foo <y",
		},
		langFile(redirStmt(
			&CallExpr{
				Assigns: litAssigns("a=b", "c=d"),
				Args:    litWords("foo"),
			},
			redir(RdrOut, litWord("x")),
			redir(RdrIn, litWord("y")),
		)),
	),
	fileTest(
		[]string{"foo >&2 <&0 2>file 345>file <>f2"},
		langFile(redirStmt(litCall("foo"),
			redir(DplOut, litWord("2")),
			redir(DplIn, litWord("0")),
			&Redirect{Op: RdrOut, N: lit("2"), Word: litWord("file")},
			&Redirect{Op: RdrOut, N: lit("345"), Word: litWord("file")},
			redir(RdrInOut, litWord("f2")),
		)),
	),
	fileTest(
		[]string{
			"foo bar >file",
			"foo bar>file",
		},
		langFile(redirStmt(litCall("foo", "bar"), redir(RdrOut, litWord("file")))),
	),
	fileTest(
		[]string{"true &>a"},
		langFile(redirStmt(litCall("true"), redir(RdrAll, litWord("a"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: `&>` redirects are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangPOSIX, "POSIX shells tend to parse &> as & > hence it runs as two commands"),
	),
	fileTest(
		[]string{"true &>>b"},
		langFile(redirStmt(litCall("true"), redir(AppAll, litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:6: `&>>` redirects are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		flipConfirm(LangPOSIX, "POSIX shells tend to parse &> as & > hence it runs as two commands"),
	),
	fileTest(
		[]string{"foo 2>file bar", "2>file foo bar"},
		langFile(redirStmt(litCall("foo", "bar"),
			&Redirect{Op: RdrOut, N: lit("2"), Word: litWord("file")},
		)),
	),
	fileTest(
		[]string{"a >f1\nb >f2", "a >f1; b >f2"},
		langFile([]*Stmt{
			redirStmt(litCall("a"), redir(RdrOut, litWord("f1"))),
			redirStmt(litCall("b"), redir(RdrOut, litWord("f2"))),
		}),
	),
	fileTest(
		[]string{"foo >|bar"},
		langFile(redirStmt(litCall("foo"), redir(RdrClob, litWord("bar")))),
	),
	fileTest(
		[]string{"foo >>|a &>|b &>>|c"},
		langErr("1:5: `>>|` redirects are a zsh feature; tried parsing as LANG"),
		langFile(redirStmt(litCall("foo"),
			redir(AppClob, litWord("a")),
			redir(RdrAllClob, litWord("b")),
			redir(AppAllClob, litWord("c")),
		), LangZsh),
	),
	fileTest(
		[]string{"foo >|a >>|b &>|c &>>|d"},
		langFile(redirStmt(litCall("foo"),
			redir(RdrClob, litWord("a")),
			redir(AppClob, litWord("b")),
			redir(RdrAllClob, litWord("c")),
			redir(AppAllClob, litWord("d")),
		), LangZsh),
		langErr("1:9: `>>|` redirects are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo >!a >>!b &>!c &>>!d"},
		printsAs("foo >|a >>|b &>|c &>>|d"),
		langFile(redirStmt(litCall("foo"),
			redir(RdrClob, litWord("a")),
			redir(AppClob, litWord("b")),
			redir(RdrAllClob, litWord("c")),
			redir(AppAllClob, litWord("d")),
		), LangZsh),
		langFile(redirStmt(litCall("foo"),
			redir(RdrOut, litWord("!a")),
			redir(AppOut, litWord("!b")),
			redir(RdrAll, litWord("!c")),
			redir(AppAll, litWord("!d")),
		), LangBash|LangMirBSDKorn),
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
		langFile(redirStmt(litCall("foo"),
			redir(RdrAllClob, litWord("a")),
			redir(AppAll, litWord("c")),
			redir(AppAllClob, litWord("d")),
		), LangZsh),
		langErrAny(LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{
			"foo <<<input",
			"foo <<< input",
		},
		langFile(redirStmt(litCall("foo"), redir(WordHdoc, litWord("input"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:5: herestrings are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			`foo <<<"spaced input"`,
			`foo <<< "spaced input"`,
		},
		langFile(redirStmt(litCall("foo"), redir(WordHdoc, word(dblQuoted(lit("spaced input"))))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:5: herestrings are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo {fd}<f"},
		langFile(redirStmt(litCall("foo"),
			&Redirect{Op: RdrIn, N: lit("{fd}"), Word: litWord("f")},
		), LangBash|LangZsh),
		langErr("1:5: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	// Only bash allows an array element as the fd variable. See issue #719.
	fileTest(
		[]string{"foo {fds[3]}<f"},
		langFile(redirStmt(litCall("foo"),
			&Redirect{Op: RdrIn, N: lit("{fds[3]}"), Word: litWord("f")},
		), LangBash),
		langErr("1:5: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		langFile(redirStmt(litCall("foo", "{fds[3]}"), redir(RdrIn, litWord("f"))), LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh treats `{fds[3]}` as an argument; we are stricter so that users do not expect it to work"),
	),
	fileTest(
		[]string{"if foo; then bar; fi >/dev/null"},
		langFile(redirStmt(
			&IfClause{
				Cond: litStmts("foo"),
				Then: litStmts("bar"),
			},
			redir(RdrOut, litWord("/dev/null")),
		), LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">/dev/null if foo; then bar; fi"},
		printsAs("if foo; then bar; fi >/dev/null"),
		langFile(redirStmt(&IfClause{Cond: litStmts("foo"), Then: litStmts("bar")},
			redir(RdrOut, litWord("/dev/null")),
		), LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"foo >f | bar"},
		langFile(binCmd(Pipe,
			redirStmt(litCall("foo"), redir(RdrOut, litWord("f"))),
			litStmt("bar"),
		)),
	),
	fileTest(
		[]string{"(foo) >f | bar"},
		langFile(binCmd(Pipe,
			redirStmt(subshell(litStmt("foo")), redir(RdrOut, litWord("f"))),
			litStmt("bar"),
		)),
	),
	fileTest(
		[]string{"foo | >f"},
		langFile(binCmd(Pipe, litStmt("foo"), redirStmt(nil, redir(RdrOut, litWord("f"))))),
	),
	fileTest(
		// <2-3 is a redirect, not a numeric range glob (no closing >).
		[]string{"echo <2-3"},
		langFile(redirStmt(litCall("echo"), redir(RdrIn, litWord("2-3"))), LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">f export a=b"},
		printsAs("export a=b >f"),
		langFile(redirStmt(declClause("export", litAssigns("a=b")...),
			redir(RdrOut, litWord("f")),
		), LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		flipConfirm(LangBash|LangMirBSDKorn, "a builtin may follow a redirect"),
		langFile(redirStmt(litCall("export", "a=b"), redir(RdrOut, litWord("f"))), LangPOSIX),
	),
	fileTest(
		[]string{">f let i++"},
		printsAs("let i++ >f"),
		langFile(redirStmt(letClause(&UnaryArithm{Op: Inc, Post: true, X: litWord("i")}),
			redir(RdrOut, litWord("f")),
		), LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		flipConfirm(LangBash|LangMirBSDKorn, "a builtin may follow a redirect"),
		langFile(redirStmt(litCall("let", "i++"), redir(RdrOut, litWord("f"))), LangPOSIX),
	),
	fileTest(
		[]string{">f { foo; }"},
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		printsAs("{ foo; } >f"),
		langFile(redirStmt(block(litStmt("foo")), redir(RdrOut, litWord("f"))), LangZsh),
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
		langFile(redirStmt(litCall("echo"),
			&Redirect{Op: RdrOut, N: lit("{var}"), Word: litWord("foo")},
		), LangBash|LangZsh),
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
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))),
	),
	fileTest(
		[]string{"foo <<EOF\n\nbar\nEOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("\nbar\n")))),
	),
	fileTest(
		[]string{"foo <<EOF\nbar\n\nEOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n\n")))),
	),
	fileTest(
		[]string{"foo <<EOF\n1\n2\n3\nEOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("1\n2\n3\n")))),
	),
	fileTest(
		[]string{"foo <<ÉOF\nbar\nÉOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("ÉOF"), litWord("bar\n")))),
	),
	fileTest(
		[]string{"foo <<ÉOF\nÉOF"},
		langFile(redirStmt(litCall("foo"), redir(Hdoc, litWord("ÉOF")))),
	),
	fileTest(
		[]string{"foo <<'ÉOF'\nbar\nÉOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, word(sglQuoted("ÉOF")), litWord("bar\n")))),
	),
	fileTest(
		[]string{"a <<EOF\nfoo$bar\nEOF"},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), word(
			lit("foo"),
			litParamExp("bar"),
			lit("\n"),
		)))),
	),
	fileTest(
		[]string{"a <<EOF\n\"$bar\"\nEOF"},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), word(
			lit(`"`),
			litParamExp("bar"),
			lit("\"\n"),
		)))),
	),
	fileTest(
		[]string{"a <<EOF\n$''$bar\nEOF"},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), word(
			lit("$"),
			lit("''"),
			litParamExp("bar"),
			lit("\n"),
		))), LangBash|LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{
			"a <<EOF\n$(b)\nc\nEOF",
			"a <<EOF\n`b`\nc\nEOF",
		},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), word(
			cmdSubst(litStmt("b")),
			lit("\nc\n"),
		)))),
	),
	fileTest(
		[]string{
			"a <<EOF\nfoo$(bar)baz\nEOF",
			"a <<EOF\nfoo`bar`baz\nEOF",
		},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), word(
			lit("foo"),
			cmdSubst(litStmt("bar")),
			lit("baz\n"),
		)))),
	),
	fileTest(
		[]string{"a <<EOF\n\\${\nEOF"},
		langFile(redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), litWord("\\${\n")))),
	),
	fileTest(
		[]string{
			"{\n\tfoo <<EOF\nbar\nEOF\n}",
			"{ foo <<EOF\nbar\nEOF\n}",
		},
		langFile(block(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n"))))),
	),
	fileTest(
		[]string{
			"$(\n\tfoo <<EOF\nbar\nEOF\n)",
			"$(foo <<EOF\nbar\nEOF\n)",
			"`\nfoo <<EOF\nbar\nEOF\n`",
			"`foo <<EOF\nbar\nEOF`",
		},
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n"))))),
	),
	fileTest(
		[]string{
			"foo <<EOF\nbar\nEOF$(oops)\nEOF",
			"foo <<EOF\nbar\nEOF`oops`\nEOF",
		},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), word(
			lit("bar\nEOF"),
			cmdSubst(litStmt("oops")),
			lit("\n"),
		)))),
	),
	fileTest(
		[]string{
			"foo <<EOF\nbar\nNOTEOF$(oops)\nEOF",
			"foo <<EOF\nbar\nNOTEOF`oops`\nEOF",
		},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), word(
			lit("bar\nNOTEOF"),
			cmdSubst(litStmt("oops")),
			lit("\n"),
		)))),
	),
	fileTest(
		[]string{
			"$(\n\tfoo <<'EOF'\nbar\nEOF\n)",
			"$(foo <<'EOF'\nbar\nEOF\n)",
			"`\nfoo <<'EOF'\nbar\nEOF\n`",
			"`foo <<'EOF'\nbar\nEOF`",
		},
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar\n"))))),
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\nEOF`oops`\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar\nEOF`oops`\n")),
		)),
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\nNOTEOF`oops`\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar\nNOTEOF`oops`\n")),
		)),
	),
	fileTest(
		[]string{"foo <<EOF >f\nbar\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, litWord("EOF"), litWord("bar\n")),
			redir(RdrOut, litWord("f")),
		)),
	),
	fileTest(
		[]string{"foo <<EOF && {\nbar\nEOF\n\tetc\n}"},
		langFile(binCmd(AndStmt,
			redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n"))),
			stmt(block(litStmt("etc"))),
		)),
	),
	fileTest(
		[]string{"foo <<EOF && (\nbar\nEOF\n\tetc\n)"},
		langFile(binCmd(AndStmt,
			redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n"))),
			stmt(subshell(litStmt("etc"))),
		)),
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
		langFile(redirStmt(call(word(cmdSubst(litStmt("foo")))),
			heredoc(Hdoc, litWord("EOF"), litWord("bar\n")),
		), LangBash|LangMirBSDKorn|LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{
			"$(\n\tfoo\n) <<EOF\nbar\nEOF",
			"`\n\tfoo\n` <<EOF\nbar\nEOF",
			"<<EOF `\n\tfoo\n`\nbar\nEOF",
		},
		langFile(redirStmt(call(word(cmdSubst(litStmt("foo")))),
			heredoc(Hdoc, litWord("EOF"), litWord("bar\n")),
		)),
	),
	fileTest(
		[]string{
			"$((foo)) <<EOF\nbar\nEOF",
			"<<EOF $((\n\tfoo\n))\nbar\nEOF",
		},
		langFile(redirStmt(call(word(arithmExp(litWord("foo")))),
			heredoc(Hdoc, litWord("EOF"), litWord("bar\n")),
		)),
	),
	// The closing line's leading tabs are not part of the body.
	fileTest(
		[]string{"if true; then\n\tfoo <<-EOF\n\t\tbar\n\tEOF\nfi"},
		langFile(&IfClause{
			Cond: litStmts("true"),
			Then: []*Stmt{redirStmt(litCall("foo"),
				heredoc(DashHdoc, litWord("EOF"), litWord("\t\tbar\n")),
			)},
		}),
	),
	fileTest(
		[]string{"if true; then\n\tfoo <<-EOF\n\tEOF\nfi"},
		langFile(&IfClause{
			Cond: litStmts("true"),
			Then: []*Stmt{redirStmt(litCall("foo"), redir(DashHdoc, litWord("EOF")))},
		}),
	),
	fileTest(
		[]string{"foo <<EOF\nEOF_body\nEOF\nfoo2"},
		langFile([]*Stmt{
			redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("EOF_body\n"))),
			litStmt("foo2"),
		}),
	),
	fileTest(
		[]string{"foo <<FOOBAR\nbar\nFOOBAR"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("FOOBAR"), litWord("bar\n")))),
	),
	fileTest(
		[]string{"foo <<\"EOF\"\nbar\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(dblQuoted(lit("EOF"))), litWord("bar\n")),
		)),
	),
	fileTest(
		[]string{"foo <<'EOF'\nEOF_body\nEOF\nfoo2"},
		langFile([]*Stmt{
			redirStmt(litCall("foo"),
				heredoc(Hdoc, word(sglQuoted("EOF")), litWord("EOF_body\n")),
			),
			litStmt("foo2"),
		}),
	),
	fileTest(
		[]string{"foo <<'EOF'\n${\nEOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, word(sglQuoted("EOF")), litWord("${\n")))),
	),
	fileTest(
		[]string{"foo <<'EOF'\nEOF"},
		langFile(redirStmt(litCall("foo"), redir(Hdoc, word(sglQuoted("EOF"))))),
	),
	fileTest(
		[]string{"foo <<\"EOF\"2\n$bar\nEOF2"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(dblQuoted(lit("EOF")), lit("2")), litWord("$bar\n")),
		)),
	),
	fileTest(
		[]string{"foo <<'EOF'2\n$bar\nEOF2"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(sglQuoted("EOF"), lit("2")), litWord("$bar\n")),
		)),
	),
	fileTest(
		// Within double quotes, a backslash only escapes $, `, ", or \.
		[]string{"foo <<\"EOF\\$\\`\\\"\\\\\\q\"\nbar\nEOF$`\"\\\\q\nEOF\\$\\`\\\"\\\\\\q"},
		langFile([]*Stmt{
			redirStmt(litCall("foo"), heredoc(Hdoc,
				word(dblQuoted(lit("EOF\\$\\`\\\"\\\\\\q"))),
				litWord("bar\n"),
			)),
			litStmt("EOF\\$\\`\\\"\\\\\\q"),
		}),
	),
	fileTest(
		[]string{"foo <<\\EOF\nbar\nEOF"},
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("\\EOF"), litWord("bar\n")))),
	),
	fileTest(
		[]string{"foo <<EOF\nbar\\\nbaz\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, litWord("EOF"), word(lit("bar"), lit("baz\n"))),
		)),
	),
	fileTest(
		[]string{
			"foo <<'EOF'\nbar\\\nEOF",
			"foo <<'EOF'\nbar\\\r\nEOF",
			"foo <<'EOF'\nbar\\\r\nEOF\r\n",
		},
		langFile(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar\\\n")),
		)),
	),
	fileTest(
		[]string{
			"foo <<-EOF\n\tbar\nEOF",
			"foo <<-EOF\r\n\tbar\r\nEOF\r\n",
		},
		langFile(redirStmt(litCall("foo"), heredoc(DashHdoc, litWord("EOF"), litWord("\tbar\n")))),
	),
	fileTest(
		[]string{"foo <<EOF\nEOF"},
		langFile(redirStmt(litCall("foo"), redir(Hdoc, litWord("EOF")))),
	),
	fileTest(
		[]string{"foo <<-EOF\nEOF"},
		langFile(redirStmt(litCall("foo"), redir(DashHdoc, litWord("EOF")))),
	),
	// The closing line's leading tabs are not part of the body.
	fileTest(
		[]string{"foo <<-EOF\n\t$bar\n\t\tEOF"},
		printsAs("foo <<-EOF\n\t$bar\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(DashHdoc,
			litWord("EOF"),
			word(lit("\t"), litParamExp("bar"), lit("\n")),
		))),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tbar\n\t\tEOF"},
		printsAs("foo <<-'EOF'\n\tbar\nEOF"),
		langFile(redirStmt(litCall("foo"),
			heredoc(DashHdoc, word(sglQuoted("EOF")), litWord("\tbar\n")),
		)),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tEOF"},
		printsAs("foo <<-'EOF'\nEOF"),
		langFile(redirStmt(litCall("foo"), redir(DashHdoc, word(sglQuoted("EOF"))))),
	),
	fileTest(
		[]string{"foo <<-'EOF'\n\tbar\nEOF"},
		langFile(redirStmt(litCall("foo"),
			heredoc(DashHdoc, word(sglQuoted("EOF")), litWord("\tbar\n")),
		)),
	),
	// Only mksh rejects heredocs ending at EOF or at a closing backquote;
	// the printer adds their missing closing lines.
	fileTest(
		[]string{"foo <<EOF", "foo <<EOF\n", "foo <<EOF\n\\\n"},
		printsAs("foo <<EOF\nEOF"),
		langFile(redirStmt(litCall("foo"), redir(Hdoc, litWord("EOF")))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar", "foo <<EOF\nbar\\\n"},
		printsAs("foo <<EOF\nbar\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar")))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar\n"},
		printsAs("foo <<EOF\nbar\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\n$bar"},
		printsAs("foo <<EOF\n$bar\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), word(litParamExp("bar"))))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF\nbar\\"},
		printsAs("foo <<EOF\nbar\\\\\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord(`bar\`)))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<'EOF'\nbar\\"},
		printsAs("foo <<'EOF'\nbar\\\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(Hdoc, word(sglQuoted("EOF")), litWord(`bar\`)))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n\tbar"},
		printsAs("foo <<-EOF\n\tbar\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(DashHdoc, litWord("EOF"), litWord("\tbar")))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n\tbar\n\t"},
		printsAs("foo <<-EOF\n\tbar\n\nEOF"),
		langFile(redirStmt(litCall("foo"), heredoc(DashHdoc, litWord("EOF"), litWord("\tbar\n\t")))),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<-EOF\n$bar\t"},
		printsAs("foo <<-EOF\n\t$bar\t\nEOF"),
		langFile(redirStmt(litCall("foo"),
			heredoc(DashHdoc, litWord("EOF"), word(litParamExp("bar"), lit("\t"))),
		)),
		langErr("1:5: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"foo <<EOF || bar <<EOF\nbaz\nEOF"},
		printsAs("foo <<EOF || bar <<EOF\nbaz\nEOF\nEOF"),
		langFile(binCmd(OrStmt,
			redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("baz\n"))),
			redirStmt(litCall("bar"), redir(Hdoc, litWord("EOF"))),
		)),
		langErr("1:18: unclosed here-document `EOF`", LangMirBSDKorn),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"`foo <<EOF\nbar`"},
		printsAs("$(\n\tfoo <<EOF\nbar\nEOF\n)"),
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar"))))),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<'EOF'\nbar`"},
		printsAs("$(\n\tfoo <<'EOF'\nbar\nEOF\n)"),
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar"))))),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<EOF`"},
		printsAs("$(\n\tfoo <<EOF\nEOF\n)"),
		langFile(cmdSubst(redirStmt(litCall("foo"), redir(Hdoc, litWord("EOF"))))),
		langErr("1:6: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"`foo <<EOF`\nbar\nEOF"},
		printsAs("$(\n\tfoo <<EOF\nEOF\n)\nbar\nEOF"),
		langFile([]*Stmt{
			stmt(call(word(cmdSubst(redirStmt(litCall("foo"), redir(Hdoc, litWord("EOF"))))))),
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
			redirStmt(litCall("f1"), heredoc(Hdoc, litWord("EOF1"), litWord("h1\n"))),
			redirStmt(litCall("f2"), heredoc(Hdoc, litWord("EOF2"), litWord("h2\n"))),
		}),
	),
	fileTest(
		[]string{
			"a <<EOF\nfoo\nEOF\nb\nb\nb\nb\nb\nb\nb\nb\nb",
			"a <<EOF;b;b;b;b;b;b;b;b;b\nfoo\nEOF",
		},
		langFile([]*Stmt{
			redirStmt(litCall("a"), heredoc(Hdoc, litWord("EOF"), litWord("foo\n"))),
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
		langFile(redirStmt(
			call(
				litWord("foo"),
				word(dblQuoted(lit("\narg"))),
			),
			heredoc(Hdoc, litWord("EOF"), litWord("bar\n")),
		)),
	),
	fileTest(
		[]string{"case $i in 1) cat <<EOF ;;\nfoo\nEOF\nesac"},
		langFile(&CaseClause{
			Word: word(litParamExp("i")),
			Items: []*CaseItem{{
				Op:       Break,
				Patterns: litWords("1"),
				Stmts:    []*Stmt{redirStmt(litCall("cat"), heredoc(Hdoc, litWord("EOF"), litWord("foo\n")))},
			}},
		}),
	),
	fileTest(
		[]string{"<<EOF | b\nfoo\nEOF"},
		langFile(binCmd(Pipe,
			redirStmt(nil, heredoc(Hdoc, litWord("EOF"), litWord("foo\n"))),
			litStmt("b"),
		)),
	),
	fileTest(
		[]string{"<<EOF1 <<EOF2 | c && d\nEOF1\nEOF2"},
		langFile(binCmd(AndStmt,
			stmt(binCmd(Pipe,
				redirStmt(nil,
					redir(Hdoc, litWord("EOF1")),
					redir(Hdoc, litWord("EOF2")),
				),
				litStmt("c"),
			)),
			litStmt("d"),
		)),
	),
	fileTest(
		[]string{
			"<<EOF && { bar; }\nhdoc\nEOF",
			"<<EOF &&\nhdoc\nEOF\n{ bar; }",
		},
		langFile(binCmd(AndStmt,
			redirStmt(nil, heredoc(Hdoc, litWord("EOF"), litWord("hdoc\n"))),
			stmt(block(litStmt("bar"))),
		)),
	),
	fileTest(
		[]string{"foo() {\n\t<<EOF && { bar; }\nhdoc\nEOF\n}"},
		langFile(funcDecl("foo", stmt(block(stmt(binCmd(AndStmt,
			redirStmt(nil, heredoc(Hdoc, litWord("EOF"), litWord("hdoc\n"))),
			stmt(block(litStmt("bar"))),
		)))))),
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
		langFile(redirStmt(nil, redir(Hdoc, litWord("EOF"))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\n\\"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\n\\\\\nEOF"),
		langFile(redirStmt(nil, heredoc(Hdoc, litWord("EOF"), litWord(`\`))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\n\\\n"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\nEOF"),
		langFile(redirStmt(nil, redir(Hdoc, litWord("EOF"))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF\nfoo\\\nEOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF\nfoo\\\nEOF\nEOF"),
		langFile(redirStmt(nil, heredoc(Hdoc, litWord("EOF"), word(lit("foo"), lit("EOF")))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<'EOF'\n\\\n"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<'EOF'\n\\\nEOF"),
		langFile(redirStmt(nil, heredoc(Hdoc, word(sglQuoted("EOF")), litWord("\\\n"))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<EOF <`\n#\n`\n``"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<EOF <$(\n\t#\n)\n$()\nEOF"),
		langFile(redirStmt(nil,
			heredoc(Hdoc, litWord("EOF"), word(cmdSubst())),
			redir(RdrIn, word(cmdSubst())),
		), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<'EOF'"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<'EOF'\nEOF"),
		langFile(redirStmt(nil, redir(Hdoc, word(sglQuoted("EOF")))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<\\EOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<\\EOF\nEOF"),
		langFile(redirStmt(nil, redir(Hdoc, litWord(`\EOF`))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<\\\\EOF"},
		langErr("1:1: unclosed here-document `\\EOF`", LangMirBSDKorn),
		printsAs("<<\\\\EOF\n\\EOF"),
		langFile(redirStmt(nil, redir(Hdoc, litWord(`\\EOF`))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-EOF"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-EOF\nEOF"),
		langFile(redirStmt(nil, redir(DashHdoc, litWord("EOF"))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-EOF\n\t"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-EOF\n\nEOF"),
		langFile(redirStmt(nil, heredoc(DashHdoc, litWord("EOF"), litWord("\t"))), LangBash|LangPOSIX|LangZsh),
		flipConfirmUnclosedHeredoc,
	),
	fileTest(
		[]string{"<<-'EOF'\n\t"},
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("<<-'EOF'\n\nEOF"),
		langFile(redirStmt(nil, heredoc(DashHdoc, word(sglQuoted("EOF")), litWord("\t"))), LangBash|LangPOSIX|LangZsh),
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
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$(foo <<'EOF'\nbar)EOF\nEOF)"},
		printsAs("$(foo <<'EOF'\nbar)EOF\nEOF\n)"),
		langFile(cmdSubst(redirStmt(litCall("foo"),
			heredoc(Hdoc, word(sglQuoted("EOF")), litWord("bar)EOF\n")),
		)), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$(foo <<-a$\n\tbar\n\ta$)"},
		printsAs("$(foo <<-a$\n\tbar\na$\n)"),
		langFile(cmdSubst(redirStmt(litCall("foo"),
			heredoc(DashHdoc, word(lit("a"), lit("$")), litWord("\tbar\n")),
		)), LangBash|LangMirBSDKorn),
		langErr("1:1: reached EOF without matching `$(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"$( (foo <<EOF\nbar\nEOF))"},
		printsAs("$( (foo <<EOF\nbar\nEOF\n) )"),
		langFile(cmdSubst(stmt(subshell(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))))), LangBash|LangMirBSDKorn),
		langErr("1:4: reached EOF without matching `(` with `)`", LangPOSIX|LangZsh),
	),
	fileTest(
		[]string{"<(foo <<EOF\nbar\nEOF)"},
		printsAs("<(foo <<EOF\nbar\nEOF\n)"),
		langFile(&ProcSubst{
			Op:    CmdIn,
			Stmts: []*Stmt{redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))},
		}, LangBash),
		langErr("1:1: reached EOF without matching `<(` with `)`", LangZsh),
		langErr("1:1: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"$(foo <<EOF\nEOF)\nEOF\n)"},
		langErr("4:1: `)` can only be used to close a subshell", LangBash|LangMirBSDKorn),
		langFile(cmdSubst(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("EOF)\n")))), LangPOSIX|LangZsh),
	),
	// Outside of a substitution, the closing word must be alone in its line.
	fileTest(
		[]string{"foo $(bar) <<EOF\nEOF)\nEOF"},
		langFile(redirStmt(call(litWord("foo"), word(cmdSubst(litStmt("bar")))),
			heredoc(Hdoc, litWord("EOF"), litWord("EOF)\n")),
		)),
	),
	fileTest(
		[]string{"$(${ foo <<EOF\nEOF)\nEOF\n})"},
		langFile(cmdSubst(stmt(call(word(&CmdSubst{
			TempFile: true,
			Stmts:    []*Stmt{redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("EOF)\n")))},
		})))), LangBash|LangMirBSDKorn),
		langErr("1:3: `${ stmts;}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX|LangZsh),
		flipConfirm(LangMirBSDKorn, "mksh also ends the heredoc at `EOF)` inside `${ stmts;}`"),
	),
	// A literal `$` in the delimiter, as in `a$` or `$/b`.
	fileTest(
		[]string{"$(cat <<a$\nfoo\na$\n)", "`cat <<a$\nfoo\na$`"},
		langFile(cmdSubst(redirStmt(litCall("cat"),
			heredoc(Hdoc, word(lit("a"), lit("$")), litWord("foo\n")),
		))),
	),
	fileTest(
		[]string{"$(cat <<-$/b\n\t$/b\n)"},
		printsAs("$(cat <<-$/b\n$/b\n)"),
		langFile(cmdSubst(redirStmt(litCall("cat"), redir(DashHdoc, word(lit("$"), lit("/b")))))),
	),
	fileTest(
		[]string{"cat <<$\n$x\n$\nfoo"},
		langFile([]*Stmt{
			redirStmt(litCall("cat"),
				heredoc(Hdoc, litWord("$"), word(litParamExp("x"), lit("\n"))),
			),
			litStmt("foo"),
		}),
	),
	fileTest(
		[]string{"`<<EOF\nNOTEOF`"},
		langErr("1:2: unclosed here-document `EOF`", LangMirBSDKorn),
		printsAs("$(\n\t<<EOF\nNOTEOF\nEOF\n)"),
		langFile(cmdSubst(redirStmt(nil, heredoc(Hdoc, litWord("EOF"), litWord("NOTEOF")))), LangBash|LangPOSIX|LangZsh),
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
		[]string{"<<\"a\nb\"\nbody\na\nb"},
		langErr("1:3: heredoc words cannot contain newlines"),
		flipConfirm(LangBash|LangZsh, "we are stricter"),
	),
	fileTest(
		[]string{"<<-'\n'\nbody\n\n"},
		langErr("1:4: heredoc words cannot contain newlines"),
		flipConfirm(LangBash|LangZsh, "we are stricter"),
	),
	fileTest(
		[]string{"<<-'\tE'\nbody\n\tE\nfoo"},
		langErr("1:4: `<<-` heredoc words cannot start with a tab"),
		flipConfirm(LangBash|LangZsh, "we are stricter"),
	),
	fileTest(
		[]string{"<<'E\r'\nbody\nE\r\nfoo"},
		langErr("1:3: heredoc words cannot end with a carriage return"),
		flipConfirm(langResolvedVariants, "we are stricter"),
	),
	// An escaped newline is not part of the closing word.
	fileTest(
		[]string{"<<\"a\\\nb\"\nbody\nab\nfoo"},
		langFile([]*Stmt{
			redirStmt(nil, heredoc(Hdoc, word(dblQuoted(lit("a"), lit("b"))), litWord("body\n"))),
			litStmt("foo"),
		}),
	),
	fileTest(
		[]string{"<<$'EOF'\nbody\nEOF\nfoo"},
		langFile([]*Stmt{
			redirStmt(nil, heredoc(Hdoc, word(sglDQuoted("EOF")), litWord("body\n"))),
			litStmt("foo"),
		}),
		flipConfirm(LangPOSIX, "yash does not support $'' in heredoc words"),
	),
	fileTest(
		[]string{"<<$'a\\tb'\nbody\na\tb\nfoo"},
		langErr("1:3: $'' escapes not allowed in heredoc words"),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh, "we are stricter"),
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
		langFile(binCmd(AndStmt, litStmt("foo"), litStmt("bar"))),
	),
	fileTest(
		[]string{"foo &&\n\tbar"},
		langFile(binCmd(AndStmt, litStmt("foo"), litStmt("bar"))),
	),
	fileTest(
		[]string{"foo || bar", "foo||bar", "foo ||\nbar"},
		langFile(binCmd(OrStmt, litStmt("foo"), litStmt("bar"))),
	),
	fileTest(
		[]string{"if a; then b; fi || while a; do b; done"},
		langFile(binCmd(OrStmt,
			stmt(&IfClause{
				Cond: litStmts("a"),
				Then: litStmts("b"),
			}),
			stmt(&WhileClause{
				Cond: litStmts("a"),
				Do:   litStmts("b"),
			}),
		)),
	),
	fileTest(
		[]string{"foo && bar1 || bar2"},
		langFile(binCmd(OrStmt,
			stmt(binCmd(AndStmt, litStmt("foo"), litStmt("bar1"))),
			litStmt("bar2"),
		)),
	),
	fileTest(
		[]string{"a || b || c || d"},
		langFile(binCmd(OrStmt,
			stmt(binCmd(OrStmt,
				stmt(binCmd(OrStmt, litStmt("a"), litStmt("b"))),
				litStmt("c"),
			)),
			litStmt("d"),
		)),
	),
	fileTest(
		[]string{"foo | bar", "foo|bar", "foo |\n#etc\nbar"},
		langFile(binCmd(Pipe, litStmt("foo"), litStmt("bar"))),
	),
	fileTest(
		[]string{"foo | bar | extra"},
		langFile(binCmd(Pipe,
			stmt(binCmd(Pipe, litStmt("foo"), litStmt("bar"))),
			litStmt("extra"),
		)),
	),
	fileTest(
		[]string{"foo | a=b bar"},
		langFile(binCmd(Pipe,
			litStmt("foo"),
			stmt(&CallExpr{
				Assigns: litAssigns("a=b"),
				Args:    litWords("bar"),
			}),
		)),
	),
	fileTest(
		[]string{"foo |&"},
		langFile(&Stmt{Cmd: litCall("foo"), Coprocess: true}, LangMirBSDKorn),
		langErr("1:5: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("1:5: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo \\\n\t|&"},
		printsAs("foo |&"),
		langFile(&Stmt{Cmd: litCall("foo"), Coprocess: true}, LangMirBSDKorn),
		langErr("2:2: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("2:2: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo |& bar"},
		langFile(binCmd(PipeAll, litStmt("foo"), litStmt("bar")), LangBash|LangZsh),
		langFile([]*Stmt{
			{Cmd: litCall("foo"), Coprocess: true},
			litStmt("bar"),
		}, LangMirBSDKorn),
		langErr("1:5: `|` must be followed by a statement", LangPOSIX),
	),
	fileTest(
		[]string{"foo|&bar"},
		printsAs("foo |& bar"),
		langFile(binCmd(PipeAll, litStmt("foo"), litStmt("bar")), LangBash|LangZsh),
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
		langFile(block(stmt(binCmd(AndStmt, &Stmt{Negated: true}, litStmt("foo")))), LangZsh),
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
				redir(RdrOut, litWord("/dev/null")),
			},
			Background: true,
		}),
	),
	fileTest(
		[]string{"! foo && bar"},
		langFile(binCmd(AndStmt,
			&Stmt{
				Cmd:     litCall("foo"),
				Negated: true,
			},
			litStmt("bar"),
		)),
	),
	fileTest(
		[]string{"! foo | bar"},
		langFile(&Stmt{
			Cmd:     binCmd(Pipe, litStmt("foo"), litStmt("bar")),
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
				Cmd:        binCmd(AndStmt, litStmt("a"), litStmt("b")),
				Background: true,
			},
			litStmt("c"),
		}),
	),
	fileTest(
		[]string{"a | b &"},
		langFile(&Stmt{
			Cmd:        binCmd(Pipe, litStmt("a"), litStmt("b")),
			Background: true,
		}),
	),
	fileTest(
		[]string{"foo && write | read"},
		langFile(binCmd(AndStmt,
			litStmt("foo"),
			stmt(binCmd(Pipe, litStmt("write"), litStmt("read"))),
		)),
	),
	fileTest(
		[]string{"write | read && bar"},
		langFile(binCmd(AndStmt,
			stmt(binCmd(Pipe, litStmt("write"), litStmt("read"))),
			litStmt("bar"),
		)),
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
		langFile(redirStmt(block(litStmt("true")), redir(RdrOut, litWord("f"))), LangZsh),
		langFile(redirStmt(litCall("{true}"), redir(RdrOut, litWord("f"))), LangBash|LangPOSIX|LangMirBSDKorn),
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
		langFile(block(redirStmt(litCall("foo", "{a"), redir(RdrOut, litWord("f")))), LangZsh),
		printsAs("{ foo {a >f; }"),
	),
	fileTest(
		[]string{"{ local a b=c }"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(declClause("local", litAssigns("a", "b=c")...))), LangZsh),
		printsAs("{ local a b=c; }"),
	),
	fileTest(
		[]string{"{ local a}"},
		langErr("1:1: reached EOF without matching `{` with `}`"),
		langFile(block(stmt(declClause("local", litAssigns("a")...))), LangZsh),
		printsAs("{ local a; }"),
	),
	// Zsh does not split a `}` off an assignment.
	fileTest(
		[]string{"x=a}"},
		langFile(assigns(litAssigns("x=a}")...)),
	),
	fileTest(
		[]string{"{ x=a} }"},
		langFile(block(stmt(assigns(litAssigns("x=a}")...))), LangZsh),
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
		langFile(block(stmt(assigns(&Assign{
			Name:  lit("x"),
			Index: litWord("1"),
			Value: litWord("a}"),
		}))), LangZsh),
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
		langFile(block(stmt(declClause("local", litAssigns("a=b}")...))), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ local a=b}; }"),
	),
	fileTest(
		[]string{"{ let x=1}"},
		langFile(block(stmt(letClause(binArithm(Assgn, litWord("x"), litWord("1"))))), LangZsh),
		langErr("1:1: reached EOF without matching `{` with `}`", LangBash|LangPOSIX|LangMirBSDKorn),
		printsAs("{ let x=1; }"),
	),
	fileTest(
		[]string{"`{ let x=1}`"},
		langFile(cmdSubst(stmt(block(stmt(letClause(binArithm(Assgn, litWord("x"), litWord("1"))))))), LangZsh),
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
		langFile(block(stmt(testClause(litWord("a")))), LangZsh),
		langErr("1:8: not a valid test operator: `]]}`", LangBash|LangMirBSDKorn),
		langErr("1:3: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		printsAs("{ [[ a ]]; }"),
	),
	fileTest(
		[]string{"{ foo <<EOF}\nbar\nEOF"},
		langFile(block(redirStmt(litCall("foo"), heredoc(Hdoc, litWord("EOF"), litWord("bar\n")))), LangZsh),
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
		langFile(binCmd(Pipe,
			redirStmt(
				&TryClause{
					Try:    block(litStmt("foo")),
					Always: block(litStmt("bar")),
				},
				redir(RdrOut, litWord("a")),
			),
			litStmt("baz"),
		), LangZsh),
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
			redirStmt(litCall("[[", "a", "]]"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("]]", "a"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("select", "x"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("function", "foo"), redir(RdrOut, litWord("f"))),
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
			redirStmt(litCall("}"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("then"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("elif"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("else"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("fi"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("do"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("done"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("esac"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("in"), redir(RdrOut, litWord("f"))),
			redirStmt(litCall("!"), redir(RdrOut, litWord("f"))),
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
			Cond: stmts(arithmCmd(binArithm(Gtr, word(litParamExp("#")), litWord("2")))),
			Then: litStmts("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&IfClause{
			Cond: stmts(subshell(stmt(subshell(redirStmt(call(word(litParamExp("#"))), redir(RdrOut, litWord("2"))))))),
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
			Then: stmts(assigns(litAssigns("b=")...)),
		}),
	),
	fileTest(
		[]string{"if a; then >f; fi", "if a; then >f\nfi"},
		langFile(&IfClause{
			Cond: litStmts("a"),
			Then: []*Stmt{redirStmt(nil, redir(RdrOut, litWord("f")))},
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
		langFile(redirStmt(&IfClause{Cond: litStmts("foo"), Then: litStmts("bar")},
			redir(RdrOut, litWord("f")),
		), LangZsh),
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
			Cond: stmts(arithmCmd(binArithm(Gtr, litWord("1"), litWord("2")))),
			Do:   litStmts("b"),
		}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(&WhileClause{
			Cond: stmts(subshell(stmt(subshell(redirStmt(litCall("1"), redir(RdrOut, litWord("2"))))))),
			Do:   litStmts("b"),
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
			Do:   stmts(binCmd(Pipe, litStmt("foo"), litStmt("bar"))),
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
		langFile(binCmd(AndStmt,
			stmt(&ForClause{
				Loop: &WordIter{Name: lit("i"), Items: litWords("a")},
			}),
			litStmt("foo"),
		), LangZsh),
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
				Init: binArithm(Assgn, litWord("i"), litWord("0")),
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
			Cond:  stmts(testClause(litWord("x"))),
			Do:    litStmts("foo"),
		}, LangZsh|LangBash|LangMirBSDKorn),
		langErr("1:7: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"until [[ x ]] { foo }", "until [[ x ]] foo"},
		printsAs("until [[ x ]]; do foo; done"),
		langFile(&WhileClause{
			Until: true,
			Cond:  stmts(testClause(litWord("x"))),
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
			Cond: stmts(binCmd(AndStmt, litStmt("a"), stmt(subshell(litStmt("b"))))),
			Do:   litStmts("c"),
		}, LangZsh|LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"while a && (b) c"},
		printsAs("while a && (b); do c; done"),
		langFile(&WhileClause{
			Cond: stmts(binCmd(AndStmt, litStmt("a"), stmt(subshell(litStmt("b"))))),
			Do:   litStmts("c"),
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
			Do: stmts(binCmd(AndStmt,
				litStmt("foo"),
				stmt(binCmd(Pipe, litStmt("bar"), litStmt("baz"))),
			)),
		}, LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 foo && bar | baz"},
		printsAs("repeat 3; do foo && bar | baz; done"),
		langFile(&RepeatClause{
			Count: litWord("3"),
			Do: stmts(binCmd(AndStmt,
				litStmt("foo"),
				stmt(binCmd(Pipe, litStmt("bar"), litStmt("baz"))),
			)),
		}, LangZsh),
		langFile(binCmd(AndStmt,
			litStmt("repeat", "3", "foo"),
			stmt(binCmd(Pipe, litStmt("bar"), litStmt("baz"))),
		), LangBash|LangPOSIX|LangMirBSDKorn),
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
			Count: word(arithmExp(binArithm(Add, litWord("n"), litWord("1")))),
			Do:    litStmts("foo", "bar"),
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
		langFile(binCmd(AndStmt, stmt(&RepeatClause{Count: litWord("3")}), litStmt("foo")), LangZsh),
		langErr("1:11: `do` can only be used in a loop", LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"repeat 3 && foo"},
		printsAs("repeat 3; do; done && foo"),
		langFile(binCmd(AndStmt, stmt(&RepeatClause{Count: litWord("3")}), litStmt("foo")), LangZsh),
		langFile(binCmd(AndStmt, litStmt("repeat", "3"), litStmt("foo")), LangBash|LangPOSIX|LangMirBSDKorn),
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
		langFile(binCmd(Pipe,
			redirStmt(
				&RepeatClause{
					Count: litWord("3"),
					Do:    litStmts("foo"),
				},
				redir(RdrOut, litWord("a")),
			),
			litStmt("bar"),
		), LangZsh),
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
				Init: binArithm(Assgn, litWord("i"), litWord("0")),
				Cond: binArithm(Lss, litWord("i"), litWord("10")),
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
				Init: binArithm(Assgn, litWord("i"), litWord("0")),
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
		langFile(binCmd(Pipe,
			litStmt("foo"),
			stmt(&WhileClause{
				Cond: []*Stmt{litStmt("read", "a")},

				Do: litStmts("b"),
			}),
		)),
	),
	fileTest(
		[]string{"while read l; do foo || bar; done"},
		langFile(&WhileClause{
			Cond: []*Stmt{litStmt("read", "l")},
			Do:   stmts(binCmd(OrStmt, litStmt("foo"), litStmt("bar"))),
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
		langFile(funcDecl("select", stmt(block(litStmt("a")))), LangPOSIX),
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{
			"foo() {\n\ta\n\tb\n}",
			"foo() { a; b; }",
			"foo()\n{\na\nb\n}",
		},
		langFile(funcDecl("foo", stmt(block(litStmt("a"), litStmt("b"))))),
	),
	fileTest(
		[]string{"foo ( ) {\na\nb\n}"},
		printsAs("foo() {\n\ta\n\tb\n}"),
		langFile(funcDecl("foo", stmt(block(litStmt("a"), litStmt("b")))), LangBash|LangPOSIX|LangMirBSDKorn),
		langErr("4:1: `}` can only be used to close a block", LangZsh),
	),
	fileTest(
		[]string{"foo() { a; }\nbar", "foo() {\na\n}; bar"},
		langFile([]Command{
			funcDecl("foo", stmt(block(litStmt("a")))),
			litCall("bar"),
		}),
	),
	fileTest(
		[]string{"foO_123() { a; }"},
		langFile(funcDecl("foO_123", stmt(block(litStmt("a"))))),
	),
	fileTest(
		[]string{"-foo_.,+-bar() { a; }"},
		langFile(funcDecl("-foo_.,+-bar", stmt(block(litStmt("a")))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: invalid func name", LangPOSIX),
	),
	fileTest(
		[]string{"a[b]() { x; }"},
		langFile(funcDecl("a[b]", stmt(block(litStmt("x")))), LangBash|LangZsh),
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
		langFile(funcDecl("function", stmt(block(litStmt("a")))), LangPOSIX),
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
		langFile(binCmd(AndStmt,
			stmt(&FuncDecl{
				RsrvWord: true,
				Parens:   true,
				Name:     lit("foo"),
				Body:     stmt(block(litStmt("a"))),
			}),
			litStmt("b"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo() { a; } | b"},
		langFile(binCmd(Pipe, stmt(funcDecl("foo", stmt(block(litStmt("a"))))), litStmt("b"))),
	),
	// Bash and POSIX require a function body to be a compound command,
	// while mksh and zsh also accept simple commands.
	fileTest(
		[]string{"foo() echo hi"},
		langFile(funcDecl("foo", litStmt("echo", "hi")), LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{`foo() "bar"`},
		langFile(funcDecl("foo", stmt(call(word(dblQuoted(lit("bar")))))), LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() bar=1"},
		langFile(funcDecl("foo", stmt(assigns(litAssigns("bar=1")...))), LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() >f"},
		langFile(funcDecl("foo", redirStmt(nil, redir(RdrOut, litWord("f")))), LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() time { :; }"},
		langFile(funcDecl("foo", stmt(&TimeClause{Stmt: stmt(block(litStmt(":")))})), LangMirBSDKorn|LangZsh),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
	),
	fileTest(
		[]string{"foo() coproc x"},
		langFile(funcDecl("foo", litStmt("coproc", "x")), LangMirBSDKorn),
		langErr("1:7: non-compound function bodies are a mksh/zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:7: `coproc` can only be used to start a pipeline", LangZsh),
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
		langFile(funcDecl("foo", &Stmt{Negated: true, Cmd: litCall("bar")}), LangMirBSDKorn),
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
	// An operator after a negated body applies to the declaration in mksh,
	// like with any other body, but it is part of the body in zsh.
	fileTest(
		[]string{"foo() ! bar && baz"},
		langFile(binCmd(AndStmt,
			stmt(funcDecl("foo", &Stmt{Negated: true, Cmd: litCall("bar")})),
			litStmt("baz"),
		), LangMirBSDKorn),
		langErr("1:7: negated function bodies are a mksh feature; tried parsing as LANG", LangPOSIX|LangBash|LangZsh),
	),
	fileTest(
		[]string{"function foo() ! bar || baz"},
		langFile(&FuncDecl{
			RsrvWord: true,
			Parens:   true,
			Name:     lit("foo"),
			Body:     stmt(binCmd(OrStmt, &Stmt{Negated: true, Cmd: litCall("bar")}, litStmt("baz"))),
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
		langFile(redirStmt(
			&FuncDecl{
				Parens: true,
				Body:   stmt(block(litStmt("a"))),
				Args:   litWords("b", "c"),
			},
			redir(RdrOut, litWord("d")),
		), LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangPOSIX),
		langErr("1:4: statements must be separated by &, ; or a newline", LangMirBSDKorn),
	),
	fileTest(
		[]string{"function { a; } b >c"},
		langFile(redirStmt(
			&FuncDecl{
				RsrvWord: true,
				Body:     stmt(block(litStmt("a"))),
				Args:     litWords("b"),
			},
			redir(RdrOut, litWord("c")),
		), LangZsh),
		langErr("1:1: anonymous functions are a zsh feature; tried parsing as LANG", LangBash|LangMirBSDKorn),
		langErr("1:1: `function` declarations are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"() { a; } b && c", "() { a } b&&c"},
		langFile(binCmd(AndStmt,
			stmt(&FuncDecl{
				Parens: true,
				Body:   stmt(block(litStmt("a"))),
				Args:   litWords("b"),
			}),
			litStmt("c"),
		), LangZsh),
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
		langFile(redirStmt(funcDecl("foo", stmt(block(litStmt("bar")))),
			redir(RdrOut, litWord("f")),
		), LangZsh),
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
		langFile(funcDecl("foo-bar", stmt(block(litStmt("x")))), LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"foò() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX),
		langFile(funcDecl("foò", stmt(block(litStmt("x")))), LangBash|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"a]() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
		langFile(funcDecl("a]", stmt(block(litStmt("x")))), LangBash|LangZsh),
	),
	fileTest(
		[]string{"a*b() { x; }"},
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
		langFile(funcDecl("a*b", stmt(block(litStmt("x")))), LangBash|LangZsh),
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
		langFile(redirStmt(
			&FuncDecl{
				RsrvWord: true,
				Name:     lit("foo"),
				Body:     stmt(block(litStmt("a"))),
			},
			redir(RdrOut, litWord("f")),
		), LangZsh),
	),
}

// fileTestsTest covers `[[ ]]` test clauses.
var fileTestsTest = []fileTestCase{
	fileTest(
		[]string{"[[ a ]]", "[[ a ]\\\n]"},
		langFile(testClause(litWord("a")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"foo | [[ a ]]"},
		langFile(binCmd(Pipe, litStmt("foo"), stmt(testClause(litWord("a")))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:7: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ]]\nb"},
		langFile(stmts(
			testClause(litWord("a")),
			litCall("b"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a > b ]]"},
		langFile(testClause(binTest(TsAfter, litWord("a"), litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1 -nt 2 ]]"},
		langFile(testClause(binTest(TsNewer, litWord("1"), litWord("2"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1 -eq 2 ]]"},
		langFile(testClause(binTest(TsEql, litWord("1"), litWord("2"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -1 -eq -1 ]]"},
		langFile(testClause(binTest(TsEql, litWord("-1"), litWord("-1"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ +3 -eq 1+2 ]]"},
		langFile(testClause(binTest(TsEql, litWord("+3"), litWord("1+2"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ -R a ]]",
			"[[\n-R a\n]]",
		},
		langFile(testClause(&UnaryTest{
			Op: TsRefVar,
			X:  litWord("a"),
		}), LangBash),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErrAny(LangMirBSDKorn|LangZsh),
	),
	fileTest(
		// '#' in the middle of a word inside [[ ]] continues the word.
		[]string{"[[ -n $foo#bar ]]"},
		langFile(testClause(&UnaryTest{
			Op: TsNempStr,
			X:  word(litParamExp("foo"), lit("#bar")),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ "a"#b == $(c)#d ]]`},
		langFile(testClause(binTest(TsMatch,
			word(dblQuoted(lit("a")), lit("#b")),
			word(cmdSubst(litStmt("c")), lit("#d")),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -n ./(../)#(.jj)(#qN/) ]]"},
		langFile(testClause(&UnaryTest{
			Op: TsNempStr,
			X:  word(lit("./"), lit("(../)"), lit("#"), lit("(.jj)"), lit("(#qN/)")),
		}), LangZsh),
		langErr("1:9: not a valid test operator: `(`", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// '#' after a newline or an operator inside [[ ]] starts a comment.
	fileTest(
		[]string{"[[ a ||\n# c\nb ]]"},
		printsAs("[[ a ||\n\t# c\n\tb ]]"),
		langFile(testClause(binTest(OrTest, litWord("a"), litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a &&#c\nb ]]"},
		printsAs("[[ a && #c\n\tb ]]"),
		langFile(testClause(binTest(AndTest, litWord("a"), litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[\n#c\na ]]"},
		printsAs("[[\n\t#c\n\ta ]]"),
		langFile(testClause(litWord("a")), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (#c\na)#c\n]]"},
		printsAs("[[ ( #c\n\ta) #c\n]]"),
		langFile(testClause(parenTest(litWord("a"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ||\n#c\nb ]] | x"},
		printsAs("[[ a ||\n\t#c\n\tb ]] | x"),
		langFile(binCmd(Pipe,
			stmt(testClause(binTest(OrTest, litWord("a"), litWord("b")))),
			litStmt("x"),
		), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ #c\nb ]]"},
		printsAs("[[ a =~ #c\n\tb ]]"),
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("b"))), LangZsh),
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
		langFile(testClause(binTest(TsBefore, litWord("a"), litWord("b"))), LangZsh),
		langErr("1:6: `<` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~ b ]]", "[[ a =~ b ]];"},
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("b"))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ " foo "$bar ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(
				dblQuoted(lit(" foo ")),
				litParamExp("bar"),
			),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ foo"bar" ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(
				lit("foo"),
				dblQuoted(lit("bar")),
			),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ [ab](c |d) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("[ab](c |d)"))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ ( ]]<>;&) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("( ]]<>;&)"))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a =~ ($foo) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), word(lit("("), litParamExp("foo"), lit(")")))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $x c) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), word(lit("(b "), litParamExp("x"), lit(" c)")))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ ( $x ) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), word(lit("( "), litParamExp("x"), lit(" )")))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b "$x" c) ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(lit("(b "), dblQuoted(litParamExp("x")), lit(" c)")),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b ${x} c) ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(lit("(b "), &ParamExp{Param: lit("x")}, lit(" c)")),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $(c d) e) ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(lit("(b "), cmdSubst(litStmt("c", "d")), lit(" e)")),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $([[ c =~ (d) ]]) e) ]]`},
		langFile(testClause(binTest(TsReMatch,
			litWord("a"),
			word(
				lit("(b "),
				cmdSubst(stmt(testClause(binTest(TsReMatch, litWord("c"), litWord("(d)"))))),
				lit(" e)"),
			),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{`[[ a =~ (b $x;c) ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), word(lit("(b "), litParamExp("x"), lit(";c)")))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a =~ b\ c|d ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord(`b\ c|d`))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
		flipConfirm(LangZsh, "zsh parses the right side of `=~` like any other word"),
	),
	fileTest(
		[]string{`[[ a == -n ]]`},
		langFile(testClause(binTest(TsMatch, litWord("a"), litWord("-n"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a == (b|c)* ]]`},
		langFile(testClause(binTest(TsMatch, litWord("a"), word(lit("(b|c)"), lit("*")))), LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a == (#i)bar ]]`},
		langFile(testClause(binTest(TsMatch, litWord("a"), word(lit("(#i)"), lit("bar")))), LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{`[[ a =~ -n ]]`},
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("-n"))), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ b$ || c =~ d$ ]]"},
		langFile(testClause(binTest(OrTest,
			binTest(TsReMatch, litWord("a"), word(lit("b"), lit("$"))),
			binTest(TsReMatch, litWord("c"), word(lit("d"), lit("$"))),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	// Like a blank, a newline ends a regular expression.
	fileTest(
		[]string{"[[ a =~ b$\n  || c ]]"},
		printsAs("[[ a =~ b$ ||\n\tc ]]"),
		langFile(testClause(binTest(OrTest,
			binTest(TsReMatch, litWord("a"), word(lit("b"), lit("$"))),
			litWord("c"),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ $b\n  || c ]]"},
		printsAs("[[ a =~ $b ||\n\tc ]]"),
		langFile(testClause(binTest(OrTest,
			binTest(TsReMatch, litWord("a"), word(litParamExp("b"))),
			litWord("c"),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ a =~ ${b}\n  || c ]]"},
		printsAs("[[ a =~ ${b} ||\n\tc ]]"),
		langFile(testClause(binTest(OrTest,
			binTest(TsReMatch, litWord("a"), word(&ParamExp{Param: lit("b")})),
			litWord("c"),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	// An operator ends a regular expression, too.
	fileTest(
		[]string{`[[ a =~ "b"&& (c) ]]`},
		printsAs(`[[ a =~ "b" && (c) ]]`),
		langFile(testClause(binTest(AndTest,
			binTest(TsReMatch, litWord("a"), word(dblQuoted(lit("b")))),
			parenTest(litWord("c")),
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ -n $a ]]"},
		langFile(testClause(&UnaryTest{Op: TsNempStr, X: word(litParamExp("a"))}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! $a < 'b' ]]"},
		langFile(testClause(&UnaryTest{
			Op: TsNot,
			X:  binTest(TsBefore, word(litParamExp("a")), word(sglQuoted("b"))),
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ ! -e $a ]]",
			"[[ ! -a $a ]]",
		},
		langFile(testClause(&UnaryTest{
			Op: TsNot,
			X:  &UnaryTest{Op: TsExists, X: word(litParamExp("a"))},
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[\n!\n-a $a\n]]"},
		printsAs("[[\n\t! -e $a ]]"),
		langFile(testClause(&UnaryTest{
			Op: TsNot,
			X:  &UnaryTest{Op: TsExists, X: word(litParamExp("a"))},
		}), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ a && b ]]",
			"[[\na &&\nb ]]",
			"[[\n\na &&\n\nb ]]",
		},
		langFile(testClause(binTest(AndTest, litWord("a"), litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -n\na ]]"},
		printsAs("[[ -n a ]]"),
		langFile(testClause(&UnaryTest{
			Op: TsNempStr,
			X:  litWord("a"),
		}), LangZsh),
		langErr("1:4: `-n` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ef\nb ]]"},
		printsAs("[[ a -ef b ]]"),
		langFile(testClause(binTest(TsDevIno, litWord("a"), litWord("b"))), LangZsh),
		langErr("1:6: `-ef` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a ==\nb ]]", "[[ a ==\n\nb ]]", "[[ a ==\n#c\nb ]]"},
		printsAs("[[ a == b ]]"),
		langFile(testClause(binTest(TsMatch, litWord("a"), litWord("b"))), LangZsh),
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a =~\nb ]]", "[[ a =~\n#c\nb ]]"},
		printsAs("[[ a =~ b ]]"),
		langFile(testClause(binTest(TsReMatch, litWord("a"), litWord("b"))), LangZsh),
		langErr("1:6: `=~` must be followed by a word", LangBash),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as mksh", LangMirBSDKorn),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (a && b) ]]"},
		langFile(testClause(parenTest(binTest(AndTest, litWord("a"), litWord("b")))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ a && (b) ]]",
			"[[ a &&\n(\nb) ]]",
		},
		langFile(testClause(binTest(AndTest, litWord("a"), parenTest(litWord("b")))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ (a && b) || -f c ]]"},
		langFile(testClause(binTest(OrTest,
			parenTest(binTest(AndTest, litWord("a"), litWord("b"))),
			&UnaryTest{Op: TsRegFile, X: litWord("c")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	// `!` binds tighter than `&&`, which binds tighter than `||`.
	fileTest(
		[]string{"[[ a && b || c ]]"},
		langFile(testClause(binTest(OrTest, binTest(AndTest, litWord("a"), litWord("b")), litWord("c"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a || b && c ]]"},
		langFile(testClause(binTest(OrTest, litWord("a"), binTest(AndTest, litWord("b"), litWord("c")))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! a && b ]]"},
		langFile(testClause(binTest(AndTest, &UnaryTest{Op: TsNot, X: litWord("a")}, litWord("b"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ ! a == b || c ]]"},
		langFile(testClause(binTest(OrTest,
			&UnaryTest{Op: TsNot, X: binTest(TsMatch, litWord("a"), litWord("b"))},
			litWord("c"),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{
			"[[ -S a && -L b ]]",
			"[[ -S a && -h b ]]",
		},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsSocket, X: litWord("a")},
			&UnaryTest{Op: TsSmbLink, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -k a && -N b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsSticky, X: litWord("a")},
			&UnaryTest{Op: TsModif, X: litWord("b")},
		)), LangBash|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
		langErr("1:15: not a valid test operator: `b`", LangMirBSDKorn),
	),
	fileTest(
		[]string{"[[ -G a && -O b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsGrpOwn, X: litWord("a")},
			&UnaryTest{Op: TsUsrOwn, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -d a && -c b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsDirect, X: litWord("a")},
			&UnaryTest{Op: TsCharSp, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -b a && -p b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsBlckSp, X: litWord("a")},
			&UnaryTest{Op: TsNmPipe, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -g a && -u b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsGIDSet, X: litWord("a")},
			&UnaryTest{Op: TsUIDSet, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -r a && -w b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsRead, X: litWord("a")},
			&UnaryTest{Op: TsWrite, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -x a && -s b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsExec, X: litWord("a")},
			&UnaryTest{Op: TsNoEmpty, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -t a && -z b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsFdTerm, X: litWord("a")},
			&UnaryTest{Op: TsEmpStr, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ -o a && -v b ]]"},
		langFile(testClause(binTest(AndTest,
			&UnaryTest{Op: TsOptSet, X: litWord("a")},
			&UnaryTest{Op: TsVarSet, X: litWord("b")},
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ot b && c -ef d ]]"},
		langFile(testClause(binTest(AndTest,
			binTest(TsOlder, litWord("a"), litWord("b")),
			binTest(TsDevIno, litWord("c"), litWord("d")),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a = b && c != d ]]"},
		langFile(testClause(binTest(AndTest,
			binTest(TsMatchShort, litWord("a"), litWord("b")),
			binTest(TsNoMatch, litWord("c"), litWord("d")),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -ne b && c -le d ]]"},
		langFile(testClause(binTest(AndTest,
			binTest(TsNeq, litWord("a"), litWord("b")),
			binTest(TsLeq, litWord("c"), litWord("d")),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ c -ge d ]]"},
		langFile(testClause(binTest(TsGeq, litWord("c"), litWord("d"))), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ a -lt b && c -gt d ]]"},
		langFile(testClause(binTest(AndTest,
			binTest(TsLss, litWord("a"), litWord("b")),
			binTest(TsGtr, litWord("c"), litWord("d")),
		)), LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	fileTest(
		[]string{"[[ 1.2 -gt 0.3 ]]"},
		langFile(testClause(binTest(TsGtr, litWord("1.2"), litWord("0.3"))), LangZsh|LangBash|LangMirBSDKorn),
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
			Cmd:     binCmd(Pipe, litStmt("foo"), litStmt("bar")),
		}}, LangBash|LangMirBSDKorn|LangZsh),
		langFile(binCmd(Pipe, litStmt("time", "!", "foo"), litStmt("bar")), LangPOSIX),
	),
	// mksh and zsh time the rest of the pipeline after `|`, while Bash runs
	// `time` as a command name there.
	fileTest(
		[]string{"foo | time bar | baz"},
		langFile(binCmd(Pipe,
			stmt(binCmd(Pipe, litStmt("foo"), litStmt("time", "bar"))),
			litStmt("baz"),
		), LangPOSIX|LangBash),
		langFile(binCmd(Pipe,
			litStmt("foo"),
			stmt(&TimeClause{Stmt: stmt(binCmd(Pipe, litStmt("bar"), litStmt("baz")))}),
		), LangMirBSDKorn|LangZsh),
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
		langFile(binCmd(AndStmt, litStmt("time", "-p"), litStmt("foo")), LangPOSIX),
		langFile(binCmd(AndStmt, stmt(&TimeClause{PosixFormat: true}), litStmt("foo")), LangMirBSDKorn|LangZsh),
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
		langFile(binCmd(Pipe, stmt(&CoprocClause{Stmt: litStmt("name", "foo")}), litStmt("bar")), LangBash),
		langFile(&CoprocClause{Stmt: stmt(binCmd(Pipe, litStmt("name", "foo"), litStmt("bar")))}, LangZsh),
		langFile(binCmd(Pipe, litStmt("coproc", "name", "foo"), litStmt("bar")), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc { foo; } | bar"},
		langFile(binCmd(Pipe,
			stmt(&CoprocClause{Stmt: stmt(block(litStmt("foo")))}),
			litStmt("bar"),
		), LangBash),
		langFile(&CoprocClause{Stmt: stmt(binCmd(Pipe, stmt(block(litStmt("foo"))), litStmt("bar")))}, LangZsh),
		langErr("1:15: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc name { foo; } >f | bar"},
		langFile(binCmd(Pipe,
			stmt(&CoprocClause{
				Name: litWord("name"),
				Stmt: redirStmt(block(litStmt("foo")), redir(RdrOut, litWord("f"))),
			}),
			litStmt("bar"),
		), LangBash),
		langErr("1:20: `}` can only be used to close a block", LangPOSIX|LangMirBSDKorn|LangZsh),
	),
	fileTest(
		[]string{"coproc foo | bar && baz", "coproc foo |\nbar &&\nbaz"},
		langFile(binCmd(AndStmt,
			stmt(binCmd(Pipe, stmt(&CoprocClause{Stmt: litStmt("foo")}), litStmt("bar"))),
			litStmt("baz"),
		), LangBash),
		langFile(binCmd(AndStmt,
			stmt(&CoprocClause{Stmt: stmt(binCmd(Pipe, litStmt("foo"), litStmt("bar")))}),
			litStmt("baz"),
		), LangZsh),
		langFile(binCmd(AndStmt,
			stmt(binCmd(Pipe, litStmt("coproc", "foo"), litStmt("bar"))),
			litStmt("baz"),
		), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"coproc foo |& bar"},
		langFile(&CoprocClause{Stmt: stmt(binCmd(PipeAll, litStmt("foo"), litStmt("bar")))}, LangZsh),
		langFile(binCmd(PipeAll, stmt(&CoprocClause{Stmt: litStmt("foo")}), litStmt("bar")), LangBash),
		langErr("1:12: `|` must be followed by a statement", LangPOSIX),
		langFile([]*Stmt{
			{Cmd: litCall("coproc", "foo"), Coprocess: true},
			litStmt("bar"),
		}, LangMirBSDKorn),
	),
	fileTest(
		[]string{"time coproc foo | bar"},
		langFile(&TimeClause{Stmt: stmt(&CoprocClause{Stmt: stmt(binCmd(Pipe, litStmt("foo"), litStmt("bar")))})}, LangZsh),
		langFile(&TimeClause{
			Stmt: stmt(binCmd(Pipe, stmt(&CoprocClause{Stmt: litStmt("foo")}), litStmt("bar"))),
		}, LangBash),
		langFile(binCmd(Pipe, litStmt("time", "coproc", "foo"), litStmt("bar")), LangPOSIX),
		langFile(&TimeClause{
			Stmt: stmt(binCmd(Pipe, litStmt("coproc", "foo"), litStmt("bar"))),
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
		langFile(binCmd(Pipe, litStmt("foo"), stmt(&CoprocClause{Stmt: litStmt("bar")})), LangBash),
		langFile(binCmd(Pipe, litStmt("foo"), litStmt("coproc", "bar")), LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{">f coproc foo"},
		langErr("1:4: `coproc` can only be used to start a pipeline", LangZsh),
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG", LangBash),
		langFile(redirStmt(litCall("coproc", "foo"), redir(RdrOut, litWord("f"))), LangPOSIX|LangMirBSDKorn),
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
		langFile(redirStmt(litCall("echo", "foo"),
			redir(RdrIn, litWord("-")),
			redir(RdrOut, litWord(".txt")),
		), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		[]string{"echo <5->.*"},
		langFile(litCall("echo", "<5->.*"), LangZsh),
		langFile(redirStmt(litCall("echo"),
			redir(RdrIn, litWord("5-")),
			redir(RdrOut, litWord(".*")),
		), LangBash|LangPOSIX|LangMirBSDKorn),
	),
	fileTest(
		// The read buffer ends right after `<1`.
		[]string{"echo " + strings.Repeat("a", bufSize-8) + " <1-5> x"},
		langFile(litCall("echo", strings.Repeat("a", bufSize-8), "<1-5>", "x"), LangZsh),
		langFile(redirStmt(
			litCall(
				"echo",
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			),
			redir(RdrIn, litWord("1-5")),
			redir(RdrOut, litWord("x")),
		), LangBash|LangPOSIX|LangMirBSDKorn),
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
				Redirs:   []*Redirect{heredoc(Hdoc, litWord("EOF"), litWord("body\n"))},
			}},
		}),
	),
	fileTest(
		[]string{"foo &&\n\t# bar\n\tbaz", "foo &&\n# bar\nbaz"},
		langFile(&File{
			Stmts: []*Stmt{{
				Cmd: binCmd(AndStmt,
					litStmt("foo"),
					&Stmt{
						Comments: []Comment{{Text: " bar"}},
						Cmd:      litCall("baz"),
					},
				),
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
