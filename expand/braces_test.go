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

func litWord(s string) *syntax.Word {
	return &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: s}}}
}

var braceTests = []struct {
	in   string
	want string // the words joined by spaces
}{
	{"a{b", "a{b"},
	{"a}b", "a}b"},
	{"{a,b{c,d}", "{a,bc {a,bd"},
	{"{a{b", "{a{b"},
	{"a{}", "a{}"},
	{"a{b}", "a{b}"},
	{"a{b,c}", "ab ac"},
	{"{foo},1}", "foo} 1"},
	{"{a},b}", "a} b"},
	{"{{a}},b}", "{a}} b"},
	{"{a..},b}", "a..} b"},
	{"x{a},b}", "xa} xb"},
	{"{x{a},b}", "x{a} b"},
	{"{a..c},d}", "a,d} b,d} c,d}"},
	{"{},a}", "{},a}"},
	{"x{},a}", "x} xa"},
	{"{a,b}{},c}", "a{},c} b{},c}"},
	{"a{à,世界}", "aà a世界"},
	{"a{b,c}d{e,f}g", "abdeg abdfg acdeg acdfg"},
	{"a{b{x,y},c}d", "abxd abyd acd"},
	{"a{1,2,3,4,5}", "a1 a2 a3 a4 a5"},
	{"a{1..", "a{1.."},
	{"a{1..4", "a{1..4"},
	{"a{1.4}", "a{1.4}"},
	{"{a,b}{1..4", "a{1..4 b{1..4"},
	{"a{1..4}", "a1 a2 a3 a4"},
	{"a{1..2}b{4..5}c", "a1b4c a1b5c a2b4c a2b5c"},
	{"a{1..f}", "a{1..f}"},
	{"a{c..f}", "ac ad ae af"},
	{"a{H..K}", "aH aI aJ aK"},
	{"a{-..f}", "a{-..f}"},
	{"a{3..-}", "a{3..-}"},
	{"a{1..10..3}", "a1 a4 a7 a10"},
	{"a{1..4..0}", "a1 a2 a3 a4"},
	{"a{4..1}", "a4 a3 a2 a1"},
	{"a{4..1..-2}", "a4 a2"},
	{"a{4..1..1}", "a4 a3 a2 a1"},
	{"{1..005}", "001 002 003 004 005"},
	{"{0001..05..2}", "0001 0003 0005"},
	{"{0..1}", "0 1"},
	{"{00..2}", "00 01 02"},
	{"{01..10}", "01 02 03 04 05 06 07 08 09 10"},
	{"{-03..3..3}", "-03 000 003"},
	{"a{1..10..-3}", "a1 a4 a7 a10"},
	{"a{10..1..3}", "a10 a7 a4 a1"},
	{"a{d..k..3}", "ad ag aj"},
	{"a{d..k..n}", "a{d..k..n}"},
	{"a{k..d..-2}", "ak ai ag ae"},
	{"{1..1}", "1"},
	{"{1,2..3}", "1 2..3"},
	{"{1..2,3}", "1..2 3"},
	{"{1..2..3,4}", "1..2..3 4"},
	{"a{1..2..3..4}", "a{1..2..3..4}"},
	{"{1..2{a,b}}", "{1..2{a,b}}"},
	{"{x..2{a,b}}", "{x..2a} {x..2b}"},
	{"{a.{x,y}..b}", "{a.{x,y}..b}"},
	{"{9223372036854775806..9223372036854775807}", "9223372036854775806 9223372036854775807"},
	{"{-9223372036854775807..-9223372036854775808}", "-9223372036854775807 -9223372036854775808"},
	{"{9223372036854775800..9223372036854775807..5}", "9223372036854775800 9223372036854775805"},
	{"{1..10..9223372036854775807}", "1"},
	{"{1..5..-9223372036854775808}", "{1..5..-9223372036854775808}"},
	{"{a..z..9223372036854775807}", "a"},
}

func TestMain(m *testing.M) {
	defer testenv.TestMainSetup()()
	m.Run()
}

func TestBraces(t *testing.T) {
	t.Parallel()
	for _, tc := range braceTests {
		t.Run("", func(t *testing.T) {
			word := litWord(tc.in)
			qt.Assert(t, qt.Equals(syntax.SplitBraces(word), tc.in != tc.want))

			got := Braces(word)
			qt.Assert(t, qt.Equals(printWords(got...), tc.want), qt.Commentf("input: %q", tc.in))

			got = nil
			for w, err := range BracesSeq(nil, word) {
				qt.Assert(t, qt.IsNil(err), qt.Commentf("input: %q", tc.in))
				got = append(got, w)
			}
			qt.Assert(t, qt.Equals(printWords(got...), tc.want), qt.Commentf("input: %q", tc.in))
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
		t.Run("", func(t *testing.T) {
			t.Parallel()
			cmd := testenv.Command(t.Context(), "bash", "-c", "echo "+tc.in)
			out, err := cmd.CombinedOutput()
			qt.Assert(t, qt.IsNil(err), qt.Commentf("input: %q, output: %q", tc.in, out))
			qt.Assert(t, qt.Equals(string(out), tc.want+"\n"), qt.Commentf("input: %q", tc.in))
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
			word := litWord(in)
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

func printWords(words ...*syntax.Word) string {
	p := syntax.NewPrinter()
	var buf bytes.Buffer
	call := &syntax.CallExpr{Args: words}
	p.Print(&buf, call)
	return buf.String()
}
