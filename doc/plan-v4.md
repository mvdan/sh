# Plan for v4

This is the plan for the breaking changes we want to make in the next major
version of `mvdan.cc/sh`, and for how to get there. It collects the issues
titled `v4:`, most of which are now closed in its favor, the ideas left in
other issues, and the `Deprecated:` symbols accumulated since v3.0.0
(December 2019), together with changes which make sense now that the
module requires Go 1.26.

The v3 API is frozen. Everything here is a proposal to discuss, not a
commitment.

## At a glance

Each row is a headline change and links to its design. Issues are the
ones which asked for it; the design cites more. The
[migration guide](migrate-v4.md) lists what a v3 user has to change,
starting with the changes which do not break the build.

| Change | Who notices | Issues |
| --- | --- | --- |
| [Syntax tree](v4/syntax-tree.md): one node per level of the grammar, so `AndOr` and `Pipeline` replace `Stmt` and `BinaryCmd`, redirections move onto commands, and nodes are named in shell terms | code which walks or builds a tree, readers of `shfmt --to-json` | #1472, #1495 |
| [Nodes held by value](v4/node-values.md): a child which is always there is a value field, and `Word` and `Lit` have `IsValid` in place of nil; [undecided](v4/node-values.md#open-questions) until a prototype is measured | the same | |
| [Two-layer parsing](v4/two-layer-parsing.md): arithmetic which does not parse as written is kept as a word, subscripts are words, and `interp` parses the expanded text of both when it evaluates them, like Bash | the same, scripts run by `interp`, and `shfmt`, which stops rejecting `$((1+))` | #558, #686, #1233, #1463, #1471, #1473, #1489, #1499 |
| [`LineParser`](v4/line-parser.md): a parser which is fed lines and never blocks, replacing `InteractiveSeq` | interactive hosts, such as line editors and browser terminals | #294, #1100 |
| [Conventions](v4/conventions.md): options structs in place of functional options, iterators, `int64`, and errors as pointers | every caller of `NewParser`, `NewPrinter`, and `interp.New` | #736, #801 |
| [Dialects](v4/packages.md#dialects): `LangVariant` becomes `Dialect`, with an unset zero value and no `LangAuto` | callers which select a language | #735 |
| [Handlers](v4/handlers.md): `HandlerContext` as a parameter, and one exec middleware chain which also sees functions and builtins | embedders and sandboxes | #93, #440, #743, #1401 |
| [Filesystems](v4/filesystems.md): one filesystem value in place of the open, stat, read directory, and access handlers, with an adapter for any `fs.FS` | embedders with a sandbox or a virtual filesystem | #630, #799 |
| [Runner](v4/runner.md#runner-options-and-state): options are the initial state, and its fields become accessors | embedders | #822, #1007 |
| [Environments](v4/runner.md#variables-and-environments): a `WriteEnviron` which only stores, a `Globals` option, and an opaque `IndexedArray` | implementers of `expand.Environ` | #668, #672 |
| [Exit status](v4/runner.md#exit-status-and-errors): `ExitError` replaces `ExitStatus`, and says whether a command failed, the shell exited, or a handler halted it | callers of `Run`, and handlers | #736 |
| [Windows](v4/platforms.md#paths-and-variable-names-on-windows): slash-separated paths with a volume prefix, and case-sensitive variables | scripts run on Windows | #772, #1232, #1433 |
| [Platforms without processes](v4/platforms.md#platforms-without-processes): an interactive shell works in a browser or a WASI runtime, with its pipes and filesystem held in memory | hosts in a browser or a WASI runtime | |
| [Smaller changes](v4/packages.md): an `Expander` in `expand`, flipped `pattern` modes, and a new name for `fileutil` | users of those packages | #734, #736, #846, #1151 |
| [Formatter and `shfmt`](v4/shfmt.md): no `KeepPadding`, options to space operators and to align continuation backslashes, multi-line `case` patterns kept at one level, and tidier flags, EditorConfig properties, and JSON | `shfmt` users, mostly of its flags | #344, #498, #544, #644, #658, #819, #967, #1064, #1094 |

[Not in v4](v4/not-in-v4.md) lists what can follow in a later release, as
it needs no breaking change.

## To confirm with users first

Three of the changes go against what users have today, and are confirmed
with them before the first alpha:

- **Options structs** (#801) go against the preference of a downstream
  maintainer in that issue, who likes functional options for public APIs.
  Confirm with the larger `interp` users.
- **Case-sensitive variables on Windows** reverse the direction of the v3
  changes made for #1232, which made every variable case-insensitive.
  Confirm with go-task, the main user on Windows, along with the path
  model, as v3.15 already removes backslashes typed in assignments and
  redirections like `> tmp\go.mod`, which Windows users may have relied
  on.
- **One filesystem value** replaces the handlers which downstream
  sandboxes and virtual filesystems use today. It lands in v3 first, so
  ask them to move to it there, and confirm that having no
  `HandlerContext` is acceptable; see
  [Known limitations](v4/filesystems.md#known-limitations).

## How to read the designs

A design under `doc/v4/` follows the same order in each section which is
long enough to need it, with these labels:

- **Today** is what v3 does, and where it falls short.
- **Change** is the design, with an example of v3 next to v4 where that
  shows it best.
- **Rejected** is the alternatives, and why not.
- **Open questions**, the last section of a file, is everything in it
  which is undecided. Each entry links to the section it belongs to, and is
  removed once it is decided. A file without the section has nothing
  undecided.

The files which list smaller changes, such as
[packages](v4/packages.md) and [`shfmt`](v4/shfmt.md), say what v3 has and
what v4 has for each instead.

Go declarations are drafts, whose names and signatures may still change,
and formatted output is illustrative.

Shell snippets in tables say what each shell does with them. They are the
evidence for a design, and worth running again when a shell has a new
release: each was fed on stdin from an empty directory, as
`TestRunnerRunConfirm` does, to Bash 5.3, mksh R59c, Zsh 5.9.2, and dash
0.5.13.

Identifiers are v3 names where the text describes v3, and v4 names where it
describes the design; for syntax nodes,
[Names in shell terms](v4/syntax-tree.md#names-in-shell-terms) maps one to
the other. Items marked with an issue number have more context there.

The source code does not carry `TODO(v4)` comments. A desired breaking
change is added to the design for its area, to the
[migration guide](migrate-v4.md) if it removes or renames a symbol or
changes behavior silently, and to [At a glance](#at-a-glance) if it is a
headline.

## Principles

- **One breaking round.** Users should migrate once. Anything we are unsure
  about is better left as-is than changed twice.
- **A written transition guide, not tooling.** Every rename and removal is
  listed in the [migration guide](migrate-v4.md) as an old-to-new table
  with a short note on what changed. We do not add `//go:fix` directives
  for the transition; the changes to handlers, options, and paths are not
  mechanical anyway, and the guide has to exist regardless.
- **Closer to the shells, not further.** The interpreter keeps being
  confirmed against Bash byte for byte, and the parser against every
  supported shell. Changes to when something is parsed or reported are only
  made where they bring us closer to what those shells do. Formatter output
  changes only where listed in the plan, and every listed change is
  deliberate and documented in the changelog.
- **Evolve, don't rewrite.** The parser changes what it does upfront, how it
  receives input, and the shape of its tree, and the interpreter changes how
  it is extended, but each is reworked in place rather than started over. v4
  is about the API surface and a handful of long-standing design mistakes.
- **Don't use new language features for their own sake.** Iterators earn
  their place because they replace worse designs. Generics mostly do not:
  the AST is an interface hierarchy and stays one, and internally they serve
  small helpers, such as those shared by the operator types, which is about
  the right scale. Do not add generic option or node types.
- **Room for additions.** The features wanted by open issues fit the new
  API without another break; see [Not in v4](v4/not-in-v4.md#not-in-v4).

## Process

1. **Prepare in v3.** Land the [changes below](#changes-to-land-in-v3),
   which need no breaking change, so that the v4 diff is as small as
   possible and downstream users try the new APIs before v4 freezes them.
   Deprecate what they replace, so that the final v3 release already
   points at the v4 names where they exist.
2. **Cut `release-v3`.** Master becomes v4 with `module mvdan.cc/sh/v4`. v3
   keeps receiving backports for panics, build failures, and conformance fixes
   per the existing backport policy, for at least a year after v4.0.0.
3. **Land the changes in phases**, roughly:
   - remove deprecated symbols;
   - parser changes: the tree's levels, redirections on commands, the other
     node fixes, values in place of pointers if they go ahead, and the two
     layers, checked against every supported shell and with the fuzzers;
   - design changes: handler signatures, options structs, exit status,
     paths, environments;
   - `shfmt` flags and EditorConfig properties;
   - formatter style changes;
   - renames: node names in shell terms, `Dialect`, `CaseInsensitive`,
     `fileutil`, and so on.

   The renames go last, shortly before the first beta. They touch the most
   lines, so landing them early would make every backport to `release-v3`
   conflict while the design work is still ongoing.
4. **Pre-release tags** `v4.0.0-alpha.N` and `-beta.N`, asking the larger
   downstream users listed in the README, such as sh-syntax and the editor
   integrations, to try them. The decisions
   [to confirm with users](#to-confirm-with-users-first) are settled
   before the first alpha.
5. **Docs.** The [migration guide](migrate-v4.md), brought up to date with
   what landed, a `CHANGELOG.md` entry with a lead paragraph, README
   updates which drop the caveats about subscripts and arithmetic, the
   `expand` examples put off in #304, the `v4` Docker tag with `v3` pinned
   to the maintenance branch, the CUE module published as
   `github.com/mvdan/sh@v4`, and an updated `shfmt.1.scd`.
6. **Verify** as for a backport release, as `AGENTS.md` describes, where
   every difference in the churn check must be one of the listed
   [style changes](v4/shfmt.md#style-changes).

There is no tracking issue for v4 as a whole yet.

### Changes to land in v3

Each is described in its design, which says so. Fixes to what v3 does:

- [printing `exec {a[$i]}>f`](v4/syntax-tree.md#redirect) without changing
  its meaning;
- [resolving `..`](v4/filesystems.md#resolving-) after a symlink like the
  kernel does;
- [printing Bash's text](v4/filesystems.md#error-messages) for file
  errors;
- [keeping any shebang](v4/packages.md#script) when minifying, so that the
  printer no longer imports `fileutil`;
- [working without processes](v4/platforms.md#platforms-without-processes):
  pipes whose reads can be cancelled, programs which fail rather than halt
  the shell, and process substitutions in memory.

Additions, each deprecating what it replaces:

- the [`FS` option](v4/filesystems.md#one-filesystem-value), next to the
  file handlers, with its
  [in-memory filesystem](v4/filesystems.md#an-in-memory-filesystem);
- the [`LineParser`](v4/line-parser.md#parsing-input-as-it-arrives), next
  to `InteractiveSeq`;
- the [`script` package](v4/packages.md#script), next to `fileutil`;
- [`Status` and `Fail`](v4/runner.md#exit-status-and-errors), for a
  handler to fail a command;
- the option to
  [align continuation backslashes](v4/shfmt.md#printer-options);
- the option to
  [wait for the JavaScript event loop](v4/platforms.md#platforms-without-processes)
  in loops;
- [`IsValid` methods](v4/node-values.md#values-rather-than-pointers) on
  `*Word` and `*Lit` which report false for nil, shortly before the last v3
  release, so that nil checks can move to them ahead of value fields, if
  those go ahead.
