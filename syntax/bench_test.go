// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"mvdan.cc/sh/v3/fileutil"
)

// BenchmarkParse parses a corpus of common kinds of POSIX shell and Bash
// scripts, such as installers, init scripts, and build scripts.
// It uses the same parser options as shfmt by default,
// keeping comments and picking the language from each shebang.
func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	paths, err := filepath.Glob(filepath.Join("testdata", "bench", "*"))
	if err != nil {
		b.Fatal(err)
	}
	var srcs [][]byte
	var langs []LangVariant
	var size int64
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			b.Fatal(err)
		}
		lang := LangBash // the fallback when there is no shebang
		lang.Set(fileutil.Shebang(src))
		srcs = append(srcs, src)
		langs = append(langs, lang)
		size += int64(len(src))
	}
	b.SetBytes(size)
	p := NewParser(KeepComments(true))
	var r bytes.Reader
	for b.Loop() {
		for i, src := range srcs {
			Variant(langs[i])(p)
			r.Reset(src)
			if _, err := p.Parse(&r, paths[i]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkPrint(b *testing.B) {
	b.ReportAllocs()
	prog := parsePath(b, canonicalPath)
	printer := NewPrinter()
	for b.Loop() {
		if err := printer.Print(io.Discard, prog); err != nil {
			b.Fatal(err)
		}
	}
}
