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
- **Behavior stays.** The interpreter keeps being confirmed against Bash byte
  for byte. Formatter output changes only where listed below, and every listed
  change is deliberate and documented in the changelog.
- **No rewrite.** The parser, printer, and interpreter internals are not being
  redesigned; v4 is about the API surface and a handful of long-standing
  design mistakes.
- **Don't use new language features for their own sake.** Iterators earn
  their place because they replace worse designs. Generics and `fs.FS`
  mostly do not; see [Conventions](#conventions).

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
  handler in a new shell which keeps the exec chain and `FileSystem` of its
  `Runner`. In v3 that shell uses the default handlers, so such a script
  escapes any sandbox which lets it run.
- Treat handler errors as non-fatal by default: the error is printed to
  standard error, the command fails with status 1, and the shell carries on.
  A handler chooses another status or stops the shell via `ExitError`; see
  [section 5](#5-exit-status-and-errors). Context cancellation remains fatal.

### A FileSystem interface

Replace `OpenHandler`, `StatHandler`, `ReadDirHandler`, `ReadDirHandler2`,
and `AccessHandler` with a single `FileSystem` interface holding four
methods, each taking a `context.Context` and a `HandlerContext`. Filesystem
operations are customized together in practice, and an interface composes by
embedding one implementation in another and overriding some methods, without
a middleware chain per operation. A virtual filesystem then cannot forget
`Access`, which is why we meant to fold it into `Stat`. `ProcSubstHandler`
stays separate.

- Paths are always absolute and cleaned before they reach the interface; v3
  passes uncleaned paths to `OpenHandlerFunc`. Export the conversion to an
  OS path, which an implementation on Windows needs before it can use `os`.
- Permissions are an `fs.FileMode`, and `Stat` keeps its parameter to follow
  symlinks rather than growing the interface with an `Lstat`.
- The interface is our own, as the standard library will not provide one:
  the proposal for writable `io/fs` interfaces, golang/go#45757, was declined
  in 2023. It stays at the four methods which the shell itself needs, using
  the open flags from `os`; utilities like `mkdir` and `rm` are programs.
- `LookPathDir` takes the name of the deprecated `LookPath`, and finds files
  via the `FileSystem` rather than `os.Stat`.
- The interpreter resolves `/dev/stdin`, `/dev/stdout`, `/dev/stderr`, and
  `/dev/fd/N` in redirections to its own streams, like Bash does, rather
  than passing them to the `FileSystem`. In v3 `echo foo >/dev/stderr`
  writes to the standard error of the process, not the one given via
  `StdIO`, and a virtual filesystem has to use the streams in
  `HandlerContext` to get it right. This can be fixed in v3 already,
  and removes one reason for a `FileSystem` to need a `HandlerContext`.

We keep the `HandlerContext` parameter for now, but could choose to remove
it. Nearly every file handler which uses one, in v3 and downstream, only does
so to join a relative path with the current directory, which absolute paths
make unnecessary. Without it, a `FileSystem` can be written, wrapped, and
tested without an interpreter, and its `ReadDir` method can be used in an
`expand.Config` as-is. The cost would be that it cannot tell which position
in the script caused an operation, nor write to the shell's standard error,
which a few downstream handlers do; it would report problems by returning
errors.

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

type FileSystem interface {
	Open(
		ctx context.Context, hc HandlerContext,
		path string, flag int, perm fs.FileMode,
	) (io.ReadWriteCloser, error)
	Stat(
		ctx context.Context, hc HandlerContext,
		path string, followSymlinks bool,
	) (fs.FileInfo, error)
	ReadDir(
		ctx context.Context, hc HandlerContext, path string,
	) ([]fs.DirEntry, error)
	Access(
		ctx context.Context, hc HandlerContext,
		path string, mode AccessMode,
	) error
}
```

### Shipped implementations

Ship two implementations of `FileSystem`: the default, which uses `os`
directly like v3, and one confined to a directory via an `*os.Root`, which
maps the shell's absolute paths onto the root. A confined filesystem is a
common request from users sandboxing scripts.

`os.Root` cannot be the only option. It is a concrete type, so it rules out
the virtual filesystems which callers implement via handlers today. It
rejects every symlink with an absolute target, such as `/dev/stdin` on
Linux, even when the root is `/`, so it cannot back an unconfined shell.
It has no counterpart to `access(2)`, and Windows needs a root per volume.

A `FileSystem` of any kind, confined or virtual, only covers the file access
done by the shell itself: redirections, globbing, `test`, `cd`, `source`, and
so on. External programs are not confined by it, so a sandbox must restrict
the exec handlers as well. Document this on the interface and on the
`os.Root` implementation.

We tried an `io/fs`-based handler set in #799 and gave up: `io/fs` has no
writes and no notion of a root with Windows volumes. It remains a poor fit
for the reasons given under [Conventions](#conventions), so we do not ship a
`FileSystem` backed by an `fs.FS` either.

## 2. Options structs instead of functional options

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
- The interpreter's handlers and `FileSystem` are fields too.
- Options are no longer applied to an existing `Runner`, which removes the
  trap of `Env` and `Dir` being silently held back until the next reset. What
  callers do change between runs, such as the standard streams, needs
  methods; see [Open questions](#open-questions).
- `context.Context` stays as the first parameter of every handler.

## 3. Variables, environments, and runner state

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

## 4. Paths and variable names on Windows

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
`expand`, `interp`, and the `FileSystem` methods use the same model, so there
is one kind of path across the module. On Unix these are the native paths.
Glob results are joined by slashes and spelled like the pattern, keeping
their root or volume prefix.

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
absolute there. The conversion to an OS path for the default `FileSystem`
belongs next to it.

`shell.Glob` drops its `filepath.ToSlash` adapters, both on the paths given
to its `fs.FS` and on its results. It keeps mapping the expanded paths onto
its `fs.FS`, treating anything outside of it as an empty directory.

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

## 5. Exit status and errors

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
  flattened into text. Handlers may return wrapped `*fs.PathError` values,
  and the interpreter unwraps them.

## 6. Syntax tree

### Subscripts as words

Subscripts become words in every dialect. Zsh and Bash both expand a
subscript like a string and only evaluate it as arithmetic at run time when
the array is indexed, so v3 already parses Zsh subscripts as words (#1233).
Parsing Bash subscripts as arithmetic mangles keys like `[tx-usecs]=1`,
rejects keys like `foo:bar`, and makes `interp` rebuild keys from the tree
via `internal/arithm.Word`, losing whitespace.

Add a `Subscript` node with `Lbrack` and `Rbrack` positions, a `Flags *Lit`
for Zsh flags like `(r)`, and a `Word *Word`. It replaces `Index` in
`ParamExp`, `Assign`, and `ArrayElem`, and `ParamExp.Subscripts` becomes
`[]*Subscript`. This removes `FlagsArithm`, the guessed closing bracket in
the `End` methods of `Assign` and `ArrayElem`, and the printer's compact
commas in `${a[1,3]}`. `interp` parses indexed subscripts as arithmetic at
run time, caching the result per node. Unlike Zsh, Bash performs quote
removal, so `["k"]` keeps a `DblQuoted` part.

### Enumerations instead of exclusive fields

Replace runs of mutually exclusive booleans with a single enumeration field,
so that invalid combinations cannot be represented and a new form does not
need yet another field.

- The loops have the most: their keyword (`for`, `select`, or `foreach` in
  `ForClause`, and `while` or `until` in `WhileClause`) and the form of their
  body (`do` and `done`, braces, `end`, or zsh's short form, shared by
  `ForClause`, `WhileClause`, and `RepeatClause`, perhaps in a struct holding
  the body too). This also tells a `foreach` loop with a `do` body apart from
  a `for` loop, which v3 cannot.
- `ParamExp`: replace `Excl`, `Length`, `Width`, and `IsSet` with a single
  operator token, which also does away with the unclear name `Excl`.
  Consider joining `Modifiers`, `Slice`, `Repl`, `Exp`, and `Names` into a
  single expansion field or type, as only one of them can be set and the flat
  structure takes up more space.
- Others are `Stmt.Background`, `Coprocess`, and `Disown`, as well as
  `CmdSubst.Backquotes`, `TempFile`, and `ReplyVar`.

### Other node changes

- `FuncDecl` and `WordIter`: join `Name` and `Names` into one field, even if
  it is mildly annoying to non-Zsh users. Consider a separate node for Zsh
  anonymous functions, which run immediately with `Args` rather than
  declaring anything, so that a `FuncDecl` always has a name.
- Keep prefix assignments in one place. `CallExpr.Assigns` and
  `DeclClause.Assigns` hold them separately, and `LetClause` has none, so
  `a=b let x` stays a `CallExpr`.
- `ExtGlob`: make extended globs opaque literals, as we did for Zsh glob
  qualifiers. The `expand` package has to stringify the node again anyway, and
  regular glob operators like `*` do not get their own nodes either.
- `Redirect.End` includes a here-document's closing word, if any.
- Make clear which node fields are required, meaning never nil in a parsed
  tree, like `BinaryCmd.X`, unlike `Stmt.Cmd` for `>f` (#374). The Go types
  should say so, either with value types where a pointer is only used for
  consistency, like `CaseClause.Word`, or a doc convention that `TestSchema`
  can read. `schema.cue` marks the same fields as required, and `TestSchema`
  checks that both agree.
- `Pos`: expose `Offset`, `Line`, and `Col` as `int64` rather than `uint`, so
  that the internal bit packing can change later and `NewPos` can report
  overflows to the caller. A plain `int` like in `go/token` would not do, as
  on 32-bit platforms it cannot hold the offsets past 2GiB which `Pos`
  supports today.
- `Comment` and other nodes with `Pos` fields are fine; nothing to change.

### syntax/typedjson

These change the JSON produced by `shfmt --to-json`, so they must land with
the CLI changes in [section 8](#8-formatter-and-shfmt).

- Give the derived fields `Type`, `Pos`, and `End` names which cannot collide
  with real node fields, such as `_type`, `_pos`, and `_end`.
- Consider encoding recovered positions, as they still carry information.
- Update the JSON schema in `schema.cue` (#967) along with these changes and
  the node changes above.

## 7. Dialects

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
  replacing `fileutil`; see [section 9](#fileutil).
- An invalid dialect is reported as an error by the parser rather than a
  panic when building the options.
- `LangError.Langs` becomes a single dialect bitset instead of a slice.
- `IsKeyword` takes a dialect, as it only knows about POSIX and Bash, which
  folds in the internal `isKeyword`. Perhaps offer an iterator over a
  dialect's keywords as well.
- Add `encoding.TextMarshaler` and `TextUnmarshaler` to `Dialect` next to its
  existing `flag.Value` methods, so that `shfmt` and `typedjson` share one
  representation.

## 8. Formatter and shfmt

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

## 9. Smaller changes by package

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
  pool nor allocations. `Config` stays a plain struct of options which is never
  modified.
- The `Config` callbacks `CmdSubst`, `ProcSubst`, and `ReadDir` take a
  `context.Context`, as do the expansion methods on `Expander`. The
  interpreter no longer needs to stash a context in the `Runner` for them.
- Pass the nesting depth to `CmdSubst` explicitly, rather than via the writer
  implementing `internal.NestingWriter`.
- `Arithm` and related APIs return `int64` regardless of platform, matching
  Bash, which uses `intmax_t` even on 32-bit systems.
- `Config.ReadDir` is removed; `ReadDir2` takes its name, and stays a function
  rather than an `fs.ReadDirFS`; see [Conventions](#conventions).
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
changes, as described in [section 4](#one-path-model).

## Renames and removals

The mechanical part of the migration guide. Where a v3 symbol is replaced by
a design change above, the section is linked instead.

| Package | v3 | v4 |
| --- | --- | --- |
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
| `syntax` | `FlagsArithm` | `Subscript` |
| `syntax` | `ParamExp.Excl` and friends | an operator token |
| `syntax` | `ParserOption`, `PrinterOption` | `ParserOptions`, `PrinterOptions` (#801) |
| `expand` | `Config.ReadDir` | `Config.ReadDir2`, under this name |
| `expand` | `Braces` | `BracesSeq`, under this name |
| `expand` | `Unset` | `Unknown` |
| `expand` | `KeepValue` | split `WriteEnviron` operations |
| `expand` | `Environ.Each` | `Environ.All` |
| `expand` | `Literal` | a clearer name, such as `Field` |
| `interp` | `HandlerCtx`, `WithHandlerContext` | a `HandlerContext` parameter (#440) |
| `interp` | `ExecHandler`, `CallHandler`, `DefaultExecHandler` | `ExecHandlers` and `next` |
| `interp` | `HandlerContext.Builtin` | `HandlerContext.Command` |
| `interp` | `OpenHandler`, `StatHandler`, `AccessHandler` | `FileSystem` |
| `interp` | `ReadDirHandler`, `ReadDirHandler2`, and their funcs | `FileSystem` |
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
- `syntax`: Bash and mksh subscripts are words rather than arithmetic
  expressions, like Zsh subscripts already are in v3. `shfmt` no longer
  normalizes the spacing in `${a[i+1]}`, and arithmetic syntax errors in a
  subscript are reported by `interp` at run time rather than by the parser.
- `syntax`: `Redirect.End` includes a here-document's closing word.
- `fileutil`: `Shebang` returns the whole command, and for any program.
- `interp`, `expand`: on Windows, variable names are case-sensitive, and
  only a few names like `Path` are upper-cased.
- `interp`: exec middlewares run for functions and builtins too.
- `interp`: an error returned by a handler fails the command rather than
  halting the shell.
- `interp`: a script without a shebang line runs with the handlers of its
  `Runner` rather than the default ones.
- `interp`: positional parameters starting with `-` or `+` no longer set
  shell options.
- `syntax`, `expand`: errors are pointers, so looking for a value type such
  as `syntax.ParseError` via `errors.As` compiles but never matches.
- `interp`, `expand`: on Windows, paths use slashes, including `PWD` and
  glob results.
- `shfmt`: `--to-json` output is compact and uses different field names.

## Conventions

The language and library changes since v3 was designed, and the rules which
the items above follow across the module.

- **`io/fs`** (Go 1.16, #630). We use its types, `fs.DirEntry`, `fs.FileInfo`,
  and `fs.FileMode`, and remove the older APIs listing directories as
  `fs.FileInfo`. We do not use `fs.FS` nor its path rules in `expand` and
  `interp`: it is read-only, takes no context, and cannot express the rooted
  and `..` paths a shell works with. `fs.ValidPath` rejects `/usr/*` and
  `../*.go`, which are everyday patterns, and resolving `..` lexically to fit
  gives the wrong directory when `$PWD` is reached via a symlink. Only
  `shell.Glob` takes an `fs.FS`, as a convenience which documents those
  limits.
- **`os.Root`** (Go 1.24). The basis for a confined `FileSystem`, but not a
  replacement for the interface; see [section 1](#shipped-implementations).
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
  [section 5](#5-exit-status-and-errors).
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
  the defaults; see [section 2](#2-options-structs-instead-of-functional-options).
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
   resolving `/dev/stderr` to the shell's own streams.
2. **Cut `release-v3`.** Master becomes v4 with `module mvdan.cc/sh/v4`. v3
   keeps receiving backports for panics, build failures, and conformance fixes
   per the existing backport policy, for at least a year after v4.0.0.
3. **Land the changes in phases**, roughly:
   - remove deprecated symbols and finish `ReadDir2`-style replacements;
   - design changes: handler signatures, options structs, exit status, paths,
     environments;
   - `shfmt` flags and EditorConfig properties;
   - formatter style changes;
   - renames: `Dialect`, `Subscript`, `CaseInsensitive`, `fileutil`, and so on.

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
- Subscripts as words for Bash and mksh cost a run-time arithmetic parse in
  `interp` and `shfmt`'s spacing of `${a[i+1]}`, as the Bash corpus has about
  four arithmetic subscripts for every associative key. Confirm that this is
  worth it.
- A `Shebang` which works for any program is only floated in #846; decide
  whether it belongs in v4.

### API design

- How options structs are passed to `syntax.Parser`, `syntax.Printer`, and
  `interp.Runner`, so that the default case stays close to the terse
  `NewParser()`.
- Which `Runner` settings can change between runs, and via which methods.
  Downstream users apply `StdIO` to an existing runner to swap its output;
  the positional parameters and directory are other candidates, the latter
  being wanted on a clone (#1125).
- Whether the `FileSystem` methods keep their `HandlerContext` parameter; see
  [section 1](#a-filesystem-interface).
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
  `Stdin` to be an `io.Reader` and adds in-process pipes.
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
`ParamExp` expansion fields, a separate node for anonymous functions, hiding
`Variable` behind methods, a continuation indent (#344), encoding recovered
positions, and hidden files in `shfmt`.
