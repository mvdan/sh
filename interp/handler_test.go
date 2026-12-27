// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

func TestWithHandlerContext(t *testing.T) {
	t.Parallel()
	// Without a Runner, such as when testing a handler directly.
	stdin := strings.NewReader("in")
	want := interp.HandlerContext{
		Dir:            "/some/dir",
		Stdin:          stdin,
		LastExitStatus: 42,
	}
	got := interp.HandlerCtx(interp.WithHandlerContext(t.Context(), want))
	qt.Assert(t, qt.Equals(got.Dir, want.Dir))
	qt.Assert(t, qt.IsTrue(got.Stdin == stdin))
	qt.Assert(t, qt.Equals(got.LastExitStatus, want.LastExitStatus))

	qt.Assert(t, qt.PanicMatches(func() { interp.HandlerCtx(t.Context()) },
		"interp.HandlerCtx: no HandlerContext in ctx"))
}

func TestHandlerContextEnvEach(t *testing.T) {
	t.Parallel()
	middleware := func(interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			hc := interp.HandlerCtx(ctx)
			// Both the parent environment and the shell hold variables.
			for range hc.Env.Each {
				fmt.Fprintln(hc.Stdout, "variable")
				break
			}
			return nil
		}
	}
	got := runOutput(t, parse(t, nil, "prog"),
		interp.Env(expand.ListEnviron("foo=bar")), interp.ExecHandlers(middleware))
	qt.Assert(t, qt.Equals(got, "variable\n"))
}

// execCaptureStdout runs the next handler with its standard output captured,
// then prints it quoted.
func execCaptureStdout(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		hc := interp.HandlerCtx(ctx)
		orig := hc.Stdout
		var buf bytes.Buffer
		hc.Stdout = &buf
		err := next(interp.WithHandlerContext(ctx, hc), args)
		fmt.Fprintf(orig, "captured: %q\n", buf.String())
		return err
	}
}

// execFreshContext runs the next handler with a [interp.HandlerContext]
// built from scratch, which still carries the Runner's internal state.
func execFreshContext(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		hc := interp.HandlerCtx(ctx)
		return next(interp.WithHandlerContext(ctx, interp.HandlerContext{
			Env:    hc.Env,
			Dir:    hc.Dir,
			Stdout: hc.Stdout,
			Stderr: hc.Stderr,
		}), args)
	}
}

// execPrintStatusPos prints the last exit status and the position
// which the handler sees, replacing the default handler.
func execPrintStatusPos(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		hc := interp.HandlerCtx(ctx)
		fmt.Fprintf(hc.Stdout, "%d %d:%d\n", hc.LastExitStatus, hc.Pos.Line(), hc.Pos.Col())
		return nil
	}
}

func blocklistOneExec(name string) func(interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			if args[0] == name {
				return fmt.Errorf("%s: blocklisted program", name)
			}
			return next(ctx, args)
		}
	}
}

func blocklistAllExec(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		return fmt.Errorf("blocklisted: %s", args[0])
	}
}

func blocklistNondevOpen(ctx context.Context, path string, flags int, mode os.FileMode) (io.ReadWriteCloser, error) {
	if path != "/dev/null" {
		return nil, fmt.Errorf("non-dev: %s", path)
	}

	return interp.DefaultOpenHandler()(ctx, path, flags, mode)
}

func mockFileOpen(ctx context.Context, path string, flags int, mode os.FileMode) (io.ReadWriteCloser, error) {
	return rwc{Reader: strings.NewReader("body of " + path), Closer: io.NopCloser(nil)}, nil
}

// virtualProcSubst implements process substitutions entirely in memory
// via [io.Pipe]; the fake paths never exist in the real filesystem.
func virtualProcSubst(ctx context.Context, op syntax.ProcOperator) (*interp.ProcSubstFile, error) {
	pr, pw := io.Pipe()
	var subshell, consumer io.ReadWriteCloser
	switch op {
	case syntax.CmdIn: // the subshell writes, the consumer reads
		subshell, consumer = rwc{Writer: pw, Closer: pw}, rwc{Reader: pr, Closer: pr}
	case syntax.CmdOut: // the subshell reads, the consumer writes
		subshell, consumer = rwc{Reader: pr, Closer: pr}, rwc{Writer: pw, Closer: pw}
	default:
		return nil, fmt.Errorf("unexpected process substitution operator: %v", op)
	}
	return &interp.ProcSubstFile{
		Path:         fmt.Sprintf("virtual-procsubst-%d", virtualProcSubstCounter.Add(1)),
		OpenSubshell: func(ctx context.Context) (io.ReadWriteCloser, error) { return subshell, nil },
		OpenConsumer: func(ctx context.Context, flag int) (io.ReadWriteCloser, error) { return consumer, nil },
	}, nil
}

