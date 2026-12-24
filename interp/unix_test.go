// Copyright (c) 2019, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package interp_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/internal/testenv"
	"mvdan.cc/sh/v3/interp"
)

func TestRunnerTerminalStdIO(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files func(*testing.T) (secondary io.Writer, primary io.Reader)
		want  string
	}{
		{"Nil", func(t *testing.T) (io.Writer, io.Reader) {
			return nil, strings.NewReader("\n")
		}, "\n"},
		{"Pipe", func(t *testing.T) (io.Writer, io.Reader) {
			pr, pw := io.Pipe()
			return pw, pr
		}, "end\n"},
		{"Pseudo", func(t *testing.T) (io.Writer, io.Reader) {
			primary, secondary, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			return secondary, primary
		}, "012end\r\n"},
	}
	file := parse(t, nil, `
		for n in 0 1 2 3; do if [[ -t $n ]]; then echo -n $n; fi; done; echo end
	`)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			secondary, primary := test.files(t)
			// some secondary ends can be used as stdin too
			secondaryReader, _ := secondary.(io.Reader)

			r, err := interp.New(interp.StdIO(secondaryReader, secondary, secondary))
			qt.Assert(t, qt.IsNil(err))
			// To mimic [os/exec.Cmd.Start], use a goroutine.
			errc := make(chan error, 1)
			go func() { errc <- r.Run(runCtx(t), file) }()

			got, err := bufio.NewReader(primary).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("\nwant: %q\ngot:  %q", test.want, got)
			}
			qt.Assert(t, qt.IsNil(<-errc))
			if closer, ok := secondary.(io.Closer); ok {
				if err := closer.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if closer, ok := primary.(io.Closer); ok {
				if err := closer.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRunnerTerminalExec(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		start func(*testing.T, *exec.Cmd) io.Reader
		want  string
	}{
		{"Nil", func(t *testing.T, cmd *exec.Cmd) io.Reader {
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			return strings.NewReader("\n")
		}, "\n"},
		{"Pipe", func(t *testing.T, cmd *exec.Cmd) io.Reader {
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = cmd.Stdout
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			return out
		}, "end\n"},
		{"Pseudo", func(t *testing.T, cmd *exec.Cmd) io.Reader {
			// Note that we avoid pty.Start,
			// as it closes the secondary terminal via a defer,
			// possibly before the command has finished.
			// That can lead to "signal: hangup" flakes.
			primary, secondary, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stdin = secondary
			cmd.Stdout = secondary
			cmd.Stderr = secondary
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			return primary
		}, "012end\r\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cmd := testenv.Command(runCtx(t), os.Getenv("GOSH_PROG"),
				"for n in 0 1 2 3; do if [[ -t $n ]]; then echo -n $n; fi; done; echo end")
			primary := test.start(t, cmd)

			got, err := bufio.NewReader(primary).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("\nwant: %q\ngot:  %q", test.want, got)
			}
			if closer, ok := primary.(io.Closer); ok {
				if err := closer.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecETXTBSY(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "script.sh")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("#!/bin/sh\necho foo\n"); err != nil {
		t.Fatal(err)
	}
	// Hand the write fd to a child process which outlives our close below,
	// mimicking a concurrent fork inheriting the fd before its exec;
	// see https://go.dev/issue/22315. Executing the script fails with ETXTBSY
	// until the child exits, which happens once we close its stdin.
	holder := testenv.Command(runCtx(t), "cat")
	holderStdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	holder.ExtraFiles = []*os.File{f}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer holder.Wait()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	time.AfterFunc(100*time.Millisecond, func() { holderStdin.Close() })
	qt.Assert(t, qt.Equals(runOutput(t, parse(t, nil, path)), "foo\n"))
}

func TestRunnerCommandProcSubst(t *testing.T) {
	t.Parallel()

	r, err := interp.New()
	qt.Assert(t, qt.IsNil(err))
	ctx := runCtx(t)
	// Nothing opens the process substitution, so wait would block on it
	// if running a bare command did not stop waiting on it once done.
	if err := r.Run(ctx, parse(t, nil, "test -e <(:)").Stmts[0].Cmd); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, parse(t, nil, "wait")); err != nil {
		t.Fatal(err)
	}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
}

// TestWaitBackgroundProcSubstCleanup checks that the FIFO of a process
// substitution has been removed once WaitBackground returns,
// whether or not anything opened it.
func TestWaitBackgroundProcSubstCleanup(t *testing.T) {
	t.Parallel()
	for _, script := range []string{
		": < <(echo opened)",
		"echo <(echo unopened) >/dev/null",
	} {
		t.Run(script, func(t *testing.T) {
			t.Parallel()
			tempDir := t.TempDir()
			runner, err := interp.New(interp.Env(expand.ListEnviron("TMPDIR=" + tempDir)))
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, script))))
			runner.WaitBackground()
			entries, err := os.ReadDir(tempDir)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.HasLen(entries, 0))
		})
	}
}

