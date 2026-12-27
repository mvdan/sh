# Syntax tree

v3 uses one node, `Stmt`, at every level of the shell grammar. v4 gives each
level its own node: a list holds `AndOr` elements, an `AndOr` holds
pipelines and commands, and redirections move onto the command they apply
to. Along the way, about a dozen nodes are fixed where they sit at the wrong
level or hold booleans which exclude each other, and the nodes named after
Go's `go/ast` get [names in shell terms](#names-in-shell-terms).

Every program which walks or builds a tree is affected, and so is the JSON
of `shfmt --to-json`. Two related designs have their own files: arithmetic
and subscripts are in [two-layer parsing](two-layer-parsing.md), and which
children are pointers is in [node values](node-values.md).

## The grammar's levels

**Today.** v3 uses `Stmt` at every level of the grammar. A `Stmt` holds a
command with its redirections, `!`, and a terminator like `&`. The operands
of `BinaryCmd` are `Stmt` too, for both `&&` and `|`.

In the POSIX grammar, and in how Bash behaves, each of those belongs to a
different level:

| Level | Made of | What belongs to it | Example |
| --- | --- | --- | --- |
| List | AND-OR lists | the `;` or `&` which ends each one | `a && b &` runs all of `a && b` in the background |
| AND-OR list | pipelines joined by `&&` and `\|\|` | | |
| Pipeline | commands joined by `\|` | `!` and `time` | `! a && b` only negates `a` |
| Command | | its redirections | `{ a; } >f \| b` only redirects the brace group |

POSIX puts the first row that way itself: "If an AND-OR list is terminated
by the control operator `&`". Zsh calls AND-OR lists sublists, each
"terminated by" `;`, `&`, `&|`, or `&!`, even though it then only runs the
last pipeline of the sublist in the background.

As one type serves every level, v3 can represent `&` on a pipeline element
or a function body, and `!` on an operand of `|`. Bash's own `COMMAND`
struct in `command.h` is just as uniform, with flags for `!`, `time`, and
`&` next to its redirections, but it is built for executing commands. Our
tree is mainly read by formatters and linters, which are better served by
the grammar's levels.

