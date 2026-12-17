// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package main

import (
	"os"
	"syscall"

	"github.com/google/renameio/v2"
)

// writeFile replaces path with data atomically, keeping the permission bits
// and the owner and group of the file already there.
func writeFile(path string, data []byte, info os.FileInfo) error {
	perm := info.Mode().Perm()
	t, err := renameio.NewPendingFile(path,
		renameio.WithPermissions(perm),
		renameio.WithExistingPermissions(),
	)
	if err != nil {
		return err
	}
	defer t.Cleanup()

	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		uid, gid := int(stat.Uid), int(stat.Gid)
		if uid != os.Geteuid() || gid != os.Getegid() {
			// A process without the privilege to chown can still format a
			// file it may write, as it could before; the replacement then
			// keeps the process owner and group, as it did before too.
			if err := t.Chown(uid, gid); err == nil {
				// Chown may clear setuid and setgid bits.
				if err := t.Chmod(perm); err != nil {
					return err
				}
			}
		}
	}

	if _, err := t.Write(data); err != nil {
		return err
	}
	return t.CloseAtomicallyReplace()
}
