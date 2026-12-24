// Copyright (c) 2018, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package expand

import (
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/syntax"
)

func parseWord(t *testing.T, src string, opts ...syntax.ParserOption) *syntax.Word {
	t.Helper()
	for word, err := range syntax.NewParser(opts...).WordsSeq(strings.NewReader(src)) {
		qt.Assert(t, qt.IsNil(err))
		return word
	}
	t.Fatalf("no word in %q", src)
	return nil
}

func TestConfigNils(t *testing.T) {
	t.Setenv("EXPAND_GLOBAL", "value")
	tests := []struct {
		name string
		cfg  *Config
		src  string
		want string
	}{
		{
			"NilConfig",
			nil,
			"$EXPAND_GLOBAL",
			"",
		},
		{
			"ZeroConfig",
			&Config{},
			"$EXPAND_GLOBAL",
			"",
		},
		{
			"EnvConfig",
			&Config{Env: ListEnviron(os.Environ()...)},
			"$EXPAND_GLOBAL",
			"value",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			word := parseWord(t, tc.src)
			got, err := Literal(tc.cfg, word)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.Equals(got, tc.want))
		})
	}
}

func TestMirBSDKornHash(t *testing.T) {
	t.Parallel()
	word := parseWord(t, "${foo@#}", syntax.Variant(syntax.LangMirBSDKorn))
	_, err := Literal(nil, word)
	qt.Assert(t, qt.ErrorMatches(err, "unsupported"))
}

func TestCmdSubstTooLarge(t *testing.T) {
	t.Parallel()
	cfg := &Config{CmdSubst: func(w io.Writer, cs *syntax.CmdSubst) error {
		// The expansion fails even if the handler ignores the write error.
		io.WriteString(w, strings.Repeat("x", 16<<20+1))
		return nil
	}}
	_, err := Literal(cfg, parseWord(t, "$(foo)"))
	qt.Assert(t, qt.ErrorMatches(err, "expansion would exceed 16777216 bytes"))
}

func TestFieldsIdempotency(t *testing.T) {
	t.Parallel()
	tests := []struct {
		src  string
		want []string
	}{
		{
			"{1..4}",
			[]string{"1", "2", "3", "4"},
		},
		{
			"a{1..4}",
			[]string{"a1", "a2", "a3", "a4"},
		},
	}
	for _, tc := range tests {
		word := parseWord(t, tc.src)
		for range 2 {
			got, err := Fields(nil, word)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.DeepEquals(got, tc.want))
		}
	}
}

func TestFieldsGlob(t *testing.T) {
	t.Parallel()
	// Unix paths must not be resolved as OS paths on Windows: "/etc/*" is
	// absolute, and the directories read and the matches use slashes.
	fsys := fstest.MapFS{
		"cases/A":   {},
		"cases/AB":  {},
		"cases/a":   {},
		"cases/ab":  {},
		"etc/hosts": {},
		"go/a.go":   {},
		"go/b.go":   {},
		"tmp/file":  {},
	}
	readDir := func(path string) ([]fs.DirEntry, error) {
		if path == "/" {
			return fs.ReadDir(fsys, ".")
		}
		if !strings.HasPrefix(path, "/") {
			return nil, &fs.PathError{Op: "readdir", Path: path, Err: fs.ErrNotExist}
		}
		return fs.ReadDir(fsys, path[1:])
	}

	tests := []struct {
		dir, src   string
		noCaseGlob bool
		want       []string
	}{
		{"/go", `*.go`, false, []string{"a.go", "b.go"}},
		{"/go", `"*".go`, false, []string{"*.go"}},
		{"/go", `'*'.go`, false, []string{"*.go"}},
		{"/go", `\*.go`, false, []string{"*.go"}},
		{"/go", `\[a].go`, false, []string{"[a].go"}},
		{"/go", `a\*`, false, []string{"a*"}},

		{"/cases", "a*", false, []string{"a", "ab"}},
		{"/cases", "A*", false, []string{"A", "AB"}},
		{"/cases", "*b", false, []string{"ab"}},
		{"/cases", "b*", false, []string{"b*"}},
		{"/cases", "a*", true, []string{"A", "AB", "a", "ab"}},
		{"/cases", "A*", true, []string{"A", "AB", "a", "ab"}},
		{"/cases", "*b", true, []string{"AB", "ab"}},
		{"/cases", "b*", true, []string{"b*"}},

		{"/", "/etc/*", false, []string{"/etc/hosts"}},
		{"/", "etc/*", false, []string{"etc/hosts"}},
		{"/", "*/hosts", false, []string{"etc/hosts"}},
		{"/", "/*/", false, []string{"/cases/", "/etc/", "/go/", "/tmp/"}},
		{"/tmp", "*", false, []string{"file"}},
		{"/tmp", "../etc/*", false, []string{"../etc/hosts"}},
	}
	for _, tc := range tests {
		t.Run(tc.dir+" "+tc.src, func(t *testing.T) {
			t.Parallel()
			cfg := &Config{Env: ListEnviron("PWD=" + tc.dir), ReadDir2: readDir, NoCaseGlob: tc.noCaseGlob}
			got, err := Fields(cfg, parseWord(t, tc.src))
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.DeepEquals(got, tc.want))
		})
	}
}
