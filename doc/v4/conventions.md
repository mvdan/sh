# Conventions

Rules which apply to every package, so that the other designs do not repeat
them. They cover integer types, enumerations, iterators, and errors, and
how options are passed. Every caller of `NewParser`, `NewPrinter`, or
`interp.New` is affected by the last one.

- **Integer types.** A value whose range must not depend on the platform is
  an `int64` in public APIs: arithmetic results, array indices, and
  positions. A length or count of what is held in memory stays an `int`,
  such as an indent width or a number of fields. Unsigned types are only
  used with a fixed size and where no arithmetic happens: `uint32` for the
  bitsets `Dialect` and `pattern.Mode`, and `uint8` for enumerations such
  as `OptState` and `ValueKind`. v3 uses the platform-dependent `uint` in
  three places, `Pos`, `Indent`, and `pattern.Mode`, and v4 in none.
- **Enumerations.** One exposed as text, such as an operator or `Dialect`,
  implements both `encoding.TextMarshaler` and `TextUnmarshaler`. The
  operators gained the latter in v3.14. A run of mutually exclusive
  booleans becomes one enumeration field. Invalid combinations then cannot
  be represented, and a new form does not need another field.
- **Iterators.** Every API which takes a callback returning a bool becomes
  an `iter.Seq` or `iter.Seq2`. An iterator reports errors as
  `iter.Seq2[T, error]`. Names follow the standard library: a plain name
  when there is no slice form, like `strings.Lines`, and a `Seq` suffix
  only next to one, like `strings.FieldsSeq`.
- **Errors.** Error types are returned as pointers and have pointer
  receivers, like `*fs.PathError`, so that there is one type to look for
  with `errors.AsType`. Errors from readers, handlers, and callbacks are
  wrapped rather than flattened into text (#736). v3 is not consistent: it
  returns `*syntax.QuoteError`, `*pattern.SyntaxError`,
  `*pattern.NegExtGlobError`, and `*interp.ExitError` as pointers, and
  the rest as values, such as `syntax.ParseError`, which the
  [migration guide](../migrate-v4.md#silent-behavior-changes) lists. Only
  the last two pointers have pointer receivers.

## Options structs

**Today.** `syntax` and `interp` take functional options: `ParserOption`,
`PrinterOption`, and `RunnerOption`. `expand.Config` is already a struct.

**Change.** Swap functional options for structs with exported fields
(#801): `ParserOptions` and `PrinterOptions` in `syntax`, and `Options` in
`interp`, described in
[Runner options and state](runner.md#runner-options-and-state). Structs
are easier to read in docs, cannot run arbitrary code, and are cheaper.

```go
func NewParser(opts *ParserOptions) *Parser
func NewPrinter(opts *PrinterOptions) *Printer
```

In v3:

```go
parser := syntax.NewParser()
printer := syntax.NewPrinter(
	syntax.Indent(4),
	syntax.SwitchCaseIndent(true),
)
```

In v4:

```go
parser := syntax.NewParser(nil)
printer := syntax.NewPrinter(&syntax.PrinterOptions{
	Indent:     4,
	CaseIndent: true,
})
```

The rules for every options struct:

- **Zero values.** The zero value of every field is its default. A default
  other than zero then needs a way to ask for zero, such as a negative kill
  timeout to kill right away.
- **Constructors.** One takes a pointer to its options and copies them. Nil
  means the defaults, as in `syntax.NewParser(nil)`, like
  `slog.NewTextHandler(w, nil)` and the `*expand.Config` of v3.
- **No changes afterwards.** Options cannot be applied to a parser or
  printer which exists. `shfmt` builds one of each per file rather than
  adjusting them, as most downstream users already do.
- **Invalid options.** `NewParser` and `NewPrinter` do not fail; `Parse` and
  `Print` report invalid options.
- **Names.** Printer fields are named after the long `shfmt` flags, so
  `SwitchCaseIndent` becomes `CaseIndent`.
- **A starting position.** `ParserOptions` gets a `Pos` whose zero value is
  the start of a file. A fragment then keeps the positions it has in the
  file which holds it, such as a script embedded in a Makefile, with
  `StopAt` marking its end.

## Open questions

- **[Options structs](#options-structs):** whether the larger `interp`
  users accept them (#801), which is
  [confirmed before the first alpha](../plan-v4.md#to-confirm-with-users-first).