// TestBackgroundENOEXEC checks that the background jobs of a script without a
// shebang line, which runs in a nested shell, are covered by WaitBackground and
// keep using the files inherited from the caller.
func TestBackgroundENOEXEC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "script")
	qt.Assert(t, qt.IsNil(os.WriteFile(script, []byte("(read x; echo late) &\n"), 0o755)))
	pr, pw, err := os.Pipe()
	qt.Assert(t, qt.IsNil(err))
	defer pr.Close()
	runner, err := interp.New(interp.Dir(dir), interp.StdIO(pr, nil, nil))
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, "{ ./script; } >out"))))
	// The job only writes once the caller is done with the file.
	pw.Close()
	runner.WaitBackground()
	out, err := os.ReadFile(filepath.Join(dir, "out"))
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(string(out), "late\n"))
}

// TestENOEXECHandlers checks that a script without a shebang line, which runs
// in a nested shell, keeps the handlers of the runner which ran it.
func TestENOEXECHandlers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "script")
	qt.Assert(t, qt.IsNil(os.WriteFile(script, []byte("echo foo >file\ncat file\n"), 0o755)))
	var mu sync.Mutex
	var log []string
	logf := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		log = append(log, fmt.Sprintf(format, args...))
	}
	got := runOutput(t, parse(t, nil, "./script"),
		interp.Dir(dir),
		interp.ExecHandlers(func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
			return func(ctx context.Context, args []string) error {
				logf("exec %s", args[0])
				return next(ctx, args)
			}
		}),
		interp.OpenHandler(func(ctx context.Context, path string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
			logf("open %s", filepath.Base(path))
			return interp.DefaultOpenHandler()(ctx, path, flag, perm)
		}),
	)
	qt.Assert(t, qt.Equals(got, "foo\n"))
	qt.Assert(t, qt.DeepEquals(log, []string{"exec ./script", "open file", "exec cat"}))
}

// TestExecMiddlewareInheritedFiles checks that the shell closes its copies of
// the pipe ends which a program inherits when exec middlewares are set,
// but not those which a middleware replaced and may use after calling next.
func TestExecMiddlewareInheritedFiles(t *testing.T) {
	t.Parallel()
	passThrough := func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			return next(ctx, args)
		}
	}
	tests := []struct {
		name       string
		middleware func(interp.ExecHandlerFunc) interp.ExecHandlerFunc
		src, want  string
	}{
		{"PipeWriter", passThrough, "sh -c 'exec >/dev/null; " + waitMarker + "' | { cat; >marker; }", "seen\n"},
		{"PipeReader", passThrough, "{ yes; >marker; } | sh -c 'exec </dev/null; " + waitMarker + "'", "seen\n"},
		{"ReplacedStdout", execCaptureStdout, `sh -c 'echo foo' | { read -r x; echo "$x"; }`, "captured: \"foo\\n\"\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := runOutput(t, parse(t, nil, test.src), interp.ExecHandlers(test.middleware))
			qt.Assert(t, qt.Equals(got, test.want))
		})
	}
}

// readyBuffer calls onReady when the program writes "ready".
type readyBuffer struct {
	buf     bytes.Buffer
	onReady func()
}

func (b *readyBuffer) Write(p []byte) (n int, err error) {
	if string(p) == "ready\n" {
		b.onReady()
		return len(p), nil
	}
	return b.buf.Write(p)
}

