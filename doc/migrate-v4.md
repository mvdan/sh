# Migrating from v3 to v4

This is a draft: v4 is not released, and what it changes is still being
decided in the [plan](plan-v4.md). It lists what a v3 user has to change,
and is brought up to date as each change lands.

## Silent behavior changes

Most of the changes in v4 break the build of a v3 user, who then looks for
the symbol under [Renames and removals](#renames-and-removals). These do
not: the code still compiles, or the script still runs, but behaves
differently. A change which lands in v3 first is not listed here; see
[Changes to land in v3](plan-v4.md#changes-to-land-in-v3).

- **`syntax`, `expand`**: errors are pointers, as per
  [Conventions](v4/conventions.md#conventions), so looking for a value type
  via `errors.As` compiles but never matches. That goes for
  `syntax.ParseError`, `expand.UnsetParameterError`,
  `expand.UnexpectedCommandError`, and `expand.UnexpectedProcessError`.
- **`syntax`**:
  - A zero [dialect](v4/packages.md#dialects) is unset rather than Bash.
  - Syntax errors in arithmetic, in subscripts, and in the operands of
    parameter expansions no longer fail the parse; `interp` reports them
    when the expansion runs, like Bash. Arithmetic which does not parse as
    written is a `RawArithm` in the tree. See
    [two-layer parsing](v4/two-layer-parsing.md).
  - `Walk` no longer visits an `Assign` for the arguments of a declaration
    without a value, such as `foo` in `local foo`, which are words; see
    [`DeclClause`](v4/syntax-tree.md#declclause-letclause).
  - `export` and `readonly` are a `DeclClause` when parsing POSIX as well,
    rather than a simple command, so `interp` no longer splits the value of
    `export a=$x`.
  - `Walk` visits comments in source order, inside the node which spans them;
    see [Comments](v4/syntax-tree.md#comments).
  - `Redirect.End` stops at a here-document's delimiter word; see
    [Here-documents](v4/syntax-tree.md#here-documents).
  - The interactive iterator [carries on](v4/line-parser.md) after a
    syntax error rather than ending.
- **`interp`**:
  - Exec middlewares run for functions and builtins too, and again for
    the command which `command`, `builtin`, or `exec` runs; see
    [One exec middleware chain](v4/handlers.md#one-exec-middleware-chain).
  - `Run` wraps a plain error from a handler in an `*ExitError`, so it is
    found with `errors.Is` rather than compared directly; see
    [Exit status and errors](v4/runner.md#exit-status-and-errors).
  - Positional parameters starting with `-` or `+` no longer set shell
    options; see
    [Runner options and state](v4/runner.md#runner-options-and-state).
- **`interp`, `expand`**:
  - Arithmetic holding expansions is expanded in full and then parsed,
    like Bash, so `x='1+2'; echo $(( $x * 2 ))` prints `5` rather than
    `6`; see [The second layer](v4/two-layer-parsing.md#the-second-layer).
  - On [Windows](v4/platforms.md#paths-and-variable-names-on-windows),
    variable names are case-sensitive, and only a few names like `Path`
    are upper-cased.
  - On Windows, paths use slashes, including `PWD` and glob results.
- **`expand`**: a `Config.Env` which implements `WriteEnviron` is no longer
  written to unless it is also set as `WriteEnv`.
- **`pattern`**: a zero `Mode` matches the entire string rather than part of
  it, and no longer supports `**`.
- **`fileutil`**: `Shebang`, now in `script`, reports any interpreter
  with its arguments, rather than only the name of a known shell; see
  [script](v4/packages.md#script).
- **`shfmt`**:
  - Formatted output changes as per
    [Style changes](v4/shfmt.md#style-changes), and arithmetic which does
    not parse is printed as written rather than reported.
  - `--to-json` output, like that of `syntax/typedjson`, is compact, uses
    different type and field names, and holds subscripts as words.

## Renames and removals

Every v3 symbol which goes away, and what replaces it. A plain rename is
only listed here; anything else links to the design which describes it.
Some replacements [land in v3 first](plan-v4.md#changes-to-land-in-v3), so
that code can move to them ahead of v4.
Node types are in
[Names in shell terms](v4/syntax-tree.md#names-in-shell-terms) and
[Changes by node](v4/syntax-tree.md#changes-by-node) instead.

| Package | v3 | v4 |
| --- | --- | --- |
| `syntax` | `Stmt`, `BinaryCmd`, `TimeClause` | `AndOr` and `Pipeline`; see [The grammar's levels](v4/syntax-tree.md#the-grammars-levels) |
| `syntax` | fields named `Stmts`, such as `Block.Stmts` | `List` |
| `syntax` | `AndStmt`, `OrStmt` | `AndIf`, `OrIf`, after POSIX's tokens |
| `syntax` | `AndArit`, `OrArit` | `AndBool`, `OrBool`, like the other logical operators |
| `syntax` | `ClbOut` | `RdrClob` |
| `syntax` | `FlagsArithm`, `ExtGlob` | [two-layer parsing](v4/two-layer-parsing.md#parsing-expansions-in-two-layers) |
| `syntax` | `Parser.Arithmetic` | `Parser.ArithmString`; see [The second layer](v4/two-layer-parsing.md#the-second-layer) |
| `syntax` | `Parser.Stmts`, `StmtsSeq` | `Parser.List`, an iterator |
| `syntax` | `Parser.Words`, `WordsSeq` | `Parser.Words`, an iterator |
| `syntax` | `Parser.Interactive`, `InteractiveSeq`, `Incomplete` | a [`LineParser`](v4/line-parser.md#parsing-input-as-it-arrives) |
| `syntax` | `IsIncomplete` | `errors.Is(err, io.ErrUnexpectedEOF)` (#736) |
| `syntax` | `LangVariant`, `Variant` | `Dialect` (#735); see [Dialects](v4/packages.md#dialects) |
| `syntax` | `LangAuto` | removed; `shfmt` only |
| `syntax` | `LangBash`, `LangPOSIX`, `LangMirBSDKorn`, `LangBats`, `LangZsh` | `Bash`, `POSIX`, `MirBSDKorn`, `Bats`, `Zsh` |
| `syntax` | `LangError`, `LangError.Langs`, `LangError.LangUsed` | `DialectError`, `DialectError.Dialects`, `DialectError.Used` |
| `syntax` | `ParserOption`, `PrinterOption` | `ParserOptions`, `PrinterOptions`; see [Options structs](v4/conventions.md#options-structs) |
| `syntax` | `SwitchCaseIndent` | `CaseIndent` field |
| `syntax` | `KeepPadding` | removed (#658) |
| `syntax` | `SpaceRedirects` | the spacing option (#544) |
| `syntax` | `FunctionNextLine` | `BlockNextLine`; its own fate is [undecided](v4/shfmt.md#open-questions) (#1064) |
| `expand` | functions taking a `*Config` | methods on an `Expander`; see [expand](v4/packages.md#expand) |
| `expand` | `Config.ReadDir`, `Config.ReadDir2` | one `Config.ReadDir`, which takes a context |
| `expand` | writing to `Config.Env` | `Config.WriteEnv` |
| `expand` | `KeepValue` | removed; see [Environments](v4/runner.md#environments) |
| `expand` | `Variable.List`, `Indexes` | an `IndexedArray`; see [Variables](v4/runner.md#variables) |
| `expand` | `Unset` | `Unknown` |
| `expand` | `Environ.Each` | `Environ.All`, an iterator |
| `expand` | `Braces` | removed; `BracesSeq` takes its name |
| `expand` | `Literal` | `String`; see [expand](v4/packages.md#expand) |
| `interp` | `HandlerCtx`, `WithHandlerContext` | a `HandlerContext` parameter (#440) |
| `interp` | `ExecHandler`, `CallHandler`, `DefaultExecHandler`, `HandlerContext.Builtin` | [one exec chain](v4/handlers.md#one-exec-middleware-chain) |
| `interp` | `OpenHandler`, `StatHandler`, `AccessHandler`, `ReadDirHandler`, `ReadDirHandler2` | the methods of an [`FS` option](v4/filesystems.md#one-filesystem-value) |
| `interp` | `DefaultOpenHandler` and the other file handler defaults | `OSFS` |
| `interp` | `AccessMode` and its constants | `fs.FileMode` bits in `FS.Access` |
| `interp` | `LookPath` | removed; `LookPathDir` takes its name |
| `interp` | `ExitStatus`, `NewExitStatus`, `IsExitStatus` | `ExitError` (#736), and `Status` for a handler to return; see [Exit status and errors](v4/runner.md#exit-status-and-errors) |
| `interp` | `RunnerOption`, the `Params` option | `Options`; see [Runner options and state](v4/runner.md#runner-options-and-state) |
| `interp` | `Runner.Vars`, `Funcs`, `Env`, `Dir`, `Params` | accessors (#822) |
| `interp` | `Runner.Subshell` | `Runner.Clone` |
| `pattern` | `NoGlobStar` | `GlobStar`, flipped |
| `pattern` | `EntireString` | `PartialMatch`, flipped |
| `pattern` | `NoGlobCase` | `CaseInsensitive` |
| `fileutil` | the package | `script` (#734); see [script](v4/packages.md#script) |
| `fileutil` | `HasShebang` | `Shebang` |
| `fileutil` | `CouldBeScript` | removed; `CouldBeScript2` takes its name |
| `shfmt` | `-tojson` | `--to-json` |
| `shfmt` | `-kp` and `keep_padding` | removed, as `KeepPadding` |
| `shfmt` | `-sr` and `space_redirects` | `--space=redirects` and its property, as `SpaceRedirects` |
| `shfmt` | `-fn` and `function_next_line` | as `FunctionNextLine` |
| `shfmt` | `switch_case_indent`, `shell_variant` | `case_indent`, `language_dialect` |