var virtualProcSubstCounter atomic.Int64

// rwc composes one-directional streams into an [io.ReadWriteCloser];
// the interpreter never uses the direction left nil.
type rwc struct {
	io.Reader
	io.Writer
	io.Closer
}

func blocklistGlob(ctx context.Context, path string) ([]fs.FileInfo, error) {
	return nil, fmt.Errorf("blocklisted: glob")
}

func blocklistWriteAccess(ctx context.Context, path string, mode interp.AccessMode) error {
	if mode == interp.AccessWrite {
		return fmt.Errorf("blocklisted: write access")
	}
	return interp.DefaultAccessHandler()(ctx, path, mode)
}

// virtualDirStat and virtualDirAccess pretend that a "vdir" directory
// exists, as a minimal virtual filesystem; see issue #1318.
func virtualDirStat(ctx context.Context, path string, followSymlinks bool) (fs.FileInfo, error) {
	if filepath.Base(path) == "vdir" {
		return fstest.MapFS{"vdir": &fstest.MapFile{Mode: fs.ModeDir | 0o755}}.Stat("vdir")
	}
	return interp.DefaultStatHandler()(ctx, path, followSymlinks)
}

func virtualDirAccess(ctx context.Context, path string, mode interp.AccessMode) error {
	if filepath.Base(path) == "vdir" {
		return nil
	}
	return interp.DefaultAccessHandler()(ctx, path, mode)
}

// virtualUnixFS is a virtual filesystem with Unix paths, such as a remote
// Linux machine, which must resolve as such on every OS; see issue #1433.
var virtualUnixFS = fstest.MapFS{
	"tmp/file":       {},
	"etc/hosts":      {},
	"usr/bin/prog":   {Mode: 0o755},
	"usr/bin/noexec": {Mode: 0o644},
	"usr/bin/script": {Data: []byte("echo sourced")},
}

func virtualUnixName(path string) (string, error) {
	if path == "/" {
		return ".", nil
	}
	if !strings.HasPrefix(path, "/") {
		return "", &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return path[1:], nil
}

func virtualUnixStat(ctx context.Context, path string, followSymlinks bool) (fs.FileInfo, error) {
	name, err := virtualUnixName(path)
	if err != nil {
		return nil, err
	}
	return fs.Stat(virtualUnixFS, name)
}

func virtualUnixOpen(ctx context.Context, path string, flags int, mode os.FileMode) (io.ReadWriteCloser, error) {
	name, err := virtualUnixName(path)
	if err != nil {
		return nil, err
	}
	f, err := virtualUnixFS.Open(name)
	if err != nil {
		return nil, err
	}
	return rwc{Reader: f, Closer: f}, nil
}

func virtualUnixAccess(ctx context.Context, path string, mode interp.AccessMode) error {
	_, err := virtualUnixStat(ctx, path, true)
	return err
}

func virtualUnixReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	name, err := virtualUnixName(path)
	if err != nil {
		return nil, err
	}
	return fs.ReadDir(virtualUnixFS, name)
}

// virtualUnixDir sets Runner.Dir directly, as interp.Dir would resolve "/"
// as an OS path and stat it.
func virtualUnixDir(r *interp.Runner) error {
	r.Dir = "/"
	return nil
}

func execPrint(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		hc := interp.HandlerCtx(ctx)
		fmt.Fprintf(hc.Stdout, "would run: %s\n", args)
		return nil
	}
}

// execReturn returns an exec handler which only returns err.
func execReturn(err error) func(interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error { return err }
	}
}

var (
	errCustomExitStatus5 = fmt.Errorf("custom error: %w", interp.ExitStatus(5))
	errCustomFatal       = errors.New("custom fatal")
)

func execDotRunnerBuiltin(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		if name, ok := strings.CutPrefix(args[0], "."); ok {
			hc := interp.HandlerCtx(ctx)
			args[0] = name
			err := hc.Builtin(ctx, args)
			fmt.Fprintf(hc.Stdout, "ran builtin: %s\n", args)
			return err
		}
		return next(ctx, args)
	}
}

