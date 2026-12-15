// Copyright (c) 2018, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package expand

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/internal/testenv"
	"mvdan.cc/sh/v3/syntax"
)

func lit(s string) *syntax.Lit                { return &syntax.Lit{Value: s} }
func word(ps ...syntax.WordPart) *syntax.Word { return &syntax.Word{Parts: ps} }
func litWord(s string) *syntax.Word           { return word(lit(s)) }
func litWords(strs ...string) []*syntax.Word {
	l := make([]*syntax.Word, 0, len(strs))
	for _, s := range strs {
		l = append(l, litWord(s))
	}
	return l
}

var braceTests = []struct {
	in   *syntax.Word
	want []*syntax.Word

	// bashDiff is why bash disagrees with want, if it does.
	bashDiff string
}{
	{
		in:   litWord("a{b"),
		want: litWords("a{b"),
	},
	{
		in:   litWord("a}b"),
		want: litWords("a}b"),
	},
	{
		in:   litWord("{a,b{c,d}"),
		want: litWords("{a,bc", "{a,bd"),
	},
	{
		in:   litWord("{a{b"),
		want: litWords("{a{b"),
	},
	{
		in:   litWord("a{}"),
		want: litWords("a{}"),
	},
	{
		in:   litWord("a{b}"),
		want: litWords("a{b}"),
	},
	{
		in:   litWord("a{b,c}"),
		want: litWords("ab", "ac"),
	},
	{
		in:   litWord("{foo},1}"),
		want: litWords("foo}", "1"),
	},
	{
		in:   litWord("{a},b}"),
		want: litWords("a}", "b"),
	},
	{
		in:   litWord("{{a}},b}"),
		want: litWords("{a}}", "b"),
	},
	{
		in:   litWord("{a..},b}"),
		want: litWords("a..}", "b"),
	},
	{
		in:   litWord("x{a},b}"),
		want: litWords("xa}", "xb"),
	},
	{
		in:   litWord("{x{a},b}"),
		want: litWords("x{a}", "b"),
	},
	{
		in:   litWord("{a..c},d}"),
		want: litWords("a,d}", "b,d}", "c,d}"),
	},
	{
		in:   litWord("{},a}"),
		want: litWords("{},a}"),
	},
	{
		in:   litWord("x{},a}"),
		want: litWords("x}", "xa"),
	},
	{
		in:   litWord("{a,b}{},c}"),
		want: litWords("a{},c}", "b{},c}"),
	},
	{
		in:   litWord("a{à,世界}"),
		want: litWords("aà", "a世界"),
	},
	{
		in:   litWord("a{b,c}d{e,f}g"),
		want: litWords("abdeg", "abdfg", "acdeg", "acdfg"),
	},
	{
		in:   litWord("a{b{x,y},c}d"),
		want: litWords("abxd", "abyd", "acd"),
	},
	{
		in:   litWord("a{1,2,3,4,5}"),
		want: litWords("a1", "a2", "a3", "a4", "a5"),
	},
	{
		in:   litWord("a{1.."),
		want: litWords("a{1.."),
	},
	{
		in:   litWord("a{1..4"),
		want: litWords("a{1..4"),
	},
	{
		in:   litWord("a{1.4}"),
		want: litWords("a{1.4}"),
	},
	{
		in:   litWord("{a,b}{1..4"),
		want: litWords("a{1..4", "b{1..4"),
	},
	{
		in:   litWord("a{1..4}"),
		want: litWords("a1", "a2", "a3", "a4"),
	},
	{
		in:   litWord("a{1..2}b{4..5}c"),
		want: litWords("a1b4c", "a1b5c", "a2b4c", "a2b5c"),
	},
	{
		in:   litWord("a{1..f}"),
		want: litWords("a{1..f}"),
	},
	{
		in:   litWord("a{c..f}"),
		want: litWords("ac", "ad", "ae", "af"),
	},
	{
		in:   litWord("a{H..K}"),
		want: litWords("aH", "aI", "aJ", "aK"),
	},
	{
		in:   litWord("a{-..f}"),
		want: litWords("a{-..f}"),
	},
	{
		in:   litWord("a{3..-}"),
		want: litWords("a{3..-}"),
	},
	{
		in:   litWord("a{1..10..3}"),
		want: litWords("a1", "a4", "a7", "a10"),
	},
	{
		in:   litWord("a{1..4..0}"),
		want: litWords("a1", "a2", "a3", "a4"),
	},
	{
		in:   litWord("a{4..1}"),
		want: litWords("a4", "a3", "a2", "a1"),
	},
	{
		in:   litWord("a{4..1..-2}"),
		want: litWords("a4", "a2"),
	},
	{
		in:   litWord("a{4..1..1}"),
		want: litWords("a4", "a3", "a2", "a1"),
	},
	{
		in:   litWord("{1..005}"),
		want: litWords("001", "002", "003", "004", "005"),
	},
	{
		in:   litWord("{0001..05..2}"),
		want: litWords("0001", "0003", "0005"),
	},
	{
		in:   litWord("{0..1}"),
		want: litWords("0", "1"),
	},
	{
		in:   litWord("{00..2}"),
		want: litWords("00", "01", "02"),
	},
	{
		in:   litWord("{01..10}"),
		want: litWords("01", "02", "03", "04", "05", "06", "07", "08", "09", "10"),
	},
	{
		in:   litWord("{-03..3..3}"),
		want: litWords("-03", "000", "003"),
	},
	{
		in:   litWord("a{1..10..-3}"),
		want: litWords("a1", "a4", "a7", "a10"),
	},
	{
		in:   litWord("a{10..1..3}"),
		want: litWords("a10", "a7", "a4", "a1"),
	},
	{
		in:   litWord("a{d..k..3}"),
		want: litWords("ad", "ag", "aj"),
	},
	{
		in:   litWord("a{d..k..n}"),
		want: litWords("a{d..k..n}"),
	},
	{
		in:   litWord("a{k..d..-2}"),
		want: litWords("ak", "ai", "ag", "ae"),
	},
	{
		in:   litWord("{1..1}"),
		want: litWords("1"),
	},
	{
		in:   litWord("{1,2..3}"),
		want: litWords("1", "2..3"),
	},
	{
		in:   litWord("{1..2,3}"),
		want: litWords("1..2", "3"),
	},
	{
		in:   litWord("{1..2..3,4}"),
		want: litWords("1..2..3", "4"),
	},
	{
		in:   litWord("a{1..2..3..4}"),
		want: litWords("a{1..2..3..4}"),
	},
	{
		in:   litWord("{1..2{a,b}}"),
		want: litWords("{1..2{a,b}}"),
	},
	{
		in:   litWord("{x..2{a,b}}"),
		want: litWords("{x..2a}", "{x..2b}"),
	},
	{
		in:   litWord("{a.{x,y}..b}"),
		want: litWords("{a.{x,y}..b}"),
	},
	{
		in:   litWord("{9223372036854775806..9223372036854775807}"),
		want: litWords("9223372036854775806", "9223372036854775807"),
	},
	{
		in:   litWord("{-9223372036854775807..-9223372036854775808}"),
		want: litWords("-9223372036854775807", "-9223372036854775808"),
	},
	{
		in:   litWord("{9223372036854775800..9223372036854775807..5}"),
		want: litWords("9223372036854775800", "9223372036854775805"),
	},
	{
		in:   litWord("{1..10..9223372036854775807}"),
		want: litWords("1"),
	},
	{
		in:       litWord("{1..5..-9223372036854775808}"),
		want:     litWords("1"),
		bashDiff: "the negated step overflows",
	},
	{
		in:   litWord("{a..z..9223372036854775807}"),
		want: litWords("a"),
	},
}

