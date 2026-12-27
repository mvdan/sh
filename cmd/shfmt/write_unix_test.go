// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/go-quicktest/qt"
)

func TestWriteOwnership(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "input.sh")
	qt.Assert(t, qt.IsNil(os.WriteFile(path, []byte("  foo\n"), 0o640)))

	// Root can give the file to anyone; other users can only change its group
	// to another one that they belong to, if there is any.
	uid, groups := os.Geteuid(), []int{1}
	if uid == 0 {
		uid = 1
	} else {
		var err error
		groups, err = os.Getgroups()
		qt.Assert(t, qt.IsNil(err))
	}
	i := slices.IndexFunc(groups, func(gid int) bool {
		return gid != os.Getegid() && os.Chown(path, uid, gid) == nil
	})
	if i < 0 {
		t.Skip("cannot change the ownership of a file")
	}

	out, err := exec.Command("shfmt", "-w", path).CombinedOutput()
	qt.Assert(t, qt.IsNil(err), qt.Commentf("%s", out))

	got, err := os.ReadFile(path)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(string(got), "foo\n"))
	info, err := os.Stat(path)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(info.Mode().Perm(), 0o640))
	stat := info.Sys().(*syscall.Stat_t)
	// TODO: these should be uid and gid, the original owner and group.
	qt.Assert(t, qt.Equals(int(stat.Uid), os.Geteuid()))
	qt.Assert(t, qt.Equals(int(stat.Gid), os.Getegid()))
}