func TestKillTimeout(t *testing.T) {
	t.Parallel()

	// The programs are implemented in TestMain.
	tests := []struct {
		name        string
		prog        string
		killTimeout time.Duration
		want        string
	}{
		{"KilledRightAway", "interrupt_exit", -1, ""},
		{"InterruptedAndExits", "interrupt_exit", runnerRunTimeout, "trapped\n"},
		{"InterruptIgnored", "interrupt_ignore", time.Millisecond, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			file := parse(t, nil, "GOSH_CMD="+test.prog+" $GOSH_PROG")
			ctx, cancel := context.WithCancel(runCtx(t))
			rbuf := readyBuffer{onReady: cancel}
			r, err := interp.New(
				interp.StdIO(nil, &rbuf, &rbuf),
				interp.ExecHandlers(func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
					return interp.DefaultExecHandler(test.killTimeout)
				}),
			)
			qt.Assert(t, qt.IsNil(err))
			// Run returning at all means that a hanging program was killed.
			qt.Assert(t, qt.ErrorIs(r.Run(ctx, file), context.Canceled))
			qt.Assert(t, qt.Equals(rbuf.buf.String(), test.want))
		})
	}
}

func TestKillSignal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		signal os.Signal
		want   error
	}{
		{syscall.SIGINT, interp.ExitStatus(130)},  // 128 + 2
		{syscall.SIGKILL, interp.ExitStatus(137)}, // 128 + 9
		{syscall.SIGTERM, interp.ExitStatus(143)}, // 128 + 15
	}

	// pid_and_hang is implemented in TestMain; we use it to have the
	// interpreter spawn a process, and easily grab its PID to send it a
	// signal directly. The program prints its PID and hangs forever.
	file := parse(t, nil, "GOSH_CMD=pid_and_hang $GOSH_PROG")
	for _, test := range tests {
		t.Run(fmt.Sprintf("signal-%d", test.signal), func(t *testing.T) {
			t.Parallel()

			ctx := runCtx(t)
			outReader, outWriter := io.Pipe()
			stderr := new(bytes.Buffer)
			r, err := interp.New(interp.StdIO(nil, outWriter, stderr))
			qt.Assert(t, qt.IsNil(err))
			errch := make(chan error, 1)
			go func() {
				errch <- r.Run(ctx, file)
				outWriter.Close()
			}()

			br := bufio.NewReader(outReader)
			line, err := br.ReadString('\n')
			qt.Assert(t, qt.IsNil(err))
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			qt.Assert(t, qt.IsNil(err))

			proc, err := os.FindProcess(pid)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.IsNil(proc.Signal(test.signal)))
			qt.Assert(t, qt.Equals(<-errch, test.want), qt.Commentf("stderr: %s", stderr))
		})
	}
}

// When a background statement amounts to starting one external program via
// the default exec handler, $! expands to its real process ID, and wait
// accepts it. Note that other tests use exec handler middleware, which keeps
// the fake "gN" PIDs.
func TestBackgroundRealPID(t *testing.T) {
	t.Parallel()

	file := parse(t, nil, "sh -c 'echo child=$$' & pid=$!; wait $pid; echo shell=$pid")
	got := runOutput(t, file)
	var child, shell int
	if n, err := fmt.Sscanf(got, "child=%d\nshell=%d\n", &child, &shell); n != 2 || err != nil {
		t.Fatalf("unexpected output: %q", got)
	}
	if child != shell {
		t.Fatalf("child PID %d does not match $! %d", child, shell)
	}
}

// A background statement with a redirection must not delay the parent shell:
// here, opening the FIFO for writing blocks until the parent runs a reader.
func TestBackgroundRedirFIFO(t *testing.T) {
	t.Parallel()

	file := parse(t, nil, "mkfifo p; echo hi >p & pid=$!; cat p; wait $pid")
	qt.Assert(t, qt.Equals(runOutput(t, file), "hi\n"))
}

func TestCancelBlockedStdinRead(t *testing.T) {
	t.Parallel()
	// "read -s" reads without echoing, which must still be cancellable.
	for _, in := range []string{"read x", "read -s x"} {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			file := parse(t, nil, in)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()

			stdinRead, stdinWrite, err := os.Pipe()
			qt.Assert(t, qt.IsNil(err))
			defer stdinRead.Close()
			defer stdinWrite.Close()
			r, err := interp.New(interp.StdIO(stdinRead, nil, nil))
			qt.Assert(t, qt.IsNil(err))
			// Run returning at all means that the read was cancelled.
			qt.Assert(t, qt.ErrorMatches(r.Run(ctx, file), "exit status 1"))
			qt.Assert(t, qt.ErrorIs(ctx.Err(), context.DeadlineExceeded))
		})
	}
}