// execPrintWouldExec adds an exec handler which errors if the runner is
// exiting, as it is when the exec builtin replaces the shell.
func execPrintWouldExec(r *interp.Runner) error {
	return interp.ExecHandlers(func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			if r.Exited() {
				return fmt.Errorf("would exec via builtin: %s", args)
			}
			return nil
		}
	})(r)
}

func execHandlers(list ...func(interp.ExecHandlerFunc) interp.ExecHandlerFunc) []interp.RunnerOption {
	return opts(interp.ExecHandlers(list...))
}

// modCases stays separate from TestRunnerOpts as it exercises the handlers,
// which requires the default handlers as a base rather than testExecHandler.
var modCases = []struct {
	name      string
	opts      []interp.RunnerOption
	src, want string
}{
	{
		"ExecBlocklistOne", execHandlers(blocklistOneExec("sleep")),
		"echo foo; sleep 1", "foo\nsleep: blocklisted program",
	},
	{
		// testExecHandler provides sed.
		"ExecBlocklistOneSubshell", execHandlers(blocklistOneExec("faa"), testExecHandler),
		"a=$(echo foo | sed 's/o/a/g'); echo $a; $a args", "faa\nfaa: blocklisted program",
	},
	{
		"ExecBlocklistAllSubshell", execHandlers(blocklistAllExec),
		"(malicious)", "blocklisted: malicious",
	},
	{
		"ExecPipe", execHandlers(blocklistAllExec),
		"malicious | echo foo", "foo\nblocklisted: malicious",
	},
	{
		"ExecPipeFail", execHandlers(blocklistAllExec),
		"set -o pipefail; malicious | echo foo", "foo\nblocklisted: malicious",
	},
	{"ExecCmdSubst", execHandlers(blocklistAllExec), "a=$(malicious)", "blocklisted: malicious"},
	{
		// Note that "wait" with no arguments always succeeds.
		"ExecBackground", execHandlers(blocklistAllExec),
		"{ malicious; true; } & { malicious; true; } & wait", "",
	},
	{
		"ExecCaptureStdout", execHandlers(execCaptureStdout),
		"GOSH_CMD=print_ok $GOSH_PROG; echo builtin", "captured: \"exec ok\\n\"\nbuiltin\n",
	},
	{
		"ExecFreshContext", execHandlers(execFreshContext),
		"GOSH_CMD=print_ok $GOSH_PROG", "exec ok\n",
	},
	{
		"ExecStatusPos", execHandlers(execPrintStatusPos),
		"false\n  foo; (exit 3); foo", "1 2:3\n3 2:18\n",
	},
	{
		"ExecPrintWouldExec", opts(execPrintWouldExec),
		"exec /bin/sh", "would exec via builtin: [/bin/sh]",
	},
	{
		"ExecPrintAndBlocklist", execHandlers(execPrint, blocklistOneExec("foo")),
		"foo", "would run: [foo]\n",
	},
	{
		"ExecPrintAndBlocklistSeparate", opts(interp.ExecHandlers(execPrint), interp.ExecHandlers(blocklistOneExec("foo"))),
		"foo", "would run: [foo]\n",
	},
	{
		"ExecBlocklistAndPrint", execHandlers(blocklistOneExec("foo"), execPrint),
		"foo", "foo: blocklisted program",
	},
	{"ExecExitStatus5", execHandlers(execReturn(interp.ExitStatus(5))), "foo", "exit status 5"},
	{
		"ExecCustomError", execHandlers(execReturn(errors.New("custom error"))),
		"foo", "custom error",
	},
	{
		"ExecCustomErrorContinuation", execHandlers(execReturn(errors.New("custom error"))),
		"foo; echo next", "custom error",
	},
	{
		"ExecCustomExitStatus5", execHandlers(execReturn(errCustomExitStatus5)),
		"foo", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Continuation", execHandlers(execReturn(errCustomExitStatus5)),
		"foo; echo next", "next\n",
	},
	{
		"ExecCustomExitStatus5Pipefail", execHandlers(execReturn(errCustomExitStatus5)),
		"set -o pipefail; foo | true", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5ErrExit", execHandlers(execReturn(errCustomExitStatus5)),
		"set -o errexit; foo", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Exec", execHandlers(execReturn(errCustomExitStatus5)),
		"exec foo; echo never-run", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Negated", execHandlers(execReturn(errCustomExitStatus5)),
		"! foo; echo custom-error-wiped; exit 1", "custom-error-wiped\nexit status 1",
	},
	{
		"ExecCustomExitStatus5CmdSubst", execHandlers(execReturn(errCustomExitStatus5)),
		"x=$(foo)", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Subshell", execHandlers(execReturn(errCustomExitStatus5)),
		"(foo)", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Wait", execHandlers(execReturn(errCustomExitStatus5)),
		"foo & bg=$!; wait $bg", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Exit", execHandlers(execReturn(errCustomExitStatus5)),
		"foo; exit", "custom error: exit status 5",
	},
	{
		"ExecCustomExitStatus5Source", execHandlers(execReturn(errCustomExitStatus5)),
		"echo 'foo' >a; source ./a", "custom error: exit status 5",
	},
	{
		"ExecExit3Trap", execHandlers(execReturn(interp.Exit(3))),
		"trap 'echo bye' EXIT; foo; echo next", "bye\nexit status 3",
	},
	{
		"ExecExit3Function", execHandlers(execReturn(interp.Exit(3))),
		"f() { foo; echo in-f; }; f; echo next", "exit status 3",
	},
	{
		"ExecExit3CmdSubst", execHandlers(execReturn(interp.Exit(3))),
		"echo $(foo)x; echo next", "x\nnext\n",
	},
	{"ExecExit3Subshell", execHandlers(execReturn(interp.Exit(3))), "(foo); echo $?", "3\n"},
	{
		"ExecFatal3Trap", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"trap 'echo bye' EXIT; foo; echo next", "bye\ncustom fatal",
	},
	{
		"ExecFatal3Wrapped", execHandlers(execReturn(fmt.Errorf("wrapped: %w", interp.Fatal(3, errCustomFatal)))),
		"foo; echo next", "wrapped: custom fatal",
	},
	{
		"ExecFatal3Subshell", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"(foo); echo next", "custom fatal",
	},
	{
		"ExecFatal3SubshellOr", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"(foo) || echo next", "custom fatal",
	},
	{
		"ExecFatal3PipeLast", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"true | foo; echo next", "custom fatal",
	},
	{
		"ExecFatal3CmdSubst", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"echo $(foo)x; echo next", "custom fatal",
	},
	{
		"ExecFatal3CmdSubstAssign", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"x=$(foo); echo next", "custom fatal",
	},
	{
		"ExecFatal3CmdSubstArithm", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"((x = $(foo))); echo next", "custom fatal",
	},
	{
		"ExecFatal3CmdSubstTrap", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"trap 'echo bye $?' EXIT; echo $(foo); echo next", "bye 3\ncustom fatal",
	},
	{
		"ExecFatal3Background", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"foo & wait; echo next", "next\n",
	},
	{
		"ExecFatal3BackgroundWait", execHandlers(execReturn(interp.Fatal(3, errCustomFatal))),
		"foo & wait $!; echo next", "custom fatal",
	},
	{
		"ExecCustomErrorSubshell", execHandlers(execReturn(errors.New("custom error"))),
		"(foo); echo next", "custom error",
	},
	{
		"ExecDotRunnerBuiltin", execHandlers(execDotRunnerBuiltin, execReturn(interp.ExitStatus(5))),
		".true; foo; echo $?; .false",
		"ran builtin: [true]\n5\nran builtin: [false]\nexit status 1",
	},
	{
		"ExecDotRunnerBuiltinExiting", execHandlers(execDotRunnerBuiltin, execReturn(interp.ExitStatus(5))),
		"echo before; .exit 0; echo after", "before\nran builtin: [exit 0]\n",
	},
	{
		"NonExecBuiltin", opts(interp.CallHandler(func(ctx context.Context, args []string) ([]string, error) {
			hc := interp.HandlerCtx(ctx)
			err := hc.Builtin(ctx, append([]string{"echo"}, args...))
			return nil, err
		})),
		"foo; bar", "HandlerContext.Builtin can only be called via an ExecHandlerFunc",
	},
	{
		"OpenForbidNonDev", opts(interp.OpenHandler(blocklistNondevOpen)),
		"echo foo >/dev/null; echo bar >/tmp/x", "non-dev: /tmp/x",
	},
	{
		"OpenForbidNonDevSubshell", opts(interp.OpenHandler(blocklistNondevOpen)),
		"(echo bar >/tmp/x); echo next", "non-dev: /tmp/x",
	},
	{
		"OpenForbidNonDevCmdSubst", opts(interp.OpenHandler(blocklistNondevOpen)),
		"echo $(</tmp/x); echo next", "non-dev: /tmp/x",
	},
	{
		"OpenMockFile", opts(interp.OpenHandler(mockFileOpen)),
		"echo $(<foo); echo $(< <(echo bar))", "body of foo\nbar\n",
	},
	{
		"CallReplaceWithBlank", opts(
			interp.OpenHandler(blocklistNondevOpen),
			interp.CallHandler(func(ctx context.Context, args []string) ([]string, error) {
				return []string{"echo", "blank"}, nil
			}),
		),
		"echo foo >/dev/null; { bar; } && baz", "blank\nblank\n",
	},
	{
		"CallDryRun", opts(interp.CallHandler(func(ctx context.Context, args []string) ([]string, error) {
			return append([]string{"echo", "run:"}, args...), nil
		})),
		"cd some-dir; cat foo; exit 1", "run: cd some-dir\nrun: cat foo\nrun: exit 1\n",
	},
	{
		"CallError", opts(interp.CallHandler(func(ctx context.Context, args []string) ([]string, error) {
			if args[0] == "echo" && len(args) > 2 {
				return nil, fmt.Errorf("refusing to run echo builtin with multiple args")
			}
			return args, nil
		})),
		"echo foo; echo foo bar", "foo\nrefusing to run echo builtin with multiple args",
	},
	{
		"CallErrorSubshell", opts(interp.CallHandler(func(ctx context.Context, args []string) ([]string, error) {
			if args[0] == "true" {
				return nil, fmt.Errorf("refusing to run true builtin")
			}
			return args, nil
		})),
		"(true); echo next", "refusing to run true builtin",
	},
	{"GlobForbid", opts(interp.ReadDirHandler(blocklistGlob)), "echo *", "blocklisted: glob\n"},
	{
		"GlobDeprecated", opts(interp.ReadDirHandler(interp.DefaultReadDirHandler())),
		">b; >a; echo *", "a b\n",
	},
	{
		"AccessForbidWrite", opts(interp.AccessHandler(blocklistWriteAccess)),
		">file; [ -w file ] && echo writable; [ -r file ] && echo readable", "readable\n",
	},
	{
		"AccessVirtualCd", opts(interp.StatHandler(virtualDirStat), interp.AccessHandler(virtualDirAccess)),
		"cd vdir && echo ok", "ok\n",
	},
	{
		// vdir has no owner. Stderr is discarded as -O and -G
		// are unsupported on some platforms.
		"StatVirtualOwner", opts(interp.StatHandler(virtualDirStat)),
		"{ [[ -O vdir ]] || echo notown; [[ -G vdir ]] || echo notgrp; } 2>/dev/null",
		"notown\nnotgrp\n",
	},
	{
		"VirtualUnixPaths", opts(
			interp.StatHandler(virtualUnixStat),
			interp.AccessHandler(virtualUnixAccess),
			interp.ReadDirHandler2(virtualUnixReadDir),
			virtualUnixDir,
		),
		`cd /tmp && echo "$PWD"; cd .. && echo "$PWD"; cd etc && echo "$PWD"
[ -f /etc/hosts ] && echo found; echo /etc/* *`,
		"/tmp\n/\n/etc\nfound\n/etc/hosts hosts\n",
	},
	{
		// $GOSH_PROG only exists in the OS filesystem.
		"VirtualUnixLookPath", opts(
			interp.StatHandler(virtualUnixStat),
			interp.OpenHandler(virtualUnixOpen),
			virtualUnixDir,
		),
		`PATH=/nonexistent:/usr/bin
command -v prog; type prog; type -P prog
command -v noexec || echo "noexec not found"
command -v "$GOSH_PROG" >/dev/null || echo "GOSH_PROG not found"
source script`,
		"/usr/bin/prog\nprog is /usr/bin/prog\n/usr/bin/prog\nnoexec not found\nGOSH_PROG not found\nsourced\n",
	},
	{
		"ProcSubstVirtualIn", opts(interp.ProcSubstHandler(virtualProcSubst)),
		`read -r line < <(echo bar); echo "$line"`, "bar\n",
	},
	{
		"ProcSubstVirtualOut", opts(interp.ProcSubstHandler(virtualProcSubst)),
		`echo hi > >(read -r line; echo "got $line"); wait`, "got hi\n",
	},
}

