// Copyright (c) 2019, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

//go:build unix

package interp_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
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
			go func() {
				// To mimic [os/exec.Cmd.Start], use a goroutine.
				if err := r.Run(context.Background(), file); err != nil {
					t.Error(err)
				}
			}()

			got, err := bufio.NewReader(primary).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("\nwant: %q\ngot:  %q", test.want, got)
			}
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

			cmd := exec.Command(os.Getenv("GOSH_PROG"),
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
	holder := exec.Command("cat")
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
	var buf bytes.Buffer
	r, err := interp.New(interp.StdIO(nil, &buf, &buf))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background(), parse(t, nil, path)); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "foo\n" {
		t.Fatalf("want %q, got %q", "foo\n", got)
	}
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

type readyBuffer struct {
	buf       bytes.Buffer
	seenReady sync.WaitGroup
}

func (b *readyBuffer) Write(p []byte) (n int, err error) {
	if string(p) == "ready\n" {
		b.seenReady.Done()
		return len(p), nil
	}
	return b.buf.Write(p)
}

func TestKillTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("sleeps and timeouts are slow")
	}
	t.Parallel()

	tests := []struct {
		src         string
		want        string
		killTimeout time.Duration
		forcedKill  bool
	}{
		// killed immediately
		{
			`sh -c "trap 'echo trapped; exit 0' INT; echo ready; for i in \$(seq 1 100); do sleep 0.01; done"`,
			"",
			-1,
			true,
		},
		// interrupted first, and stops itself in time
		{
			`sh -c "trap 'echo trapped; exit 0' INT; echo ready; for i in \$(seq 1 100); do sleep 0.01; done"`,
			"trapped\n",
			time.Second,
			false,
		},
		// interrupted first, but does not stop itself in time
		{
			`sh -c "trap 'echo trapped; for i in \$(seq 1 100); do sleep 0.01; done' INT; echo ready; for i in \$(seq 1 100); do sleep 0.01; done"`,
			"trapped\n",
			20 * time.Millisecond,
			true,
		},
	}

	for _, test := range tests {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			file := parse(t, nil, test.src)
			attempt := 0
			for {
				var rbuf readyBuffer
				rbuf.seenReady.Add(1)
				ctx, cancel := context.WithCancel(t.Context())
				r, err := interp.New(
					interp.StdIO(nil, &rbuf, &rbuf),
					interp.ExecHandler(interp.DefaultExecHandler(test.killTimeout)),
				)
				if err != nil {
					t.Fatal(err)
				}
				go func() {
					rbuf.seenReady.Wait()
					cancel()
				}()
				err = r.Run(ctx, file)
				if test.forcedKill {
					if _, ok := errors.AsType[interp.ExitStatus](err); ok || err == nil {
						t.Error("command was not force-killed")
					}
				} else {
					if err != nil && err != context.Canceled && err != context.DeadlineExceeded {
						t.Errorf("execution errored: %v", err)
					}
				}
				got := rbuf.buf.String()
				if got != test.want {
					if attempt < 3 && got == "" && test.killTimeout > 0 {
						attempt++
						test.killTimeout *= 2
						continue
					}
					t.Fatalf("want:\n%s\ngot:\n%s", test.want, got)
				}
				break
			}
		})
	}
}

func TestKillSignal(t *testing.T) {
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

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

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
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil {
				t.Fatal(err)
			}

			proc, err := os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Signal(test.signal); err != nil {
				t.Fatal(err)
			}
			if got := <-errch; got != test.want {
				t.Fatalf("want error %v, got %v. stderr: %s", test.want, got, stderr)
			}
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
			// Make the linter happy, even though we deliberately wait for the timeout.
			defer cancel()

			stdinRead, stdinWrite, err := os.Pipe()
			if err != nil {
				t.Fatalf("Error calling os.Pipe: %v", err)
			}
			defer func() {
				stdinWrite.Close()
				stdinRead.Close()
			}()
			r, err := interp.New(interp.StdIO(stdinRead, nil, nil))
			qt.Assert(t, qt.IsNil(err))
			now := time.Now()
			errChan := make(chan error)
			go func() {
				errChan <- r.Run(ctx, file)
			}()

			timeout := 500 * time.Millisecond
			select {
			case err := <-errChan:
				if err == nil || err.Error() != "exit status 1" || ctx.Err() != context.DeadlineExceeded {
					t.Fatalf("'read x' did not timeout correctly; err: %v, ctx.Err(): %v; dur: %v",
						err, ctx.Err(), time.Since(now))
				}
			case <-time.After(timeout):
				t.Fatalf("program was not killed in %s", timeout)
			}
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
