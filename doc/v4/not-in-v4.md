# Not in v4

These features are wanted, but need no breaking change once the v4 API is
in place, so they can follow in a later release. Each fits as an addition:

| Feature | How it is added |
| --- | --- |
| More dialects, such as ksh (#614) | a spare bit in the `uint32` |
| A cursor to replace nodes while walking (#1165) | a new function |
| Parsing without building a tree (#621) | a new method |
| A mode where the shell owns its process, so that `exec` replaces it and traps catch its signals (#171) | an options field |
| Setting a variable or the directory from a handler | methods on `HandlerContext` |
| A filesystem bound to a context | an optional method which returns one |
| Bash's `-i`, `-l`, and `-u` attributes, which v3 does not implement | new `Variable` fields, as the interpreter computes the whole variable |
| Reporting arithmetic which does not parse | a strict `shfmt` flag |
| A counterpart of the `LineParser` for `Words`, fed its input rather than reading it, which nobody has asked for | a new API next to it |
| Expanding aliases which hold unfinished syntax, like `if true; then`, or as a script is read rather than run (#1338) | an options field, and perhaps a hook in the parser |
| Wrapping long lines (#80) | an options field |

## Incremental reparsing

Incremental reparsing (#357) reuses the unchanged parts of a tree after an
edit. It is not planned, as parsing again on every edit is fast enough:

- A full parse takes about a millisecond for a 40KB script, larger than
  most, and tens of milliseconds for the largest ones.
- gopls and the Go port of TypeScript parse whole files too, and
  rust-analyzer's docs say that its own incremental reparsing matters
  little in practice.

It could be added as a new function. A top-level command which starts a
line is entered with no open quote and no pending here-document. Those
outside an edit can then be kept, shifting the positions of the later ones,
while the rest is parsed again from a starting position like a `LineParser`
does. Reusing anything smaller needs nodes which store lengths rather than
positions, as in tree-sitter and Roslyn, which is a different tree.
