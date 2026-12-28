# Runner, variables, and errors

How an embedder sets up an `interp.Runner`, reads its state, stores its
variables, and learns how a script ended. Options become a struct which is
the shell's initial state, the exported fields become accessors, a
`WriteEnviron` only has to store variables, and `ExitError` is the one
error type for an exit status. Every embedder is affected by the first and
the last; only those which implement `expand.Environ` by the third.

## Runner options and state

**Today.** A `RunnerOption` can be applied to a `Runner` at any time, and
the `Runner` exposes its state as mutable fields and maps (#822, #1007).
Each has a trap:

- An `Env` option applied to an existing runner is silently held back
  until the next reset.
- `New` does not set up the runner's state, which waits for the first
  `Run`. Downstream code calls `Reset` after `New` to work around it.
- The `Params` option takes shell options and positional parameters alike,
  so user-supplied arguments can set options by accident.
- The docs call the `Env`, `Dir`, and `Params` fields read-only, something
  a field cannot enforce. Downstream code writes to them: to `Params` so
  that arguments are not read as options, and to `Dir` to skip the check
  that the directory exists. go-task does so for a directory which the
  script creates later, and others for directories which only exist in
  their own filesystem, which the `FS` option of
  [Filesystems](filesystems.md#one-filesystem-value) covers in v4.
  It also writes to the `Vars` map, which the interpreter never reads back.

**Change.** The options become a struct, as per
[Options structs](conventions.md#options-structs), and the state is
reached via methods. As a draft:

```go
// Options is the initial state of a [Runner].
type Options struct {
	Stdin          io.Reader      // nil: no input
	Stdout, Stderr io.Writer      // nil: discard
	Env            expand.Environ // nil: the environment of the process
	Dir            string         // "": the directory of the process
	Params         []string       // positional parameters, never options
	PosixOpts      []string       // arguments for set, like "-e"
	BashOpts       []string       // arguments for shopt, like "-s", "globstar"
	// Globals, the handlers, the filesystem, the kill timeout,
	// and the remaining settings follow.
}

func New(opts *Options) (*Runner, error)

// SetStdio acts like the redirections of exec.
func (r *Runner) SetStdio(in io.Reader, out, err io.Writer) error
// SetParams acts like set --.
func (r *Runner) SetParams(params ...string)
// SetDir acts like cd.
func (r *Runner) SetDir(dir string) error
```

In v3:

```go
runner, err := interp.New(
	interp.StdIO(nil, os.Stdout, os.Stderr),
	interp.Env(expand.ListEnviron("HOME=/home/user")),
	interp.Params("-e", "--", "first", "second"),
)
```

In v4:

```go
runner, err := interp.New(&interp.Options{
	Stdout:    os.Stdout,
	Stderr:    os.Stderr,
	Env:       expand.ListEnviron("HOME=/home/user"),
	PosixOpts: []string{"-e"},
	Params:    []string{"first", "second"},
})
```

Setting up a runner:

- **The options are the shell's initial state.** They are no longer applied
  to an existing `Runner`, which removes the trap with `Env`.
- **`New`** returns an error as in v3. It sets up the runner's state right
  away, so that the accessors work before the first `Run`.
- **Shell options** are split from the positional parameters: `PosixOpts`,
  mirroring `BashOpts`, next to `Params`. Both option lists are arguments
  for `set` and `shopt`. Embedders hold them as strings from flags or
  configuration files, and that spelling can turn an option off.
- **Zero values which need care.** A nil `Env` is the environment of the
  process in `interp` but empty in `expand.Config`, which a sandbox must
  not miss. An empty `Dir` is the directory of the process, or `/` where
  the process has none, which a virtual filesystem sets as well.

Changing it between runs:

- **Three methods** cover what callers change. Each acts like the builtin
  named in the draft, and also works on a clone. Those are the settings
  which shell code cannot change safely from outside, as they are streams
  or values which would need quoting. The environment gets no method, as
  `Globals` covers it; see [Environments](#environments). Neither do shell
  options, as running `set -e` works.
- **`Reset`** goes back to the state which `New` returned, undoing those
  methods, and reuses the runner's memory.

Reading its state:

- **No exported fields.** Remove the `Vars` and `Funcs` maps, and unexport
  `Env`, `Dir`, and `Params`.
- **Accessors** replace them, and work while the runner is not running:
  - the current directory;
  - the positional parameters;
  - `Runner.Env() expand.Environ`, a view of its current variables, where
    the v3 field of that name is the initial environment;
  - the declared functions, as an iterator and a lookup by name.
    Downstream code indexes `Funcs` to run one function's body on a copy
    of the runner.
- **`Clone`** is the new name of `Subshell`, making its deep copy and
  concurrency safety explicit. That leaves room for exposing the cheaper
  internal variant which shares the parent's state, under a name of its
  own, if a use case appears. The accessors must work on a clone.

**Rejected.** Passing options to `Run`. It would add an argument to every
call, and a nil stream could not mean both to keep the current one and to
discard output. The streams outlive a run anyway, via background jobs and
traps.

## Variables and environments

A draft of the interface which [Environments](#environments) describes,
and of the array type which [Variables](#variables) does:

```go
type WriteEnviron interface {
	Environ
	// Set stores vr under name, replacing its value and attributes.
	Set(name string, vr Variable) error
	// Unset removes the variable, if any.
	Unset(name string) error
}

// IndexedArray holds elements at ascending, possibly sparse indices.
// The zero value is an empty array.
type IndexedArray struct{ /* unexported */ }

func NewIndexedArray(elems ...string) IndexedArray
func (a IndexedArray) Len() int
func (a IndexedArray) Max() int64 // -1 when empty
func (a IndexedArray) Get(i int64) (string, bool)
func (a IndexedArray) All() iter.Seq2[int64, string]
func (a IndexedArray) Clone() IndexedArray
func (a *IndexedArray) Set(i int64, val string)
func (a *IndexedArray) Delete(i int64)
```

### Environments

**Today.** `expand.WriteEnviron` is hard to implement outside this module,
and too small to hold all the semantics of assignments (#668). v3 leaves
shell semantics to the environment, through one overloaded `Set` method:

- Read-only variables are the environment's to enforce.
- `export foo` needs the `KeepValue` kind to say that the value stays.
- An unset is a `Set` of a variable which is not set, and v3 can only tell
  its own overlay about one.

Most downstream implementations get one of those wrong. Few merge
`KeepValue` or enforce read-only, and they tell an unset apart in four
different ways. Global variables are always kept in an overlay inside the
`Runner`, so a caller has to copy them out after `Run`.

**Change.** A `WriteEnviron` only stores variables, and holds no shell
semantics:

- **The interpreter and `Expander` do the rest** before writing. They
  follow namerefs, refuse to modify a read-only variable, and work out the
  new value and attributes in full. Bash's rules do not fit in a small
  outside implementation anyway:

  | Script | Bash |
  | --- | --- |
  | `readonly r=1`, then `r=2; echo same` | an error, and the rest of the line is abandoned |
  | `readonly r=1`, then `r=2 echo ran` | an error, yet `echo ran` runs with status 0 |
  | `declare -n ref=target; export ref` | exports `target`, the nameref's target |
  | `a=(x y z); a[-1]=w` | sets index 2, counting from the highest index |

- **Two operations remain.** `Set` replaces a variable's value and
  attributes; for `export foo`, it stores a variable declared without a
  value. `Unset` removes one. `KeepValue` is removed. Either operation may
  fail, such as on a quota, which is reported like a failed assignment.
- **`Globals`** is a new option: the environment which global variables are
  written to, much like `source`. A script's effects can then be recorded
  or persisted without copying them out after `Run`, and a host can set
  variables between runs. It holds the global variables in place of `Env`
  rather than over it, as `unset HOME` would otherwise need to hide the
  one in `Env`.
- **What reaches `Globals`.** Function scopes, prefix assignments as in
  `x=1 cmd`, and writes in subshells stay in internal overlays and never
  reach it. It is then only used from the goroutine which calls `Run`.
  `Reset` sets the startup variables in it, such as `PWD` and `IFS`, and
  cannot undo writes made to it. The change to how variables are stored
  is small: the scope chain in v3 already ends in the caller's `Environ`,
  with unsets recorded over it.
- **Writes are explicit elsewhere too.** `expand.Config.Env` is only
  written to if it is also set via a separate `WriteEnv` field, where v3
  asserts the type of the read-only field. `HandlerContext.Env` is
  read-only as well; in v3 it implements `WriteEnviron`, but its writes
  are thrown away.

**Rejected.** Separate operations for values and attributes, which would
make every implementation merge the two. Operations on array elements,
which would make each one implement sparse arrays.

### Variables

**Today.** `Variable` is a struct with exported fields. Sparse arrays
(#672) had to be added as an `Indexes` slice parallel to `List`, with
invariants which the type cannot enforce, and outside environments now
hand such values back to the interpreter.

**Change.**

- **`Variable` stays a struct with exported fields.** Its attributes,
  `Str`, and `Map` have no invariants to protect, and downstream code
  builds variables as struct literals.
- **Its indexed array becomes an opaque `IndexedArray`**, in place of
  `List` and `Indexes`. Its indices are `int64`, as Bash subscripts are
  `intmax_t`. That is the one field whose representation v3 could not fix.
- **`Local` stays.** An environment's `All` may yield a name twice, and its
  readers need `Local` to tell which one wins. A `Globals` environment
  never sees it set.

**Rejected.** Hiding all of `Variable` behind methods, which would lose
struct literals for no invariant gained.

## Exit status and errors

**Today.** v3 has two types. `Run` returns an `ExitStatus`, a `uint8`, for
a non-zero result, and a handler returns one to fail a command. The
`ExitError` struct, added later for handlers together with `Exit` and
`Fatal`, always exits the shell. Any other error from a handler halts the
shell, and `Run` returns it as it is.

**Change.** One type: `ExitError` replaces `ExitStatus` (#736), and says
what it does to the shell. As a draft:

```go
// ExitError is a non-zero exit status, as returned by [Runner.Run],
// or by a handler to say how its command ends.
type ExitError struct{ /* unexported */ }

func (e *ExitError) Status() int
func (e *ExitError) Kind() ExitKind
// Unwrap returns the cause given to [Fail] or [Fatal], if any.
func (e *ExitError) Unwrap() error

// ExitKind is what an [ExitError] does to the shell.
type ExitKind uint8

const (
	ExitFail  ExitKind = iota + 1 // a command failed
	ExitShell                     // the shell exited, like the exit builtin
	ExitFatal                     // the shell was halted
)

// For a handler to return:
func Status(status int) error           // fail the command; nil for zero
func Fail(status int, err error) error  // fail it, and the shell prints err
func Exit(status int) error             // exit the shell
func Fatal(status int, err error) error // halt the shell; Run returns err
```

In v3:

```go
err := runner.Run(ctx, file)
var status interp.ExitStatus
if errors.As(err, &status) {
	os.Exit(int(status))
}
```

In v4:

```go
err := runner.Run(ctx, file)
if exit, ok := errors.AsType[*interp.ExitError](err); ok {
	os.Exit(exit.Status())
}
```

- **`Run`** returns an `*ExitError` for any non-zero result, so callers
  recover the code with `errors.AsType` and its `Status` method, as with
  `exec.ExitError`. Its kind tells a script which failed or ran `exit`
  from one which a handler halted. The deprecated `NewExitStatus` and
  `IsExitStatus` are removed along with the old type.

  | The script | `Run` in v3 | `Run` in v4 |
  | --- | --- | --- |
  | ends with `exit 0` | nil | nil |
  | ends with `false`, for status 1 | an `ExitStatus` | an `*ExitError` with that status, an `ExitFail` |
  | ends with `exit 3` | an `ExitStatus` | an `*ExitError` with that status, an `ExitShell` |
  | is halted by a handler's `Fatal(6, err)` | an `*ExitError` wrapping `err` and `ExitStatus(6)` | an `*ExitError` with status 6, an `ExitFatal` which unwraps to `err` |
  | is halted by a handler's plain `err` | `err` | the same as for `Fatal(1, err)` |

- **Four constructors** say what a handler wants:

  | A handler which wants to | Returns |
  | --- | --- |
  | fail its command, having printed any message itself | `Status(3)` |
  | fail its command with a message | `Fail(3, err)` |
  | exit the shell, like the builtin | `Exit(3)` |
  | halt the shell with a cause | `Fatal(3, err)`, or `err` alone for status 1 |

- **`Status` and `Fail` are new**, where v3 returns an `ExitStatus`.
  `Status` returns nil for zero, so that a handler can return
  `interp.Status(code)` as-is. `Fail` has the shell print the error to
  standard error, which is what a command written in Go wants from a
  failed `os` call. Neither needs a breaking change, so they
  [land in v3 first](../plan-v4.md#changes-to-land-in-v3).
- **A plain error halts the shell**, as in v3, where downstream deny lists
  return one to stop a script. It acts like `Fatal(1, err)`.
- **Wrapping.** The interpreter looks for an `*ExitError` with
  `errors.AsType`, as v3 does, so the outermost one decides. A middleware
  then makes what `next` returned fatal with `Fatal(126, err)`, or reads
  its kind and status to decide otherwise.
- **A filesystem's error** only fails the operation, as a missing file is
  an expected outcome, unless it wraps an `ExitError` which says
  otherwise; see
  [Known limitations](filesystems.md#known-limitations). It may be a
  wrapped `*fs.PathError`, which the interpreter unwraps.
- **`Runner.Exited` stays.** It cannot move to the error, as `Run` returns
  nil after `exit 0`, which is when an interactive caller needs it.

Error types as pointers are covered by
[Conventions](conventions.md#conventions).

**Rejected.**

- **A plain error which only fails the command**, as the error of a
  program would. A deny list which returns one would let its script carry
  on, without its build breaking. `Fail` does the same in one call.
- **A message attached by wrapping**, as in
  `fmt.Errorf("cp: %w", interp.Status(1))`. It is told apart just as well,
  but its text ends in "exit status 1".
- **A `Runner` option for what a plain error does.** Each handler already
  chooses, and an option would change every one of them at once.
- **The status as a result of its own**, next to the error. The error
  already holds it.

## Open questions

- **[Runner options and state](#runner-options-and-state):** whether `New`
  and `SetDir` accept a directory which does not exist yet.
- **[Runner options and state](#runner-options-and-state):** whether the
  iterator over declared functions yields a `FuncDef` or only its body,
  which is all that v3 stores.
- **[Environments](#environments):** what the `Globals` option is called,
  and whether setting it along with `Env` is an error.
- **[Environments](#environments):** whether `Reset` overwrites `IFS`,
  `OPTIND`, and `PWD` in a `Globals` environment which the caller
  persisted, as starting Bash would.
