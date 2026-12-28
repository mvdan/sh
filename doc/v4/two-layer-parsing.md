# Parsing expansions in two layers

The parser stops failing on arithmetic. `Parse` finds where each
arithmetic expression and subscript ends, and parses an expression as
written where it can; one which does not parse is kept as a word. A
second, exported layer parses the expanded text when an expression is
evaluated, like Bash does. Code which walks arithmetic nodes meets one new
node, scripts run by `interp` behave like in Bash, and `shfmt` stops
rejecting scripts which the shells accept.

**Today.** Shells parse arithmetic when they evaluate it, not when they
parse the script. v3 parses it upfront into detailed nodes, and fails
where it cannot, so it rejects valid scripts:

| Script | Bash | v3 |
| --- | --- | --- |
| `x="1 +"; echo $(( $x 2 ))` | prints `3` | parse error |
| `if false; then echo ${x:1 + }; fi` | no error, as the branch never runs | parse error |
| `true \|\| echo $((1+))` | no error; it is only reported when it runs | parse error |
| `set -- i; let $1=$1+1` (#1489) | adds one to `i` | parse error |

The same goes for `let` arguments, the parts of `for ((;;))`, substring
offsets, and subscripts. v3 also evaluates those nodes as written, where
Bash parses the text which they expand to.

**Change.** Split the parser into [the first layer](#the-first-layer),
`Parser.Parse`, which does what every shell must do upfront by finding the
extent of each expansion, matching brackets, quotes, and nested command
substitutions, and [the second layer](#the-second-layer), which parses
expanded text into arithmetic expressions for `expand` and `interp`. The
first layer also parses each expression as written, for the printer and
for tools, and keeps one which does not parse as a word.

The trees of `$(( $x * 2 ))`, `$(( $x 2 ))`, and `${a[tx-usecs]}`, leaving
out positions and unset fields, in v3:

```
ArithmExp
  X: BinaryArithm (*)
    X: Word [ParamExp x]
    Y: Word [Lit "2"]

a parse error

ParamExp a
  Index: BinaryArithm (-)
    X: Word [Lit "tx"]
    Y: Word [Lit "usecs"]
```

In v4:

```
ArithmExp
  X: BinaryArithm (*)
    X: Word [ParamExp x]
    Y: Word [Lit "2"]

ArithmExp
  X: RawArithm
    Word [Lit " ", ParamExp x, Lit " 2 "]

ParamExp a
  Subscripts: [Subscript: Word [Lit "tx-usecs"]]
```

## The first layer

**What is parsed as written.** The contents of arithmetic expansions and
commands, `let` arguments, the three parts of a C-style `for` loop, and
substring offsets and lengths. Each is an `ArithmExpr`, as in v3, and
never a syntax error:

- **Contents which parse** are the expression, with any expansion or
  quoted string as an operand or a piece of one, as in v3.
- **Contents which do not** are a `RawArithm`, a new `ArithmExpr` which
  holds them as a word, like [`BadSubst`](syntax-tree.md#paramexp) does
  for a parameter expansion. The word is literal text exactly as written,
  blanks and newlines included, with any quotes and nested expansions
  inside parsed as word parts. It is always a whole expression, never an
  operand.
- **Contents with a backslash** outside quotes are always raw, as one
  before a newline joins what is on either side of it.

A node then holds either the expression or the word, never both, so
nothing can disagree, and a tool changes either one in place.

**What is kept as a word.** Subscripts, as whether one is arithmetic
depends on the array when it runs; see
[Subscripts as words](#subscripts-as-words). So are the operands of `-eq`
and the other arithmetic operators of `[[ ]]`, as in v3.

**What it still parses.** What Bash parses in its grammar: `[[ ]]` test
expressions, assignments, and declaration arguments. It also decides
between `$((` and `$( (`, and between the `((` command and nested
subshells, the way Bash does; see
[Ambiguous prefixes](#ambiguous-prefixes). Brace expansion already works
in two layers, via `SplitBraces`.

**Which nodes change.** `ArithmCmd`, `ArithmExp`, `ArithmFor`, and
`LetClause` hold expressions as in v3, and `DeclClause` keeps its
assignments. Among the expressions:

- `RawArithm` is new.
- `VarArithm` is new: a name with its subscripts, as in `a[i]`, which v3
  holds as a word with a `ParamExp` lacking its dollar.
- mksh's unsigned `$((# x))` is one of the forms of
  [`ArithmExp`](syntax-tree.md#changes-by-node).

`declare` and `let` stay nodes because Bash recognizes them, written
literally, while parsing, as v3 does:

| Script | Bash |
| --- | --- |
| `declare a=(1 2)` | sets the array |
| `let a=(1+2)` | sets `a` to `3` |
| `x=declare; $x a=(1 2)` | syntax error |
| `\let a=(1+2)` | syntax error |

**Parameter expansions are not arithmetic.** Bash parses their structure
from the unexpanded text, and how quotes inside an operand behave depends
on the operator:

| Script | Bash | v3 |
| --- | --- | --- |
| `op=:-; echo ${a$op}` | bad substitution when it runs | parse error |
| `a=ab/Xc; p=b/X; echo ${a/$p}` | `ac`; the `/` inside `$p` does not split | the same |
| `echo "${a:-'}'}"` | `'}'`; the quotes protect the `}` but stay | `''}` |
| `a='x}y'; echo "${a/'}'/Z}"` | `xZy`; the quotes are removed | the same |
| `true \|\| echo ${a b}` (#1471) | no error | parse error |

So the first layer keeps the prefix operator, the parameter, its
subscripts, the operator, and the operands as words, which is also what
most tools want.

- Only the substring offset and length are arithmetic, parsed as written
  like any other. Subscripts stay words.
- Contents which match no form, such as `${a b}`, are kept as a single word
  in a [`BadSubst`](syntax-tree.md#paramexp) and fail when they run.
  `bash -n` accepts another dialect's syntax too, such as Zsh's
  `${(%):-%x}`, a `LangError` in v3, and ksh's `${.sh.file}`; whether those
  follow is an [open question](#open-questions).
- Zsh flags and modifiers stay literal text, as in v3.

**Lexing rules.** Words in the first layer follow the rules of their
context:

- Arithmetic follows double-quote rules. Single quotes protect a closing
  `)` or `]` but stay literal, so `$(( '1' + 1 ))` is an error, as in Bash
  and v3.
- Parameter expansion operands follow their operator, as in the table of
  parameter expansions above.
- Contents can be empty, as in `$(( ))`, which is `0`, `for ((;;))`, and
  `${a:-}`. An empty expression is nil, as in v3, and an empty word is the
  zero value, as per
  [Values rather than pointers](node-values.md#values-rather-than-pointers);
  positions come from the surrounding brackets. The exception is the empty
  length in `${a:1:}`, which is `0`, while `${a:1}` has none and reaches
  the end of the value.

## What follows

- **Errors move to run time.** Arithmetic and parameter expansion syntax
  errors are reported when the expansion runs, like Bash, rather than
  failing the whole parse.
- **Tools keep their expressions.** `Walk`, `Simplify`, and `typedjson`
  see arithmetic as they do in v3, with `RawArithm` as one more node.
- **A linter finds typos as raw expressions.** One whose word holds only
  literals, without a backslash, fails each time it runs, such as
  `$((1+))`, and `Parser.Arithm` on that word gives the error.
- **`ExtGlob` goes away.** Its contents are lexed as an ordinary word:
  `@(`, `|`, and `)` become literal text like `*`, and quotes and
  expansions inside become normal word parts. v3 already does that for a
  pattern which holds quotes or expansions.
- **The printer** formats a parsed expression as in v3, such as `$((a+b))`
  as `$((a + b))`, and `$(($x+1))` too. It prints a raw one as written. It
  needs neither a parser nor a dialect.
- **`shfmt` does not report `$((1+))`**, which v3 rejects. It prints it as
  written and succeeds. `bash -n` accepts it, as does the same flag in
  dash, mksh, and Zsh, and `true || echo $((1+))` is a valid script. A gap
  in our arithmetic grammar for some dialect would otherwise reject valid
  scripts again.

## The second layer

**Today.** Bash expands the whole arithmetic word and then parses the
resulting text, so one node can parse differently each time it runs:

- Every expansion runs before anything is evaluated.
- Quotes in the script are removed and their text parsed. Quotes which
  come from an expansion are syntax errors, as in
  `q='"1"'; echo $(( $q + 1 ))`.
- The value of a variable used as an operand is parsed as an expression
  too, but not expanded, except within a subscript. So
  `i=1; x='$i'; echo $((x))` is an error, while
  `i=1; a=(5 6); x='a[$i]'; echo $((x))` prints `6`, as `$i` is expanded.

v3 evaluates the tree as written. It agrees with Bash on those three
examples, and gets these wrong:

| Script | Bash | v3 |
| --- | --- | --- |
| `x='1+2'; echo $(( $x * 2 ))` | `5`, as the text is `1+2 * 2` | `6` |
| `e=; echo $(( 1 + $e ))` | error | `1` |
| `x=y; y=1; echo $(( $x++ )) $y` | `1 2`, as it increments `y` | parse error |
| `echo $(( 0 && $(cmd) ))` | runs `cmd` | skips `cmd` |
| `echo $(( "1 + 2" * 3 ))` | `7` | `9` |

**Change.** An expression is evaluated from the tree only when what it
expands to cannot change, and from its expanded text otherwise. As a
draft:

```go
// Arithm parses w as an arithmetic expression as written,
// like [Parser.Parse] does for the contents of $(( )).
// Any part other than a literal, such as $x, $(cmd), or "quoted",
// is kept as an operand or a piece of one.
//
// It is for the words which Parse does not parse, such as a subscript,
// and for the error behind a [RawArithm].
func (p *Parser) Arithm(w *Word) (ArithmExpr, error)

// ArithmString parses text which was already expanded.
// Expansions and quotes are syntax errors, as text is not expanded twice,
// except within a subscript such as a[$i], which is kept as a word.
func (p *Parser) ArithmString(src string) (ArithmExpr, error)
```

A linter reads the structure as written, which is what the shell
evaluates only for a static expression, and asks why a raw one did not
parse. At run time, `expand` parses the text which any other expands to:

```go
// Why raw, a *syntax.RawArithm found in the tree, did not parse.
_, err := parser.Arithm(&raw.Word)

// At run time, from $(( $x * 2 )) with x='1+2'.
x, err := parser.ArithmString("1+2 * 2")
```

- **A static expression** is one whose operands and subscripts hold only
  literals, such as `$((i + 1))`. What the shell parses is then what is
  written, so [`Expander`](packages.md#expand) evaluates the tree without
  expanding anything, and without a cache.
- **Any other expression** is turned into the text which Bash parses: its
  operators as written, and its operands and subscripts expanded.
  `Expander` builds the text once and in full, in a buffer which it reuses,
  and parses it via `ArithmString` each time, as in Bash; see
  [The cost of parsing at run time](#the-cost-of-parsing-at-run-time). A
  raw expression is expanded as the word it is.
- **Blanks between tokens are kept as written**, as they matter once a
  value holds part of an operator. With `a='1 <'`:

  | Script | Bash |
  | --- | --- |
  | `echo $(( $a<2 ))` | `4`, as the text is `1 <<2` |
  | `echo $(( $a < 2 ))` | syntax error, as the text is `1 < < 2` |

  The text has a blank between two tokens only where the source has
  anything between them, which their positions tell. Nodes without
  positions, as built or changed by a tool, are spaced like the printer
  does. Test that the text of each parsed expression is its source with
  every run of blanks as one. The printer does add blanks to
  `$(($a<2))`, as in v3.
- **Methods on `Parser`**, which holds the dialect and the starting
  position. Its first layer calls `Arithm`, and `ArithmString` needs the
  first layer for subscripts.
- **`ArithmString` replaces v3's `Parser.Arithmetic`**, which `expand` and
  `interp` already use at run time on the values of variables. That one
  accepts `$y` and quotes, which Bash rejects in expanded text.
- **Arithmetic has a scanner of its own**, shared by both methods, rather
  than using the shell lexer, which takes three times as many
  instructions to parse `5 + 1`.
- **Numbers are checked while parsing**, as `$((0 && 08))` is an error in
  Bash even though the `08` is never evaluated.
- **`++` and `--`** only apply next to a name, like in Bash, which takes them
  as two signs otherwise: `5--3` is `8`, and `--5` is `5`. After a name,
  they are always postfix, so `i--3` is an error, as is `5--i`.
- **An expression** is a `BinaryArithm`, `UnaryArithm`, `ParenArithm`,
  Zsh's `CallArithm`, a `VarArithm` holding a name and its subscripts, a
  `Word` for a number or for an operand holding expansions, or a
  `RawArithm` as a whole.
- **Positions.** Nodes parsed from a word have positions in the script,
  which needs each literal of an arithmetic word to be contiguous source
  text. Those parsed from a string have offsets into it, and `interp`
  reports the enclosing node instead.
- **Errors** are a `*ParseError` which never unwraps to
  `io.ErrUnexpectedEOF`, as `$((1+))` is not
  [incomplete input](packages.md#syntax).
- **Values expanded inside a subscript are escaped**, as Bash does with
  characters like `[`, `]`, `$`, and quotes, and `ArithmString` keeps the
  escapes in the subscript's word. Otherwise, with an associative array `A`
  and `k='$(cmd)'`, `$(( A[$k] ))` would run `cmd` when the subscript is
  expanded, and `k='x]y'` would end it early. Bash looks up both as they are.
- **`typedjson`** encodes expressions like any other node.
- **What a syntax error does** depends on where it is, as in Bash. In an
  expansion or a subscript, it abandons the rest of what Bash read as one
  unit, which is the line or the compound command spanning several, along
  with any running function. In `((`, `let`, or `[[ ]]`, the command fails
  with status 1 and the shell carries on:

  | Script | What Bash does next |
  | --- | --- |
  | `echo $((1+)); echo same`, `echo ${x:1+}; echo same`, or `a[1+]=3; echo same` | skips `echo same`; the next line runs |
  | `f() { echo $((1+)); echo infunc; }; f; echo same` | skips the rest of `f` and `echo same` |
  | `{ echo $((1+))`, then `echo inbrace; }` on the next line | skips `echo inbrace` |
  | `((1+)); echo same`, `let '1+'; echo same`, or `[[ 1+ -eq 2 ]]; echo same` | runs `echo same`, with a status of 1 |

### The cost of parsing at run time

Instructions per iteration of a loop, with a prototype of the second layer
on top of v3's nodes, and `GOGC=off`:

| Body | v3 | Prototype | Bash 5.3 |
| --- | --- | --- | --- |
| `x=$((i + 1))` | 10.6k | 9.2k | 15.3k |
| `x=$(( $i + 1 ))` | 11.0k | 11.8k | 17.8k |
| `x=$(( ($i * 3 + $k) % 100 ))` | 14.2k | 16.2k | 23.4k |
| a string, a `case`, one `$(( ))`, an `if [`, and a `${x%y}` | 101.6k | 103.0k | 69.6k |

Without its own scanner, going through v3's `Parser.Arithmetic`, the second
row takes 17.7k. In 1500 scripts of a Linux system, four in five `$(( ))` are
static. Building the text from an expression's operands, rather than
expanding a word, is not measured yet.

**Rejected.**

- **Evaluating the tree as written** when each expansion yields a number or a
  name. The result is not the same: with `x=-3`, `$((2*1$x))` is `-1` in Bash
  rather than `-4`, and `$((i-$x))` is an error rather than a subtraction. It
  holds for expansions which are a whole operand and yield a name or an
  unsigned decimal without leading zeros, which is not worth a second way to
  evaluate.
- **A cache keyed by the expanded text.** It costs 2 to 3% more per iteration
  when the values change, which is the common case in a loop.
- **Evaluating the text without a tree**, like Bash does. It is the fastest
  for words with expansions, within 6% of v3 either way, but writes the
  grammar a second time, as the printer and linters need the tree. It can
  replace the tree inside `expand` later, without an API change.
- **Only the word in the tree**, with its expression parsed on demand.
  `Walk` would stop at the word without breaking any build, `Simplify`
  and the printer would each need a parser and a dialect, a reader of
  `typedjson` could not get the structure at all, and static words would
  need a cache outside the tree.
- **Both the word and the expression in the tree**, even behind methods
  which keep the two in step. A tool which changes a node inside either
  one leaves the other stale.

## Subscripts as words

**Today.** v3 parses Bash subscripts as arithmetic, which is wrong for the
keys of associative arrays (#1463, #1473, #1499):

| Script | Bash | v3 |
| --- | --- | --- |
| `declare -A a=([tx-usecs]=1)` | the key is `tx-usecs` | `shfmt` prints `[tx - usecs]` |
| `declare -A a=([foo:bar]=2)` | the key is `foo:bar` | parse error |

`interp` has to rebuild keys from the tree via `internal/arithm.Word`,
losing whitespace. Zsh subscripts already are words in v3 (#1233).

**Change.** A subscript is always a word, as only the array which it
indexes says whether it is arithmetic. Add a `Subscript` node with
`Lbrack` and `Rbrack` positions and a `Word`. A tool which knows that an
array is indexed parses the word via `Parser.Arithm`.

- It replaces `Index` in `Assign` and `ArrayElem`, and `ParamExp.Index`
  and `ParamExp.Subscripts` become a single `Subscripts` list.
- Zsh flags like `(r)` stay inside the word for the second layer. They can
  also follow the comma of a range, as in `${a[2,(i)r]}`, and finding the
  closing `]` does not need them.
- This removes `FlagsArithm`, the guessed closing bracket in the `End`
  methods of `Assign` and `ArrayElem`, and the printer's compact commas in
  `${a[1,3]}`.

Subscript words keep their quoted parts. Unlike Zsh, Bash performs quote
removal on subscripts, but whether it does depends on the array's type at
run time:

| Script | Bash | v3 |
| --- | --- | --- |
| `declare -A a=([k]=v); echo ${a['k']}` | `v` | `v` |
| `a=(x y); echo ${a['1']}` | arithmetic error | `y` |

So when `interp` evaluates a subscript as arithmetic via the second layer,
single-quoted parts go back to text with their quotes.

## Ambiguous prefixes

**Today.** Two prefixes cannot be told apart by the next token (#686):

- `$((` may start an arithmetic expansion or a command substitution
  beginning with a subshell, and `((` an arithmetic command or nested
  subshells, as in `((echo a); (echo b))`, which Bash runs. v3 reads ahead
  to tell, but only within its read buffer.
- In Bash, `[` in `a=([` may start a subscript, as in `a=([3]=x)`, or a
  glob, as in `a=([^_]*.txt)` (#558). v3 commits to a subscript and fails
  to parse the glob.

**Change.** Follow the rule which Bash settles each with, which a stream
parser can do without backtracking:

- **For `((` and `$((`**, Bash reads ahead to the `)` matching the second
  `(`, skipping quotes and escapes, and parses arithmetic only if another
  `)` follows right away. The read-ahead is bounded only by the input,
  which #686 set out to avoid, but Bash holds the whole construct in
  memory too. Keeping the matching positions found avoids scanning nested
  prefixes like `((((x) ) ) )` repeatedly.
- **For subscripts**, a `[` at the start of an array element, or after a
  name before the command name, is read up to its matching `]` as part of
  the word, blanks included. The word is a keyed element or an assignment
  only if `=` or `+=` follows the `]`, and otherwise an ordinary word.
  With subscripts as words, the bracketed text is a word either way, so
  nothing is parsed twice. This does not go for the arguments of a
  declaration, where a blank ends the word in Bash and Zsh, so the printer
  cannot add any to a subscript there.

What the shells do with a `[` in those places:

| Script | Bash | mksh | Zsh | v3, parsing Bash |
| --- | --- | --- | --- | --- |
| `a=([3]=x)` | sets index 3 | one element, `[3]=x` | sets index 3 | as Bash |
| `a=([1 + 1]=x)` | sets index 2 | three elements | error | as Bash |
| `a[1 + 1]=x` | sets index 2 | sets index 2 | error | as Bash |
| `typeset a[1 + 1]=x` | three words, all invalid names | sets index 2 | error | sets index 2 |
| `a=( [1 + 1] )` | one element, `[1 + 1]` | three elements | error | parse error |
| `a=([^_]*.txt)` | globs | globs | globs | parse error |

Zsh splits such words at blanks. So does mksh within `a=( )`, where it has
no keyed elements.

**Rejected.** Forking the parser state at such a prefix, with a limit on
how deeply forks nest, as #686 proposes. Bash's rules need no fork.

## Open questions

- **[Parsing expansions in two layers](#parsing-expansions-in-two-layers):**
  whether an expansion written in another dialect's syntax, such as Zsh's
  `${(%):-%x}` or ksh's `${.sh.file}` when parsing Bash, stays an error
  in the first layer, or also becomes a `BadSubst` which fails when it runs
  (#1471).
- **[Subscripts as words](#subscripts-as-words):** whether the second
  layer parses Zsh subscripts, with their flags and ranges, which would
  need nodes to replace `FlagsArithm`, or leaves them as words for
  `expand` to split.
