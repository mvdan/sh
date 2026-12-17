// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build !unix

package main

import "os"

// writeFile replaces path with data. Writing in place keeps the owner and
// group of the file already there.
func writeFile(path string, data []byte, info os.FileInfo) error {
	return os.WriteFile(path, data, info.Mode().Perm())
}
