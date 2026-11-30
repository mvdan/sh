// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/go-quicktest/qt"

	"mvdan.cc/sh/v3/syntax"
)

func TestElapsedString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in    time.Duration
		posix bool
		want  string
	}{
		{time.Nanosecond, false, "0m0.000s"},
		{time.Millisecond, false, "0m0.001s"},
		{time.Millisecond, true, "0.00"},
		{2500 * time.Millisecond, false, "0m2.500s"},
		{2500 * time.Millisecond, true, "2.50"},
		{
			10*time.Minute + 10*time.Second,
			false,
			"10m10.000s",
		},
		{
			10*time.Minute + 10*time.Second,
			true,
			"610.00",
		},
		{31 * time.Second, false, "0m31.000s"},
		{102 * time.Second, false, "1m42.000s"},
	}
	for _, tc := range tests {
		t.Run(tc.in.String(), func(t *testing.T) {
			got := elapsedString(tc.in, tc.posix)
			if got != tc.want {
				t.Fatalf("wanted %q, got %q", tc.want, got)
			}
		})
	}
}

// TestBuiltinNames checks that the builtin name lists kept by hand agree.
func TestBuiltinNames(t *testing.T) {
	t.Parallel()

	// IsBuiltin is a switch for speed, so read its names from the source.
	f, err := parser.ParseFile(token.NewFileSet(), "builtin.go", nil, 0)
	qt.Assert(t, qt.IsNil(err))
	var builtins []string
	for _, decl := range f.Decls {
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Name.Name == "IsBuiltin" {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					name, err := strconv.Unquote(lit.Value)
					qt.Assert(t, qt.IsNil(err))
					builtins = append(builtins, name)
				}
				return true
			})
		}
	}
	slices.Sort(builtins)
	qt.Assert(t, qt.Not(qt.HasLen(builtins, 0)))

	// help also documents some keywords.
	var helped []string
	for _, name := range slices.Sorted(maps.Keys(helpTable)) {
		if !syntax.IsKeyword(name) {
			helped = append(helped, name)
		}
	}
	qt.Check(t, qt.DeepEquals(helped, builtins))

	for _, list := range [][]string{
		posixSpecialBuiltins,
		declBuiltins,
		slices.Collect(maps.Keys(helpUnsupported)),
	} {
		for _, name := range list {
			qt.Check(t, qt.IsTrue(IsBuiltin(name)), qt.Commentf("%q", name))
		}
	}
}