// TestRunnerDirSymlink checks that Dir and globbing keep a symlink
// to a directory rather than resolving it.
func TestRunnerDirSymlink(t *testing.T) {
	t.Parallel()

	tdir := t.TempDir()
	realDir := filepath.Join(tdir, "real-long-dir-name")
	qt.Assert(t, qt.IsNil(os.Mkdir(realDir, 0o777)))
	qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(realDir, "realfile"), nil, 0o666)))
	altDir := filepath.Join(tdir, "symlink")
	qt.Assert(t, qt.IsNil(os.Symlink(realDir, altDir)))

	got := runOutput(t, parse(t, nil, "echo $PWD $PWD/*"), interp.Dir(altDir))
	qt.Assert(t, qt.Equals(got, altDir+" "+altDir+"/realfile\n"))
}

func TestLookPathDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	qt.Assert(t, qt.IsNil(os.Mkdir(bin, 0o777)))
	qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(bin, "prog"), nil, 0o777)))
	qt.Assert(t, qt.IsNil(os.WriteFile(filepath.Join(bin, "noexec"), nil, 0o666)))
	tests := []struct {
		cwd, path, file string
		want, wantErr   string
	}{
		{dir, bin, "prog", filepath.Join(bin, "prog"), ""},
		{dir, bin, "bin/prog", filepath.Join(bin, "prog"), ""},
		{dir, bin, filepath.Join(bin, "prog"), filepath.Join(bin, "prog"), ""},
		{dir, "/nonexistent:" + bin, "prog", filepath.Join(bin, "prog"), ""},
		// An empty $PATH searches the current directory.
		{bin, "", "prog", filepath.Join(bin, "prog"), ""},
		{dir, "", "prog", "", `"prog": executable file not found in \$PATH`},
		{dir, bin, "noexec", "", `"noexec": executable file not found in \$PATH`},
		{dir, bin, "missing", "", `"missing": executable file not found in \$PATH`},
		{dir, bin, "bin/noexec", "", "permission denied"},
		{dir, bin, "./bin", "", "is a directory"},
	}
	for _, test := range tests {
		got, err := interp.LookPathDir(test.cwd, expand.ListEnviron("PATH="+test.path), test.file)
		if test.wantErr != "" {
			qt.Assert(t, qt.ErrorMatches(err, test.wantErr), qt.Commentf("file: %q", test.file))
		} else {
			qt.Assert(t, qt.IsNil(err))
		}
		qt.Assert(t, qt.Equals(got, test.want))
	}
}

func TestStdIOReplace(t *testing.T) {
	t.Parallel()

	var first, second strings.Builder
	runner, err := interp.New(interp.StdIO(nil, &first, &first))
	qt.Assert(t, qt.IsNil(err))
	runner.Reset()
	ctx := runCtx(t)
	// Process substitutions and the end of a script which used exec
	// go back to the standard output given to [interp.StdIO].
	run := func(r *interp.Runner) {
		first.Reset()
		second.Reset()
		for _, src := range []string{"echo foo > >(cat); exec >/dev/null", "echo bar"} {
			qt.Assert(t, qt.IsNil(r.Run(ctx, parse(t, nil, src))))
			r.WaitBackground()
		}
	}

	replace := interp.StdIO(nil, &second, &second)
	for _, r := range []*interp.Runner{runner.Subshell(), runner} {
		qt.Assert(t, qt.IsNil(replace(r)))
		run(r)
		// TODO: the first should be empty, and the second should have the output.
		qt.Check(t, qt.Equals(first.String(), "foo\nbar\n"))
		qt.Check(t, qt.Equals(second.String(), ""))
	}

	// Resetting goes back to the initial state.
	runner.Reset()
	run(runner)
	qt.Check(t, qt.Equals(first.String(), "foo\nbar\n"))
}

func TestEnvTempDirReset(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	oldTempDir, tempDir := t.TempDir(), t.TempDir()
	runner, err := interp.New(interp.Env(expand.ListEnviron("TMPDIR="+oldTempDir)), interp.StdIO(nil, &out, &out))
	qt.Assert(t, qt.IsNil(err))
	runner.Reset()

	// A new environment applies once the runner is reset.
	qt.Assert(t, qt.IsNil(interp.Env(expand.ListEnviron("TMPDIR="+tempDir))(runner)))
	runner.Reset()
	qt.Assert(t, qt.IsNil(runner.Run(runCtx(t), parse(t, nil, "echo <(true)"))))
	runner.WaitBackground()
	// TODO: should be tempDir.
	qt.Assert(t, qt.Equals(filepath.Dir(out.String()), oldTempDir))
}
