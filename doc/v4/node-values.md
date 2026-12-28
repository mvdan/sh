# Values rather than pointers

A syntax node holds a child by value when the child is always there, and
through a pointer only when it may be missing or when an interface holds
it. A `Word` or `Lit` which may be missing is a zero value with an `IsValid`
method, like `Pos`. This affects any code which walks, builds, or rewrites
a tree: about half of all nodes stop being heap objects of their own, and
the types say which children can be nil.

Whether to make this change is undecided, as it is the one design which
rests on performance without a measured result; see
[Open questions](#open-questions). The drafts in the other designs are
written with values, and read with pointers if it does not go ahead.

**Today.** v3 holds every child node through a pointer, like `go/ast`:
`CaseClause.Word` is a `*Word`, and `CallExpr.Args` a `[]*Word`. This has
two costs:

- Each node is a heap object of its own. The parser softens that by
  allocating `Lit`, `Word`, and `Stmt` in batches.
- Only the docs say which children a parsed tree always has.
  `Redirect.Word` is never nil, while `Redirect.Hdoc` usually is, and so is
  `ArrayElem.Index` in `(x y)`.

**Change.** How a node holds each kind of child:

| Child | Held as | Examples |
| --- | --- | --- |
| always there | a value field, part of its parent, which cannot be nil and takes no allocation | `Redirect.Word`, `CaseClause.Word`, `Assign.Name`, `DeclClause.Variant`, the `Body` of a loop |
| may be missing | a pointer, nil when it is | `Assign.Array`, a `Subscript`, the `else` body of an `IfClause` |
| a `Word` or `Lit` which may be missing | a value field, following `Pos`: the zero value means that there is none, and `IsValid` reports it | the value of an assignment, which `a=` lacks, `Redirect.Hdoc`, the file descriptor of a `Redirect` |
| an element of a list | a value; a list is never missing, only empty, like `[]Comment` in v3 | `[]Word`, `[]AndOr`, `[]Assign`, `[]Redirect`, `[]CaseItem`, `[]ArrayElem`, `[]IfBranch`, `[]Lit` |
| behind an interface | a pointer, as in v3, as only pointer types implement one; a literal in `Word.Parts` is a `*Lit`, each command is allocated on its own, and type switches read as they do today | `Command`, `WordPart`, `TestExpr`, `ArithmExpr`, `DeclArg`, `ParamOp`, `Node` |

- **An arithmetic expression** which may be empty is an interface field,
  nil when it is, as in `$(( ))`; see
  [two-layer parsing](two-layer-parsing.md#the-first-layer). Where an empty
  one and a missing one differ, as in `${a:1:}` and `${a:1}`, the empty one
  is a `Word` holding an empty literal.
- **A child which is exactly one of several nodes** is an interface whose
  docs list them, such as `DeclArg`. Parts which are optional or can be
  combined are fields.
- **`Walk` and `Preorder`** pass the address of a value field or of a list
  element.
- **A field is set unless its docs say "if any"**, whatever its kind, which
  is v3's rule too. A pointer field also says so by its type, so the docs
  and `schema.cue` are the only guide for `Pos`, `Word`, `Lit`, and
  interface fields. Most interface fields are never nil, like
  `TestClause.X` and `FuncDef.Body`; `ParamExp.NestedParam`,
  `ParamExp.Op`, and the arithmetic expressions are the exceptions.

The drafts in [Syntax tree](syntax-tree.md#syntax-tree) follow these rules,
and so does an assignment. The `IsValid` methods land in v3 first, where
they report false for nil; see
[Changes to land in v3](../plan-v4.md#changes-to-land-in-v3).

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

Code which reads the value of an assignment and the arguments of a command
changes as follows.

In v3:

```go
if as.Value != nil {
	use(as.Value)
}
for _, word := range call.Args { // a *syntax.Word
	use(word)
}
```

In v4:

```go
if as.Value.IsValid() {
	use(&as.Value)
}
for i := range cmd.Args {
	use(&cmd.Args[i]) // the address which Walk passes
}
```

How an unset `Word` or `Lit` compares to an invalid `Pos`:

- **Validity is about contents**, not positions, as a tree built by hand
  has none. A `Word` is valid when it has parts, and a `Lit` when it is not
  the zero value. A parsed `Word` which is valid has a position, as in v3,
  which may be a recovered one.
- **An invalid one is safe to use**, like an invalid `Pos`, whose methods
  give zeros. Its `Pos` and `End` give the zero position, where `Word.Pos`
  panics in v3, and `Word.Lit` gives the empty string.
- **Recovery stays with positions.** A required word which is missing with
  `RecoverErrors` is valid, holding a literal at a recovered position, as
  in v3. So `IsRecovered` is not repeated on either type.
- **`Walk` skips an invalid one**, like a nil pointer.

What follows from the change. The shares were measured with a `Walk` over
the scripts of `syntax/testdata/bench`, counting node types and the fields
which hold them, and the sizes with `unsafe.Sizeof`:

| Measure | Share |
| --- | --- |
| `Lit` and `Word` among all nodes | 54% |
| nodes which become part of their parent | about half |
| words which become part of their parent | nearly every one |
| literals which become part of their parent, as the names of variables | over a third |
| words with a single part | 97% |
| words which are a single literal | two in three |
| `AndOr` lists with a single command | over nine in ten |
| assignments which have a value | over four in five |
| array elements which have a value | nearly every one |
| assignments which have an `Array` or a `Subscript` | one in ten |

- **What it saves.** Every list element becomes part of its parent, as do
  the words and literals which the table counts. The count of allocations
  falls by less than the count of nodes, as v3 batches the most common
  ones. A pointer per node, a hop to read it, and the batching go away as
  well. Measure with `BenchmarkParse` as each type changes.
- **What still allocates.** Whatever an interface holds, and an optional
  child which is present, such as an array. So does a one-element array
  for the parts of a word with a single part, and for the commands of an
  `AndOr` list with a single command, the usual case for both as per the
  table; the parser carves those from shared arrays, as v3 does for words.
- **Addresses.** The pointer which `Walk` passes points into the parent,
  so it identifies a node for as long as the parent's list does not grow.
  A cache keyed by node works on a tree which is not being modified. A
  tool which rewrites a tree cannot keep such a pointer across an
  `append`. Holding one keeps the whole list alive, as with v3's batches.
  `for _, w := range cmd.Args` copies each word, and `&w` is not that
  pointer, so code which needs the node itself ranges by index.
- **Unset words read as empty.** Ranging over the parts of an invalid
  word does nothing, and the functions of `expand` which take one word give
  the empty string for it, as they do for nil in v3. That is what the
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

**Rejected.**

- **Pointers for the words and literals which can be unset**, so that the
  type says which those are. They are usually present, as the rows for
  the values of assignments and of array elements show, so each would cost
  an allocation. `ParamExp.Param` would need one for every `$a` just because
  Zsh can omit the name.
- **Zero values in place of nil for larger nodes too.** An `Array` and a
  `Subscript` would add a hundred bytes to every `Assign`, where few have
  either, as the last row shows.
- **Structs in place of the `WordPart` and `Command` interfaces**, or a
  word which holds a lone literal inline. The words which are a single
  literal, a row of the table, still cost a `Lit` and its place in
  `Parts`, but the tree stays an interface hierarchy as per
  [Principles](../plan-v4.md#principles), with one way to read a word.
- **A tree of indices into arrays held by the file**, as in Zig's
  compiler. It allocates the least, but nodes could not be built or
  rewritten as plain Go values, nor read without the file at hand.
- **An optional value type**, generic or with a flag, in place of the nil
  pointers. It reads worse than a nil check, and the missing children are
  the rare ones.

## Open questions

- **[Values rather than pointers](#values-rather-than-pointers):** whether
  to make the change at all. v3 already batches its most common nodes, so
  what values save is unknown until a prototype which converts `Word`,
  `Lit`, and the lists is measured, with `BenchmarkParse` and a benchmark
  of `interp`. It goes ahead only for a clear gain, as it costs every
  reader of a tree:
  - lists are ranged by index, as `for _, w := range cmd.Args` copies;
  - a pointer to a node stops being that node once its list grows;
  - a map keyed by node silently misses a copied element.

  The types also say less than they seem to: `Word` and `Lit` are over
  half of all nodes, and one which may be missing is a value like any
  other.
