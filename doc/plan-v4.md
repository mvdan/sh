# Plan for v4

This document collects the breaking changes we want to make in the next major
version of `mvdan.cc/sh`, and how to get there. It is the single list of
them: the open issues titled `v4:`, the ideas left in other issues, and the
`Deprecated:` symbols accumulated since v3.0.0 (December 2019), together with
changes which make sense now that the module requires Go 1.26. The source
code does not carry `TODO(v4)` comments; a desired breaking change is added
here instead.

The v3 API is frozen. Everything below is a proposal to discuss, not a
commitment. Items marked with an issue number have more context there. The
identifiers below are v3 names unless stated otherwise.

The sections go from the changes which affect the most users and need the
most design work, down to mechanical renames and removals.

## Principles

- **One breaking round.** Users should migrate once. Anything we are unsure
  about is better left as-is than changed twice.
- **A written transition guide, not tooling.** Every rename and removal is
  listed in `doc/migrate-v4.md` as an old-to-new table with a short note on
  what changed. We do not add `//go:fix` directives for the transition; the
  changes to handlers, options, and paths are not mechanical anyway, and the
  guide has to exist regardless.
- **Closer to the shells, not further.** The interpreter keeps being
  confirmed against Bash byte for byte, and the parser against every
  supported shell. Changes to when something is parsed or reported are only
  made where they bring us closer to what those shells do. Formatter output
  changes only where listed below, and every listed change is deliberate and
  documented in the changelog.
- **Evolve, don't rewrite.** The parser changes what it does upfront and how
  it receives input, and the interpreter changes how it is extended, but
  each is reworked in place rather than started over. v4 is about the API
  surface and a handful of long-standing design mistakes.
