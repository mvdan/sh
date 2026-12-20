# Formatter and shfmt

What changes in how `shfmt` formats, in the printer options behind it, and
in its flags, EditorConfig properties, and JSON output. Formatting changes
reformat working code, so they are batched here so that users see one
round of diffs. Every `shfmt` user is affected by the style changes; the
rest only touches those who use the options or flags named below.

## Printer options

- **`KeepPadding` is removed** (#658). It is flawed and buggy, conflicts
  with consistent spacing and comment alignment, and most of its users got
  better formatting without it.
- **`SpaceRedirects` becomes an option to space operators and delimiters**
  (#544). v3's option and its `-sr` flag only cover the redirections in
  the first two rows:

  | Construct | By default | Spaced |
  | --- | --- | --- |
  | redirections | `>f` | `> f` |
  | here-documents | `<<EOF` | `<< EOF` |
  | arithmetic | `((x))` | `(( x ))` |
  | subshells | `(stmts)` | `( stmts )` |
  | process substitutions | `<(stmts)` | `<( stmts )` |
  | arrays | `arr=(elems)` | `arr=( elems )` |

  Style guides choose per construct: Google wants `(( x ))` but `$(cmd)`,
  and Gentoo wants only `arr=( elems )`. So rather than one boolean, the
  option is a set of groups. `shfmt` takes a list such as `--space=arrays`,
  with `--space=redirects` in place of `-sr`.
- **`Indent` takes an `int`** rather than a `uint`.
- **The printer takes a dialect**, which it needs to format arithmetic; see
  [Parsing expansions in two layers](two-layer-parsing.md#parsing-expansions-in-two-layers).

## Style changes

Deliberate style changes we can only make in a major version.

**Continuation backslashes are aligned like comments** (#498). The
printer picks the column, as it does for comments; for example, with
`-i 2`.

In v3:

```sh
a_command \
  with \
  many \
  options \
  and \
  arguments
```

In v4:

```sh
a_command \
  with    \
  many    \
  options \
  and     \
  arguments
```

**The continuation lines of a multi-line `case` pattern stay at the level
of its first line** (#644), rather than one level deeper, so that they do
not blend with the body.

In v3:

```sh
case foo in
bar | quux | \
	baz)
	echo hello
	;;
esac
```

In v4:

```sh
case foo in
bar | quux | \
baz)
	echo hello
	;;
esac
```

## shfmt flags and EditorConfig

The flags and properties which go away are listed in the
[migration guide](../migrate-v4.md#renames-and-removals). What its table
cannot say:

- **A removed printer option is an error**, as a flag or as an EditorConfig
  property, rather than being ignored. `-fn` and `function_next_line` only
  go if `FunctionNextLine` is removed.
- **The newer EditorConfig spellings already work.** v3 accepts
  `case_indent` and `language_dialect`, so shared `.editorconfig` files
  can switch ahead of time.
- **`--to-json` is compact by default**, with `--to-json=indent` or similar
  for the current output.
- **`--exp.recover` becomes a stable flag**, perhaps renamed to
  `--recover-errors`, and also an EditorConfig property.

## syntax/typedjson

These change the JSON produced by `shfmt --to-json`, so they land with the
flag changes.

- **Derived fields get names which cannot collide with real node fields.**
  v3 calls them `Type`, `Pos`, and `End`; v4 something such as `_type`,
  `_pos`, and `_end`.
- **The JSON schema in `schema.cue` is updated** (#967) along with that
  change, the node renames, the smaller tree from the two-layer parsing,
  and the fields which
  [value types](node-values.md#values-rather-than-pointers) make required.
- **The dialect is recorded** as [`Script.Dialect`](syntax-tree.md#file),
  so `--from-json` formats a tree in the dialect it was parsed with, unless
  `-ln` says otherwise.

## Open questions

- **[Printer options](#printer-options):** which groups the spacing option
  has. Redirects, arrays, arithmetic, subshells, and heredocs were
  suggested, but one user wants `( foo )` without `$( foo )`, which share
  a group.
- **[Printer options](#printer-options):** whether `FunctionNextLine` is
  removed outright, as `BlockNextLine` supersedes it, or becomes a
  function style option instead (#1064).
- **[Style changes](#style-changes):** a configurable continuation indent
  (#344, #529), at the same time as the two style changes. It was tied to
  editorconfig/editorconfig#412 becoming standard.
- **[Style changes](#style-changes):** which of the formatter requests
  without a v4 dependency should still be batched with them, as they
  reformat code which v3 leaves alone:
  - not printing a multi-line command inline (#720);
  - aligning single-line `case` items (#693), which covers the main
    remaining use of `KeepPadding`;
  - removing a needless backslash and newline before `;` (#959).
- **[Flags](#shfmt-flags-and-editorconfig):** whether `--detect=exec` and
  `--detect=all` also read the shebangs of hidden files, which v3 skips.
- **[Flags](#shfmt-flags-and-editorconfig):** whether to prefix our
  EditorConfig properties (#1094) while we are dropping the older
  spellings. EditorConfig has no convention for it yet.
- **[Flags](#shfmt-flags-and-editorconfig):** whether `-s` and `-mn` stay
  separate flags and properties (#819), as minifying implies simplifying.
- **[Flags](#shfmt-flags-and-editorconfig):** the spelling of
  `--to-json=indent` and of `--recover-errors`.
- **[syntax/typedjson](#syntaxtypedjson):** whether to encode recovered
  positions, as they still carry information.
