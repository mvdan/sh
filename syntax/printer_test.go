// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
	gocmp "github.com/google/go-cmp/cmp"
)

// TestPrintFiles checks that the canonical input of each parser test case
// prints as itself. [TestPrintRoundTrip] checks that every input prints
// as an equivalent program, including in languages which parse an input
// differently than the case's first tree, such as `((foo))` printing as
// `( (foo))` in POSIX.
func TestPrintFiles(t *testing.T) {
	t.Parallel()
	for lang := range langResolvedVariants.bits() {
		t.Run(lang.String(), func(t *testing.T) {
			parser := NewParser(Variant(lang), KeepComments(true))
			printer := NewPrinter()
			for _, c := range slices.Concat(fileTests, fileTestsKeepComments) {
				want, _ := c.byLangIndex[lang.index()].(*File)
				if want == nil || want != c.printFile {
					continue
				}
				t.Run("", func(t *testing.T) {
					in := c.inputs[0]
					printTest(t, parser, printer, in, cmp.Or(c.printedAs, in))
				})
			}
		})
	}
}

func strPrint(p *Printer, node Node) (string, error) {
	var buf bytes.Buffer
	err := p.Print(&buf, node)
	return buf.String(), err
}

type printCase struct {
	in, want string
}

func samePrint(s string) printCase { return printCase{in: s, want: s} }

// printTable is a group of printer test cases which share
// a language variant and printer options.
type printTable struct {
	name  string
	lang  LangVariant // LangBash if zero
	opts  []PrinterOption
	cases []printCase
}

func (t printTable) variant() LangVariant { return cmp.Or(t.lang, LangBash) }

