// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package shell_test

import (
	"io/fs"
	"os"
	"testing"
	"testing/fstest"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/shell"
)

func TestGlob(t *testing.T) {
	t.Parallel()
	mapFS := fstest.MapFS{
		"a.go": {}, "b.go": {}, ".hidden.go": {}, "with space.txt": {},
		"sub/c.go": {}, "sub/deep/d.go": {}, "sub/.dot/e.go": {},
	}
	dir := t.TempDir()
	qt.Assert(t, qt.IsNil(os.CopyFS(dir, mapFS)))

	tests := []struct {
		in   string
		want []string
	}{
		{"*.go", []string{"a.go", "b.go"}},
		{"?.go", []string{"a.go", "b.go"}},
		{"[a].go", []string{"a.go"}},
		{".*.go", []string{".hidden.go"}},
		{"sub/*", []string{"sub/c.go", "sub/deep"}},
		{"sub/*/*.go", []string{"sub/deep/d.go"}},
		{"**/*.go", []string{"a.go", "b.go", "sub/c.go", "sub/deep/d.go"}},
		{"sub/**", []string{"sub/", "sub/c.go", "sub/deep", "sub/deep/d.go"}},
		{"*.zzz", nil},
		{"[[:foo:]] [z-a].go", nil},
		{"", nil},

		// Several patterns, quoting, braces, and default values.
		{"*.go *.txt", []string{"a.go", "b.go", "with space.txt"}},
		{"'with space.txt'", []string{"with space.txt"}},
		{`with\ *.txt`, []string{"with space.txt"}},
		{"with *.txt", []string{"with", "with space.txt"}},
		{"{a,z}.go", []string{"a.go", "z.go"}},
		{"${x:-sub}/*.go", []string{"sub/c.go"}},

		// Words without metacharacters are returned as-is.
		{"a.go", []string{"a.go"}},
		{"missing.go", []string{"missing.go"}},
		{`\*.go`, []string{"*.go"}},
		{"missing/*.go", nil},
		{"a.go/*.go", nil},

		// Paths outside of the filesystem root match nothing.
		{"../*", nil},
	}
	for name, fsys := range map[string]fs.FS{"MapFS": mapFS, "DirFS": os.DirFS(dir)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, tc := range tests {
				got, err := shell.Glob(fsys, tc.in)
				qt.Assert(t, qt.IsNil(err), qt.Commentf("pattern %q", tc.in))
				qt.Assert(t, qt.DeepEquals(got, tc.want), qt.Commentf("pattern %q", tc.in))
			}

			_, err := shell.Glob(fsys, "'unclosed")
			qt.Assert(t, qt.IsNotNil(err))
			_, err = shell.Glob(fsys, "$(echo foo)")
			qt.Assert(t, qt.ErrorMatches(err, `unexpected command substitution.*`))
			_, err = shell.Glob(fsys, "$x/*.go")
			qt.Assert(t, qt.ErrorMatches(err, `x: unbound variable`))
		})
	}
}
