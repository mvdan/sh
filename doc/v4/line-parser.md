# Parsing input as it arrives

A new `LineParser` is fed its input a line at a time and never blocks. It
answers at once whether a line completes a command or more input is
needed. It is for hosts which own their input loop, such as a line editor,
a browser terminal, or an editor extension, and it replaces
`InteractiveSeq`.

**Today.** The parser pulls its input from an `io.Reader` and keeps its
state on the Go call stack, so it can only wait for more input by blocking
in `Read`. `InteractiveSeq` relies on that: it reports an incomplete
command from inside `Read`, and `Parser.Incomplete` is only safe to call
while the parser is blocked on a read.

That suits a caller which has a reader to give. It does not suit a host
which is handed each line as it is entered, and must answer right away
whether to run it or to prompt for more (#294, #1100). Such a host can run
`InteractiveSeq` in a goroutine and feed it through a pipe, which works
even on js/wasm, in a WASI reactor, and from C. But it is fragile:

- The iterator ends at the first syntax error, which is why `gosh` exits
  at one. Behind a pipe, the next line then deadlocks, killing a wasm
  instance.
- Dropping a half-typed command means faking an end of input.
- Positions start over.

So hosts work around it. u-root's shell parses each line on its own and
loses commands which span lines, while sh-syntax and the `mvdan-sh`
package of old each buffer and parse again by hand.

**Change.** Add a parser which is fed its input and never blocks, as a
draft:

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

A prompt loop, where `run` stands for the host running the commands.

In v3, the parser owns the reader:

```go
parser := syntax.NewParser()
fmt.Print("$ ")
for stmts, err := range parser.InteractiveSeq(os.Stdin) {
	if err != nil {
		return err
	}
	if parser.Incomplete() {
		fmt.Print("> ")
		continue
	}
	run(stmts)
	fmt.Print("$ ")
}
```

In v4, the host owns the loop, here with a line editor of its own:

```go
lp := syntax.NewLineParser(nil)
for {
	prompt := "$ "
	if lp.Incomplete() {
		prompt = "> "
	}
	line, err := editor.ReadLine(prompt)
	if err == errInterrupted {
		lp.Discard()
		continue
	}
	if err != nil {
		break
	}
	cmds, err := lp.Feed(line + "\n")
	run(cmds)
	if err != nil {
		fmt.Fprintln(os.Stderr, err) // the next line starts afresh
	}
}
```

How it behaves:

- **Whole lines.** `Feed` parses up to the last newline it was given and
  keeps the rest, so `Feed("ech")` does not see a complete `ech`. A line
  editor strips the newline, so it calls `Feed(line + "\n")`. Forgetting
  to shows at once, as `Incomplete` stays true.
- **Commands are returned by line**, like Bash runs them.
  `echo a; if true; then` returns nothing until the line with its `fi`.
  v3's `InteractiveSeq` yields `echo a` right away and again with the
  `if`, leaving it to the caller to check `Incomplete`.
- **After a syntax error** the pending input is dropped and the parser
  stays usable. Interactive Bash reads the next line afresh too, and runs
  nothing from `echo a; fi; echo b`.
- **`Seq` replaces `InteractiveSeq`**, and carries on after a syntax
  error as well.
- **Scripts keep an iterator, [`Parser.List`](packages.md#syntax)**, so that
  callers can run commands as they are read, as Bash does. That is what
  lets a caller run self-extracting scripts with data after `exit`, which
  `gosh` does not do in v3.
- **Not supported:** the recovery of errors, which would complete
  `if true; then` on its own, and `StopAt`. `Feed` reports either as an
  invalid option.
- **In v3 first.** It is a new type, so it
  [lands in v3](../plan-v4.md#changes-to-land-in-v3), where `Feed` returns
  a `[]*Stmt`, and `InteractiveSeq` and `Incomplete` are deprecated in its
  favor. Hosts can then try it before v4 removes those.

How it works:

- **Built on the existing parser.** The input fed since the last line
  which ended a command, with no here-document open, is parsed again from
  its start with the end treated as EOF. An incomplete result is a wait
  for more input; it is the `io.ErrUnexpectedEOF` which
  [incomplete input](packages.md#syntax) wraps. Positions continue via the
  starting position. A prototype matched `StmtsSeq` on a few hundred real
  scripts, positions included.
- **Cost.** Parsing again costs time proportional to one unfinished
  command, a few lines of typed input. It is the wrong tool for a script,
  which fed line by line is parsed some thirty times over.
- **What counts as incomplete.** Parsing with the end as EOF gives the
  right answer in all but two cases: a here-document without its closing
  word, and a last line ending in a backslash. `Parse` and `bash -n`
  accept both, so the `LineParser` needs its own signal for them, as
  `Parser.Incomplete` has in v3. A line holding only a comment stays
  pending, to attach to the next command, without being incomplete.

  | Pending input | `bash -n` | Interactive Bash | v3 `Parse` | v3 `Incomplete` |
  | --- | --- | --- | --- | --- |
  | `echo a &&`, `echo "a`, `echo $(`, or `if true; then` | error | prompts for more | incomplete error | true |
  | `cat <<EOF` and a line of body | accepts, with a warning | prompts for more | accepts | true |
  | `echo foo \` | accepts | prompts for more | accepts | true |
  | `# comment` | accepts | prompts for a new command | accepts | false |
  | `echo ${foo` | error | prompts for more | other syntax error | false |

- **[Two-layer parsing](two-layer-parsing.md#parsing-expansions-in-two-layers)
  helps.** The first layer only fails where it cannot find the end of an
  expansion, never on its contents, which keeps what counts as incomplete
  simple and the same as in Bash.
  `echo ${foo` followed by a newline, the last row of the table, is a
  syntax error in v3, and becomes a wait for the closing brace.

**Rejected.**

- **`Feed` on `Parser`.** The pending input and its position outlive a
  call, while a `Parser` starts over on each one.
- **An iterator as the result of `Feed`**, which would leave unclear what
  a caller which stops early has consumed.
- **A slice of bytes as its input.** Line editors, `syscall/js`, and
  `go:wasmexport` parameters provide strings.
- **Rewriting the parser as a resumable state machine.** If parsing again
  ever costs too much, `iter.Pull` can park the blocking parser as a
  coroutine behind the same API in some 70 lines, at the cost of a
  goroutine per parser which must be released.
