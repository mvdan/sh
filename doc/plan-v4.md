# Plan for v4

This document collects the breaking changes we want to make in the next major
version of `mvdan.cc/sh`, and how to get there. It is the single list of
them: the open issues titled `v4:`, the ideas left in other issues, and the
`Deprecated:` symbols accumulated since v3.0.0 (December 2019), together with
changes which make sense now that the module requires Go 1.26. The source
code does not carry `TODO(v4)` comments; a desired breaking change is added
here instead.

The v3 API is frozen. Everything below is a proposal to discuss, not a
commitment. Items marked with an issue number have more context there.
Identifiers are v3 names where the text describes v3, and v4 names where it
describes the design; for syntax nodes,
[Names in shell terms](#names-in-shell-terms) maps one to the other.

Each design section says what v3 does, then the design, with a draft of its
declarations where there is one, then what was rejected. An item marked
**Open** is undecided; [Open questions](#open-questions) lists them all.

- Across the module:
  [Principles](#principles),
  [Conventions](#conventions)
- Parser:
  [Syntax tree](#syntax-tree),
  [Parsing expansions in two layers](#parsing-expansions-in-two-layers),
  [Parsing input as it arrives](#parsing-input-as-it-arrives),
  [Dialects](#dialects)
- Interpreter:
  [Interpreter handlers](#interpreter-handlers),
  [Filesystems as io/fs](#filesystems-as-iofs),
  [Runner options and state](#runner-options-and-state),
  [Variables and environments](#variables-and-environments),
  [Exit status and errors](#exit-status-and-errors),
  [Paths and variable names on Windows](#paths-and-variable-names-on-windows),
  [Platforms without processes](#platforms-without-processes)
- Other packages:
  [Smaller changes by package](#smaller-changes-by-package),
  [Formatter and shfmt](#formatter-and-shfmt)
- Scope and migration:
  [Not in v4](#not-in-v4),
  [Silent behavior changes](#silent-behavior-changes),
  [Renames and removals](#renames-and-removals),
  [Process](#process),
  [Open questions](#open-questions)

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
- **Evolve, don't rewrite.** The parser changes what it does upfront, how it
  receives input, and the shape of its tree, and the interpreter changes how
  it is extended, but each is reworked in place rather than started over. v4
  is about the API surface and a handful of long-standing design mistakes.
- **Don't use new language features for their own sake.** Iterators earn
  their place because they replace worse designs. Generics mostly do not:
  the AST is an interface hierarchy and stays one, and internally they serve
  small helpers in the lexer, which is about the right scale. Do not add
  generic option or node types.
- **Room for additions.** The features wanted by open issues fit the new
  API without another break; see [Not in v4](#not-in-v4).

## Conventions

Rules which apply to every package, so that the sections below do not
repeat them.

- **Integer types.** Arithmetic results, array indices, and positions use
  `int64` in public APIs, as their range must not depend on the platform.
  Lengths and counts of what is held in memory, such as an indent width or a
  number of fields, stay `int`. Unsigned types are only used with a fixed
  size and where no arithmetic happens: `uint32` for the bitsets `Dialect`
  and `pattern.Mode`, and `uint8` for enumerations such as `OptState` and
  `ValueKind`. The platform-dependent `uint` is gone from `Pos`, `Indent`,
  and `pattern.Mode`, its three uses in v3.
- **Enumerations.** Those exposed as text, such as operators and `Dialect`,
  implement both `encoding.TextMarshaler` and `TextUnmarshaler`; the
  operators gained the latter in v3.14. A run of mutually exclusive
  booleans becomes one enumeration field, so that invalid combinations
  cannot be represented and a new form does not need another field.
- **Iterators.** Every callback-with-bool API becomes an `iter.Seq` or
  `iter.Seq2`, and `iter.Seq2[T, error]` is how an iterator reports errors.
  They are named like in the standard library: a plain name when there is
  no slice form, like `strings.Lines`, and a `Seq` suffix only next to one,
  like `strings.FieldsSeq`.
- **Errors.** Error types are returned as pointers and have pointer
  receivers, like `*fs.PathError`, so that there is one type to look for
  with `errors.AsType`. v3 returns `syntax.ParseError`, `syntax.LangError`,
  and the `expand` errors `UnsetParameterError`, `UnexpectedCommandError`,
  and `UnexpectedProcessError` as values, but `*syntax.QuoteError` and
  `*pattern.SyntaxError` as pointers, and all of them have value receivers.
  Errors from readers, handlers, and callbacks are wrapped rather than
  flattened into text.

### Options structs

Swap functional options for structs with exported fields (#801):
`ParserOptions` and `PrinterOptions` in `syntax`, and `Options` in `interp`
in place of `RunnerOption`; see
[Runner options and state](#runner-options-and-state). They are easier to
read in docs, cannot run arbitrary code, and are cheaper. `expand.Config`
already has this shape.

```go
func NewParser(opts *ParserOptions) *Parser
func NewPrinter(opts *PrinterOptions) *Printer
```

- **Zero values.** The zero value of every field is its default, so a
  default other than zero needs a way to ask for zero, such as a negative
  kill timeout to kill right away.
- **Constructors.** One takes a pointer to its options, where nil means the
  defaults, and copies them: `syntax.NewParser(nil)`, like
  `slog.NewTextHandler(w, nil)` and the `*expand.Config` of v3.
- **No changes afterwards.** `shfmt` builds a parser and printer per file
  rather than adjusting one, as most downstream users already do.
- **Invalid options.** `NewParser` and `NewPrinter` do not fail; `Parse` and
  `Print` report them.
- **Names.** Printer fields are named after the long `shfmt` flags, so
  `SwitchCaseIndent` becomes `CaseIndent`.
- **A starting position.** `ParserOptions` gets a `Pos` whose zero value is
  the start of a file. A fragment then keeps the positions it has in the
  file which holds it, such as a script embedded in a Makefile, with
  `StopAt` marking its end.

## Syntax tree

### The grammar's levels

v3 uses `Stmt` at every level of the grammar. A `Stmt` holds a command with
its redirections, `!`, and a terminator like `&`, and the operands of
`BinaryCmd` are `Stmt` too, for both `&&` and `|`. In the POSIX grammar, and
in how Bash behaves, each of those belongs to a different level:

- A list is a sequence of AND-OR lists, each terminated by `;` or `&`, so
  `a && b &` runs the whole AND-OR list in the background. POSIX puts it
  that way itself: "If an AND-OR list is terminated by the control operator
  `&`". Zsh calls AND-OR lists sublists, each "terminated by" `;`, `&`,
  `&|`, or `&!`, even though it then only runs the last pipeline of the
  sublist in the background.
- An AND-OR list joins pipelines with `&&` and `||`.
- A pipeline joins commands with `|`, and `!` and `time` apply to it, so
  `! a && b` only negates `a`.
- A command carries its own redirections, so `{ a; } >f | b` only
  redirects the brace group.

As one type serves every level, v3 can represent `&` on a pipeline element
or a function body, and `!` on an operand of `|`. Bash's own `COMMAND`
struct in `command.h` is just as uniform, with flags for `!`, `time`, and
`&` next to its redirections, but it is built for executing commands. Our
tree is mainly read by formatters and linters, which are better served by
the grammar's levels.

So each level gets its own node, as a draft:

```go
// AndOr is an AND-OR list: commands joined by && and ||,
// up to a terminator. It is the element of a list.
type AndOr struct {
	Comments []Comment
	Cmds     []Command // never empty
	Ops      []AndOrOp // len(Cmds)-1
	Term     Terminator // none, ; & |& &| &!
	TermPos  Pos
}

// Pipeline is commands joined by | and |&,
// optionally preceded by "!", "time", or both in either order.
type Pipeline struct {
	Bang     Pos // "!", if any
	Time     Pos // "time", if any
	TimeForm TimeForm
	Cmds     []Command // may be empty
	Ops      []PipeOp  // max(len(Cmds)-1, 0)
}

type Command interface {
	Node
	// Redirects returns the Redirs field of the commands which have one.
	Redirects() []Redirect
}

type SimpleCmd struct {
	Assigns []Assign
	Args    []Word
	Redirs  []Redirect
}
```

Lists hold their elements by value; see
[Values rather than pointers](#values-rather-than-pointers).

- **`AndOr`** replaces `Stmt` as the unit of a list, as well as `BinaryCmd`
  for `&&` and `||`, since a terminated AND-OR list is exactly what a `Stmt`
  represents at the list level. It is not a `Command`, so it cannot nest
  inside `Cmds`. The fields holding a list, such as `Block.Stmts` and
  `File.Stmts`, are renamed to `List`, after POSIX's `compound_list`.
- **Its terminator** is an enumeration with a position, replacing
  `Background`, `Coprocess`, and `Disown`, which also tells Zsh's `&!` from
  `&|`.
- **Comments** stay in one position-sorted list on each `AndOr`, as on
  `Stmt` today: those before it, after an operator as in `a &&  # c`,
  inside the header of a compound command below the list level, as in
  `a && for i in x  # c` with `do` on the next line, and after its
  terminator. The printer already splits such a list by position.
  Per-node comment fields cannot cover the headers of every compound
  command, and neither would one list on the file like `go/ast` has.
- **`Pipeline`** replaces `BinaryCmd` for `|` and `|&`, and holds the
  positions of `!` and `time`, replacing `Stmt.Negated` and `TimeClause`.
  Positions rather than booleans keep `time ! false` and `! time false`
  apart, so the printer keeps the order as written. Flat lists match Bash's
  left associativity and keep long chains from nesting deeply.
- **A lone command has no `Pipeline`**, which only appears with more than
  one command, `!`, or `time`. So `echo foo;` is an `AndOr` holding one
  `SimpleCmd`, reached as `andOr.Cmds[0]` rather than v3's `stmt.Cmd`. Code
  which ranges over `Cmds` also handles `a && b`, which a type switch on
  v3's `stmt.Cmd` would miss inside a `BinaryCmd`.
- **An empty `Pipeline`** is a lone `!`, valid in Bash and Zsh, or a lone
  `time`, valid in Bash, mksh, and Zsh. `! !` stays rejected, as Bash and
  mksh cancel the two out while Zsh and dash reject it.
- **A `Pipeline` nests in another** only as its last command, and only when
  it starts with `!` or `time`. As the only command, it holds a repeated
  prefix, as in Bash's `time time true` and `! time ! true`. After a `|`,
  it is only valid in mksh and Zsh, where `a | time b | c` times `b | c`,
  and mksh does the same with `!`; in Bash, `time` after `|` is a plain
  word.
- **Redirections** move onto commands. Simple commands get a `Redirs`
  field, as in POSIX's `simple_command`, and so do compound commands, as in
  `compound_command redirect_list`. Zsh also takes them before a compound
  command, as in `>f { echo hi; }`, so the position of a compound command
  covers its redirections on either side.
- **`Redirects`** is a method on `Command`, as a field and a method cannot
  share the name `Redirs`. It returns nil for the commands which take none,
  such as `Pipeline` and `FuncDef`. The interpreter and the printer treat
  the redirections of every command alike, and would otherwise each need a
  type switch over some fifteen commands. `Walk` visits a command's
  redirections last, as v3 does for a `Stmt`.
- **Every command is real, never nil.** A lone assignment like `foo=bar` is
  a simple command with only assignments, and a lone `>f` one with only a
  redirection, as in POSIX, where "if no command name results", the
  assignments affect the current shell.
- **Below the list level**, what held a `Stmt` holds a `Command`:
  `FuncDecl.Body`, `CoprocClause.Stmt`, and `TestDecl.Body`.

Rejected: one list of elements, each an operator with its command, in place
of the parallel `Cmds` and `Ops`. It turns the common case into
`andOr.Elems[0].Cmd`, and puts the operator on the wrong side for one of
the two levels, as `&&` decides whether the command after it runs while
`|&` redirects the command before it. It does not make the length rule
structural either, as the first element has no operator. Oils uses parallel
lists too. Their cost is that a `typedjson` reader pairs operators with
commands by index.

The tree gets no deeper for common code, and flatter for some, counting
the nodes from an element of a list down to the command, both included:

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
tree, an `else` no longer nests an `IfClause` and `ForClause` reaches its
words one node sooner, while subscripts gain a node, and the lists of loops
and `if` branches sit one level deeper, in a `Body`; see
[Changes by node](#changes-by-node).

The cost is that every walker which reads `Stmt` or follows `BinaryCmd`
changes, and that about a dozen compound command types get a `Redirs`
field.

The types cannot express every rule, so the docs state them and the
printer rejects trees which break them: the length of `Ops`, a `Pipeline`
inside `Pipeline.Cmds` other than as described above, a `Pipeline` with one
command and neither `!` nor `time`, and a Zsh `coproc` of a pipeline
anywhere but directly in an `AndOr`.

### Changes by node

Two kinds of fixes recur. Some nodes sit at the wrong level of the grammar,
checked against Bash's `command.h`, the POSIX grammar, and what Bash, mksh,
and Zsh accept. Others hold mutually exclusive booleans, which become an
enumeration as per [Conventions](#conventions).

- **`ArithmExp`**: an enumeration in place of `Bracket`, for the deprecated
  `$[ ]`.
- **`ArrayElem`, `Assign`**: `ArrayElem` cannot append, as in
  `a=([1]=1 [1]+=2)`, which Bash and Zsh accept and v3 rejects. Give it an
  append flag, and both of them the position of their `=` or `+=`. Their
  subscripts become a `Subscript` node; see
  [Subscripts as words](#subscripts-as-words).
- **`CaseClause`**: its body takes the form enumeration of the loops below,
  absorbing `Braces`, for the brace form `case a { a) echo ca ;; }` of mksh
  and Zsh.
- **`CmdSubst`**: an enumeration in place of `Backquotes`, `TempFile`, and
  `ReplyVar`, naming the latter two after what they mean rather than how
  mksh implements them.
- **`CoprocClause`**: `Stmt` becomes a `Body` command. Bash's `coproc` takes
  a single command, while Zsh's takes a whole pipeline, as in
  `coproc a | b`. Zsh's is a prefix rather than a command, as `! coproc a`
  and `a | coproc b` are errors there, so such a clause only appears
  directly in an `AndOr`.
- **`DeclClause`, `LetClause`**: `DeclClause.Args` is a list of `Assign`, so
  options like `-x`, quoted words like `"b=1"`, and expansions like `$c` all
  become naked assignments with no name, and an argument like `a-b=1` is
  an invalid name (#1472). Bash keeps them all as words and only flags
  unquoted `name=value` words as assignments. Make the field a list
  of either words or assignments, and drop `Assign.Naked`, which only
  exists for this.

  Both are commands which take prefix assignments and redirections like
  simple commands do, as in `a=1 let b=(1+2)` and `>f declare x`, but v3
  has `DeclClause.Assigns` only, and makes `a=1 let x` a `CallExpr`, so
  `a=1 let b=(1+2)` fails to parse. Give both the `Assigns` and `Redirs`
  fields of `SimpleCmd`, where redirections may sit between the arguments,
  as in `declare >f x=1`. Bash only takes an array after such a
  redirection as a syntax error, as in `declare >f x=(1 2)`.

  Rejected: merging both into `SimpleCmd`, as Bash's own tree does with
  flags on its words. The arguments of every simple command would become a
  list of words or assignments.
- **`ForClause`, `ArithmFor`**: `ForClause` covers word lists and C-style
  headers via its `Loop` interface, so `select ((;;))` can be represented.
  Bash has separate `FOR_COM` and `ARITH_FOR_COM` types, sharing only the
  body. Split out an `ArithmFor` command which absorbs `CStyleLoop`, and
  drop the `Loop` interface, folding `WordIter` into `ForClause`. Its
  keyword, `for`, `select`, or `foreach`, is an enumeration, and `Name` and
  `Names` join into one field, even if it is mildly annoying to non-Zsh
  users.
- **`FuncDecl`**: its `Body` is a command, which as a compound command has
  its own redirections, applied on each call. Bash requires a compound
  command there, but dash, mksh, and Zsh accept `f() echo hi`, and mksh
  also accepts `f() ! a | b`. An enumeration replaces `RsrvWord` and
  `Parens`, where both being false is invalid, and `Name` and `Names` join
  into one field.

  Zsh anonymous functions get a node of their own, as they run immediately
  rather than declaring anything, and take arguments and redirections
  after the body in any order, as in `() { cmd; } >f arg`. A function
  definition then always has a name, and no redirections.
- **`IfClause`**: it represents `elif` as a nested `IfClause`, like Bash
  does, but also `else`, as an `IfClause` with no condition. Bash's `else`
  is a plain command list. A nested `IfClause` is also a command, so with
  redirections on commands it would get a `Redirs` field which no shell
  allows. Give it a flat list of branches, the `if` and then each `elif`,
  each with its position, condition, and body, and the `else` body with its
  position. With the `if` in the list, code which ranges over the branches
  cannot miss the `elif` conditions, as code reading only the clause's own
  condition would. Each branch keeps the comments before the next keyword,
  which v3 splits between `Last` and `ThenLast` by column.
- **`ParamExp`**: one operator token in place of `Excl`, `Length`, `Width`,
  and `IsSet`, which also does away with the unclear name `Excl`. Its
  `Index` and `Subscripts` become one `Subscripts` list.
- **`Pipeline`**: an enumeration for the form of its `time`: plain,
  `time -p`, and the forms with `--`, which Bash treats as part of the
  keyword, replacing `TimeClause.PosixFormat` and `DashDash`. Whether there
  is a `time` at all is its position, which also orders it against `!`.
- **`Redirect`**: `N` holds both a file descriptor number and a `{varname}`
  with its braces as one literal, so `exec {a[$i]}>f` cannot be
  represented: v3 parses `{a[$i]}` as an argument, and prints `{a[$i]} >f`,
  which Bash runs as a command named `{a[2]}`. Give it a separate variable
  field, holding a name and an optional `Subscript`, as Bash's `REDIRECT`
  holds either a number or a word.

  A here-document's delimiter is literal text even where it looks like an
  expansion, as in `cat <<$x` or `cat <<${x:-a b}`, which Bash accepts and
  v3 rejects. Keep `Word` able to hold such a delimiter as literal parts,
  so that accepting it needs no node changes.
- **`TryClause`**: it holds two `Block` nodes, each a command, which would
  also get redirections; Zsh rejects one between the first block and
  `always`. Give it two lists with the braces' positions instead.
- **`WhileClause`**: its keyword, `while` or `until`, is an enumeration.

The body of a loop or of an `if` branch becomes a struct shared by
`ForClause`, `ArithmFor`, `WhileClause`, `RepeatClause`, and `IfClause`, as
a draft:

```go
// Body is the list which a loop or a branch of an if clause runs.
type Body struct {
	Form        BodyForm // keywords, braces, "end", or short
	Open, Close Pos      // such as "do" and "done"
	List        []AndOr
	Last        []Comment
}

type IfClause struct {
	Branches []IfBranch // "if", then each "elif"
	ElsePos  Pos
	Else     *Body // nil without an "else"
	FiPos    Pos
	Redirs   []Redirect
}
```

- **The form** is `do` and `done` or `then`, braces, `end`, or Zsh's short
  form. It also tells a `foreach` loop with a `do` body apart from a `for`
  loop, which v3 cannot, and covers Zsh's brace and short forms of `if`, as
  in `if [[ -n x ]] echo short`, which v3 rejects, so that adding them
  later is not another breaking change.
- **It belongs to each body** rather than to the clause, as Zsh accepts
  `if [[ -n x ]] { a } elif [[ -n y ]]; then b; fi`. A closing `fi` is
  optional after a brace body of `if` or `elif`, and an error after one of
  `else`.
- **A short body** holds one AND-OR list, not a command, as Zsh runs
  `for x (a b) echo $x && echo y` as one body. That list has no
  terminator: in `for x (a b) sleep 1 &`, the `&` puts the whole loop in
  the background, so it belongs to the `AndOr` holding the loop.

**Open:**

- How the operands of a `ParamExp` are laid out. Only one of `Modifiers`,
  `Slice`, `Repl`, `Exp`, and `Names` can be set, and the flat structure
  takes up space, so they may join into one field or type, which has to
  cover Zsh modifiers and `${!prefix*}`. The prefix operator stays apart
  from them, as Zsh combines the two in `${#name:#pattern}` (#1495). At
  160 bytes each, `ParamExp`
  nodes are a fifth of the node bytes in the scripts of
  `syntax/testdata/bench`, while seven in eight are a plain `$a` or
  `${a}`, so the operands should sit behind a pointer which those leave
  nil.
- What the printer does with a brace-form `if` which has no `fi` and is
  followed by a redirection, `|`, or `&&`. Zsh only accepts those after an
  explicit `fi`, unlike after its brace-form loops, so the printer either
  adds the `fi` or rejects the tree.
- How `DeclClause.Args` holds either a word or an assignment: an interface,
  which allocates each argument, or an element with room for both.
- Where the comments inside `[[ ]]` are kept. v3 cannot keep one in place
  right before a `&&` which starts a line (#1019), and the comments of an
  `AndOr` described above do not cover it.
- Whether `Body` is the right name.

### Values rather than pointers

v3 holds every child node through a pointer, like `go/ast`:
`CaseClause.Word` is a `*Word`, and `CallExpr.Args` a `[]*Word`. Each node
is then a heap object of its own, and only its docs say which children a
parsed tree always has: `Redirect.Word` is never nil, while
`Redirect.Hdoc` usually is, and so is `ArrayElem.Index` in `(x y)`. The
parser softens the cost by allocating `Lit`, `Word`, and `Stmt` in
batches.

In v4, a child is a pointer only where it may be missing, or where an
interface holds it:

- **A child which is always there is a value field**, as part of its
  parent: `Redirect.Word`, `CaseClause.Word`, `Assign.Name`,
  `DeclClause.Variant`, and the `Body` of a loop. It cannot be nil, and
  takes no allocation.
- **A child which may be missing is a pointer**, nil when it is:
  `Assign.Array`, a `Subscript`, and the `else` body of an `IfClause`.
- **A `Word` or `Lit` field is always a value**, following `Pos`: the zero
  value means that there is none, `IsValid` reports it, and the docs of a
  field which can be unset say "if any". Those fields are the value of an
  assignment, which `a=` lacks, `Redirect.Hdoc`, the file descriptor of a
  `Redirect`, and the words of
  [two-layer parsing](#parsing-expansions-in-two-layers) whose contents
  can be empty.
- **Lists hold values**: `[]Word`, `[]AndOr`, `[]Assign`, `[]Redirect`,
  `[]CaseItem`, `[]ArrayElem`, `[]IfBranch`, and `[]Lit`, like `[]Comment`
  in v3. A list is never missing, only empty.
- **Interfaces hold pointers**, as in v3. `Command`, `WordPart`,
  `TestExpr`, `ArithmExpr`, and `Node` itself are only implemented by
  pointer types, so a literal in `Word.Parts` is a `*Lit`, each command is
  allocated on its own, and type switches read as they do today. `Walk`
  and `Preorder` pass the address of a value field or of a list element.
- **A field is set unless its docs say "if any"**, whatever its kind, which
  is v3's rule too. A pointer field also says so by its type, so the docs
  are the only guide for `Pos`, `Word`, `Lit`, and interface fields. Most
  interface fields are never nil, like `TestClause.X` and `FuncDef.Body`;
  `ParamExp.NestedParam` is the exception.

The drafts above follow these rules, and so does an assignment:

```go
type Assign struct {
	Name   Lit
	Index  *Subscript // a[i]=, nil otherwise
	Append bool       // +=
	OpPos  Pos
	Value  Word   // =val, if any
	Array  *Array // =(arr), nil otherwise
}

// IsValid reports whether the word is set, like [Pos.IsValid].
// The zero value is not: it has no parts, and its position is not valid.
func (w *Word) IsValid() bool

// IsValid reports whether the literal is set. The zero value is not.
func (l *Lit) IsValid() bool
```

How `Word` and `Lit` compare to `Pos`:

- **Validity is about contents**, not positions, as a tree built by hand
  has none: a `Word` is valid when it has parts, and a `Lit` when it is not
  the zero value. A parsed `Word` which is valid has a position, as in v3,
  which may be a recovered one.
- **An invalid one is safe to use**, like an invalid `Pos`, whose methods
  give zeros: `Pos` and `End` give the zero position where `Word.Pos`
  panics in v3, and `Word.Lit` the empty string.
- **Recovery stays with positions.** A required word which is missing with
  `RecoverErrors` is valid, holding a literal at a recovered position, as
  in v3, so `IsRecovered` is not repeated on either type.
- **`Walk` skips an invalid one**, like a nil pointer.
- **The type does not say** which `Word` and `Lit` fields are always set,
  so their docs and `schema.cue` do.

What follows from it:

- **What it saves.** In the scripts of `syntax/testdata/bench`, `Lit` and
  `Word` are 54% of all nodes, and about half of all nodes become part of
  their parent: every list element, nearly every word, and over a third of
  the literals, as the names of variables. The count of allocations falls
  by less, as v3 batches the most common ones; a pointer per node, a hop
  to read it, and the batching go away as well. Measure with
  `BenchmarkParse` as each type changes.
- **What still allocates.** Whatever an interface holds, and an optional
  child which is present, such as an array. Also a one-element array for
  the parts of 97% of words and for the commands of over nine in ten
  `AndOr` lists; the parser carves those from shared arrays, as v3 does
  for words.
- **Addresses.** The pointer which `Walk` passes points into the parent,
  so it identifies a node for as long as the parent's list does not grow.
  A cache keyed by node, like that of
  [the second layer](#the-second-layer), works on a tree which is not
  being modified, while a tool which rewrites a tree cannot keep such a
  pointer across an `append`. Holding one keeps the whole list alive, as
  with v3's batches.
- **Ranging.** `for _, w := range cmd.Args` copies each word, and `&w` is
  not the address which `Walk` passes. Code which needs the node itself
  ranges by index.
- **Unset words read as empty.** Ranging over the parts of an invalid
  word does nothing, and the functions of `expand` which take one word give
  the empty string for it, as they do for nil in v3, which is what the
  shell does wherever a word can be left out. Code which forgets to check
  gets that, or an invalid position, rather than a nil dereference.
- **Passing words.** `expand` takes `[]syntax.Word` for many words and
  `*syntax.Word` for one, so `Args` and `&assign.Value` are passed as
  they are.
- **Building lists.** The parser builds each list on a scratch stack and
  copies it out at its final length, as growing a list of large elements
  wastes more than growing one of pointers. Until then the parser cannot
  keep a pointer to an element, as v3's queue of pending here-documents
  does to each `Redirect`.
- **`typedjson`** encodes the same JSON either way, leaving out an invalid
  word like a nil pointer. `schema.cue` already requires the fields which
  the parser always sets, and v3's `TestNilFields` checks them and the docs
  against the trees of the parser's test cases. In v4, the value fields
  are the required ones, which `TestSchema` checks against the Go types.
  `Word` and `Lit` fields keep the check against the test cases: a
  required one is valid in all of them, and any other is invalid in at
  least one.

Rejected:

- Pointers for the words and literals which can be unset, so that the
  type says which those are. Most are present, such as the values of over
  four in five assignments and of nearly every array element, so each would
  cost an allocation, and `ParamExp.Param` would need one for every `$a`
  just because Zsh can omit the name.
- Zero values in place of nil for larger nodes too. An `Array` and a
  `Subscript` would add a hundred bytes to every `Assign`, where one in
  ten has either.
- Structs in place of the `WordPart` and `Command` interfaces, or a word
  which holds a lone literal inline. Two in three words are one literal,
  which still costs a `Lit` and its place in `Parts`, but the tree stays
  an interface hierarchy as per [Principles](#principles), with one way to
  read a word.
- A tree of indices into arrays held by the file, as in Zig's compiler.
  It allocates the least, but nodes could not be built or rewritten as
  plain Go values, nor read without the file at hand.
- An optional value type, generic or with a flag, in place of the nil
  pointers. It reads worse than a nil check, and the missing children are
  the rare ones.

### Positions and ranges

- **Here-documents** are the one place where a child lies outside its
  parent's range, as the body follows the line. v3 extends the body's
  `Lit` to the closing word, so in `cat <<EOF && echo hi`, the `Stmt`
  holding `cat <<EOF` ends past its parent `BinaryCmd`, and `Redirect.End`
  covers the closing word only when the body is not empty. With
  redirections on commands, a command ending after the body would also
  overlap the next element of a pipeline. Instead, `Redirect.End` is the
  end of the delimiter word, the
  body word ends at its last newline, and `ClosePos` gives the closing
  word. Only `Script.End` covers a here-document at the end of the input;
  every other node ends where its own tokens do.
- **End positions come from the lexer** rather than from adding a length
  to a child's end, which is wrong across escaped newlines and spaces, as
  in `a[ 1 ]=` or `@(a\` followed by `)` on the next line. v3 records the
  ends of closing words like `fi` and `done` in separate fields such as
  `IfClause.FiEnd`, which can become the positions of those words.
- **Missing positions** which tools need to point at are recorded: the
  parentheses of `FuncDef`, the `|` of a `CaseItem`, the `;` separators of
  an `ArithmFor`, `-p` after `time`, and the operators of `ParamExp`,
  `Substr`, and `PatSubst`.
- **`Pos`** exposes `Offset`, `Line`, and `Col` as `int64` rather than
  `uint`, so that the internal bit packing can change later and `NewPos`
  can report overflows to the caller. A plain `int` like in `go/token`
  would not do, as on 32-bit platforms it cannot hold the offsets past
  2GiB which `Pos` supports today.

### Names in shell terms

Some node names come from Go's `go/ast` rather than from shells, such as
`File`, `CallExpr`, and `FuncDecl`, or are terms which shell documentation
never uses, such as `Block` and `CStyleLoop`. Name them after the POSIX
specification and its grammar, the Bash and Zsh manuals, and Bash's own
source instead, which is what users of the package read alongside it.

Keep names short. The other names, such as `Lit`, `ParamExp`, `IfClause`,
and most field names and operator constants, are already shell terms in a
short form and stay, as does the `Command` interface, after POSIX's
"A command is one of the following". The few fields and constants which
change are in [Renames and removals](#renames-and-removals).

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
| `Slice` | `Substr` | Bash "substring expansion" |
| `Replace` | `PatSubst` | Bash "pattern substitution" |

The arithmetic expression nodes keep their names as they move to the second
layer.

**Open:**

- What `ArithmExpr` is renamed to. It differs from the `ArithmExp` node by
  one letter, and the obvious `Arithm` is the name of the method drafted in
  [The second layer](#the-second-layer).
- What `Expansion` is renamed to, which should come from the Bash manual
  too.

## Parsing expansions in two layers

Shells parse arithmetic when they evaluate it, not when they parse the
script. In Bash, `x="1 +"; echo $(( $x 2 ))` prints `3`, `${x:1 + }` in a
branch which never runs is not an error, and a syntax error in `$((1+))`
is only reported when it runs. The same goes for `let` arguments, the
parts of `for ((;;))`, substring offsets, and subscripts.

v3 parses all of these upfront into detailed nodes. It rejects valid
scripts, such as `let $1=$1+1` (#1489), cannot represent expansions which
depend on run-time values, and carries every dialect's arithmetic syntax in
the main tree.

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
- The second layer is exported from `syntax`: it parses a word into an
  arithmetic expression in the parser's dialect. It takes either a `*Word`,
  for static analysis, where `$x` stays an operand, or a string, for use
  after expansion as Bash does. `expand` and `interp` call it at run time,
  and cache the results outside the tree, so that runners sharing a tree
  stay safe for concurrent use. Linters and the printer call it on demand,
  and fall back to the word when it does not parse as written. See
  [The second layer](#the-second-layer).
- What Bash parses in its grammar stays in the first layer: `[[ ]]` test
  expressions, assignments, and declaration arguments. Brace expansion
  already works the second way, via `SplitBraces`.

No command node types are lost: `ArithmCmd`, `ArithmExp`, `ArithmFor`, and
`LetClause` hold words where they held expressions, and `DeclClause` keeps
its assignments. Bash recognizes a literal `declare` or `let` while
parsing: `declare a=(1 2)` and `let a=(1+2)` work, while
`x=declare; $x a=(1 2)` and `\let a=(1+2)` are syntax errors. What leaves
the tree is the arithmetic expression nodes, such as `BinaryArithm`, which
become second-layer types, and mksh's unsigned `$((# x))`, which becomes
part of the arithmetic word.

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
error in Bash (#1471). Zsh flags and modifiers stay literal text in the
first layer, as in v3.

Words in the first layer follow the lexing rules of their context:

- Arithmetic follows double-quote rules: single quotes protect a closing
  `)` or `]` but stay literal, so `$(( '1' + 1 ))` is an error, as in
  Bash and v3.
- Parameter expansion operands follow their operator, as above.
- Contents can be empty, as in `$(( ))`, which is `0`, `for ((;;))`, and
  `${a:-}`. Such words are the zero value, as per
  [Values rather than pointers](#values-rather-than-pointers), and
  positions come from the surrounding brackets.

What follows from it:

- Arithmetic and parameter expansion syntax errors are reported when the
  expansion runs, like Bash, rather than failing the whole parse.
- The tree and the `typedjson` schema shrink, losing the arithmetic nodes.
- `ExtGlob` goes away, and its contents are lexed as an ordinary word:
  `@(`, `|`, and `)` become literal text like `*`, and quotes and
  expansions inside become normal word parts, as v3 already does for a
  pattern which holds quotes or expansions.
- The printer formats arithmetic, such as `$((a+b))` as `$((a + b))`, by
  running the second layer, and prints the word as written when that
  fails. It formats `$(($x+1))` too, as v3 does. The first layer then keeps
  arithmetic literals exactly as written, blanks and newlines included, and
  the printer needs a dialect, which it does not have in v3.
- `shfmt` does not report `$((1+))`, which v3 rejects: it prints it as
  written and succeeds. `bash -n`, and the same flag in dash, mksh, and Zsh,
  accept it, `true || echo $((1+))` is a valid script, and a gap in our
  arithmetic grammar for some dialect would otherwise reject valid scripts
  again. A linter finds such typos via the second layer.

**Open:** whether an expansion written in another dialect's syntax, such as
Zsh's `${(%):-%x}` or ksh's `${.sh.file}` when parsing Bash, stays a
`LangError` in the first layer or also becomes a word which fails when it
runs, as `bash -n` accepts both (#1471).

### The second layer

Bash expands the whole arithmetic word and then parses the resulting text,
so one node can parse differently each time it runs, and v3 gets these
wrong by evaluating the tree as written:

- `x='1+2'; echo $(( $x * 2 ))` prints `5`, as the text is `1+2 * 2`; v3
  prints `6`. Likewise `e=; echo $(( 1 + $e ))` is an error rather than `1`,
  and `x=y; echo $(( $x++ ))` increments `y`.
- Every expansion runs before anything is evaluated, so
  `$(( 0 && $(cmd) ))` runs `cmd`, which v3 skips.
- Quotes in the script are removed and their text parsed, so
  `$(( "1 + 2" * 3 ))` is `7`; v3 prints `9`. Quotes which come from an
  expansion are syntax errors.
- The value of a variable used as an operand is parsed as an expression
  too, but not expanded, except within a subscript: `x='a[$i]'; echo $((x))`
  expands `$i`.

So a result can only be cached per node when the word holds nothing but
literals. As a draft:

```go
// Arithm parses w as an arithmetic expression without expanding it.
// Any part other than a literal, such as $x, $(cmd), or "quoted",
// is kept as an operand or a piece of one.
//
// static reports whether w only holds literals without backslashes.
// The result is then what the shell gets when it evaluates w.
// Otherwise the shell expands w and parses the text,
// like [Parser.ArithmString], so x is the structure as written,
// and err may not happen when it runs.
func (p *Parser) Arithm(w *Word) (x ArithmExpr, static bool, err error)

// ArithmString parses text which was already expanded.
// Expansions and quotes are syntax errors, as text is not expanded twice,
// except within a subscript such as a[$i], which is kept as a word.
func (p *Parser) ArithmString(src string) (ArithmExpr, error)
```

- They are methods on `Parser`, which holds the dialect and the starting
  position, and whose first layer `ArithmString` needs for subscripts. They
  cannot live in another package, as the printer calls them.
- `ArithmString` replaces v3's `Parser.Arithmetic`, which `expand` and
  `interp` already use at run time on the values of variables. That one
  accepts `$y` and quotes, which Bash rejects in expanded text, and
  allocates node batches sized for a whole script on each call.
- An expression is a `BinaryArithm`, `UnaryArithm`, `ParenArithm`, Zsh's
  `CallArithm`, a new `VarArithm` holding a name and its subscripts, or a
  `Word` for a number or for an operand holding expansions. Nodes parsed
  from a word have positions in the script, which needs each literal of an
  arithmetic word to be contiguous source text. Those parsed from a string
  have offsets into it, and `interp` reports the enclosing node instead.
- Errors are a `*ParseError` which never unwraps to `io.ErrUnexpectedEOF`,
  as a [`LineParser`](#parsing-input-as-it-arrives) would otherwise wait
  for more input after `$((1+))`.
- `Expander` evaluates a static word from its cached tree without
  expanding anything. Any other word is expanded once and in full, and the
  text is parsed via `ArithmString`, with a second, bounded cache keyed by
  that text, which also serves the values of variables. Both are shared by
  an `Expander` and its clones for subshells.
- What a syntax error does depends on where it is, as in Bash:
  `$((1+))`, `${x:1+}`, and `a[1+]=3` abandon the rest of what Bash read as
  one unit, which is the line or the compound command spanning several,
  along with any running function, while `((1+))`, `let '1+'`, and
  `[[ 1+ -eq 2 ]]` fail with status 1 and carry on.
- `typedjson` only encodes the words.

**Open:** whether run-time parsing is cheap enough for arithmetic holding
expansions, which is common in loops. Static contents like `$((i + 1))`
cost a map lookup once cached, but `$(( $i + 1 ))` yields new text on each
iteration and is parsed each time, as in Bash. Measure both forms in a long
loop against v3. If the second regresses, the tree as written can be
evaluated when each expansion yields a number or a name, where the result
is the same.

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
commas in `${a[1,3]}`.

Unlike Zsh, Bash performs quote removal on subscripts, but whether it does
depends on the array's type at run time: `${a['k']}` works on an
associative array, while `${a['1']}` on an indexed one is an arithmetic
error. So subscript words keep their quoted parts, and when `interp`
evaluates one as arithmetic via the second layer, single-quoted parts go
back to text with their quotes.

**Open:** whether the second layer parses Zsh subscripts, with their flags
and ranges, which would need nodes to replace `FlagsArithm`, or leaves them
as words for `expand` to split.

### Ambiguous prefixes

Two prefixes cannot be told apart by the next token (#686). `$((` may start
an arithmetic expansion or a command substitution beginning with a
subshell, and `((` an arithmetic command or nested subshells. In Bash, `[`
in `a=([` may start a subscript, as in `a=([3]=x)`, or a glob, as in
`a=([^_]*.txt)` (#558), which v3 fails to parse as it commits to a
subscript.

#686 proposes forking the parser state at such a prefix, with a limit on
how deeply forks nest. That is not needed, as Bash settles both with a
rule which a stream parser can follow without backtracking:

- For `((` and `$((`, Bash reads ahead to the `)` matching the second `(`,
  skipping quotes and escapes, and parses arithmetic only if another `)`
  follows right away. The read-ahead is bounded only by the input, which
  #686 set out to avoid, but Bash holds the whole construct in memory too.
  Keeping the matching positions
  found avoids scanning nested prefixes like `((((x) ) ) )` repeatedly.
  v3 does this within its read buffer.
- For subscripts, a `[` at the start of an array element, or after a name
  before the command name, is read up to its matching `]` as part of the
  word, blanks included: `a=([1 + 1]=x)` and `a[1 + 1]=x` set index 2,
  and `a=( [1 + 1] )` holds the single element `[1 + 1]`. The word is a
  keyed element or an assignment only if `=` or `+=` follows the `]`, and
  otherwise an ordinary word, so `[^_]*.txt` globs. With subscripts as
  words, the bracketed text is a word either way, so nothing is parsed
  twice. Zsh splits such words at blanks. So does mksh within `a=( )`,
  where it has no keyed elements, while its `a[1 + 1]=x` sets index 2 like
  Bash.

## Parsing input as it arrives

The parser pulls its input from an `io.Reader` and keeps its state on the Go
call stack, so it can only wait for more input by blocking in `Read`.
`InteractiveSeq` relies on that: it reports an incomplete command from
inside `Read`, and `Parser.Incomplete` is only safe to call while the parser
is blocked on a read.

That suits a caller which has a reader to give, but not a host which owns
the input loop: a line editor, a browser terminal, or an editor extension,
which is handed each line as it is entered and must answer right away
whether to run it or to prompt for more. #294, #1100.

Such a host can run `InteractiveSeq` in a goroutine and feed it through a
pipe, which works even on js/wasm, in a WASI reactor, and from C. But it is
fragile. The iterator ends at the first syntax error, after which the next
line deadlocks, killing a wasm instance. Dropping a half-typed command
means faking an end of input, and positions start over. So hosts work
around it: u-root's shell parses each line on its own and loses commands
which span lines, while sh-syntax and the `mvdan-sh` package of old each
buffer and parse again by hand.

Add a parser which is fed its input and never blocks, as a draft:

```go
// A LineParser parses shell input as it arrives, such as the lines
// typed at a prompt, without ever waiting for more.
type LineParser struct{ /* unexported */ }

func NewLineParser(opts *ParserOptions) *LineParser

// Feed adds src to the input and returns the commands it completes.
// They are returned once the line which completes them is fed,
// as an interactive shell runs them. Any input after that is kept
// for the next call, including a last line without its newline.
//
// A syntax error is returned along with the commands of the lines
// before it, and drops the rest of the input fed so far,
// starting with the line which holds the error.
func (lp *LineParser) Feed(src string) ([]AndOr, error)

// Incomplete reports whether more input is needed: an unfinished command,
// such as after `&&`, in an open quote, or before a here-document's
// closing word, or a last line without its newline.
func (lp *LineParser) Incomplete() bool

// Finish parses the pending input as the end of the input.
// An unfinished command is an error wrapping [io.ErrUnexpectedEOF],
// other than a here-document without its closing word, as in [Parser.Parse].
func (lp *LineParser) Finish() ([]AndOr, error)

// Discard drops the pending input, such as when the user interrupts
// an unfinished command. Positions carry on.
func (lp *LineParser) Discard()

// Seq feeds each line read from r, yielding once per line.
func (lp *LineParser) Seq(r io.Reader) iter.Seq2[[]AndOr, error]
```

- **Whole lines.** `Feed` parses up to the last newline it was given and
  keeps the rest, so `Feed("ech")` does not see a complete `ech`. A line
  editor strips the newline, so it calls `Feed(line + "\n")`; forgetting to
  shows at once, as `Incomplete` stays true.
- **Commands are returned by line**, like Bash runs them:
  `echo a; if true; then` returns nothing until the line with its `fi`.
  v3's `InteractiveSeq` yields `echo a` right away and again with the
  `if`, leaving it to the caller to check `Incomplete`.
- **After a syntax error** the pending input is dropped and the parser
  stays usable, as interactive Bash reads the next line afresh and runs
  nothing from `echo a; fi; echo b`. `Seq` replaces `InteractiveSeq` and
  carries on as well, where v3's iterator ends, and `gosh` exits.
- **Built on the existing parser.** The input fed since the last line which
  ended a command, with no here-document open, is parsed again from its
  start with the end treated as EOF. An incomplete result, the
  `io.ErrUnexpectedEOF` of
  [Exit status and errors](#exit-status-and-errors), is a wait for more
  input, and positions continue via the starting position. A prototype
  matched `StmtsSeq` on a few hundred real scripts, positions included.
- **What counts as incomplete.** Parsing with the end as EOF gives the
  right answer for operators, quotes, `$(`, and compound commands, where v3
  agrees with `bash -n`. It does not for a here-document without its
  closing word nor for a last line ending in a backslash: `Parse` and
  `bash -n` accept both, while interactive Bash prompts for more. The
  `LineParser` needs its own signal for those two, as `Parser.Incomplete`
  has in v3. A line holding only a comment stays pending, to attach to the
  next command, without being incomplete.
- **Cost.** Parsing again costs time proportional to one unfinished
  command, a few lines of typed input. It is the wrong tool for a script,
  which fed line by line is parsed some thirty times over. Scripts keep
  `StmtsSeq`, under the name `List`, so that callers can run commands as
  they are read, as Bash does; this is what lets a caller run
  self-extracting scripts with data after `exit`, which `gosh` does not do
  in v3.
- **Not supported:** the recovery of errors, which would complete
  `if true; then` on its own, and `StopAt`. `Feed` reports either as an
  invalid option.
- **[Two-layer parsing](#parsing-expansions-in-two-layers) helps:** the
  first layer only needs to find where an expansion ends, which keeps what
  counts as incomplete simple and the same as in Bash. `echo ${foo`
  followed by a newline is a syntax error in v3, and becomes a wait for
  the closing brace.

Rejected:

- `Feed` on `Parser`. The pending input and its position outlive a call,
  while a `Parser` starts over on each one.
- An iterator as the result of `Feed`, which would leave unclear what a
  caller which stops early has consumed.
- A slice of bytes as its input. Line editors, `syscall/js`, and
  `go:wasmexport` parameters provide strings.
- Rewriting the parser as a resumable state machine. If parsing again ever
  costs too much, `iter.Pull` can park the blocking parser as a coroutine
  behind the same API in some 70 lines, at the cost of a goroutine per
  parser which must be released.

## Dialects

- Rename `LangVariant` to `Dialect` (#735). The `Variant` option becomes the
  `Dialect` field of the options structs.
- Make the dialect type an unsigned bitset, `uint32`, since it is already used
  as one internally. Leave the zero value unset rather than an alias for Bash,
  and drop the `langBashLegacy` special case. An unset dialect in parser or
  printer options selects the default, Bash, so that the zero options remain
  useful; anywhere else, such as `Quote`, it is an error.
- Remove `LangAuto`, which is not a dialect: the `Variant` option panics on
  it, and only `shfmt` uses it. `shfmt` keeps accepting `auto` via its own
  flag type.
- An invalid dialect is reported as an error by the parser rather than a
  panic when building the options.
- `LangError.Langs` becomes a single dialect bitset instead of a slice.
- `IsKeyword` takes a dialect, as it only knows about POSIX and Bash, which
  folds in the internal `isKeyword`.
- `Dialect` implements `encoding.TextMarshaler` and `TextUnmarshaler` next
  to its existing `flag.Value` methods, so that it has one representation
  as text.

**Open:**

- Whether to export `shfmt`'s detection of a dialect by filename and
  shebang from the package replacing `fileutil`; see [fileutil](#fileutil).
- Whether to offer an iterator over a dialect's keywords.
- Whether the constants keep their `Lang` prefix, as in `LangBash`.
- What `IsKeyword` reports for an unset dialect, as it returns no error.
- Whether `typedjson` records the dialect which a tree was parsed with. A
  reader of the JSON needs it to run the second layer, and v3 encodes
  none.

## Interpreter handlers

The handler API has grown one piece at a time since v3.0.0, and it is the
part of the module which downstream sandboxes and embedders rely on most.

### Handler context as a parameter

Pass `HandlerContext` as an explicit parameter instead of hiding it in the
`context.Context` (#440), and remove `HandlerCtx` and `WithHandlerContext`.
Keep the operation parameters separate from the interpreter state, so
signatures look like
`func(ctx context.Context, hc HandlerContext, args []string) error`.

### One exec middleware chain

v3 has `CallHandler`, which sees every command and may rewrite its
arguments, and `ExecHandlers`, a chain of middlewares which only sees
external programs. Now that middlewares can call `next` with changed
arguments, the only thing `CallHandler` adds is seeing builtins and
functions. Join them into one chain, as a draft:

```go
// CommandKind is what the name of a simple command resolved to.
// The zero value is used when a handler is not running a command.
type CommandKind uint8

const (
	CommandFunction CommandKind = iota + 1
	CommandBuiltin
	CommandProgram // neither of the above; looked up when it runs
)

type HandlerContext struct {
	// Command is what args[0] resolved to, and what the last exec
	// handler runs args as. It is only set for exec handlers.
	Command CommandKind
	// The other fields remain as in v3,
	// apart from Stdin and a new FS, described below.
}

// LookupCommand reports what name resolves to:
// a function, else an enabled builtin, else a program.
func (hc HandlerContext) LookupCommand(name string) CommandKind

type ExecHandlerFunc func(
	ctx context.Context, hc HandlerContext, args []string,
) error

type ExecMiddleware func(next ExecHandlerFunc) ExecHandlerFunc
```

- **One chain.** The exec middlewares see functions and builtins too.
  `CallHandler` and the deprecated non-middleware `ExecHandler` are
  removed.
- **The command kind.** `HandlerContext.Command` reports what the command
  resolved to, as a middleware which handles every command without calling
  `next` would otherwise start blocking functions and builtins. Downstream
  sandboxes do exactly that to deny external programs.
- **The last exec handler** runs functions and builtins as well as
  external programs, so calling `next` works for all three, and
  `HandlerContext.Builtin` is removed. It runs its arguments as the kind
  in the `HandlerContext` it is given, and never resolves the name again. A
  kind which the name does not match fails, like `builtin ls` does, and so
  does the zero kind.
- **Changing the command.** A middleware changes what `next` sees by
  editing its copy of the `HandlerContext`, which replaces
  `WithHandlerContext`. One which changes the command name sets the kind
  too, either from `LookupCommand` or to `CommandProgram`, to skip
  functions and builtins.
- **Changing the shell's state.** `HandlerContext` stays read-only. A
  middleware calls `next` with a builtin, as a `z` command does with `cd`
  and the directory it chose, which is what `HandlerContext.Builtin` is
  used for downstream in v3. Wrapping or policing `cd` and `export` works
  this way; replacing them from scratch is not a goal, and #93 only asks
  for coreutils, which hold no shell state.
- **Calling `next` again.** A middleware may call it more than once, as
  `xargs` does in the turtle coreutils, one call after another on the
  handler's goroutine.
- **`command`, `builtin`, and `exec`** go through the chain as the builtins
  they are, and the command they run goes through it again with the kind
  each allows: a builtin or program for `command`, a builtin for `builtin`,
  and a program for `exec`. Otherwise `command curl` would get past a
  middleware which denies programs, and v3 never shows an exec handler the
  `echo` of `builtin echo`. A log of commands then has two entries where
  `set -x` prints one.
- **Declarations are not in the chain.** `declare`, `export`, `local`,
  `readonly`, `typeset`, and `let` parsed as such are run by the interpreter
  like an assignment or `[[ ]]`, since `declare a=(1 2)` cannot be passed
  as strings. Only the forms which Bash resolves at run time reach it, as
  builtins, such as `\export foo=bar` and `$x foo=bar` (#743).
- **The set of builtins stays fixed.** A middleware can override a builtin
  or provide a command like `cp` (#93), but `type`, `command -v`, and
  `builtin` do not know about either. Builtins which need the caller's
  help, like `history` (#1401), `fc`, `bind`, and `complete`, already
  resolve as builtins which fail as unsupported, so a middleware matching
  the name provides them, with no handler of their own.
- **`DefaultExecHandler`** is removed, as `next` reaches the last exec
  handler and a standalone function cannot run functions nor builtins. Its
  kill timeout becomes a `Runner` option, whose zero value is the default
  of two seconds.
- **`ENOEXEC`.** A script which the kernel refuses is run by the last exec
  handler in a new shell which keeps the exec chain and filesystem of its
  `Runner`, so that it cannot escape a sandbox.
- **Errors are not fatal.** The error is printed to standard error, the
  command fails with status 1, and the shell carries on. A handler chooses
  another status or stops the shell via `ExitError`, which is not printed,
  as such a handler writes its own messages; see
  [Exit status and errors](#exit-status-and-errors). Context cancellation
  remains fatal. Downstream deny lists return a plain error to halt the
  script in v3, and must return `Fatal` to keep doing so.
- **Inherited streams are closed**, as in v3 since #1142. Once the last
  exec handler has started a program, the shell closes its own copies of
  the pipe ends and redirected files which the program inherited, so that
  a reader sees EOF and a writer `SIGPIPE` when the other side of a
  pipeline stops early. A middleware which writes to a stream after
  calling `next` must pass `next` a stream wrapping it.

Rejected:

- Resolving the name again in the last exec handler. `xargs exit` would
  exit the shell, and a command which a sandbox let through as a builtin
  would run as a program once a later middleware renamed it.
- Removing `command`, `builtin`, and `exec` from the arguments before the
  chain, as middlewares could no longer see or deny `exec` itself.
- A table of builtins which the caller can add to, as it is a second way
  to extend the shell next to middlewares.

**Open:**

- `type` and `command -v` do not know about commands which a middleware
  provides, so `command -v jq` fails where `jq` runs. A middleware can
  answer for those builtins itself; decide whether a lookup hook is worth
  adding. It is also what stood in the way of replacing or adding builtins
  in #93.
- What becomes of `IsBuiltin` next to `LookupCommand`: it could take a
  dialect, come with an iterator like the keywords in
  [Dialects](#dialects), or move to `syntax`, as a tool which only parses
  must import `interp` to call it.
- Without `DefaultExecHandler`, a caller cannot change how programs are
  started without replacing the last exec handler whole, and with it the
  handling of `ENOEXEC`. A downstream user does that in v3 only to start
  programs in their own session and kill the process group. Decide whether
  an option to adjust the `*exec.Cmd` before it starts covers it.

### Standard input

v3 turns standard input into an `*os.File` wherever it can, but exposes it
to handlers as an `io.Reader`, and has a separate reader type on js/wasm.
A file is wanted for three reasons: a program inherits it rather than
having a goroutine copy input which it may never read, `SetReadDeadline`
cancels a blocked `read`, and `Fd` serves `read -s` and `test -t`.

`HandlerContext.Stdin` becomes one interface on every platform, as a draft:

```go
// Input is the standard input of the shell or of a command.
// On platforms with processes it is always an [*os.File],
// so that a program can inherit it.
type Input interface {
	io.Reader
	// SetReadDeadline works like [os.File.SetReadDeadline],
	// including for a Read which is already blocked.
	SetReadDeadline(t time.Time) error
}
```

- **A custom exec handler loses nothing**, as `os/exec` finds the
  `*os.File` by type assertion, and so does a terminal check via `Fd`.
- **The `Stdin` option** stays an `io.Reader`: an `*os.File` is used as-is,
  and so is any other `Input` on a platform without processes. Any other
  reader is copied through a pipe.
- **Where `os.Pipe` does not exist**, the pipe is one of our own; see
  [Platforms without processes](#platforms-without-processes).

Rejected: a field of type `*os.File` under a build tag, which would be two
APIs, and an `io.Reader`, which makes every handler which reads it assert a
type to be cancellable.

## Filesystems as io/fs

Replace `OpenHandler`, `StatHandler`, `ReadDirHandler`, `ReadDirHandler2`,
and `AccessHandler` with a single `fs.FS` option (#630). Filesystem
operations are customized together in practice, and a filesystem value
composes by embedding one implementation in another and overriding some
methods, without a middleware chain per operation. A filesystem can also be
written, wrapped, and tested without an interpreter, and the same value can
be given to `expand.Config`. `ProcSubstHandler` stays separate.

```go
// Among the Runner options:
//
//	// FS is the filesystem which the shell reads and writes files with,
//	// such as in redirections, globbing, test, cd, and source.
//	// Writing requires [WriteFS]. If nil, the OS is used.
//	FS fs.FS

// WriteFS is a filesystem which can open files for writing and create
// them. Its OpenFile mirrors that of fsx.WriteFS.
type WriteFS interface {
	fs.FS
	OpenFile(name string, flag int, perm fs.FileMode) (interface {
		fs.File
		io.Writer
	}, error)
}

// AccessFS is a filesystem which checks permissions like access(2).
// The mode is any of the bits 0o4 to read, 0o2 to write, and 0o1 to
// execute or search, or zero to check that the file exists.
type AccessFS interface {
	fs.FS
	Access(name string, mode fs.FileMode) error
}

// FSName maps an absolute shell path without ".." elements
// to a name for a filesystem, as per [fs.ValidPath].
// dir reports a trailing slash, which only a directory satisfies.
func FSName(path string) (name string, dir bool, err error)
```

- **What it covers.** A filesystem of any kind, confined or virtual, only
  covers the file access done by the shell itself and by middlewares which
  use it: redirections, globbing, `test`, `cd`, `source`, and so on.
  External programs are not confined by it, so a sandbox must restrict the
  exec handlers as well. Document this on the option.
- **Reading** is plain `io/fs`, via `fs.Stat`, `fs.ReadDir`, and
  `fs.ReadLinkFS` for `Lstat`, with `fs.DirEntry`, `fs.FileInfo`, and
  `fs.FileMode`. Any `fs.FS`, such as `os.DirFS` or `fstest.MapFS`, then
  works for scripts which only read.
- **Writing** follows
  [`charm.land/turtle/fsx`](https://pkg.go.dev/charm.land/turtle/fsx),
  whose optional interfaces are found by type assertion: a redirection
  which creates or writes a file, such as `>`, `>>`, or `<>`, needs
  `WriteFS`, and fails without it like on a read-only mount. The shell
  itself needs nothing else from `fsx`; utilities like `mkdir` and `rm`
  are programs. See [The dependency on fsx](#the-dependency-on-fsx).
- **Middlewares** get the same value in a new `HandlerContext.FS` field, so
  that they read and write files where the shell does.
- **The default** is the OS, rooted at `/`, and is our own, about a hundred
  lines over `os`. `fsx.SystemFS` cannot be it, as it takes OS paths rather
  than the names described in [Names](#names).
- **Files which never reach it.** The interpreter resolves `/dev/stdin`,
  `/dev/stdout`, `/dev/stderr`, and `/dev/fd/N` in redirections to its own
  streams, like Bash does where the OS lacks those files, and opens
  `/dev/null` itself, as Windows and virtual filesystems lack one. v3
  already does both.

### Names

Names given to the filesystem follow `fs.ValidPath`, mapped from the
shell's absolute paths described in
[Paths and variable names on Windows](#paths-and-variable-names-on-windows),
so the filesystem is rooted at `/`. The interpreter joins relative paths
with the current directory and resolves `..` before calling the
filesystem, as `fs.ValidPath` rejects it. The mapping is exported as
`FSName`, so that middlewares name files the same way:

| Shell path | Name | Notes |
| --- | --- | --- |
| `/` | `.` | |
| `/usr/bin/x`, `//usr///bin/./x` | `usr/bin/x` | on Windows, `//` starts a UNC path |
| `/usr/bin/`, `/usr/bin/.` | `usr/bin` | must be a directory |
| `C:/`, `c:\` | `C:` | the volume is the first element |
| `C:\foo\bar` | `C:/foo/bar` | |
| `//srv/share/x` | `\\srv/share/x` | no file name holds a backslash |
| `/foo` on Windows | `foo` | the current volume |
| `C:foo`, `//srv`, `C:/f/a:b` | invalid | |

- **A trailing slash** is dropped from the name, but the interpreter
  remembers it, as only a directory satisfies it in Bash: `test -e file/`
  is false, `test -L link/` follows the link, and `>new/` fails with "Is a
  directory".
- **Windows volumes** have no clean names. The root of a volume, `C:/`,
  maps to the name `C:`, which Windows reads as the current directory on
  drive `C`, so the default filesystem turns it into `C:\`. UNC paths
  start with empty elements, which `fs.ValidPath` rejects, hence `\\srv`
  as the first element.
- **Backslashes and colons** within elements are accepted by
  `fs.ValidPath`, but Windows treats them as separators and volume
  markers. Backslashes become separators before mapping, and a colon past
  the volume is invalid.

### Resolving `..`

Bash leaves `..` to the kernel, where `link/..` is the parent of the link's
target. Only `cd` without `-P` removes `..` as text, after checking that
what it removes is a directory. v3 cleans every relative path, and every
path given to `test` and `cd`, as text and without that check, so
`cat <link/../file` reads another file, and `cat <missing/../file` and
`cd missing/..` succeed.

Resolve it like the kernel instead, other than for `cd` without `-P`: one
`Lstat` for the element which each `..` removes, then a `ReadLink` and one
more `Lstat` for each symlink found, failing with `ELOOP` past forty
links. Paths without `..` cost
nothing, as the filesystem follows other links itself. Without
`fs.ReadLinkFS`, check that the removed element is a directory. A symlink
changed between the check and the operation cannot escape a confined
filesystem, which still enforces the final name.

### Access checks

Neither `io/fs` nor `fsx` has `access(2)`. Deriving the answer to `test -r`
and friends from the mode bits is wrong for root, with ACLs, on read-only
mounts, and on Windows, which has no executable bit. So `AccessFS` is an
optional interface of our own, whose mode is plain `fs.FileMode` bits, so
that a filesystem outside this module implements it with standard types
alone. The default filesystem asks the OS, as v3 does on Unix. Others fall
back to the owner's mode bits, and cannot be written to without `WriteFS`.

### Error messages

Bash prints the word from the script and the C library's text, as in
`/p: No such file or directory`. v3 prints Go's
`open /p: no such file or directory`, and a virtual filesystem returns
sentinel errors with yet another text, such as `file does not exist`.

Print the script's word, never the path in an `*fs.PathError`, which is the
filesystem's name, followed by the text for the first match of:

1. a `syscall.Errno`, capitalized, which on Linux matches glibc for every
   value but `EHWPOISON`. It goes first, as `ENOTEMPTY` is also
   `fs.ErrExist`;
2. `fs.ErrNotExist`, `fs.ErrExist`, `fs.ErrPermission`, `fs.ErrInvalid`,
   and `fsx.ErrNotEmpty`, with the text of `ENOENT`, `EEXIST`, `EACCES`,
   `EINVAL`, and `ENOTEMPTY`;
3. the innermost error.

### The dependency on fsx

Why `fsx` rather than an interface of our own, as v3 handlers had:

- The standard library will not provide writes: the proposal for writable
  `io/fs` interfaces, golang/go#45757, was declined in 2023. We tried an
  `io/fs`-based handler set in #799 and gave up for lack of writes and of
  absolute Windows paths, golang/go#44279; `fsx` fills the first gap while
  staying an `fs.FS`, and [Names](#names) the second.
- The Go coreutils in `charm.land/turtle/coreutils` already take an
  `fsx.FS`, and `shcoreutils` plugs them into `interp` as an exec
  middleware (#93). With one filesystem type, a sandbox gives the shell and
  its Go coreutils the same confined filesystem value, so `echo x >f` and
  `cp f g` are confined alike.
- `fsx` ships the implementations we would otherwise have to: `RootFS`
  confined via an `*os.Root`, and `MemoryFS` for tests and virtual
  filesystems. `RootFS` inherits the limits of `os.Root`: it rejects every
  symlink with an absolute target, such as `/dev/stdin` on Linux, even when
  the root is `/`, so it cannot back an unconfined shell, and it needs one
  root per Windows volume.

An implementation's `OpenFile` must return exactly `fsx.File` for a type
assertion to match, as Go method signatures must be identical. Importing
`fsx` ties v4 to its major version, at v0.3.0 today, and to the Go 1.26.8
which its `go.mod` requires. If `fsx` declares `File` as an alias of the
interface literal with `fs.File` and `io.Writer`, the `WriteFS` drafted
above is satisfied by its implementations, and we do not import `fsx` at
all. Failing that, import it once it reaches v1, or have our `OpenFile`
return an `io.ReadWriteCloser` like v3's handler, with an adapter in
`shcoreutils`.

To ask of the `fsx` and turtle maintainers, checked against `fsx` v0.3.0:

- declare `File` as an alias of its interface literal;
- have every implementation, and the coreutils, take `fs.ValidPath` names.
  `MemoryFS` and `RootFS` do, while `SystemFS` takes OS paths, and the
  coreutils pass absolute slash paths whenever a working directory is set,
  which only `SystemFS` accepts;
- take the filesystem from `HandlerContext` in `shcoreutils`, which always
  builds one of its own on the OS today;
- make `MemoryFS` safe for concurrent use, writes to open files included;
- return `syscall.ENOTDIR`, `EISDIR`, and `ELOOP` rather than unexported
  errors, so that messages match; `fstest.MapFS` has the same gap, as
  `file/x` is a plain `fs.ErrNotExist` there;
- implement `Access` in their filesystems, and use it in `test`;
- export a way to tell whether two `fs.FileInfo` values are the same file,
  which `cp`, `ln`, `test`, and others each have privately.

**Open:** whether v4 imports `fsx` at all, which depends on the answer to
the first of those.

### Known limitations

None of these block the design.

- **Concurrent use.** Pipelines and background subshells share their
  `Runner`'s filesystem from several goroutines, so implementations must be
  safe for concurrent use. `MemoryFS` is a plain map without locking, so
  `echo a >x & echo b >y` races on it.
- **No context.** A blocking operation cannot be cancelled, such as
  opening a FIFO which has no writer or a file on a hung network
  filesystem. The interpreter checks for cancellation between operations.
  Of the downstream open handlers read, one passes its context on and none
  watches it, and neither does v3's default.
- **No `HandlerContext`.** Downstream file handlers use theirs to join a
  relative path with the current directory, and to serve `/dev/stdout`
  and `/dev/null`, all of which the interpreter now does first. The rest
  is lost: a filesystem cannot tell which position in the script caused
  an operation, as audit logging in a sandbox would want, nor tell which
  `Runner` or subshell is calling. A filesystem which must differ per
  `Runner` needs a value per `Runner`, and subshells share their
  parent's. One addition makes up for some of it: a filesystem error which
  wraps a fatal `ExitError` halts the shell, as a downstream sandbox does
  from its open handler on a policy violation.
- **External programs see pipes.** A file opened through a virtual
  filesystem is not an `*os.File`, so `os/exec` copies it through a pipe
  when it is redirected to an external program, which then cannot seek
  it nor stat its size. This is the same as v3 with a custom open
  handler, and the default filesystem returns `*os.File`.
- **External programs run on the OS.** They run in an OS directory, which
  a virtual filesystem's current directory may not be. `LookPathDir` finds
  them in the `Runner`'s filesystem rather than via `os.Stat`, but the OS
  starts them.
- **Umask applied twice.** The interpreter applies its own umask, which
  starts at `022`, before calling `OpenFile`, and the kernel applies the
  process umask on top for the default filesystem, as in v3. `MemoryFS`
  only gets ours. It only shows when the two differ; document it, as
  setting the mode again after creating each file costs a system call.

**Open:**

- With a confined or virtual filesystem, the last exec handler finds no
  program via `PATH`, or starts whatever the OS has at the same path.
  Decide whether the lookup uses the OS in that case, or whether such a
  `Runner` runs no programs unless a middleware does. The exported
  `LookPath` takes no filesystem in v3, so it needs one as a parameter, or
  to become a method of `HandlerContext`.
- Whether the default filesystem is exported, so that another filesystem
  can embed it and override some methods, as a v3 handler can call
  `DefaultOpenHandler`.
- `test -ef`, `-O`, and `-G`, and `pwd -P`, need more than an `fs.FileInfo`
  to work on a filesystem other than the OS: optional interfaces of ours,
  or helpers in `fsx`.
- On Windows: whether `\\srv` is the right spelling of a UNC host in a
  filesystem name, how `FSName` learns the current volume for a path like
  `/foo`, what the default filesystem's `Access` asks, as v3 reads the mode
  bits there, whether device paths like `//./pipe/x` and alternate data
  streams, which need a colon, are worth supporting, and where a symlink
  with a target on another volume leads.

## Runner options and state

In v3 a `RunnerOption` can be applied to a `Runner` at any time, and the
`Runner` exposes its state as mutable fields and maps. The options become a
struct, as per [Options structs](#options-structs), and the state is
reached via methods. #822, #1007. As a draft:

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

func (r *Runner) SetStdio(in io.Reader, out, err io.Writer) error
func (r *Runner) SetParams(params ...string)
func (r *Runner) SetDir(dir string) error
```

- **The options are the shell's initial state**, and are no longer applied
  to an existing `Runner`, which removes the trap of `Env` being silently
  held back until the next reset.
- **`New`** returns an error as in v3, and sets up the runner's state right
  away, so that the accessors work before the first `Run`. In v3 that waits
  for the first run, and downstream code calls `Reset` after `New` to work
  around it.
- **Between runs**, what callers change gets a method which acts like the
  matching builtin and also works on a clone: `SetStdio` like the
  redirections of `exec`, `SetParams` like `set --`, and `SetDir` like `cd`.
  Those are the settings which shell code cannot change safely from
  outside, as they are streams or values which would need quoting. The
  environment gets none, as `Globals` covers it; see
  [Environments](#environments). Neither do shell options, as running
  `set -e` works.
- **`Reset`** goes back to the state which `New` returned, undoing those
  methods, and reuses the runner's memory.
- **Shell options.** Split `Params` into `PosixOpts`, mirroring `BashOpts`,
  and positional parameters, so that user-supplied arguments cannot set
  options by accident. Both option lists are arguments for `set` and
  `shopt`, as embedders hold them as strings from flags or configuration
  files, and that spelling can turn an option off.
- **Zero values which need care.** A nil `Env` is the environment of the
  process in `interp` but empty in `expand.Config`, which a sandbox must
  not miss. An empty `Dir` is the directory of the process, which a
  virtual filesystem replaces with `/`.
- **No exported fields.** Remove the `Vars` and `Funcs` maps, and unexport
  `Env`, `Dir`, and `Params`, whose docs call them read-only, something a
  field cannot enforce. Downstream code writes to them in v3: to `Dir` to
  skip the check that the directory exists, to `Params` so that arguments
  are not read as options, and to `Vars`, which the interpreter never reads
  back.
- **Accessors** work while the runner is not running: the current
  directory, the positional parameters, `Runner.Env() expand.Environ` as a
  view of its current variables, where the v3 field of that name is the
  initial environment, and the declared functions as an iterator
  and a lookup by name, as downstream code indexes `Funcs` to run one
  function's body on a copy of the runner.
- **`Clone`** is the new name of `Subshell`, making its deep copy and
  concurrency safety explicit. That leaves room for exposing the cheaper
  internal variant which shares the parent's state, under a name of its
  own, if a use case appears. The accessors must work on a clone.

Rejected: passing options to `Run`. It would add an argument to every
call, and a nil stream could not mean both to keep the current one and to
discard output. The streams outlive a run anyway, via background jobs and
traps.

**Open:**

- Whether `New` and `SetDir` accept a directory which does not exist yet.
  go-task writes the `Dir` field in v3 for one which the script creates
  later, and others do so for directories which only exist in their own
  filesystem, which `FS` now covers.
- Whether the iterator over declared functions yields a `FuncDef` or only
  its body, which is all that v3 stores.

## Variables and environments

`expand.WriteEnviron` is hard to implement outside this module, and too
small to hold all the semantics of assignments (#668). As a draft:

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

- **A `WriteEnviron` only stores variables**, and holds no shell semantics.
  v3 leaves read-only variables to the environment, so `export foo` needs
  the `KeepValue` kind to say that the value stays, and an unset is a `Set`
  of a variable which is not set. Most downstream implementations get one
  of those wrong: few merge `KeepValue` or enforce read-only, and they tell
  an unset apart in four different ways.
- **The interpreter and `Expander` do the rest** before writing: they
  follow namerefs, refuse to modify a read-only variable, and work out the
  new value and attributes in full. Bash's rules do not fit in a small
  outside implementation anyway: `r=2` on a read-only variable abandons
  the rest of the line while `r=2 true` runs the command, `export ref`
  exports a
  nameref's target, and `a[-1]=x` counts from the highest index.
- **Two operations remain.** `Set` replaces a variable's value and
  attributes, where `export foo` stores a variable declared without a
  value. `Unset` removes one, which v3 can only tell its own overlay about.
  `KeepValue` is removed. Either may fail, such as on a quota, which is
  reported like a failed assignment.
- **`Globals`** is a new option: the environment which global variables are
  written to, much like `source`, so that a script's effects can be
  recorded or persisted without copying them out after `Run`, and so that
  a host can set variables between runs. It holds the global variables in
  place of `Env` rather than over it, as `unset HOME` would otherwise need
  to hide the one in `Env`.
- **What reaches `Globals`.** Function scopes, prefix assignments as in
  `x=1 cmd`, and writes in subshells stay in internal overlays and never
  reach it, so it is only used from the goroutine which calls `Run`.
  `Reset` sets the startup variables in it, such as `PWD` and `IFS`, and
  cannot undo writes made to it. The change to how variables are stored
  is small: the scope chain in v3 already ends in the caller's `Environ`,
  with unsets recorded over it.
- **Writes are explicit elsewhere too.** `expand.Config.Env` is only
  written to if it is set via a separate `WriteEnv` field, rather than by
  asserting the type of a read-only field. `HandlerContext.Env` is
  read-only as well; in v3 it implements `WriteEnviron`, but its writes
  are thrown away.

Rejected: separate operations for values and attributes, which would make
every implementation merge the two, and operations on array elements, which
would make each one implement sparse arrays.

**Open:**

- What the `Globals` option is called, and whether setting it along with
  `Env` is an error.
- Whether `Reset` overwrites `IFS`, `OPTIND`, and `PWD` in an environment
  which the caller persisted, as starting Bash would.

### Variables

- **`Variable` stays a struct with exported fields**, as its attributes,
  `Str`, and `Map` have no invariants to protect, and downstream code builds
  variables as struct literals.
- **Its indexed array becomes an opaque `IndexedArray`** with `int64`
  indices, as Bash subscripts are `intmax_t`, in place of `List`. That is
  the one field whose representation v3 could not fix: sparse arrays (#672)
  had to be added as a parallel `Indexes` slice with invariants which the
  type cannot enforce, and outside environments now hand such values back
  to the interpreter.
- **`Local` stays**, as an environment's `All` may yield a name twice and
  its readers need it to tell which one wins. A `Globals` environment never
  sees it set.

Rejected: hiding all of `Variable` behind methods, which would lose struct
literals for no invariant gained.

## Exit status and errors

- **One type.** Replace `ExitStatus` with the `ExitError` struct which v3
  added for handlers, together with `Exit` and `Fatal`. `Run` returns it for
  any non-zero result, so callers recover the code with `errors.AsType` and
  its `Status` method, as with `exec.ExitError`. Unlike a `uint8`, the struct
  can grow to report the cause of a fatal exit. Remove the deprecated
  `NewExitStatus` and `IsExitStatus` along with it.
- **Three constructors.** In v3 an `ExitError` always exits the shell, and a
  handler fails a command by returning an `ExitStatus`. With one type, a
  new `Status` function fails the command with a status, returning nil for
  zero so that a handler can return `interp.Status(code)` as-is, while
  `Exit` exits the shell like the builtin and `Fatal` halts it with a
  cause, as in v3.
- **`Runner.Exited` stays.** It cannot move to the error, as `Run` returns
  nil after `exit 0`, which is when an interactive caller needs it.
- **Incomplete input.** Remove `syntax.IsIncomplete` in favor of `errors.Is`
  with `io.ErrUnexpectedEOF`, which an incomplete `*ParseError` unwraps to
  in v4 (#736).
- **Wrapped errors.** Filesystems and handlers may return wrapped
  `*fs.PathError` values, and the interpreter unwraps them.

Error types as pointers are covered by [Conventions](#conventions).

## Paths and variable names on Windows

On Windows, v3 mixes backslashes and slashes in paths, and matches variable
names case-insensitively. Both make scripts behave unlike in any other shell
on Windows.

### One path model

`Dir`, `PWD`, tilde expansion, and glob results currently mix backslashes and
slashes, and some paths are split on backslashes even though a backslash is
the shell's escape character. Globbing in `expand` uses OS-specific paths,
so a rooted pattern like `/foo/*` is treated as relative, and results use
backslashes.

Like busybox-w32, always use slash-separated paths with a volume prefix such
as `C:/foo` or `//srv/share`, treat backslashes only as escapes, and convert
at the OS boundary. Environment values imported from the OS stay as-is.
`expand` and `interp` use the same model, so there is one kind of path
across the module, and map it onto filesystem names as described in
[Names](#names). On Unix these
are the native paths. Glob results are joined by slashes and spelled like
the pattern, keeping their root or volume prefix.

This aligns with Git Bash and other MSYS2 shells, the shells Windows users
are most likely to compare against, except that we spell paths as `C:/foo`
rather than `/c/foo`: native programs accept the former as-is, so there is
no need for MSYS2's conversion of arguments which look like Unix paths.

Native Windows paths still reach the shell through variables: `TEMP` and
`USERPROFILE` from the OS, and values an embedder sets, such as a project
directory. Their backslashes survive expansion, as only the script's own
text undergoes quote removal, so `"$TEMP"/*.log` holds literal backslashes.
Since a Windows file name cannot contain one, a literal backslash stays a
separator there: `IsAbs` accepts `C:\foo`, glob splits on it, and the OS
conversion keeps it. Test these cases on Windows, so that scripts never need
to convert such values themselves.

v3 already resolves paths this way for virtual filesystems on Windows
(#1433), via `internal.Paths`, which `interp` and `expand` share. In v4 its
detection of such filesystems goes away and `Paths` becomes the whole
model, with `IsAbs` also accepting a volume prefix, and on Plan 9 a leading
`#`. The mapping onto filesystem names belongs next to it.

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
and `normalize` go away, and `Variable` needs no `Name` field.

## Platforms without processes

The interpreter keeps supporting js/wasm, and also supports wasip1, where
v3 builds but fails on any pipeline or here-document, as `os.Pipe` does not
exist there. A browser terminal built on a
[`LineParser`](#parsing-input-as-it-arrives) needs something to run what it
parses, and an `fs.FS` and one exec chain suit a host without an OS better
than v3's handlers do. wasip1 gets a CI job.

- **Pipes.** Where `os.Pipe` does not exist, the pipe is one of our own, in
  memory, with a bounded buffer and deadlines, which is what
  [`Input`](#standard-input) needs. A blocked `read` can then be cancelled
  there too, which v3 cannot do on js/wasm.
- **Programs.** The last exec handler fails a program with status 126 or
  127 like any other which cannot be run, where v3 halts `Run` with an
  error from `os/exec`.
- **Running the shell.** A host calls `Run` in a goroutine. Handlers and
  filesystems may block on a JavaScript promise, even inside a pipeline or
  `$(cmd)`; the only rule is to never block inside the callback which
  JavaScript calls. In a WASI reactor, goroutines only run during a call
  from the host, so it needs an exported function which runs the shell
  until it blocks.
- **Cancellation.** With goroutines on one thread,
  `while true; do :; done` ignores a cancelled context, as nothing lets the
  timer fire, so the interpreter yields every so often on those platforms.
  That does not deliver JavaScript events, such as a cancel button, for
  which the host has to return to its event loop: an exec middleware can,
  as it runs for each command.
- **Filesystems** have no context, and every real one there waits on the
  event loop, so a host must build its own cancellation into the
  filesystem value; see [Known limitations](#known-limitations).

**Open:** whether a hook which runs between commands is part of v4.0. It
would let a host return to its event loop within a loop which runs no
commands, such as `for ((;;)); do ((i++)); done`, which no exec middleware
sees.

## Smaller changes by package

The remaining changes which are not pure renames or removals; those are in
the [table below](#renames-and-removals).

### syntax

- Keep `Walk` for callers who need pruning; `Preorder` already covers the
  iterator case.
- The parser's iterators are `List`, which yields the `AndOr` nodes of a
  script like the `List` fields hold them, and `Words`. `Parse` and
  `Document` keep their names.
- `Quote` keeps its error, which v3 already only returns for null bytes,
  as no shell string can hold them. Dropping them would silently change
  the quoted string, and a panic would crash any caller quoting untrusted
  bytes.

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
  shell's paths as in [Names](#names).
- The `Config` callbacks `CmdSubst` and `ProcSubst` take a
  `context.Context`, as do the expansion methods on `Expander`. The
  interpreter no longer needs to stash a context in the `Runner` for them.
- Pass the nesting depth to `CmdSubst` explicitly, rather than via the writer
  implementing `internal.NestingWriter`.
- `Arithm` returns `int64` regardless of platform, matching Bash, which uses
  `intmax_t` even on 32-bit systems.
- `Fields` and `FieldsSeq` keep both forms and their names, since the slice
  form is the common case; `BracesSeq` becomes `Braces`.

**Open:** the new name of `Literal`. It expands a word into a single string
without field splitting or globbing, so nothing about it is literal, and
the name suggests the unexpanded `syntax.Lit`. It serves many contexts,
such as test operands, case words, and redirections, so unlike `Document`,
`Pattern`, and `AssignValue`, its name should describe the result rather
than a context. Candidates are `Field`, pairing with `Fields`, and
`String`.

### pattern

- Flip `NoGlobStar` to an opt-in `GlobStar`, matching Bash.
- Flip `EntireString` to an opt-out `PartialMatch`; forgetting `EntireString`
  has caused subtle bugs repeatedly.
- Drop the unused `Mode` parameter from `HasMeta` and `QuoteMeta`.
- Make `Mode` a `uint32` rather than a `uint`, like the dialect bitset.

### fileutil

**Open:**

- The new name of the package, `shebang` or `script` (#734).
- Whether `Shebang` reports the command of any shebang line with its
  arguments, such as `bash -x` or `python`, rather than the name of a
  known shell (#846). Matching a shell would then move to `shfmt`'s
  dialect detection, which may also learn the `# shellcheck shell=`
  directive (#1151).

## Formatter and shfmt

Formatting changes reformat working code, so they are batched here so that
users see one round of diffs.

### Printer options

- Remove `KeepPadding` (#658). It is flawed and buggy, conflicts with
  consistent spacing and comment alignment, and most of its users got better
  formatting without it.
- Replace `SpaceRedirects` with an option to space operators and delimiters
  (#544): `(( x ))`, `<< EOF`, `( stmts )`, `<( stmts )`, `arr=( elems )`.
  Style guides choose per construct, such as Google wanting `(( x ))` but
  `$(cmd)`, and Gentoo wanting only `arr=( elems )`. So rather than one
  boolean, the option is a set of groups, and `shfmt` takes a list such as
  `--space=redirects,arrays`, where `--space=redirects` replaces `-sr` and
  `space_redirects`.
- `Indent` takes an `int` rather than a `uint`.
- The printer takes a dialect, which it needs to format arithmetic; see
  [Parsing expansions in two layers](#parsing-expansions-in-two-layers).

**Open:**

- Which groups the spacing option has. Redirects, arrays, arithmetic,
  subshells, and heredocs were suggested, but one user wants `( foo )`
  without `$( foo )`, which share a group.
- Whether `FunctionNextLine` is removed outright, as `BlockNextLine`
  supersedes it, or becomes a function style option instead (#1064).

### Style changes

Deliberate style changes we can only make in a major version:

- Align continuation backslashes like comments (#498).
- Keep the continuation lines of a multi-line `case` pattern at the level of
  its first line rather than one level deeper, so that they do not blend with
  the body (#644).

**Open:**

- A configurable continuation indent (#344, #529), at the same time. It
  was tied to editorconfig/editorconfig#412 becoming standard.
- Which of the formatter requests without a v4 dependency should still be
  batched here, as they reformat code which v3 leaves alone: not printing
  a multi-line command inline (#720), aligning single-line `case` items
  (#693), which covers the main remaining use of `KeepPadding`, and
  removing a needless backslash and newline before `;` (#959).

### shfmt flags and EditorConfig

- Using a removed printer option, as a flag or EditorConfig property, is an
  error: `-kp` and `keep_padding`, `-sr` and `space_redirects`, and `-fn`
  and `function_next_line` if `FunctionNextLine` is removed.
- Drop the older EditorConfig spellings `switch_case_indent` and
  `shell_variant`; v3 already accepts `case_indent` and `language_dialect`,
  so shared `.editorconfig` files can switch ahead of time.
- Remove the `-tojson` spelling in favor of `--to-json` only.
- Make `--to-json` compact by default, with `--to-json=indent` or similar for
  the current output.
- Promote `--exp.recover` to a stable flag, perhaps renamed to
  `--recover-errors`, also as an EditorConfig property.

**Open:**

- Whether `--detect=exec` and `--detect=all` also read the shebangs of
  hidden files, which v3 skips.
- Whether to prefix our EditorConfig properties (#1094) while we are
  dropping the older spellings. EditorConfig has no convention for it yet.
- Whether `-s` and `-mn` stay separate flags and properties (#819), as
  minifying implies simplifying.
- The spelling of `--to-json=indent` and of `--recover-errors`.

### syntax/typedjson

These change the JSON produced by `shfmt --to-json`, so they land with the
flag changes above.

- Give the derived fields `Type`, `Pos`, and `End` names which cannot collide
  with real node fields, such as `_type`, `_pos`, and `_end`.
- Update the JSON schema in `schema.cue` (#967) along with these changes, the
  node renames, the smaller tree from the two-layer parsing, and the fields
  which [value types](#values-rather-than-pointers) make required.

**Open:** whether to encode recovered positions, as they still carry
information.

## Not in v4

These need no breaking change, so they can follow in a later release:

- More dialects, such as ksh (#614), which are bits in the `uint32`, of
  which five are in use.
- A cursor to replace nodes while walking (#1165), and parsing without
  building a tree (#621), which are a new function and method.
- A mode where the shell owns its process (#171), so that `exec` replaces
  it and traps catch its signals, which is an options field.
- Methods on `HandlerContext` to set a variable or the directory.
- An optional method returning a filesystem bound to a context.
- Bash's `-i`, `-l`, and `-u` attributes, which v3 does not implement, as
  new `Variable` fields, since the interpreter computes the whole variable.
- A strict `shfmt` flag to report arithmetic which does not parse.
- A counterpart of the `LineParser` for `Words`, fed its input rather than
  reading it, which nobody has asked for.
- Expanding aliases which hold more than simple words (#1338), which may
  need a hook in the parser, and wrapping long lines (#80), which are both
  options fields.

A limit on ambiguous parsing (#686) is not needed at all; see
[Ambiguous prefixes](#ambiguous-prefixes).

Incremental reparsing (#357), which reuses the unchanged parts of a tree
after an edit, is not planned. A full parse takes about a millisecond for
a 40KB script, larger than most, and tens of milliseconds for the largest
ones, so parsing again on every edit is fast enough. gopls and the Go port
of TypeScript parse whole files too, and rust-analyzer's docs say that its
own incremental reparsing matters little in practice.

It could be added as a new function. A top-level command which starts a
line is entered with no open quote and no pending here-document, so those
outside an edit can be kept, shifting the positions of the later ones,
while the rest is parsed again from a starting position like a
`LineParser` does. Reusing anything smaller needs nodes which store lengths
rather than positions, as in tree-sitter and Roslyn, which is a different
tree.

## Silent behavior changes

Most of the changes above break the build of a v3 user, who then looks at the
migration guide. These do not: the code still compiles, or the script still
runs, but behaves differently. The guide lists them first. A change which
lands in v3 first is not listed here; see
[Changes to land in v3](#changes-to-land-in-v3).

- **`syntax`, `expand`**: errors are pointers, so looking for a value type
  such as `syntax.ParseError` via `errors.As` compiles but never matches.
- **`syntax`**:
  - A zero dialect is unset rather than Bash.
  - Syntax errors in arithmetic, in subscripts, and in the operands of
    parameter expansions no longer fail the parse; `interp` reports them
    when the expansion runs, like Bash. Scripts which v3 rejects, such as
    `$(( $x 2 ))`, are parsed and run.
  - `Redirect.End` stops at a here-document's delimiter word; `ClosePos`
    gives the closing word.
  - The interactive iterator carries on after a syntax error rather than
    ending.
- **`interp`**:
  - Exec middlewares run for functions and builtins too, and again for
    the command which `command`, `builtin`, or `exec` runs.
  - An error returned by a handler fails the command rather than halting
    the shell, so a handler which denies a command must return `Fatal` to
    stop the script.
  - Positional parameters starting with `-` or `+` no longer set shell
    options.
- **`interp`, `expand`**:
  - Arithmetic holding expansions is expanded in full and then parsed,
    like Bash, so `x='1+2'; echo $(( $x * 2 ))` prints `5` rather than
    `6`, an empty `$x` operand is an error, and `$(cmd)` on the right of
    `&&` or `||` always runs.
  - On Windows, variable names are case-sensitive, and only a few names
    like `Path` are upper-cased.
  - On Windows, paths use slashes, including `PWD` and glob results.
- **`expand`**: a `Config.Env` which implements `WriteEnviron` is no longer
  written to unless it is also set as `WriteEnv`.
- **`pattern`**: a zero `Mode` matches the entire string rather than part of
  it, and no longer supports `**`.
- **`fileutil`**: `Shebang` returns the whole command, and for any program,
  if that change is made.
- **`shfmt`**:
  - Formatted output changes as per [Style changes](#style-changes), and
    arithmetic which does not parse is printed as written rather than
    reported.
  - `--to-json` output, like that of `syntax/typedjson`, is compact, uses
    different type and field names, and holds words where v3 had
    arithmetic nodes.

## Renames and removals

Every v3 symbol which goes away, and what replaces it, as the index of the
migration guide. A plain rename is only listed here; anything else links to
the section which describes it. Node types are in
[Names in shell terms](#names-in-shell-terms) and
[Changes by node](#changes-by-node) instead.

| Package | v3 | v4 |
| --- | --- | --- |
| `syntax` | `Stmt`, `BinaryCmd`, `TimeClause` | `AndOr` and `Pipeline`; see [The grammar's levels](#the-grammars-levels) |
| `syntax` | fields named `Stmts`, such as `Block.Stmts` | `List` |
| `syntax` | `AndStmt`, `OrStmt` | `AndIf`, `OrIf`, after POSIX's tokens |
| `syntax` | `AndArit`, `OrArit` | `AndBool`, `OrBool`, like the other logical operators |
| `syntax` | `ClbOut` | `RdrClob` |
| `syntax` | `ArithmExpr` nodes, `FlagsArithm`, `ExtGlob` | [two-layer parsing](#parsing-expansions-in-two-layers) |
| `syntax` | `Parser.Arithmetic` | `Parser.ArithmString`; see [The second layer](#the-second-layer) |
| `syntax` | `Parser.Stmts`, `StmtsSeq` | `Parser.List`, an iterator |
| `syntax` | `Parser.Words`, `WordsSeq` | `Parser.Words`, an iterator |
| `syntax` | `Parser.Interactive`, `InteractiveSeq`, `Incomplete` | a [`LineParser`](#parsing-input-as-it-arrives) |
| `syntax` | `IsIncomplete` | `errors.Is(err, io.ErrUnexpectedEOF)` |
| `syntax` | `LangVariant`, `Variant` | `Dialect` (#735); see [Dialects](#dialects) |
| `syntax` | `LangAuto` | removed; `shfmt` only |
| `syntax` | `ParserOption`, `PrinterOption` | `ParserOptions`, `PrinterOptions`; see [Options structs](#options-structs) |
| `syntax` | `SwitchCaseIndent` | `CaseIndent` field |
| `syntax` | `KeepPadding` | removed (#658) |
| `syntax` | `SpaceRedirects` | the spacing option (#544) |
| `syntax` | `FunctionNextLine` | `BlockNextLine`, or a function style (#1064) |
| `expand` | functions taking a `*Config` | methods on an `Expander`; see [expand](#expand) |
| `expand` | `Config.ReadDir`, `Config.ReadDir2` | `Config.FS` |
| `expand` | writing to `Config.Env` | `Config.WriteEnv` |
| `expand` | `KeepValue` | removed; see [Environments](#environments) |
| `expand` | `Variable.List`, `Indexes` | an `IndexedArray`; see [Variables](#variables) |
| `expand` | `Unset` | `Unknown` |
| `expand` | `Environ.Each` | `Environ.All`, an iterator |
| `expand` | `Braces` | removed; `BracesSeq` takes its name |
| `expand` | `Literal` | a clearer name, such as `Field` |
| `interp` | `HandlerCtx`, `WithHandlerContext` | a `HandlerContext` parameter (#440) |
| `interp` | `ExecHandler`, `CallHandler`, `DefaultExecHandler`, `HandlerContext.Builtin` | [one exec chain](#one-exec-middleware-chain) |
| `interp` | `OpenHandler`, `StatHandler`, `AccessHandler`, `ReadDirHandler`, `ReadDirHandler2` | an [`fs.FS` option](#filesystems-as-iofs) |
| `interp` | `AccessMode` and its constants | `fs.FileMode` bits in `AccessFS` |
| `interp` | `LookPath` | removed; `LookPathDir` takes its name |
| `interp` | `ExitStatus`, `NewExitStatus`, `IsExitStatus` | `ExitError`; see [Exit status and errors](#exit-status-and-errors) |
| `interp` | `RunnerOption`, the `Params` option | `Options`; see [Runner options and state](#runner-options-and-state) |
| `interp` | `Runner.Vars`, `Funcs`, `Env`, `Dir`, `Params` | accessors (#822) |
| `interp` | `Runner.Subshell` | `Runner.Clone` |
| `pattern` | `NoGlobStar` | `GlobStar`, flipped |
| `pattern` | `EntireString` | `PartialMatch`, flipped |
| `pattern` | `NoGlobCase` | `CaseInsensitive` |
| `fileutil` | the package | `shebang` or `script` (#734) |
| `fileutil` | `HasShebang` | `Shebang` |
| `fileutil` | `CouldBeScript` | removed; `CouldBeScript2` takes its name |
| `shfmt` | `-tojson` | `--to-json` |
| `shfmt` | `-kp`, `-sr` | removed; `--space` replaces `-sr` |
| `shfmt` | `-fn` | removed, or a function style (#1064) |
| `shfmt` | `switch_case_indent`, `shell_variant` | `case_indent`, `language_dialect` |

## Process

1. **Prepare in v3.** Land any last deprecations, so that the final v3
   release already points at the v4 names where they exist. Raise what
   [the dependency on fsx](#the-dependency-on-fsx) needs with its
   maintainers. Land the [changes below](#changes-to-land-in-v3), which
   need no breaking change, so that the v4 diff is as small as possible.
2. **Cut `release-v3`.** Master becomes v4 with `module mvdan.cc/sh/v4`. v3
   keeps receiving backports for panics, build failures, and conformance fixes
   per the existing backport policy, for at least a year after v4.0.0.
3. **Land the changes in phases**, roughly:
   - remove deprecated symbols;
   - parser changes: the tree's levels, redirections on commands, the other
     node fixes, values in place of pointers, the two layers, and the
     `LineParser`, checked against every supported shell and with the
     fuzzers;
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
   integrations, to try them. Three decisions go against what users have
   today, and are confirmed with them before the first alpha:
   - Options structs (#801) go against the preference of a downstream
     maintainer in that issue, who likes functional options for public
     APIs. Confirm with the larger `interp` users.
   - Case-sensitive variables on Windows reverse the direction of the v3
     changes made for #1232, which made every variable case-insensitive.
     Confirm with go-task, the main user on Windows, along with the path
     model, as v3.15 already removes backslashes typed in assignments and
     redirections like `> tmp\go.mod`, which Windows users may have relied
     on.
   - Filesystems as `io/fs` replace the handlers which downstream sandboxes
     and virtual filesystems use today. Confirm with them that having no
     context and no `HandlerContext` is acceptable; see
     [Known limitations](#known-limitations).
5. **Docs.** A `doc/migrate-v4.md` guide built from the
   [silent behavior changes](#silent-behavior-changes) and the
   [renames and removals](#renames-and-removals), a `CHANGELOG.md` entry
   with a lead paragraph, README updates which drop the caveats about
   subscripts and arithmetic, the `expand` examples put off in #304, the
   `v4` Docker tag with `v3` pinned to the maintenance branch, the CUE
   module published as `github.com/mvdan/sh@v4`, and an updated
   `shfmt.1.scd`.
6. **Verify** with the same matrix used for backports, plus a churn check:
   run `shfmt` v3 and v4 over a few hundred real scripts and confirm that
   every difference is one of the listed style changes.

There is no tracking issue for v4 as a whole yet.

### Changes to land in v3

Parser and printer:

- printing `exec {a[$i]}>f` without changing its meaning;
- `IsValid` methods on `*Word` and `*Lit` which report false for nil,
  shortly before the last v3 release, so that nil checks can move to them
  ahead of [value fields](#values-rather-than-pointers).

Interpreter:

- resolving `..` after a symlink like the kernel does, as in
  `cat <link/../file`, and printing Bash's text for file errors.

## Open questions

Each is described under **Open** in its section, and removed there once it
is decided.

- [Syntax tree](#changes-by-node): the layout of `ParamExp` operands; a
  brace-form `if` without `fi` in Zsh; how `DeclClause.Args` holds words
  and assignments; comments inside `[[ ]]`; the name of `Body`.
- [Names](#names-in-shell-terms): the new names of `ArithmExpr` and
  `Expansion`.
- [Two layers](#parsing-expansions-in-two-layers): another dialect's
  expansions in the first layer; whether parsing arithmetic which holds
  expansions at run time is cheap enough; Zsh subscripts in the second
  layer.
- [Dialects](#dialects): exporting the detection of a dialect; an iterator
  over keywords; the `Lang` prefix; `IsKeyword` without a dialect; the
  dialect in `typedjson`.
- [Exec chain](#one-exec-middleware-chain): a lookup hook for `type` and
  `command -v`; the fate of `IsBuiltin`; adjusting how programs are
  started.
- [fsx](#the-dependency-on-fsx): whether to import it.
- [Filesystems](#known-limitations): where `PATH` is looked up and how
  `LookPath` is given a filesystem; exporting the default filesystem;
  `test -ef` and friends on other filesystems; UNC hosts, the current
  volume, access checks, device paths, and symlinks across volumes on
  Windows.
- [Runner](#runner-options-and-state): directories which do not exist yet;
  what the iterator over functions yields.
- [Environments](#environments): the name of `Globals` and its relation to
  `Env`; what `Reset` overwrites in it.
- [Platforms without processes](#platforms-without-processes): a hook
  between commands.
- [expand](#expand): the new name of `Literal`.
- [fileutil](#fileutil): the new name of the package; whether `Shebang`
  reports any command.
- [Formatter](#formatter-and-shfmt): the spacing groups; the fate of
  `FunctionNextLine`; a continuation indent; which other requests to
  batch; hidden files; prefixed EditorConfig properties; joining `-s` and
  `-mn`; the spelling of new flags; recovered positions in `typedjson`.
