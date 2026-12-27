// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package main

import (
	"io/fs"
	"syscall"

	"github.com/google/renameio/v2"
)

// overflowID is what Linux reports by default for any owner or group which is
// not mapped in the current user namespace, such as in a rootless container.
// Setting it could give the file to an unrelated ID outside the namespace,
// so files which really belong to this ID do not keep it either.
const overflowID = 65534

// writeFile atomically replaces the file at path, described by info,
// keeping its permission bits and, where possible, its owner and group.
func writeFile(path string, data []byte, info fs.FileInfo) error {
	f, err := renameio.NewPendingFile(path, renameio.WithStaticPermissions(info.Mode().Perm()))
	if err != nil {
		return err
	}
	defer f.Cleanup()

	// Best effort, and before the rename so that path never has the wrong owner.
	// Set separately, as a group member who is not the owner may only keep the group.
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Gid != overflowID {
		_ = f.Chown(-1, int(stat.Gid))
	}
	if stat.Uid != overflowID {
		_ = f.Chown(int(stat.Uid), -1)
	}

	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.CloseAtomicallyReplace()
}