func TestRunnerHandlers(t *testing.T) {
	t.Parallel()

	p := syntax.NewParser()
	for _, tc := range modCases {
		t.Run(tc.name, func(t *testing.T) {
			skipIfUnsupported(t, tc.src)
			file := parse(t, p, tc.src)
			t.Parallel()
			qt.Assert(t, qt.Equals(runOutput(t, file, tc.opts...), tc.want))
		})
	}
}

func TestExecHandlersAppend(t *testing.T) {
	t.Parallel()

	var calls []string
	record := func(name string) interp.RunnerOption {
		return interp.ExecHandlers(func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
			return func(ctx context.Context, args []string) error {
				calls = append(calls, name)
				if name == "last" {
					return nil // replace the default handler
				}
				return next(ctx, args)
			}
		})
	}
	file := parse(t, nil, "no-such-command")
	tests := []struct {
		name    string
		setup   func(r *interp.Runner) (*interp.Runner, error)
		want    []string
		wantErr string
	}{
		{
			name: "New",
			setup: func(r *interp.Runner) (*interp.Runner, error) {
				return r, record("last")(r)
			},
			want: []string{"first", "last"},
		},
		{
			name: "AfterReset",
			setup: func(r *interp.Runner) (*interp.Runner, error) {
				r.Reset()
				return r, record("last")(r)
			},
			want: []string{"first", "last"},
		},
		{
			name: "Subshell",
			setup: func(r *interp.Runner) (*interp.Runner, error) {
				r2 := r.Subshell()
				return r2, record("last")(r2)
			},
			want: []string{"first", "last"},
		},
		{
			name: "SubshellParent",
			setup: func(r *interp.Runner) (*interp.Runner, error) {
				return r, record("last")(r.Subshell())
			},
			want:    []string{"first"},
			wantErr: "exit status 127",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls = nil
			r, err := interp.New(record("first"))
			qt.Assert(t, qt.IsNil(err))
			r, err = test.setup(r)
			qt.Assert(t, qt.IsNil(err))
			err = r.Run(runCtx(t), file)
			if test.wantErr != "" {
				qt.Assert(t, qt.ErrorMatches(err, test.wantErr))
			} else {
				qt.Assert(t, qt.IsNil(err))
			}
			qt.Assert(t, qt.DeepEquals(calls, test.want))
		})
	}
}

