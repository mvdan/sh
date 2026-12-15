// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package pattern_test

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/internal/testenv"
	"mvdan.cc/sh/v3/pattern"
)

func TestMain(m *testing.M) {
	defer testenv.TestMainSetup()()
	m.Run()
}

var regexpTests = []struct {
	pat     string
	mode    pattern.Mode
	want    string
	wantErr string

	mustMatch    []string
	mustNotMatch []string

	// bashDiff is why bash disagrees with mustMatch or mustNotMatch, if it does.
	bashDiff string
}{
	{pat: ``, want: ``},
	{pat: `foo`, want: `foo`},
	{
		pat: `foo`, mode: pattern.NoGlobCase, want: `(?si)foo`,
		mustMatch:    []string{"foo", "FOO", "Foo"},
		mustNotMatch: []string{"bar"},
	},
	{pat: `foóà中`, mode: pattern.Filenames, want: `foóà中`},
	{pat: `.`, want: `(?s)\.`},
	{pat: `foo*`, want: `(?s)foo.*`},
	{pat: `foo*`, mode: pattern.Shortest, want: `(?sU)foo.*`},
	{pat: `foo*`, mode: pattern.Shortest | pattern.Filenames, want: `(?sU)foo[^/]*`},
	{
		pat: `*foo*`, mode: pattern.EntireString, want: `(?s)^.*foo.*$`,
		mustMatch:    []string{"foo", "prefix-foo", "foo-suffix", "foo.suffix", ".foo.", "a\nbfooc\nd"},
		mustNotMatch: []string{"bar"},
	},
	{
		pat: `foo*`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^foo[^/]*$`,
		mustMatch:    []string{"foo", "foo-suffix", "foo.suffix", "foo\nsuffix"},
		mustNotMatch: []string{"prefix-foo", "foo/suffix"},
	},
	{
		pat: `foo/*`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^foo/([^/.][^/]*)?$`,
		mustMatch:    []string{"foo/", "foo/suffix"},
		mustNotMatch: []string{"foo/.suffix", "foo/bar/baz"},
	},
	{
		pat: `foo/*`, mode: pattern.Filenames | pattern.EntireString | pattern.GlobLeadingDot, want: `(?s)^foo/[^/]*$`,
		mustMatch:    []string{"foo/", "foo/suffix", "foo/.suffix"},
		mustNotMatch: []string{"foo/bar/baz"},
	},
	{pat: `*foo`, mode: pattern.Filenames, want: `(?s)([^/.][^/]*)?foo`},
	{
		pat: `*foo`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^([^/.][^/]*)?foo$`,
		mustMatch:    []string{"foo", "prefix-foo", "prefix.foo"},
		mustNotMatch: []string{"foo-suffix", "/prefix/foo", ".foo", ".prefix-foo"},
	},
	{pat: `**`, want: `(?s).*`},
	{
		pat: `a*?*?b`, mode: pattern.EntireString, want: `(?s)^a...*b$`,
		mustMatch:    []string{"axyb", "axyzb"},
		mustNotMatch: []string{"ab", "axb"},
	},
	{pat: `a?*?`, mode: pattern.Shortest, want: `(?sU)a...*`},
	{pat: `**(a)`, mode: pattern.ExtendedOperators, want: `(?s).*(a)*`},
	{pat: `*?(a)`, mode: pattern.ExtendedOperators, want: `(?s).*(a)?`},
	{
		pat: strings.Repeat("?*", 1<<16), mode: pattern.EntireString,
		want: "(?s)^" + strings.Repeat(".", 1<<16) + ".*$",
	},
	{
		pat: `**`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^(/|[^/.][^/]*)*$`,
		mustMatch:    []string{"/foo", "/prefix/foo", "/a.b.c/foo", "/a/b/c/foo", "/foo/suffix.ext", "/a\n/\nb"},
		mustNotMatch: []string{"/.prefix/foo", "/prefix/.foo"},
	},
	{
		pat: `**`, mode: pattern.Filenames | pattern.NoGlobStar | pattern.EntireString, want: `(?s)^([^/.][^/]*)?$`,
		mustMatch:    []string{"foo.bar"},
		mustNotMatch: []string{"foo/bar", ".foo"},
	},
	{
		pat: `**`, mode: pattern.Filenames | pattern.EntireString | pattern.GlobLeadingDot, want: `(?s)^.*$`,
		mustMatch: []string{"/foo", "/prefix/foo", "/a.b.c/foo", "/a/b/c/foo", "/foo/suffix.ext", "/a\n/\nb", "/.prefix/foo", "/prefix/.foo"},
	},
	{pat: `/**/foo`, want: `(?s)/.*/foo`},
	{
		pat: `/**/foo`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^/((/|[^/.][^/]*)*/)?foo$`,
		mustMatch:    []string{"/foo", "/prefix/foo", "/a.b.c/foo", "/a/b/c/foo"},
		mustNotMatch: []string{"/foo/suffix", "prefix/foo", "/.prefix/foo", "/prefix/.foo"},
	},
	{
		pat: `/**/foo`, mode: pattern.Filenames | pattern.EntireString | pattern.GlobLeadingDot, want: `(?s)^/(.*/)?foo$`,
		mustMatch:    []string{"/foo", "/prefix/foo", "/a.b.c/foo", "/a/b/c/foo", "/.prefix/foo"},
		mustNotMatch: []string{"/foo/suffix", "prefix/foo", "/prefix/.foo"},
	},
	{pat: `/**/foo`, mode: pattern.Filenames | pattern.NoGlobStar, want: `(?s)/([^/.][^/]*)?/foo`},
	{pat: `/**/à`, mode: pattern.Filenames, want: `(?s)/((/|[^/.][^/]*)*/)?à`},
	{
		pat: `/**foo`, mode: pattern.Filenames, want: `(?s)/([^/.][^/]*)?foo`,
		// These all match because without EntireString, we match substrings.
		mustMatch: []string{"/foo", "/prefix-foo", "/foo-suffix", "/sub/foo"},
	},
	{
		pat: `/**foo`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^/([^/.][^/]*)?foo$`,
		mustMatch:    []string{"/foo", "/prefix-foo"},
		mustNotMatch: []string{"/foo-suffix", "/sub/foo", "/.foo", "/.prefix-foo"},
	},
	{
		pat: `/foo**`, mode: pattern.Filenames | pattern.EntireString, want: `(?s)^/foo[^/]*$`,
		mustMatch:    []string{"/foo", "/foo-suffix", "/foo.suffix"},
		mustNotMatch: []string{"/prefix-foo", "/foo/sub"},
	},
	{pat: `\*`, want: `(?s)\*`},
	// A trailing backslash matches itself, like in Bash.
	{
		pat: `\`, mode: pattern.EntireString, want: `(?s)^\\$`,
		mustMatch:    []string{`\`},
		mustNotMatch: []string{"", `\\`},
	},
	{pat: `?`, want: `(?s).`},
	{
		pat: `?`, mode: pattern.EntireString, want: `(?s)^.$`,
		mustMatch:    []string{"a", "\n", " "},
		mustNotMatch: []string{"abc", ""},
	},
	{pat: `?`, mode: pattern.Filenames, want: `(?s)[^/]`},
	{pat: `?à`, want: `(?s).à`},
	{pat: `ŀ*`, want: `(?s)ŀ.*`},
	// regexp rejects invalid UTF-8, so each invalid byte becomes U+FFFD.
	{pat: "\xff", want: "(?s)\uFFFD"},
	{pat: "\xff\xfe", mode: pattern.EntireString, want: "(?s)^\uFFFD\uFFFD$"},
	{pat: "[/\xff]", mode: pattern.EntireString | pattern.Filenames, want: "(?s)^\\[/\uFFFD\\]$"},
	{pat: `\a`, want: `(?s)a`},
	{pat: `(`, want: `(?s)\(`},
	{pat: `a|b`, want: `(?s)a\|b`},
	{pat: `x{3}`, want: `(?s)x\{3\}`},
	{pat: `{3,4}`, want: `(?s)\{3,4\}`},
	{pat: `[a]`, want: `(?s)[a]`},
	{pat: `[abc]`, want: `(?s)[abc]`},
	{pat: `[^bc]`, want: `(?s)[^bc]`},
	{pat: `[!bc]`, want: `(?s)[^bc]`},
	{pat: `[[]`, want: `(?s)[\[]`},
	{pat: `[\]]`, want: `(?s)[\]]`},
	{pat: `[\]]`, mode: pattern.Filenames, want: `(?s)[\]]`},
	{pat: `[]]`, want: `(?s)[]]`},
	{pat: `[!]]`, want: `(?s)[^]]`},
	{pat: `[^]]`, want: `(?s)[^]]`},
	{pat: `[a/b]`, want: `(?s)[a/b]`},
	{
		pat: `[a/b]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[a/b\]$`,
		mustMatch:    []string{"[a/b]"},
		mustNotMatch: []string{"a", "/", "b"},
	},
	{
		pat: `[]/a]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[\]/a\]$`,
		mustMatch:    []string{"[]/a]"},
		mustNotMatch: []string{"]", "/", "a", "/a]", "/a"},
	},
	{
		pat: `[[:alpha:]/]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[\[:alpha:\]/\]$`,
		mustMatch:    []string{"[[:alpha:]/]"},
		mustNotMatch: []string{"/", "a", "Z"},
	},
	{
		pat: `[[:wrong:]/]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[\[:wrong:\]/\]$`,
		mustMatch:    []string{"[[:wrong:]/]"},
		mustNotMatch: []string{"/", "a", "Z"},
	},
	{pat: `[[.x.]]`, mode: pattern.Filenames, wantErr: `^invalid bracket expression: collating features not available$`},
	{
		pat: `[[./.]]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[\[\./\.\]\]$`,
		mustMatch:    []string{"[[./.]]"},
		mustNotMatch: []string{"/", "x"},
	},
	{
		pat: `[a/*`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[a/([^/.][^/]*)?$`,
		mustMatch:    []string{"[a/", "[a/file"},
		mustNotMatch: []string{"[a/.file", "a/file"},
	},
	{
		pat: `[a/\`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[a/\\$`,
		mustMatch:    []string{`[a/\`},
		mustNotMatch: []string{"[a/", "a"},
	},
	{
		pat: `[\]/]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[\\\]/\]$`,
		mustMatch:    []string{`[\]/]`},
		mustNotMatch: []string{"]/]", "/"},
	},
	{
		pat: `[!]/a]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^\[!\]/a\]$`,
		mustMatch:    []string{"[!]/a]"},
		mustNotMatch: []string{"]/a]", "/"},
	},
	{
		pat: `[\[:digit:]/]`, mode: pattern.EntireString | pattern.Filenames, want: `(?s)^[\[:digit:]/\]$`,
		mustMatch:    []string{"[/]", ":/]", "d/]"},
		mustNotMatch: []string{`[\[:digit:]/]`, "/"},
	},
	// An unmatched "[" is a literal, like in Bash.
	{
		pat: `[`, mode: pattern.EntireString, want: `(?s)^\[$`,
		mustMatch:    []string{"["},
		mustNotMatch: []string{"", "[]"},
	},
	{
		pat: `[\`, mode: pattern.EntireString, want: `(?s)^\[\\$`,
		mustMatch:    []string{`[\`},
		mustNotMatch: []string{"[", `\`},
	},
	{pat: `[^`, want: `(?s)\[\^`},
	{pat: `[!`, want: `(?s)\[!`},
	{pat: `[!bc]`, want: `(?s)[^bc]`},
	{pat: `[]`, want: `(?s)\[\]`},
	{pat: `[^]`, want: `(?s)\[\^\]`},
	{pat: `[!]`, want: `(?s)\[!\]`},
	{
		pat: `[ab`, mode: pattern.EntireString, want: `(?s)^\[ab$`,
		mustMatch:    []string{"[ab"},
		mustNotMatch: []string{"ab", "a"},
	},
	{
		pat: `[a*`, mode: pattern.EntireString, want: `(?s)^\[a.*$`,
		mustMatch:    []string{"[a", "[abc"},
		mustNotMatch: []string{"a", "[b"},
	},
	{pat: `[z-a`, want: `(?s)\[z-a`},
	{pat: `[[ab`, want: `(?s)\[\[ab`},
	{pat: `[a[b`, want: `(?s)\[a\[b`},
	{
		pat: `[[abc]`, mode: pattern.EntireString, want: `(?s)^[\[abc]$`,
		mustMatch:    []string{"[", "a"},
		mustNotMatch: []string{"[a", "d"},
	},
	{
		pat: `[[:alpha:]`, mode: pattern.EntireString, want: `(?s)^\[[:alpha:]$`,
		mustMatch:    []string{"[a", "[:"},
		mustNotMatch: []string{"[1", "["},
	},
	// Invalid character classes are errors even in an unmatched bracket.
	{pat: `[[:wrong:]`, wantErr: `^invalid bracket expression: invalid character class: "wrong"$`},
	{pat: `[[.x.]`, wantErr: `^invalid bracket expression: collating features not available$`},
	{pat: `[z-a[:wrong:]`, wantErr: `^invalid bracket expression: invalid character class: "wrong"$`},
	{pat: `[a-]`, want: `(?s)[a-]`},
	{
		pat: `[\0]`, want: `(?s)[0]`,
		mustMatch:    []string{"0"},
		mustNotMatch: []string{"\x00", "a"},
	},
	{
		pat: `[\d]`, want: `(?s)[d]`,
		mustMatch:    []string{"d"},
		mustNotMatch: []string{"5"},
	},
	{pat: `[\5]`, want: `(?s)[5]`},
	{
		pat: `[\é]`, want: `(?s)[é]`,
		mustMatch: []string{"é"},
	},
	{
		pat: `[\-]`, want: `(?s)[\-]`,
		mustMatch:    []string{"-"},
		mustNotMatch: []string{"a"},
	},
	{pat: `[z-a]`, wantErr: `^invalid range: z-a$`},
	{pat: `[0-\ ]`, wantErr: `^invalid range: 0- $`},
	{pat: `[z-\]]`, wantErr: `^invalid range: z-\\\]$`},
	{pat: `[a-\z]`, want: `(?s)[a-z]`},
	{pat: `[a-a]`, want: `(?s)[a-a]`},
	{pat: `[aa]`, want: `(?s)[aa]`},
	{pat: `[0-4A-Z]`, want: `(?s)[0-4A-Z]`},
	{pat: `[-a]`, want: `(?s)[-a]`},
	// A "-" first, after a class, or after a range is a literal.
	{pat: `[-+]`, want: `(?s)[-+]`},
	{pat: `[^-+]`, want: `(?s)[^-+]`},
	{pat: `[[:alpha:]-+]`, want: `(?s)[[:alpha:]-+]`},
	{pat: `[a-c-+]`, want: `(?s)[a-c-+]`},
	{pat: `[--0]`, want: `(?s)[--0]`},
	{pat: `[^-a]`, want: `(?s)[^-a]`},
	{pat: `[a-]`, want: `(?s)[a-]`},
	{pat: `[[:digit:]]`, want: `(?s)[[:digit:]]`},
	{
		pat: `*[![:space:]]*`, mode: pattern.EntireString, want: `(?s)^.*[^[:space:]].*$`,
		mustMatch:    []string{"x", "  x  ", "\t\n!"},
		mustNotMatch: []string{"", " ", " \t\n "},
	},
	{pat: `[!a[:space:]0-9]`, want: `(?s)[^a[:space:]0-9]`},
	{pat: `[a[:digit]]`, wantErr: `^invalid bracket expression: \[\[: was not matched with a closing :\]$`},
	{pat: `[[:`, wantErr: `^invalid bracket expression: \[\[: was not matched with a closing :\]$`},
	// Like Bash, an unclosed extended operator group is literal text,
	// and the operator is parsed as a regular character.
	{
		pat: `@(a`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a$`,
		mustMatch:    []string{"@(a"},
		mustNotMatch: []string{"a"},
	},
	{
		pat: `@(a|b`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|b$`,
		mustMatch:    []string{"@(a|b"},
		mustNotMatch: []string{"a", "b"},
	},
	{
		pat: `@(a|b\`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|b\\$`,
		mustMatch:    []string{`@(a|b\`},
		mustNotMatch: []string{"a", `b\`},
	},
	{
		pat: `@(a|*`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|.*$`,
		mustMatch: []string{"@(a|*", "@(a|xyz"},
		bashDiff:  "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `@(a|b\*`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|b\*$`,
		mustMatch:    []string{"@(a|b*"},
		mustNotMatch: []string{`@(a|b\*`},
		bashDiff:     "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `x*(a)y*(b`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^x(a)*y.*\(b$`,
		mustMatch: []string{"xaay*(b", "xy*(b", "xyz(b"},
		bashDiff:  "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `x@(A`, mode: pattern.ExtendedOperators | pattern.EntireString | pattern.NoGlobCase, want: `(?si)^x@\(A$`,
		mustMatch: []string{"X@(A", "x@(a"},
		bashDiff:  "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `*(a`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^.*\(a$`,
		mustMatch:    []string{"(a", "foo(a"},
		mustNotMatch: []string{"a"},
		bashDiff:     "bash matches an unclosed group and the rest of the pattern literally",
	},
	{pat: `+(`, mode: pattern.ExtendedOperators, want: `(?s)\+\(`},
	{pat: `!(a`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^!\(a$`},
	{
		pat: `a!(b)`, mode: pattern.ExtendedOperators | pattern.EntireString,
		wantErr: `^extglob !\(\.\.\.\) is not supported in this scenario$`,
	},
	{
		pat: `@(!(a)`, mode: pattern.ExtendedOperators | pattern.EntireString,
		wantErr: `^extglob !\(\.\.\.\) is not supported in this scenario$`,
	},
	{
		pat: `@(!(a))`, mode: pattern.ExtendedOperators | pattern.EntireString,
		wantErr: `^extglob !\(\.\.\.\) within another group is not supported$`,
	},
	{
		pat: `!(b|@(c|!(a)))`, mode: pattern.ExtendedOperators | pattern.EntireString,
		wantErr: `^extglob !\(\.\.\.\) within another group is not supported$`,
	},
	{
		pat: `@(a|@(b)`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|(b)$`,
		mustMatch:    []string{"@(a|b"},
		mustNotMatch: []string{"a", "b"},
		bashDiff:     "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: strings.Repeat("@(", 100) + strings.Repeat(")", 100), mode: pattern.ExtendedOperators,
		want: "(?s)" + strings.Repeat("(", 100) + strings.Repeat(")", 100),
	},
	{
		pat: strings.Repeat("@(", 1001) + strings.Repeat(")", 1001), mode: pattern.ExtendedOperators,
		wantErr: `^extended pattern nesting is deeper than 1000 levels$`,
	},
	{
		pat: strings.Repeat("@(", 1<<20) + strings.Repeat(")", 1<<20), mode: pattern.ExtendedOperators,
		wantErr: `^extended pattern nesting is deeper than 1000 levels$`,
	},
	{
		pat: `@(a|@(b|@(c)`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\(a\|@\(b\|(c)$`,
		mustMatch: []string{"@(a|@(b|c"},
		bashDiff:  "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `@(@(a)|@(b`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^@\((a)\|@\(b$`,
		mustMatch: []string{"@(a|@(b"},
		bashDiff:  "bash matches an unclosed group and the rest of the pattern literally",
	},
	{
		pat: `@(@(a)|@(b))`, mode: pattern.ExtendedOperators | pattern.EntireString, want: `(?s)^((a)|(b))$`,
		mustMatch: []string{"a", "b"},
	},
	{
		pat: strings.Repeat("@(a|", 900), mode: pattern.ExtendedOperators | pattern.EntireString,
		want: "(?s)^" + strings.Repeat(`@\(a\|`, 900) + "$",
	},
	{pat: `[a[b`, want: `(?s)\[a\[b`},
	{pat: `[a\[b`, want: `(?s)\[a\[b`},
	{pat: `[[\::]`, want: `(?s)[\[::]`},
	{pat: `[a[b]`, want: `(?s)[a\[b]`},
	{pat: `[a[[:alpha:]`, want: `(?s)\[a\[[:alpha:]`},
	{pat: `[[:alpha:][`, want: `(?s)\[[:alpha:]\[`},
	{pat: strings.Repeat("[", 1<<17), want: "(?s)" + strings.Repeat(`\[`, 1<<17)},
	{pat: strings.Repeat(`[\[`, 1<<16), want: "(?s)" + strings.Repeat(`\[\[`, 1<<16)},
	{pat: `[[:digit`, wantErr: `^invalid bracket expression: \[\[: was not matched with a closing :\]$`},
	{pat: `[[:wrong:]]`, wantErr: `^invalid bracket expression: invalid character class: "wrong"$`},
	{pat: `[[=x=]]`, wantErr: `^invalid bracket expression: collating features not available$`},
	{pat: `[[.x.]]`, wantErr: `^invalid bracket expression: collating features not available$`},
}

func TestRegexp(t *testing.T) {
	t.Parallel()
	for i, tc := range regexpTests {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			t.Logf("input: pattern=%q mode=%#b\n", tc.pat, tc.mode)
			got, gotErr := pattern.Regexp(tc.pat, tc.mode)
			if tc.wantErr != "" {
				qt.Assert(t, qt.ErrorMatches(gotErr, tc.wantErr))
			} else {
				qt.Assert(t, qt.IsNil(gotErr))
			}
			qt.Check(t, qt.Equals(got, tc.want))
			if gotErr == nil {
				_, rxErr := syntax.Parse(got, syntax.Perl)
				qt.Assert(t, qt.IsNil(rxErr))
			}
			rx := regexp.MustCompile(got)
			for _, s := range tc.mustMatch {
				qt.Check(t, qt.IsTrue(rx.MatchString(s)), qt.Commentf("must match: %q", s))
			}
			for _, s := range tc.mustNotMatch {
				qt.Check(t, qt.IsFalse(rx.MatchString(s)), qt.Commentf("must not match: %q", s))
			}
		})
	}
}

// TestRegexpConfirm checks the mustMatch and mustNotMatch strings in
// regexpTests against bash, matching them with a case statement.
// Modes without a bash equivalent are skipped.
func TestRegexpConfirm(t *testing.T) {
	if testing.Short() {
		t.Skip("calling bash is slow")
	}
	if !testenv.HasBash53() {
		testenv.SkipExternal(t, "bash 5.3 required to run")
	}
	t.Parallel()
	const script = `
p=$1; shift
for s; do
	case $s in
	$p) echo "$s: match" ;;
	*) echo "$s: no match" ;;
	esac
done`
	for i, tc := range regexpTests {
		if tc.wantErr != "" || tc.mode&pattern.Filenames != 0 {
			continue // bash only has filename semantics when globbing
		}
		pat := tc.pat
		if tc.mode&pattern.EntireString == 0 {
			pat = "*" + pat + "*"
		}
		var args []string
		var want strings.Builder
		for _, s := range tc.mustMatch {
			args = append(args, s)
			fmt.Fprintf(&want, "%s: match\n", s)
		}
		for _, s := range tc.mustNotMatch {
			if strings.Contains(s, "\x00") {
				continue // bash strings cannot hold null bytes
			}
			args = append(args, s)
			fmt.Fprintf(&want, "%s: no match\n", s)
		}
		if len(args) == 0 {
			continue
		}
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			t.Parallel()
			opts := ""
			if tc.mode&pattern.ExtendedOperators != 0 {
				opts += "shopt -s extglob\n"
			}
			if tc.mode&pattern.NoGlobCase != 0 {
				opts += "shopt -s nocasematch\n"
			}
			cmd := testenv.Command(t.Context(), "bash", append([]string{"-c", opts + script, "bash", pat}, args...)...)
			out, err := cmd.CombinedOutput()
			qt.Assert(t, qt.IsNil(err), qt.Commentf("output: %q", out))
			if tc.bashDiff != "" {
				qt.Assert(t, qt.Not(qt.Equals(string(out), want.String())),
					qt.Commentf("pattern %q; bash agrees despite: %s", tc.pat, tc.bashDiff))
				return
			}
			qt.Assert(t, qt.Equals(string(out), want.String()), qt.Commentf("pattern: %q", tc.pat))
		})
	}
}

var metaTests = []struct {
	pat       string
	wantHas   bool
	wantQuote string
}{
	{``, false, ``},
	{`foo`, false, `foo`},
	{`.`, false, `.`},
	{`*`, true, `\*`},
	{`foo?`, true, `foo\?`},
	{`\[`, false, `\\\[`},
	{`{`, false, `{`},
	{`[ab]`, true, `\[ab]`},
	{`[ab`, false, `\[ab`},
	{`ab]`, false, `ab]`},
	{`[a\]`, false, `\[a\\]`},
	{`[[:wrong:]]`, true, `\[\[:wrong:]]`},
	{`[[:`, false, `\[\[:`},
	{"\xff*", true, "\xff\\*"}, // invalid UTF-8 is kept as-is
}

func TestMeta(t *testing.T) {
	t.Parallel()
	for _, tc := range metaTests {
		qt.Check(t, qt.Equals(pattern.HasMeta(tc.pat, 0), tc.wantHas), qt.Commentf("input: %q", tc.pat))
		qt.Check(t, qt.Equals(pattern.QuoteMeta(tc.pat, 0), tc.wantQuote), qt.Commentf("input: %q", tc.pat))
	}
}
