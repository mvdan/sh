# Parsing expansions in two layers

The parser stops parsing arithmetic upfront. `Parse` only finds where each
arithmetic expression and subscript ends and keeps its contents as a word;
a second, exported layer parses such a word into an expression when it is
evaluated, like Bash does. Code which walks arithmetic nodes changes, scripts
run by `interp` behave like in Bash, and `shfmt` stops rejecting scripts
which the shells accept.

**Today.** Shells parse arithmetic when they evaluate it, not when they
parse the script. v3 parses it upfront into detailed nodes, so it rejects
valid scripts:

| Script | Bash | v3 |
| --- | --- | --- |
| `x="1 +"; echo $(( $x 2 ))` | prints `3` | parse error |
| `if false; then echo ${x:1 + }; fi` | no error, as the branch never runs | parse error |
| `true \|\| echo $((1+))` | no error; it is only reported when it runs | parse error |
| `set -- i; let $1=$1+1` (#1489) | adds one to `i` | parse error |

The same goes for `let` arguments, the parts of `for ((;;))`, substring
offsets, and subscripts. v3 also cannot represent expansions which depend
on run-time values, and carries every dialect's arithmetic syntax in the
main tree.

**Change.** Split the parser into [the first layer](#the-first-layer),
`Parser.Parse`, which does what every shell must do upfront by finding the
extent of each expansion, matching brackets, quotes, and nested command
substitutions, and [the second layer](#the-second-layer), which parses the
words kept by the first into arithmetic expressions for `expand`,
`interp`, the printer, and linters.

The trees of `$(( $x * 2 ))` and `${a[tx-usecs]}`, leaving out positions
and unset fields, in v3:

```
ArithmExp
  X: BinaryArithm (*)
    X: Word [ParamExp x]
    Y: Word [Lit "2"]

ParamExp a
  Index: BinaryArithm (-)
    X: Word [Lit "tx"]
    Y: Word [Lit "usecs"]
```

In v4:

```
ArithmExp
  Word [Lit " ", ParamExp x, Lit " * 2 "]

ParamExp a
  Subscripts: [Subscript: Word [Lit "tx-usecs"]]
```

## The first layer

**What is kept as a word.** The contents of arithmetic expansions and
commands, `let` arguments, the three parts of a C-style `for` loop,
subscripts, substring offsets and lengths, and the operands of `-eq` and
the other arithmetic operators of `[[ ]]`. Such a word is literal text,
with any quotes and nested expansions inside parsed as word parts.

**What it still parses.** What Bash parses in its grammar: `[[ ]]` test
expressions, assignments, and declaration arguments. It also decides
between `$((` and `$( (`, and between the `((` command and nested
subshells, the way Bash does; see
[Ambiguous prefixes](#ambiguous-prefixes). Brace expansion already works
in two layers, via `SplitBraces`.

**Which nodes change.** No command node types are lost: `ArithmCmd`,
`ArithmExp`, `ArithmFor`, and `LetClause` hold words where they held
expressions, and `DeclClause` keeps its assignments. What leaves the tree
is the arithmetic expression nodes, such as `BinaryArithm`, which become
second-layer types, and mksh's unsigned `$((# x))`, which becomes part of
the arithmetic word.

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

- Only the substring offset and length and indexed subscripts go to the
  second layer, as arithmetic.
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
  `${a:-}`. Such words are the zero value, as per
  [Values rather than pointers](node-values.md#values-rather-than-pointers),
  and positions come from the surrounding brackets. The exception is the
  empty length in `${a:1:}`, which is `0`, while `${a:1}` has none and
  reaches the end of the value.

## What follows

- **Errors move to run time.** Arithmetic and parameter expansion syntax
  errors are reported when the expansion runs, like Bash, rather than
  failing the whole parse.
- **The tree shrinks**, and so does the `typedjson` schema, losing the
  arithmetic nodes.
- **`ExtGlob` goes away.** Its contents are lexed as an ordinary word:
  `@(`, `|`, and `)` become literal text like `*`, and quotes and
  expansions inside become normal word parts. v3 already does that for a
  pattern which holds quotes or expansions.
- **The printer runs the second layer** to format arithmetic, such as
  `$((a+b))` as `$((a + b))`, and prints the word as written when that
  fails. It formats `$(($x+1))` too, as v3 does. So the first layer keeps
  arithmetic literals exactly as written, blanks and newlines included,
  and the printer needs a dialect, which it does not have in v3.
- **`shfmt` does not report `$((1+))`**, which v3 rejects. It prints it as
  written and succeeds. `bash -n` accepts it, as does the same flag in
  dash, mksh, and Zsh, and `true || echo $((1+))` is a valid script. A gap
  in our arithmetic grammar for some dialect would otherwise reject valid
  scripts again. A linter finds such typos via the second layer.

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

**Change.** A result can only be cached per node when the word holds
nothing but literals. As a draft:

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

A linter reads the structure as written, and only trusts an error when
the word is static. At run time, `expand` parses the text which a word
expanded to:

```go
x, static, err := parser.Arithm(word)
if err != nil && static {
	report(err) // the shell fails here each time it evaluates the word
}

x, err = parser.ArithmString("1+2 * 2") // from $(( $x * 2 )) with x='1+2'
```

- **Methods on `Parser`**, which holds the dialect and the starting
  position, and whose first layer `ArithmString` needs for subscripts.
  They cannot live in another package, as the printer calls them.
- **`ArithmString` replaces v3's `Parser.Arithmetic`**, which `expand` and
  `interp` already use at run time on the values of variables. That one
  accepts `$y` and quotes, which Bash rejects in expanded text.
- **The second layer has a scanner of its own**, shared by both methods,
  rather than using the shell lexer, which takes three times as many
  instructions to parse `5 + 1`.
- **Numbers are checked while parsing**, as `$((0 && 08))` is an error in
  Bash even though the `08` is never evaluated.
- **`++` and `--`** only apply next to a name, like in Bash, which takes them
  as two signs otherwise: `5--3` is `8`, and `--5` is `5`. After a name,
  they are always postfix, so `i--3` is an error, as is `5--i`.
- **An expression** is a `BinaryArithm`, `UnaryArithm`, `ParenArithm`,
  Zsh's `CallArithm`, a new `VarArithm` holding a name and its subscripts,
  or a `Word` for a number or for an operand holding expansions.
- **Positions.** Nodes parsed from a word have positions in the script,
  which needs each literal of an arithmetic word to be contiguous source
  text. Those parsed from a string have offsets into it, and `interp`
  reports the enclosing node instead.
- **Errors** are a `*ParseError` which never unwraps to
  `io.ErrUnexpectedEOF`. A
  [`LineParser`](line-parser.md#parsing-input-as-it-arrives) would
  otherwise wait for more input after `$((1+))`.
- **[`Expander`](packages.md#expand)** evaluates a static word such as
  `$((i + 1))` from its cached tree without expanding anything, at the
  cost of a map lookup. Any other word is expanded once and in full, into a
  buffer which the `Expander` reuses, and the text is parsed via
  `ArithmString` each time, as in Bash; see
  [The cost of parsing at run time](#the-cost-of-parsing-at-run-time).
- **The cache** lives outside the tree, so that runners sharing a tree stay
  safe for concurrent use. It is bounded, as `eval` keeps making new nodes,
  and each `Expander` has its own, including its clones for subshells, so it
  needs no locking.
- **Values expanded inside a subscript are escaped**, as Bash does with
  characters like `[`, `]`, `$`, and quotes, and `ArithmString` keeps the
  escapes in the subscript's word. Otherwise, with an associative array `A`
  and `k='$(cmd)'`, `$(( A[$k] ))` would run `cmd` when the subscript is
  expanded, and `k='x]y'` would end it early. Bash looks up both as they are.
- **`typedjson`** only encodes the words.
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
static.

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

## Subscripts as words

**Today.** v3 parses Bash subscripts as arithmetic, which is wrong for the
keys of associative arrays (#1463, #1473, #1499):

| Script | Bash | v3 |
| --- | --- | --- |
| `declare -A a=([tx-usecs]=1)` | the key is `tx-usecs` | `shfmt` prints `[tx - usecs]` |
| `declare -A a=([foo:bar]=2)` | the key is `foo:bar` | parse error |

`interp` has to rebuild keys from the tree via `internal/arithm.Word`,
losing whitespace. Zsh subscripts already are words in v3 (#1233).

**Change.** Subscripts are the first case of the two layers. Add a
`Subscript` node with `Lbrack` and `Rbrack` positions and a `Word`.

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
