# Interpreter handlers

The handler API has grown one piece at a time since v3.0.0, and it is the
part of the module which downstream sandboxes and embedders rely on most.
In v4, every handler takes its `HandlerContext` as a parameter, one chain
of exec middlewares sees functions and builtins as well as programs, and
standard input is one interface on every platform. The file handlers are
replaced altogether; see [Filesystems as io/fs](filesystems.md).

## Handler context as a parameter

**Today.** v3 hides the `HandlerContext` in the `context.Context`. A
handler fetches it via `HandlerCtx`, and a middleware changes it for the
next one via `WithHandlerContext`.

**Change.** Pass `HandlerContext` as an explicit parameter (#440), and
remove `HandlerCtx` and `WithHandlerContext`. Keep the operation parameters
separate from the interpreter state, so signatures look like
`func(ctx context.Context, hc HandlerContext, args []string) error`.

## One exec middleware chain

**Today.** v3 has `CallHandler`, which sees every command and may rewrite
its arguments, and `ExecHandlers`, a chain of middlewares which only sees
external programs. Now that middlewares can call `next` with changed
arguments, the only thing `CallHandler` adds is seeing builtins and
functions.

**Change.** Join them into one chain, removing `CallHandler` and the
deprecated non-middleware `ExecHandler`, so that the exec middlewares see
functions and builtins too. As a draft:

```go
// CommandKind is what the name of a simple command resolved to.
// The zero value is used when a handler is not running a command.
type CommandKind uint8

const (
	CommandFunction CommandKind = iota + 1
	CommandBuiltin
	CommandProgram // neither of the above; looked up when it runs
)

type HandlerContext struct {
	// Command is what args[0] resolved to, and what the last exec
	// handler runs args as. It is only set for exec handlers.
	Command CommandKind
	// The other fields remain as in v3, apart from Stdin,
	// described below, and a new FS for the filesystem.
}

// LookupCommand reports what name resolves to:
// a function, else an enabled builtin, else a program.
func (hc HandlerContext) LookupCommand(name string) CommandKind

type ExecHandlerFunc func(
	ctx context.Context, hc HandlerContext, args []string,
) error

type ExecMiddleware func(next ExecHandlerFunc) ExecHandlerFunc
```

A middleware which denies one external program and lets the shell carry
on. In v3:

```go
func denyCurl(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		if args[0] == "curl" {
			hc := interp.HandlerCtx(ctx)
			fmt.Fprintln(hc.Stderr, "curl: not allowed")
			return interp.ExitStatus(126)
		}
		return next(ctx, args)
	}
}
```

In v4:

```go
func denyCurl(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(
		ctx context.Context, hc interp.HandlerContext, args []string,
	) error {
		// Without the kind, a function named curl would be denied too.
		if hc.Command == interp.CommandProgram && args[0] == "curl" {
			fmt.Fprintln(hc.Stderr, "curl: not allowed")
			return interp.Status(126)
		}
		return next(ctx, hc, args)
	}
}
```

`Status` [fails the command](runner.md#exit-status-and-errors) with that
status.

### What goes through the chain

What each handler is given for a command, where `prog` is an external
program and `f` a function:

| Script | v3 `CallHandler` | v3 exec handlers | v4 chain |
| --- | --- | --- | --- |
| `prog` | `prog` | `prog` | `prog` as a program |
| `f` | `f` | nothing | `f` as a function |
| `cd .` | `cd .` | nothing | `cd .` as a builtin |
| `command prog` | `command prog` | `prog` | `command prog` as a builtin, then `prog` as a program |
| `builtin echo hi` | `builtin echo hi` | nothing | `builtin echo hi` as a builtin, then `echo hi` as a builtin |
| `exec prog` | `exec prog` | `prog` | `exec prog` as a builtin, then `prog` as a program |
| `declare a=(1 2)` | nothing | nothing | nothing |
| `\export foo=bar` | `export foo=bar` | nothing | `export foo=bar` as a builtin |

- **The command kind.** `HandlerContext.Command` reports what the command
  resolved to. Without it, a middleware which handles every command
  without calling `next` would start blocking functions and builtins.
  Downstream sandboxes do exactly that to deny external programs.
- **`command`, `builtin`, and `exec`** go through the chain as the builtins
  they are. The command they run goes through it again, with the kind
  each allows: a builtin or program for `command`, a builtin for `builtin`,
  and a program for `exec`. Otherwise `command curl` would get past a
  middleware which denies programs, and the `echo` of `builtin echo`
  would stay hidden, as it is from a v3 exec handler. A log of commands
  then has two entries where `set -x` prints one.
- **Declarations are not in the chain.** `declare`, `export`, `local`,
  `readonly`, `typeset`, and `let` parsed as such are run by the interpreter
  like an assignment or `[[ ]]`, since `declare a=(1 2)` cannot be passed
  as strings. Only the forms which Bash resolves at run time reach the
  chain, as builtins, such as `\export foo=bar` and `$x foo=bar` (#743).

### What a middleware can do

- **Change the command.** A middleware changes what `next` sees by editing
  its copy of the `HandlerContext`, which replaces `WithHandlerContext`.
  One which changes the command name sets the kind too: from
  `LookupCommand`, or to `CommandProgram` to skip functions and builtins.
- **Change the shell's state**, by calling `next` with a builtin, as
  `HandlerContext` stays read-only. A `z` command, which jumps to a
  remembered directory, does so with `cd` and the directory it chose,
  which is what `HandlerContext.Builtin` is used for downstream in v3.
  Wrapping or policing `cd` and `export` works this way.
  Replacing them from scratch is not a goal, and #93 only asks for
  coreutils, which hold no shell state.
- **Call `next` more than once**, one call after another on the handler's
  goroutine, as `xargs` does in the turtle coreutils, which are written in
  Go; see [The dependency on fsx](filesystems.md#the-dependency-on-fsx).
- **Override a builtin, or provide a command** like `cp` (#93). The set of
  builtins stays fixed, though: `type`, `command -v`, and `builtin` do not
  know about either, so `command -v jq` fails where a middleware provides
  `jq`, unless it answers for those builtins itself. The same gap is what
  stood in the way of replacing or adding builtins in #93. Builtins which
  need the caller's help, like `history`
  (#1401), `fc`, `bind`, and `complete`, already resolve as builtins which
  fail as unsupported. A middleware matching the name provides them, so
  they need no handler of their own.
- **Fail the command, or stop the shell.** A handler's error is not fatal:
  it is printed to standard error, the command fails with status 1, and
  the shell carries on. A handler chooses another status or stops the
  shell via `ExitError`, which is not printed, as such a handler writes its
  own messages; see
  [Exit status and errors](runner.md#exit-status-and-errors). Context
  cancellation remains fatal. Downstream deny lists return a plain error
  to halt the script in v3, and must return `Fatal` to keep doing so.

### The last exec handler

- **It runs all three kinds**: functions and builtins as well as external
  programs. Calling `next` then works for all three, and
  `HandlerContext.Builtin` is removed.
- **It never resolves the name again.** It runs its arguments as the kind
  in the `HandlerContext` it is given. A kind which the name does not
  match fails, like `builtin ls` does, and so does the zero kind.
- **`DefaultExecHandler` is removed**, as `next` reaches the last exec
  handler, and a standalone function cannot run functions nor builtins.
  Its kill timeout becomes a `Runner` option, whose zero value is the
  default of two seconds. A caller can then only change how programs are
  started by replacing the last exec handler whole, and with it the
  handling of `ENOEXEC`. A downstream user replaces it in v3 only to start
  programs in their own session and kill the process group.
- **`ENOEXEC`.** A script which the kernel refuses is run in a new shell
  which keeps the exec chain and filesystem of its `Runner`, so that it
  cannot escape a sandbox.
- **Inherited streams are closed**, as in v3 since #1142. Once a program
  has started, the shell closes its own copies of the pipe ends and
  redirected files which the program inherited. A reader then sees EOF,
  and a writer `SIGPIPE`, when the other side of a pipeline stops early. A
  middleware which writes to a stream after calling `next` must pass `next`
  a stream wrapping it.

**Rejected.**

- Resolving the name again in the last exec handler. `xargs exit` would
  exit the shell, and a command which a sandbox let through as a builtin
  would run as a program once a later middleware renamed it.
- Removing `command`, `builtin`, and `exec` from the arguments before the
  chain, as middlewares could no longer see or deny `exec` itself.
- A table of builtins which the caller can add to, as it is a second way
  to extend the shell next to middlewares.

## Standard input

**Today.** v3 turns standard input into an `*os.File` wherever it can, but
exposes it to handlers as an `io.Reader`, and has a separate reader type on
js/wasm. A file is wanted for three reasons:

- a program inherits it, rather than having a goroutine copy input which
  it may never read;
- `SetReadDeadline` cancels a blocked `read`;
- `Fd` serves `read -s` and `test -t`.

**Change.** `HandlerContext.Stdin` becomes one interface on every platform,
as a draft:

```go
// Input is the standard input of the shell or of a command.
// On platforms with processes it is always an [*os.File],
// so that a program can inherit it.
type Input interface {
	io.Reader
	// SetReadDeadline works like [os.File.SetReadDeadline],
	// including for a Read which is already blocked.
	SetReadDeadline(t time.Time) error
}
```

- **A custom exec handler loses nothing**, as `os/exec` finds the
  `*os.File` by type assertion, and so does a terminal check via `Fd`.
- **The `Stdin` option** stays an `io.Reader`. An `*os.File` is used as-is,
  and so is any other `Input` on a platform without processes. Any other
  reader is copied through a pipe.
- **Where `os.Pipe` does not exist**, the pipe is one of our own; see
  [Platforms without processes](platforms.md#platforms-without-processes).

**Rejected.**

- A field of type `*os.File` under a build tag, which would be two APIs.
- An `io.Reader`, which makes every handler which reads it assert a type
  to be cancellable.

## Open questions

- **[What a middleware can do](#what-a-middleware-can-do):** whether a
  lookup hook is worth adding, so that `type` and `command -v` know about
  the commands which a middleware provides.
- **[One exec middleware chain](#one-exec-middleware-chain):** what becomes
  of `IsBuiltin` next to `LookupCommand`. It could take a dialect, come
  with an iterator like the keywords in [Dialects](packages.md#dialects),
  or move to `syntax`, as a tool which only parses must import `interp` to
  call it.
- **[The last exec handler](#the-last-exec-handler):** whether an option to
  adjust the `*exec.Cmd` before it starts is enough for callers who change
  how programs are started.
