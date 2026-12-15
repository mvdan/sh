// Copyright (c) 2019, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build windows

package interp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
	"golang.org/x/sys/windows"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
)

// shortPathName is used for testing against DOS short names.
//
// Only used for testing, so we assume that a short path always fits in
// 2*len(path) in UTF-16.
func shortPathName(path string) (string, error) {
	src, err := windows.UTF16FromString(path)
	if err != nil {
		return "", err
	}
	dst := make([]uint16, len(src)*2)
	if _, err := windows.GetShortPathName(&src[0], &dst[0], uint32(len(dst))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(dst), nil
}

func TestMalformedPathOnWindows(t *testing.T) {
	t.Parallel()

	tdir := t.TempDir()
	qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(tdir, "test.cmd"), []byte("@echo foo"), 0o777)))

	// set PATH to c:\tmp\dir instead of C:\tmp\dir
	volume := filepath.VolumeName(tdir)
	pathList := strings.ToLower(volume) + tdir[len(volume):]

	file := parse(t, nil, "test.cmd")
	got := runOutput(t, file, interp.Env(expand.ListEnviron("PATH="+pathList)))
	qt.Assert(t, qt.Equals(got, "foo\r\n"))
}

// TestRunnerDirShortPath checks that Dir and globbing keep a DOS short name
// for a directory rather than expanding it.
func TestRunnerDirShortPath(t *testing.T) {
	t.Parallel()

	realDir := filepath.Join(t.TempDir(), "real-long-dir-name")
	qt.Assert(t, qt.IsNil(os.Mkdir(realDir, 0o777)))
	qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(realDir, "realfile"), nil, 0o666)))
	altDir, err := shortPathName(realDir)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Not(qt.Equals(altDir, realDir)))

	got := runOutput(t, parse(t, nil, "echo $PWD $PWD/*"), interp.Dir(altDir))
	qt.Assert(t, qt.Equals(got, altDir+" "+filepath.Join(altDir, "realfile")+"\n"))
}
