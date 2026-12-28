// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build js || wasip1

package interp

import (
	"io"
	"runtime"
)

// stdinFile is the runner's standard input. Without subprocesses to
// inherit it, any reader will do, unlike the [*os.File] used elsewhere.
type stdinFile = io.Reader

// newPipe returns an in-process pipe, as there are no OS pipes.
func newPipe() (*io.PipeReader, *io.PipeWriter, error) {
	pr, pw := io.Pipe()
	return pr, pw, nil
}

// newStdinFile uses any reader as the runner's stdin directly.
func newStdinFile(r io.Reader) (stdinFile, error) { return r, nil }

// openDevNull returns a null device held in memory, as a host such as
// a browser has no filesystem to open one from, and no subprocess
// could inherit it.
func openDevNull(flag int) (io.ReadWriteCloser, error) {
	return devNull{}, nil
}

type devNull struct{}

func (devNull) Read(p []byte) (int, error)  { return 0, io.EOF }
func (devNull) Write(p []byte) (int, error) { return len(p), nil }
func (devNull) Close() error                { return nil }

// stdinTerminal always reports false, as these platforms have no terminals.
func stdinTerminal(stdin stdinFile) (int, bool) { return -1, false }

// yieldCount is not synchronized, as there is a single thread.
var yieldCount uint8

// yield lets other goroutines and timers run every 256 calls,
// as doing so every time slows down loops. Nothing preempts goroutines here,
// so a context's deadline could otherwise never pass in a busy loop.
func yield() {
	if yieldCount++; yieldCount == 0 {
		runtime.Gosched()
	}
}
