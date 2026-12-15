// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"context"
	"fmt"
	"io"
	"iter"
	"os/exec"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-quicktest/qt"
	"github.com/google/go-cmp/cmp"
	"mvdan.cc/sh/v3/internal/testenv"
)

func TestParseFiles(t *testing.T) {
	t.Parallel()
	for lang := range langResolvedVariants.bits() {
		t.Run(lang.String(), func(t *testing.T) {
			p := NewParser(Variant(lang))
			for i, c := range append(fileTests, fileTestsNoPrint...) {
				want := c.byLangIndex[lang.index()]
				switch want := want.(type) {
				case nil:
					continue
				case *File:
					for j, in := range c.inputs {
						t.Run(fmt.Sprintf("OK/%03d-%d", i, j), singleParse(p, in, want))
					}
				case string:
					for j, in := range c.inputs {
						t.Run(fmt.Sprintf("Err/%03d-%d", i, j), singleParseErr(p, in, want))
					}
				}
			}
		})
	}
}

func TestParseErr(t *testing.T) {
	t.Parallel()
	for lang := range langResolvedVariants.bits() {
		t.Run(lang.String(), func(t *testing.T) {
			p := NewParser(Variant(lang), KeepComments(true))
			for _, c := range errorCases {
				want := c.byLangIndex[lang.index()]
				if want == "" {
					continue
				}
				// number them #001, #002, ...
				t.Run("", singleParseErr(p, c.in, want))
			}
		})
	}
}

func TestParseConfirm(t *testing.T) {
	if testing.Short() {
		t.Skip("calling external shells is slow")
	}
	t.Parallel()
	for lang := range langResolvedVariants.bits() {
		t.Run(lang.String(), func(t *testing.T) {
			external, ok := externalShells[lang]
			if !ok {
				t.Skip("no external shell to check against")
			}
			if external.require != nil {
				external.require(t)
			}
			for i, c := range append(fileTests, fileTestsNoPrint...) {
				want := c.byLangIndex[lang.index()]
				switch want.(type) {
				case nil:
					continue
				case *File:
					for j, in := range c.inputs {
						wantErr := lang.in(c.flipConfirmSet)
						t.Run(fmt.Sprintf("OK/%03d-%d", i, j), confirmParse(in, external.cmd, wantErr))
					}
				case string:
					for j, in := range c.inputs {
						wantErr := !lang.in(c.flipConfirmSet)
						t.Run(fmt.Sprintf("Err/%03d-%d", i, j), confirmParse(in, external.cmd, wantErr))
					}
				}
			}
			for i, c := range errorCases {
				want := c.byLangIndex[lang.index()]
				if want == "" {
					continue
				}
				wantErr := !lang.in(c.flipConfirmSet)
				t.Run(fmt.Sprintf("ErrOld/%03d", i), confirmParse(c.in, external.cmd, wantErr))
			}
		})
	}
}

// TestKeywordsConfirm checks that the reserved words of real shells are keywords.
func TestKeywordsConfirm(t *testing.T) {
	if testing.Short() {
		t.Skip("calling external shells is slow")
	}
	t.Parallel()
	for _, tc := range []struct {
		lang LangVariant
		args []string
	}{
		{LangBash, []string{"-c", "compgen -k"}},
		{LangZsh, []string{"-f", "-c", "zmodload zsh/parameter; print -rl -- ${(k)reswords}"}},
	} {
		t.Run(tc.lang.String(), func(t *testing.T) {
			t.Parallel()
			ext := externalShells[tc.lang]
			ext.require(t)
			out, err := exec.Command(ext.cmd, tc.args...).Output()
			qt.Assert(t, qt.IsNil(err))
			for w := range strings.FieldsSeq(string(out)) {
				qt.Check(t, qt.IsTrue(isKeyword(w, tc.lang, true)), qt.Commentf("%q", w))
			}
		})
	}
}

func TestParseKeepComments(t *testing.T) {
	t.Parallel()
	for lang := range langResolvedVariants.bits() {
		t.Run(lang.String(), func(t *testing.T) {
			p := NewParser(Variant(lang), KeepComments(true))
			for i, c := range fileTestsKeepComments {
				want, _ := c.byLangIndex[lang.index()].(*File)
				if want == nil {
					continue
				}
				for j, in := range c.inputs {
					t.Run(fmt.Sprintf("%03d-%d", i, j), singleParse(p, in, want))
				}
			}
		})
	}
}