func TestMain(m *testing.M) {
	defer testenv.TestMainSetup()()
	m.Run()
}

func TestBraces(t *testing.T) {
	t.Parallel()
	for _, tc := range braceTests {
		t.Run("", func(t *testing.T) {
			inStr := printWords(tc.in)
			wantStr := printWords(tc.want...)
			wantBraceExpParts(t, tc.in, false)

			inBraces := *tc.in
			syntax.SplitBraces(&inBraces)
			wantBraceExpParts(t, &inBraces, inStr != wantStr)

			got := Braces(&inBraces)
			qt.Assert(t, qt.Equals(printWords(got...), wantStr), qt.Commentf("input: %q", inStr))

			got = nil
			for w, err := range BracesSeq(nil, &inBraces) {
				qt.Assert(t, qt.IsNil(err), qt.Commentf("input: %q", inStr))
				got = append(got, w)
			}
			qt.Assert(t, qt.Equals(printWords(got...), wantStr), qt.Commentf("input: %q", inStr))
		})
	}
}

// TestBracesConfirm checks braceTests against bash.
func TestBracesConfirm(t *testing.T) {
	if testing.Short() {
		t.Skip("calling bash is slow")
	}
	if !testenv.HasBash53() {
		testenv.SkipExternal(t, "bash 5.3 required to run")
	}
	t.Parallel()
	for _, tc := range braceTests {
		inStr := printWords(tc.in)
		t.Run("", func(t *testing.T) {
			t.Parallel()
			var want strings.Builder
			for _, w := range tc.want {
				want.WriteString(w.Lit() + "\n")
			}
			cmd := testenv.Command(t.Context(), "bash", "-c", `printf '%s\n' `+inStr)
			out, err := cmd.CombinedOutput()
			qt.Assert(t, qt.IsNil(err), qt.Commentf("input: %q, output: %q", inStr, out))
			if tc.bashDiff != "" {
				qt.Assert(t, qt.Not(qt.Equals(string(out), want.String())),
					qt.Commentf("input: %q; bash agrees despite: %s", inStr, tc.bashDiff))
				return
			}
			qt.Assert(t, qt.Equals(string(out), want.String()), qt.Commentf("input: %q", inStr))
		})
	}
}

