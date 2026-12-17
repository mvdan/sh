// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriteFileKeepsOwnerAndGroup(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "script.sh")
	if err := os.WriteFile(path, []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Give the file a group other than the process group, if we can;
	// that is the case which used to lose the group on -w.
	uid, gid := os.Geteuid(), os.Getegid()
	if uid == 0 {
		gid++
	} else {
		groups, err := os.Getgroups()
		if err != nil {
			t.Skipf("cannot list groups: %v", err)
		}
		for _, group := range groups {
			if group != gid {
				gid = group
				break
			}
		}
		if gid == os.Getegid() {
			t.Skip("no second group to test with")
		}
	}
	if err := os.Chown(path, uid, gid); err != nil {
		t.Skipf("cannot chown test file: %v", err)
	}

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, []byte("echo bye\n"), info); err != nil {
		t.Fatal(err)
	}

	info, err = os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no syscall.Stat_t on this platform")
	}
	if int(stat.Uid) != uid || int(stat.Gid) != gid {
		t.Errorf("owner and group changed to %d:%d, want %d:%d", stat.Uid, stat.Gid, uid, gid)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "echo bye\n" {
		t.Errorf("contents = %q, %v; want %q", got, err, "echo bye\n")
	}
}