func TestExecHandler(t *testing.T) {
	t.Parallel()

	h := execPrint(nil)
	got := runOutput(t, parse(t, nil, "foo bar"), interp.ExecHandler(h))
	qt.Assert(t, qt.Equals(got, "would run: [foo bar]\n"))

	// It cannot be mixed with ExecHandlers, in either order.
	const mixed = "interp.ExecHandler should be replaced with interp.ExecHandlers, not mixed"
	qt.Assert(t, qt.PanicMatches(func() {
		interp.New(interp.ExecHandlers(execCaptureStdout), interp.ExecHandler(h))
	}, mixed))
	qt.Assert(t, qt.PanicMatches(func() {
		interp.New(interp.ExecHandler(h), interp.ExecHandlers(execCaptureStdout))
	}, mixed))
}

func TestExitError(t *testing.T) {
	t.Parallel()

	p := syntax.NewParser()
	run := func(t *testing.T, handlerErr error) (*interp.Runner, error) {
		file := parse(t, p, "foo; echo next")
		r, err := interp.New(interp.ExecHandlers(execReturn(handlerErr)))
		qt.Assert(t, qt.IsNil(err))
		return r, r.Run(t.Context(), file)
	}
	t.Run("Exit", func(t *testing.T) {
		r, err := run(t, interp.Exit(3))
		qt.Assert(t, qt.Equals(err, error(interp.ExitStatus(3))))
		qt.Assert(t, qt.IsTrue(r.Exited()))
	})
	t.Run("ExitZero", func(t *testing.T) {
		r, err := run(t, interp.Exit(0))
		qt.Assert(t, qt.IsNil(err))
		qt.Assert(t, qt.IsTrue(r.Exited()))
	})
	// A zero status means success, even when wrapped in an error.
	t.Run("ExitStatusZero", func(t *testing.T) {
		for _, handlerErr := range []error{
			interp.ExitStatus(0),
			fmt.Errorf("custom error: %w", interp.ExitStatus(0)),
		} {
			_, err := run(t, handlerErr)
			qt.Assert(t, qt.IsNil(err))
		}
	})
	t.Run("Fatal", func(t *testing.T) {
		r, err := run(t, interp.Fatal(3, errCustomFatal))
		qt.Assert(t, qt.ErrorIs(err, errCustomFatal))
		qt.Assert(t, qt.ErrorIs(err, interp.ExitStatus(3)))
		ee, ok := errors.AsType[*interp.ExitError](err)
		qt.Assert(t, qt.IsTrue(ok))
		qt.Assert(t, qt.Equals(ee.Status(), 3))
		qt.Assert(t, qt.IsTrue(r.Exited()))
	})
	t.Run("FatalNoErr", func(t *testing.T) {
		r, err := run(t, interp.Fatal(4, nil))
		qt.Assert(t, qt.ErrorMatches(err, "exit status 4"))
		qt.Assert(t, qt.ErrorIs(err, interp.ExitStatus(4)))
		qt.Assert(t, qt.IsTrue(r.Exited()))
	})
	t.Run("FatalZero", func(t *testing.T) {
		_, err := run(t, interp.Fatal(0, nil))
		qt.Assert(t, qt.ErrorIs(err, interp.ExitStatus(1)))
	})
	// Like the exit builtin, statuses wrap around modulo 256.
	t.Run("ExitWrap", func(t *testing.T) {
		r, err := run(t, interp.Exit(256))
		qt.Assert(t, qt.IsNil(err))
		qt.Assert(t, qt.IsTrue(r.Exited()))
		_, err = run(t, interp.Exit(-1))
		qt.Assert(t, qt.Equals(err, error(interp.ExitStatus(255))))
	})
	t.Run("FatalWrap", func(t *testing.T) {
		_, err := run(t, interp.Fatal(256, nil))
		qt.Assert(t, qt.ErrorIs(err, interp.ExitStatus(1)))
	})
}

