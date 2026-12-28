# Dialects and smaller changes by package

The changes which are neither a design of their own nor a pure rename or
removal; those are in the
[migration guide](../migrate-v4.md#renames-and-removals). Most are small
fixes to one function or type. The larger ones are the `Dialect` type,
which every caller selecting a language uses, and the `Expander`, which
replaces the functions of `expand`.

## Dialects

| v3 | v4 |
| --- | --- |
| The `LangVariant` type and the `Variant` option. | The `Dialect` type (#735), and the `Dialect` field of `ParserOptions`. |
| Constants such as `LangBash` and `LangZsh`. | `Bash`, `POSIX`, `MirBSDKorn`, `Bats`, and `Zsh`. |
| An `int`, although it is used as a bitset internally. | An unsigned bitset, `uint32`. |
| The zero value is an alias for Bash, with a `langBashLegacy` special case. | The zero value is unset, and the special case is gone. |
| `LangAuto`, which is not a dialect: the `Variant` option panics on it, and only `shfmt` uses it. | Removed. `shfmt` keeps accepting `auto`, as a flag and as an EditorConfig property, via its own type. |
| An invalid dialect is a panic when building the options. | The parser reports it as an error. |
| `LangError`, whose `Langs` is a slice, and its `LangUsed`. | `DialectError`, whose `Dialects` is a single bitset, and its `Used`. |
| `IsKeyword` only knows about POSIX and Bash. | It takes a dialect, which folds in the internal `isKeyword`, and `Keywords` yields the same words. |
| `LangVariant` has `flag.Value` methods. | `Dialect` keeps them, next to the text methods of [Conventions](conventions.md#conventions). |
| Detecting a dialect by file name and shebang is internal to `shfmt`, and copied downstream. | [`script.Dialect`](#script). |

An unset dialect in parser options selects the default, Bash, so that the
zero options remain useful. `IsKeyword` and `Keywords` also report
Bash's keywords for it, as they return no error, and a caller which forwards
unset parser options gets the keywords which the parser used. Anywhere
else, such as `Quote`, it is an error.

- **The constants drop their `Lang` prefix**, as in
  `ParserOptions{Dialect: syntax.Bash}`. Nothing in `syntax` has those
  names, `DialectBash` would stutter next to the field, and every call site
  changes anyway as the `Variant` option becomes a field.
- **`IsKeyword` reports reserved words**, such as `if` and `{`, and not the
  builtins which the parser treats specially, such as `declare` and `let`.
  Zsh's declaration builtins are the exception, as they are reserved words
  there: `type typeset` says so. Given several dialects, it reports whether
  the word is a keyword in any of them.
- **`Keywords`** is for completion and `compgen -k`, which downstream tools
  get by running Bash today. The keywords are data per dialect anyway.

## syntax

- **`Walk` stays**, for callers who need pruning. `Preorder` already covers
  the iterator case.
- **The parser's `List` iterator** yields the `AndOr` nodes of a script
  like the `List` fields hold them. `Parse` and `Document` keep their
  names.
- **Incomplete input.** `syntax.IsIncomplete`, a function of its own in v3
  rather than a wrapped error, is removed in favor of `errors.Is` with
  `io.ErrUnexpectedEOF`, which an incomplete `*ParseError` unwraps to in
  v4 (#736).
- **`Quote` keeps its error**, which v3 already only returns for null
  bytes, as no shell string can hold them. Dropping them would silently
  change the quoted string, and a panic would crash any caller quoting
  untrusted bytes.

## expand

**Today.** The package is a set of functions taking a `*Config`. As a
`Config` is shared and the scratch state for expanding escapes to the heap,
v3 keeps that state in a `sync.Pool`.

**Change.** The functions become methods on an `Expander` built from a
`Config`.

- **An `Expander`** holds the scratch state for expanding, and is not safe
  for concurrent use, like `syntax.Parser`. One which is reused by its
  owner, such as one per `interp.Runner`, needs no pool nor allocations.
- **`Config`** stays a plain struct of options which is never modified.

The smaller changes:

| v3 | v4 |
| --- | --- |
| `Config.ReadDir` and `ReadDir2`. | One `ReadDir`, which takes a context and an absolute path as in [Paths](filesystems.md#paths), so that the `ReadDir` method of the interpreter's filesystem fits as it is. |
| The `Config` callbacks `CmdSubst` and `ProcSubst` take no context, so the interpreter stashes one in the `Runner` for them. | They take a `context.Context`, as do the expansion methods on `Expander`. |
| `CmdSubst` learns the nesting depth via its writer implementing `internal.NestingWriter`. | The depth is passed explicitly. |
| `Arithm` returns an `int`. | It returns an `int64` as per [Conventions](conventions.md#conventions), like Bash's `intmax_t`. |
| `Fields` and `FieldsSeq`. | Both forms and their names stay, since the slice form is the common case. |
| `Literal`, although it expands the word, and its name suggests the unexpanded `syntax.Lit`. | `String`, naming its result next to `Fields`: one string, without brace expansion, word splitting, or globbing. |

`String` serves contexts such as test operands, case words, and here
strings, so its name describes the result rather than a context, unlike
`Document`, `Pattern`, and `AssignValue`. The result is not a field, as
`"$@"` expands to several fields and an unquoted `$empty` to none, which
rules out `Field`.

## pattern

| v3 | v4 |
| --- | --- |
| `NoGlobStar` | An opt-in `GlobStar`, matching Bash. |
| `EntireString` | An opt-out `PartialMatch`. Forgetting `EntireString` has caused subtle bugs repeatedly. |
| `HasMeta` and `QuoteMeta` take a `Mode` parameter which is unused. | The parameter is dropped. |
| `Mode` is a `uint`. | A `uint32`, as per [Conventions](conventions.md#conventions). |

## script

**Today.** `fileutil.Shebang` reports the name of a known shell, matched by
a regular expression which only accepts `/bin/` and `/usr/bin/`. So
`#!/usr/local/bin/bash` and `#!/bin/ksh` give nothing, and so does
`#!/usr/bin/python`, which is then indistinguishable from no shebang.
Callers which want the interpreter, such as to run the script, parse the
line again themselves. The printer calls `Shebang` so that minifying keeps
a shell's shebang, which makes `syntax` import `fileutil`.

**Change.** The package is renamed `script` (#734), as it covers script
files rather than only shebangs, and reads well as `script.Shebang` and
`script.Dialect`.

- **`Shebang` reports the interpreter** of any shebang line, with its
  arguments (#846). Like ShellCheck, it drops the directory and unwraps
  `env` with its flags and assignments, so `#!/usr/bin/env -S bash -e`
  reports `bash` with `-e`.
- **`Dialect` detects a dialect** from a file name and its contents, as
  `shfmt` does in v3: the name of a shell configuration file such as
  `.zshrc`, then the extension, then the shebang. A
  `# shellcheck shell=` directive overrides the shebang, as in ShellCheck
  (#1151). It reports an unset dialect when nothing matches, which parses
  as Bash. Its extensions are those which `CouldBeScript` matches, whereas
  `shfmt` in v3 accepts `foo.dash` when given by name but skips it when
  walking a directory.
- **The printer stops importing the package**, which would otherwise be an
  import cycle with `script.Dialect`. Minifying keeps any comment starting
  with `#!` at the start of a file, which also keeps `#!/bin/ksh`. This can
  land in v3.
- **In v3 first.** The package is new, so once its
  [open questions](#open-questions) are settled it
  [lands in v3](../plan-v4.md#changes-to-land-in-v3) next to `fileutil`,
  which is deprecated in its favor. Its `Dialect` returns a `LangVariant`
  there.

## Open questions

- **[script](#script):** whether `Shebang` reports the interpreter and its
  arguments as one string, such as `bash -x` as #846 suggests, or apart.
- **[script](#script):** whether `CouldBeScript` is renamed, as
  `script.CouldBeScript` stutters.