**Change.** Each level gets its own node, as a draft:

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
[Values rather than pointers](node-values.md#values-rather-than-pointers).

Two scripts show the difference. The trees leave out words and positions.
For `a && b | c >f &`, in v3:

```
Stmt            Background=true
  Cmd: BinaryCmd   Op=&&
    X: Stmt
      Cmd: CallExpr   a
    Y: Stmt
      Cmd: BinaryCmd   Op=|
        X: Stmt
          Cmd: CallExpr   b
        Y: Stmt
          Cmd: CallExpr   c
          Redirs[0]       >f
```

In v4:

```
AndOr           Ops=[&&], Term=&
  Cmds[0]: SimpleCmd   a
  Cmds[1]: Pipeline    Ops=[|]
    Cmds[0]: SimpleCmd   b
    Cmds[1]: SimpleCmd   c
      Redirs[0]          >f
```

For `! time a | b`, in v3:

```
Stmt            Negated=true
  Cmd: TimeClause
    Stmt: Stmt
      Cmd: BinaryCmd   Op=|
        X: Stmt
          Cmd: CallExpr   a
        Y: Stmt
          Cmd: CallExpr   b
```

In v4:

```
AndOr
  Cmds[0]: Pipeline    Bang and Time set, Ops=[|]
    Cmds[0]: SimpleCmd   a
    Cmds[1]: SimpleCmd   b
```

Code which looks at the commands of a list changes like this. In v3:

```go
for _, stmt := range file.Stmts {
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		// Misses both commands of "a && b",
		// which are inside a BinaryCmd.
	}
}
```

In v4:

```go
for i := range script.List {
	for _, cmd := range script.List[i].Cmds {
		switch cmd := cmd.(type) {
		case *syntax.SimpleCmd:
			// Sees both commands of "a && b".
		case *syntax.Pipeline:
			// "a | b", "! a", or "time a".
		}
	}
}
```

### AND-OR lists

- **`AndOr` replaces `Stmt`** as the unit of a list, and `BinaryCmd` for
  `&&` and `||`. A terminated AND-OR list is exactly what a `Stmt`
  represents at the list level.
- **It is not a `Command`**, so it cannot nest inside `Cmds`.
- **Fields holding a list are named `List`**, after POSIX's
  `compound_list`, in place of `Stmts` in `Block.Stmts`, `File.Stmts`, and
  the others.
- **Its terminator** is an enumeration with a position. It replaces
  `Background`, `Coprocess`, and `Disown`, and also tells Zsh's `&!` from
  `&|`.
- **A lone command sits directly in `Cmds`.** `echo foo;` is an `AndOr`
  holding one `SimpleCmd`, reached as `andOr.Cmds[0]` rather than v3's
  `stmt.Cmd`.
- **Every command is real, never nil.** A lone assignment like `foo=bar`
  is a simple command with only assignments, and a lone `>f` one with only
  a redirection. POSIX sees them the same way: "if no command name
  results", the assignments affect the current shell.
- **Below the list level**, what held a `Stmt` holds a `Command`:
  `FuncDecl.Body`, `CoprocClause.Stmt`, and `TestDecl.Body`.
- **Comments** stay in one position-sorted list on each `AndOr`, as on
  `Stmt` today; see [Comments](#comments).

### Comments

A comment belongs to the innermost list element around it, or to the list
itself if it comes after the last element. The elements which hold comments
are `AndOr`, `ArrayElem`, and `CaseItem`; nothing below them has a comment
field. The list of an `AndOr` holds the comments:

- before the `AndOr`;
- after an operator, as in `a &&  # c`;
- inside the header of a compound command, such as before the `in` of a
  `for` or `case`, or before `do`;
- between `f()` and the body of the function;
- inside `[[ ]]`;
- after its terminator.

Those inside a nested list, such as the body of a loop, a command
substitution, or an array, belong to that list instead.

- **The printer** splits the list by position, and holds each comment until
  the tokens before it are printed. Otherwise the comment in
  `for i in $(foo)  # c` could end up inside the `$( )`. v3 only splits the
  list in some places, and relies on the operands of a `BinaryCmd` holding
  comments of their own.
- **`Walk` visits comments in source order**, each within the innermost node
  which spans it, so that a tool learns what a comment belongs to. In
  `[[ a == b  # c` with `&& d ]]` on the next line, that is the `BinaryTest`
  of the `&&`. Skipping a node also skips the comments inside it. This
  changes the node under which v3 visits some comments, so it waits for v4.

**Rejected.**

- **A list on `TestClause`**, for the comments inside `[[ ]]`. The headers
  of the other compound commands need the same, so every one of them would
  get a field, next to that of `AndOr`.
- **Lists on the test nodes.** There are seven places for a comment around
  their tokens, and an operand is a `Word`, which has nowhere to put one.
- **Flattening the `&&` and `||` of `[[ ]]`** like those of an `AndOr`. `&&`
  binds tighter than `||` there, unlike in a list: `[[ x || x && "" ]]`
  succeeds, while `true || true && false` fails.
- **The comments of arrays and `case` items on the `AndOr`.** Tools sort,
  move, and delete those elements, and a comment should go with its element.
- **One list on the file**, like `go/ast` has, for the same reason.

### Pipelines

- **`Pipeline` replaces `BinaryCmd`** for `|` and `|&`, and holds the
  positions of `!` and `time`, replacing `Stmt.Negated` and `TimeClause`.
- **Positions rather than booleans** keep `time ! false` and
  `! time false` apart, so the printer keeps the order as written.
- **Its lists are flat**, which matches Bash's left associativity and
  keeps long chains from nesting deeply.
- **It only appears when needed**: with more than one command, `!`, or
  `time`. A lone command has no `Pipeline`.
- **An empty `Pipeline`** is a lone `!` or a lone `time`.
- **`! !` stays rejected**, as Bash and mksh cancel the two out while Zsh
  and dash reject it.
- **A `Pipeline` nests in another** only as its last command, and only
  when it starts with `!` or `time`. As the only command, it holds a
  repeated prefix, as in `time time true`. After a `|`, as in
  `a | time b | c`, it is only valid in mksh and Zsh.
- **The form of its `time` is an enumeration**: plain, `time -p`, and the
  forms with `--`, which Bash treats as part of the keyword. It replaces
  `TimeClause.PosixFormat` and `DashDash`.

What each shell does with those prefixes. dash has no `time` keyword, and
rejects a lone `!`, `! !`, and `!` after `|`:

| Script | Bash | mksh | Zsh |
| --- | --- | --- | --- |
| `!` alone | status 1 | error | status 1 |
| `time` alone | valid | valid | valid |
| `! ! true` | status 0 | status 0 | error |
| `time ! false`, `! time false`, `! time ! true` | status 0 | status 0 | status 0 |
| `time time true` | valid | valid | second `time` is a program |
| `a \| time b \| c` | `time` is a plain word | times `b \| c` | times `b \| c` |
| `a \| ! b` | error | negates `b` | error |
| `a \| ! b \| c` | error | negates `b \| c` | error |

And with the forms of `time`:

| Script | Bash | mksh | Zsh |
| --- | --- | --- | --- |
| `time -p true` | POSIX format | POSIX format | runs `-p` as a program |
| `time -- true` | POSIX format | times `true` | runs `--` as a program |
| `time -p -- true` | POSIX format | POSIX format | runs `-p` as a program |

### Redirections

- **Redirections move onto commands.** Simple commands get a `Redirs`
  field, as in POSIX's `simple_command`, and so do compound commands, as
  in `compound_command redirect_list`.
- **A compound command's position covers its redirections on either
  side**, as Zsh also takes them before one: `>f { echo hi; }`.
- **`Redirects` is a method on `Command`.** A field and a method cannot
  share the name `Redirs`. It returns nil for the commands which take
  none, such as `Pipeline` and `FuncDef`. Without it, the interpreter and
  the printer, which treat the redirections of every command alike, would
  each need a type switch over some fifteen commands.
- **`Walk` visits a command's redirections last**, as v3 does for a
  `Stmt`.

### Rules which the types cannot express

The docs state these rules, and the printer rejects trees which break them:

- the length of `Ops`;
- a `Pipeline` inside `Pipeline.Cmds` other than as its last command and
  starting with `!` or `time`;
- a `Pipeline` with one command and neither `!` nor `time`;
- a Zsh `coproc` of a pipeline anywhere but directly in an `AndOr`.

### Alternatives and cost

**Rejected.** One list of elements, each an operator with its command, in
place of the parallel `Cmds` and `Ops`:

- It turns the common case into `andOr.Elems[0].Cmd`.
- It puts the operator on the wrong side for one of the two levels: `&&`
  decides whether the command after it runs, while `|&` redirects the
  command before it.
- It does not make the length rule structural either, as the first element
  has no operator.

Oils uses parallel lists too. Their cost is that a `typedjson` reader pairs
operators with commands by index.

The cost of the levels is that every walker which reads `Stmt` or follows
`BinaryCmd` changes, and that about a dozen compound command types get a
`Redirs` field. The tree gets no deeper for common code; see
[Appendix: tree depth](#appendix-tree-depth).

## Changes by node

Two kinds of fixes recur. Some nodes sit at the wrong level of the grammar,
checked against Bash's `command.h`, the POSIX grammar, and what Bash, mksh,
and Zsh accept. Others hold mutually exclusive booleans, which become an
enumeration as per [Conventions](conventions.md#conventions).

For four nodes, an enumeration is the whole change:

| Node | v3 | v4 enumeration |
| --- | --- | --- |
| `ArithmExp` | `Bracket` | whether it is the deprecated `$[ ]` |
| `CaseClause` | `Braces` | the form of its body, as in [`Body`](#body), for the brace form `case a { a) echo ca ;; }` of mksh and Zsh |
| `CmdSubst` | `Backquotes`, `TempFile`, `ReplyVar` | its form, naming the latter two after what they mean rather than how mksh implements them |
| `WhileClause` | `Until` | its keyword, `while` or `until` |

### `ArrayElem`, `Assign`

`ArrayElem` cannot append, so v3 rejects `a=([1]=1 [1]+=2)`, which Bash and
Zsh accept. Give it an append flag, and both nodes the position of their
`=` or `+=`. Their subscripts become a `Subscript` node; see
[Subscripts as words](two-layer-parsing.md#subscripts-as-words).

### `Body`

**Today.** Each loop holds its own list of statements, with the booleans
`Braces` and `Short` for the form it was written in. `IfClause` has a list
for each branch, and only the form with `then` and `fi`.

**Change.** The body of a loop or of an `if` branch becomes a struct shared
by `ForClause`, `ArithmFor`, `WhileClause`, `RepeatClause`, and `IfClause`,
as a draft:

```go
// Body is the list which a loop or a branch of an if clause runs.
type Body struct {
	Form        BodyForm // keywords, braces, "end", or short
	Open, Close Pos      // such as "do" and "done"
	List        []AndOr
	Last        []Comment
}
```

- **The form** is `do` and `done` or `then`, braces, `end`, or Zsh's short
  form.
- **It tells `foreach` from `for`** when the body uses `do`, which v3
  cannot.
- **It covers Zsh's brace and short forms of `if`**, which v3 rejects, so
  that adding them later is not another breaking change.
- **It belongs to each body** rather than to the clause, as Zsh lets the
  branches of one `if` differ. A closing `fi` is optional after a brace
  body of `if` or `elif`, and an error after one of `else`.
- **A short body holds one AND-OR list**, not a command, as Zsh runs
  `for x (a b) echo $x && echo y` as one body.
- **That list has no terminator.** In `for x (a b) sleep 1 &`, the `&`
  puts the whole loop in the background, so it belongs to the `AndOr`
  holding the loop.
- **A brace-form `if` without `fi` takes nothing after it** in Zsh: a
  redirection, `|`, or `&&` needs an explicit `fi` first, unlike after its
  brace-form loops.

What Zsh does with those forms. Bash and mksh reject every script but the
first, which every shell runs, and neither has a `repeat` keyword:

| Script | Zsh |
| --- | --- |
| `for x in a b; { echo $x; }` | runs |
| `for x (a b) { echo $x }` | runs |
| `for x (a b) echo $x && echo y` | runs both for each `x` |
| `for x (a b) sleep 1 &` | one job, the loop |
| `foreach x (a b) echo $x; end` | runs |
| `foreach x (a b); do echo $x; done` | runs |
| `repeat 2 echo r` | runs |
| `if [[ -n x ]] echo short` | runs |
| `if [[ -n x ]] { echo a } elif [[ -n y ]]; then echo b; fi` | runs |
| `if [[ -n x ]] { echo a }` | runs |
| `if [[ -n x ]] { echo a } fi` | runs |
| `if [[ -z x ]] { echo a } else { echo c }` | runs |
| `if [[ -z x ]] { echo a } else { echo c } fi` | error |
| `if [[ -n x ]] { echo a } >f` | error |
| `if [[ -n x ]] { echo a } fi >f` | runs |
| `for x (a b) { echo $x } >f` | runs |

### `CoprocClause`

Its `Stmt` field becomes `Body`, a `Command`. Bash's `coproc` takes a single
command, while Zsh's takes a whole pipeline, as in `coproc a | b`. Zsh's is
a prefix rather than a command, so such a clause only appears directly in an
`AndOr`.

| Script | Bash | Zsh |
| --- | --- | --- |
| `! coproc true` | status 1 | error |
| `true \| coproc true` | status 0 | error |

### `DeclClause`, `LetClause`

- **Arguments.** `DeclClause.Args` is a list of `Assign`. Options like
  `-x`, quoted words like `"b=1"`, and expansions like `$c` all become
  naked assignments with no name, and an argument like `a-b=1` is an
  invalid name (#1472). Bash keeps them all as words, and only flags those
  written as assignments, with an unquoted name, an optional subscript, and
  `=` or `+=`. Make the field a list of `DeclArg`, drafted below, and drop
  `Assign.Naked`, which only exists for this.
- **POSIX's `export` and `readonly`** are a `DeclClause` when parsing POSIX
  too, which has neither `declare` nor arrays. v3 makes them a `CallExpr`,
  so with `x='k v=1'`, `export a=$x` sets `a` to `k`, where `bash --posix`
  and dash set the whole value.
- **Prefix assignments and redirections.** Both are commands which take
  them like simple commands do, as in `a=1 let b=(1+2)` and
  `>f declare x`. v3 has `DeclClause.Assigns` only, and makes `a=1 let x`
  a `CallExpr`, so `a=1 let b=(1+2)` fails to parse. Give both the
  `Assigns` and `Redirs` fields of `SimpleCmd`. Redirections may sit
  between the arguments, as in `declare >f x=1`. After such a redirection,
  Bash takes an array as a syntax error, as in `declare >f x=(1 2)`.

```go
// DeclArg is an argument of a [DeclClause]: a [*Word] or an [*Assign].
//
// It is an [*Assign] when written as an assignment, with an unquoted name,
// an optional subscript, and "=" or "+=". The shell does not split its value
// into fields nor expand globs in it.
//
// Anything else is a [*Word], which expands like those of a [SimpleCmd]:
// options like -x, names without a value like foo, and words such as
// "foo=bar", $foo, or a-b=c. The shell reads the resulting fields as options,
// names, or assignments when it runs the declaration.
type DeclArg interface {
	Node
	declArgNode()
}
```

What Bash does with each kind of argument, with `x='k v=1'` and `n=a`:

| Script | Bash | v4 |
| --- | --- | --- |
| `declare a=$x`, `declare a+=$x`, `declare a[1]=$x` | keeps the value whole | `*Assign` |
| `declare a=(1 2)` | sets the array | `*Assign` |
| `declare "a"=$x`, `declare $n=$x` | splits the word, setting `a` and `v` | `*Word` |
| `declare "a=$x"` | one field, assigned when it runs | `*Word` |
| `declare a`, `declare a[1]` | declares `a` | `*Word` |
| `declare a-b=1` | fails when it runs | `*Word` |
| `declare "a"=(1 2)` | syntax error | syntax error |

A tool which looks for declared names takes `Assign.Name`, and any word
whose `Lit` is a `ValidName`, as v3's parser does to name a naked assignment.

**Rejected.**

- **Merging both into `SimpleCmd`**, as Bash's own tree does with flags on
  its words. The arguments of every simple command would become a list of
  words or assignments.
- **A struct with room for a `Word` and an `*Assign`.** A tree could set both
  or neither. It would save an allocation per word, but one per argument is
  about 1% of those which v3 makes to parse the scripts of a Linux system.
- **An `Assign` which can hold a whole word**, as in v3. Every reader of an
  assignment has to rule that case out.
- **A type for a plain name**, as in `declare foo`. Shells do not tell it from
  `declare "foo"`.

### `File`

**Today.** A tree does not record the dialect it was parsed with, so a
reader of `typedjson` output has nowhere to find it. Without `-ln`,
`shfmt --from-json` detects a dialect from the JSON text, which never
matches, so it falls back to Bash. That matters in v4, where the printer
and readers of the JSON run
[the second layer](two-layer-parsing.md#the-second-layer), which depends on
the dialect.

**Change.** `Script` gets a `Dialect` field, which `Parse` sets, like Go's
`ast.File.GoVersion` and ESTree's `sourceType`. The printer uses the
dialect of its options when set, and that of the script otherwise.
`typedjson` encodes it as text like any enumeration, and leaves it out when
unset, as a decoded tree then parses as Bash. A tree with another root,
such as the words from `Parser.Words`, records none, as its caller chose
the dialect.

### `ForClause`, `ArithmFor`

**Today.** `ForClause` covers word lists and C-style headers via its `Loop`
interface, so the invalid `select ((;;))` can be represented. Bash has
separate `FOR_COM` and `ARITH_FOR_COM` types, sharing only the body.

**Change.** `ForClause` keeps the word lists only:

- Split out an `ArithmFor` command, which absorbs `CStyleLoop`.
- Drop the `Loop` interface, folding `WordIter` into `ForClause`.
- The keyword of a `ForClause`, `for`, `select`, or `foreach`, is an
  enumeration.
- `Name` and `Names` join into one field, even if it is mildly annoying to
  non-Zsh users.

### `FuncDecl`

**Today.** Its `Body` is a `Stmt`, and the same node covers Zsh's anonymous
functions, which have `Args` and neither `Name` nor `Names`.

**Change.** Its body becomes a command, and anonymous functions leave:

- **Its `Body` is a command.** As a compound command, such as the `if` in
  `f() if true; then echo hi; fi`, it has its own redirections, which
  apply on each call, as in `f() { echo hi; } >out`; all four shells run
  both. Bash requires a compound command there, while other shells do not.
- **An enumeration replaces `RsrvWord` and `Parens`**, where both being
  false is invalid.
- **`Name` and `Names` join into one field.**
- **Zsh anonymous functions get a node of their own.** They run
  immediately rather than declaring anything, and take arguments and
  redirections after the body in any order. A function definition then
  always has a name, and no redirections.

Where the shells differ:

| Script | Bash | mksh | Zsh | dash |
| --- | --- | --- | --- | --- |
| `f() echo hi` | error | runs | runs | runs |
| `f() ! a \| b` | error | runs | error | error |
| `() { echo $1; } >out arg`, `() { echo $1; } arg >out` | error | error | runs | error |

### `IfClause`

**Today.** It represents `elif` as a nested `IfClause`, like Bash does, but
also `else`, as an `IfClause` with no condition. Bash's `else` is a plain
command list. A nested `IfClause` is also a command, so with redirections
on commands it would get a `Redirs` field which no shell allows.

**Change.** Give it a flat list of branches, the `if` and then each `elif`,
and the `else` body with its position, as a draft:

```go
type IfClause struct {
	Branches []IfBranch // "if", then each "elif"
	ElsePos  Pos
	Else     *Body // nil without an "else"
	FiPos    Pos
	Redirs   []Redirect
}
```

- **Each branch** has its position, condition, and [`Body`](#body).
- **The `if` is in the list**, so code which ranges over the branches
  cannot miss the `elif` conditions, as code reading only the clause's own
  condition would.
- **Each branch keeps the comments before the next keyword**, which v3
  splits between `Last` and `ThenLast` by column.

For `if a; then b; elif c; then d; else e; fi`, in v3:

```
IfClause
  Cond: a
  Then: b
  Else: IfClause      the "elif"
    Cond: c
    Then: d
    Else: IfClause    the "else", without a Cond
      Then: e
```

In v4:

```
IfClause
  Branches[0]: IfBranch   the "if"; condition a, body b
  Branches[1]: IfBranch   the "elif"; condition c, body d
  Else: Body              e
```

### `ParamExp`

- **One operator token** replaces `Excl`, `Length`, `Width`, and `IsSet`,
  which also does away with the unclear name `Excl`. It stays apart from
  the operands, as Zsh combines the two in `${#name:#pattern}` (#1495).
- **Its subscripts** are in
  [Subscripts as words](two-layer-parsing.md#subscripts-as-words).
- **Its operator and operands join into one field**, `Op`, which a plain `$a`
  or `${a}` leaves nil. It replaces `Modifiers`, `Slice`, `Repl`, `Exp`, and
  `Names`, of which only one can be set. The flat structure also takes up
  space: at 160 bytes each, `ParamExp` nodes are a fifth of the node bytes in
  the scripts of `syntax/testdata/bench`, and nine in ten of them have no
  operator.
- **Contents which match no form**, such as `${a b}`, are a node of their own,
  `BadSubst`, after the "bad substitution" error of the shells. Code which
  reads a `ParamExp` then never has to check whether it is a valid one.

As a draft:

```go
type ParamExp struct {
	Dollar, Rbrace Pos

	Short bool // $a instead of ${a}
	Flags Lit  // ${(flags)a} with [Zsh], if any

	Prefix    ParamPrefix // ${!a}, ${#a}, ${%a}, or ${+a}, if any
	PrefixPos Pos

	Split, GlobSubst, RcExpand OptState

	Param       Lit         // if any; see NestedParam
	NestedParam WordPart    // ${${a}} or ${$(cmd)} with [Zsh], if any
	Subscripts  []Subscript // ${a[i]}, or ${a[i][j]} with [Zsh]

	Op ParamOp // if any
}

// ParamOp is the operator after the parameter in a [ParamExp], along with
// its operands. An expansion has at most one.
//
// These are [*WordOp], [*Substr], [*PatSubst], [*NamesOp], and [*Modifiers].
type ParamOp interface {
	Node
	paramOpNode()
}

// WordOp is an operator followed by a single word,
// such as ${a:-word}, ${a#pattern}, ${a^^}, or ${a@Q}.
type WordOp struct {
	OpPos Pos
	Op    ParExpOperator
	Word  Word // if any; ${a:-} has none
}

// Substr is a substring expansion like ${a:offset:length}.
type Substr struct {
	OpPos  Pos
	Offset Word // if any; ${a::length} has none, which means 0

	// Length is unset for ${a:offset}, which reaches the end of the value.
	// In ${a:offset:}, where it means 0, it is a word with an empty literal.
	Length Word

	Modifiers []Lit // ${a:offset:length:u} with [Zsh]
}

// PatSubst is a pattern substitution like ${a/pattern/string}.
type PatSubst struct {
	OpPos Pos
	Op    PatSubstOperator // / or //
	Orig  Word             // if any, including a leading # or % anchor
	With  Word             // if any; ${a/x} and ${a/x/} mean the same
}

// NamesOp is the operator in ${!prefix*} and ${!prefix@}.
// The "!" is in [ParamExp.Prefix], as in any other expansion.
type NamesOp struct {
	OpPos Pos
	Op    ParNamesOperator
}

// Modifiers is a list of modifiers like ${a:h:t}, with [Zsh].
type Modifiers struct {
	List []Lit // never empty, and without the colons
}

// BadSubst is a ${ } whose contents match no form of [ParamExp],
// such as ${a b}. Shells only fail when they expand it.
type BadSubst struct { // a WordPart
	Dollar, Rbrace Pos
	Word           Word
}
```

- **Modifiers after a substring** are the only case where Zsh takes the
  operands of two forms: with `a=abcabc`, `${a:1:2:u}` gives `BC`. They are
  part of `Substr`.
- **An anchor stays in the pattern**, as Bash also finds one which comes from
  an expansion: with `q='#ab'`, `${a/$q/X}` gives `Xcabc`.
- **Operators which v3 rejects**, such as mksh's `${a@/b/X}` and Zsh's
  `${a:/b/X}`, `${a::=b}`, and `${a:^b}`, can be added to the enumerations
  later.

**Rejected.**

- **One struct for all forms**, with an operator and fields for up to two
  words and the modifiers. It saves eight bytes per `ParamExp`, but what each
  word means, and whether it is arithmetic, depends on the operator, and it
  can hold a replacement for `:-`.
- **The same struct with a field per operand.** Only some can be set at a
  time, as in v3.
- **An operator with a list of words.** What each means depends on its index
  too, and the list is another allocation.
- **The v3 fields**, inline or behind one pointer. Code which misses one of
  them takes the expansion for a plain one.

### `Redirect`

- **`{varname}`.** `N` holds both a file descriptor number and a
  `{varname}` with its braces as one literal, so `exec {a[$i]}>f` cannot
  be represented. v3 parses `{a[$i]}` as an argument and prints
  `{a[$i]} >f`, which Bash runs as a command named `{a[2]}`. Give it a
  separate variable field, holding a name and an optional `Subscript`, as
  Bash's `REDIRECT` holds either a number or a word. Printing such a
  redirection without changing its meaning needs no breaking change, and
  [lands in v3 first](../plan-v4.md#changes-to-land-in-v3).
- **Here-document delimiters.** A delimiter is literal text even where it
  looks like an expansion, as in `cat <<$x` or `cat <<${x:-a b}`, which
  Bash accepts and v3 rejects. Keep `Word` able to hold such a delimiter
  as literal parts, so that accepting it needs no node changes. The same
  goes for `cat <<$'a\tb'`, which every shell ends at a line with a tab,
  and which v3 rejects rather than decode.

### `TryClause`

`TryClause` holds two `Block` nodes. Each is a command, so each would get
redirections, and Zsh rejects one between the first block and `always`.
Give it two lists with the braces' positions instead.

## Positions and ranges

- **End positions come from the lexer.** v3 computes some by adding a
  length to a child's end. That is wrong across escaped newlines and
  spaces, as in `a[ 1 ]=` or `@(a\` followed by `)` on the next line. v3
  records the ends of closing words like `fi` and `done` in separate
  fields such as `IfClause.FiEnd`, which can become the positions of those
  words.
- **Missing positions are recorded**, where tools need to point at them:
  the parentheses of `FuncDef`, the `|` of a `CaseItem`, the `;`
  separators of an `ArithmFor`, `-p` after `time`, and the prefix and
  operator of a `ParamExp`.
- **`Pos` exposes `Offset`, `Line`, and `Col` as `int64`** rather than
  `uint`, so that the internal bit packing can change later and `NewPos`
  can report overflows to the caller. A plain `int` like in `go/token` is
  rejected: on 32-bit platforms it cannot hold the offsets past 2GiB which
  `Pos` supports today.

### Here-documents

**Today.** A here-document is the one place where a child lies outside its
parent's range, as the body follows the line. v3 extends the body's `Lit`
to the closing word, with two results:

- In `cat <<EOF && echo hi`, the `Stmt` holding `cat <<EOF` ends past its
  parent `BinaryCmd`.
- `Redirect.End` covers the closing word only when the body is not empty.

With redirections on commands, a command ending after the body would also
overlap the next element of a pipeline.

**Change.** Every node ends where its own tokens do:

- `Redirect.End` is the end of the delimiter word.
- The body word ends at its last newline.
- `ClosePos` gives the closing word.
- Only `Script.End` covers a here-document at the end of the input.

## Names in shell terms

**Today.** Some node names come from Go's `go/ast` rather than from shells,
such as `File`, `CallExpr`, and `FuncDecl`. Others are terms which shell
documentation never uses, such as `Block` and `CStyleLoop`.

**Change.** Name them after what users of the package read alongside it:
the POSIX specification and its grammar, the Bash and Zsh manuals, and
Bash's own source. Keep names short.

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
| `Expansion` | `WordOp` | Bash's `${parameter:-word}` |

The other names are already shell terms in a short form, and stay:

- node names such as `Lit`, `ParamExp`, and `IfClause`;
- the `Command` interface, after POSIX's "A command is one of the
  following";
- most field names and operator constants. The few which change are in
  [Renames and removals](../migrate-v4.md#renames-and-removals);
- the arithmetic expression nodes, as they move to
  [the second layer](two-layer-parsing.md#the-second-layer).

## Appendix: tree depth

The tree gets no deeper for common code, and flatter for some. The table
counts the nodes from an element of a list down to the command, both
included:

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
which a type switch has to handle for `a | b` anyway.

Elsewhere in the tree:

- an `else` no longer nests an `IfClause`;
- `ForClause` reaches its words one node sooner;
- subscripts gain a node;
- the lists of loops and `if` branches sit one level deeper, in a
  [`Body`](#body).

## Open questions

- **[`Body`](#body):** whether the printer adds the `fi` or rejects the
  tree, for a brace-form `if` which has none and is followed by a
  redirection, `|`, or `&&`.
- **[`Body`](#body):** whether `Body` is the right name.
- **[Names in shell terms](#names-in-shell-terms):** what `ArithmExpr` is
  renamed to. It differs from the `ArithmExp` node by one letter, and the
  obvious `Arithm` is the name of the method drafted in
  [The second layer](two-layer-parsing.md#the-second-layer).
