# Platforms

What changes for scripts run by `interp` on Windows, and for hosts without
an operating system to start processes, such as a browser. On Windows,
paths get one spelling and variable names become case-sensitive, which
changes what existing scripts see. On js/wasm and wasip1, pipelines,
cancellation, and programs which cannot run behave like elsewhere.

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
- **Paths are converted at the OS boundary**, and mapped onto filesystem
  names as described in [Names](filesystems.md#names). `expand` and
  `interp` use the same model.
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
  The mapping onto filesystem names belongs next to it.
- `shell.Glob` drops its `filepath.ToSlash` adapters, both on the paths
  given to its `fs.FS` and on its results, and passes its `fs.FS` to
  `expand` as-is.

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

**Today.** The interpreter supports js/wasm. It builds for wasip1, but
fails there on any pipeline or here-document, as `os.Pipe` does not exist.

**Change.** The interpreter keeps supporting js/wasm, and also supports
wasip1, which gets a CI job. A browser terminal built on a
[`LineParser`](line-parser.md#parsing-input-as-it-arrives) needs something
to run what it parses, and an `fs.FS` and one exec chain suit a host
without an OS better than v3's handlers do.

- **Pipes.** Where `os.Pipe` does not exist, the pipe is one of our own, in
  memory, with a bounded buffer and deadlines, which is what
  [`Input`](handlers.md#standard-input) needs. Pipelines and here-documents
  then work on wasip1. Those deadlines are also what cancels a blocked
  `read`, which v3 cannot do on js/wasm.
- **Programs** cannot be started there. v3 halts `Run` with an error from
  `os/exec`. In v4,
  [the last exec handler](handlers.md#the-last-exec-handler) fails one with
  status 126 or 127, like any other program which cannot be run.
- **Running the shell.** A host calls `Run` in a goroutine. Handlers and
  filesystems may block on a JavaScript promise, even inside a pipeline or
  `$(cmd)`. The only rule is to never block inside the callback which
  JavaScript calls. In a WASI reactor, goroutines only run during a call
  from the host, so it needs an exported function which runs the shell
  until it blocks.
- **Cancellation.** The goroutines share one thread, so in v3 a loop like
  `while true; do :; done` carries on once its context is cancelled, as
  nothing lets the timer fire. In v4 the interpreter yields every so often
  on those platforms, and the loop stops. That does not deliver JavaScript
  events, such as a cancel button, for which the host has to return to its
  event loop. An exec middleware can, as it runs for each command.
- **Filesystems** have no context, and every real one there waits on the
  event loop. A host must build its own cancellation into the filesystem
  value; see [Known limitations](filesystems.md#known-limitations).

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
  a hook which runs between commands is part of v4.0. It would let a host
  return to its event loop within a loop which runs no commands, such as
  `for ((;;)); do ((i++)); done`, which no exec middleware sees.
