// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-quicktest/qt"
)

func FuzzQuote(f *testing.F) {
	if _, err := exec.LookPath("bash"); err != nil {
		f.Skipf("requires bash to verify quoted strings")
	}

	seen := make(map[string]bool)
	for _, test := range quoteTests {
		if seen[test.str] {
			continue // already seeded in every language
		}
		seen[test.str] = true
		for lang := range langResolvedVariants.bits() {
			f.Add(test.str, uint8(lang.index()))
		}
	}
	f.Fuzz(func(t *testing.T, s string, langIndex uint8) {
		lang := LangVariant(1) << (langIndex % langResolvedVariantsCount)
		quoted, err := Quote(s, lang)
		if err != nil {
			// Cannot be quoted; not interesting.
			t.Skip()
		}

		external, ok := externalShells[lang]
		if !ok {
			t.Skip() // invalid/untested lang variant
		}
		external.require(t)

		// Verify that our parser sees the command run below as a simple command
		// whose last argument is one word. Note that a lone quoted word
		// such as "typeset" may parse as a different command.
		src := "printf %s " + quoted
		f, err := NewParser(Variant(lang)).Parse(strings.NewReader(src), "")
		if err != nil {
			t.Fatalf("parse error on %q quoted as %s: %v", s, quoted, err)
		}
		qt.Assert(t, qt.Equals(len(f.Stmts), 1), qt.Commentf("in: %q, quoted: %s", s, quoted))
		call, ok := f.Stmts[0].Cmd.(*CallExpr)
		qt.Assert(t, qt.IsTrue(ok), qt.Commentf("in: %q, quoted: %s", s, quoted))
		qt.Assert(t, qt.Equals(len(call.Args), 3), qt.Commentf("in: %q, quoted: %s", s, quoted))

		// Also check that the single word only uses literals or quoted strings.
		Walk(call.Args[2], func(node Node) bool {
			switch node.(type) {
			case nil, *Word, *Lit, *SglQuoted, *DblQuoted:
			default:
				t.Fatalf("unexpected node type: %T", node)
			}
			return true
		})

		if external.cmd == "yash" && !utf8.ValidString(s) {
			// yash fails to print a byte like $'\xff' in the C locale,
			// and decodes it as a character in UTF-8 locales.
			t.Skip("yash cannot expand $'\\xXX' to an invalid UTF-8 byte")
		}

		// The process below shouldn't run arbitrary code,
		// since our parser checks above should catch the use of ';' or '$',
		// in the case that Quote were too naive to quote them.
		out, err := external.command(t.Context(), "-c", src).CombinedOutput()
		if err != nil {
			t.Fatalf("%s error on %q quoted as %s: %v: %s", external.cmd, s, quoted, err, out)
		}
		want, got := s, string(out)
		if want != got {
			t.Fatalf("%s output mismatch on %q quoted as %s: got %q (len=%d)",
				external.cmd, want, quoted, got, len(got))
		}
	})
}

func FuzzParsePrint(f *testing.F) {
	add := func(src string, lang LangVariant, stopAt string, opts printerOptions) {
		f.Add(src, uint8(lang.index()), true, stopAt, false,
			uint8(opts.indentSpaces), opts.binNextLine, opts.swtCaseIndent,
			opts.spaceRedirects, opts.keepPadding, opts.minify, opts.singleLine,
			opts.funcNextLine, opts.blockNextLine)
	}

	for _, table := range printTables {
		opts := NewPrinter(table.opts...).printerOptions
		for _, test := range table.cases {
			add(test.in, table.variant(), "", opts)
		}
	}
	for _, test := range fileTests {
		// Seed each input in the first language which parses it,
		// as TestPrintRoundTrip already checks every language.
		for lang := range langResolvedVariants.bits() {
			if _, ok := test.byLangIndex[lang.index()].(*File); ok {
				for _, in := range test.inputs {
					add(in, lang, "", printerOptions{})
				}
				break
			}
		}
	}
	for _, test := range stopAtTests {
		add(test.in, LangBash, test.stop, printerOptions{})
	}

	f.Fuzz(func(t *testing.T,
		src string,

		// parser options
		langIndex uint8, // modulo the number of languages
		keepComments bool,
		stopAt string,

		simplify bool,

		// printer options
		indent uint8, // modulo 17
		binaryNextLine bool,
		switchCaseIndent bool,
		spaceRedirects bool,
		keepPadding bool,
		minify bool,
		singleLine bool,
		functionNextLine bool,
		blockNextLine bool,
	) {
		lang := LangVariant(1) << (langIndex % langResolvedVariantsCount)
		indent %= 17 // more indentation won't really be interesting
		if len(stopAt) > 4 || strings.ContainsAny(stopAt, " \t\n\r") {
			t.Skip() // StopAt panics on these
		}
		// Some options cannot be used together.
		singleLine = singleLine && !minify
		functionNextLine = functionNextLine && !blockNextLine

		opts := []ParserOption{Variant(lang), KeepComments(keepComments)}
		if stopAt != "" {
			opts = append(opts, StopAt(stopAt))
		}
		parser := NewParser(opts...)
		t.Logf("input: %q", src)
		t.Logf("LangVariant: %s", lang)
		t.Logf("KeepComments: %t", keepComments)
		t.Logf("StopAt: %q", stopAt)
		t.Logf("Simplify: %v", simplify)
		t.Logf("Indent: %v", indent)
		t.Logf("BinaryNextLine: %v", binaryNextLine)
		t.Logf("SwitchCaseIndent: %v", switchCaseIndent)
		t.Logf("SpaceRedirects: %v", spaceRedirects)
		t.Logf("KeepPadding: %v", keepPadding)
		t.Logf("Minify: %v", minify)
		t.Logf("SingleLine: %v", singleLine)
		t.Logf("FunctionNextLine: %v", functionNextLine)
		t.Logf("BlockNextLine: %v", blockNextLine)

		prog, err := parser.Parse(strings.NewReader(src), "")
		if err != nil {
			t.Skip() // not valid shell syntax
		}

		if simplify {
			Simplify(prog)
		}

		printer := NewPrinter(
			Indent(uint(indent)),
			BinaryNextLine(binaryNextLine),
			SwitchCaseIndent(switchCaseIndent),
			SpaceRedirects(spaceRedirects),
			KeepPadding(keepPadding),
			Minify(minify),
			SingleLine(singleLine),
			FunctionNextLine(functionNextLine),
			BlockNextLine(blockNextLine),
		)
		// The deprecated KeepPadding often moves the padding.
		if _, err := checkPrint(parser, printer, src, prog, !keepPadding); err != nil {
			t.Fatal(err)
		}
	})
}