// execStall returns an exec handler which blocks until the context is
// cancelled, closing started once it is called and setting finished once it
// is done, so that tests can tell whether a background job has been joined.
func execStall(started chan<- struct{}, finished *atomic.Bool) func(interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			close(started)
			<-ctx.Done()
			finished.Store(true)
			return nil
		}
	}
}

// TestWaitBackground checks that WaitBackground joins background jobs and
// process substitutions which outlive Run, wherever they were started.
func TestWaitBackground(t *testing.T) {
	t.Parallel()
	scripts := []string{
		"stall &",
		"(stall &)",
		"true | { stall & }",
		": < <(stall)",
	}
	for _, script := range scripts {
		t.Run(script, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			var finished atomic.Bool
			runner, err := interp.New(
				interp.ExecHandlers(execStall(started, &finished)),
				interp.ProcSubstHandler(virtualProcSubst),
			)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.IsNil(runner.Run(ctx, parse(t, nil, script))))

			// Run returned without waiting for the job,
			// which only finishes once the context is cancelled.
			<-started
			cancel()
			runner.WaitBackground()
			qt.Assert(t, qt.IsTrue(finished.Load()))
		})
	}
}

type ctxKey struct{}

// TestBackgroundContext checks that with BackgroundContext, jobs outlive the
// context given to Run, keeping its values, and that cancelling the given
// context stops them all, wherever they were started.
func TestBackgroundContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		script string
		reset  bool // call Reset once the line has ended
	}{
		{script: "stall &"},
		{script: "(stall &)"},
		{script: "x=$(stall &)"},
		{script: "true | { stall & }"},
		{script: "{ stall & } &"},
		{script: "{ { stall & } & } &"},
		{script: "{ (stall &); } &"},
		{script: "stall & disown"},
		{script: "stall &", reset: true},
		{script: "stall & wait"},
		{script: "stall & wait %1"},
		{script: "stall & wait $!"},
	}
	for _, test := range tests {
		name := test.script
		if test.reset {
			name += " then Reset"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			script := test.script
			jobsCtx, stopJobs := context.WithCancel(t.Context())
			defer stopJobs()
			started := make(chan struct{})
			var finished atomic.Bool
			var jobCtx context.Context // set before started is closed
			runner, err := interp.New(
				interp.ExecHandlers(func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
					return func(ctx context.Context, args []string) error {
						jobCtx = ctx
						return next(ctx, args)
					}
				}, execStall(started, &finished)),
				interp.BackgroundContext(jobsCtx),
			)
			qt.Assert(t, qt.IsNil(err))

			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "run"))
			if strings.Contains(script, "wait") {
				go func() {
					<-started
					cancel() // the line is interrupted
				}()
				// wait is interrupted rather than waiting for the job.
				err := runner.Run(ctx, parse(t, nil, script))
				qt.Assert(t, qt.ErrorIs(err, context.Canceled))
			} else {
				qt.Assert(t, qt.IsNil(runner.Run(ctx, parse(t, nil, script))))
				<-started
				cancel() // the line has ended
			}
			if test.reset {
				runner.Reset()
			}
			qt.Assert(t, qt.IsNil(jobCtx.Err()))
			qt.Assert(t, qt.Equals(jobCtx.Value(ctxKey{}), any("run")))

			stopJobs()
			runner.WaitBackground()
			qt.Assert(t, qt.IsTrue(finished.Load()))
		})
	}
}