// printTables holds every table of printer test cases.
var printTables = []printTable{
	{name: "Chunks", cases: []printCase{
		samePrint(`fo○ b\år`),
		samePrint(`"fo○ b\år"`),
		samePrint(`'fo○ b\år'`),
		samePrint(`${a#fo○ b\år}`),
		samePrint(`#fo○ b\år`),
		samePrint("<<EOF\nfo○ b\\år\nEOF"),
		samePrint(`$'○ b\år'`),
		samePrint("${a/b//○}"),
		{strings.Repeat(" ", bufSize-3) + "○", "○"}, // at the end of a chunk
		{strings.Repeat(" ", bufSize-0) + "○", "○"}, // at the start of a chunk
		{strings.Repeat(" ", bufSize-2) + "○", "○"}, // split after 1st byte
		{strings.Repeat(" ", bufSize-1) + "○", "○"}, // split after 2nd byte
		// peekByte that would (but cannot) go to the next chunk
		{strings.Repeat(" ", bufSize-2) + ">(a)", ">(a)"},
		// escaped newline at end of chunk
		{"a" + strings.Repeat(" ", bufSize-2) + "\\\nb", "a \\\n\tb"},
		// panics if padding is only 4 (utf8.UTFMax)
		{strings.Repeat(" ", bufSize-10) + "${a/b//○}", "${a/b//○}"},
		// multiple p.fill calls
		{"a" + strings.Repeat(" ", bufSize*4) + "b", "a b"},
		// newline at the beginning of second chunk
		{"a" + strings.Repeat(" ", bufSize-2) + "\nb", "a\nb"},
	}},
	{name: "Stmts", cases: []printCase{
		{"foo; bar", "foo\nbar"},
		// Statement pairs ending in a control-flow command, such as exit
		// guards, stay on a single line; see issues #564 and #679.
		samePrint(`main "$@"; exit $?`),
		samePrint("a=$1; shift"),
		samePrint("foo; return $?"),
		samePrint("foo; break"),
		samePrint("foo; continue"),
		samePrint("foo; ! exit 1"),
		samePrint("foo & exit 1"),
		samePrint("{ echo $(a &); }"),
		samePrint("{ echo >$(a &); }"),
		samePrint("for f in $(a &); do b; done"),
		samePrint("select f in <(a &); do b; done"),
		{"echo $((x))<(a) `b`<(c)", "echo $((x))<(a) $(b)<(c)"},
		samePrint("echo 2> <(a)<(b)<(c) d"),
		samePrint("a=([1]=<(b) [2]=<(c))"),
		samePrint("a=([1 + 1]= y)"),
		samePrint("a=([1]= # c\n\ty)"),
		{"a=([1]=\\\ny)", "a=([1]=y)"},
		{"a=([1]= \\\ny)", "a=([1]=\n\ty)"},
		samePrint("declare a[1]=<(b)"),
		samePrint("[[ ! <(a)<(b) =~ c ]]"),
		samePrint("case $(a)<(b) in c) d ;; esac"),
		samePrint("for f in x; do case a in b) c ;; esac; done"),
		samePrint("cat <<DOC; exit 1\nbody\nDOC"),
		{"foo; exit 1; bar", "foo; exit 1\nbar"},
		{"if a; then b; exit 1; fi", "if a; then\n\tb; exit 1\nfi"},
		{"foo || { echo err; exit 1; }", "foo || {\n\techo err; exit 1\n}"},
		{"case $1 in\n-v) x=1; break ;;\nesac", "case $1 in\n-v)\n\tx=1; break\n\t;;\nesac"},
		// Statement pairs starting with an IFS assignment; see issue #1243.
		// TODO: keep such pairs on a single line.
		{`SQL_EXTENSIONS_FLAG="--conf spark.sql.extensions=$(IFS=,; echo "${SPARK_SQL_EXTENSIONS[*]}")"`, "SQL_EXTENSIONS_FLAG=\"--conf spark.sql.extensions=$(\n\tIFS=,\n\techo \"${SPARK_SQL_EXTENSIONS[*]}\"\n)\""},
		{`IFS=,; echo "${arr[*]}"`, "IFS=,\necho \"${arr[*]}\""},
		{`IFS=; echo "${arr[*]}"`, "IFS=\necho \"${arr[*]}\""},
		{`IFS=,; echo a; echo b`, "IFS=,\necho a\necho b"},
		{`$(IFS=,; echo a; echo b)`, "$(\n\tIFS=,\n\techo a\n\techo b\n)"},
		{`if a; then IFS=,; echo b; fi`, "if a; then\n\tIFS=,\n\techo b\nfi"},
		{"$(IFS=,\n\techo a\n)", "$(\n\tIFS=,\n\techo a\n)"},
		samePrint("IFS=,\necho a"),
		// These must always be split or left alone.
		{"FOO=,; echo a", "FOO=,\necho a"},
		{"IFS=,; foo=bar", "IFS=,\nfoo=bar"},
		{"IFS+=,; echo a", "IFS+=,\necho a"},
		{"IFS; echo a", "IFS\necho a"},
		{"exit 1; foo", "exit 1\nfoo"},
		{`foo; "exit" 1`, "foo\n\"exit\" 1"},
		{"foo; exit=1", "foo\nexit=1"},
		samePrint("foo\nexit 1"),
		{"foo\n\n\nbar", "foo\n\nbar"},
		{"foo\n\n", "foo"},
		{"\n\nfoo", "foo"},
	}},
	{name: "Keywords", cases: []printCase{
		// Without a command, `time` ends after its flags.
		{"time \\\n--\nfoo", "time --\nfoo"},
		{"time \\\n--; foo", "time --\nfoo"},
		samePrint("time # c"),
		samePrint("{\n\ttime # c\n}"),
		// Bash only accepts a lone `!` or `time` before a newline, `;`, or `&`.
		samePrint("(!;)"),
		samePrint("x=$(time !;)"),
		{"x=`time -p --`", "x=$(time -p --;)"},
		samePrint("cat <(time;)"),
		samePrint("(foo && !;)"),
		samePrint("(\n\t!\n)"),
		samePrint("(! &)"),
		samePrint("(! >f)"),
		samePrint("(foo | time)"),
		samePrint("case a in a) !; ;; esac"),
		{"case a in a) time -p; esac", "case a in a) time -p; ;; esac"},
		samePrint("case a in a) foo && !; ;& b) ;; esac"),
	}},
	{name: "Compound", cases: []printCase{
		{"if a\nthen\n\tb\nfi", "if a; then\n\tb\nfi"},
		samePrint("if a; then\n\tb\nelse\n\tc\nfi"),
		{"if a; then b\nelse c\nfi", "if a; then\n\tb\nelse\n\tc\nfi"},
		{
			"{ foo; bar; }",
			"{\n\tfoo\n\tbar\n}",
		},
		{
			"{ foo; bar; }\n#etc",
			"{\n\tfoo\n\tbar\n}\n#etc",
		},
		{
			"{\n\tfoo; }",
			"{\n\tfoo\n}",
		},
		{
			"{ foo\n}",
			"{\n\tfoo\n}",
		},
		{
			"(foo\n)",
			"(\n\tfoo\n)",
		},
		{
			"$(foo\n)",
			"$(\n\tfoo\n)",
		},
		{
			"(foo; bar)",
			"(\n\tfoo\n\tbar\n)",
		},
		{
			"{\nfoo\nbar; }",
			"{\n\tfoo\n\tbar\n}",
		},
		samePrint("\"$foo\"\n{\n\tbar\n}"),
	}},
	{name: "Loops", cases: []printCase{
		samePrint("for a in 1 2; do\n\n\tbar\ndone"),
		samePrint("while x; do\n\t#comment\n\ty\ndone"),
		{
			"while x\ndo\n\ty\ndone",
			"while x; do\n\ty\ndone",
		},
		samePrint("for i; do echo $i; done"),
		samePrint("for i in; do echo $i; done"),
	}},
	{name: "Functions", cases: []printCase{
		samePrint("f() [[ body ]] # comment"),
		// Bash accepts any compound command as a function body.
		samePrint("f() ((x)) >f"),
		samePrint("f() for (( ; ; )); do :; done"),
		samePrint("f() while :; do :; done"),
		samePrint("f() until :; do :; done"),
		samePrint("f() case x in *) ;; esac"),
		samePrint("f() select i; do :; done"),
		// Without parentheses, these bodies cannot follow the name on the same line.
		{"function f\n(foo)", "function f() (foo)"},
		{"function f\n((x))", "function f() ((x))"},
		{"function f\nif a; then b; fi", "function f() if a; then b; fi"},
		{"function f\n[[ body ]]", "function f() [[ body ]]"},
		samePrint("function f { foo; } && bar"),
		samePrint("function f { foo; } | bar"),
	}},
	{name: "Subshells", cases: []printCase{
		{
			"( (foo) )\n$( (foo) )\n<( (foo) )",
			"( (foo) )\n$( (foo) )\n<((foo))",
		},
		{
			"if ( ((foo)) || bar ); then baz; fi",
			"if ( ((foo)) || bar); then baz; fi",
		},
		samePrint("if x; then (\n\ty\n) & fi"),
		{
			"(\n(foo >redir))",
			"(\n\t(foo >redir)\n)",
		},
		samePrint("( (foo) )"),
		samePrint("$( (foo) )"),
		samePrint("$( ((foo++)) )"),
		{
			"$( (foo); bar )",
			"$(\n\t(foo)\n\tbar\n)",
		},
		{
			"( (foo); bar )",
			"(\n\t(foo)\n\tbar\n)",
		},
		samePrint("( ((foo++)) )"),
		{
			"( ((foo++)); bar )",
			"(\n\t((foo++))\n\tbar\n)",
		},
		samePrint("(foo && (bar) )"),
		// The formatted output of single-line sources such as "$( (foo; bar) )"
		// or "`(foo; bar)`".
		samePrint("$( (\n\tfoo\n\tbar\n) )"),
		samePrint("( (\n\tfoo\n\tbar\n) )"),
		samePrint("$(foo && (\n\tbar\n\tbaz\n) )"),
		samePrint("( (foo) >redir)"),
		samePrint("(\n\t((foo++))\n)"),
		// A closing parenthesis on a later line starts a new line,
		// so no space follows the opening one.
		{"((foo)\n)", "(\n\t(foo)\n)"},
		{"((foo)\\\n)", "(\n\t(foo)\n)"},
		{"( ((foo++)) # c\n)", "(\n\t((foo++)) # c\n)"},
		samePrint("(foo && bar)"),
	}},
	{name: "Substitutions", cases: []printCase{
		samePrint("$(a) $(b)"),
		samePrint("echo ${a/} ${a//} ${a////} ${a////-}"),
		samePrint("a=$(\n\tb\n)"),
		samePrint("a=$(b $(c) \\\n\td)"),
		samePrint("foo $(if a \"x\ny\"\nthen\n\tb\nfi)"),
		// TODO: indent the lines following a multi-line substitution too.
		samePrint("a=$(if b; then\n\tc\nfi) \\\nd=$(e) \\\nf=g"),
		samePrint("$(declare)"),
		{
			"`declare`",
			"$(declare)",
		},
		{"`\nfoo $bar#baz\n`", "$(\n\tfoo $bar#baz\n)"},
		samePrint(`$("foo"#bar)#bar`),
		// A literal dollar followed by backquotes.
		{"echo $``", "echo \\$$()"},
		{"echo a$`b`c", "echo a\\$$(b)c"},
		{"echo \"$`b`\"", "echo \"\\$$(b)\""},
		{"cat <<EOF\n$`b`\nEOF", "cat <<EOF\n\\$$(b)\nEOF"},
		{"echo @(a\\\\$`b`)", "echo @(a\\\\\\$$(b))"},
		{"echo \\$`b`", "echo \\$$(b)"},
		{"echo $$`b`", "echo $$$(b)"},
		{"echo $\\\n$`b`", "echo $$$(b)"},
		samePrint("echo $`# inline`"),
		samePrint("${ } ${| }"),
	}},
	{name: "Quotes", cases: []printCase{
		samePrint("a 'b\nb' c"),
		samePrint("a $'b\nb' c"),
		samePrint("\"foo\n$(bar)\""),
		samePrint("\"foo\\\n$(bar)\""),
		samePrint("\"foo\\\nbar\""),
		samePrint("\"foo\nbar\"\netc"),
		samePrint("\"foo\nbar\nbar2\"\netc"),
		samePrint("a=\"$b\n\"\nd=e"),
		samePrint("\"\n\"\n\nfoo"),
		samePrint("$\"\n\"\n\nfoo"),
		samePrint("'\n'\n\nfoo"),
		samePrint("$'\n'\n\nfoo"),
		samePrint(`$foo#bar ${foo}#bar 'foo'#bar "foo"#bar`),
	}},
	{name: "EscapedNewlines", cases: []printCase{
		samePrint("foo\\\\\nbar"),
		{
			"a b\\\nc d",
			"a bc d",
		},
		{
			"a bb\\\ncc d",
			"a bbcc d",
		},
		{"a b\\\n\"c\" d", "a b\"c\" d"},
		{"a b\\\n$((c)) d", "a b$((c)) d"},
		{"a \"b\"\\\n\"c\" d", "a \"b\"\"c\" d"},
		{"a 'b'\\\n$((c)) d", "a 'b'$((c)) d"},
		{"a <<< \\\n\\\n\t\"b\"", "a <<< \\\n\t\"b\""},
		samePrint("a \\\n\tb \\\n\t\"c\" \\\n\t;"),
		samePrint("a=1 \\\n\tb=2 \\\n\tc=\"3\" \\\n\t;"),
		{"a\\\n\tb\\\n\t\"c\"\\\n\t;", "a \\\n\tb \\\n\t\"c\" \\\n\t;"},
		{"a=1\\\n\tb=2\\\n\tc=\"3\"\\\n\t;", "a=1 \\\n\tb=2 \\\n\tc=\"3\" \\\n\t;"},
		{"a\\\n\tb\\\n\tc", "a \\\n\tb \\\n\tc"},
		{"a $b\\\n\tc", "a $b \\\n\tc"},
		{"if a\\\n\t; then b; fi", "if a; then b; fi"},
		// What follows a closing word split by escaped newlines
		// is on the same line as its end.
		{"if a; then b; f\\\ni >c", "if a; then b; fi >c"},
		{"while a; do b; do\\\nne; c", "while a; do b; done\nc"},
		{"[[ a ]\\\n] && b # c", "[[ a ]] && b # c"},
		{
			"a=\\\nfoo\nb=\\\n\"bar\"\nc=\\\n'baz'",
			"a=foo\nb=\"bar\"\nc='baz'",
		},

		// A terminator on its own line is only kept to end a list of lines.
		{"if a \\\n\t; then b; fi", "if a; then b; fi"},
		{"if\n\ta \\\n\t; then\n\tb\nfi", "if\n\ta\nthen\n\tb\nfi"},
		{"a \\\n\t; b", "a\nb"},
		{"a \\\n\t; # b", "a # b"},
		{"{ a \\\n\t; }", "{ a; }"},
		{"a <<EOF \\\n\t;\nb\nEOF", "a <<EOF\nb\nEOF"},
		{"{\n\ta\n} \\\n\t;", "{\n\ta\n}"},
		{"a 'b\nc' \\\n\t;", "a 'b\nc'"},
		{"a \\\n\t& b", "a &\nb"},
		{"a \\\n\tb \\\n\\\n\t; # c", "a \\\n\tb \\\n\t; # c"},
		samePrint("a |\n\tb \\\n\t;"),
		samePrint("a \\\n\tb \\\n\t&"),
		samePrint("a > \\\n\tfoo"),
		samePrint("a <<< \\\n\t\"foo\""),
		samePrint("\"\\\nfoo\""),
		samePrint("'\\\nfoo'"),
		samePrint("\"foo\\\n  bar\""),
		samePrint("'foo\\\n  bar'"),
		samePrint("v=\"\\\nfoo\""),
		{
			"v=foo\\\nbar",
			"v=foobar",
		},
		{
			"v='foo'\\\n'bar'",
			"v='foo''bar'",
		},
		{
			"v=\\\n\"foo\"",
			"v=\"foo\"",
		},
		{
			"v=\\\nfoo\\\n$bar",
			"v=foo$bar",
		},
		samePrint("\"\\\n\\\nfoo\\\n\\\n\""),
		samePrint("'\\\n\\\nfoo\\\n\\\n'"),
		{
			"foo \\\n>bar\netc",
			"foo \\\n\t>bar\netc",
		},
		{
			"foo \\\nfoo2 \\\n>bar",
			"foo \\\n\tfoo2 \\\n\t>bar",
		},
		{
			"a=b \\\nc=d \\\nfoo",
			"a=b \\\n\tc=d \\\n\tfoo",
		},
		{
			"a=b \\\nc=d \\\nfoo \\\nbar",
			"a=b \\\n\tc=d \\\n\tfoo \\\n\tbar",
		},
		{
			"a=b \\\nlocal c",
			"a=b \\\n\tlocal c",
		},
		{
			"a=b \\\nexport \\\nc=d",
			"a=b \\\n\texport \\\n\tc=d",
		},
		samePrint("a $(x) \\\n\tb"),
		{"a=$(b) \\\nc=d \\\nfoo", "a=$(b) \\\n\tc=d \\\n\tfoo"},
		{"a=`b` \\\nc=d \\\nfoo", "a=$(b) \\\n\tc=d \\\n\tfoo"},
		{"a=<(b) \\\nc=d \\\nfoo", "a=<(b) \\\n\tc=d \\\n\tfoo"},
		{"a=${ b;} \\\nc=d \\\nfoo", "a=${ b;} \\\n\tc=d \\\n\tfoo"},
		{"a=$((1 + $(b))) \\\nc=d \\\nfoo", "a=$((1 + $(b))) \\\n\tc=d \\\n\tfoo"},
		{"a=$(b >c) \\\nd=e \\\nfoo", "a=$(b >c) \\\n\td=e \\\n\tfoo"},
		{"foo >$(a) \\\n2>b", "foo >$(a) \\\n\t2>b"},
		samePrint("x=${b:-\\\nc}"),
		samePrint("echo $(a)${b:-\\\nc} ${b:-x\\\n$c}"),
		samePrint("echo \"$(a)${b/x/\\\nc}\" ${b//\\\nx/y}"),
		samePrint("cat <<<\"${b:-\\\nc}\""),
		samePrint("f() { echo \"${b:-\\\nc}\"; }"),
		{
			">redir \\\n\tfoo",
			">redir foo",
		},
		{"{\nfoo \\\nbar\n}", "{\n\tfoo \\\n\t\tbar\n}"},
	}},
	{name: "Redirects", cases: []printCase{
		samePrint("foo >&2 <f bar"),
		samePrint("foo >&2 bar <f"),
		samePrint(">&2 foo bar <f"),
		samePrint(">&2 foo"),
		samePrint(">&2 foo 2>&1 bar <f"),
		{"foo >&2>/dev/null", "foo >&2 >/dev/null"},
		samePrint("exec {foo[1]}>&-"),
		samePrint("exec {foo}>&-"),
		samePrint("> >(foo)"),
		samePrint("x > >(foo) y"),
		samePrint(">$(\n\tfoo\n) bar"),
		samePrint("< <(foo |\n\tbar) baz"),
		samePrint("<<<\"a \\\nb\" foo"),
		{"foo a >$(\n\tbar\n) b", "foo a \\\n\t\\\n\tb >$(\n\t\tbar\n\t)"},
	}},
	{name: "Heredocs", cases: []printCase{
		{"foo <<EOF bar\nl1\nEOF", "foo bar <<EOF\nl1\nEOF"},
		samePrint("foo <<\\\\\\\\EOF\nbar\n\\\\EOF"),
		samePrint("foo <<\"\\EOF\"\nbar\n\\EOF"),
		samePrint("foo <<'EOF'2\nbar\\\nEOF2"),
		samePrint("foo <<\"EOF\"\nbar\nEOF\nbar"),
		samePrint("foo <<EOF && bar\nl1\nEOF"),
		samePrint("foo <<EOF &&\nl1\nEOF\n\tbar"),
		samePrint("foo <<EOF\nl1\nEOF\n\nfoo2"),
		samePrint("<<EOF\nfoo\\\nbar\nEOF"),
		samePrint(">$(cat <<EOF\nfoo\nEOF\n) bar"),
		samePrint("<<'EOF'\nfoo\\\nbar\nEOF"),
		samePrint("<<EOF\n\\\n$foo\nEOF"),
		samePrint("<<'EOF'\n\\\nEOF"),
		samePrint("{\n\t<<EOF\nfoo\\\nbar\nEOF\n}"),
		samePrint("{\n\t<<'EOF'\nfoo\\\nbar\nEOF\n}"),
		samePrint("<<EOF\nEOF"),
		samePrint("foo <<EOF\nEOF\n\nbar"),
		samePrint("foo <<'EOF'\nEOF\n\nbar"),
		samePrint("foo <<EOF && [[ a ]]\nl1\nEOF"),
		samePrint("foo <<EOF && let a\nl1\nEOF"),
		samePrint("foo <<EOF && [[ a &&\nl1\nEOF\n\tb ]]"),
		samePrint("foo <<EOF && case a in a)\nl1\nEOF\n\tb\n\t;;\nesac"),
		// A newline in arithmetic does not start a heredoc body.
		{"foo <<EOF && echo ${a[1 +\n1]}\nl1\nEOF", "foo <<EOF && echo ${a[1 + \\\n1]}\nl1\nEOF"},
		// Escaped newlines before a heredoc body are not part of it.
		{
			"foo <<EOF \\\n| bar \\\n| baz\nl1\nEOF",
			"foo <<EOF |\nl1\nEOF\n\tbar | baz",
		},
		{"foo <<EOF; \\\nbar\nl1\nEOF", "foo <<EOF\nl1\nEOF\nbar"},
		{"foo <<EOF; bar\n\\\nl1\nEOF", "foo <<EOF\n\\\nl1\nEOF\nbar"},
		samePrint("foo <<EOF |\n\\\nl1\nEOF\n\tbar"),
		// The end of a chain can be that of a heredoc body.
		samePrint("foo && bar <<EOF\nl1\nEOF\n\nbaz"),
		samePrint("foo <<A | bar <<B\nl1\nA\nl2\nB\n\nbaz"),
		samePrint("foo && bar <<EOF\n\\\nl1\nEOF"),
		{"foo <<-EOF\n\t\\\n\tEOF\nbar", "foo <<-EOF\nEOF\nbar"},
		// A line continuation before the closing word adds no blank line.
		{"foo <<EOF\n\\\nEOF\nbar", "foo <<EOF\nEOF\nbar"},
		samePrint("if cmd <<EOF\nbody\nEOF\nthen\n\tfoo\nfi"),
		samePrint("while cmd <<EOF\nbody\nEOF\ndo\n\tfoo\ndone"),
		samePrint("if true; then\n\tcat <<-EOF # comment\n\t\tcontent\n\tEOF\nfi"),
		samePrint("foo <<EOF | $(bar)\n3\nEOF"),
		// A heredoc's body cannot start within a later substitution.
		{
			"cat <<EOF | tee >({ a; b; } >&2)\nbody\nEOF",
			"cat <<EOF | tee >({\n\ta\n\tb\n} >&2)\nbody\nEOF",
		},
		samePrint("cat <<EOF | tee $(\n\ta\n\tb\n)\nbody\nEOF"),
		{
			"cat <<EOF <$(a; b)\nbody\nEOF",
			"cat <<EOF <$(\n\ta\n\tb\n)\nbody\nEOF",
		},
		{
			"a <<EOF\n$(\n\tb\n\tc)\nEOF",
			"a <<EOF\n$(\n\tb\n\tc\n)\nEOF",
		},
		samePrint("<<EOF1\n$(\n\t<<EOF2\ninner\nEOF2\n)\nEOF1"),
		// With a single command or pipeline whose heredocs end right before
		// the closing token, it stays on the opening line.
		{
			"<(<<EOF\nbody\nEOF\n)",
			"<(<<EOF\nbody\nEOF\n)",
		},
		{
			"$(cat <<EOF\nbody\nEOF\n)",
			"$(cat <<EOF\nbody\nEOF\n)",
		},
		{
			"\"$(cat <<EOF | sed x\nbody\nEOF\n)\"",
			"\"$(cat <<EOF | sed x\nbody\nEOF\n)\"",
		},
		{
			"$(cat <<EOF\nEOF\n)",
			"$(cat <<EOF\nEOF\n)",
		},
		{
			"$(cat <<-EOF\n\tEOF\n)",
			"$(cat <<-EOF\nEOF\n)",
		},
		{
			"${ cat <<EOF\nbody\nEOF\n}",
			"${ cat <<EOF\nbody\nEOF\n}",
		},
		{
			"f() {\n\tx=$(cat <<-EOF\n\t\tbody\n\tEOF\n\t)\n}",
			"f() {\n\tx=$(cat <<-EOF\n\t\tbody\n\tEOF\n\t)\n}",
		},
		{
			"`cat <<EOF\nbody\nEOF`",
			"$(cat <<EOF\nbody\nEOF\n)",
		},
		{
			"{ cat <<EOF\nbody\nEOF\n}",
			"{ cat <<EOF\nbody\nEOF\n}",
		},
		{
			"usage() { cat <<EOF\nbody\nEOF\n}",
			"usage() { cat <<EOF\nbody\nEOF\n}",
		},
		{
			"if a; then cat <<EOF\nbody\nEOF\nfi",
			"if a; then cat <<EOF\nbody\nEOF\nfi",
		},
		{
			"$(if a; then cat <<EOF\nbody\nEOF\nfi)",
			"$(if a; then cat <<EOF\nbody\nEOF\nfi)",
		},
		{
			"$(cat \"$(a; b)\" <<EOF\nbody\nEOF\n)",
			"$(cat \"$(\n\ta\n\tb\n)\" <<EOF\nbody\nEOF\n)",
		},
		{
			"$(a &&\n\tcat <<EOF\nbody\nEOF\n)",
			"$(a &&\n\tcat <<EOF\nbody\nEOF\n)",
		},
		{
			"$(cat <<EOF >\"$(dirname x)/y\"\nbody\nEOF\n)",
			"$(cat <<EOF >\"$(dirname x)/y\"\nbody\nEOF\n)",
		},
		{
			"$(cat <<EOF | tee $(a && b)\nbody\nEOF\n)",
			"$(cat <<EOF | tee $(a && b)\nbody\nEOF\n)",
		},
		samePrint("$(cat <<A | cat - <<B\na\nA\n$(\n\tb\n\tc\n)\nB\n)"),
		{
			"$(cat <<EOF | tee $(a; b)\nbody\nEOF\n)",
			"$(cat <<EOF | tee $(\n\ta\n\tb\n)\nbody\nEOF\n)",
		},
		{
			"$(cat <<EOF <$(a; b)\nbody\nEOF\n)",
			"$(cat <<EOF <$(\n\ta\n\tb\n)\nbody\nEOF\n)",
		},
		{
			"$(cat <<EOF \"a\nb\" >\"c\nd\"\nbody\nEOF\n)",
			"$(cat \"a\nb\" <<EOF >\"c\nd\"\nbody\nEOF\n)",
		},
		// Otherwise, it goes on its own line.
		{
			"$({ cat <<EOF; }\nbody\nEOF\n)",
			"$(\n\t{ cat <<EOF; }\nbody\nEOF\n)",
		},
		{
			"$({ a; cat <<EOF; }\nbody\nEOF\n)",
			"$(\n\t{\n\t\ta\n\t\tcat <<EOF\nbody\nEOF\n\t}\n)",
		},
		{
			"$(cat <<EOF && { a; b; }\nbody\nEOF\n)",
			"$(\n\tcat <<EOF && {\nbody\nEOF\n\t\ta\n\t\tb\n\t}\n)",
		},
		samePrint("$(\n\tcat <<EOF\nbody\nEOF\n)"),
		samePrint("$(\n\tcat <<EOF\nbody\nEOF\n\n)"),
		samePrint("$(\n\tcat <<EOF\nbody\nEOF\n\t# c\n)"),
		samePrint("$(if a; then\n\tcat <<EOF\nbody\nEOF\nfi)"),
		{
			"$(cat <<EOF \\\n\t| sed x\nbody\nEOF\n)",
			"$(\n\tcat <<EOF |\nbody\nEOF\n\t\tsed x\n)",
		},
		samePrint("foo <<EOF\na\nb\nc\nd\nEOF\n{\n\tbar\n}"),
		samePrint("f <<EOF\nbody\nEOF"),
		samePrint("f <<EOF\nEOF"),
		samePrint("f <<-EOF\n\tbody\nEOF"),
		{
			"f <<-EOF\nbody\nEOF",
			"f <<-EOF\n\tbody\nEOF",
		},
		samePrint("f <<-EOF\nEOF"),
		samePrint("f <<-EOF\n\n\nEOF"),
		samePrint("f <<-EOF\n\n\tindented\n\nEOF"),
		samePrint("{\n\tf <<EOF\nEOF\n}"),
		samePrint("{\n\tf <<-EOF\n\t\tbody\n\tEOF\n}"),
		samePrint("{\n\tf <<-EOF\n\t\tbody\n\tEOF\n\tf2\n}"),
		samePrint("f <<-EOF\n\t{\n\t\tnicely indented\n\t}\nEOF"),
		{
			"f <<-EOF\n\t{\nbadly indented\n\t}\nEOF",
			"f <<-EOF\n\t{\n\tbadly indented\n\t}\nEOF",
		},
		{
			"f <<-EOF\n\t\t{\n\t\t\ttoo indented\n\t\t}\nEOF",
			"f <<-EOF\n\t{\n\t\ttoo indented\n\t}\nEOF",
		},
		{
			"f <<-EOF\n{\n\ttoo little indented\n}\nEOF",
			"f <<-EOF\n\t{\n\t\ttoo little indented\n\t}\nEOF",
		},
		samePrint("<<-EOF\n\t$foo\nEOF\n\n{\n\tbar\n}"),
		samePrint("f <<-A\n\ta $(\n\t\tg <<-B\n\t\t\tb1\n\t\t\tb2\n\t\tB\n\t)\nA"),
		samePrint("f <<-A\n\ta $(\n\t\tg <<-B\n\t\t\tb $(\n\t\t\t\th <<-C\n\t\t\t\t\tc1\n\t\t\t\tC\n\t\t\t)\n\t\tB\n\t)\nA"),
		samePrint("f <<-EOF\n\tfoo\tbar\nEOF"),
		samePrint("f <<EOF\na\vb\fc\nEOF"),
		samePrint("f <<-EOF\n\ta\vb\f\tc\nEOF"),
		samePrint("f <<-EOF\n\ta $(\n\t\techo \"x\ty\"\n\t)\nEOF"),
		{
			"f <<-EOF\n\t$(\n\tfoo #c1\n\tfoobar #c2\n\t)\nEOF",
			"f <<-EOF\n\t$(\n\t\tfoo    #c1\n\t\tfoobar #c2\n\t)\nEOF",
		},
		samePrint("f <<-A\n\ta $(\n\t\tg <<B\nb1\nB\n\t)\nA"),
		samePrint("f <<-A\n\ta $(\n\t\tg <<B\nb1\tx\n\t\tkeep\nB\n\t)\nA"),
		samePrint("f <<-A\n\ta $(\n\t\tg <<-B\n\t\t\tb $(\n\t\t\t\th <<C\nc1\nC\n\t\t\t)\n\t\tB\n\t)\nA"),
		samePrint("f <<EOF\nEOF\n# comment"),
		samePrint("f <<EOF\nEOF\n# comment\nbar"),
		samePrint("f <<EOF # inline\n$(\n\t# inside\n)\nEOF\n# outside\nbar"),
		samePrint("while foo; do\n\tbar\ndone <<-EOF # inline\n\tbaz\nEOF"),
		samePrint("{\n\tcat <<EOF\nEOF\n\t# comment\n}"),
		samePrint("cat <<\"EOF\"#x\nbody\nEOF#x"),
	}},
	{name: "BinaryCmds", cases: []printCase{
		{
			"a \\\n\t&& b",
			"a &&\n\tb",
		},
		{
			"a \\\n\t&& b\nc",
			"a &&\n\tb\nc",
		},
		{
			"{\n(a \\\n&& b)\nc\n}",
			"{\n\t(a &&\n\t\tb)\n\tc\n}",
		},
		{
			"a && b \\\n&& c",
			"a && b &&\n\tc",
		},
		{
			"a \\\n&& $(b) && c \\\n&& d",
			"a &&\n\t$(b) && c &&\n\td",
		},
		{
			"a \\\n&& b\nc \\\n&& d",
			"a &&\n\tb\nc &&\n\td",
		},
		{
			"a \\\n&&\n#c\nb",
			"a &&\n\t#c\n\tb",
		},
		{
			"a | {\nb \\\n| c\n}",
			"a | {\n\tb |\n\t\tc\n}",
		},
		{
			"a \\\n\t&& if foo; then\nbar\nfi",
			"a &&\n\tif foo; then\n\t\tbar\n\tfi",
		},
		// A pipe within a split chain does not indent its own operands,
		// but chains within its block or subshell operands are indented.
		{
			"a &&\nb | {\nc &&\nd\n}",
			"a &&\n\tb | {\n\t\tc &&\n\t\t\td\n\t}",
		},
		{
			"a &&\n(\nb &&\nc\n) | d",
			"a &&\n\t(\n\t\tb &&\n\t\t\tc\n\t) | d",
		},
		{
			"a &&\nb |\nc |\nd",
			"a &&\n\tb |\n\tc |\n\td",
		},
		samePrint("a && b && {\n\tc\n}"),
		samePrint("a &&\n\tb |\n\tc | case x in\n\ty) z ;;\n\tesac"),
		// As after a line break, a pipe following a split chain
		// does not indent its own operands.
		samePrint("a &&\n\tb && c |\n\td"),
		// An operand following a continuation line, such as the last operand
		// of a split chain, is indented like that line.
		{
			"a &&\nb && {\nc\n}",
			"a &&\n\tb && {\n\t\tc\n\t}",
		},
		{
			"a ||\nb || (\nc\n)",
			"a ||\n\tb || (\n\t\tc\n\t)",
		},
		{
			"a |\nb | $(\nc\n)",
			"a |\n\tb | $(\n\t\tc\n\t)",
		},
		{
			"a &&\nb && if foo; then\nbar\nfi",
			"a &&\n\tb && if foo; then\n\t\tbar\n\tfi",
		},
		{
			"a &&\nb && {\nc\n} &&\nd",
			"a &&\n\tb && {\n\t\tc\n\t} &&\n\td",
		},
		{
			"a && b |\nc && {\nd\n}",
			"a && b |\n\tc && {\n\t\td\n\t}",
		},
		{
			"[[ a &&\nb ]] && {\nc\n}",
			"[[ a &&\n\tb ]] && {\n\t\tc\n\t}",
		},
		{
			"a \\\nb && {\nc\n}",
			"a \\\n\tb && {\n\t\tc\n\t}",
		},
		{
			"a &&\nb && [[ c &&\nd ]]",
			"a &&\n\tb && [[ c &&\n\t\td ]]",
		},
		{
			"a &&\nb && foo \\\nbar",
			"a &&\n\tb && foo \\\n\t\tbar",
		},
		{
			"a &&\nb && c | {\nd &&\ne\n}",
			"a &&\n\tb && c | {\n\t\td &&\n\t\t\te\n\t}",
		},
		{
			"if\nfoo\nthen\nbar\nfi",
			"if\n\tfoo\nthen\n\tbar\nfi",
		},
		{
			"if foo \\\nbar\nthen\nbar\nfi",
			"if foo \\\n\tbar\nthen\n\tbar\nfi",
		},
		{
			"if foo \\\n&& bar\nthen\nbar\nfi",
			"if foo &&\n\tbar\nthen\n\tbar\nfi",
		},
		samePrint("if foo &&\n\tbar\nthen\n\tbar\nfi"),
		samePrint("if foo &&\n\tbar; then\n\tbar\nfi"),
		samePrint("if a; then\n\tb\nelif c &&\n\td\nthen\n\te\nfi"),
		// Joined lines do not make a condition span multiple lines.
		{"if [[ a \\\n== b ]]\nthen\n\tfoo\nfi", "if [[ a == b ]]; then\n\tfoo\nfi"},
		{"while a()\n{ b; }\ndo\n\tfoo\ndone", "while a() { b; }; do\n\tfoo\ndone"},
		{"if [[ '\f' \\\n== b ]]\nthen\n\tfoo\nfi", "if [[ '\f' == b ]]; then\n\tfoo\nfi"},
		// Lines which we break ourselves do.
		{"if { a; b; }\nthen\n\tfoo\nfi", "if {\n\ta\n\tb\n}\nthen\n\tfoo\nfi"},
		samePrint("cat <<-EOF\n\t$(if foo &&\n\t\tbar\n\tthen\n\t\tbar\n\tfi)\nEOF"),
		samePrint("while foo &&\n\tbar\ndo\n\tbar\ndone"),
		samePrint("until foo &&\n\tbar\ndo\n\tbar\ndone"),
		samePrint("for i in a b \\\n\tc\ndo\n\td\ndone"),
		{
			"a |\nb |\nc",
			"a |\n\tb |\n\tc",
		},
		samePrint("a |\n\tb | c |\n\td"),
		samePrint("a | b |\n\tc |\n\td"),
		{
			"foo |\n# misplaced\nbar",
			"foo |\n\t# misplaced\n\tbar",
		},
		samePrint("{\n\tfoo\n\t#a\n\tbar\n} | etc"),
		{
			"foo &&\n#a1\n#a2\n$(bar)",
			"foo &&\n\t#a1\n\t#a2\n\t$(bar)",
		},
		{
			"{\n\tfoo\n\t#a\n} |\n# misplaced\nbar",
			"{\n\tfoo\n\t#a\n} |\n\t# misplaced\n\tbar",
		},
		samePrint("foo | bar\n#after"),
		{
			"a |\nb | #c2\nc",
			"a |\n\tb | #c2\n\tc",
		},
		{
			"{\nfoo &&\n#a1\n#a2\n$(bar)\n}",
			"{\n\tfoo &&\n\t\t#a1\n\t\t#a2\n\t\t$(bar)\n}",
		},
		{
			"foo | while read l; do\nbar\ndone",
			"foo | while read l; do\n\tbar\ndone",
		},
		samePrint("a | (x) |\n\tb"),
		samePrint("a | (\n\tx\n\ty\n) |\n\tb"),
		samePrint("a |\n\tif foo; then\n\t\tbar\n\tfi |\n\tb"),
		samePrint("a | if foo; then\n\tbar\nfi"),
		samePrint("a | b | if foo; then\n\tbar\nfi"),
	}},
	{name: "Case", cases: []printCase{
		{
			"case $i in\n1)\nfoo\n;;\nesac",
			"case $i in\n1)\n\tfoo\n\t;;\nesac",
		},
		{
			"case $i in\n1)\nfoo\nesac",
			"case $i in\n1)\n\tfoo\n\t;;\nesac",
		},
		{
			"case $i in\n1) foo\nesac",
			"case $i in\n1) foo ;;\nesac",
		},
		{
			"case $i in\n1) foo; bar\nesac",
			"case $i in\n1)\n\tfoo\n\tbar\n\t;;\nesac",
		},
		{
			"case $i in\n1) foo; bar;;\nesac",
			"case $i in\n1)\n\tfoo\n\tbar\n\t;;\nesac",
		},
		{
			"case $i in\n1)\n#foo \t\n;;\nesac",
			"case $i in\n1)\n\t#foo\n\t;;\nesac",
		},
		samePrint("case $i in\n1)\n\t;;\n\n2)\n\t;;\nesac"),
		{
			"case $i\nin\n1)\n\t;;\nesac",
			"case $i in\n1)\n\t;;\nesac",
		},
		samePrint("case $i in\n1)\n\ta\n\t#b\n\t;;\nesac"),
		samePrint("case $i in\n1) foo() { bar; } ;;\nesac"),
		samePrint("case $i in\n1) ;; #foo\nesac"),
		samePrint("case $i in\n#foo\nesac"),
		samePrint("case $i in\n#before\n1) ;;\nesac"),
		samePrint("case $i in\n#bef\n1) ;; #inl\nesac"),
		samePrint("case x in # c\n1) ;;\nesac"),
		// The comments before "in" stay before it.
		{
			"case x # c\nin\n1) ;;\nesac",
			"case x # c\nin\n1) ;;\nesac",
		},
		{
			"case $(a) # c\nin\n1) ;;\nesac",
			"case $(a) # c\nin\n1) ;;\nesac",
		},
		{
			"time case x # c\nin\n1) ;;\nesac",
			"time case x # c\nin\n1) ;;\nesac",
		},
		{
			"case x # c\nin 1) foo ;; esac",
			"case x # c\nin 1) foo ;; esac",
		},
		{
			"case x\n# c\nin\nesac",
			"case x\n# c\nin\nesac",
		},
		samePrint("case $i in\n#before1\n'1') ;;\n#before2\n'2') ;;\nesac"),
		samePrint("case $i in\n1) ;; #inl1\n2) ;; #inl2\nesac"),
		samePrint("case $i in\n#bef\n1) #inl\n\tfoo\n\t;;\nesac"),
		samePrint("case $i in\n1) #inl\n\t;;\nesac"),
		samePrint("case $i in\n1) a \\\n\tb ;;\nesac"),
		samePrint("case $i in\n1 | 2 | \\\n\t3 | 4) a b ;;\nesac"),
		samePrint("case $i in\n1 | 2 | \\\n\t3 | 4)\n\ta b\n\t;;\nesac"),
		samePrint("case $i in\nx) ;;\ny) for n in 1; do echo $n; done ;;\nesac"),
		samePrint("case a in b) [[ x =~ y ]] ;; esac"),
		samePrint("case a in b) [[ a =~ b$ || c =~ d$ ]] ;; esac"),
		samePrint("case a in b) [[ a =~ (b) ]] ;; esac"),
		{
			"case a in\nb) case \"$(c)\" in\nd) e ;;\nesac ;;\nesac",
			"case a in\nb) case \"$(c)\" in\n\td) e ;;\n\tesac ;;\nesac",
		},
		{"foo $(case a in b) c ;;\nd) e ;;\nesac)", "foo $(case a in b) c ;;\n\td) e ;;\n\tesac)"},
		samePrint("foo $(case a in b) c ;;\nesac)"),
		samePrint("case a in\nb) case c in d) e ;;\nesac ;;\nesac"),
		samePrint("case $i in\n1)\n\ta\n\t;;\n(esac)\n\tb\n\t;;\nesac"),
		samePrint("case $i in\n1)\n\ta\n\t;;\n(esac | 2)\n\tb\n\t;;\nesac"),
		samePrint("case $i in\n1)\n\ta\n\t;;\n2 | esac)\n\tb\n\t;;\nesac"),
		// The optional "(" before case patterns is kept only if all items use it.
		samePrint("case $i in (1 | 2) a ;; (*) b ;; esac"),
		samePrint("case $i in\n#c\n(1)\n\ta\n\t;;\n(esac | 2)\n\tb\n\t;;\nesac"),
		{
			"case $i in\n(1) a ;;\n2) b ;;\n(3) c ;;\nesac",
			"case $i in\n1) a ;;\n2) b ;;\n3) c ;;\nesac",
		},
		{
			"case $i in\n(esac) a ;;\n(2) b ;;\n3) c ;;\nesac",
			"case $i in\n(esac) a ;;\n2) b ;;\n3) c ;;\nesac",
		},
		samePrint("case $i in (\\\n\t1) a ;; (2) b ;; esac"),
		{
			"case $i in (\\\n1) a ;; 2) b ;; esac",
			"case $i in\n1) a ;; 2) b ;; esac",
		},
	}},
	{name: "Tests", cases: []printCase{
		samePrint("[[ (a =~ b$) ]]"),
		// mksh fails to parse "((" in a test.
		{
			"[[ a && ((b || c) && d) ]]",
			"[[ a && ( (b || c) && d) ]]",
		},
		{
			"[[ ( (a && b) || c) && ( (d)) ]]",
			"[[ ( (a && b) || c) && ( (d)) ]]",
		},
		samePrint("[[ (! (a) || b) ]]"),
		samePrint("[[ (\n\t(a) || b) ]]"),
		samePrint("[[ a &&\n\tb ]]"),
		samePrint("[[ a ||\n\tb ]]"),
		{
			"[[ -f \\\n\tfoo ]]",
			"[[ -f foo ]]",
		},
		{
			"[[ foo \\\n\t-ef \\\n\tbar ]]",
			"[[ foo -ef bar ]]",
		},
		{
			"[[ a && \\\nb \\\n && c ]]",
			"[[ a &&\n\tb &&\n\tc ]]",
		},
		{
			"[[ a\n]]; foo",
			"[[ a ]]\nfoo",
		},
		{
			"[[ a\n]] # comment",
			"[[ a ]] # comment",
		},
		{
			"[[ a ]] &&\n# 1\n[[ b && $(c) == d ||\n# 2\ne || f ||\n# 3\ng ]]",
			"[[ a ]] &&\n\t# 1\n\t[[ b && $(c) == d ||\n\t\t# 2\n\t\te || f ||\n\t\t# 3\n\t\tg ]]",
		},
		{
			"x && [[ a ||\n#c\nb ]]",
			"x && [[ a ||\n\t#c\n\tb ]]",
		},
		{
			"[[ a ||\n# c\n$(b) ]]",
			"[[ a ||\n\t# c\n\t$(b) ]]",
		},
		// The comments before "&&", "||", and ")", and after "!", stay in place.
		{
			"[[ -n a # c\n\t&& -n b ]]",
			"[[ -n a # c\n\t&& -n b ]]",
		},
		{
			"time [[ -n a # c\n\t&& -n b ]]",
			"time [[ -n a # c\n\t&& -n b ]]",
		},
		{
			"[[ -n a # c\n\t|| (-n b # d\n\t) ]]",
			"[[ -n a # c\n\t|| (-n b # d\n\t) ]]",
		},
		{
			"[[ ! # c\n\t-n a ]]",
			"[[ ! # c\n\t-n a ]]",
		},
		{
			"[[ (a\n) && b ]]",
			"[[ (a) && b ]]",
		},
		samePrint("{\n\t[[ a || b ]]\n}"),
	}},
	{name: "Arithmetic", cases: []printCase{
		{
			"((a\n)) && b",
			"((a)) && b",
		},
		{
			"((a\n)) # comment",
			"((a)) # comment",
		},
		{
			"((a + (1\n) + 2))",
			"((a + (1) + 2))",
		},
		// Newlines need no escaping within "((" and "$((",
		// but they do within array indices and slices.
		{
			"((\n a > 2\n &&\n a < 10\n)) && echo in range",
			"((\na > 2 &&\na < 10)) && echo in range",
		},
		{
			"if x; then\n((a &&\nb))\nfi",
			"if x; then\n\t((a &&\n\tb))\nfi",
		},
		{
			"echo $((a +\n\tb)) \"$((c,\n\td))\"",
			"echo $((a +\nb)) \"$((c,\nd))\"",
		},
		{
			"for ((i = 0;\n\ti < 3;\n\ti++)); do\n\tfoo\ndone",
			"for ((i = 0;\ni < 3;\ni++)); do\n\tfoo\ndone",
		},
		{
			"echo $((a[b +\nc] +\nd)) ${a[b +\nc]} ${a:b +\nc}",
			"echo $((a[b + \\\nc] +\nd)) ${a[b + \\\nc]} ${a:b+ \\\nc}",
		},
		{
			"echo ${a[$((b +\nc))]}\na[$((b +\nc))]=x",
			"echo ${a[$((b + \\\nc))]}\na[$((b + \\\n\tc))]=x",
		},
		// Each let argument is a single word, which spaces would split.
		{
			"let a+\\\nb y=e[f+\\\ng] a[i+1]=x",
			"let a+b y=e[f+g] a[i+1]=x",
		},
		{
			"f() {\n\tlet a+\\\nb x=$((c +\nd))\n}",
			"f() {\n\tlet a+b x=$((c + d))\n}",
		},
		samePrint("let x=16#ff # one\n\nlet y=2 #two"),
		samePrint("let a=1/0 2>/dev/null"),
		{
			"echo $((a +\n-b)) $((\n(a + b))) $((\n! a)) $((-\n-a))",
			"echo $((a +\n-b)) $((\n(a + b))) $((\n! a)) $((-\n-a))",
		},
		samePrint("((foo++)) || bar"),
		samePrint("(()) && a | b # c\n(()) >f"),
		{
			"(( ! 0 )) && echo true",
			"((! 0)) && echo true",
		},
		// Adjacent signs must not merge into "--" or "++".
		{
			"echo $(( - -a )) $(( + +a )) $(( - --a )) $(( -+a )) ${s: - -1:1 - -1} ${s: --a} ${s: ++a}",
			"echo $((- -a)) $((+ +a)) $((- --a)) $((-+a)) ${s: - -1:1- -1} ${s: --a} ${s: ++a}",
		},
	}},
	{name: "Arrays", cases: []printCase{
		{
			"a=(\nb\nc\n) b=c",
			"a=(\n\tb\n\tc\n) b=c",
		},
		samePrint("a=(\n\t#before\n\tb #inline\n)"),
		samePrint("a=(\n\tb #foo\n\tc #bar\n)"),
		samePrint("a=(\n\tb\n\n\t#foo\n\t#bar\n\tc\n)"),
		samePrint("a=(\n\t#foo\n\t#bar\n\tc\n)"),
		samePrint("a=(\n\t#lone\n)"),
		samePrint("a=(\n\n)"),
		samePrint("a=(\n\tx\n\n\ty\n)"),
		{"a=($(b)\nc)", "a=($(b)\n\tc)"},
		{"a=(`b`\nc)", "a=($(b)\n\tc)"},
		{"a=(\"$(b)\" <(c)\nd\n$(e))", "a=(\"$(b)\" <(c)\n\td\n\t$(e))"},
		samePrint("a=(${b}\n\tc)"),
		samePrint("a=($(b)\n)"),
		samePrint("a=(\n\t$(b)\n\tc\n)"),
		{
			"array=('one'\n\t\t# 'two'\n\t\t'three')",
			"array=('one'\n\t# 'two'\n\t'three')",
		},
		samePrint("${array[dash - string]}"),
		samePrint("array[dash - string]=123"),
		samePrint("${arr[0,1]}"),
		samePrint("arr[0,1]=x"),
		// Tab indentation does not align array elements.
		{"arr=(one\ntwo)", "arr=(one\n\ttwo)"},
	}},
	{name: "Comments", cases: []printCase{
		{"# foo \n # bar\t", "# foo\n# bar"},
		samePrint("#"),
		samePrint("#c1\\\n#c2"),
		samePrint("#\\\n#"),
		{"#\\\r\n#", "#\\\n#"},
		{"foo #\\\r\nbar", "foo #\\\nbar"},
		samePrint("{\n\tfoo\n\t# bar \\\n}"),
		samePrint("a=b # inline\nbar"),
		samePrint("a=$(b) # inline"),
		samePrint("foo # inline\n# after"),
		{
			"a\n\n\n# etc\nb",
			"a\n\n# etc\nb",
		},
		{
			"{\nbar\n# extra\n}",
			"{\n\tbar\n\t# extra\n}",
		},
		{
			"(\nbar\n# extra\n)",
			"(\n\tbar\n\t# extra\n)",
		},
		{
			"for a in 1 2\ndo\n\t# bar\n\tx\ndone",
			"for a in 1 2; do\n\t# bar\n\tx\ndone",
		},
		samePrint("#before\nfoo | bar"),
		samePrint("#before\nfoo && bar"),
		samePrint("foo | bar # inline"),
		samePrint("foo && bar # inline"),
		samePrint("foo `# inline` \\\n\tbar"),
		{">a`# inline` \\\nfoo", ">a`# inline` foo"},
		samePrint("< <(\n\t# one\n\tfoo\n\t# two\n) bar"),
		samePrint("foo bar # one\nif a; then\n\tb\nfi # two"),
		{
			"# foo\n\n\nbar",
			"# foo\n\nbar",
		},
		{
			"# foo\n\n\nbar\nbaz",
			"# foo\n\nbar\nbaz",
		},
		samePrint("#foo\n#\n#bar"),
		{
			"(0 #\n0)#\n0",
			"(\n\t0 #\n\t0\n) #\n0",
		},
		samePrint("a | #c1\n\t(\n\t\tb\n\t)"),
		samePrint("a | #c1\n\t{\n\t\tb\n\t}"),
		samePrint("a | #c1\n\tif b; then\n\t\tc\n\tfi"),
		samePrint("a | #c1\n\t#c2\n\t#c3\n\tb"),
		samePrint("a && #c1\n\t(\n\t\tb\n\t)"),
		// A trailing comment may follow an escaped newline.
		samePrint("foo \\\n\tbar \\\n\t# comment\n\nbaz"),
		samePrint("foo \\\n\t# comment\nbar"),
		samePrint("{\n\tfoo \\\n\t\tbar \\\n\t\t# comment\n}"),
		samePrint("case x in\na)\n\tfoo \\\n\t\t# comment\n\t;;\nesac"),
		samePrint("foo >bar \\\n\t# comment"),
		samePrint("foo & \\\n\t# comment"),
		samePrint("f() { foo; } \\\n\t# comment"),
		samePrint("foo &&\n\tbar \\\n\t# comment"),
		samePrint("foo |\n\tbar \\\n\t# comment"),
		samePrint("cat <<EOF \\\n\t# comment\nbody\nEOF"),
		samePrint("<<EOF \\\n\t# comment\nbody\nEOF"),
		{
			"foo <<EOF \\\n\tbar \\\n\t# comment\nbody\nEOF",
			"foo \\\n\tbar <<EOF \\\n\t# comment\nbody\nEOF",
		},
		{
			"foo; \\\n\t# comment",
			"foo \\\n\t# comment",
		},
		{
			"foo \\\n\\\n\t\t# comment",
			"foo \\\n\t# comment",
		},
		{
			"foo && \\\n\t# comment\n\tbar",
			"foo &&\n\t# comment\n\tbar",
		},
		{
			"a=(x \\\n\t# comment\n)",
			"a=(x\n\t# comment\n)",
		},
		samePrint("if foo; then\n\tbar\n\t# comment\nfi"),
		samePrint("if foo; then\n\tbar\n# else commented out\nfi"),
		samePrint("if foo; then\n\tx\nelse\n\tbar\n\t# comment\nfi"),
		samePrint("if foo; then\n\tx\n#comment\nelse\n\ty\nfi"),
		samePrint("if foo; then\n\tx\n\t#comment\nelse\n\ty\nfi"),
		{
			"if foo; then\n\tx\n#a\n\t#b\n\t#c\nelse\n\ty\nfi",
			"if foo; then\n\tx\n\t#a\n\t#b\n\t#c\nelse\n\ty\nfi",
		},
		samePrint("if foo; then\n\tx\nelse #comment\n\ty\nfi"),
		samePrint("if foo; then\n\tx\n#comment\nelif bar; then\n\ty\nfi"),
		samePrint("if foo; then\n\tx\n\t#comment\nelif bar; then\n\ty\nfi"),
		samePrint("case i in\nx)\n\ta\n\t;;\n#comment\ny) ;;\nesac"),
		samePrint("case i in\nx)\n\ta\n\t;;\n\t#comment\ny) ;;\nesac"),
		{
			"case i in\nx)\n\ta\n\t;;\n\t#a\n#b\n\t#c\ny) ;;\nesac",
			"case i in\nx)\n\ta\n\t;;\n\t#a\n\t#b\n\t#c\ny) ;;\nesac",
		},
		samePrint("#comment\n>redir"),
	}},
	{name: "InlineComments", cases: []printCase{
		{
			"if foo # inline\nthen\n\tbar\nfi",
			"if foo; then # inline\n\tbar\nfi",
		},
		{
			"x && for i in a # c\ndo :; done",
			"x && for i in a; do # c\n\t:\ndone",
		},
		{
			"time for i in a # c\ndo :; done",
			"time for i in a; do # c\n\t:\ndone",
		},
		{
			"coproc for i in a # c\ndo :; done",
			"coproc for i in a; do # c\n\t:\ndone",
		},
		samePrint("time foo <<EOF # c\nbody\nEOF"),
		{
			"for foo in a b # inline\ndo\n\tbar\ndone",
			"for foo in a b; do # inline\n\tbar\ndone",
		},
		{
			"if x # inline\nthen bar; fi",
			"if x; then # inline\n\tbar\nfi",
		},
		{
			"for i in a b # inline\ndo bar; done",
			"for i in a b; do # inline\n\tbar\ndone",
		},
		{
			"for i #a\n\tin 1; do #b\nx\ndone",
			"for i    #a\nin 1; do #b\n\tx\ndone",
		},
		// Any shell allows a comment before "in".
		samePrint("select i # c\nin a b; do foo; done"),
		// Joining "in" does not make the header span multiple lines.
		{
			"for i\nin a b\ndo foo; done",
			"for i in a b; do foo; done",
		},
		{
			"for i \\\nin a \\\nb\ndo foo; done",
			"for i in a \\\n\tb\ndo foo; done",
		},
		// A comment after the words stays out of a command substitution.
		samePrint("for i in $(\n\tfoo\n) # c\ndo bar; done"),
		{
			"foo() # inline\n{\n\tbar\n}",
			"foo() { # inline\n\tbar\n}",
		},
		{
			"foo() #before\n(\n\tbar #inline\n)",
			"foo() ( #before\n\tbar #inline\n)",
		},
		{
			"foo() (#before\n\tbar #inline\n)",
			"foo() ( #before\n\tbar #inline\n)",
		},
		{
			"foo()\n#before-1\n(#before-2\n\tbar #inline\n)",
			"foo() ( #before-1\n\t#before-2\n\tbar #inline\n)",
		},
		{
			"(#before\n\tbar #inline\n)",
			"( #before\n\tbar #inline\n)",
		},
		{
			"(\n#before\n\tbar #inline\n)",
			"(\n\t#before\n\tbar #inline\n)",
		},
		{
			"foo=$(#before\n\tbar #inline\n)",
			"foo=$( #before\n\tbar #inline\n)",
		},
		{
			"foo=`#before\nbar`",
			"foo=$( #before\n\tbar\n)",
		},
	}},
	{name: "Alignment", cases: []printCase{
		{
			"foo\nbar  # extra",
			"foo\nbar # extra",
		},
		{
			"foo # 1\nfooo # 2\nfo # 3",
			"foo  # 1\nfooo # 2\nfo   # 3",
		},
		{
			" foo # 1\n fooo # 2\n fo # 3",
			"foo  # 1\nfooo # 2\nfo   # 3",
		},
		{
			"foo   # 1\nfooo  # 2\nfo    # 3",
			"foo  # 1\nfooo # 2\nfo   # 3",
		},
		{
			"foooooa\nfoo # 1\nfooo # 2\nfo # 3\nfooooo",
			"foooooa\nfoo  # 1\nfooo # 2\nfo   # 3\nfooooo",
		},
		{
			"foo\nbar\nfoo # 1\nfooo # 2",
			"foo\nbar\nfoo  # 1\nfooo # 2",
		},
		samePrint("foobar # 1\nfoo\nfoo # 2"),
		samePrint("foobar # 1\n#foo\nfoo # 2"),
		samePrint("foobar # 1\n\nfoo # 2"),
		{
			"foo # 2\nfoo2 bar # 1",
			"foo      # 2\nfoo2 bar # 1",
		},
		{
			"foo bar # 1\n! foo # 2",
			"foo bar # 1\n! foo   # 2",
		},
		samePrint("aa #b\nc  #d\ne\nf #g"),
		{
			"{ a; } #x\nbbb #y\n{ #z\nc\n}",
			"{ a; } #x\nbbb    #y\n{      #z\n\tc\n}",
		},
		{
			"foo; foooo # 1",
			"foo\nfoooo # 1",
		},
		{
			"aaa; b #1\nc #2",
			"aaa\nb #1\nc #2",
		},
		{
			"a #1\nbbb; c #2\nd #3",
			"a #1\nbbb\nc #2\nd #3",
		},
		samePrint("aa #c1\n{  #c2\n\tb\n}"),
		{
			"aa #c1\n{ b; c; } #c2",
			"aa #c1\n{\n\tb\n\tc\n} #c2",
		},
		samePrint("a #c1\n'b\ncc' #c2"),
		// The tabwriter treats tabs, vertical tabs, and formfeeds as cell and
		// line terminators, so literals and comments must escape them.
		samePrint("echo 'a\vb\fc' #c1"),
		samePrint("echo a #x\vy\fz"),
		samePrint("echo `#a\tb`"),
		// Comments are only aligned with those on adjacent lines at the same
		// indentation level, so not with those inside a block.
		{
			"{ #c1\nfoobar #c2\n}",
			"{ #c1\n\tfoobar #c2\n}",
		},
		{
			"if a; then #c1\nfoobar #c2\nfi",
			"if a; then #c1\n\tfoobar #c2\nfi",
		},
		{
			"{\nfoo #c1\n} #c2",
			"{\n\tfoo #c1\n} #c2",
		},
		{
			"f() {\nfoo #c1\n} #c2",
			"f() {\n\tfoo #c1\n} #c2",
		},
		{
			"(\nfoo #c1\n) #c2",
			"(\n\tfoo #c1\n) #c2",
		},
		{
			"a=$(\nfoo #c1\n) #c2",
			"a=$(\n\tfoo #c1\n) #c2",
		},
		{
			"a=(\nb #c1\n) #c2",
			"a=(\n\tb #c1\n) #c2",
		},
		{
			"if a; then\nfoo #c1\nfi #c2",
			"if a; then\n\tfoo #c1\nfi #c2",
		},
		{
			"if a; then\nfoobar #c1\nelse #c2\nb\nfi",
			"if a; then\n\tfoobar #c1\nelse #c2\n\tb\nfi",
		},
		{
			"for a; do\nfoobar #c1\ndone #c2",
			"for a; do\n\tfoobar #c1\ndone #c2",
		},
		{
			"a <(\nfoo #c1\n) #c2",
			"a <(\n\tfoo #c1\n) #c2",
		},
		{
			"{\nfoo #c1\n} #c2\nfoobar #c3",
			"{\n\tfoo #c1\n}      #c2\nfoobar #c3",
		},
		{
			"for a; do\nif b; then\nfoobar #c1\nfi #c2\ndone #c3",
			"for a; do\n\tif b; then\n\t\tfoobar #c1\n\tfi #c2\ndone #c3",
		},
		// Case items are not indented by default, so they align with `esac`.
		{
			"case a in\nb) foo;; #c1\nesac #c2",
			"case a in\nb) foo ;; #c1\nesac      #c2",
		},
		// `;;` is indented like the body, so it aligns with it.
		samePrint("case a in\nb)\n\tfoo #c1\n\t;;  #c2\nesac"),
		// Nor with those in a heredoc body.
		{
			"{\nfoooooooo <<EOF #c0\n$({ #c1\na\n})\nEOF\n}",
			"{\n\tfoooooooo <<EOF #c0\n$({ #c1\n\t\ta\n\t})\nEOF\n}",
		},
		samePrint("'foo\tbar'\n'foooo\tbar'"),
		samePrint("\"foo\tbar\"\n\"foooo\tbar\""),
		samePrint("foo\\\tbar\nfoooo\\\tbar"),
		samePrint("#foo\tbar\n#foooo\tbar"),
	}},
	// Formatting which only arises with zsh syntax.
	{name: "Zsh", lang: LangZsh, cases: []printCase{
		{"{ foo; } always\n{ bar; }", "{ foo; } always { bar; }"},
		{"{ foo; } always # c\n{ bar; }", "{ foo; } always { # c\n\tbar\n}"},
		{"{ foo; } always # c\n{}", "{ foo; } always { # c\n}"},
		{"{ foo; } always # c\n{ }", "{ foo; } always { # c\n}"},
		samePrint("if a & then; fi"),
		samePrint("while a & do; done"),
		samePrint("coproc foo | bar"),
		{"coproc foo |\nbar &&\nbaz", "coproc foo |\n\tbar &&\n\tbaz"},
		{"coproc foo | # c\nbar", "coproc foo | # c\n\tbar"},
		{"coproc { foo; bar; } | baz", "coproc {\n\tfoo\n\tbar\n} | baz"},
		{"repeat 3\n\n\nfoo", "repeat 3; do foo; done"},
		{"repeat 3 # c\n\nfoo", "repeat 3; do # c\n\tfoo\ndone"},
		{"repeat 3\n# c", "repeat 3; do; done\n# c"},
		samePrint("repeat $(\n\tfoo\n) # c\ndo bar; done"),
		{"{ repeat 3\n# c\n}", "{\n\trepeat 3; do; done\n\t# c\n}"},
		{"for i (a b) foo", "for i (a b); do foo; done"},
		{"for i (a b) # c\nfoo", "for i (a b); do # c\n\tfoo\ndone"},
		{"for i (a b) {\nfoo\n}", "for i (a b); do\n\tfoo\ndone"},
		{"for i (\na b\n  c\n) foo", "for i (\n\ta b\n\tc\n); do foo; done"},
		{"for i (a # c\nb) foo", "for i (a # c\n\tb); do foo; done"},
		{"for i (\na # c1\n# c2\nb\n\n# c3\n) foo", "for i (\n\ta # c1\n\t# c2\n\tb\n\n\t# c3\n); do foo; done"},
		{"select i (a # c1\nb) { # c2\nfoo; }", "select i (a # c1\n\tb); do # c2\n\tfoo\ndone"},
		{"for i (\na # c1\nb\n) # c2\nfoo", "for i (\n\ta # c1\n\tb\n); do # c2\n\tfoo\ndone"},
		{"for i ( # c\n) foo", "for i ( # c\n); do foo; done"},
		{"for i ( ) foo", "for i ( ); do foo; done"},
		{"for i () foo", "for i; do () foo; done"},
		{"foreach i (a b) # c\nfoo # d\n# e\nend # f", "for i (a b); do # c\n\tfoo # d\n\t# e\ndone # f"},
		{"foreach i (a b)\n# c\nfoo\nend", "for i (a b); do\n\t# c\n\tfoo\ndone"},
		{"foreach i (a\nb)\nfoo\nend", "for i (a\n\tb); do\n\tfoo\ndone"},
		{
			"foreach i (\na\n# c\nb # d\n) # e\nfoo\nend",
			"for i (\n\ta\n\t# c\n\tb # d\n); do # e\n\tfoo\ndone",
		},
		{"for i (a # c\nb)", "for i (a # c\n\tb); do; done"},
		{"while ((x)) foo # c", "while ((x)); do foo; done # c"},
		{"while ((x)) { # c\nfoo\n}", "while ((x)); do # c\n\tfoo\ndone"},
		samePrint("echo ${a:s/x\ty/z/} ${a:s/x\fy/z/}"),
		samePrint("echo ${a[(ws:\t:)1]} ${a[(ws:\v:)1]}"),
		samePrint("function a\vb { :; }"),
		{"function f\n(foo)", "function f() (foo)"},
		{"function f\n! (foo)", "function f() ! (foo)"},
		{"function f\necho foo", "function f() echo foo"},
		{"function\n(foo)", "function() (foo)"},
		// Only zsh allows comments around these operators.
		samePrint("[[ a # c\n\t== b ]]"),
		samePrint("[[ a == # c\n\tb ]]"),
		samePrint("[[ a == # c1\n\t# c2\n\tb     # c3\n\t&& -n # c4\n\tc     # c5\n]]"),
	}},
	{name: "ZshMinify", lang: LangZsh, opts: []PrinterOption{Minify(true)}, cases: []printCase{
		{"if a & then; elif b & then; else; fi", "if a&then;elif b&then;else;fi"},
		{"while a & do; done", "while a&do;done"},
		{"echo ${${x:-$((a +\nb))}}", "echo ${${x:-$((a+b))}}"},
		{"repeat \"$(\n\tfoo\n)\"\ndo\n\tbar\ndone", "repeat \"$(foo)\";do\nbar\ndone"},
		// zsh reads $# followed by a parameter name as a length, like $#x.
		{"echo ${#}x ${#}0 ${#}* ${#}-x ${#}?x ${#}+x", "echo ${#}x ${#}0 ${#}* ${#}-x ${#}?x $#+x"},
		{"echo $(( $# * 2 )) $(( $# - 1 )) $(( ${#} ? 1 : 2 )) $(( 1 + $# - 1 )) $(( $# + 1 ))", "echo $(($# *2)) $(($# -1)) $(($# ?1:2)) $((1+$# -1)) $(($#+1))"},
	}},
	// Formatting which only arises with mksh syntax.
	{name: "Mksh", lang: LangMirBSDKorn, cases: []printCase{
		samePrint("((# a)) && echo $((# b))"),
		samePrint("((#\na)) && echo $((#\nb))"),
	}},
	{name: "MkshMinify", lang: LangMirBSDKorn, opts: []PrinterOption{Minify(true)}, cases: []printCase{
		// An empty block must not become the command `{}`.
		samePrint("{ }"),
		{"f() { }", "f(){ }"},
		samePrint("${ } ${| }"),
	}},
	// Formatting which only arises with Bats syntax.
	{name: "Bats", lang: LangBats, cases: []printCase{
		{
			"@test x for i in a # c\ndo :; done",
			"@test x for i in a; do # c\n\t:\ndone",
		},
	}},
	{name: "Indent2", opts: []PrinterOption{Indent(2)}, cases: []printCase{
		{
			"{\nfoo \\\nbar\n}",
			"{\n  foo \\\n    bar\n}",
		},
		{
			"if foo; then # inline1\nbar # inline2\n# withfi\nfi",
			"if foo; then # inline1\n  bar # inline2\n# withfi\nfi",
		},
		{
			"{\nfoo #c1\n} #c2",
			"{\n  foo #c1\n} #c2",
		},
		// Array elements are aligned with a first element which follows
		// the opening parenthesis, and indented otherwise.
		{
			"array=('one'\n    # 'two'\n    'three')",
			"array=('one'\n       # 'two'\n       'three')",
		},
		// The body and closing line of a <<- heredoc keep their leading tabs.
		{
			"{\n\tfoo <<-EOF\n\t\tbar\n\tEOF\n}",
			"{\n  foo <<-EOF\n\t\tbar\n\tEOF\n}",
		},
		{
			"{\n\tfoo <<-'EOF'\n\tEOF\n}",
			"{\n  foo <<-'EOF'\n\tEOF\n}",
		},
	}},
	{name: "Indent4", opts: []PrinterOption{Indent(4)}, cases: []printCase{
		{
			"{\nfoo \\\nbar\n}",
			"{\n    foo \\\n        bar\n}",
		},
		{
			"arr=(one two\nthree\n# last\n)",
			"arr=(one two\n     three\n     # last\n)",
		},
		{
			"arr=(\none\ntwo\n)",
			"arr=(\n    one\n    two\n)",
		},
		{
			"if foo; then\ndeclare -a arr=([a]=b # c1\n[c]=d)\nfi",
			"if foo; then\n    declare -a arr=([a]=b # c1\n                    [c]=d)\nfi",
		},
		{
			"echo ñandú && arr=(one\ntwo)",
			"echo ñandú && arr=(one\n                   two)",
		},
		{
			"x=$(foo\nbar) arr=(one\ntwo)",
			"x=$(\n    foo\n    bar\n) arr=(one\n       two)",
		},
		{
			"arr=(one $(\nfoo\n) two\nthree)",
			"arr=(one $(\n    foo\n) two\n     three)",
		},
		{
			"arr=(one $(inner=(two\nthree))\nfour)",
			"arr=(one $(inner=(two\n                  three))\n     four)",
		},
		// Lines within an element which starts an aligned line
		// are indented relative to it.
		{
			"arr=(one\n$(foo\nbar) two\nthree)",
			"arr=(one\n     $(\n         foo\n         bar\n     ) two\n     three)",
		},
		// A tab of unknown width or a very long line before the parenthesis
		// keeps the elements indented, as does tab indentation.
		{
			"echo '\t' && arr=(one\ntwo)",
			"echo '\t' && arr=(one\n    two)",
		},
		{
			"echo " + strings.Repeat("x", 3000) + " && arr=(one\ntwo)",
			"echo " + strings.Repeat("x", 3000) + " && arr=(one\n    two)",
		},
	}},
	{name: "BinaryNextLine", opts: []PrinterOption{BinaryNextLine(true)}, cases: []printCase{
		// An operator cannot follow a heredoc body, so it stays before one.
		{
			"foo <<EOF &&\nl1\nEOF\nbar",
			"foo <<EOF &&\nl1\nEOF\n\tbar",
		},
		{
			"foo <<EOF |\nl1\nEOF\nbar |\nbaz",
			"foo <<EOF |\nl1\nEOF\n\tbar \\\n\t| baz",
		},
		{
			"foo <<EOF | bar |\nl1\nEOF\nbaz",
			"foo <<EOF | bar |\nl1\nEOF\n\tbaz",
		},
		{
			"foo <<EOF |\nEOF\nbar",
			"foo <<EOF |\nEOF\n\tbar",
		},
		{
			"foo <<EOF | # c\nl1\nEOF\nbar",
			"foo <<EOF | # c\nl1\nEOF\n\tbar",
		},
		{
			"foo <<EOF \\\n| bar\nl1\nEOF",
			"foo <<EOF \\\n\t| bar\nl1\nEOF",
		},
		// A heredoc without a closing word ends at EOF.
		{
			"foo <<EOF \\\n| bar",
			"foo <<EOF \\\n\t| bar\nEOF",
		},
		samePrint("a \\\n\t&& b"),
		samePrint("a \\\n\t&& b\nc"),
		{
			"{\n(a \\\n&& b)\nc\n}",
			"{\n\t(a \\\n\t\t&& b)\n\tc\n}",
		},
		{
			"a && b \\\n&& c",
			"a && b \\\n\t&& c",
		},
		{
			"a \\\n&& $(b) && c \\\n&& d",
			"a \\\n\t&& $(b) && c \\\n\t&& d",
		},
		{
			"a \\\n&& b\nc \\\n&& d",
			"a \\\n\t&& b\nc \\\n\t&& d",
		},
		{
			"a | {\nb \\\n| c\n}",
			"a | {\n\tb \\\n\t\t| c\n}",
		},
		{
			"a \\\n\t&& if foo; then\nbar\nfi",
			"a \\\n\t&& if foo; then\n\t\tbar\n\tfi",
		},
		samePrint("a \\\n\t&& b && c \\\n\t| d"),
		// An operand following a continuation line, such as the last operand
		// of a split chain, is indented like that line.
		{
			"a \\\n&& b && {\nc\n}",
			"a \\\n\t&& b && {\n\t\tc\n\t}",
		},
		{
			"a \\\n&& b && {\nc\n} \\\n&& d",
			"a \\\n\t&& b && {\n\t\tc\n\t} \\\n\t&& d",
		},
		{
			"if foo \\\n&& bar\nthen\nbar\nfi",
			"if foo \\\n\t&& bar\nthen\n\tbar\nfi",
		},
		{
			"a |\nb |\nc",
			"a \\\n\t| b \\\n\t| c",
		},
		{
			"foo |\n# misplaced\nbar",
			"foo \\\n\t|\n\t# misplaced\n\tbar",
		},
		samePrint("{\n\tfoo\n\t#a\n\tbar\n} | etc"),
		{
			"foo &&\n#a1\n#a2\n$(bar)",
			"foo \\\n\t&&\n\t#a1\n\t#a2\n\t$(bar)",
		},
		{
			"{\n\tfoo\n\t#a\n} |\n# misplaced\nbar",
			"{\n\tfoo\n\t#a\n} \\\n\t|\n\t# misplaced\n\tbar",
		},
		samePrint("foo | bar\n#after"),
		{
			"a |\nb | #c2\nc",
			"a \\\n\t| b \\\n\t|\n\t#c2\n\tc",
		},
		{"a \\\n\t&", "a &"},
		{
			"[[ a\n\t|| b ]]",
			"[[ a \\\n\t|| b ]]",
		},
		{
			"[[ a &&\nb ]]",
			"[[ a \\\n\t&& b ]]",
		},
		{
			"[[ a ||\nb ||\nc ]]",
			"[[ a \\\n\t|| b \\\n\t|| c ]]",
		},
		{
			"if [[ a ||\nb ]]; then\nc\nfi",
			"if [[ a \\\n\t|| b ]]; then\n\tc\nfi",
		},
		samePrint("[[ a =~ b$\n\t|| c ]]"),
		samePrint("[[ a =~ $b\n\t|| c ]]"),
		samePrint("[[ -n a\n\t|| (b)\n\t|| c ]]"),
		// Bash and mksh reject an unescaped newline after a lone word in a test.
		{
			"[[ ! a &&\nb ||\nc ]]",
			"[[ ! a \\\n\t&& b \\\n\t|| c ]]",
		},
		{
			"[[ (a ||\n\nb) ]]",
			"[[ (a \\\n\t|| b) ]]",
		},
		{
			"[[ a || # foo\nb ]]",
			"[[ a || # foo\n\tb ]]",
		},
		{
			"[[ a # foo\n|| b ]]",
			"[[ a || # foo\n\tb ]]",
		},
		{
			"((a \\\n\t|| b))",
			"((a\n\t|| b))",
		},
		{
			"((a &&\nb))",
			"((a\n\t&& b))",
		},
		{
			"((a ||\nb ||\nc))",
			"((a\n\t|| b\n\t|| c))",
		},
		{
			"if ((a ||\nb)); then\nc\nfi",
			"if ((a\n\t|| b)); then\n\tc\nfi",
		},
		{
			"echo $((a +\nb))",
			"echo $((a\n\t+ b))",
		},
		samePrint("a \\\n\tb \\\n\tc \\\n\t# EOC"),
		samePrint("a \\\n\t| b \\\n\t| c \\\n\t# EOC"),
	}},
	// Continuation lines are indented by the indentation width.
	{name: "BinaryNextLineIndent2", opts: []PrinterOption{BinaryNextLine(true), Indent(2)}, cases: []printCase{
		{"{\nfoo &&\nbar |\nbaz\n}", "{\n  foo \\\n    && bar \\\n    | baz\n}"},
		{"if a \\\n&& b; then\nc \\\n|| d\nfi", "if a \\\n  && b; then\n  c \\\n    || d\nfi"},
		samePrint("f() {\n  x=$(a \\\n    && b)\n}"),
		{"{\n[[ a &&\nb ]]\n}", "{\n  [[ a \\\n    && b ]]\n}"},
	}},
	{name: "SwitchCaseIndent", opts: []PrinterOption{SwitchCaseIndent(true)}, cases: []printCase{
		{
			"case $i in\n1)\nfoo\n;;\nesac",
			"case $i in\n\t1)\n\t\tfoo\n\t\t;;\nesac",
		},
		{
			"case $i in\n1)\na\n;;\n2)\nb\n;;\nesac",
			"case $i in\n\t1)\n\t\ta\n\t\t;;\n\t2)\n\t\tb\n\t\t;;\nesac",
		},
		{
			"case $i in\n(1)\na\n;;\n(2)\nb\n;;\nesac",
			"case $i in\n\t(1)\n\t\ta\n\t\t;;\n\t(2)\n\t\tb\n\t\t;;\nesac",
		},
		samePrint("case $i in\n\t#foo\nesac"),
		samePrint("foo $(case a in b) c ;;\nesac)"),
		{
			"case a in\nb) case c in d) e ;;\nesac ;;\nesac",
			"case a in\n\tb) case c in d) e ;;\n\tesac ;;\nesac",
		},
		{
			"case a in\nb) foo;; #c1\nesac #c2",
			"case a in\n\tb) foo ;; #c1\nesac #c2",
		},
	}},
	{name: "SwitchCaseIndentIndent2", opts: []PrinterOption{SwitchCaseIndent(true), Indent(2)}, cases: []printCase{
		{"case $i in\n1)\nfoo\n;;\n2) bar;;\nesac", "case $i in\n  1)\n    foo\n    ;;\n  2) bar ;;\nesac"},
		{
			"{\ncase a in\nb) case c in d) e ;;\nesac ;;\nesac\n}",
			"{\n  case a in\n    b) case c in d) e ;;\n    esac ;;\n  esac\n}",
		},
	}},
	{name: "FunctionNextLine", opts: []PrinterOption{FunctionNextLine(true)}, cases: []printCase{
		samePrint("function f\n(foo)"),
		{
			"foo() { bar; }",
			"foo()\n{\n\tbar\n}",
		},
		{
			"foo()\n{ bar; }",
			"foo()\n{\n\tbar\n}",
		},
		{
			"foo()\n\n{\n\n\tbar\n}",
			"foo()\n{\n\n\tbar\n}",
		},
		{
			"function foo {\n\tbar\n}",
			"function foo\n{\n\tbar\n}",
		},
		{
			"function foo() {\n\tbar\n}",
			"function foo()\n{\n\tbar\n}",
		},
		{
			"{ foo() { bar; }; }",
			"{\n\tfoo()\n\t{\n\t\tbar\n\t}\n}",
		},
		{
			"a=$(foo() {\n\tbar\n})",
			"a=$(foo()\n{\n\tbar\n})",
		},
	}},
	{name: "BlockNextLine", opts: []PrinterOption{BlockNextLine(true)}, cases: []printCase{
		samePrint("for i # c\ndo\n\tfoo\ndone"),
		samePrint("select i # c\ndo\n\tfoo\ndone"),
		// Single-line statements are left alone.
		samePrint("foo() { bar; }"),
		samePrint("if a; then b; fi"),
		samePrint("if a; then b; else c; fi"),
		samePrint("while a; do b; done"),
		samePrint("for i in 1 2; do b; done"),
		{
			"foo() { bar; baz; }",
			"foo()\n{\n\tbar\n\tbaz\n}",
		},
		{
			"foo() {\n\tbar\n}",
			"foo()\n{\n\tbar\n}",
		},
		{
			"foo()\n{ bar; }",
			"foo()\n{\n\tbar\n}",
		},
		{
			"function foo {\n\tbar\n}",
			"function foo\n{\n\tbar\n}",
		},
		{
			"{ foo() { bar; baz; }; }",
			"{ foo()\n{\n\tbar\n\tbaz\n}; }",
		},
		{
			"{\n\tfoo() { bar; baz; }\n}",
			"{\n\tfoo()\n\t{\n\t\tbar\n\t\tbaz\n\t}\n}",
		},
		{
			"if a; then\n\tb\nfi",
			"if a\nthen\n\tb\nfi",
		},
		{
			"if a; then b; c; fi",
			"if a\nthen\n\tb\n\tc\nfi",
		},
		{
			"if a; then\n\tb\nelif c; then\n\td\nelse\n\te\nfi",
			"if a\nthen\n\tb\nelif c\nthen\n\td\nelse\n\te\nfi",
		},
		{
			"while a; do\n\tb\ndone",
			"while a\ndo\n\tb\ndone",
		},
		{
			"until a; do\n\tb\ndone",
			"until a\ndo\n\tb\ndone",
		},
		{
			"for i in 1 2; do\n\tb\ndone",
			"for i in 1 2\ndo\n\tb\ndone",
		},
		{
			"select i in 1 2; do\n\tb\ndone",
			"select i in 1 2\ndo\n\tb\ndone",
		},
		{
			"for i in 1 2 3; do if a; then b; c; fi; d; done",
			"for i in 1 2 3\ndo\n\tif a\n\tthen\n\t\tb\n\t\tc\n\tfi\n\td\ndone",
		},
		// A newline before a coproc's brace would change the program.
		samePrint("coproc foo {\n\tbar\n\tbaz\n}"),
		// Only function body braces are placed on their own line.
		samePrint("foo() (\n\tbar\n\tbaz\n)"),
		{
			"foo() if a; then\n\tb\n\tc\nfi",
			"foo() if a\nthen\n\tb\n\tc\nfi",
		},
		{
			"foo $(if a; then\n\tb\nfi)",
			"foo $(if a\nthen\n\tb\nfi)",
		},
		{
			"a=$(while b; do\n\tc\ndone)",
			"a=$(while b\ndo\n\tc\ndone)",
		},
		{
			"a=$(for b in c; do\n\td\ndone)",
			"a=$(for b in c\ndo\n\td\ndone)",
		},
		{
			"a=$(for b in $(c); do\n\td\ndone)",
			"a=$(for b in $(c)\ndo\n\td\ndone)",
		},
		{
			"a=$(foo() {\n\tbar\n})",
			"a=$(foo()\n{\n\tbar\n})",
		},
	}},
	{name: "BlockNextLineIndent2", opts: []PrinterOption{BlockNextLine(true), Indent(2)}, cases: []printCase{
		{"f() { a; b; }", "f()\n{\n  a\n  b\n}"},
		{"if a; then\nb\nelif c; then\nd\nfi", "if a\nthen\n  b\nelif c\nthen\n  d\nfi"},
		{"{\nfor i in 1 2; do\nb\ndone\n}", "{\n  for i in 1 2\n  do\n    b\n  done\n}"},
	}},
	{name: "SpaceRedirects", opts: []PrinterOption{SpaceRedirects(true)}, cases: []printCase{
		samePrint("echo foo bar > f"),
		samePrint("echo > f foo bar"),
		samePrint("echo >(cmd)"),
		samePrint("echo > >(cmd)"),
		samePrint("<< EOF\nfoo\nEOF"),
		samePrint("<<- EOF\n\t$(< foo)\nEOF"),
		samePrint("echo 2> f"),
		samePrint("echo foo bar >&1"),
		samePrint("echo 2<&1 foo bar"),
	}},
	{name: "KeepPadding", opts: []PrinterOption{KeepPadding(true)}, cases: []printCase{
		samePrint("echo foo bar"),
		samePrint("echo  foo   bar"),
		samePrint("a=b  c=d   bar"),
		samePrint("echo foo    >bar"),
		samePrint("echo foo    2>bar"),
		samePrint("{ foo;  }"),
		samePrint("a()   { foo; }"),
		samePrint("a   && b"),
		samePrint("a   | b"),
		samePrint("a |  b"),
		samePrint("{  a b c; }"),
		samePrint("foo    # x\nbaaar  # y"),
		samePrint("{ { a; }; }"),
		samePrint("{  a;  }"),
		samePrint("(  a   )"),
		samePrint("'foo\nbar'   # x"),
		// The escape bytes around the formfeed count as padding columns.
		{"'a\fb'   # x", "'a\fb' # x"},
		samePrint("{\n\tfoo\n}   >bar"),
		{"\tfoo", "foo"},
		{"  if foo; then bar; fi", "if   foo; then bar; fi"},
		samePrint("echo '★'  || true"),
		{
			"1234 || { x; y; }",
			"1234 || {\n\tx\n\ty\n}",
		},
		{
			"array=('one'\n\t\t# 'two'\n\t\t'three')",
			"array=('one'\n\t# 'two'\n\t'three')",
		},
	}},
	{name: "KeepPaddingIndent2", opts: []PrinterOption{KeepPadding(true), Indent(2)}, cases: []printCase{
		samePrint("array=('one'\n        # 'two'\n        'three')"),
		samePrint("    abc=123"),
		samePrint("foo \\\n  bar \\\n    baz"),
		samePrint("{\n  foo\n    bar\n}"),
		samePrint("# foo\n  # bar"),
	}},
	{name: "Minify", opts: []PrinterOption{Minify(true)}, cases: []printCase{
		samePrint("echo foo bar $a $(b)"),
		{
			"#comment",
			"",
		},
		{
			"foo #comment",
			"foo",
		},
		{
			"foo\n\nbar",
			"foo\nbar",
		},
		{
			"foo &",
			"foo&",
		},
		samePrint("foo >bar 2>baz <etc"),
		{
			"{\n\tfoo\n}",
			"{\nfoo\n}",
		},
		{
			"(\n\ta\n)\n(\n\tb\n\tc\n)",
			"(a)\n(b\nc)",
		},
		{
			"(\n\ta\n\t!\n)",
			"(a\n!;)",
		},
		{
			"case a in a) !; ;;& b) time; ;; esac",
			"case a in a)!; ;;&b)time;esac",
		},
		{
			"case a in a) foo & ;; b) bar \\\n; ;; c) baz \\\n; ;& d) ;; esac",
			"case a in a)foo&;;b)bar;;c)baz;&d)esac",
		},
		{"a 'b\nc' \\\n; d", "a 'b\nc'\nd"},
		{"a \\\n& b", "a&\nb"},
		{
			"$(\n\ta\n)\n$(\n\tb\n\tc\n)",
			"$(a)\n$(b\nc)",
		},
		{
			"f() { x; }",
			"f(){ x;}",
		},
		{
			"((1 + 2))",
			"((1+2))",
		},
		{
			"((\nfoo\n))",
			"((foo))",
		},
		{
			"(( ))\nfoo",
			"(())\nfoo",
		},
		{
			"((\na > 0\n&&\na < 10\n))",
			"((a>0&&a<10))",
		},
		{
			"((a > 0 &&\na < 10))",
			"((a>0&&a<10))",
		},
		{
			"echo $((a - -b)) $((a + +b)) $((a - --b)) $((a + -b))",
			"echo $((a- -b)) $((a+ +b)) $((a- --b)) $((a+-b))",
		},
		{
			"echo ${a[b +\nc]} ${s:1 +\n2} ${a[$((b +\nc))]}\nlet x=$((a +\nb))",
			"echo ${a[b+c]} ${s:1+2} ${a[$((b+c))]}\nlet x=$((a+b))",
		},
		{
			"echo $a ${b} ${c}-d ${e}f ${g}_h",
			"echo $a $b $c-d ${e}f ${g}_h",
		},
		{
			"echo ${0} ${3} ${10} ${22} ${1}0 ${1}a",
			"echo $0 $3 ${10} ${22} ${1}0 $1a",
		},
		{
			"case $a in\nx) c ;;\ny | z)\n\td\n\t;;\nesac",
			"case $a in\nx)c;;\ny|z)d\nesac",
		},
		{
			"{ case a in b) c ;; d) ;; esac; }",
			"{ case a in b)c;;d)esac;}",
		},
		{
			"case a in b) ;; esac",
			"case a in b)esac",
		},
		{
			"{ case a in b) ;; esac; }",
			"{ case a in b)esac;}",
		},
		{
			"case a in (esac) ;; esac",
			"case a in (esac) esac",
		},
		{
			"case a in (esac)\nesac",
			"case a in (esac)\nesac",
		},
		{
			"case a in (esac) b ;; c) ;; esac",
			"case a in (esac) b;;c)esac",
		},
		{
			"case a in (b) c ;; (esac) ;; esac",
			"case a in b)c;;(esac) esac",
		},
		{
			"a && b | c",
			"a&&b|c",
		},
		{
			"a &&\n\tb |\n\tc",
			"a&&b|c",
		},
		{
			"${0/${a}\\\n}",
			"${0/$a/}",
		},
		{
			"#!/bin/sh\necho 1\n#!/bin/sh\necho 2",
			"#!/bin/sh\necho 1\necho 2",
		},
		samePrint("#!/usr/bin/env\tsh\fx\necho"),
		samePrint("<<-EOF\n$(a|b)\nEOF"),
		// The closing line's leading tabs are dropped.
		{
			"{\n\tfoo <<-EOF\n\t\tbar\n\tEOF\n}",
			"{\nfoo <<-EOF\n\t\tbar\nEOF\n}",
		},
		{
			"a=$(\n\tcat <<'EOF'\n  hello\nEOF\n)",
			"a=$(cat <<'EOF'\n  hello\nEOF\n)",
		},
		{
			"(\n\tcat <<EOF\n hello\nEOF\n)",
			"(cat <<EOF\n hello\nEOF\n)",
		},
		samePrint("diff -y <(cat <<EOF\n1\n2\n3\nEOF\n) <(cat <<EOF\n1\n4\n3\nEOF\n)"),
		{
			"$(foo && (bar\nbaz) )",
			"$(foo&&(bar\nbaz) )",
		},
		{
			"( (foo)\n# c\n)",
			"( (foo) )",
		},
		{
			"(a\n); foo",
			"(a)\nfoo",
		},
		{
			"(a\n) 3>&1",
			"(a) 3>&1",
		},
		{
			"a=(b\n) >out",
			"a=(b) >out",
		},
		{
			"foo <<EOF \\\n\t# comment\nbody\nEOF",
			"foo <<EOF\nbody\nEOF",
		},
		// A substitution ending a loop's header on one line
		// does not move "do" to the next line.
		{
			"for i in \"$(\nfoo\n)\"\ndo\nbar\ndone",
			"for i in \"$(foo)\";do\nbar\ndone",
		},
		{
			"select i in a <(\nfoo\n) b\ndo\nbar\ndone",
			"select i in a <(foo) b;do\nbar\ndone",
		},
		{
			"case x # c\nin 1) foo ;; esac",
			"case x in 1)foo;esac",
		},
		{
			"[[ -n a # c\n&& (-n b # d\n) && ! # e\n-n c ]]",
			"[[ -n a &&\n(-n b) && ! -n c ]]",
		},
	}},
	{name: "SingleLine", opts: []PrinterOption{SingleLine(true)}, cases: []printCase{
		samePrint("echo foo bar $a $(b)"),
		samePrint("foo #comment"),
		{
			"foo\n\nbar",
			"foo; bar",
		},
		samePrint("foo &"),
		samePrint("foo >bar 2>baz <etc"),
		{
			"{\n\tfoo\n}",
			"{ foo; }",
		},
		{
			"(\n\ta\n)\n(\n\tb\n\tc\n)",
			"(a); (b; c)",
		},
		{
			"(\n\ta\n\t!\n)",
			"(a; !;)",
		},
		{
			"$(\n\ta\n)\n$(\n\tb\n\tc\n)",
			"$(a); $(b; c)",
		},
		samePrint("f() { x; }"),
		samePrint("((1 + 2))"),
		samePrint("echo $a ${b} ${c}-d ${e}f ${g}_h"),
		samePrint("echo ${0} ${3} ${10} ${22}"),
		{
			"case $a in\nx)c;;\ny|z)d\nesac",
			"case $a in x) c ;; y | z) d ;; esac",
		},
		samePrint("a && b | c"),
		{
			"a &&\n\tb |\n\tc",
			"a && b | c",
		},
		{
			"if\nfoo\nthen\nbar\nfi",
			"if foo; then bar; fi",
		},
		{
			"a \\\n >b",
			"a >b",
		},
		samePrint("<<-EOF\n\t$(a | b)\nEOF"),
		{
			"<<EOF\n$(a\nb)\nEOF",
			"<<EOF\n$(a; b)\nEOF",
		},
		{
			"<<-EOF\n\t$(a\n\tb)\nEOF",
			"<<-EOF\n\t$(a; b)\nEOF",
		},
		// The bodies of heredocs within a substitution end before it does.
		{
			"f <<-A\n\ta $(\n\t\tg <<-B\n\t\t\tb1\n\t\t\tb2\n\t\tB\n\t)\nA",
			"f <<-A\n\ta $(g <<-B\n\t\tb1\n\t\tb2\n\tB\n\t)\nA",
		},
		{
			"x <<-A\n\t$(cat <<-B\n\tfoo\n\tB\n\t)\nA\nfoo",
			"x <<-A; foo\n\t$(cat <<-B\n\t\tfoo\n\tB\n\t)\nA",
		},
		{
			"echo $(cat <<EOF\nfoo\nEOF\n); bar",
			"echo $(cat <<EOF\nfoo\nEOF\n); bar",
		},
		// Redirects after a heredoc stay on its line.
		{
			"echo $(cat <<EOF >out\nfoo\nEOF\n)",
			"echo $(cat <<EOF >out\nfoo\nEOF\n)",
		},
		{
			"echo $(cat <<A <<B\na\nA\nb\nB\n)",
			"echo $(cat <<A <<B\na\nA\nb\nB\n)",
		},
		{
			"<<EOF1\n$(\n\t<<EOF2\ninner\nEOF2\n)\nEOF1",
			"<<EOF1\n$(<<EOF2\ninner\nEOF2\n)\nEOF1",
		},
		// Empty lines are dropped.
		{"a\n\n# b\n\n# c\nd", "a;\n# b\n# c\nd"},
		{"$(\n\tcat <<EOF\nbody\nEOF\n\n)", "$(cat <<EOF\nbody\nEOF\n)"},
	}},
}

