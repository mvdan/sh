// Copyright (c) 2021, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"testing"

	"github.com/go-quicktest/qt"
)

var quoteTests = [...]struct {
	str  string
	lang LangVariant
	want any // string or *QuoteError
}{
	// The inputs of ExampleQuote.
	{"foo", LangBash, `foo`},
	{"bar $baz", LangBash, `'bar $baz'`},
	{`"won't"`, LangBash, `"\"won't\""`},
	{"~/home", LangBash, `'~/home'`},
	{"#1304", LangBash, `'#1304'`},
	{"name=value", LangBash, `'name=value'`},
	{"for", LangBash, `'for'`},
	{"glob-*", LangBash, `'glob-*'`},
	{"invalid-\xe2'", LangBash, `$'invalid-\xe2\''`},
	{"nonprint-\x0b\x1b", LangBash, `$'nonprint-\v\x1b'`},

	{"", LangBash, `''`},
	{"if", LangBash, `'if'`},
	{"elif", LangBash, `'elif'`},
	{"repeat", LangBash, `repeat`},
	{"repeat", LangZsh, `'repeat'`},
	{"end", LangBash, `end`},
	{"end", LangZsh, `'end'`},
	{"typeset", LangBash, `typeset`},
	{"typeset", LangZsh, `typeset`},
	{"a]b", LangBash, `'a]b'`},
	{"a}b", LangBash, `'a}b'`},
	{"\a", LangBash, `$'\a'`},
	{"\b", LangBash, `$'\b'`},
	{"\f", LangBash, `$'\f'`},
	{"\n", LangBash, `$'\n'`},
	{"\r", LangBash, `$'\r'`},
	{"\t", LangBash, `$'\t'`},
	{"\v", LangBash, `$'\v'`},
	{"null\x00", LangBash, &QuoteError{4, quoteErrNull}},
	{"posix\x1b", LangPOSIX, `$'posix\x1b'`},
	{"posix\n", LangPOSIX, `$'posix\n'`},
	{"\x1bf", LangPOSIX, `$'\x1b'$'f'`},
	{"\x1b\u2028", LangPOSIX, "$'\\x1b\u2028'"},
	{"\x1b\xff9", LangPOSIX, `$'\x1b\xff'$'9'`},
	{"mksh16\U00086199", LangMirBSDKorn, "$'mksh16\U00086199'"},
	{"mksh16\x1b\U00086199", LangMirBSDKorn, "$'mksh16\\x1b\U00086199'"},
	{"\x1b\x1caaa", LangBash, `$'\x1b\x1caaa'`},
	{"\x1b\x1caaa", LangMirBSDKorn, `$'\x1b\x1c'$'aaa'`},
	{"\xff\x00", LangBash, &QuoteError{1, quoteErrNull}},

	// On its own, an unquoted "@" in a subscript means all elements.
	{"@", LangBash, `@`}, // TODO: should be quoted
	{"user@host", LangBash, `user@host`},

	// The zero value is treated as Bash.
	{"repeat", 0, `'repeat'`}, // TODO: should not be quoted
	{"\x1b\x1caaa", 0, `$'\x1b\x1c'$'aaa'`}, // TODO: should be quoted once
}

func TestQuote(t *testing.T) {
	t.Parallel()
	for _, test := range quoteTests {
		t.Run("", func(t *testing.T) {
			t.Parallel()

			got, gotErr := Quote(test.str, test.lang)
			switch want := test.want.(type) {
			case string:
				qt.Assert(t, qt.Equals(got, want))
				qt.Assert(t, qt.IsNil(gotErr))
			case *QuoteError:
				qt.Assert(t, qt.Equals(got, ""))
				qt.Assert(t, qt.DeepEquals(gotErr, error(want)))
			default:
				t.Fatalf("unexpected type: %T", want)
			}
		})
	}
}