func TestBracesSeqError(t *testing.T) {
	t.Parallel()
	tests := []string{
		"{1..2000000}",
		"a{0..9223372036854775807}b",
		"{-9223372036854775808..9223372036854775807}",
		"{1..1000000000..1}",
		"{1..200}{1..100}{1..100}",
		"{a,b,c,d}{1..100}{1..100}{1..50}",
		strings.Repeat("{", 10_001) + "a" + strings.Repeat(",b}", 10_001),
		strings.Repeat("{a,b}", 10_001),
	}
	for _, in := range tests {
		t.Run(in[:min(len(in), 50)], func(t *testing.T) {
			t.Parallel()
			word := &syntax.Word{Parts: []syntax.WordPart{lit(in)}}
			syntax.SplitBraces(word)
			var gotErr error
			for _, err := range BracesSeq(nil, word) {
				if err != nil {
					gotErr = err
					break
				}
			}
			qt.Assert(t, qt.IsNotNil(gotErr))
		})
	}
}

func TestBracesSeqDeep(t *testing.T) {
	t.Parallel()
	const depth = 10_000
	word := litWord(strings.Repeat("{", depth-1) + "{a,b}" + strings.Repeat(",c}", depth-1))
	syntax.SplitBraces(word)
	var got []string
	for w, err := range BracesSeq(nil, word) {
		qt.Assert(t, qt.IsNil(err))
		got = append(got, w.Lit())
	}
	qt.Assert(t, qt.HasLen(got, depth+1))
	qt.Assert(t, qt.DeepEquals(got[:3], []string{"a", "b", "c"}))
}

func wantBraceExpParts(t *testing.T, word *syntax.Word, want bool) {
	t.Helper()
	anyBrace := false
	for _, part := range word.Parts {
		if _, anyBrace = part.(*syntax.BraceExp); anyBrace {
			break
		}
	}
	if anyBrace && !want {
		t.Fatalf("didn't want any BraceExp node, but found one")
	} else if !anyBrace && want {
		t.Fatalf("wanted a BraceExp node, but found none")
	}
}

func printWords(words ...*syntax.Word) string {
	p := syntax.NewPrinter()
	var buf bytes.Buffer
	call := &syntax.CallExpr{Args: words}
	p.Print(&buf, call)
	return buf.String()
}