func TestPrintTables(t *testing.T) {
	t.Parallel()
	for _, table := range printTables {
		t.Run(table.name, func(t *testing.T) {
			t.Parallel()
			parser := NewParser(Variant(table.variant()), KeepComments(true))
			printer := NewPrinter(table.opts...)
			for i, tc := range table.cases {
				t.Run(fmt.Sprintf("%03d", i), func(t *testing.T) {
					printTest(t, parser, printer, tc.in, tc.want)
				})
				if strings.HasPrefix(tc.in, "#!") {
					continue // a shebang must be on the first line
				}
				t.Run(fmt.Sprintf("%03d-nl", i), func(t *testing.T) {
					printTest(t, parser, printer, "\n"+tc.in+"\n", tc.want)
				})
			}
		})
	}
}

func TestPrintConflictingOptions(t *testing.T) {
	t.Parallel()
	for _, opts := range [][]PrinterOption{
		{Minify(true), SingleLine(true)},
		{FunctionNextLine(true), BlockNextLine(true)},
	} {
		_, err := strPrint(NewPrinter(opts...), &File{})
		qt.Assert(t, qt.IsNotNil(err))
	}
}

func parsePath(tb testing.TB, path string) *File {
	f, err := os.Open(path)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	prog, err := NewParser(KeepComments(true)).Parse(f, "")
	if err != nil {
		tb.Fatal(err)
	}
	return prog
}

