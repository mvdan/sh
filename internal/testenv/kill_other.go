// Copyright (c) 2025, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build !linux

package testenv

import "os/exec"

func killOnTestExit(cmd *exec.Cmd) {
	// We don't develop outside of Linux at the moment.
}