// TestBackgroundContextKill checks that killing a job still stops the jobs it
// started, as with the context given to Run.
func TestBackgroundContextKill(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	var finished atomic.Bool
	runner, err := interp.New(
		interp.ExecHandlers(execStall(started, &finished)),
		interp.BackgroundContext(t.Context()),
	)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, "{ stall & wait; } &"))))
	<-started
	qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, "kill %1"))))
	runner.WaitBackground()
	qt.Assert(t, qt.IsTrue(finished.Load()))
}

// TestBackgroundContextHangup checks that the jobs stopped via
// BackgroundContext exit like Bash's jobs on SIGHUP.
func TestBackgroundContextHangup(t *testing.T) {
	t.Parallel()
	jobsCtx, stopJobs := context.WithCancel(t.Context())
	started := make(chan struct{})
	var finished atomic.Bool
	var out bytes.Buffer
	runner, err := interp.New(
		interp.ExecHandlers(execStall(started, &finished)),
		interp.BackgroundContext(jobsCtx),
		interp.StdIO(nil, &out, &out),
	)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, "stall &"))))
	<-started
	stopJobs()
	runner.WaitBackground()
	qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, "wait %1; echo $?"))))
	qt.Assert(t, qt.Equals(out.String(), "129\n"))
}

// TestBackgroundInheritedFiles checks that a background job keeps using the
// files opened by the redirections of its parents once they are done with them,
// including once Run returns, and that the files are closed once the job is done.
// The job does not keep open the files it replaced with others, which may be
// FIFOs whose readers would otherwise wait for the job to finish.
func TestBackgroundInheritedFiles(t *testing.T) {
	t.Parallel()
	scripts := []string{
		"{ late & } >out",
		"exec >out; late &",
		"(exec >out; late &)",
		"{ { late & } >out; } >other",
		"{ late >out & } >other",
		"exec >other; late >out &",
		"{ true < <(late >out); } >other",
	}
	for _, script := range scripts {
		t.Run(script, func(t *testing.T) {
			skipIfUnsupported(t, script)
			t.Parallel()
			started := make(chan struct{})
			proceed := make(chan struct{})
			late := func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
				return func(ctx context.Context, args []string) error {
					close(started)
					<-proceed
					_, err := io.WriteString(interp.HandlerCtx(ctx).Stdout, "late\n")
					return err
				}
			}
			dir := t.TempDir()
			var open atomic.Int64
			runner, err := interp.New(
				interp.Dir(dir),
				interp.ExecHandlers(late),
				interp.OpenHandler(countOpen(&open)),
			)
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.IsNil(runner.Run(t.Context(), parse(t, nil, script))))
			// Only the file which the job uses is left open.
			<-started
			qt.Assert(t, qt.Equals(open.Load(), int64(1)))
			// The job only writes once the shell is done with the file.
			close(proceed)
			runner.WaitBackground()
			qt.Assert(t, qt.Equals(open.Load(), int64(0)))
			out, err := os.ReadFile(filepath.Join(dir, "out"))
			qt.Assert(t, qt.IsNil(err))
			qt.Assert(t, qt.Equals(string(out), "late\n"))
		})
	}
}

// TestWaitBackgroundSubshell checks that the output of a background job has
// fully arrived once WaitBackground returns, that a copy made via Subshell
// waits for its own jobs rather than its parent's, and that a reset keeps
// waiting for the jobs started before it.
func TestWaitBackgroundSubshell(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	var finished atomic.Bool
	var out bytes.Buffer
	runner, err := interp.New(
		interp.ExecHandlers(execStall(started, &finished)),
		interp.StdIO(nil, &out, &out),
	)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(runner.Run(ctx, parse(t, nil, "stall &"))))
	<-started

	sub := runner.Subshell()
	qt.Assert(t, qt.IsNil(sub.Run(t.Context(), parse(t, nil, "(echo sub) &"))))
	sub.WaitBackground()
	qt.Assert(t, qt.Equals(out.String(), "sub\n"))

	runner.Reset()
	cancel()
	runner.WaitBackground()
	qt.Assert(t, qt.IsTrue(finished.Load()))
}