const canonicalPath = "canonical.sh"

func TestPrintMultiline(t *testing.T) {
	t.Parallel()
	prog := parsePath(t, canonicalPath)
	got, err := strPrint(NewPrinter(), prog)
	qt.Assert(t, qt.IsNil(err))

	wantBs, err := os.ReadFile(canonicalPath)
	qt.Assert(t, qt.IsNil(err))

	// If we're on Windows and it was set up to automatically replace LF
	// with CRLF, that might make this test fail. Just ignore \r characters.
	want := strings.ReplaceAll(string(wantBs), "\r", "")
	got = strings.ReplaceAll(got, "\r", "")
	qt.Assert(t, qt.Equals(got, want))
}

var errBadWriter = fmt.Errorf("write: expected error")

type badWriter struct{}

func (b badWriter) Write(p []byte) (int, error) { return 0, errBadWriter }

func TestWriteErr(t *testing.T) {
	t.Parallel()
	f := &File{Stmts: []*Stmt{
		{
			Redirs: []*Redirect{{
				Op:   RdrOut,
				Word: litWord("foo"),
			}},
			Cmd: &Subshell{},
		},
	}}
	err := NewPrinter().Print(badWriter{}, f)
	qt.Assert(t, qt.Equals(err, errBadWriter))
}