- **Don't use new language features for their own sake.** Iterators earn
  their place because they replace worse designs. Generics mostly do not;
  see [Conventions](#conventions).

## 1. Interpreter handlers and filesystems

The handler API has grown one piece at a time since v3.0.0, and it is the
part of the module which downstream sandboxes and embedders rely on most.
#440, #630, #93, #743.

### Handler context as a parameter

Pass `HandlerContext` as an explicit parameter instead of hiding it in the
`context.Context` (#440), and remove `HandlerCtx` and `WithHandlerContext`.
Keep the operation parameters separate from the interpreter state, so
signatures look like
`func(ctx context.Context, hc HandlerContext, args []string) error`.

`HandlerContext.Stdin` becomes an `*os.File` outside js/wasm; decide how to
represent the wasm case, where there are no OS pipes, without making the
common case worse.

### One exec middleware chain

- Join `CallHandler` and `ExecHandlers`: now that middlewares can call `next`
  with changed arguments, the only thing `CallHandler` adds is seeing builtins
  and functions. Make the exec middleware chain see those too, and remove
  `CallHandler` and the deprecated non-middleware `ExecHandler`.
- `HandlerContext` reports what the command resolved to, one of a function,
  a builtin, or an external program, as a middleware which handles every
  command without calling `next` would otherwise start blocking the first
  two. Downstream sandboxes do exactly that to deny external programs.
- The last handler in the chain runs functions and builtins as well as
  external programs, so calling `next` works for all three, and
  `HandlerContext.Builtin` is removed. It resolves the arguments it is
  given, so a middleware which rewrites the command name may turn a program
  into a builtin like `CallHandler` could; the reported kind is that of the
  arguments before any middleware ran.
- The set of builtins stays fixed. A middleware can override a builtin or
  provide a command like `cp` (#93), but `type`, `command -v`, and `builtin`
  do not know about either. Resolving the command kind from the expanded
  arguments is also where `\export foo=bar` should find the builtin rather
  than fall through to an external program (#743).
- `DefaultExecHandler` is removed, as `next` reaches the default handler and
  a standalone function cannot run functions nor builtins. Its kill timeout
  becomes a `Runner` option, whose zero value is the default of two seconds.
- A script which the kernel refuses with `ENOEXEC` is run by the default
  handler in a new shell which keeps the exec chain and filesystem of its
  `Runner`. In v3 that shell uses the default handlers, so such a script
  escapes any sandbox which lets it run.
- Treat handler errors as non-fatal by default: the error is printed to
  standard error, the command fails with status 1, and the shell carries on.
  A handler chooses another status or stops the shell via `ExitError`; see
  [section 7](#7-exit-status-and-errors). Context cancellation remains fatal.

### Filesystems as io/fs, extended by fsx

Replace `OpenHandler`, `StatHandler`, `ReadDirHandler`, `ReadDirHandler2`,
and `AccessHandler` with a single `fs.FS` option. Filesystem operations are
customized together in practice, and a filesystem value composes by
embedding one implementation in another and overriding some methods,
without a middleware chain per operation. `ProcSubstHandler` stays separate.

The read side is plain `io/fs`, via `fs.Stat`, `fs.ReadDir`, and
`fs.ReadLinkFS` for `Lstat`. The write side uses the optional interfaces of
[`charm.land/turtle/fsx`](https://pkg.go.dev/charm.land/turtle/fsx), found
by type assertion: a redirection which creates or writes a file, such as
`>`, `>>`, or `<>`, needs `fsx.WriteFS`. Any `fs.FS`, such as `os.DirFS` or
`fstest.MapFS`, then works for scripts which only read, and a write to a
filesystem without `fsx.WriteFS` fails like on a read-only mount. The shell
itself needs nothing else from `fsx`; utilities like `mkdir` and `rm` are
programs.

Names given to the filesystem follow `fs.ValidPath`, mapped from the
shell's absolute paths described in [section 5](#5-paths-and-variable-names-on-windows):
`/usr/bin` becomes `usr/bin` and `/` becomes `.`, so the filesystem is rooted
at `/`. On Windows the volume is the first element, as in `C:/foo`. The
interpreter joins relative paths with the current directory and resolves
`..` before calling the filesystem, as `fs.ValidPath` rejects it. To keep
Bash's physical resolution, where `dir/..` goes to the parent of a
symlink's target, it checks whether `dir` is a symlink via `fs.ReadLinkFS`
where available, and resolves lexically otherwise. The default filesystem
is the OS rooted this way.

Why `fsx` rather than an interface of our own, as v3 handlers and earlier
drafts of this plan had:

- The standard library will not provide writes: the proposal for writable
  `io/fs` interfaces, golang/go#45757, was declined in 2023. We tried an
  `io/fs`-based handler set in #799 and gave up for lack of writes; `fsx`
  fills exactly that gap while staying an `fs.FS`.
- The Go coreutils in `charm.land/turtle/coreutils` already take an
  `fsx.FS`, and `shcoreutils` plugs them into `interp` as an exec
  middleware (#93). With one filesystem type, a sandbox gives the shell and
  its Go coreutils the same confined filesystem value, so `echo x >f` and
  `cp f g` are confined alike.
- `fsx` ships the implementations we would otherwise have to: `SystemFS`
  for the OS, `RootFS` confined via an `*os.Root`, and `MemoryFS` for tests
  and virtual filesystems. We ship none of our own.
- A filesystem can be written, wrapped, and tested without an interpreter,
  and the same value can be given to `expand.Config`.

#### Known problems

None of these block the design, but each needs an answer before v4.0.0.
The ones which need `fsx` to change are worth raising with its maintainers
early; see [Process](#process).

1. **`fsx` implementations disagree on names.** `MemoryFS` and `RootFS`
   require `fs.ValidPath` names, while `SystemFS` takes OS paths, joins
   relative ones with its directory, and uses absolute ones as given. The
   turtle coreutils pass absolute slash paths, which only `SystemFS`
   accepts. For one filesystem value to serve the shell and the coreutils
   with every implementation, all of them must take `fs.ValidPath` names
   under a root, which is the rule of `io/fs` itself, and `shcoreutils`
   must map paths the way the interpreter does.
2. **Windows volumes have no clean names.** The root of a volume, `C:/`,
   maps to the name `C:`, which Windows reads as the current directory on
   drive `C`; `SystemFS` passes it through as such. UNC paths like
   `//srv/share/x` start with empty elements, which `fs.ValidPath` rejects.
   `fs.ValidPath` also accepts backslashes and colons within elements,
   which Windows treats as separators and volume markers, so the mapping
   must reject them there. `RootFS` needs one root per volume, so a
   confined filesystem spanning volumes means composing several.
3. **Filesystems are used concurrently.** Pipelines and background
   subshells share their `Runner`'s filesystem from several goroutines.
   `MemoryFS` is a plain map without locking, so `echo a >x & echo b >y`
   races on it. Document that implementations must be safe for concurrent
   use, and make `MemoryFS` safe or wrap it.
4. **No context.** A blocking operation cannot be cancelled, such as
   opening a FIFO which has no writer or a file on a hung network
   filesystem. That is no worse than `os` in v3, but a v3 handler could
   watch its context in a custom implementation; a filesystem cannot. The
   interpreter checks for cancellation between operations.
5. **No `HandlerContext`.** Nearly every file handler which uses one, in v3
   and downstream, only does so to join a relative path with the current
   directory, which the interpreter now does first. The rest is lost: a
   filesystem cannot tell which position in the script caused an
   operation, as audit logging in a sandbox would want, nor write to the
   shell's standard error, nor tell which `Runner` or subshell is calling.
   A filesystem which must differ per `Runner` needs a value per `Runner`,
   and subshells share their parent's.
6. **No `access(2)`.** Neither `io/fs` nor `fsx` has it. Deriving the answer
   to `test -r` and friends from the mode bits and `fsx.Owner` is wrong for
   root, with ACLs, on read-only mounts, and on Windows, which has no
   executable bit. Define an optional `AccessFS` interface, implemented by
   the default filesystem, or propose it to `fsx`, and only fall back to
   the mode bits for filesystems without it.
7. **Resolving `..` ourselves.** The kernel does it in v3. Physical
   resolution costs an `Lstat` for each element before a `..`, again for
   any `..` within a symlink's target, with loop detection to report
   `ELOOP` like the kernel. It is also racy if a symlink changes between
   the check and the operation. Lexical resolution, like `cd -L`, is cheap
   but differs from Bash in exactly those symlink cases.
8. **Error messages.** Bash prints the C library's text for each error,
   such as `No such file or directory`, which v3 gets from OS errors. A
   virtual filesystem returns Go's sentinel errors, whose text differs,
   such as `file does not exist`. The interpreter must map `fs.ErrNotExist`,
   `fs.ErrExist`, `fs.ErrPermission`, `fs.ErrInvalid`, and
   `fsx.ErrNotEmpty` to Bash's messages, so that output is the same with
   any filesystem.
9. **External programs see pipes.** A file opened through a virtual
   filesystem is not an `*os.File`, so `os/exec` copies it through a pipe
   when it is redirected to an external program, which then cannot seek
   it nor stat its size. This is the same as v3 with a custom open
   handler, and `SystemFS` returns `*os.File`, so the default still passes
   real files. External programs also run in an OS directory, which a
   virtual filesystem's current directory may not be.
10. **Umask applied twice.** The interpreter applies its own umask before
    calling `OpenFile` or `Mkdir`, and the kernel applies the process umask
    on top for `SystemFS`, as in v3. `MemoryFS` only gets ours.
11. **A dependency in our API.** An implementation's `OpenFile` must return
    exactly `fsx.File` for our type assertion to match, as Go method
    signatures must be identical; we cannot define an equivalent interface
    of our own which `fsx` implementations satisfy. So v4 is tied to the
    major version of `fsx`, which is at v0.1.0 today. It should reach a
    stable v1 before v4.0.0. Its `go.mod` requires Go 1.26.8, which would
    raise our minimum from Go 1.26.0.

Other filesystem changes:

- The interpreter resolves `/dev/stdin`, `/dev/stdout`, `/dev/stderr`, and
  `/dev/fd/N` in redirections to its own streams, like Bash does, rather
  than passing them to the filesystem. In v3 `echo foo >/dev/stderr` writes
  to the standard error of the process, not the one given via `StdIO`.
  This can be fixed in v3 already. `/dev/null` is resolved by the
  interpreter too: Bash relies on the OS for it, but Windows and virtual
  filesystems do not have one, and v3 already maps it to `NUL` on Windows.
- `LookPathDir` takes the name of the deprecated `LookPath`, and finds files
  via the `Runner`'s filesystem rather than `os.Stat`.
- Permissions are an `fs.FileMode`.

`fsx.RootFS` inherits the limits of `os.Root`: it rejects every symlink with
an absolute target, such as `/dev/stdin` on Linux, even when the root is
`/`, so it cannot back an unconfined shell.

A filesystem of any kind, confined or virtual, only covers the file access
done by the shell itself and by middlewares which use it, such as the turtle
coreutils: redirections, globbing, `test`, `cd`, `source`, and so on.
External programs are not confined by it, so a sandbox must restrict the
exec handlers as well. Document this on the option.

As a draft, where the names are up for discussion:

```go
// CommandKind is what the name of a simple command resolved to.
// The zero value is used when a handler is not running a command.
type CommandKind uint8

const (
	CommandFunction CommandKind = iota + 1
	CommandBuiltin
	CommandProgram
)

type HandlerContext struct {
	// Command is only set for exec handlers.
	Command CommandKind
	// The other fields remain as in v3.
}

type ExecHandlerFunc func(
	ctx context.Context, hc HandlerContext, args []string,
) error

type ExecMiddleware func(next ExecHandlerFunc) ExecHandlerFunc

// Among the Runner options:
//
//	// FS is the filesystem which the shell reads and writes files with,
//	// such as in redirections, globbing, test, cd, and source.
//	// Writing requires [fsx.WriteFS]. If nil, the OS is used.
//	FS fs.FS

// AccessFS is a filesystem which checks permissions like access(2).
type AccessFS interface {
	fs.FS
	Access(name string, mode AccessMode) error
}
```

## 2. Parsing expansions in two layers

Shells parse arithmetic and the contents of parameter expansions when they
expand them, not when they parse the script. In Bash,
`x="1 +"; echo $(( $x 2 ))` prints `3`, `${x:1 + }` in a branch which never
runs is not an error, and a syntax error in `$((1+))` only fails that
command when it runs. The same goes for `let` arguments, the parts of
`for ((;;))`, substring offsets, and subscripts. Zsh goes further, with
parameter expansion flags and nested expansions all evaluated at expansion
time.

v3 parses all of these upfront into detailed nodes. It rejects valid
scripts, cannot represent expansions which depend on run-time values, and
carries every dialect's expansion syntax in the main tree, which is where
most dialect-specific node fields come from.

Split the parser into two layers:

- The first layer, `Parser.Parse`, does what every shell must do upfront:
  find the extent of each expansion, matching brackets, quotes, and nested
  command substitutions, and decide between `$((` and `$( (` the way Bash
  does, by looking for the closing `))`. The same rule decides between the
  `((` command and nested subshells, as Bash runs `((echo a); (echo b))`.
  The contents of arithmetic expansions and commands, `let` arguments, the
  three parts of a C-style `for` loop, subscripts, substring offsets and
  lengths, and the operands of `-eq` and the other arithmetic operators of
  `[[ ]]` are kept as words: literal text with any quotes and nested
  expansions inside parsed as word parts.
- The second layer is exported from `syntax` and takes a dialect: it parses
  a word into an arithmetic expression. It takes either a `*Word`, for
  static analysis, where `$x` stays an operand, or a string, for use after
  expansion as Bash does. `expand` and `interp` call it at run time, and
  cache the results per node outside the tree, so that runners sharing a
  tree stay safe for concurrent use. Linters and the printer call it on
  demand, and fall back to the word when the contents depend on run-time
  values.
- What Bash parses in its grammar stays in the first layer: `[[ ]]` test
  expressions, assignments, and declaration arguments. Brace expansion
  already works the second way, via `SplitBraces`.

Parameter expansions are not arithmetic: Bash parses their structure from
the unexpanded text, as `op=:-; echo ${a$op}` is a bad substitution and
`p=b/X; echo ${a/$p}` does not split at the `/` inside `$p`. How quotes
inside an operand behave also depends on the operator: in
`"${a:-'}'}"`, the single quotes protect the `}` but stay in the output,
while in `"${a/'}'/Z}"` they are removed. So the first layer keeps the
prefix operator, the parameter, its subscripts, the operator, and the
operands as words, which is also what most tools want. Only the substring
offset and length and indexed subscripts go to the second layer, as
arithmetic. Contents which match no form, such as `${a b}`, are kept as a
single word and fail when they run, as `true || echo ${a b}` is not an
error in Bash. Zsh flags and modifiers stay literal text in the first
layer, as in v3.

Words in the first layer follow the lexing rules of their context, which
the plan has to pin down for each:

- Arithmetic follows double-quote rules: single quotes protect a closing
  `)` or `]` but stay literal, so `$(( '1' + 1 ))` is an error in Bash,
  which v3 evaluates to `2`.
- Subscripts keep single-quoted parts. Whether quotes are removed depends
  on the array's type at run time: `${a['k']}` works on an associative
  array, while `${a['1']}` on an indexed one is an arithmetic error. When
  such a word is evaluated as arithmetic, single-quoted parts go back to
  text with their quotes.
- Parameter expansion operands follow their operator, as above.
- Contents can be empty, as in `$(( ))`, which is `0`, `for ((;;))`, and
  `${a:-}`. Such fields are nil, and positions come from the surrounding
  brackets, since `Word.Pos` cannot work on an empty word.

Two-layer parsing loses no command node types; only what they hold changes:

- `DeclClause` stays. Bash parses the arguments of a literal `declare`,
  `local`, `export`, `readonly`, or `typeset` as assignments in its
  grammar: `declare a=(1 2)` assigns an array and `declare b=$y` does not
  split `$y`, while `x=declare; $x a=(1 2)` is a syntax error. Its
  assignments stay `Assign` nodes, and only their subscripts become words;
  its other arguments become plain words, as described in
  [section 8](#nodes-at-the-wrong-level).
- `LetClause` stays, as Bash also recognizes a literal `let` while parsing:
  `let a=(1+2)` works, while `\let a=(1+2)` is a syntax error. Its
  arguments become words, which `interp` parses as arithmetic when the
  command runs, as Bash does: `let "x=1+"` fails that command, not the
  parse.
- `ArithmCmd`, `ArithmExp`, and `ParamExp` stay, holding words where they
  held expressions, and so does the C-style `for` loop, as the `ArithmFor`
  command of [section 8](#nodes-at-the-wrong-level), with one word per
  part. mksh's unsigned `$((# x))` becomes part of the arithmetic word.
- What does leave the tree is the arithmetic expression nodes, such as
  `BinaryArithm`, which become second-layer types rather than
  disappearing.

What follows from it:

- Arithmetic and parameter expansion syntax errors are reported when the
  expansion runs, like Bash, rather than failing the whole parse.
- The tree shrinks. The `ArithmExpr` nodes and `FlagsArithm` become
  second-layer types, and `Slice` holds two words. The `typedjson` schema
  shrinks with it.
- `ExtGlob` goes away, and its contents are lexed as an ordinary word:
  `@(`, `|`, and `)` become literal text like `*`, and quotes and
  expansions inside become normal word parts. v3 keeps the whole pattern as
  one literal, so `x=a; case a in @($x|b))` does not match and
  `@(")"|a)` fails to parse, unlike in Bash.
- The printer formats arithmetic, such as `$((a+b))` as `$((a + b))`, by
  running the second layer when the contents parse statically, and prints
  anything else as written. `shfmt` output for valid scripts should not
  change; the churn check in [Process](#process) confirms it.

### Subscripts as words

Subscripts are the first case, and already work this way for Zsh in v3
(#1233). Parsing Bash subscripts as arithmetic mangles keys like
`[tx-usecs]=1`, rejects keys like `foo:bar`, and makes `interp` rebuild keys
from the tree via `internal/arithm.Word`, losing whitespace.

Add a `Subscript` node with `Lbrack` and `Rbrack` positions and a `Word`.
It replaces `Index` in `Assign` and `ArrayElem`, and `ParamExp.Index` and
`ParamExp.Subscripts` become a single `Subscripts` list. Zsh flags like
`(r)` stay inside the word for the second layer, as they can also follow
the comma of a range, as in `${a[2,(i)r]}`, and finding the closing `]`
does not need them. This removes `FlagsArithm`, the guessed closing bracket
in the `End` methods of `Assign` and `ArrayElem`, and the printer's compact
commas in `${a[1,3]}`. `interp` parses indexed subscripts as arithmetic
via the second layer. Unlike Zsh, Bash performs quote removal, so `["k"]`
keeps a double-quoted part.

## 3. Options structs instead of functional options

Swap functional options for structs with exported fields (#801):
`ParserOptions` and `PrinterOptions` in `syntax`, and the options of
`interp.Runner` in place of `RunnerOption`. They are easier to read in docs,
cannot run arbitrary code, and are cheaper. `expand.Config` and
`typedjson.EncodeOptions` already have this shape, so the module ends up with
a single convention.

- The zero value of every field is its default, so a default other than zero
  needs a way to ask for zero, such as a negative kill timeout to kill right
  away.
- Printer fields are named after the long `shfmt` flags, so
  `SwitchCaseIndent` becomes `CaseIndent`.
- The interpreter's handlers and filesystem are fields too.
- Options are no longer applied to an existing `Runner`, which removes the
  trap of `Env` and `Dir` being silently held back until the next reset. What
  callers do change between runs, such as the standard streams, needs
  methods; see [Open questions](#open-questions).
- `context.Context` stays as the first parameter of every handler.

## 4. Variables, environments, and runner state

`expand.WriteEnviron` is hard to implement outside this module, and the
`Runner` exposes its state as mutable fields and maps. #822, #672, #1007.

### Environments

- `WriteEnviron.Set` is overloaded: `export foo` and `readonly foo` change
  attributes but not the value, and `foo=bar` or `foo[3]=baz` the reverse.
  Split it into explicit operations, such as setting a value, setting
  attributes, and unsetting, and drop the `KeepValue` kind which exists only
  to work around this.
- Let the caller supply the environment which global variables are written
  to, much like `source`, so that a script's effects can be recorded or
  persisted without copying them out after `Run`. Today the global scope
  always lives in an internal overlay, and only that overlay knows how to
  apply `KeepValue`, read-only attributes, and unsetting. This requires a
  redesign of how variables are stored and modified, together with the
  `WriteEnviron.Set` split above, so that outside implementations are
  feasible. It should be an explicit option rather than inferred from the
  `Env` value's methods, and `Reset` cannot undo writes made to it.
- `expand.Config.Env` is only written to if it is set via a separate
  `WriteEnviron` field, rather than by asserting the type of a read-only
  field, matching the explicit option in `interp`.
- `Environ.Each` becomes `All() iter.Seq2[string, Variable]`.

### Variables

- `Variable`: consider hiding the value representation behind methods so
  that sparse indexed arrays (#672, currently `Indexes`) and future
  optimizations do not break users, and offer an iterator over array
  elements. Either way, array indices are `int64` rather than `int`, as Bash
  subscripts are `intmax_t`.
- Remove the deprecated `Unset` kind in favor of `Unknown`.

### Runner state

- Remove the `Vars` and `Funcs` maps. Provide read-only access after `Run`
  via something like `Runner.Env() expand.Environ` and an iterator over
  declared functions (#822).
- Unexport `Env`, `Dir`, and `Params` too. They are documented as read-only
  and only set via options, which a field cannot enforce; the current
  directory and positional parameters get accessor methods.
- Split `Params` into `PosixOpts`, mirroring `BashOpts`, and positional
  parameters, so that user-supplied arguments cannot set options by accident.
- Rename `Subshell` to `Clone`, making its deep copy and concurrency safety
  explicit. That leaves room for exposing the cheaper internal variant which
  shares the parent's state, under a name of its own, if a use case appears.
  The accessor methods must work on a clone, whose `Env` and `Vars` are
  empty in v3 (#1007).

## 5. Paths and variable names on Windows

On Windows, v3 mixes backslashes and slashes in paths, and matches variable
names case-insensitively. Both make scripts behave unlike in any other shell
on Windows. #772, #1232, #1433.

### One path model

`Dir`, `PWD`, tilde expansion, and glob results currently mix backslashes and
slashes, and some paths are split on backslashes even though a backslash is
the shell's escape character. Globbing in `expand` uses OS-specific paths,
so a backslash is a separator even when it escapes a metacharacter, as in
`'[a]'/*.go`, a rooted pattern like `/foo/*` is treated as relative, and
results use backslashes.

Like busybox-w32, always use slash-separated paths with a volume prefix such
as `C:/foo` or `//srv/share`, treat backslashes only as escapes, and convert
at the OS boundary. Environment values imported from the OS stay as-is.
`expand` and `interp` use the same model, so there is one kind of path
across the module, and map it onto filesystem names as described in
[section 1](#filesystems-as-iofs-extended-by-fsx). On Unix these are the
native paths. Glob results are joined by slashes and spelled like the
pattern, keeping their root or volume prefix.

This aligns with Git Bash and other MSYS2 shells on Windows, the shells
Windows users are most likely to compare against: a backslash in a script is
only an escape, as in Bash, and the shell itself only produces
slash-separated paths, so scripts rarely need to type a backslash. Unlike
MSYS2, we spell paths as `C:/foo` rather than `/c/foo`, as native programs
accept the former as-is, so there is no need for MSYS2's conversion of
arguments and environment variables which look like Unix paths.

Native Windows paths still reach the shell through variables: `TEMP` and
`USERPROFILE` from the OS, and values an embedder sets, such as a project
directory. Their backslashes survive expansion, as only the script's own
text undergoes quote removal, so `"$TEMP"/*.log` holds literal backslashes.
Since a Windows file name cannot contain one, a literal backslash stays a
separator there: `IsAbs` accepts `C:\foo`, glob splits on it, and the OS
conversion keeps it. Test these cases on Windows, so that scripts never need
to convert such values themselves.

v3 already resolves paths this way for virtual filesystems on Windows
(#1433), via `internal.Paths`, which `interp` and `expand` share: a
slash-rooted `Dir` without a volume can only be set by the caller, since
`os.Getwd` and `filepath.Abs` always return one. In v4 that detection goes
away and `Paths` becomes the whole model, with `IsAbs` also accepting a
volume prefix, and on Plan 9 a leading `#`, which `filepath.IsAbs` treats as
absolute there. The mapping onto filesystem names belongs next to it.

`shell.Glob` drops its `filepath.ToSlash` adapters, both on the paths given
to its `fs.FS` and on its results, and passes its `fs.FS` to `expand` as-is.

### Case-sensitive variables

Variables are case-sensitive on Windows like on any other platform. v3
matches every name case-insensitively, so that `for path in *` overwrites
`PATH` (#772). No other shell on Windows does that: Cygwin, MSYS2, and
busybox-w32 rename variables once, when taking them from the OS, and are
case-sensitive from then on.

Like Cygwin and MSYS2, `ListEnviron` upper-cases a fixed list of names on
Windows, such as `Path` to `PATH`, along with `TEMP`, `TMP`, `COMSPEC`, and
`SYSTEMROOT`. Any other name keeps its case (#1232), unlike in busybox-w32,
which upper-cases them all. Names are not restored when running a program;
`os/exec` already drops entries which differ only in case, keeping the last.
A variable then has one name, so the interpreter's internal `namedVariable`
and its `normalize` method go away, and we do not add a `Name` field to
`Variable` as v3 meant to.

## 6. Parsing without blocking on input

The parser pulls its input from an `io.Reader` and keeps its state on the Go
call stack, so it can only wait for more input by blocking in `Read`.
`InteractiveSeq` relies on that: it reports an incomplete statement from
inside `Read`, and `Parser.Incomplete` is only safe to call while the parser
is blocked on a read.

A host which cannot block has no way to use it. JavaScript is the main
case: a Go function called from the event loop via `syscall/js` deadlocks
if it blocks, so a browser terminal or an editor extension built on js/wasm
cannot wait for the next line inside `Read`. The same goes for WASI
reactors, C callers via cgo, and editors which parse on every keystroke.
They need to hand the parser the input they have, and get control back
with the statements completed so far and whether the rest is incomplete.

Add a push API which never blocks, where the names are up for discussion:

```go
// Feed parses src after any input left incomplete by earlier calls,
// returning the statements which are now complete.
func (p *Parser) Feed(src []byte) ([]*AndOr, error)

// Incomplete reports whether the input fed so far
// ends in the middle of a statement, such as in an open quote,
// after `&&`, or before a heredoc's closing word.
func (p *Parser) Incomplete() bool
```

- It is built on the existing parser rather than a rewrite: the parser keeps
  the input fed since the last complete statement, parses it again from the
  start with the end of the input treated as EOF, and treats an incomplete
  result, the `io.ErrUnexpectedEOF` of [section 7](#7-exit-status-and-errors),
  as a wait for more input. Positions continue across calls via a starting
  offset and line. Parsing again only costs time proportional to a single
  incomplete statement each time, a few lines for interactive input. A
  resumable state machine would avoid that, but means rewriting the
  recursive descent parser; only consider it if measurements call for it.
- `InteractiveSeq` becomes a loop over `Feed` which reads lines, and
  `Incomplete` is safe to call at any time.
- `StmtsSeq` with an `io.Reader` stays for scripts, so that callers can run
  statements as they are read, as Bash does; this is what keeps
  self-extracting scripts with data after `exit` working.
- The two-layer parsing in [section 2](#2-parsing-expansions-in-two-layers)
  helps here too: the first layer only needs to find where an expansion
  ends, which keeps what counts as an incomplete statement simple and the
  same as in Bash.

## 7. Exit status and errors

- Replace `ExitStatus` with the `ExitError` struct which v3 added for
  handlers, together with `Exit` and `Fatal`. `Run` returns it for any
  non-zero result, so callers recover the code with `errors.AsType` and its
  `Status` method, as with `exec.ExitError`. Unlike a `uint8`, the struct can
  grow to report the cause of a fatal exit. Remove the deprecated
  `NewExitStatus` and `IsExitStatus` along with it.
- In v3 an `ExitError` always exits the shell, and a handler fails a command
  by returning an `ExitStatus`. With one type, there are three constructors:
  a new one to fail the command with a status, `Exit` to exit the shell like
  the builtin, and `Fatal` to halt it with a cause.
- Keep `Runner.Exited`. It cannot move to the error, as `Run` returns nil
  after `exit 0`, which is when an interactive caller needs it.
- Error types are returned as pointers and have pointer receivers, like
  `*fs.PathError`, so that there is one type to look for with
  `errors.AsType`. v3 returns `syntax.ParseError` and `syntax.LangError` as
  values but `*syntax.QuoteError` as a pointer. The same goes for
  `expand.UnsetParameterError` and `expand.UnexpectedCommandError`, and
  `pattern.SyntaxError`.
- Remove `syntax.IsIncomplete` in favor of `errors.Is` with
  `io.ErrUnexpectedEOF`, which an incomplete `ParseError` unwraps to (#736).
  Errors from readers, handlers, and callbacks are wrapped rather than
  flattened into text. Filesystems and handlers may return wrapped
  `*fs.PathError` values, and the interpreter unwraps them.

## 8. Syntax tree

### AND-OR lists instead of Stmt

v3 uses `Stmt` at every level of the grammar. A `Stmt` holds a command with
its redirections, `!`, and a terminator like `&`, and the operands of
`BinaryCmd` are `Stmt` too, for both `&&` and `|`. In the POSIX grammar, and
in how Bash behaves, each of those belongs to a different level:

- A list is a sequence of AND-OR lists, each terminated by `;` or `&`, so
  `a && b &` runs the whole AND-OR list in the background. POSIX puts it
  that way itself: "If an AND-OR list is terminated by the control operator
  `&`". Zsh calls AND-OR lists sublists, each "terminated by" `;`, `&`,
  `&|`, or `&!`.
- An AND-OR list joins pipelines with `&&` and `||`.
- A pipeline joins commands with `|`, and `!` and `time` apply to it, so
  `! a && b` only negates `a`.
- A command carries its own redirections, so `{ a; } >f | b` only
  redirects the brace group.

As one type serves every level, v3 can represent `&` on a pipeline element
or a function body, and `!` on an operand of `|`. Its parser also rejects
`time ! false`, which Bash and mksh accept, and accepts `f() ! false`, which
Bash rejects; both can be fixed in v3 already. Bash's own `COMMAND` struct in
`command.h` is just as uniform, with flags for `!`, `time`, and `&` next to
its redirections, but it is built for executing commands. Our tree is mainly
read by formatters and linters, which are better served by the grammar's
levels.

So each level gets its own node:

- `AndOr` replaces `Stmt` as the unit of a list, as well as `BinaryCmd`
  for `&&` and `||`, since a terminated AND-OR list is exactly what a `Stmt`
  represents at the list level. It holds its pipelines or commands as a
  flat `Cmds` list of `Command` values, and the `&&` or `||` operators
  between them as a separate `Ops` list of operators with their positions,
  one shorter. Then comes its terminator, with its position.
  `Background`, `Coprocess`, and `Disown` become a single terminator field.
  `AndOr` is not a `Command`, so it cannot nest inside `Cmds`.
- Comments stay in one position-sorted `Comments` list on each `AndOr`, as
  on `Stmt` today: those before it, after an operator as in `a &&  # c`,
  inside the header of a compound command below the list level, as in
  `a && for i in x  # c` with `do` on the next line, and after its
  terminator. The printer already splits such a list by position. Per-node
  comment fields cannot cover the headers of every compound command, which
  is where v3 loses comments today: `case x  # c` with `in` on the next
  line prints the comment after the first pattern, and `[[ a  # c` with
  `&& b ]]` on the next line moves it after the `&&` (#1019).
  The fields holding a list, such as `Block.Stmts` and `Script.Stmts`, are
  renamed to `List`, after POSIX's `compound_list`.
- `Pipeline` replaces `BinaryCmd` for `|` and `|&`, with the same `Cmds`
  and `Ops` lists, and holds the positions of `!` and `time`, replacing
  `Stmt.Negated` and `TimeClause`. Positions rather than booleans keep
  `time ! false` and `! time false` apart, so the printer keeps the order
  as written. Flat lists match Bash's left associativity and keep long
  chains from nesting deeply.
- A `Pipeline` may hold no commands: a lone `!` is valid in Bash and Zsh,
  and a lone `time` in Bash, mksh, and Zsh. So `len(Ops)` is
  `max(len(Cmds)-1, 0)`. `! !` stays rejected, as Bash and mksh cancel the
  two out while Zsh does not.
- In mksh and Zsh, `time` can also start a later element of a pipeline, as
  in `a | time b | c`, which times `b | c`; mksh does the same with `!`.
  These are a `Pipeline` as the last element of another `Pipeline`, only
  valid in those dialects. In Bash, `time` after `|` is a plain command
  word, which v3 gets wrong.
- Redirections move onto commands. Simple commands get a `Redirs` field, as
  in POSIX's `simple_command`, and so do compound commands, as in
  `compound_command redirect_list`.
- A lone assignment like `foo=bar` is a simple command with only
  assignments, and a lone `>f` one with only a redirection, as in POSIX,
  where "if no command name results", the assignments affect the current
  shell. So every element of an `AndOr` or `Pipeline` is a real command,
  never nil.
- A `Pipeline` only appears with more than one command, `!`, or `time`, so
  `echo foo;` is an `AndOr` holding one `CallExpr`. Code reaches it as
  `andOr.Cmds[0]` rather than v3's `stmt.Cmd`, a slice index but no extra
  node, and code which ranges over `Cmds` also handles `a && b`, which a
  type switch on v3's `stmt.Cmd` would miss inside a `BinaryCmd`.
- Positions which held a `Stmt` below the list level hold a `Command`
  instead: `FuncDecl.Body`, which as a compound command has its own
  redirections, applied on each call; `CoprocClause.Stmt`, renamed to
  `Body`; and `TestDecl.Body`. Bash requires a compound command as a
  function body, but dash, mksh, and Zsh accept `f() echo hi`, and mksh
  also accepts `f() ! a | b`. Zsh's `coproc` takes a whole pipeline, as in
  `coproc a | b`, which v3 does not parse with `LangZsh`, while Bash's
  takes a single command.

The tree gets no deeper for common code, and flatter for some, counting
the nodes between a list and the command node in it:

| Code | v3 | v4 |
| --- | --- | --- |
| `echo foo`, `cmd >f`, `cmd &`, `{ a; } >f` | 2 | 2 |
| `a && b`, to reach `b` | 4 | 2 |
| `a \| b`, to reach `b` | 4 | 3 |
| `a \| b \| c`, to reach `a` | 6 | 3 |
| `time cmd` | 4 | 3 |
| `! cmd` | 2 | 3 |
| `f() { cmd; }`, to reach `cmd` | 6 | 5 |
| `coproc cmd` | 4 | 3 |

Only a negated single command gets deeper, as `!` belongs to a `Pipeline`,
which a type switch has to handle for `a | b` anyway. Elsewhere in the
tree, `IfClause` reaches its `else` body and `ForClause` its words one node
sooner, without `Else` holding an `IfClause` nor `Loop` holding a
`WordIter`. Subscripts gain a node: `${a[i]}`, `a[i]=x`, and `([k]=v)` reach
their word via a `Subscript`, which holds the brackets' positions, as v3's
`FlagsArithm` already does for Zsh.

The cost is that every walker which reads `Stmt` or follows `BinaryCmd`
changes, that about a dozen compound command types get a `Redirs` field,
and that `interp` and the printer find redirections per command type rather
than in one place. The `Stmt` name goes away with it, which leaves no
Go-style node names in the tree.

The types cannot express every rule, so the docs state them and the
printer rejects trees which break them: the length of `Ops`, a `Pipeline`
directly inside `Pipeline.Cmds` outside the mksh and Zsh form above, and a
`Pipeline` with one command and neither `!` nor `time`. A list of
elements, each holding an operator and a command, would make the first
rule structural and easier for `typedjson` readers, at the cost of
`Cmds[0].Cmd` for the common case.

### Nodes at the wrong level

Besides `Stmt` and `BinaryCmd`, checked against Bash's `command.h`, the
POSIX grammar, and what Bash, mksh, and Zsh accept:

- `ForClause` covers word lists and C-style headers via its `Loop`
  interface, so `select ((;;))` can be represented. Bash has separate
  `FOR_COM` and `ARITH_FOR_COM` types, sharing only the body. Split out an
  `ArithmFor` command which absorbs `CStyleLoop`, keep `ForClause` for
  word lists with its `for`, `select`, or `foreach` keyword, and drop the
  `Loop` interface, folding `WordIter` into `ForClause`.
- `DeclClause.Args` is a list of `Assign`, so options like `-x`, quoted
  words like `"b=1"`, and expansions like `$c` all become naked assignments
  with no name. Bash keeps them as words and only flags unquoted
  `name=value` words as assignments. Make the field a list of either words
  or assignments, and drop `Assign.Naked`, which only exists for this.
- `IfClause` represents `elif` as a nested `IfClause`, like Bash does, but
  also `else`, as an `IfClause` with no condition. Bash's `else` is a plain
  command list. A nested `IfClause` is also a command, so with redirections
  on commands it would get a `Redirs` field which no shell allows. Give
  `IfClause` a flat list of `elif` branches, each with its position,
  condition, and body, and the `else` body with its position. Each branch
  keeps the comments before the next keyword, which v3 splits between
  `Last` and `ThenLast` by column.
- `TryClause` holds two `Block` nodes, each a command, which would also get
  redirections; Zsh rejects one between the first block and `always`. Give
  it two lists with the braces' positions instead.
- `DeclClause` and `LetClause` are commands which take prefix assignments
  and redirections like simple commands do, as in `a=1 let b=(1+2)` and
  `>f declare x`, but v3 has `DeclClause.Assigns` only, and makes
  `a=1 let x` a `CallExpr`, so `a=1 let b=(1+2)` fails to parse. Give both
  the same `Assigns` and `Redirs` fields as `SimpleCmd`. Bash's own tree has
  no separate nodes, only a simple command with flags on its words, so
  consider merging both into `SimpleCmd`, whose arguments would then be
  words or assignments.
- `Redirect.N` holds both a file descriptor number and a `{varname}` with
  its braces as one literal, so `exec {a[$i]}>f` cannot be represented: v3
  parses `{a[$i]}` as an argument, and prints `{a[$i]} >f`, which Bash runs
  as a command named `{a[2]}`. Give `Redirect` a separate variable field,
  holding a name and an optional `Subscript`, as Bash's `REDIRECT` holds
  either a number or a word.
- `ArrayElem` cannot append, as in `a=([0]=1 [0]+=2)`, which Bash and Zsh
  accept and v3 rejects. Give it an append flag, and both it and `Assign`
  the position of their `=` or `+=`; `Assign.End` is one column short for
  `a+=` today.

Checked and fine at their level: `Redirect`, which holds the here-document
body; `CoprocClause`, whose name is a word, as Bash expands `coproc $n`;
and `Subshell`, `Block`, `WhileClause`, `RepeatClause`, `CaseClause`,
`CaseItem` with the `;;`, `;&`, `;;&`, and `;|` operators, `TestClause`
including its `=~` operands, `ArithmCmd`, `CmdSubst`, `ProcSubst`,
`Assign`, `ArrayExpr`, and `ArrayElem`. Comments stay attached to nodes as
in v3, rather than moving to one list on the file like `go/ast` does, which
would not give the comments inside command headers a better home.

### Names in shell terms

Some node names come from Go's `go/ast` rather than from shells, such as
`File`, `CallExpr`, and `FuncDecl`, or are terms which shell documentation
never uses, such as `Block` and `CStyleLoop`. Name them after the POSIX
specification and its grammar, the Bash and Zsh manuals, and Bash's own
source instead, which is what users of the package read alongside it.

Keep names short. Most v3 names are already shell terms in a short form,
such as `Lit`, `Word`, `SglQuoted`, `DblQuoted`, `CmdSubst`, `ProcSubst`,
`ParamExp`, `ArithmExp`, `BraceExp`, `Assign`, and `Redirect`, and they
stay. So do the names which follow the POSIX grammar, such as `IfClause`,
`WhileClause`, `ForClause`, `CaseClause`, `CaseItem`, and `Subshell`, the
other `Clause` nodes, and the test expressions, as `test` is
the shell's own term. Field names and operator constants keep their short
forms too.

| v3 | v4 | Term from |
| --- | --- | --- |
| `File` | `Script` | "shell script"; POSIX calls it a `program` |
| `CallExpr` | `SimpleCmd` | POSIX "simple command" |
| `FuncDecl` | `FuncDef` | POSIX "function definition"; Bash's `FUNCTION_DEF` |
| `Block` | `BraceGroup` | POSIX `brace_group` |
| `Stmt` and `BinaryCmd` | `AndOr` and `Pipeline` | POSIX "AND-OR list" and "pipeline"; Zsh "sublist" |
| `CStyleLoop` | `ArithmFor`, as a command | Bash's `ARITH_FOR_COM`, `for (( ))` |
| `ArrayExpr` | `Array` | Bash's compound array assignment |
| `TestDecl` | `BatsTest` | Bats `@test` |

The `Command` interface keeps its name, as POSIX defines exactly what it
holds: "A command is one of the following": a simple command, a pipeline, a
list, a compound command, or a function definition, and its grammar's
`command` production is the same union. Zsh has no umbrella term, only
simple and complex commands. Other names like `Construct` do not fit: POSIX
and Zsh only use "construct" informally, for compound commands like loops
and conditionals.

- `Slice`, `Replace`, and `Expansion` get short names from the Bash manual,
  such as `Substr` for `Slice`, after "substring expansion", and `PatSubst`
  for `Replace`, after "pattern substitution". The arithmetic expression
  types keep their names, except for their `ArithmExpr` interface, which
  differs from the `ArithmExp` node by one letter; as it moves to the
  second layer in [section 2](#2-parsing-expansions-in-two-layers) anyway,
  rename it, for example to `Arithm`.
- These renames touch every importer of `syntax` and the `typedjson` output,
  so they land last, with the other renames; see [Process](#process).

### Enumerations instead of exclusive fields

Replace runs of mutually exclusive booleans with a single enumeration field,
so that invalid combinations cannot be represented and a new form does not
need yet another field.

- The loops have the most: their keyword (`for`, `select`, or `foreach` in
  `ForClause`, and `while` or `until` in `WhileClause`) and the form of their
  body (`do` and `done`, braces, `end`, or zsh's short form, shared by
  `ForClause`, `ArithmFor`, `WhileClause`, and `RepeatClause`, perhaps in a
  struct holding the body too). This also tells a `foreach` loop with a `do`
  body apart from a `for` loop, which v3 cannot. A short body holds an
  AND-OR list, not a command, as Zsh runs `for x (a b) echo $x && echo y`
  as one body. Zsh also has brace and short forms of `if`, as in
  `if [[ -n x ]] echo short`, and a brace form of `case`, as in
  `case a { a) echo ca ;; }`, which v3 rejects; the same enumeration
  covers those, absorbing `CaseClause.Braces`, so that adding them later is
  not another breaking change.
- `ParamExp`: replace `Excl`, `Length`, `Width`, and `IsSet` with a single
  operator token, which also does away with the unclear name `Excl`.
  Consider joining `Modifiers`, `Slice`, `Repl`, `Exp`, and `Names` into a
  single expansion field or type, as only one of them can be set and the
  flat structure takes up more space.
- `FuncDecl.RsrvWord` and `Parens`, where both being false is invalid.
- `AndOr`: its terminator, replacing `Stmt.Background`, `Coprocess`, and
  `Disown`.
- `Pipeline`: its `time` form: none, `time`, `time -p`, and the forms with
  `--`, which Bash treats as part of the keyword and v3 runs as a command.
- `CmdSubst.Backquotes`, `TempFile`, and `ReplyVar`, naming the latter two
  after what they mean rather than how mksh implements them.
- `ArithmExp.Bracket`, for the deprecated `$[ ]`.

### Other node changes

- `FuncDecl`, and `ForClause` with `WordIter` folded into it: join `Name`
  and `Names` into one field, even if it is mildly annoying to non-Zsh
  users. Consider a separate node for Zsh anonymous functions, which run
  immediately with `Args` rather than declaring anything, so that a
  function definition always has a name.
- Here-documents are the one place where a child lies outside its
  parent's range, as the body follows the line. v3 extends the body's
  `Lit` to the closing word, so a `Stmt` holding `cat <<EOF && echo hi`
  ends past its parent `BinaryCmd`, and `Redirect.End` covers the closing
  word only when the body is not empty. With redirections on commands, a
  command ending after the body would also overlap the next element of a
  pipeline. Instead, `Redirect.End` is the end of the delimiter word, the
  body word ends at its last newline, and `ClosePos` gives the closing
  word; only lists and `Script` take the maximum over their children.
- Record the positions which tools need to point at, and take every end
  position from the lexer rather than adding a keyword's length, which is
  wrong across escaped newlines, as in `f\` followed by `i` on the next
  line. The parentheses of `FuncDef`, the `)` and `|` of a `CaseItem`, `-p`
  after `time`, and the operators of `ParamExp` and the second-layer
  types have no positions today, and a `CaseItem` with no commands and no
  `;;` has an invalid end.
- Make clear which node fields are required, meaning never nil in a parsed
  tree, like `Redirect.Word`, unlike `ArrayElem.Index` for `(x y)` (#374),
  the words of [section 2](#2-parsing-expansions-in-two-layers) whose
  contents can be empty, and `Pipeline.Cmds`.
  The Go types should say so, either with value types where a pointer is
  only used for consistency, like `CaseClause.Word`, or a doc convention
  that `TestSchema` can read. `schema.cue` marks the same fields as
  required, and `TestSchema` checks that both agree.
- `Pos`: expose `Offset`, `Line`, and `Col` as `int64` rather than `uint`, so
  that the internal bit packing can change later and `NewPos` can report
  overflows to the caller. A plain `int` like in `go/token` would not do, as
  on 32-bit platforms it cannot hold the offsets past 2GiB which `Pos`
  supports today.
- `Comment` and other nodes with `Pos` fields are fine; nothing to change.

### Fixes which can land in v3

These bugs, found while checking the tree against the shells, need no
breaking API change, so they land in v3 first:

- Accept `time ! false`, `time --`, and a lone `!`; reject `f() ! false`
  for Bash; parse `time` after `|` as a command word for Bash.
- Run `((echo a); (echo b))` as nested subshells, as Bash does.
- Parse zsh's `coproc`, which takes a pipeline.
- Accept `a=1 let b=(1+2)`, `$(( ))`, `cat <<$x`, and `a=([0]+=2)`.
- Keep quotes and expansions inside extended globs, so that
  `x=a; case a in @($x|b))` matches.
- Print `exec {a[$i]}>f` without changing its meaning.
- Keep the closing line's leading tab out of a `<<-` body.
- Keep the comments in `case x  # c` and `[[ a  # c` where they were (#1019).
- Fix the invalid end of an empty `CaseItem`, the end of `a+=`, and ends
  after escaped newlines.
- Evaluate `[[ 1+1 -eq 2 ]]` as arithmetic in `interp`, and treat
  `$(( '1' + 1 ))` as an error.

### syntax/typedjson

These change the JSON produced by `shfmt --to-json`, so they must land with
the CLI changes in [section 10](#10-formatter-and-shfmt).

- Give the derived fields `Type`, `Pos`, and `End` names which cannot collide
  with real node fields, such as `_type`, `_pos`, and `_end`.
- Consider encoding recovered positions, as they still carry information.
- Update the JSON schema in `schema.cue` (#967) along with these changes, the
  node renames, and the smaller tree from the two-layer parsing.

## 9. Dialects

- Rename `LangVariant` to `Dialect`, and `Variant` to `Dialect` or similar
  (#735).
- Make the dialect type an unsigned bitset, `uint32`, since it is already used
  as one internally. Leave the zero value unset rather than an alias for Bash,
  and drop the `langBashLegacy` special case. An unset dialect in parser
  options selects the default, Bash, so that the zero options remain useful;
  anywhere else, such as `Quote`, it is an error.
- Remove `LangAuto`, which is not a dialect: the parser panics on it, and only
  `shfmt` uses it. `shfmt` keeps accepting `auto` via its own flag type.
  Consider exporting its detection by filename and shebang from the package
  replacing `fileutil`; see [section 11](#fileutil).
- An invalid dialect is reported as an error by the parser rather than a
  panic when building the options.
- `LangError.Langs` becomes a single dialect bitset instead of a slice.
- `IsKeyword` takes a dialect, as it only knows about POSIX and Bash, which
  folds in the internal `isKeyword`. Perhaps offer an iterator over a
  dialect's keywords as well.
- Add `encoding.TextMarshaler` and `TextUnmarshaler` to `Dialect` next to its
  existing `flag.Value` methods, so that `shfmt` and `typedjson` share one
  representation.

## 10. Formatter and shfmt

Formatting changes reformat working code, so they are batched here so that
users see one round of diffs. #544, #658, #498, #644, #344, #1064.

### Printer options

- Remove `KeepPadding` (#658). It is flawed and buggy, conflicts with
  consistent spacing and comment alignment, and most of its users got better
  formatting without it.
- Remove `FunctionNextLine`, superseded by `BlockNextLine`, or turn it into a
  function style option (#1064); see [Open questions](#open-questions).
- Replace `SpaceRedirects` with an option to space operators and delimiters
  (#544): `(( x ))`, `<< EOF`, `( stmts )`, `<( stmts )`, `arr=( elems )`.
  Style guides choose per construct, such as Google wanting `(( x ))` but
  `$(cmd)`, and Gentoo wanting only `arr=( elems )`. So rather than one
  boolean, the option is a set of groups, and `shfmt` takes a list such as
  `--space=redirects,arrays`. The set of groups is an open question.
- `Indent` takes an `int` rather than a `uint`.

### Style changes

Deliberate style changes we can only make in a major version:

- Align continuation backslashes like comments (#498).
- Keep the continuation lines of a multi-line `case` pattern at the level of
  its first line rather than one level deeper, so that they do not blend with
  the body (#644).
- Consider a configurable continuation indent (#344) at the same time.

Land new formatting behaviors which do not need a v4 in v3 first, such as
aligning array elements (#678), so that the v4 formatting diff is as small as
possible.

### shfmt flags and EditorConfig

- Using a removed printer option, as a flag or EditorConfig property, is an
  error: `-kp` and `keep_padding`, `-fn` and `function_next_line`.
- Replace `-sr` and `space_redirects` with the new spacing option, where
  `--space=redirects` is its equivalent.
- Drop the older EditorConfig spellings `switch_case_indent` and
  `shell_variant`; v3 already accepts `case_indent` and `language_dialect`,
  so shared `.editorconfig` files can switch ahead of time.
- Remove the `-tojson` spelling in favor of `--to-json` only.
- Make `--to-json` compact by default, with `--to-json=indent` or similar for
  the current output.
- Promote `--exp.recover` to a stable flag, perhaps renamed to
  `--recover-errors`, also as an EditorConfig property.
- Consider including hidden files when `--detect` is not the default mode.
- Publish the `v4` Docker tag; `v3` stays pinned to the maintenance branch.

## 11. Smaller changes by package

The remaining changes which are not pure renames or removals; those are in
the [table below](#renames-and-removals).

### syntax

- Drop the callback forms `Parser.Stmts`, `Parser.Interactive`, and
  `Parser.Words`, and rename the `Seq` variants to take their names.
- Keep `Walk` for callers who need pruning; `Preorder` already covers the
  iterator case.
- Operators gained `TextUnmarshaler` in v3.14; add the marshaler side.

### expand

- Replace the functions taking a `*Config` with methods on an `Expander` built
  from a `Config`, which holds the scratch state for expanding and is not safe
  for concurrent use, like `syntax.Parser`. v3 keeps that state in a
  `sync.Pool`, as a `Config` is shared and the state escapes to the heap; an
  `Expander` reused by its owner, such as one per `interp.Runner`, needs no
  pool nor allocations. It is also where the second-layer parsing results
  are cached. `Config` stays a plain struct of options which is never
  modified.
- `Config.ReadDir` and `ReadDir2` are replaced by an `FS fs.FS` field, the
  same filesystem value as the interpreter's, with names mapped from the
  shell's paths as in [section 1](#filesystems-as-iofs-extended-by-fsx).
- The `Config` callbacks `CmdSubst` and `ProcSubst` take a
  `context.Context`, as do the expansion methods on `Expander`. The
  interpreter no longer needs to stash a context in the `Runner` for them.
- Pass the nesting depth to `CmdSubst` explicitly, rather than via the writer
  implementing `internal.NestingWriter`.
- `Arithm` and related APIs return `int64` regardless of platform, matching
  Bash, which uses `intmax_t` even on 32-bit systems.
- `Braces` is removed; `BracesSeq` takes its name.
- `Fields` and `FieldsSeq`: keep both, since the slice form is the common case,
  but name them consistently with the parser iterators.
- `Literal` needs a clearer name. It expands a word into a single string
  without field splitting or globbing, so nothing about it is literal, and the
  name suggests the unexpanded `syntax.Lit`. It serves many contexts, such as
  test operands, case words, and redirections, so unlike `Document`, `Pattern`,
  and `AssignValue`, its name should describe the result rather than a
  context. Candidates are `Field`, pairing with `Fields`, and `String`.

### pattern

- Flip `NoGlobStar` to an opt-in `GlobStar`, matching Bash.
- Flip `EntireString` to an opt-out `PartialMatch`; forgetting `EntireString`
  has caused subtle bugs repeatedly.
- Drop the unused `Mode` parameter from `HasMeta` and `QuoteMeta`.
- Make `Mode` a `uint32` rather than a `uint`, like the dialect bitset.

### fileutil

- Rename the package (#734); `shebang` or `script` describe what it does.
- `Shebang` reports the command of any shebang line with its arguments,
  such as `bash -x` or `python`, rather than the name of a known shell
  (#846). Matching a shell moves to the dialect detection, which may also
  learn the `# shellcheck shell=` directive (#1151).

### shell

The package stays as the simple Bash-flavored entry point; only `Glob`
changes, as described in [section 5](#one-path-model).

## Renames and removals

The mechanical part of the migration guide. Where a v3 symbol is replaced by
a design change above, the section is linked instead.

| Package | v3 | v4 |
| --- | --- | --- |
| `syntax` | node types such as `CallExpr` and `File` | names in shell terms; see [section 8](#names-in-shell-terms) |
| `syntax` | `LangVariant`, `Variant` | `Dialect` (#735) |
| `syntax` | `LangAuto` | removed; `shfmt` only |
| `syntax` | `AndArit`, `OrArit` | `AndBool`, `OrBool`, like the other logical operators |
| `syntax` | `RdrAll` | `RdrClob` |
| `syntax` | `IsIncomplete` | `errors.Is(err, io.ErrUnexpectedEOF)` |
| `syntax` | `Parser.Stmts`, `Interactive`, `Words` | the `Seq` methods, under these names |
| `syntax` | `KeepPadding` | removed (#658) |
| `syntax` | `FunctionNextLine` | `BlockNextLine`, or a function style (#1064) |
| `syntax` | `SpaceRedirects` | the spacing option (#544) |
| `syntax` | `SwitchCaseIndent` | `CaseIndent` field |
| `syntax` | `ArithmExpr` nodes, `Slice`, `Replace`, `Expansion` | second-layer types; see [section 2](#2-parsing-expansions-in-two-layers) |
| `syntax` | `FlagsArithm` | `Subscript` |
| `syntax` | `Stmt`, `BinaryCmd` | `AndOr` and `Pipeline`, with flat lists |
| `syntax` | `TimeClause`, `Stmt.Negated` | fields on `Pipeline` |
| `syntax` | `Stmt.Redirs` | a `Redirs` field on each command |
| `syntax` | `Stmt.Background`, `Coprocess`, `Disown` | a terminator field on `AndOr` |
| `syntax` | fields named `Stmts`, such as `Block.Stmts` | `List` |
| `syntax` | `ForClause.Loop`, `Loop`, `WordIter`, `CStyleLoop` | `ForClause` fields and an `ArithmFor` command |
| `syntax` | `Assign.Naked` | words in `DeclClause.Args` |
| `syntax` | `IfClause` for `elif` and `else` | `elif` branches and an `else` body on `IfClause` |
| `syntax` | `TryClause.Try`, `Always` as `Block` | lists |
| `syntax` | `Redirect.N` for `{varname}` | a variable field on `Redirect` |
| `syntax` | `CoprocClause.Stmt` | `CoprocClause.Body` |
| `syntax` | `ExtGlob` | word parts |
| `syntax` | `ParamExp.Excl` and friends | an operator token |
| `syntax` | `ParserOption`, `PrinterOption` | `ParserOptions`, `PrinterOptions` (#801) |
| `expand` | `Config.ReadDir`, `Config.ReadDir2` | `Config.FS` |
| `expand` | `Braces` | `BracesSeq`, under this name |
| `expand` | `Unset` | `Unknown` |
| `expand` | `KeepValue` | split `WriteEnviron` operations |
| `expand` | `Environ.Each` | `Environ.All` |
| `expand` | `Literal` | a clearer name, such as `Field` |
| `interp` | `HandlerCtx`, `WithHandlerContext` | a `HandlerContext` parameter (#440) |
| `interp` | `ExecHandler`, `CallHandler`, `DefaultExecHandler` | `ExecHandlers` and `next` |
| `interp` | `HandlerContext.Builtin` | `HandlerContext.Command` |
| `interp` | `OpenHandler`, `StatHandler`, `AccessHandler` | an `fs.FS` option, with `fsx` for writes |
| `interp` | `ReadDirHandler`, `ReadDirHandler2`, and their funcs | an `fs.FS` option |
| `interp` | `LookPath` | `LookPathDir`, under this name |
| `interp` | `ExitStatus`, `NewExitStatus`, `IsExitStatus` | `ExitError` |
| `interp` | `Runner.Vars`, `Runner.Funcs` | read-only accessors (#822) |
| `interp` | `Runner.Env`, `Dir`, `Params` fields | unexported, with accessors |
| `interp` | `Params` option | `PosixOpts` and positional parameters |
| `interp` | `Runner.Subshell` | `Runner.Clone` |
| `interp` | `RunnerOption` | an options struct (#801) |
| `pattern` | `NoGlobStar` | `GlobStar`, flipped |
| `pattern` | `EntireString` | `PartialMatch`, flipped |
| `pattern` | `NoGlobCase` | `CaseInsensitive` |
| `fileutil` | the package | `shebang` or `script` (#734) |
| `fileutil` | `HasShebang` | `Shebang` |
| `fileutil` | `CouldBeScript` | `CouldBeScript2`, under this name |
| `shfmt` | `-tojson` | `--to-json` |
| `shfmt` | `-kp`, `-fn`, `-sr` | removed; `--space` replaces `-sr` |
| `shfmt` | `switch_case_indent`, `shell_variant` | `case_indent`, `language_dialect` |

## Silent behavior changes

Most of the changes above break the build of a v3 user, who then looks at the
migration guide. These do not: the code still compiles, or the script still
runs, but behaves differently. The guide lists them first.

- `pattern`: a zero `Mode` matches the entire string rather than part of it,
  and no longer supports `**`.
- `syntax`: a zero dialect is unset rather than Bash.
- `syntax`: syntax errors in arithmetic, in subscripts, and in the operands
  of parameter expansions no longer fail the parse; `interp` reports them
  when the expansion runs, like Bash. Scripts which v3 rejects, such as
  `$(( $x 2 ))`, are parsed and run.
- `syntax`: Bash and mksh subscripts are words rather than arithmetic
  expressions, like Zsh subscripts already are in v3.
- `syntax`: `Redirect.End` includes a here-document's closing word.
- `fileutil`: `Shebang` returns the whole command, and for any program.
- `interp`, `expand`: on Windows, variable names are case-sensitive, and
  only a few names like `Path` are upper-cased.
- `interp`: exec middlewares run for functions and builtins too.
- `interp`: an error returned by a handler fails the command rather than
  halting the shell.
- `interp`: a script without a shebang line runs with the handlers and
  filesystem of its `Runner` rather than the default ones.
- `interp`: positional parameters starting with `-` or `+` no longer set
  shell options.
- `interp`: `/dev/stdin`, `/dev/stdout`, `/dev/stderr`, `/dev/fd/N`, and
  `/dev/null` in redirections never reach the filesystem.
- `syntax`, `expand`: errors are pointers, so looking for a value type such
  as `syntax.ParseError` via `errors.As` compiles but never matches.
- `interp`, `expand`: on Windows, paths use slashes, including `PWD` and
  glob results.
- `shfmt`: `--to-json` output is compact, uses different type and field
  names, and holds words where v3 had arithmetic and expansion nodes.

## Conventions

The language and library changes since v3 was designed, and the rules which
the items above follow across the module.

- **`io/fs`** (Go 1.16, #630), **with `fsx` for writes.** A filesystem is an
  `fs.FS`, with writes and anything else beyond reading found by type
  assertion, using the interfaces from `charm.land/turtle/fsx` where they
  exist and our own only where they do not, like `AccessFS`. The shell keeps
  its own absolute path model, with `..` and volumes, and maps it onto
  `fs.ValidPath` names at the filesystem boundary; see
  [section 1](#filesystems-as-iofs-extended-by-fsx). We use the `io/fs`
  types `fs.DirEntry`, `fs.FileInfo`, and `fs.FileMode`, and remove the
  older APIs listing directories as `fs.FileInfo`.
- **`os.Root`** (Go 1.24), via `fsx.RootFS`, is how a filesystem is confined
  to a directory; we do not wrap it ourselves.
- **Iterators** (Go 1.23). Every callback-with-bool API becomes an
  `iter.Seq` or `iter.Seq2`: `Environ.Each`, the parser's `Stmts`,
  `Interactive`, and `Words`, `expand.Braces`, and the new read-only accessors
  on `Runner`. `iter.Seq2[T, error]` is the error-reporting convention for
  iterators across the module.
- **Generics** (Go 1.18). Little of the public API benefits; the AST is an
  interface hierarchy and stays one. Internally they already serve small
  helpers in the lexer, which is about the right scale. Do not add generic
  option or node types.
- **`errors.AsType` and error wrapping** (Go 1.26). Error types are pointers,
  found with `errors.AsType`, and wrap their causes; see
  [section 7](#7-exit-status-and-errors).
- **`encoding.TextMarshaler`.** Enumerations exposed as text, such as
  operators and `Dialect`, implement both the marshaler and unmarshaler.
- **Integer types.** Arithmetic results, array indices, and positions use
  `int64` in public APIs, as their range must not depend on the platform.
  Lengths and counts of what is held in memory, such as an indent width or a
  number of fields, stay `int`. Unsigned types are only used with a fixed
  size and where no arithmetic happens: `uint32` for the bitsets `Dialect`,
  `pattern.Mode`, and `AccessMode`, and `uint8` for the enumerations
  `OptState` and `ValueKind`. The platform-dependent `uint` is gone from
  `Pos`, `Indent`, and `pattern.Mode`, its three uses in v3.
- **Options structs** (#801). Configuration is a struct whose zero fields are
  the defaults; see [section 3](#3-options-structs-instead-of-functional-options).
- **Names from the shell.** Exported names follow the POSIX grammar and the
  Bash manual rather than Go's own AST, in their short forms; see
  [section 8](#names-in-shell-terms).
- **Room for additions.** The features wanted by open issues fit the new
  API without another break. More dialects such as ksh (#614) are bits in
  the `uint32`, of which five are in use. A cursor to replace nodes while
  walking (#1165) and parsing without building a tree (#621) are a new
  function and method. A limit on ambiguous parsing (#686) and a single
  process mode (#171) are options fields, where the former must treat zero
  as its default.

## Process

1. **Prepare in v3.** Land any last deprecations, so that the final v3
   release already points at the v4 names where they exist. Land new
   formatting behaviors that do not need a v4, such as #678, and fixes like
   resolving `/dev/stderr` to the shell's own streams and the
   [parser fixes](#fixes-which-can-land-in-v3) from section 8. Raise the
   [known problems](#known-problems) which need `fsx` to change with its
   maintainers, such as its path names, locking in `MemoryFS`, and a v1.
2. **Cut `release-v3`.** Master becomes v4 with `module mvdan.cc/sh/v4`. v3
   keeps receiving backports for panics, build failures, and conformance fixes
   per the existing backport policy, for at least a year after v4.0.0.
3. **Land the changes in phases**, roughly:
   - remove deprecated symbols;
   - parser changes: the two layers and the push API, checked against every
     supported shell and with the fuzzers;
   - design changes: handler signatures, filesystems, options structs, exit
     status, paths, environments;
   - `shfmt` flags and EditorConfig properties;
   - formatter style changes;
   - renames: node names in shell terms, `Dialect`, `CaseInsensitive`,
     `fileutil`, and so on.

   The renames go last, shortly before the first beta. They touch the most
   lines, so landing them early would make every backport to `release-v3`
   conflict while the design work is still ongoing.
4. **Pre-release tags** `v4.0.0-alpha.N` and `-beta.N`, asking the larger
   downstream users listed in the README, such as sh-syntax and the editor
   integrations, to try them.
5. **Docs.** A `doc/migrate-v4.md` guide built from the
   [renames and removals](#renames-and-removals) and the
   [silent behavior changes](#silent-behavior-changes), a `CHANGELOG.md`
   entry with a lead paragraph, README updates including the Docker `v4` tag,
   and an updated `shfmt.1.scd`.
6. **Verify** with the same matrix used for backports, plus a churn check:
   run `shfmt` v3 and v4 over a few hundred real scripts and confirm that every
   difference is one of the listed style changes.

There is no tracking issue for v4 as a whole yet.

## Open questions

Each item is removed once it is decided and folded into the sections it
affects.

### Decisions to confirm with users

- Options structs (#801) go against the preference of a downstream
  maintainer in that issue, who likes functional options for public APIs.
  Confirm with the larger `interp` users before the first alpha.
- Case-sensitive variables on Windows reverse the direction of the v3
  changes made for #1232, which made every variable case-insensitive.
  Confirm with go-task, the main user on Windows, along with the path model,
  as v3.15 already removes backslashes typed in assignments and redirections
  like `> tmp\go.mod`, which Windows users may have relied on.
- Filesystems as `io/fs` with `fsx` replace the handlers which downstream
  sandboxes and virtual filesystems use today. Confirm with them that
  losing the context and `HandlerContext` in file operations is fine.
- A `Shebang` which works for any program is only floated in #846; decide
  whether it belongs in v4.

### Filesystems

Each of the [known problems](#known-problems) in section 1 needs an answer;
these are the decisions among them.

- Which names `fsx` implementations agree on, and whether `fsx.SystemFS`
  can be our default as-is.
- How to spell the root of a Windows volume and UNC paths like
  `//srv/share` as `fs.ValidPath` names.
- Whether `AccessFS` lives in `interp` or in `fsx`.
- Resolving `..` physically, at the cost of an `Lstat` per element and a
  race, or lexically like `cd -L`, which differs from Bash with symlinks.
- When `fsx` reaches v1, and whether its minimum Go version raises ours.

### Parsing

- Whether `shfmt` reports second-layer syntax errors in contents which do
  not depend on run-time values, such as `$((1+))`, which v3 rejects.
- Whether caching second-layer results makes run-time parsing cheap enough,
  as arithmetic in loops is common; Bash parses it on every evaluation.
- What the push API is called, and whether it lives on `Parser` or on a
  separate type for interactive use.

### API design

- What the parser's `Stmts` iterator and the `Feed` API are called, now
  that they yield `AndOr` nodes; `Parser.List` is one option.
- Whether `AndOr` and `Pipeline` hold parallel `Cmds` and `Ops` lists, or
  one list of elements each holding an operator and a command.
- Whether compound commands expose their redirections only as a field per
  type, or also via a method on the `Command` interface, so that walkers do
  not need a type switch to find them. `interp` applies redirections the
  same way for every command, which favors a method, returning nil for
  `Pipeline` and `FuncDef`.
- How options structs are passed to `syntax.Parser`, `syntax.Printer`, and
  `interp.Runner`, so that the default case stays close to the terse
  `NewParser()`.
- Which `Runner` settings can change between runs, and via which methods.
  Downstream users apply `StdIO` to an existing runner to swap its output;
  the positional parameters and directory are other candidates, the latter
  being wanted on a clone (#1125).
- Whether `builtin` and `command` run their command through the exec chain
  again, or only appear in it as themselves.
- A middleware which overrides a builtin cannot change the shell's state, as
  `HandlerContext` is read-only. Replacing `cd` or `export` is then not
  possible; decide whether that is a goal (#93).
- Builtins like `history` need the caller's help (#1401), as the history
  belongs to the line editor. Decide whether that is another handler, or
  left to a middleware which overrides the builtin.
- The name of the constructor for an `ExitError` which fails a command
  without exiting the shell.
- How much of `expand.Variable` to hide behind methods. Fields are convenient;
  methods let sparse arrays and future storage changes stay invisible.
- Whether to keep js/wasm support for the interpreter, which currently forces
  `Stdin` to be an `io.Reader` and adds in-process pipes. The parser's
  js/wasm support stays, and improves with the push API.
- The shell holds its ends of a pipeline's pipes until the whole pipeline
  finishes (#1142), so a reader sees no EOF and a writer no SIGPIPE when the
  other side stops early. Fixing it changes what scripts observe, so it
  would be a silent behavior change.

### Formatting

- Which groups the spacing option has (#544). Redirects, arrays, arithmetic,
  subshells, and heredocs were suggested, but one user wants `( foo )`
  without `$( foo )`, which share a group.
- Removing `FunctionNextLine` outright or turning it into a function style
  option (#1064), as both cannot happen.
- Whether to prefix our EditorConfig properties (#1094) while we are dropping
  the older spellings. EditorConfig has no convention for it yet.
- Which of the many formatter feature requests without a v4 dependency should
  still be batched here, so that users see one round of diffs. Not printing
  a multi-line command inline (#720) was put off as breaking in v3.

### Each "consider" above

Settle each one way or the other: exporting dialect detection, joining the
`ParamExp` expansion fields, a separate node for anonymous functions,
merging `DeclClause` and `LetClause` into `SimpleCmd`,
hiding `Variable` behind methods, a continuation indent (#344), encoding
recovered positions, and hidden files in `shfmt`.