func TestParsePosOverflow(t *testing.T) {
	t.Parallel()

	// Consider using a custom reader to save memory.
	tests := []struct {
		name, in, want string
	}{
		{
			"LineOverflowIsValid",
			strings.Repeat("\n", lineMax) + "foo; bar",
			"<nil>",
		},
		{
			"LineOverflowPosString",
			strings.Repeat("\n", lineMax) + ")",
			"?:1: `)` can only be used to close a subshell",
		},
		{
			"LineOverflowExtraPosString",
			strings.Repeat("\n", lineMax+5) + ")",
			"?:1: `)` can only be used to close a subshell",
		},
		{
			"ColOverflowPosString",
			strings.Repeat(" ", colMax) + ")",
			"1:?: `)` can only be used to close a subshell",
		},
		{
			"ColOverflowExtraPosString",
			strings.Repeat(" ", colMax) + ")",
			"1:?: `)` can only be used to close a subshell",
		},
		{
			"ColOverflowSkippedPosString",
			strings.Repeat(" ", colMax+5) + "\n)",
			"2:1: `)` can only be used to close a subshell",
		},
		{
			"LargestLineNumber",
			strings.Repeat("\n", lineMax-1) + ")",
			"262143:1: `)` can only be used to close a subshell",
		},
		{
			"LargestColNumber",
			strings.Repeat(" ", colMax-1) + ")",
			"1:16383: `)` can only be used to close a subshell",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			p := NewParser()
			_, err := p.Parse(strings.NewReader(test.in), "")
			got := fmt.Sprint(err)
			if got != test.want {
				t.Fatalf("want error %q, got %q", test.want, got)
			}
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

func TestParseNestingLimit(t *testing.T) {
	t.Parallel()

	nest := func(n int, open, mid, close string) string {
		return strings.Repeat(open, n) + mid + strings.Repeat(close, n)
	}
	tests := []struct {
		name string
		in   func(n int) string
	}{
		{"Subshell", func(n int) string { return nest(n, "(\n", ":", ")\n") }},
		{"FuncBody", func(n int) string { return nest(n, "f() {\n", ":\n", "}\n") }},
		{"CmdSubst", func(n int) string { return nest(n, "$(", ":", ")") }},
		{"ParamExp", func(n int) string { return nest(n, "${a:-", "x", "}") }},
		{"AndChain", func(n int) string { return nest(n, ":&&\n", ":", "") }},
		{"Pipeline", func(n int) string { return nest(n, ":|\n", ":", "") }},
		{"ElifChain", func(n int) string { return nest(n, "if :; then :\nel", "if :; then :\n", "") + "fi" }},
		{"ArithmParens", func(n int) string { return "((" + nest(n, "(", "1", ")") + "))" }},
		{"ArithmAssign", func(n int) string { return "((" + nest(n, "a=", "1", "") + "))" }},
		{"ArithmChain", func(n int) string { return "((" + nest(n, "1+", "1", "") + "))" }},
		{"TestNot", func(n int) string { return "[[ " + nest(n, "! ", "x", "") + " ]]" }},
		{"TestAndChain", func(n int) string { return "[[ " + nest(n, "x && ", "x", "") + " ]]" }},
		{"TestOrChain", func(n int) string { return "[[ " + nest(n, "x || ", "x", "") + " ]]" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if runtime.GOOS == "js" && strings.HasPrefix(test.name, "Arithm") {
				// Each Go call is a wasm call, and arithmetic expressions
				// recurse through many functions per level.
				t.Skip("deep arithmetic recursion overflows the V8 stack")
			}
			t.Parallel()

			p := NewParser()
			_, err := p.Parse(strings.NewReader(test.in(1000)), "")
			qt.Assert(t, qt.IsNil(err))
			_, err = p.Parse(strings.NewReader(test.in(maxNesting+1)), "")
			qt.Assert(t, qt.ErrorMatches(err, `.*: nesting is deeper than 10000 levels`))
		})
	}
}

func TestMain(m *testing.M) {
	defer testenv.TestMainSetup()()
	m.Run()
}

var (
	onceHasDash059 = sync.OnceValue(func() bool {
		// dash provides no way to check its version, so we have to
		// check if it's new enough as to not have the bug that breaks
		// our integration tests.
		// This also means our check does not require a specific version.
		//
		// We get odd failures on Windows on CI, and it's hard to debug
		// or even understand what version of dash it's using; skip on those.
		return testenv.CmdContains("Bad subst", "dash", "-c", "echo ${#<}") &&
			runtime.GOOS != "windows"
	})

	onceHasMksh59 = sync.OnceValue(func() bool {
		return testenv.CmdContains(" R59 ", "mksh", "-c", "echo $KSH_VERSION")
	})

	onceHasZsh59 = sync.OnceValue(func() bool {
		return testenv.CmdContains("zsh 5.9", "zsh", "--version")
	})
)

type externalShell struct {
	cmd     string
	require func(testing.TB)
}

// Note that externalShells is a map, and not an array,
// because [LangVariant.index] is not a constant expression.
// This seems fine; this table is only for the sake of testing.
var externalShells = map[LangVariant]externalShell{
	LangBash: {"bash", func(tb testing.TB) {
		if !testenv.HasBash53() {
			testenv.SkipExternal(tb, "bash 5.3 required to run")
		}
	}},
	LangPOSIX: {"dash", func(tb testing.TB) {
		if !onceHasDash059() {
			testenv.SkipExternal(tb, "dash 0.5.9+ required to run")
		}
	}},
	LangMirBSDKorn: {"mksh", func(tb testing.TB) {
		if !onceHasMksh59() {
			testenv.SkipExternal(tb, "mksh 59 required to run")
		}
	}},
	LangZsh: {"zsh", func(tb testing.TB) {
		if !onceHasZsh59() {
			testenv.SkipExternal(tb, "zsh 5.9 required to run")
		}
	}},
}

var extGlobRe = regexp.MustCompile(`[@?*+!]\(`)

// notFoundRe matches the errors of bash, dash, mksh, and zsh for a missing command.
var notFoundRe = regexp.MustCompile(`command not found|: (inaccessible or )?not found$`)

func confirmParse(in, cmd string, wantErr bool) func(*testing.T) {
	return func(t *testing.T) {
		t.Helper()
		t.Parallel()
		t.Logf("input: %s", in)
		var opts []string
		if strings.Contains(in, "\\\r\n") {
			t.Skip("shells do not generally support CRLF line endings")
		}
		if cmd == "bash" && extGlobRe.MatchString(in) {
			// Otherwise bash refuses to parse these.
			opts = append(opts, "-O", "extglob")
		}
		if !wantErr {
			// -n makes bash accept invalid inputs like
			// "let" or "`{`", so only use it in
			// non-erroring tests. Should be safe to not use
			// -n anyway since these are supposed to just fail.
			opts = append(opts, "-n")
		}

		// All the bits of shell we test should either finish or fail very quickly,
		// given that they are very small. If we make a mistake with an endless loop,
		// or we somehow trigger a bug that makes a shell hang, kill it.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		cmd := testenv.Command(ctx, cmd, opts...)
		cmd.Dir = t.TempDir() // to be safe
		cmd.Stdin = strings.NewReader(in)
		var stderrBuf strings.Builder
		cmd.Stderr = &stderrBuf
		err := cmd.Run()
		if _, ok := err.(*exec.ExitError); err != nil && !ok {
			t.Fatal(err)
		}
		if cmd.ProcessState.ExitCode() == -1 {
			t.Fatalf("shell terminated by signal: %v", err)
		}

		// Shells report parse errors on stderr, sometimes with a zero exit status.
		// A non-zero exit status alone does not mean a parse error:
		// without -n, it may come from running the commands,
		// and zsh -n exits with 1 on a lone `!`.
		// Note that we do not treat warnings as errors.
		stderrLines := strings.Split(stderrBuf.String(), "\n")
		for i, line := range stderrLines {
			stderrLines[i] = strings.TrimSpace(line)
		}
		stderrLines = slices.DeleteFunc(stderrLines, func(line string) bool {
			return line == "" || strings.Contains(line, "warning:") ||
				// Without -n, the shells run the commands; missing ones are not parse errors.
				(wantErr && notFoundRe.MatchString(line))
		})
		stderr := strings.Join(stderrLines, "\n")

		if wantErr && stderr == "" {
			t.Fatalf("Expected error in %q", strings.Join(cmd.Args, " "))
		} else if !wantErr && stderr != "" {
			t.Fatalf("Unexpected error in %q: %s", strings.Join(cmd.Args, " "), stderr)
		}
	}
}

var cmpOpt = cmp.FilterValues(func(p1, p2 Pos) bool { return true }, cmp.Ignore())

func singleParse(p *Parser, in string, want *File) func(t *testing.T) {
	return func(t *testing.T) {
		t.Helper()
		t.Logf("input: %s", in)
		var got *File
		for _, r := range readersFor(in) {
			f, err := p.Parse(r, "")
			if err != nil {
				t.Fatalf("Unexpected error: %v", err)
			}
			// Positions must not depend on how reads are split either.
			// Comparing with reflect first is much cheaper than cmp.
			if got != nil && !reflect.DeepEqual(f, got) {
				qt.Assert(t, qt.CmpEquals(f, got, posCmp))
			}
			got = f
		}
		// The sanity checker modifies the nodes, so it must run last.
		Walk(got, sanityChecker{tb: t, src: in, lang: p.lang}.visit)
		qt.Assert(t, qt.CmpEquals(got, want, cmpOpt))
	}
}

var posCmp = cmp.Comparer(func(p1, p2 Pos) bool { return p1 == p2 })

// readersFor returns readers of in which give it all at once
// and one byte at a time, as lexing must not depend on how reads are split.
func readersFor(in string) []io.Reader {
	return []io.Reader{
		newStrictReader(in),
		iotest.OneByteReader(newStrictReader(in)),
	}
}

// singleParseErr checks that parsing in fails with want,
// where "LANG" stands for the parser's language variant.
func singleParseErr(p *Parser, in, want string) func(t *testing.T) {
	return func(t *testing.T) {
		t.Helper()
		t.Logf("input: %s", in)
		want = strings.Replace(want, "LANG", p.lang.String(), 1)
		for _, r := range readersFor(in) {
			_, err := p.Parse(r, "")
			qt.Assert(t, qt.ErrorMatches(err, regexp.QuoteMeta(want)))
		}
	}
}

type errorCase struct {
	in string

	byLangIndex [langResolvedVariantsCount]string

	// The real shells where testing the input succeeds rather than failing as expected.
	flipConfirmSet LangVariant
}

func errCase(in string, opts ...func(*errorCase)) errorCase {
	c := errorCase{in: in}
	for _, o := range opts {
		o(&c)
	}
	return c
}

func langErr(want string, langSets ...LangVariant) func(*errorCase) {
	return func(c *errorCase) {
		// The parameter is a slice to allow omitting the argument.
		switch len(langSets) {
		case 0:
			for i := range c.byLangIndex {
				c.byLangIndex[i] = want
			}
			return
		case 1:
			// continue below
		default:
			panic("use a LangVariant bitset")
		}
		for lang := range langSets[0].bits() {
			c.byLangIndex[lang.index()] = want
		}
	}
}

func flipConfirm(langSet LangVariant) func(*errorCase) {
	return func(c *errorCase) { c.flipConfirmSet = langSet }
}

var flipConfirmAll = flipConfirm(langResolvedVariants)

func init() {
	seenInputs := make(map[string]bool)
	for i, c := range errorCases {
		if seenInputs[c.in] {
			panic(fmt.Sprintf("duplicate at %d: %q", i, c.in))
		}
		seenInputs[c.in] = true
	}
}

var errorCases = []errorCase{
	errCase(
		"echo \x80",
		langErr("1:6: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"\necho \x80",
		langErr("2:6: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"echo foo\x80bar",
		langErr("1:9: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"echo foo\xc3",
		langErr("1:9: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"#foo\xc3",
		langErr("1:5: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"echo a\x80",
		langErr("1:7: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"<<$\xc8\n$\xc8",
		langErr("1:4: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"cat <<EOF\n\\\n\xff\nEOF",
		langErr("3:1: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"cat <<EOF\nfoo\\\n\xff\nEOF",
		langErr("3:1: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"echo \"\\\n\xff\"",
		langErr("2:1: invalid UTF-8 encoding"),
		flipConfirmAll, // common shells use bytes
	),
	errCase(
		"echo $((foo\x80bar",
		langErr("1:12: invalid UTF-8 encoding"),
	),
	errCase(
		"z=($\\\n#\\\n\\\n$#\x91\\\n",
		langErr("4:3: invalid UTF-8 encoding", LangBash),
	),
	errCase(
		`${ `,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
	),
	errCase(
		`${ foo;`,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
	),
	errCase(
		`${ foo }`,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn), // mksh closes on `}` without a preceding `;`
	),
	errCase(
		`${|`,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
	),
	errCase(
		`${|foo;`,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
	),
	errCase(
		`${|foo }`,
		langErr("1:1: reached EOF without matching `${` with `}`", LangMirBSDKorn),
		flipConfirm(LangMirBSDKorn), // mksh closes on `}` without a preceding `;`
	),
	errCase(
		`${ { foo; }bar; }`,
		langErr("1:12: statements must be separated by &, ; or a newline", LangBash|LangMirBSDKorn),
	),
	errCase(
		"((foo\x80bar",
		langErr("1:6: invalid UTF-8 encoding"),
	),
	errCase(
		";\x80",
		langErr("1:2: invalid UTF-8 encoding"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"${a\x80",
		langErr("1:4: invalid UTF-8 encoding"),
	),
	errCase(
		"${a#\x80",
		langErr("1:5: invalid UTF-8 encoding"),
	),
	errCase(
		"${a-'\x80",
		langErr("1:6: invalid UTF-8 encoding"),
	),
	errCase(
		"echo $((a |\x80",
		langErr("1:12: invalid UTF-8 encoding"),
	),
	errCase(
		"!",
		langErr("1:1: `!` cannot form a statement alone", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"! | foo",
		langErr("1:1: `!` cannot form a statement alone"),
	),
	errCase(
		"coproc select i in a; do break; done",
		langErr("1:23: `do` can only be used in a loop", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"! !",
		langErr("1:1: cannot negate a command multiple times"),
		flipConfirm(LangBash), // bash negates a lone `!`; we reject it like zsh
	),
	errCase(
		"! ! foo",
		langErr("1:1: cannot negate a command multiple times"),
		flipConfirm(LangBash|LangMirBSDKorn), // bash and mksh cancel out the two
	),
	errCase(
		"}",
		langErr("1:1: `}` can only be used to close a block"),
	),
	errCase(
		"foo | }",
		langErr("1:7: `}` can only be used to close a block"),
	),
	errCase(
		"foo }",
		langErr("1:5: `}` can only be used to close a block", LangZsh),
	),
	errCase(
		"{ foo; } always",
		langErr("1:10: `always` must be followed by `{`", LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	errCase(
		"{ foo; } always foo",
		langErr("1:10: `always` must be followed by `{`", LangZsh),
		langErr("1:10: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	errCase(
		"{ foo; } >a always { bar; }",
		langErr("1:13: statements must be separated by &, ; or a newline"),
	),
	errCase(
		"{ foo; }\nalways { bar; }",
		langErr("2:15: `}` can only be used to close a block"),
	),
	errCase(
		"f() { foo; } always { bar; }",
		langErr("1:14: `always` cannot follow a function body", LangZsh),
		langErr("1:14: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	errCase(
		"f() >g { foo; } always { bar; }",
		langErr("1:17: `always` cannot follow a function body", LangZsh),
		langErr("1:17: `always` blocks are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
		// zsh accepts it, but we could not print it back with the redirect first.
		flipConfirm(LangZsh),
	),
	errCase(
		"then",
		langErr("1:1: `then` can only be used in an `if`"),
	),
	errCase(
		"elif",
		langErr("1:1: `elif` can only be used in an `if`"),
	),
	errCase(
		"fi",
		langErr("1:1: `fi` can only be used to end an `if`"),
	),
	errCase(
		"do",
		langErr("1:1: `do` can only be used in a loop"),
	),
	errCase(
		"done",
		langErr("1:1: `done` can only be used to end a loop"),
	),
	errCase(
		"esac",
		langErr("1:1: `esac` can only be used to end a `case`"),
	),
	errCase(
		"a=b { foo; }",
		langErr("1:12: `}` can only be used to close a block"),
	),
	errCase(
		"a=b foo() { bar; }",
		langErr("1:8: a command can only contain words and redirects; encountered `(`"),
	),
	errCase(
		"a=b if foo; then bar; fi",
		langErr("1:13: `then` can only be used in an `if`"),
	),
	errCase(
		">f { foo; }",
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		langErr("", LangZsh),
	),
	errCase(
		">f foo() { bar; }",
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		langErr("", LangZsh),
	),
	errCase(
		">f if foo; then bar; fi",
		langErr("1:1: redirects before compound commands are a zsh feature; tried parsing as LANG"),
		langErr("", LangZsh),
	),
	errCase(
		"if done; then b; fi",
		langErr("1:4: `done` can only be used to end a loop"),
	),
	errCase(
		"'",
		langErr("1:1: reached EOF without closing quote `'`"),
	),
	errCase(
		`"`,
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	errCase(
		`'\''`,
		langErr("1:4: reached EOF without closing quote `'`"),
	),
	errCase(
		";",
		langErr("1:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"{ ; }",
		langErr("1:1: `{` must be followed by a statement list"),
		langErr("", LangZsh|LangMirBSDKorn),
	),
	errCase(
		`"foo"(){ :; }`,
		langErr("1:1: invalid func name"),
		flipConfirm(LangMirBSDKorn|LangZsh), // TODO: support non-literal func names
	),
	errCase(
		`foo$bar(){ :; }`,
		langErr("1:1: invalid func name"),
		flipConfirm(LangZsh), // TODO: support non-literal func names
	),
	errCase(
		"{",
		langErr("1:1: `{` must be followed by a statement list"),
		langErr("1:1: reached EOF without matching `{` with `}`", LangZsh|LangMirBSDKorn),
	),
	errCase(
		"{ foo;",
		langErr("1:1: reached EOF without matching `{` with `}`"),
	),
	errCase(
		"{ foo; #}",
		langErr("1:1: reached EOF without matching `{` with `}`"),
	),
	errCase(
		"(x",
		langErr("1:1: reached EOF without matching `(` with `)`"),
	),
	errCase(
		")",
		langErr("1:1: `)` can only be used to close a subshell"),
	),
	errCase(
		"`",
		langErr("1:1: reached EOF without closing quote \"`\""),
	),
	errCase(
		";;",
		langErr("1:1: `;;` can only be used in a case clause"),
	),
	errCase(
		"( foo;",
		langErr("1:1: reached EOF without matching `(` with `)`"),
	),
	errCase(
		"&",
		langErr("1:1: `&` can only immediately follow a statement"),
	),
	errCase(
		"|",
		langErr("1:1: `|` can only immediately follow a statement"),
	),
	errCase(
		"&&",
		langErr("1:1: `&&` can only immediately follow a statement"),
	),
	errCase(
		"||",
		langErr("1:1: `||` can only immediately follow a statement"),
	),
	errCase(
		"foo; || bar",
		langErr("1:6: `||` can only immediately follow a statement"),
	),
	errCase(
		"echo & || bar",
		langErr("1:8: `||` can only immediately follow a statement"),
	),
	errCase(
		"echo & ; bar",
		langErr("1:8: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"foo;;",
		langErr("1:4: `;;` can only be used in a case clause"),
	),
	errCase(
		"foo(",
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:4: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"foo(bar",
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:4: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"à(",
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:3: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"foo'",
		langErr("1:4: reached EOF without closing quote `'`"),
	),
	errCase(
		`foo"`,
		langErr("1:4: reached EOF without closing quote `\"`"),
	),
	errCase(
		`"foo`,
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	errCase(
		`"foobar\`,
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	errCase(
		`"foo\a`,
		langErr("1:1: reached EOF without closing quote `\"`"),
	),
	errCase(
		"foo()",
		langErr("1:1: `foo()` must be followed by a statement"),
		flipConfirm(LangMirBSDKorn), // mksh treats a missing body as an empty one
	),
	errCase(
		"foo() {",
		langErr("1:7: `{` must be followed by a statement list"),
		langErr("1:7: reached EOF without matching `{` with `}`", LangZsh|LangMirBSDKorn),
	),
	errCase(
		"foo() { bar;",
		langErr("1:7: reached EOF without matching `{` with `}`"),
	),
	errCase(
		"foo-bar() { x; }",
		langErr("1:1: invalid func name", LangPOSIX),
	),
	errCase(
		"foò() { x; }",
		langErr("1:1: invalid func name", LangPOSIX),
	),
	errCase(
		"a]() { x; }",
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"a*b() { x; }",
		langErr("1:1: invalid func name", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"a[$i] b",
		langErr("1:1: `a[b]` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirmAll, // is cmd
	),
	errCase(
		"a[$i]+ b",
		langErr("1:1: `a[b]+` must be followed by `=`", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirmAll, // is cmd
	),
	errCase(
		"echo foo(",
		langErr("1:9: a command can only contain words and redirects; encountered `(`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:9: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"echo &&",
		langErr("1:6: `&&` must be followed by a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"echo |",
		langErr("1:6: `|` must be followed by a statement"),
	),
	errCase(
		"echo ||",
		langErr("1:6: `||` must be followed by a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"echo | #bar",
		langErr("1:6: `|` must be followed by a statement"),
	),
	errCase(
		"echo && #bar",
		langErr("1:6: `&&` must be followed by a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"`echo &&`",
		langErr("1:7: `&&` must be followed by a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"`echo |`",
		langErr("1:7: `|` must be followed by a statement"),
	),
	errCase(
		"echo | ! true",
		langErr("1:8: `!` can only be used in full statements"),
		flipConfirm(LangMirBSDKorn), // mksh allows negating any command in a pipeline
	),
	errCase(
		"echo >",
		langErr("1:6: `>` must be followed by a word"),
	),
	errCase(
		"echo >>",
		langErr("1:6: `>>` must be followed by a word"),
	),
	errCase(
		"echo <",
		langErr("1:6: `<` must be followed by a word"),
	),
	errCase(
		"echo 2>",
		langErr("1:7: `>` must be followed by a word"),
	),
	errCase(
		"echo <\nbar",
		langErr("1:6: `<` must be followed by a word"),
	),
	errCase(
		"echo | < #bar",
		langErr("1:8: `<` must be followed by a word"),
	),
	errCase(
		"echo && > #",
		langErr("1:9: `>` must be followed by a word"),
	),
	errCase(
		"<<",
		langErr("1:1: `<<` must be followed by a word"),
	),
	errCase(
		"`<<`",
		langErr("1:2: `<<` must be followed by a word"),
	),
	errCase(
		"echo `cat <<",
		langErr("1:11: `<<` must be followed by a word"),
	),
	errCase(
		"<<EOF",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<EOF\n\\",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<EOF\n\\\n",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<EOF\nfoo\\\nEOF",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<'EOF'\n\\\n",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<EOF <`\n#\n`\n``",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<'EOF'",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<\\EOF",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<\\\\EOF",
		langErr("1:1: unclosed here-document `\\EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<-EOF",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<-EOF\n\t",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<-'EOF'\n\t",
		langErr("1:1: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"<<\nEOF\nbar\nEOF",
		langErr("1:1: `<<` must be followed by a word"),
	),
	errCase(
		"$(<<EOF\nNOTEOF)",
		langErr("1:1: reached EOF without matching `$(` with `)`", LangBash),
		langErr("1:3: unclosed here-document `EOF`", LangMirBSDKorn),
		// Note that this fails on external shells as they treat ")" as part of the heredoc.
	),
	errCase(
		"`<<EOF\nNOTEOF`",
		langErr("1:2: unclosed here-document `EOF`", LangMirBSDKorn),
	),
	errCase(
		"if",
		langErr("1:1: `if` must be followed by a statement list"),
		langErr("1:1: `if <cond>` must be followed by `then`", LangZsh|LangMirBSDKorn),
	),
	errCase(
		"if true;",
		langErr("1:1: `if <cond>` must be followed by `then`"),
	),
	errCase(
		"if true then",
		langErr("1:1: `if <cond>` must be followed by `then`"),
	),
	errCase(
		"if true; then bar;",
		langErr("1:1: `if` statement must end with `fi`"),
	),
	errCase(
		"if true; then bar; fi#etc",
		langErr("1:1: `if` statement must end with `fi`"),
	),
	errCase(
		"if a; then b; elif c;",
		langErr("1:15: `elif <cond>` must be followed by `then`"),
	),
	errCase(
		"'foo' '",
		langErr("1:7: reached EOF without closing quote `'`"),
	),
	errCase(
		"'foo\n' '",
		langErr("2:3: reached EOF without closing quote `'`"),
	),
	errCase(
		"while",
		langErr("1:1: `while` must be followed by a statement list", LangPOSIX|LangBash|LangBats),
		langErr("1:1: `while <cond>` must be followed by `do`", LangMirBSDKorn),
	),
	errCase(
		"while true;",
		langErr("1:1: `while <cond>` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"while true; do bar",
		langErr("1:1: `while` statement must end with `done`"),
	),
	errCase(
		"while true; do bar;",
		langErr("1:1: `while` statement must end with `done`"),
	),
	errCase(
		"until",
		langErr("1:1: `until` must be followed by a statement list", LangPOSIX|LangBash|LangBats),
		langErr("1:1: `until <cond>` must be followed by `do`", LangMirBSDKorn),
	),
	errCase(
		"until true;",
		langErr("1:1: `until <cond>` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"until true; do bar",
		langErr("1:1: `until` statement must end with `done`"),
	),
	errCase(
		"until true; do bar;",
		langErr("1:1: `until` statement must end with `done`"),
	),
	errCase(
		"for",
		langErr("1:1: `for` must be followed by a literal"),
	),
	errCase(
		"for i",
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh), // zsh allows a missing loop body at EOF
	),
	errCase(
		"for i in;",
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"for i in 1 2 3;",
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"for i in 1 2 &",
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:1: `for foo in words` must be followed by `;` or a newline", LangZsh),
	),
	errCase(
		"for i in 1 2",
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:1: `for foo in words` must be followed by `;` or a newline", LangZsh),
	),
	errCase(
		"for i in 1 2 (",
		langErr("1:14: word list can only contain words"),
		langErr("1:14: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"for i in 1 2 3; do echo $i;",
		langErr("1:1: `for` statement must end with `done`"),
	),
	errCase(
		"for i in 1 2 3; echo $i;",
		langErr("1:1: `for foo [in words]` must be followed by `do`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"for 'i' in 1 2 3; do echo $i; done",
		langErr("1:1: `for` must be followed by a literal"),
	),
	errCase(
		"for in 1 2 3; do echo $i; done",
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh), // zsh reads `in 1 2 3` as the names of the loop variables
	),
	errCase(
		"select",
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"select i",
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		flipConfirm(LangZsh), // zsh allows a missing loop body at EOF
	),
	errCase(
		"select i in;",
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"select i in 1 2 3;",
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"select i in 1 2 3; do echo $i;",
		langErr("1:1: `select` statement must end with `done`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"select i in 1 2 3; echo $i;",
		langErr("1:1: `select foo [in words]` must be followed by `do`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"select 'i' in 1 2 3; do echo $i; done",
		langErr("1:1: `select` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"select in 1 2 3; do echo $i; done",
		langErr("1:1: `select foo` must be followed by `in`, `do`, `;`, or a newline", LangBash|LangMirBSDKorn),
		langErr("1:1: `select foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
	),
	errCase(
		"for a repeat in 1 2; do echo $a; done",
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	errCase(
		"for a typeset in 1 2; do echo $a; done",
		langErr("1:1: `for foo` must be followed by `in`, `(`, `do`, `{`, `;`, or a newline", LangZsh),
		langErr("1:1: multi-name for loops are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangMirBSDKorn),
	),
	errCase(
		"repeat",
		langErr("1:1: `repeat` must be followed by a word", LangZsh),
	),
	errCase(
		"repeat 3 fi",
		langErr("1:10: `fi` can only be used to end an `if`", LangZsh),
	),
	errCase(
		"{ repeat 3 else }",
		langErr("1:12: `else` can only be used in an `if`", LangZsh),
	),
	errCase(
		"end",
		langErr("1:1: `end` can only be used to end a `foreach`", LangZsh),
	),
	errCase(
		"foreach i (a) foo; end; end",
		langErr("1:25: `end` can only be used to end a `foreach`", LangZsh),
	),
	errCase(
		"for i (a b) foo",
		langErr("1:1: `for foo` must be followed by `in`, `do`, `;`, or a newline", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"while (a) b",
		langErr("1:11: statements must be separated by &, ; or a newline", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"while (a) { b; }",
		langErr("1:11: statements must be separated by &, ; or a newline", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
		flipConfirm(LangMirBSDKorn), // undocumented; mksh only means to allow it in for loops
	),
	errCase(
		"for i (a b",
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"for i (a | b) foo",
		langErr("1:10: word list can only contain words", LangZsh),
	),
	errCase(
		"for i (a b) & foo",
		langErr("1:13: `&` can only immediately follow a statement", LangZsh),
	),
	errCase(
		"foreach i (a b) foo",
		langErr("1:1: `foreach` statement must end with `end`", LangZsh),
	),
	errCase(
		"foreach i (a b) foo; done",
		langErr("1:22: `done` can only be used to end a loop", LangZsh),
	),
	errCase(
		"while ((x)) { foo",
		langErr("1:1: `while` statement must end with `}`", LangZsh),
	),
	errCase(
		"repeat 3 foo; done",
		langErr("1:15: `done` can only be used to end a loop", LangZsh),
	),
	errCase(
		"repeat 3; do foo",
		langErr("1:1: `repeat` statement must end with `done`", LangZsh),
	),
	errCase(
		"repeat 3 { foo",
		langErr("1:1: `repeat` statement must end with `}`", LangZsh),
	),
	errCase(
		"repeat 3 { foo; done",
		langErr("1:17: `done` can only be used to end a loop", LangZsh),
	),
	errCase(
		"echo foo &\n;",
		langErr("2:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"echo $(foo",
		langErr("1:6: reached EOF without matching `$(` with `)`"),
	),
	errCase(
		"echo $((foo",
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	errCase(
		`echo $((\`,
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	errCase(
		`echo $((o\`,
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	errCase(
		`echo $((foo\a`,
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	errCase(
		`echo $(($(a"`,
		langErr("1:12: reached EOF without closing quote `\"`"),
	),
	errCase(
		"echo $((`echo 0`",
		langErr("1:6: reached EOF without matching `$((` with `))`"),
	),
	errCase(
		`echo $((& $(`,
		langErr("1:9: `&` must follow an expression"),
	),
	errCase(
		`echo $((a'`,
		langErr("1:10: reached EOF without closing quote `'`"),
	),
	errCase(
		`echo $((a b"`,
		langErr("1:11: not a valid arithmetic operator: `b`"),
	),
	errCase(
		"echo $((()))",
		langErr("1:9: `(` must be followed by an expression"),
	),
	errCase(
		"echo $(((3))",
		langErr("1:6: reached EOF without matching `$(` with `)`"),
	),
	errCase(
		"echo $((+))",
		langErr("1:9: `+` must be followed by an expression"),
	),
	errCase(
		"echo $((a b c))",
		langErr("1:11: not a valid arithmetic operator: `b`"),
	),
	errCase(
		"echo $((a ; c))",
		langErr("1:11: not a valid arithmetic operator: `;`"),
	),
	errCase(
		"echo $((abs (1)))",
		langErr("1:13: not a valid arithmetic operator: `(`", LangZsh),
	),
	errCase(
		"echo $((f(,1)))",
		langErr("1:10: `(` must be followed by an expression", LangZsh),
	),
	errCase(
		"echo $((f(1,)))",
		langErr("1:12: `,` must be followed by an expression", LangZsh),
	),
	errCase(
		"echo $((f(1 2)))",
		langErr("1:10: reached LitWord without matching `(` with `)`", LangZsh),
	),
	errCase(
		"echo $((f(1",
		langErr("1:10: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"echo $((a *))",
		langErr("1:11: `*` must be followed by an expression"),
	),
	errCase(
		"echo $((++))",
		langErr("1:9: `++` must be followed by a literal"),
	),
	errCase(
		"echo $((a ? b))",
		langErr("1:11: ternary operator missing `:` after `?`"),
	),
	errCase(
		"echo $((a : b))",
		langErr("1:11: ternary operator missing `?` before `:`"),
	),
	errCase(
		"echo $((/",
		langErr("1:9: `/` must follow an expression"),
	),
	errCase(
		"echo $((:",
		langErr("1:9: ternary operator missing `?` before `:`"),
	),
	errCase(
		"echo $(((a)+=b))",
		langErr("1:12: `+=` must follow a name"),
		flipConfirm(LangMirBSDKorn|LangZsh), // mksh and zsh assign to a parenthesized name
	),
	errCase(
		"echo $((1=2))",
		langErr("1:10: `=` must follow a name"),
	),
	errCase(
		"echo $(($0=2))",
		langErr("1:11: `=` must follow a name"),
		flipConfirmAll,
	),
	errCase(
		"echo $(($(a)=2))",
		langErr("1:13: `=` must follow a name"),
		flipConfirmAll,
	),
	errCase(
		"echo $((1'2`))",
		langErr("1:10: reached EOF without closing quote `'`"),
	),
	errCase(
		"<<EOF\n$(()a",
		langErr("2:3: anonymous functions are a zsh feature; tried parsing as LANG", LangPOSIX|LangBash|LangBats),
		langErr("2:5: statements must be separated by &, ; or a newline", LangMirBSDKorn),
		langErr("2:1: reached EOF without matching `$(` with `)`", LangZsh),
	),
	errCase(
		"<<EOF\n`))",
		langErr("2:2: `)` can only be used to close a subshell"),
	),
	errCase(
		"echo ${foo",
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	errCase(
		"echo ${à}",
		langErr("1:8: invalid parameter name"),
		langErr("1:8: not a valid parameter expansion operator: `à`", LangZsh), // not great, but seems like an edge case
		flipConfirm(LangZsh), // zsh allows non-ASCII letters in names
	),
	errCase(
		"echo ${1a}",
		langErr("1:8: invalid parameter name"),
	),
	errCase(
		"echo ${foo-bar",
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	errCase(
		"#foo\n{ bar;",
		langErr("2:1: reached EOF without matching `{` with `}`"),
	),
	errCase(
		`echo "foo${bar"`,
		langErr("1:15: not a valid parameter expansion operator: `\"`"),
	),
	errCase(
		"echo ${%",
		langErr("1:6: `${%foo}` is a mksh feature; tried parsing as LANG"),
		langErr("1:9: invalid parameter name", LangMirBSDKorn),
	),
	errCase(
		"echo ${+",
		langErr("1:6: `${+foo}` is a zsh feature; tried parsing as LANG"),
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh),
	),
	errCase(
		"echo ${#${",
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG"),
		langErr("1:9: reached EOF without matching `${` with `}`", LangZsh),
	),
	errCase(
		"echo ${#$(",
		langErr("1:9: nested parameter expansions are a zsh feature; tried parsing as LANG"),
		langErr("1:9: reached EOF without matching `$(` with `)`", LangZsh),
	),
	errCase(
		"echo ${(",
		langErr("1:6: parameter expansion flags are a zsh feature; tried parsing as LANG"),
		langErr("1:8: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"echo $$(foo)",
		langErr("1:8: a command can only contain words and redirects; encountered `(`", LangPOSIX|LangBash|LangMirBSDKorn|LangBats),
	),
	errCase(
		"echo ${##",
		langErr("1:6: reached EOF without matching `${` with `}`"),
	),
	errCase(
		"echo ${#<}",
		langErr("1:9: not a valid parameter expansion operator: `<`"),
	),
	errCase(
		"echo ${%<}",
		langErr("1:8: invalid parameter name", LangMirBSDKorn),
	),
	errCase(
		"echo ${!<}",
		langErr("1:9: not a valid parameter expansion operator: `<`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${@foo}",
		langErr("1:9: `@` cannot be followed by a word"),
	),
	errCase(
		"echo ${$needbraces}",
		langErr("1:9: `$` cannot be followed by a word"),
	),
	errCase(
		"echo ${?foo}",
		langErr("1:9: `?` cannot be followed by a word"),
	),
	errCase(
		"echo ${-foo}",
		langErr("1:9: `-` cannot be followed by a word"),
	),
	errCase(
		`echo ${"bad"}`,
		langErr("1:6: invalid nested parameter expansion", LangZsh),
	),
	errCase(
		`echo ${"$needbraces"}`,
		langErr("1:10: `$` cannot be followed by a word", LangZsh),
	),
	errCase(
		`echo ${"${foo}}`,
		langErr("1:8: reached `}` without closing quote `\"`", LangZsh),
	),
	errCase(
		`echo ${"${foo}bad"}`,
		langErr("1:6: invalid nested parameter expansion", LangZsh),
	),
	errCase(
		"echo ${${nested}foo}",
		langErr("1:17: nested parameter expansion cannot be followed by a word", LangZsh),
	),
	errCase(
		"echo ${@[@]} ${@[*]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${${nested}[@]",
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh),
	),
	errCase(
		"echo ${*[@]} ${*[*]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${#[x]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${$[0]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${?[@]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${2[@]}",
		langErr("1:9: cannot index a special parameter name", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo*}",
		langErr("1:11: not a valid parameter expansion operator: `*`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo;}",
		langErr("1:11: not a valid parameter expansion operator: `;`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo!}",
		langErr("1:11: not a valid parameter expansion operator: `!`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${#foo:-bar}",
		langErr("1:12: cannot combine multiple parameter expansion operators", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${%foo:1:3}",
		langErr("1:12: cannot combine multiple parameter expansion operators", LangMirBSDKorn),
	),
	errCase(
		"echo ${#foo%x}",
		langErr("1:12: cannot combine multiple parameter expansion operators", LangMirBSDKorn),
	),
	errCase(
		"echo foo\n;",
		langErr("2:1: `;` can only immediately follow a statement"),
		flipConfirm(LangZsh), // zsh allows empty commands
	),
	errCase(
		"<<$ <<0\n$(<<$<<",
		langErr("2:6: `<<` must be followed by a word", LangBash|LangMirBSDKorn),
	),
	errCase(
		"(foo) bar",
		langErr("1:7: statements must be separated by &, ; or a newline"),
	),
	errCase(
		"{ foo; } bar",
		langErr("1:10: statements must be separated by &, ; or a newline"),
	),
	errCase(
		"if foo; then bar; fi bar",
		langErr("1:22: statements must be separated by &, ; or a newline"),
	),
	errCase(
		"case",
		langErr("1:1: `case` must be followed by a word"),
	),
	errCase(
		"case i",
		langErr("1:1: `case x` must be followed by `in`"),
	),
	errCase(
		"case i in 3) foo;",
		langErr("1:1: `case` statement must end with `esac`"),
	),
	errCase(
		"case i in 3) foo; 4) bar; esac",
		langErr("1:20: a command can only contain words and redirects; encountered `)`"),
	),
	errCase(
		"case i in 3&) foo;",
		langErr("1:12: case patterns must be separated with `|`"),
	),
	errCase(
		"case $i in &) foo;",
		langErr("1:12: case patterns must consist of words"),
	),
	errCase(
		"case i in (",
		langErr("1:11: case patterns must consist of words"),
	),
	errCase(
		"case i {",
		langErr("1:1: `case i {` is a mksh feature; tried parsing as LANG"),
		langErr("1:1: `case` statement must end with `}`", LangMirBSDKorn),
	),
	errCase(
		"case i { x) y ;;",
		langErr("1:1: `case` statement must end with `}`", LangMirBSDKorn),
	),
	errCase(
		"\"`\"",
		langErr("1:3: reached EOF without closing quote `\"`"),
	),
	errCase(
		"`\"`",
		langErr("1:2: reached \"`\" without closing quote `\"`"),
	),
	errCase(
		"`\\```",
		langErr("1:3: reached EOF without closing quote \"`\""),
	),
	errCase(
		"`{\nfoo`",
		langErr("1:2: reached \"`\" without matching `{` with `}`"),
	),
	errCase(
		"echo \"`)`\"",
		langErr("1:8: `)` can only be used to close a subshell"),
		flipConfirm(LangPOSIX), // dash bug?
	),
	errCase(
		"<<$bar\n$bar",
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirmAll, // we are stricter
	),
	errCase(
		"<<${bar}\n${bar}",
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirmAll, // we are stricter
	),
	errCase(
		"<<$(bar)\n$(bar)",
		langErr("1:3: expansions not allowed in heredoc words", LangBash),
		flipConfirmAll, // we are stricter
	),

	errCase(
		"<<$-\n$-",
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirmAll, // we are stricter
	),
	errCase(
		"<<`bar`\n`bar`",
		langErr("1:3: expansions not allowed in heredoc words"),
		flipConfirmAll, // we are stricter
	),
	errCase(
		"<<\"$bar\"\n$bar",
		langErr("1:4: expansions not allowed in heredoc words"),
		flipConfirmAll, // we are stricter
	),
	errCase(
		"<<a <<0\n$(<<$<<",
		langErr("2:6: `<<` must be followed by a word"),
	),
	errCase(
		`""()`,
		langErr("1:1: invalid func name"),
		flipConfirm(LangMirBSDKorn), // TODO: support non-literal func names, even empty ones?
	),
	errCase(
		"]] )",
		langErr("1:1: `]]` can only be used to close a test"),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"((foo",
		langErr("1:1: reached EOF without matching `((` with `))`", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:2: reached EOF without matching `(` with `)`", LangPOSIX),
		flipConfirm(LangMirBSDKorn), // mksh closes `((` at EOF
	),
	errCase(
		"echo ((foo",
		langErr("1:6: `((` can only be used to open an arithmetic cmd", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `foo(` must be followed by `)`", LangPOSIX),
	),
	errCase(
		"echo |&",
		langErr("1:6: `|&` must be followed by a statement", LangBash|LangZsh),
		langErr("1:6: `|` must be followed by a statement", LangPOSIX),
	),
	errCase(
		"|& a",
		langErr("1:1: `|&` is not a valid start for a statement", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"foo |& bar",
		langErr("1:5: `|` must be followed by a statement", LangPOSIX),
	),
	errCase(
		"let",
		langErr("1:1: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let a+ b",
		langErr("1:6: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let + a",
		langErr("1:5: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let a ++",
		langErr("1:7: `++` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let (a)++",
		langErr("1:8: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let 1++",
		langErr("1:6: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let $0++",
		langErr("1:7: `++` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangBash|LangMirBSDKorn|LangZsh), // `$0` expands to a name at run time
	),
	errCase(
		"let --(a)",
		langErr("1:5: `--` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let --$a",
		langErr("1:5: `--` must be followed by a literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let a+\n",
		langErr("1:6: `+` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let ))",
		langErr("1:1: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"`let !`",
		langErr("1:6: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let a:b",
		langErr("1:6: ternary operator missing `?` before `:`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"let a+b=c",
		langErr("1:8: `=` must follow a name", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"`let` { foo; }",
		langErr("1:2: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"$(let)",
		langErr("1:3: `let` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[",
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ ]]",
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a",
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a ||",
		langErr("1:6: `||` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a && &&",
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a && ]]",
		langErr("1:6: `&&` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a ==",
		langErr("1:6: `==` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a =~",
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
		langErr("1:6: regex tests are a bash/zsh feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"[[ -f a",
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a -nt b",
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a =~ b",
		langErr("1:1: reached EOF without matching `[[` with `]]`", LangBash|LangZsh),
	),
	errCase(
		"[[ a b c ]]",
		langErr("1:6: not a valid test operator: `b`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a b$x c ]]",
		langErr("1:6: test operator words must consist of a single literal", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a & b ]]",
		langErr("1:6: not a valid test operator: `&`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ true && () ]]",
		langErr("1:12: `(` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ true && (&& ]]",
		langErr("1:12: `(` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ a == ! b ]]",
		langErr("1:11: not a valid test operator: `b`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ (! ) ]]",
		langErr("1:5: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ ! && ]]",
		langErr("1:4: `!` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ (-e ) ]]",
		langErr("1:5: `-e` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"[[ (a) == b ]]",
		langErr("1:8: expected `&&`, `||` or `]]` after complex expr", LangBash|LangMirBSDKorn|LangZsh),
		langErr("1:1: `[[ ]]` tests are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"[[ a =~ ; ]]",
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
	),
	errCase(
		"[[ a =~ )",
		langErr("1:6: `=~` must be followed by a word", LangBash|LangZsh),
	),
	errCase(
		"[[ a =~ ())",
		langErr("1:1: reached `)` without matching `[[` with `]]`", LangBash|LangZsh),
	),
	errCase(
		"[[ >",
		langErr("1:1: `[[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"local (",
		langErr("1:7: `local` must be followed by names or assignments", LangBash),
		langErr("1:7: reached EOF without matching `(` with `)`", LangZsh),
	),
	errCase(
		"declare 0=${o}",
		langErr("1:9: invalid var name", LangBash|LangZsh),
		flipConfirm(LangZsh), // zsh can assign to positional parameters
	),
	errCase(
		"declare ab=${o})",
		langErr("1:16: statements must be separated by &, ; or a newline", LangBash|LangZsh),
	),
	errCase(
		"export ab=$0(",
		langErr("1:13: `export` must be followed by names or assignments", LangBash),
		langErr("1:13: reached EOF without matching `(` with `)`", LangZsh),
		flipConfirm(LangZsh), // zsh treats an unmatched `(` as a literal
	),
	errCase(
		"declare {x,y}=(1 2)",
		langErr("1:15: `declare` must be followed by names or assignments", LangBash),
	),
	errCase(
		"a=(<)",
		langErr("1:4: array element values must be words", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"a=([)",
		langErr("1:4: `[` must be followed by an expression", LangBash),
		langErr("1:4: reached EOF without matching `[` with `]`", LangZsh),
		flipConfirm(LangZsh), // zsh treats an unmatched `[` as a literal
	),
	errCase(
		"a=([i)",
		langErr("1:4: reached `)` without matching `[` with `]`", LangBash),
		langErr("1:4: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"a=([i])",
		langErr("1:4: `[x]` must be followed by `=`", LangBash|LangZsh),
		flipConfirmAll, // without "=", the element is a glob word
	),
	errCase(
		"a[i]=(y)",
		langErr("1:5: arrays cannot be nested", LangBash),
	),
	errCase(
		"a=([i]=(y))",
		langErr("1:7: arrays cannot be nested", LangBash|LangZsh),
	),
	errCase(
		"o=([0]=#",
		langErr("1:8: array element values must be words", LangBash|LangZsh),
	),
	errCase(
		"a=(x y) foo",
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh),
		flipConfirmAll, // stringifies
	),
	errCase(
		"a[2]=x foo",
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh),
		flipConfirmAll, // stringifies
	),
	errCase(
		"a=(x y) local foo",
		langErr("1:1: inline variables cannot be arrays", LangBash|LangZsh),
		flipConfirmAll, // stringifies
	),
	errCase(
		"function",
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:1: `foo()` must be followed by a statement", LangZsh),
		flipConfirm(LangZsh), // zsh allows a missing function body at EOF
	),
	errCase(
		"function foo(",
		langErr("1:1: `function foo(` must be followed by `)`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"function `function",
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:11: `foo()` must be followed by a statement", LangZsh),
	),
	errCase(
		`function "foo"(){}`,
		langErr("1:1: `function` must be followed by a name", LangBash|LangMirBSDKorn),
		langErr("1:10: invalid func name", LangZsh),
		flipConfirm(LangZsh), // TODO: support non-literal func names
	),
	errCase(
		"function foo()",
		langErr("1:1: `foo()` must be followed by a statement", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangZsh), // zsh allows a missing function body at EOF
	),
	errCase(
		">f function foo { a; }",
		langErr("1:22: `}` can only be used to close a block", LangPOSIX),
	),
	errCase(
		"@test",
		langErr("1:1: `@test` must be followed by a description word", LangBats),
	),
	errCase(
		"@test 'desc'",
		langErr("1:1: `@test \"desc\"` must be followed by a statement", LangBats),
	),
	errCase(
		"echo <<<",
		langErr("1:6: `<<<` must be followed by a word", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"a[",
		langErr("1:2: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:2: reached EOF without matching `[` with `]`", LangZsh),
		flipConfirm(LangMirBSDKorn), // mksh runs `a[` as a command
	),
	errCase(
		"a[b",
		langErr("1:2: reached EOF without matching `[` with `]`", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangMirBSDKorn), // mksh runs `a[` as a command
	),
	errCase(
		"a[[",
		langErr("1:3: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn),
		langErr("1:2: reached EOF without matching `[` with `]`", LangZsh),
		flipConfirm(LangMirBSDKorn), // mksh runs `a[` as a command
	),
	errCase(
		"echo $((a[))",
		langErr("1:10: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:10: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"echo $((a[b))",
		langErr("1:10: reached `)` without matching `[` with `]`", LangBash|LangMirBSDKorn),
		langErr("1:10: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"echo $((a[]))",
		langErr("1:10: `[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangMirBSDKorn|LangZsh), // mksh and zsh only reject an empty subscript at run time, if at all
	),
	errCase(
		"echo $((x$t[",
		langErr("1:12: `[` must follow a name like a[i]", LangBash|LangMirBSDKorn),
		langErr("1:12: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"echo $[foo",
		langErr("1:6: reached EOF without matching `$[` with `]`", LangBash),
	),
	errCase(
		"echo $'",
		langErr("1:6: reached EOF without closing quote `'`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		`echo $"`,
		langErr("1:6: reached EOF without closing quote `\"`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo @(",
		langErr("1:6: reached EOF without matching `@(` with `)`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo @(a",
		langErr("1:6: reached EOF without matching `@(` with `)`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo @([abc)])",
		langErr("1:14: a command can only contain words and redirects; encountered `)`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"((@(",
		langErr("1:4: not a valid arithmetic operator: `(`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"time { foo;",
		langErr("1:6: reached EOF without matching `{` with `}`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"time ! ! true",
		langErr("1:6: cannot negate a command multiple times", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangBash|LangMirBSDKorn), // bash and mksh cancel out the two
	),
	errCase(
		"coproc",
		langErr("1:1: coproc clause requires a command", LangBash|LangZsh),
		flipConfirm(LangZsh), // zsh runs an empty coprocess
	),
	errCase(
		"coproc\n$",
		langErr("1:1: coproc clause requires a command", LangBash|LangZsh),
		flipConfirm(LangZsh),
	),
	errCase(
		"foo | coproc bar",
		langErr("1:7: `coproc` can only be used to start a pipeline", LangZsh),
	),
	errCase(
		">f coproc foo",
		langErr("1:4: `coproc` can only be used to start a pipeline", LangZsh),
	),
	errCase(
		"coproc coproc foo",
		langErr("1:8: `coproc` can only be used to start a pipeline", LangZsh),
	),
	errCase(
		"! coproc foo",
		langErr("1:3: `coproc` cannot be negated", LangZsh),
	),
	errCase(
		"coproc ! foo",
		langErr("1:8: `!` can only be used in full statements", LangZsh),
	),
	errCase(
		"coproc declare (",
		langErr("1:16: `declare` must be followed by names or assignments", LangBash),
	),
	errCase(
		"echo ${foo[1 2]}",
		langErr("1:14: not a valid arithmetic operator: `2`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo[}",
		langErr("1:11: `[` must be followed by an expression", LangBash|LangMirBSDKorn),
		langErr("1:11: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"echo ${foo[a[b]}",
		langErr("1:11: reached EOF without matching `[` with `]`", LangZsh),
	),
	errCase(
		"echo ${foo]}",
		langErr("1:11: not a valid parameter expansion operator: `]`", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"echo ${foo[]}",
		langErr("1:11: `[` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirm(LangMirBSDKorn), // mksh evaluates an empty subscript as 0
	),
	errCase(
		"echo ${a/\n",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${a/''",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${a-\n",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo:",
		langErr("1:11: `:` must be followed by an expression", LangBash|LangMirBSDKorn),
	),
	errCase(
		"foo=force_expansion; echo ${foo:1 2}",
		langErr("1:35: not a valid arithmetic operator: `2`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo:1",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo:1:",
		langErr("1:13: `:` must be followed by an expression", LangBash|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo:1:2",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash|LangMirBSDKorn),
	),
	errCase(
		// A slice is always arithmetic, unlike a subscript such as ${foo[1,#]}.
		"echo ${foo:1:#2}",
		langErr("1:13: `:` must be followed by an expression", LangBash|LangMirBSDKorn|LangZsh),
		flipConfirmAll, // the shells only fail at expansion time
	),
	errCase(
		"echo ${foo:h",
		langErr("1:6: reached EOF without matching `${` with `}`", LangZsh),
	),
	errCase(
		"echo ${foo,",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash),
	),
	errCase(
		"echo ${foo@",
		langErr("1:11: @ expansion operator requires a literal", LangBash),
	),
	errCase(
		"foo=force_expansion; echo ${foo@}",
		langErr("1:33: @ expansion operator requires a literal", LangBash),
	),
	errCase(
		"echo ${foo@Q",
		langErr("1:6: reached EOF without matching `${` with `}`", LangBash),
	),
	errCase(
		"foo=force_expansion; echo ${foo@bar}",
		langErr("1:33: invalid @ expansion operator `bar`", LangBash),
	),
	errCase(
		"foo=force_expansion; echo ${foo@'Q'}",
		langErr("1:33: @ expansion operator requires a literal", LangBash),
	),
	errCase(
		"for ((;;",
		langErr("1:5: reached EOF without matching `((` with `))`", LangBash),
	),
	errCase(
		"for ((;;0000000",
		langErr("1:5: reached EOF without matching `((` with `))`", LangBash),
	),
	errCase(
		"echo <(",
		langErr("1:6: `<` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"echo >(",
		langErr("1:6: `>` must be followed by a word", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"echo {var}>foo",
		langErr("1:6: `{varname}` redirects are a bash/zsh feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
		// shells treat {var} as an argument, but we are a bit stricter
		// so that users won't think this will work like they expect in POSIX shell.
		flipConfirmAll,
	),
	errCase(
		"echo ;&",
		langErr("1:7: `&` can only immediately follow a statement", LangPOSIX),
		langErr("1:6: `;&` can only be used in a case clause", LangBash|LangMirBSDKorn|LangZsh),
	),
	errCase(
		"echo ;;&",
		langErr("1:6: `;;` can only be used in a case clause", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"echo ;|",
		langErr("1:7: `|` can only immediately follow a statement", LangPOSIX|LangBash),
		langErr("1:6: `;|` can only be used in a case clause", LangMirBSDKorn|LangZsh),
	),
	errCase(
		"for i in 1 2 3; { echo; }",
		langErr("1:17: for loops with braces are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"echo !(a)",
		langErr("1:6: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"echo $a@(b)",
		langErr("1:8: extended globs are a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"foo=(1 2)",
		langErr("1:5: arrays are a bash/mksh/zsh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"a=$c\n'",
		langErr("2:1: reached EOF without closing quote `'`"),
	),
	errCase(
		"echo ${!foo[@]}",
		langErr("1:6: `${!foo}` is a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"foo << < bar",
		langErr("1:5: `<<` must be followed by a word", LangPOSIX),
	),
	errCase(
		"echo ${foo,bar}",
		langErr("1:11: this expansion operator is a bash feature; tried parsing as LANG", LangPOSIX|LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@Q}",
		langErr("1:11: this expansion operator is a bash/mksh feature; tried parsing as LANG", LangPOSIX),
	),
	errCase(
		"echo ${foo@a}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@u}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@A}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@E}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@K}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@k}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@L}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@P}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"echo ${foo@U}",
		langErr("1:12: this expansion operator is a bash feature; tried parsing as LANG", LangMirBSDKorn),
	),
	errCase(
		"foo=force_expansion; echo ${foo@#}",
		langErr("1:33: this expansion operator is a mksh feature; tried parsing as LANG", LangBash),
	),
	errCase(
		"`\"`\\",
		langErr("1:2: reached \"`\" without closing quote `\"`"),
	),
}

func TestInputName(t *testing.T) {
	t.Parallel()
	in := "("
	want := "some-file.sh:1:1: `(` must be followed by a statement list"
	p := NewParser()
	_, err := p.Parse(strings.NewReader(in), "some-file.sh")
	if err == nil {
		t.Fatalf("Expected error in %q: %v", in, want)
	}
	got := err.Error()
	if got != want {
		t.Fatalf("Error mismatch in %q\nwant: %s\ngot:  %s",
			in, want, got)
	}
}

var errBadReader = fmt.Errorf("write: expected error")

type badReader struct{}

func (b badReader) Read(p []byte) (int, error) { return 0, errBadReader }

func TestReadErr(t *testing.T) {
	t.Parallel()
	p := NewParser()
	_, err := p.Parse(badReader{}, "")
	if err == nil {
		t.Fatalf("Expected error with bad reader")
	}
	if err != errBadReader {
		t.Fatalf("Error mismatch with bad reader:\nwant: %v\ngot:  %v",
			errBadReader, err)
	}
}

type strictStringReader struct {
	*strings.Reader
	gaveEOF bool
}

func newStrictReader(s string) *strictStringReader {
	return &strictStringReader{Reader: strings.NewReader(s)}
}

func (r *strictStringReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		if r.gaveEOF {
			return n, fmt.Errorf("duplicate EOF read")
		}
		r.gaveEOF = true
	}
	return n, err
}

func TestParseStmtsSeq(t *testing.T) {
	t.Parallel()
	p := NewParser()
	inReader, inWriter := io.Pipe()
	recv := make(chan bool, 10)
	errc := make(chan error, 1)
	go func() {
		var firstErr error
		for _, err := range p.StmtsSeq(inReader) {
			recv <- true
			if firstErr == nil && err != nil {
				firstErr = err
			}
		}
		errc <- firstErr
	}()
	io.WriteString(inWriter, "foo\n")
	<-recv
	io.WriteString(inWriter, "bar; baz")
	inWriter.Close()
	<-recv
	<-recv
	if err := <-errc; err != nil {
		t.Fatalf("Expected no error: %v", err)
	}
}

func TestParseStmtsSeqStopEarly(t *testing.T) {
	t.Parallel()
	p := NewParser()
	inReader, inWriter := io.Pipe()
	defer inWriter.Close()
	recv := make(chan bool, 10)
	errc := make(chan error, 1)
	go func() {
		var firstErr error
		for stmt, err := range p.StmtsSeq(inReader) {
			recv <- true
			if firstErr == nil && err != nil {
				firstErr = err
			}
			if stmt.Background {
				break
			}
		}
		errc <- firstErr
	}()
	io.WriteString(inWriter, "a\n")
	<-recv
	io.WriteString(inWriter, "b &\n") // stop here
	<-recv
	if err := <-errc; err != nil {
		t.Fatalf("Expected no error: %v", err)
	}
}

func TestParseStmtsSeqError(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"foo; )",
		"bar; <<EOF",
	} {
		t.Run("", func(t *testing.T) {
			// Other variants allow unclosed heredocs.
			p := NewParser(Variant(LangMirBSDKorn))
			recv := make(chan bool, 10)
			errc := make(chan error, 1)
			go func() {
				var firstErr error
				for _, err := range p.StmtsSeq(strings.NewReader(in)) {
					recv <- true
					if firstErr == nil && err != nil {
						firstErr = err
					}
				}
				errc <- firstErr
			}()
			<-recv
			if err := <-errc; err == nil {
				t.Fatalf("Expected an error in %q, but got nil", in)
			}
		})
	}
}

func TestParseSeqStopEarly(t *testing.T) {
	t.Parallel()
	for _, lang := range []LangVariant{LangBash, LangMirBSDKorn} {
		for _, in := range []string{
			"foo\nbar\n",
			"foo; )",
			"if true; then\n",
			"foo 'incomp\n",
			"cat <<EOF\n",
			"cat <<EOF;\n",
			"cat <<EOF;\nbody",
			"cat <<EOF;\nbody\nEOF\n",
		} {
			t.Run(fmt.Sprintf("%s/%q", lang, in), func(t *testing.T) {
				p := NewParser(Variant(lang))
				stopAnywhere(func() iter.Seq2[*Stmt, error] {
					return p.StmtsSeq(strings.NewReader(in))
				})
				stopAnywhere(func() iter.Seq2[[]*Stmt, error] {
					return p.InteractiveSeq(strings.NewReader(in))
				})
			})
		}
	}
}

func TestParseInteractiveSeq(t *testing.T) {
	t.Parallel()
	// Each yield shows the number of statements, followed by ">" if
	// the parser is waiting for more lines to complete a statement.
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"\n", []string{"0"}},
		{"echo foo\n", []string{"1"}},
		{"foo; bar\nbaz\n", []string{"2", "1"}},
		{"if true\nthen :\nfi\n", []string{"0>", "0>", "1"}},
		{"cat <<EOF\nbody\nEOF\n", []string{"0>", "0>", "1"}},
		{"cat <<EOF;\nbody\nEOF\n", []string{"0>", "0>", "1"}},
		// Like Bash, run a last line without a newline.
		{"echo foo", []string{"1"}},
		{"foo\nbar", []string{"1", "1"}},
		// Like Bash, EOF ends a heredoc.
		{"cat <<EOF\n", []string{"0>", "1"}},
		{"cat <<EOF;\n", []string{"0>", "1"}},
		{"cat <<EOF;\nbody\n", []string{"0>", "0>", "1"}},
		{"cat <<EOF;\nbody", []string{"0>", "1"}},
		// Peeking past the end of a line also waits for more lines.
		{"a[1]\\\n=x\n", []string{"0>", "1"}},
		{"((x = 1 +\n2))\n", []string{"0>", "1"}},
		{"$((1 +\n2))\n", []string{"0>", "1"}},
		{"((echo a\n) )\n", []string{"0>", "1"}},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q", tc.in), func(t *testing.T) {
			p := NewParser()
			var got []string
			for stmts, err := range p.InteractiveSeq(iotest.OneByteReader(strings.NewReader(tc.in))) {
				qt.Assert(t, qt.IsNil(err))
				s := fmt.Sprint(len(stmts))
				if p.Incomplete() {
					s += ">"
				}
				got = append(got, s)
			}
			qt.Assert(t, qt.DeepEquals(got, tc.want))
		})
	}
}

// stopAnywhere breaks out of a sequence after each of its yields in turn.
// The runtime panics if the sequence yields again after a break.
func stopAnywhere[V any](seq func() iter.Seq2[V, error]) {
	total := 0
	for range seq() {
		total++
	}
	for n := 1; n <= total; n++ {
		i := 0
		for range seq() {
			if i++; i == n {
				break
			}
		}
	}
}

func TestParseWords(t *testing.T) {
	t.Parallel()
	p := NewParser()
	inReader, inWriter := io.Pipe()
	recv := make(chan bool, 10)
	errc := make(chan error, 1)
	go func() {
		errc <- p.Words(inReader, func(w *Word) bool {
			recv <- true
			return true
		})
	}()
	// TODO: Allow a single space to end parsing a word. At the moment, the
	// parser must read the next non-space token (the next literal or
	// newline, in this case) to finish parsing a word.
	io.WriteString(inWriter, "foo ")
	io.WriteString(inWriter, "bar\n")
	<-recv
	io.WriteString(inWriter, "baz etc")
	inWriter.Close()
	<-recv
	<-recv
	<-recv
	if err := <-errc; err != nil {
		t.Fatalf("Expected no error: %v", err)
	}
}

func TestParseWordsZsh(t *testing.T) {
	t.Parallel()
	p := NewParser(Variant(LangZsh))
	var got []string
	for w, err := range p.WordsSeq(strings.NewReader(`a}} {b} c}d "e"}`)) {
		qt.Assert(t, qt.IsNil(err))
		got = append(got, w.Lit())
	}
	// Like zsh's ${(z)x}, split an unmatched '}' off the end of a word.
	qt.Assert(t, qt.DeepEquals(got, []string{"a}", "}", "{b}", "c}d", "", "}"}))
}

func TestParseWordsStopEarly(t *testing.T) {
	t.Parallel()
	p := NewParser()
	r := strings.NewReader("a\nb\nc\n")
	parsed := 0
	err := p.Words(r, func(w *Word) bool {
		parsed++
		return w.Lit() != "b"
	})
	if err != nil {
		t.Fatalf("Expected no error: %v", err)
	}
	if want := 2; parsed != want {
		t.Fatalf("wanted %d words parsed, got %d", want, parsed)
	}
}

func TestParseWordsError(t *testing.T) {
	t.Parallel()
	in := "foo )"
	p := NewParser()
	recv := make(chan bool, 10)
	errc := make(chan error, 1)
	go func() {
		errc <- p.Words(strings.NewReader(in), func(w *Word) bool {
			recv <- true
			return true
		})
	}()
	<-recv
	want := "1:5: `)` is not a valid word"
	got := fmt.Sprintf("%v", <-errc)
	if got != want {
		t.Fatalf("Expected %q as an error, but got %q", want, got)
	}
}

var documentTests = []struct {
	in   string
	want []WordPart
}{
	{
		"foo",
		[]WordPart{lit("foo")},
	},
	{
		" foo  $bar",
		[]WordPart{
			lit(" foo  "),
			litParamExp("bar"),
		},
	},
	{
		"$bar\n\n",
		[]WordPart{
			litParamExp("bar"),
			lit("\n\n"),
		},
	},
}

func TestParseDocument(t *testing.T) {
	t.Parallel()
	p := NewParser()

	for _, tc := range documentTests {
		t.Run("", func(t *testing.T) {
			got, err := p.Document(strings.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			Walk(got, sanityChecker{tb: t, src: tc.in}.visit)
			want := &Word{Parts: tc.want}
			qt.Assert(t, qt.CmpEquals(got, want, cmpOpt))
		})
	}
}

func TestParseDocumentError(t *testing.T) {
	t.Parallel()
	in := "foo $("
	p := NewParser()
	_, err := p.Document(strings.NewReader(in))
	want := "1:5: reached EOF without matching `$(` with `)`"
	got := fmt.Sprintf("%v", err)
	if got != want {
		t.Fatalf("Expected %q as an error, but got %q", want, got)
	}
}

var arithmeticTests = []struct {
	in   string
	want ArithmExpr
}{
	{
		"foo",
		litWord("foo"),
	},
	{
		"3 + 4",
		&BinaryArithm{
			Op: Add,
			X:  litWord("3"),
			Y:  litWord("4"),
		},
	},
	{
		"3 + 4 + 5",
		&BinaryArithm{
			Op: Add,
			X: &BinaryArithm{
				Op: Add,
				X:  litWord("3"),
				Y:  litWord("4"),
			},
			Y: litWord("5"),
		},
	},
	{
		"1 ? 0 : 2",
		&BinaryArithm{
			Op: TernQuest,
			X:  litWord("1"),
			Y: &BinaryArithm{
				Op: TernColon,
				X:  litWord("0"),
				Y:  litWord("2"),
			},
		},
	},
	{
		"a = 3, ++a, a--",
		&BinaryArithm{
			Op: Comma,
			X: &BinaryArithm{
				Op: Comma,
				X: &BinaryArithm{
					Op: Assgn,
					X:  litWord("a"),
					Y:  litWord("3"),
				},
				Y: &UnaryArithm{
					Op: Inc,
					X:  litWord("a"),
				},
			},
			Y: &UnaryArithm{
				Op:   Dec,
				Post: true,
				X:    litWord("a"),
			},
		},
	},
}

func TestParseArithmetic(t *testing.T) {
	t.Parallel()
	p := NewParser()

	for _, tc := range arithmeticTests {
		t.Run("", func(t *testing.T) {
			got, err := p.Arithmetic(strings.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			Walk(got, sanityChecker{tb: t, src: tc.in}.visit)
			qt.Assert(t, qt.CmpEquals(got, tc.want, cmpOpt))
		})
	}
}

func TestParseArithmeticError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in, want string
	}{
		{"3 +", "1:3: `+` must be followed by an expression"},
		{"3 4", "1:3: unexpected `4` after the arithmetic expression"},
		{"a)", "1:2: unexpected `)` after the arithmetic expression"},
	}
	for _, tc := range tests {
		t.Run("", func(t *testing.T) {
			p := NewParser()
			_, err := p.Arithmetic(strings.NewReader(tc.in))
			qt.Assert(t, qt.Equals(fmt.Sprintf("%v", err), tc.want))
		})
	}
}

var stopAtTests = []struct {
	in   string
	stop string
	want any
}{
	{
		"foo bar", "$$",
		litCall("foo", "bar"),
	},
	{
		"$foo $", "$$",
		call(word(litParamExp("foo")), litWord("$")),
	},
	{
		"echo foo $$", "$$",
		litCall("echo", "foo"),
	},
	{
		"$$", "$$",
		&File{},
	},
	{
		"echo foo\n$$\n", "$$",
		litCall("echo", "foo"),
	},
	{
		"echo foo; $$", "$$",
		litCall("echo", "foo"),
	},
	{
		"echo foo; $$", "$$",
		litCall("echo", "foo"),
	},
	{
		"echo foo;$$", "$$",
		litCall("echo", "foo"),
	},
	{
		"echo '$$'", "$$",
		call(litWord("echo"), word(sglQuoted("$$"))),
	},
	{
		// The read buffer ends right after the first `$`.
		"echo " + strings.Repeat("a", bufSize-7) + " $$ x", "$$",
		litCall("echo", strings.Repeat("a", bufSize-7)),
	},
	{
		// Peeking past a trailing backslash empties the read buffer.
		"\\", "0",
		litCall("\\"),
	},
	{"echo ñx", "ñx", litCall("echo")},
	{"echo ñy", "ñx", litCall("echo", "ñy")},
}

func TestParseStopAt(t *testing.T) {
	t.Parallel()
	for _, c := range stopAtTests {
		p := NewParser(StopAt(c.stop))
		want := fullProg(c.want)
		t.Run("", singleParse(p, c.in, want))
	}
}

func TestValidName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"Empty", "", false},
		{"Simple", "foo", true},
		{"MixedCase", "Foo", true},
		{"Underscore", "_foo", true},
		{"NumberPrefix", "3foo", false},
		{"NumberSuffix", "foo3", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidName(tc.in)
			if got != tc.want {
				t.Fatalf("ValidName(%q) got %t, wanted %t",
					tc.in, got, tc.want)
			}
		})
	}
}

func TestIsIncomplete(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in       string
		notWords bool
		want     bool
	}{
		{in: "foo\n", want: false},
		{in: "foo;", want: false},
		{in: "\n", want: false},
		{in: "badsyntax)", want: false},
		{in: "foo 'incomp", want: true},
		{in: `foo "incomp`, want: true},
		{in: "foo ${incomp", want: true},
		{in: "foo @(incomp", want: true},
		{in: "foo @($x|incomp", want: true},

		{in: "foo; 'incomp", notWords: true, want: true},
		{in: `foo; "incomp`, notWords: true, want: true},
		{in: " (incomp", notWords: true, want: true},
	}
	p := NewParser()
	for i, tc := range tests {
		t.Run(fmt.Sprintf("Parse%02d", i), func(t *testing.T) {
			r := strings.NewReader(tc.in)
			_, err := p.Parse(r, "")
			if got := IsIncomplete(err); got != tc.want {
				t.Fatalf("%q got %t, wanted %t", tc.in, got, tc.want)
			}
		})
		t.Run(fmt.Sprintf("Interactive%02d", i), func(t *testing.T) {
			r := strings.NewReader(tc.in)
			var firstErr error
			for _, err := range p.InteractiveSeq(r) {
				if firstErr == nil && err != nil {
					firstErr = err
				}
			}
			if got := IsIncomplete(firstErr); got != tc.want {
				t.Fatalf("%q got %t, wanted %t", tc.in, got, tc.want)
			}
		})
		if !tc.notWords {
			t.Run(fmt.Sprintf("WordsSeq%02d", i), func(t *testing.T) {
				r := strings.NewReader(tc.in)
				var firstErr error
				for _, err := range p.WordsSeq(r) {
					if firstErr == nil && err != nil {
						firstErr = err
					}
				}
				if got := IsIncomplete(firstErr); got != tc.want {
					t.Fatalf("%q got %t, wanted %t", tc.in, got, tc.want)
				}
			})
		}
	}
}

func TestPosEdgeCases(t *testing.T) {
	in := "`\\\\foo`\n" + // one escaped backslash and 3 bytes
		"\x00foo\x00bar\n" // 8 bytes and newline
	p := NewParser()
	f, err := p.Parse(strings.NewReader(in), "")
	qt.Assert(t, qt.IsNil(err))
	cmdSubst := f.Stmts[0].Cmd.(*CallExpr).Args[0].Parts[0].(*CmdSubst)
	lit := cmdSubst.Stmts[0].Cmd.(*CallExpr).Args[0].Parts[0].(*Lit)

	qt.Check(t, qt.Equals(lit.Value, `\foo`))
	// Note that positions of literals with escape sequences inside backquote command substitutions
	// are weird, since we effectively skip over the double escaping in the literal value and positions.
	// Even though the input source has '\\foo' between columns 2 and 7 (length 5)
	// we end up keeping '\foo' between columns 3 and 7 (length 4).
	qt.Check(t, qt.Equals(lit.ValuePos.String(), "1:3"))
	qt.Check(t, qt.Equals(lit.ValueEnd.String(), "1:7"))

	// Check that we skip over null bytes when counting columns.
	qt.Check(t, qt.Equals(f.Stmts[1].Pos().String(), "2:2"))
	qt.Check(t, qt.Equals(f.Stmts[1].End().String(), "2:9"))

	// Each zsh modifier starts after its colon.
	p = NewParser(Variant(LangZsh))
	f, err = p.Parse(strings.NewReader("${a:h:t}"), "")
	qt.Assert(t, qt.IsNil(err))
	pe := f.Stmts[0].Cmd.(*CallExpr).Args[0].Parts[0].(*ParamExp)
	qt.Check(t, qt.Equals(pe.Modifiers[0].Pos().String(), "1:5"))
	qt.Check(t, qt.Equals(pe.Modifiers[1].Pos().String(), "1:7"))

	// A quoted heredoc body starting with an escaped newline starts at its backslash.
	f, err = NewParser().Parse(strings.NewReader("cat <<'EOF'\n\\\nfoo\nEOF"), "")
	qt.Assert(t, qt.IsNil(err))
	lit = f.Stmts[0].Redirs[0].Hdoc.Parts[0].(*Lit)
	qt.Check(t, qt.Equals(lit.ValuePos.String(), "2:1"))
	qt.Check(t, qt.Equals(lit.ValuePos.Offset(), uint(12)))

	// A quoted heredoc closing at a lone backslash ends after it,
	// even within backquotes or with a CRLF newline.
	for _, tc := range []struct{ in, end string }{
		{"cat <<'\\'\nfoo\n\\\n", "3:2"},
		{"`cat <<'\\'\nfoo\n\\\\\n`", "3:3"},
		{"cat <<'\\'\r\nfoo\r\n\\\r\n", "3:3"},
	} {
		f, err := NewParser().Parse(strings.NewReader(tc.in), "")
		qt.Assert(t, qt.IsNil(err))
		Walk(f, func(node Node) bool {
			if rd, ok := node.(*Redirect); ok {
				qt.Check(t, qt.Equals(rd.Hdoc.End().String(), tc.end), qt.Commentf("%q", tc.in))
			}
			return true
		})
	}
}

func TestLitEndEscapedNewline(t *testing.T) {
	t.Parallel()
	// A literal does not include trailing escaped newlines,
	// but it does include those followed by more of the literal.
	tests := []struct {
		lang     LangVariant
		in, lit  string
		want     string
		wantOffs uint
	}{
		{LangBash, "foo \\\n\tbar", "foo", "1:4", 3},
		{LangBash, "fo\\\no bar", "foo", "2:2", 5},
		{LangZsh, "a\\\n[(i)b]=x", "i", "2:4", 6},
		{LangBash, "cat <<'EOF'\nfoo\\\n", "foo\\\n", "3:1", 17},
		{LangBash, "cat <<EOF\n\\\n$foo\nEOF", "", "3:1", 12},
		{LangBash, "foo\\\n\tbar", "foo", "1:4", 3},
		{LangBash, "foo\\\r\n\tbar", "foo", "1:4", 3},
		{LangBash, "foo \\\r\nbar", "bar", "2:4", 10},
		{LangBash, "foo\\", "foo\\", "1:5", 4},
		{LangBash, "foo\\\n\\\n\tbar", "foo", "1:4", 3},
		{LangBash, "foo\\\n", "foo", "1:4", 3},
		{LangBash, "foo\\\n$bar", "foo", "1:4", 3},
		{LangBash, "foo\\\n\"bar\"", "foo", "1:4", 3},
		{LangBash, "echo $foo\\\n\tbar", "foo", "1:10", 9},
		{LangBash, "a=b\\\n\tc", "b", "1:4", 3},
		{LangBash, "echo \"foo\\\nbar\"", "foo", "1:10", 9},
		{LangBash, "`echo foo\\\\\n bar`", "foo", "1:10", 9},
		{LangZsh, "{ foo\\\n}", "foo", "1:6", 5},
		{LangZsh, "a=b}\\\n\techo", "b}", "1:5", 4},
		{LangZsh, "{ let x=1\\\n}", "1", "1:10", 9},
		{LangZsh, "${(\\\n)a}", "", "1:4", 3},
	}
	for _, tc := range tests {
		t.Run("", func(t *testing.T) {
			for _, r := range readersFor(tc.in) {
				f, err := NewParser(Variant(tc.lang)).Parse(r, "")
				qt.Assert(t, qt.IsNil(err))
				Walk(f, sanityChecker{tb: t, src: tc.in, lang: tc.lang}.visit)
				var lit *Lit
				Walk(f, func(node Node) bool {
					if l, ok := node.(*Lit); ok && l.Value == tc.lit {
						lit = l
					}
					return lit == nil
				})
				qt.Assert(t, qt.IsNotNil(lit))
				qt.Check(t, qt.Equals(lit.End().String(), tc.want))
				qt.Check(t, qt.Equals(lit.End().Offset(), tc.wantOffs))
			}
		})
	}
}

func TestStmtEndHeredoc(t *testing.T) {
	t.Parallel()
	// A statement ends after the bodies of its heredocs,
	// even when a separator like `;` follows the redirect.
	tests := []struct {
		in   string
		want string // as printed by [Pos.String]
	}{
		{"cat <<EOF\nbody\nEOF\n", "3:4"},
		{"cat <<EOF;\nbody\nEOF\n", "3:4"},
		{"cat <<EOF &\nbody\nEOF\n", "3:4"},
		{"cat <<EOF; echo\nbody\nEOF\n", "3:4"},
		{"cat <<EOF;\nbody", "2:5"},
		{"cat <<EOF >out\nbody\nEOF\n", "3:4"},
		{"cat <<EOF >out;\nbody\nEOF\n", "3:4"},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q", tc.in), func(t *testing.T) {
			f, err := NewParser().Parse(strings.NewReader(tc.in), "")
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.Equals(f.Stmts[0].End().String(), tc.want))
		})
	}
}

func TestPosAddCol(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pos        Pos
		n          int
		want       string // as printed by [Pos.String]
		wantOffset uint
	}{
		{"Add", NewPos(10, 5, 3), 2, "5:5", 12},
		{"Subtract", NewPos(10, 5, 3), -2, "5:1", 8},
		{"UnknownCol", NewPos(10, 5, 0), 2, "5:?", 12},
		{"ColOverflow", NewPos(10, 5, colMax), 2, "5:?", 12},
		{"ColUnderflow", NewPos(10, 5, 1), -2, "5:?", 8},
		{"OffsetOverflow", NewPos(offsetMax, 5, 3), 2, "5:5", offsetMax},
		{"OffsetUnderflow", NewPos(0, 1, 1), -2, "1:?", 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := posAddCol(test.pos, test.n)
			qt.Check(t, qt.IsTrue(got.IsValid()))
			qt.Check(t, qt.Equals(got.String(), test.want))
			qt.Check(t, qt.Equals(got.Offset(), test.wantOffset))
		})
	}
}

func TestParseHighControlRunes(t *testing.T) {
	t.Parallel()
	// U+0080 and U+0081 must parse as regular characters even though the
	// lexer uses rune sentinels for "reached EOF" and "escaped newline".
	tests := []struct {
		in, want string // want is an error string when wantErr
		wantErr  bool
	}{
		{in: "echo a\u0080b", want: "echo a\u0080b\n"},
		{in: "echo 'a\u0080b'", want: "echo 'a\u0080b'\n"},
		{in: "echo \"a\u0080b\"", want: "echo \"a\u0080b\"\n"},
		{in: "echo a\u0081b", want: "echo a\u0081b\n"},
		{in: "echo 'a\u0081b'", want: "echo 'a\u0081b'\n"},
		{in: "echo \"a\u0081b\"", want: "echo \"a\u0081b\"\n"},
	}
	p := NewParser()
	printer := NewPrinter()
	for _, tc := range tests {
		f, err := p.Parse(strings.NewReader(tc.in), "")
		if tc.wantErr {
			qt.Assert(t, qt.ErrorMatches(err, regexp.QuoteMeta(tc.want)), qt.Commentf("input: %q", tc.in))
			continue
		}
		qt.Assert(t, qt.IsNil(err), qt.Commentf("input: %q", tc.in))
		var sb strings.Builder
		qt.Assert(t, qt.IsNil(printer.Print(&sb, f)))
		qt.Check(t, qt.Equals(sb.String(), tc.want), qt.Commentf("input: %q", tc.in))
	}
}

func TestNodeEndPos(t *testing.T) {
	t.Parallel()

	// An array element with an index but no value ends after the "]=".
	p := NewParser()
	f, err := p.Parse(strings.NewReader("declare -A x=([index]=)"), "")
	qt.Assert(t, qt.IsNil(err))
	elem := f.Stmts[0].Cmd.(*DeclClause).Args[1].Array.Elems[0]
	qt.Check(t, qt.Equals(elem.End().Offset(), uint(22)))

	// A trailing comment ends the file even when a leading comment exists.
	p = NewParser(KeepComments(true))
	f, err = p.Parse(strings.NewReader("# lead\nfoo # trail\n"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.End().Offset(), uint(18)))

	// A naked indexed assignment ends after the "]"; there is no "=".
	f, err = p.Parse(strings.NewReader("declare a[1]"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.Stmts[0].Cmd.(*DeclClause).Args[0].End().Offset(), uint(12)))

	// The mksh brace forms of for and case clauses end after the "}",
	// not four bytes as if it were "done" or "esac".
	p = NewParser(Variant(LangMirBSDKorn))
	f, err = p.Parse(strings.NewReader("for i in a; { b; }"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.Stmts[0].Cmd.(*ForClause).End().Offset(), uint(18)))

	f, err = p.Parse(strings.NewReader("case x { a) b ;; }"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.Stmts[0].Cmd.(*CaseClause).End().Offset(), uint(18)))

	// The short forms of zsh repeat loops end with their body, if any.
	p = NewParser(Variant(LangZsh), RecoverErrors(1))
	f, err = p.Parse(strings.NewReader("repeat 3 foo"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.Stmts[0].Cmd.(*RepeatClause).End().Offset(), uint(12)))

	f, err = p.Parse(strings.NewReader("repeat 3"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(f.Stmts[0].Cmd.(*RepeatClause).End().Offset(), uint(8)))

	// The long form ends with its recovered "done", not its last statement.
	f, err = p.Parse(strings.NewReader("repeat 3; do foo"), "")
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.IsTrue(f.Stmts[0].Cmd.(*RepeatClause).End().IsRecovered()))

	// So do the short forms of zsh's other loops.
	for _, tc := range []struct {
		src  string
		want uint
	}{
		{"for i (a b) foo", 15},
		{"for i (a b)", 11},
		{"foreach i (a b) foo; end", 24},
		{"while ((x))", 11},
		{"while", 5},
	} {
		f, err = p.Parse(strings.NewReader(tc.src), "")
		qt.Assert(t, qt.IsNil(err))
		qt.Check(t, qt.Equals(f.Stmts[0].Cmd.End().Offset(), tc.want), qt.Commentf("%q", tc.src))
	}

	// A time clause without a command ends after its last flag.
	p = NewParser()
	for _, tc := range []struct {
		src  string
		want uint
	}{
		{"time", 4},
		{"time -p", 7},
		{"time --", 7},
		{"time -p --", 10},
		{"time  --", 8},
		{"time \\\n--", 9},
	} {
		f, err = p.Parse(strings.NewReader(tc.src), "")
		qt.Assert(t, qt.IsNil(err))
		qt.Check(t, qt.Equals(f.Stmts[0].Cmd.End().Offset(), tc.want), qt.Commentf("%q", tc.src))
	}
}

func TestNodeEnd(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lang LangVariant
		in   string
		node string // type name of the first node of that type
		want string // as printed by [Pos.String]
	}{
		// A case item without commands nor an operator ends after its ")".
		{LangBash, "case a in b) esac", "CaseItem", "1:13"},
		{LangBash, "case a in b ) esac", "CaseItem", "1:14"},
		{LangBash, "case a in (b\\\n) esac", "CaseItem", "2:2"},
		{LangBash, "case a in b)\nesac", "CaseItem", "1:13"},
		// Otherwise, it ends with its last command or its operator.
		{LangBash, "case a in b) c\nesac", "CaseItem", "1:15"},
		{LangBash, "case a in b) ;; esac", "CaseItem", "1:16"},

		// An assignment without a value ends after its "=" or "+=".
		{LangBash, "a=", "Assign", "1:3"},
		{LangBash, "a[1]=", "Assign", "1:6"},
		{LangBash, "a+=", "Assign", "1:4"},
		{LangBash, "a[1]+=", "Assign", "1:7"},
		{LangBash, "declare a+=", "Assign", "1:12"},
		{LangBash, "a+=b", "Assign", "1:5"},

		// A closing word ends after any escaped newlines within it.
		{LangBash, "if a; then b; f\\\ni", "IfClause", "2:2"},
		{LangBash, "if a; then b; f\\\ni", "Stmt", "2:2"},
		{LangBash, "if a; then b; else c; f\\\ni", "IfClause", "2:2"},
		{LangBash, "if a; then b; fi\\\n", "IfClause", "1:17"},
		{LangBash, "while a; do b; do\\\nne", "WhileClause", "2:3"},
		{LangBash, "until a; do b; d\\\no\\\nne", "WhileClause", "3:3"},
		{LangBash, "for i; do b; do\\\nne", "ForClause", "2:3"},
		{LangZsh, "foreach i (a) b; en\\\nd", "ForClause", "2:2"},
		{LangZsh, "repeat 3 do b; do\\\nne", "RepeatClause", "2:3"},
		{LangBash, "case a in b) c;; es\\\nac", "CaseClause", "2:3"},
		{LangBash, "[[ a ]\\\n]", "TestClause", "2:2"},
		{LangZsh, "{ if a; then b; fi}", "IfClause", "1:19"},
		{LangZsh, "{ if a; then b; f\\\ni}", "IfClause", "2:2"},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q", tc.in), func(t *testing.T) {
			for _, r := range readersFor(tc.in) {
				f, err := NewParser(Variant(tc.lang)).Parse(r, "")
				qt.Assert(t, qt.IsNil(err))
				var found Node
				Walk(f, func(node Node) bool {
					if node != nil && found == nil && reflect.TypeOf(node).Elem().Name() == tc.node {
						found = node
					}
					return found == nil
				})
				qt.Assert(t, qt.IsNotNil(found))
				qt.Check(t, qt.Equals(found.End().String(), tc.want))
			}
		})
	}
}

func TestParseRecoverErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		src  string
		lang LangVariant

		wantErr     bool
		wantMissing int
	}{
		{src: "foo;"},
		{src: "foo"},
		{
			src:         "'incomp",
			wantMissing: 1,
		},
		{
			src:         "foo; 'incomp",
			wantMissing: 1,
		},
		{
			src:         "{ incomp",
			wantMissing: 1,
		},
		{
			src:         "(incomp",
			wantMissing: 1,
		},
		{
			src:         "(incomp; foo",
			wantMissing: 1,
		},
		{
			src:         "$(incomp",
			wantMissing: 1,
		},
		{
			src:         "((incomp",
			wantMissing: 1,
		},
		{
			src:         "$((incomp",
			wantMissing: 1,
		},
		{
			src:         "$[incomp",
			wantMissing: 1,
		},
		{
			src:         "if foo",
			wantMissing: 3,
		},
		{
			src:         "if foo; then bar",
			wantMissing: 1,
		},
		{
			src:         "for i in 1 2 3; echo $i; done",
			wantMissing: 1,
		},
		{
			src:         "repeat",
			lang:        LangZsh,
			wantMissing: 1,
		},
		{
			src:         "repeat 3; do foo",
			lang:        LangZsh,
			wantMissing: 1,
		},
		{
			src:         "foreach i (a b) foo",
			lang:        LangZsh,
			wantMissing: 1,
		},
		{
			src:         "for i (a b",
			lang:        LangZsh,
			wantMissing: 1,
		},
		{
			src:         `"incomp`,
			wantMissing: 1,
		},
		{
			src:         "`incomp",
			wantMissing: 1,
		},
		{
			src:         "incomp >",
			wantMissing: 1,
		},
		{
			src:         "${incomp",
			wantMissing: 1,
		},
		{
			src:         "${ incomp",
			wantMissing: 1,
		},
		{
			src:         "${|incomp",
			wantMissing: 1,
		},
		{
			src:         "[[ incomp",
			wantMissing: 1,
		},
		{
			src:         "incomp | ",
			wantMissing: 1,
		},
		{
			src:         "incomp || ",
			wantMissing: 1,
		},
		{
			src:         "incomp && ",
			wantMissing: 1,
		},
		{
			src:         `(one | { two >`,
			wantMissing: 3,
		},
		{
			src:         `(one > ; two | ); { three`,
			wantMissing: 3,
		},
		{
			src:         "case x in (",
			wantMissing: 3,
		},
		{
			src:     "badsyntax)",
			wantErr: true,
		},
		{
			src:     "v=$(( x  y ))",
			wantErr: true,
		},
		{
			src:     "${0#$[a a]\xf1",
			wantErr: true,
		},
	}
	printer := NewPrinter()
	for _, tc := range tests {
		t.Run("", func(t *testing.T) {
			t.Logf("input: %s", tc.src)
			lang := tc.lang
			if lang == 0 {
				lang = LangBash
			}
			parser := NewParser(RecoverErrors(3), Variant(lang))
			r := strings.NewReader(tc.src)
			f, err := parser.Parse(r, "")
			if tc.wantErr {
				qt.Assert(t, qt.Not(qt.IsNil(err)))
			} else {
				qt.Assert(t, qt.IsNil(err))
				switch len(f.Stmts) {
				case 0:
					t.Fatalf("result has no statements")
				case 1:
					if f.Stmts[0].Pos().IsRecovered() {
						t.Fatalf("result is only a recovered statement")
					}
				}
			}
			qt.Assert(t, qt.Equals(countRecoveredPositions(reflect.ValueOf(f)), tc.wantMissing))

			// Check that walking or printing the syntax tree still appears to work
			// even when the input source was incomplete.
			Walk(f, func(node Node) bool {
				if node == nil {
					return true
				}
				// Each position should either be valid, pointing to an offset within the input,
				// or invalid, which could be due to the position being recovered.
				for _, pos := range []Pos{node.Pos(), node.End()} {
					qt.Assert(t, qt.IsFalse(pos.IsValid() && pos.IsRecovered()), qt.Commentf("positions cannot be valid and recovered"))
					if !pos.IsValid() {
						qt.Assert(t, qt.Equals(pos.Offset(), 0), qt.Commentf("invalid positions have no offset"))
						qt.Assert(t, qt.Equals(pos.Line(), 0), qt.Commentf("invalid positions have no line"))
						qt.Assert(t, qt.Equals(pos.Col(), 0), qt.Commentf("invalid positions have no column"))
					}
				}
				return true
			})
			// Note that we don't particularly care about good formatting here.
			printer.Print(io.Discard, f)
		})
	}
}

func countRecoveredPositions(x reflect.Value) int {
	n := 0
	reachableValues(x, "", func(v reflect.Value, _ string) {
		if v.Type() == posType && v.Interface().(Pos).IsRecovered() {
			n++
		}
	})
	return n
}

var posType = reflect.TypeFor[Pos]()