// printConfigs are the printer options with which [TestPrintRoundTrip]
// prints every test input.
var printConfigs = []printConfig{
	{"Default", nil},
	{"Indent2", []PrinterOption{Indent(2)}},
	{"BinaryNextLine", []PrinterOption{BinaryNextLine(true)}},
	{"SwitchCaseIndent", []PrinterOption{SwitchCaseIndent(true)}},
	{"SpaceRedirects", []PrinterOption{SpaceRedirects(true)}},
	{"Minify", []PrinterOption{Minify(true)}},
	{"SingleLine", []PrinterOption{SingleLine(true)}},
	{"FunctionNextLine", []PrinterOption{FunctionNextLine(true)}},
	{"BlockNextLine", []PrinterOption{BlockNextLine(true)}},
	{"All", []PrinterOption{
		Indent(2), BinaryNextLine(true), SwitchCaseIndent(true),
		SpaceRedirects(true), BlockNextLine(true),
	}},
	{"AllMinify", []PrinterOption{
		Indent(2), BinaryNextLine(true), SwitchCaseIndent(true),
		SpaceRedirects(true), FunctionNextLine(true), Minify(true),
	}},
	{"BinaryNextLineSingleLine", []PrinterOption{BinaryNextLine(true), SingleLine(true)}},
	{"KeepPadding", []PrinterOption{KeepPadding(true)}},
}

