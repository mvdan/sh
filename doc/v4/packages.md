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
| The `LangVariant` type and the `Variant` option. | The `Dialect` type (#735), and the `Dialect` field of the options structs. |
| An `int`, although it is used as a bitset internally. | An unsigned bitset, `uint32`. |
| The zero value is an alias for Bash, with a `langBashLegacy` special case. | The zero value is unset, and the special case is gone. |
| `LangAuto`, which is not a dialect: the `Variant` option panics on it, and only `shfmt` uses it. | Removed. `shfmt` keeps accepting `auto` via its own flag type. |
| An invalid dialect is a panic when building the options. | The parser reports it as an error. |
| `LangError.Langs` is a slice. | A single dialect bitset. |
| `IsKeyword` only knows about POSIX and Bash. | It takes a dialect, which folds in the internal `isKeyword`. |
| `LangVariant` has `flag.Value` methods. | `Dialect` keeps them, next to the text methods of [Conventions](conventions.md#conventions). |

An unset dialect in parser or printer options selects the default, Bash, so
that the zero options remain useful. Anywhere else, such as `Quote`, it is
an error.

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
  It is also where the results of
  [second-layer parsing](two-layer-parsing.md#the-second-layer) are cached.
- **`Config`** stays a plain struct of options which is never modified.

The smaller changes:

| v3 | v4 |
| --- | --- |
| `Config.ReadDir` and `ReadDir2`. | An `FS fs.FS` field, the same filesystem value as the interpreter's, with names mapped from the shell's paths as in [Names](filesystems.md#names). |
| The `Config` callbacks `CmdSubst` and `ProcSubst` take no context, so the interpreter stashes one in the `Runner` for them. | They take a `context.Context`, as do the expansion methods on `Expander`. |
| `CmdSubst` learns the nesting depth via its writer implementing `internal.NestingWriter`. | The depth is passed explicitly. |
| `Arithm` returns an `int`. | It returns an `int64` as per [Conventions](conventions.md#conventions), like Bash's `intmax_t`. |
| `Fields` and `FieldsSeq`. | Both forms and their names stay, since the slice form is the common case. |

## pattern

| v3 | v4 |
| --- | --- |
| `NoGlobStar` | An opt-in `GlobStar`, matching Bash. |
| `EntireString` | An opt-out `PartialMatch`. Forgetting `EntireString` has caused subtle bugs repeatedly. |
| `HasMeta` and `QuoteMeta` take a `Mode` parameter which is unused. | The parameter is dropped. |
| `Mode` is a `uint`. | A `uint32`, as per [Conventions](conventions.md#conventions). |

## Open questions

- **[Dialects](#dialects):** whether to export `shfmt`'s detection of a
  dialect by filename and shebang, from the package replacing
  [`fileutil`](#open-questions).
- **[Dialects](#dialects):** whether to offer an iterator over a dialect's
  keywords.
- **[Dialects](#dialects):** whether the constants keep their `Lang`
  prefix, as in `LangBash`.
- **[Dialects](#dialects):** what `IsKeyword` reports for an unset dialect,
  as it returns no error.
- **[Dialects](#dialects):** whether `typedjson` records the dialect which
  a tree was parsed with. A reader of the JSON needs it to run the
  [second layer](two-layer-parsing.md#the-second-layer), and v3 encodes
  none.
- **[expand](#expand):** the new name of `Literal`. It expands a word into
  a single string without field splitting or globbing, so nothing about it
  is literal, and the name suggests the unexpanded `syntax.Lit`. It serves
  many contexts, such as test operands, case words, and redirections. So
  unlike `Document`, `Pattern`, and `AssignValue`, its name should describe
  the result rather than a context. Candidates are `Field`, pairing with
  `Fields`, and `String`.
- **fileutil:** the new name of the package, `shebang` or `script` (#734).
- **fileutil:** whether `Shebang` reports the command of any shebang line
  with its arguments, such as `bash -x` or `python`, rather than the name
  of a known shell (#846). Matching a shell would then move to `shfmt`'s
  dialect detection, which may also learn the `# shellcheck shell=`
  directive (#1151).
