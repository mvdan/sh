// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build !unix

package main

import (
	"io/fs"

	maybeio "github.com/google/renameio/v2/maybe"
)

// writeFile replaces the file at path, described by info, keeping its permission bits.
//
// TODO: support atomic writes on Windows?
func writeFile(path string, data []byte, info fs.FileInfo) error {
	return maybeio.WriteFile(path, data, info.Mode().Perm())
}