type printConfig struct {
	name string
	opts []PrinterOption
}

// TestPrintRoundTrip checks every input of the parser and printer tests
// with [checkPrint] under each of [printConfigs].
func TestPrintRoundTrip(t *testing.T) {
	t.Parallel()
	for _, cfg := range printConfigs {
		t.Run(cfg.name, func(t *testing.T) {
			t.Parallel()
			printer := NewPrinter(cfg.opts...)
			check := func(parser *Parser, lang LangVariant, in string) {
				f, err := parser.Parse(strings.NewReader(in), "")
				if err != nil {
					t.Errorf("%s: %q: %v", lang, in, err)
					return
				}
				// The deprecated KeepPadding often moves the padding.
				if _, err := checkPrint(parser, printer, in, f, !printer.keepPadding); err != nil {
					t.Errorf("%s: %q: %v", lang, in, err)
				}
			}
			eachFileTestInput(check)
			eachPrintTableInput(check)
		})
	}
}

// printDivergences lists the inputs, by language, whose printed output
// is known not to parse back, along with the reason.
// Inputs are looked up without surrounding newlines.
var printDivergences = map[langInput]string{
	{LangMirBSDKorn, "while\ndo exit\ndone"}: "the printer ends empty lists with `;`, which mksh rejects",
}

