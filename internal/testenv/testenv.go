// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

// Package testenv holds helpers for tests which run shell scripts
// either via our interpreter or via real shells.
package testenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMainSetup is used by the integration tests running shell scripts
// either via our interpreter or via real shells,
// to ensure a reasonably clean and consistent environment.
// The returned func removes the temporary files it created.
func TestMainSetup() (cleanup func()) {
	// Set the locale to computer-friendly English and UTF-8.
	// Some systems like macOS miss C.UTF8, so fall back to the US English locale.
	if out, _ := exec.Command("locale", "-a").Output(); strings.Contains(
		strings.ToLower(string(out)), "c.utf",
	) {
		os.Setenv("LANGUAGE", "C.UTF-8")
		os.Setenv("LC_ALL", "C.UTF-8")
	} else {
		os.Setenv("LANGUAGE", "en_US.UTF-8")
		os.Setenv("LC_ALL", "en_US.UTF-8")
	}

	// Bash prints the pwd after changing directories when CDPATH is set.
	os.Unsetenv("CDPATH")

	pathDir, err := os.MkdirTemp("", "interp-bin-")
	if err != nil {
		panic(err)
	}

	// These short names are commonly used as variables.
	// Ensure they are unset as env vars.
	// We can't easily remove names from $PATH,
	// so do the next best thing: override each name with a failing script.
	for _, s := range []string{
		"a", "b", "c", "d", "e", "f", "foo", "bar",
	} {
		os.Unsetenv(s)
		pathFile := filepath.Join(pathDir, s)
		if err := os.WriteFile(pathFile, []byte("#!/bin/sh\necho NO_SUCH_COMMAND; exit 1"), 0o777); err != nil {
			panic(err)
		}
	}

	os.Setenv("PATH", pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() { os.RemoveAll(pathDir) }
}

// requireShells can be set to make sure that no external shell tests
// are being skipped due to a misalignment in installed versions.
var requireShells = os.Getenv("REQUIRE_SHELLS") == "1"

// RequireBash53 skips a test unless bash 5.3 is installed; see [RequireShell].
var RequireBash53 = RequireShell("bash 5.3", "version 5.3", "bash", "--version")

// RequireShell returns a func which skips a test unless the shell described by
// name is installed, or fails it if REQUIRE_SHELLS=1 is set. The given command
// is run up to once, and its output must contain substr.
func RequireShell(name, substr, cmd string, args ...string) func(testing.TB) {
	installed := sync.OnceValue(func() bool {
		out, _ := exec.Command(cmd, args...).CombinedOutput()
		return strings.Contains(string(out), substr)
	})
	return func(tb testing.TB) {
		tb.Helper()
		if installed() {
			return
		}
		message := name + " required to run"
		if requireShells {
			tb.Fatal(message)
		}
		tb.Skip(message)
	}
}

// Command is like [exec.CommandContext], but it also kills any children
// of the command when the context is done or the test process exits.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	killOnTestExit(cmd)
	// Don't wait forever for children which keep the output pipes open.
	cmd.WaitDelay = time.Second
	return cmd
}
