# Platforms

What changes for scripts run by `interp` on Windows, and for hosts without
an operating system to start processes or hold files, such as a browser.
On Windows, paths get one spelling and variable names become
case-sensitive, which changes what existing scripts see. On js/wasm and
wasip1, an interactive shell works with nothing but what the host gives
it.

## Paths and variable names on Windows

### One path model

**Today.** `Dir`, `PWD`, tilde expansion, and glob results mix backslashes
and slashes. Some paths are split on backslashes, even though a backslash is
the shell's escape character. Globbing in `expand` uses OS-specific paths,
so a rooted pattern like `/foo/*` is treated as relative, and results use
backslashes.

**Change.** One kind of path across the module, like in busybox-w32:

- **Slashes separate**, after a volume prefix, as in `C:/foo` or
  `//srv/share`. On Unix these are the native paths.
- **Backslashes in a script are only escapes.**
- **Paths are converted at the OS boundary**, by the default
  [filesystem](filesystems.md#paths), which is given paths in this
  spelling like any other. `expand` and `interp` use the same model.
- **Glob results** are joined by slashes and spelled like the pattern,
  keeping their root or volume prefix.
- **Environment values imported from the OS stay as-is.**

Native Windows paths still reach the shell through variables: `TEMP` and
`USERPROFILE` from the OS, and values an embedder sets, such as a project
directory. So what a backslash means depends on where it comes from. Typed
in the script it is an escape, as it is the shell's escape character. Held
in a variable, as in `"$TEMP"/*.log`, it is a separator, as only the
script's own text undergoes quote removal, and a Windows file name cannot
contain one. For the latter, `IsAbs` accepts `C:\foo`, glob splits on the
backslash, and the OS conversion keeps it. Test these cases on Windows, so
that scripts never need to convert such values themselves.

This aligns with Git Bash and other MSYS2 shells, the shells Windows users
are most likely to compare against, with one exception. We spell paths as
`C:/foo` rather than `/c/foo`. Native programs accept the former as-is, so
there is no need for MSYS2's conversion of arguments which look like Unix
paths.

In the code:

- v3 already resolves paths this way for virtual filesystems on Windows
  (#1433), via `internal.Paths`, which `interp` and `expand` share. In v4
  its detection of such filesystems goes away and `Paths` becomes the whole
  model. `IsAbs` also accepts a volume prefix, and on Plan 9 a leading `#`.
- `shell.Glob` drops its `filepath.ToSlash` adapters, both on the paths
  given to its `fs.FS` and on its results.

### Case-sensitive variables

**Today.** v3 keeps the case of the names it takes from the OS, and matches
every variable name case-insensitively on Windows, so that
`for path in *` overwrites `PATH` (#772). No other shell on Windows does
that. They rename variables once, when taking them from the OS, and are
case-sensitive from then on.

**Change.** Variables are case-sensitive on Windows like on any other
platform, and `ListEnviron` upper-cases a fixed list of names there, such
as `Path` to `PATH`, along with `TEMP`, `TMP`, `COMSPEC`, and `SYSTEMROOT`.
Any other name keeps its case (#1232). Cygwin and MSYS2 do the same;
busybox-w32 upper-cases every name.

- **Names are not restored** when running a program. `os/exec` already
  drops entries which differ only in case, keeping the last.
- **A variable then has one name.** The interpreter's internal
  `namedVariable` and `normalize` go away, and `Variable` needs no `Name`
  field.

## Platforms without processes

**Today.** v3 supports js/wasm and wasip1. What a `Runner` does there with
an in-memory filesystem behind its file handlers, and no filesystem from
its host:

| | js/wasm and wasip1 |
| --- | --- |
| Redirecting output, globbing, `cd`, `source` | work |
| `$(cmd)`, subshells, background jobs, traps | work |
| Pipelines, here-documents, here-strings | work, through `io.Pipe` |
| `>/dev/null` | works, served from memory |
| Process substitution | fails, as there are no FIFOs |
| A program which is not found | status 127 |
| A program which is found but cannot start | halts `Run` on js/wasm; not tried on wasip1 |
| Cancelling a handler which watches its context | works |
| Cancelling a blocked `read` | works if the reader given as `Stdin` has read deadlines |
| The same with a pipe of the shell's own | never returns |
| `while true; do :; done` when a deadline passes | stops |
| The same loop when the host cancels its context | never stops on js/wasm; wasip1 has no such events |

CI tests both, js/wasm under Node and wasip1 under wazero, each with a
real filesystem. A host also has to read its input via `InteractiveSeq` in
a goroutine behind a pipe, as described in
[Parsing input as it arrives](line-parser.md#parsing-input-as-it-arrives).

**Change.** An interactive shell in a browser tab or a WASI runtime works
with no filesystem and no processes from its host, and CI proves it. Three
designs already serve it: a
[`LineParser`](line-parser.md#parsing-input-as-it-arrives) for a prompt
which never blocks, an [`FS`](filesystems.md#one-filesystem-value) whose
methods take a context and may wait on the event loop, and one
[exec chain](handlers.md#one-exec-middleware-chain) for commands written
in Go. The rest:

- **Pipes.** Where `os.Pipe` does not exist, the pipe is one of our own, in
  memory, with a bounded buffer and deadlines, which is what
  [`Input`](handlers.md#standard-input) needs. A blocked `read` can then
  be cancelled.
- **Programs** cannot be started there.
  [The last exec handler](handlers.md#the-last-exec-handler) fails one with
  status 126 or 127, like any other program which cannot be run, rather
  than halting `Run`.
- **Process substitution** is served from a pipe in memory by default, as
  nothing but the shell could open a FIFO there.
- **An in-memory filesystem** comes with the module; see
  [An in-memory filesystem](filesystems.md#an-in-memory-filesystem).
- **Defaults.** The default filesystem stays that of the OS, as Node and
  a WASI runtime with a directory preopened have one, so a host without
  one sets `FS`.
- **Cancellation.** The goroutines share one thread and nothing preempts
  them, so a loop which never blocks runs alone. v3 calls
  `runtime.Gosched()` every 256 commands, which lets a deadline pass. A
  cancel button's click, or a repaint of the output so far, needs more: a
  turn of the JavaScript event loop. On js/wasm, an option makes the
  interpreter wait for one between commands once it has run for 10ms.

  - **It is not the default.** A host may run a script inside a callback
    from JavaScript, to return its output when the call does. Waiting for
    the event loop there is a fatal deadlock, which is tested, and nothing
    tells the interpreter that it runs inside a callback.
  - **A timer is the wrong way to wait.** The share of a busy loop's time
    which each way of yielding every 10ms takes:

    | | Node 26 | Chromium 159 | Firefox 162 |
    | --- | --- | --- | --- |
    | `time.Sleep(time.Nanosecond)` | never yields | 9% | 28% |
    | `setTimeout(f, 0)` | 10% | 29% | 28% |
    | `setImmediate(f)` | 0.3% | | |
    | `MessageChannel` | 6%, and timers starve | 0.5% | 0.2% |

    So it uses `setImmediate` where that exists, and a `MessageChannel`
    elsewhere. Timers are also what a browser slows down in a tab which
    is not shown, which is not tested here.
- **Running the shell.** A host calls `Run` in a goroutine. Handlers and
  filesystems may block on a JavaScript promise, even inside a pipeline or
  `$(cmd)`, as a goroutine which blocks does not block the thread. The
  only rule is to never wait for the host inside a call from the host: a
  callback which JavaScript calls, or a function which a WASI reactor
  exports. There, a goroutine parked in one call carries on in the next,
  but a call which itself waits for the host is a fatal deadlock. So a
  reactor needs an exported function which runs the shell until it waits
  for the host.
- **Tests.** CI gets a js/wasm job on the stub filesystem which a browser
  gets, as Node's own hides failures there, as it did with `>/dev/null`.
  A small shell for the browser is kept as an example, built from the
  `LineParser`, the in-memory filesystem, and a command written in Go, and
  CI runs a session through it.
- **In v3 first.** Only `Input` needs a breaking change, so the pipes, the
  programs which fail, the process substitutions, and the option
  [land in v3](../plan-v4.md#changes-to-land-in-v3) too.

A terminal of its own, with line editing and job control, stays the
host's.

**Rejected.** A hook which runs between commands, for the host to return to
its event loop. Given the option, the interpreter does that by itself.

## Open questions

- **[Paths and variable names on Windows](#paths-and-variable-names-on-windows):**
  whether go-task accepts the path model and case-sensitive variables,
  which is
  [confirmed before the first alpha](../plan-v4.md#to-confirm-with-users-first).
- **[One path model](#one-path-model):** how `PATH` is searched on Windows.
  A colon cannot separate its elements, as `C:/foo` holds one. For a
  virtual filesystem with Unix paths, v3 splits on colons and checks the
  executable bits rather than `PATHEXT` (#1503), which relies on the
  detection that goes away.
- **[Platforms without processes](#platforms-without-processes):** whether
  a host can declare its input a terminal, for `test -t` and `read -s`.
- **[Platforms without processes](#platforms-without-processes):** the
  name of the option which waits for the event loop, and whether v4 turns
  it on by default, leaving the option to hosts which run a script inside
  a callback.
- **[Platforms without processes](#platforms-without-processes):** whether
  the nesting limits are lower there. Each Go call is a wasm call, and
  ten thousand levels overflow the call stack of some runtimes, which
  ends the program: statements in the interpreter under wazero, and
  arithmetic in the parser under V8. The tests skip those cases.
- **[Platforms without processes](#platforms-without-processes):** whether
  a `Runner` reports when it waits for its host, with every goroutine
  blocked in a stream, filesystem, or handler which the host supplies. A
  WASI reactor must return to its host then, and each of those only knows
  about itself: in `loop & read x`, the input waits while the loop still
  runs. The interpreter can tell where the pipes are its own. It would be
  an addition.