type langInput struct {
	lang LangVariant
	in   string
}

// checkPrint prints f, which parser parsed from in, and checks that the output
// parses back to the same syntax tree, which prints the same output again if stable.
// SingleLine output must also pass [checkSingleLine].
// The trees are compared after [normalizePrinted], which modifies f.
// Only printing is checked for the inputs in [printDivergences].
func checkPrint(parser *Parser, printer *Printer, in string, f *File, stable bool) (string, error) {
	out, err := strPrint(printer, f)
	if err != nil {
		return "", fmt.Errorf("cannot print: %v", err)
	}
	if _, ok := printDivergences[langInput{parser.lang, strings.Trim(in, "\n")}]; ok {
		return out, nil
	}
	f2, err := parser.Parse(strings.NewReader(out), "")
	if err != nil {
		return out, fmt.Errorf("cannot parse output %q: %v", out, err)
	}
	out2, err := strPrint(printer, f2)
	if err != nil {
		return out, fmt.Errorf("cannot print output %q: %v", out, err)
	}
	if out2 != out && stable {
		return out, fmt.Errorf("output %q prints differently as %q", out, out2)
	}
	if printer.singleLine {
		if err := checkSingleLine(out, f2); err != nil {
			return out, err
		}
	}
	normalizePrinted(f)
	normalizePrinted(f2)
	if !reflect.DeepEqual(f, f2) {
		return out, fmt.Errorf("output %q has a different syntax tree (-input +output):\n%s",
			out, gocmp.Diff(f, f2, cmpOpt))
	}
	return out, nil
}

// checkSingleLine checks that out, which parses as f, only has the newlines
// which SingleLine must keep: the final one, those in quotes and heredoc bodies,
// and up to two around each comment and heredoc body.
func checkSingleLine(out string, f *File) error {
	b := []byte(out)
	blank := func(node Node) {
		for i := node.Pos().Offset(); i < node.End().Offset(); i++ {
			if b[i] == '\n' {
				b[i] = ' '
			}
		}
	}
	allowed := 1
	for node := range Preorder(f) {
		switch node := node.(type) {
		case *Comment:
			allowed += 2
		case *CaseClause:
			if len(node.Items) == 0 {
				allowed++ // as `case x in; esac` is invalid
			}
		case *SglQuoted, *DblQuoted:
			blank(node)
		case *Redirect:
			if node.Op == Hdoc || node.Op == DashHdoc {
				allowed += 2
				if node.Hdoc != nil {
					blank(node.Hdoc)
				}
			}
		}
	}
	if n := bytes.Count(b, []byte("\n")); n > allowed {
		return fmt.Errorf("output %q has %d newlines rather than up to %d", out, n, allowed)
	}
	return nil
}

var commentsType = reflect.TypeFor[[]Comment]()

// normalizePrinted modifies a syntax tree to drop what printing it may change
// without changing the program:
//   - positions and comments
//   - style-only fields, such as [CmdSubst.Backquotes] or [ParamExp.Short]
//   - parentheses in a function whose body is not a block, which the printer may add
//   - a lone trailing backslash, which the printer escapes
//   - a literal dollar before backquotes, which the printer escapes
//   - the missing newline in a heredoc body ended by EOF or a backquote
//   - the leading tabs on the lines of a "<<-" heredoc body
//   - literals split by escaped newlines, which SingleLine joins
//   - redirects before a function declaration, which print after its body
func normalizePrinted(f *File) {
	var last *Lit // the last literal, which a lone backslash may end
	var visit func(Node) bool
	visit = func(node Node) bool {
		switch node := node.(type) {
		case *Lit:
			if last == nil || node.End().After(last.End()) {
				last = node
			}
		case *Redirect:
			if _, quoted := unquotedWordBytes(node.Word); quoted && node.Hdoc != nil {
				// Backslashes are literal in the body.
				Walk(node.Word, visit)
				return false
			}
		}
		return true
	}
	Walk(f, visit)
	if last != nil {
		if n := len(last.Value) - len(strings.TrimRight(last.Value, `\`)); n%2 == 1 {
			last.Value += `\`
		}
	}
	for node := range Preorder(f) {
		r, ok := node.(*Redirect)
		if !ok {
			continue
		}
		if hdocNeedsNewline(r) {
			parts := r.Hdoc.Parts
			if lit, ok := parts[len(parts)-1].(*Lit); ok {
				lit.Value += "\n"
			} else {
				r.Hdoc.Parts = append(parts, &Lit{Value: "\n"})
			}
		}
		if r.Op == DashHdoc && r.Hdoc != nil {
			trimHdocTabs(r.Hdoc)
		}
	}
	reachableValues(reflect.ValueOf(f), "", func(v reflect.Value, _ string) {
		switch v.Type() {
		case posType, commentsType:
			v.SetZero()
			return
		}
		if v.Kind() != reflect.Pointer {
			return
		}
		switch node := v.Interface().(type) {
		case *Stmt:
			if fn, ok := node.Cmd.(*FuncDecl); ok && len(node.Redirs) > 0 {
				fn.Body.Redirs = append(fn.Body.Redirs, node.Redirs...)
				node.Redirs = nil
			}
		case *FuncDecl:
			if _, ok := node.Body.Cmd.(*Block); !ok || node.Body.Negated {
				node.Parens = true
			}
		case *CmdSubst:
			node.Backquotes = false
		case *ForClause:
			node.Braces, node.Foreach, node.Short = false, false, false
		case *WhileClause:
			node.Braces, node.Short = false, false
		case *RepeatClause:
			node.Braces, node.Short = false, false
		case *CaseClause:
			node.Braces = false
		case *ArithmExp:
			node.Bracket = false
		case *ParamExp:
			node.Short = false
		case *Word:
			node.Parts = joinLits(node.Parts)
			escapeDollars(node.Parts)
		case *DblQuoted:
			node.Parts = joinLits(node.Parts)
			escapeDollars(node.Parts)
		}
	})
}

// trimHdocTabs drops the leading tabs on each line of a heredoc body.
func trimHdocTabs(body *Word) {
	lineStart := true
	for _, part := range body.Parts {
		lit, ok := part.(*Lit)
		if !ok {
			lineStart = false
			continue
		}
		lines := strings.Split(lit.Value, "\n")
		for i, line := range lines {
			if i > 0 || lineStart {
				lines[i] = strings.TrimLeft(line, "\t")
			}
		}
		lit.Value = strings.Join(lines, "\n")
		lineStart = strings.HasSuffix(lit.Value, "\n")
	}
}

// joinLits joins adjacent literals into one, dropping empty ones.
func joinLits(parts []WordPart) []WordPart {
	var joined []WordPart
	for _, part := range parts {
		lit, ok := part.(*Lit)
		if ok && lit.Value == "" {
			continue
		}
		if ok && len(joined) > 0 {
			if prev, ok := joined[len(joined)-1].(*Lit); ok {
				joined[len(joined)-1] = &Lit{Value: prev.Value + lit.Value}
				continue
			}
		}
		joined = append(joined, part)
	}
	return joined
}

// escapeDollars escapes the literal dollars right before command substitutions.
func escapeDollars(parts []WordPart) {
	var prev *Lit
	for _, part := range parts {
		if _, ok := part.(*CmdSubst); ok && prev != nil {
			prev.Value = escapeLastDollar(prev.Value)
		}
		prev, _ = part.(*Lit)
	}
}

// printTest checks that in prints as want and a newline, with [checkPrint].
func printTest(t *testing.T, parser *Parser, printer *Printer, in, want string) {
	t.Helper()
	t.Logf("input: %q", in)
	f, err := parser.Parse(strings.NewReader(in), "")
	qt.Assert(t, qt.IsNil(err))
	got, err := checkPrint(parser, printer, in, f, true)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, want+"\n"))
}

func TestPrintNodeTypes(t *testing.T) {
	t.Parallel()

	multiline, err := NewParser().Parse(strings.NewReader(`
		echo foo
	`), "")
	qt.Assert(t, qt.IsNil(err))

	tests := [...]struct {
		in      Node
		want    string
		wantErr bool
	}{
		{
			in:   &File{Stmts: litStmts("foo")},
			want: "foo\n",
		},
		{
			in:   &File{Stmts: litStmts("foo", "bar")},
			want: "foo\nbar\n",
		},
		{
			in:   litStmt("foo", "bar"),
			want: "foo bar",
		},
		{
			in:   litCall("foo", "bar"),
			want: "foo bar",
		},
		{
			in:   litWord("foo"),
			want: "foo",
		},
		{
			in:   lit("foo"),
			want: "foo",
		},
		{
			in:   sglQuoted("foo"),
			want: "'foo'",
		},
		{
			in:      &Comment{},
			wantErr: true,
		},
		{
			in:   multiline.Stmts[0],
			want: "echo foo",
		},
		{
			in:   multiline.Stmts[0].Cmd,
			want: "echo foo",
		},
		{
			in:   multiline.Stmts[0].Cmd.(*CallExpr).Args[0],
			want: "echo",
		},
		{
			in:   multiline.Stmts[0].Cmd.(*CallExpr).Args[0].Parts[0],
			want: "echo",
		},
	}
	printer := NewPrinter()
	for _, tc := range tests {
		t.Run("", func(t *testing.T) {
			got, err := strPrint(printer, tc.in)
			if tc.wantErr {
				qt.Assert(t, qt.IsNotNil(err))
			} else {
				qt.Assert(t, qt.IsNil(err))
			}
			qt.Assert(t, qt.Equals(got, tc.want))
		})
	}
}

func TestPrintBraceExp(t *testing.T) {
	t.Parallel()
	in := "echo a{b,$c}d {1..3} {a..z..2}'x' {,x{y,z}}\n"
	f, err := NewParser().Parse(strings.NewReader(in), "")
	qt.Assert(t, qt.IsNil(err))
	args := f.Stmts[0].Cmd.(*CallExpr).Args
	for _, word := range args[1:] {
		qt.Assert(t, qt.IsTrue(SplitBraces(word)))
	}
	got, err := strPrint(NewPrinter(), f)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, in))
	got, err = strPrint(NewPrinter(), args[1].Parts[1])
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, "{b,$c}"))

	// Escaped newlines are removed, as indenting the next line would split the word.
	f, err = NewParser().Parse(strings.NewReader("{\n\techo {a,\\\n$b}\n}\n"), "")
	qt.Assert(t, qt.IsNil(err))
	args = f.Stmts[0].Cmd.(*Block).Stmts[0].Cmd.(*CallExpr).Args
	qt.Assert(t, qt.IsTrue(SplitBraces(args[1])))
	got, err = strPrint(NewPrinter(), f)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, "{\n\techo {a,$b}\n}\n"))
}

func TestPrintManyStmts(t *testing.T) {
	t.Parallel()
	tests := [...]struct {
		in, want string
	}{
		{"foo; bar", "foo\nbar\n"},
		{"foo\nbar", "foo\nbar\n"},
		{"\n\nfoo\nbar\n\n", "foo\nbar\n"},
		{"foo\nbar <<EOF\nbody\nEOF\n", "foo\nbar <<EOF\nbody\nEOF\n"},
		{"foo\nbar # inline", "foo\nbar # inline\n"},
		{"# comment before\nfoo bar", "# comment before\nfoo bar\n"},
	}
	parser := NewParser(KeepComments(true))
	printer := NewPrinter()
	for _, tc := range tests {
		t.Run("", func(t *testing.T) {
			f, err := parser.Parse(strings.NewReader(tc.in), "")
			qt.Assert(t, qt.IsNil(err))
			var buf bytes.Buffer
			for _, stmt := range f.Stmts {
				err := printer.Print(&buf, stmt)
				qt.Assert(t, qt.IsNil(err))
				buf.WriteByte('\n')
			}
			qt.Assert(t, qt.Equals(buf.String(), tc.want))
		})
	}
}

func TestPrintPosOverflow(t *testing.T) {
	t.Parallel()

	// Both the line and the column overflow, so positions only have an offset.
	prefix := strings.Repeat("\n", lineMax) + strings.Repeat(" ", colMax)
	tests := []struct {
		lang     LangVariant
		in, want string
	}{
		{LangBash, "a; b", "a; b"},
		{LangBash, "for i in a b; do foo; done", "for i in a b; do foo; done"},
		{LangBash, "if a; then b; elif c; then d; fi", "if a; then b; elif c; then d; fi"},
		{LangZsh, "for i (a b) foo", "for i (a b); do foo; done"},
		{LangZsh, "while ((x)) { foo }", "while ((x)); do foo; done"},
		{LangZsh, "foreach i (a b) foo; end", "for i (a b); do foo; done"},
	}
	for _, test := range tests {
		t.Run("", func(t *testing.T) {
			t.Parallel()

			f, err := NewParser(Variant(test.lang)).Parse(strings.NewReader(prefix+test.in), "")
			got := ""
			if err != nil {
				got = err.Error()
			} else {
				got, err = strPrint(NewPrinter(SingleLine(true)), f)
				qt.Assert(t, qt.IsNil(err))
			}
			qt.Assert(t, qt.Equals(strings.TrimSpace(got), test.want))
		})
	}
}

func TestPrintHeredocCloseOverflow(t *testing.T) {
	t.Parallel()
	in := "cat <<-EOF\n" + strings.Repeat("\t", colMax) + "EOF"
	f, err := NewParser().Parse(strings.NewReader(in), "")
	qt.Assert(t, qt.IsNil(err))
	got, err := strPrint(NewPrinter(Indent(2)), f)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, "cat <<-EOF\nEOF\n"))
}

func TestPrintReuse(t *testing.T) {
	t.Parallel()
	f, err := NewParser().Parse(strings.NewReader("foo &\nfor x in a; do b; done"), "")
	qt.Assert(t, qt.IsNil(err))
	printer := NewPrinter()
	got, err := strPrint(printer, f.Stmts[0])
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, "foo &"))
	// The semicolon ending the first statement must not carry over.
	got, err = strPrint(printer, f.Stmts[1].Cmd)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(got, "for x in a; do b; done"))
}

func TestKeepPaddingRepeated(t *testing.T) {
	t.Parallel()
	parser := NewParser()
	printer := NewPrinter()

	// Enable the KeepPadding option twice. This used to crash, since the
	// option made an invalid type assertion the second time.
	KeepPadding(true)(printer)
	KeepPadding(true)(printer)

	// Ensure the option is enabled,
	// and that Print resets the column counter.
	printer.cols.WriteByte('x')
	printTest(t, parser, printer, "foo  bar", "foo  bar")

	// Disable the option, and ensure it's disabled.
	KeepPadding(false)(printer)
	printTest(t, parser, printer, "foo  bar", "foo bar")
}
