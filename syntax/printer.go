// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf8"

	"mvdan.cc/sh/v3/fileutil"
)

// PrinterOption is a function which can be passed to NewPrinter
// to alter its behavior. To apply option to existing Printer
// call it directly, for example KeepPadding(true)(printer).
type PrinterOption func(*Printer)

// Indent sets the number of spaces used for indentation. If set to 0,
// tabs will be used instead.
//
// When indenting with spaces, the lines of a multi-line array whose first
// element follows the opening parenthesis are aligned with that element:
//
//	arr=(one
//	     two)
func Indent(spaces uint) PrinterOption {
	return func(p *Printer) { p.indentSpaces = spaces }
}

// BinaryNextLine will make binary operators appear on the next line
// when a binary command, such as a pipe, or a binary test or arithmetic
// expression spans multiple lines. A backslash is used where newlines
// need escaping.
func BinaryNextLine(enabled bool) PrinterOption {
	return func(p *Printer) { p.binNextLine = enabled }
}

// SwitchCaseIndent will make switch cases be indented. As such, switch
// case bodies will be two levels deeper than the switch itself.
func SwitchCaseIndent(enabled bool) PrinterOption {
	return func(p *Printer) { p.swtCaseIndent = enabled }
}

// SpaceRedirects will put a space after most redirection operators. The
// exceptions are '>&', '<&', '>(', and '<('.
func SpaceRedirects(enabled bool) PrinterOption {
	return func(p *Printer) { p.spaceRedirects = enabled }
}

// KeepPadding will keep most nodes and tokens in the same column that
// they were in the original source. This allows the user to decide how
// to align and pad their code with spaces.
//
// Note that this feature is best-effort and will only keep the
// alignment stable, so it may need some human help the first time it is
// run.
//
// Deprecated: this formatting option is flawed and buggy, and often does
// not result in what the user wants when the code gets complex enough.
// The next major version, v4, will remove this feature entirely.
// See: https://github.com/mvdan/sh/issues/658
func KeepPadding(enabled bool) PrinterOption {
	return func(p *Printer) {
		p.keepPadding = enabled
	}
}

// Minify will print programs in a way to save the most bytes possible.
// For example, indentation and comments are skipped, and extra
// whitespace is avoided when possible.
func Minify(enabled bool) PrinterOption {
	return func(p *Printer) { p.minify = enabled }
}

// SingleLine will attempt to print programs in one line. For example, lists of
// commands or nested blocks do not use newlines in this mode. Note that some
// newlines must still appear, such as those following comments or around
// here-documents.
//
// Print's trailing newline when given a [*File] is not affected by this option.
func SingleLine(enabled bool) PrinterOption {
	return func(p *Printer) { p.singleLine = enabled }
}

// FunctionNextLine will place a function's opening braces on the next line.
//
// Deprecated: use [BlockNextLine] instead, which also applies to other opening
// tokens such as "then" and "do", and which leaves single-line statements alone.
// It may be removed in v4; see https://github.com/mvdan/sh/issues/1064.
// Note that FunctionNextLine and BlockNextLine cannot be used at the same time.
func FunctionNextLine(enabled bool) PrinterOption {
	return func(p *Printer) { p.funcNextLine = enabled }
}

// BlockNextLine will place the opening tokens of blocks with multi-line bodies
// on the next line: a function's opening brace, "then", and "do". For example:
//
//	f()
//	{
//		foo
//		bar
//	}
//
// Single-line blocks like "f() { foo; }" are not affected.
func BlockNextLine(enabled bool) PrinterOption {
	return func(p *Printer) { p.blockNextLine = enabled }
}

// NewPrinter allocates a new Printer and applies any number of options.
func NewPrinter(opts ...PrinterOption) *Printer {
	p := &Printer{tabWriter: new(tabwriter.Writer)}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Print "pretty-prints" the given syntax tree node to the given writer. Writes
// to w are buffered.
//
// The node types supported at the moment are [*File], [*Stmt], [*Word], [*Assign], any
// [Command] node, and any WordPart node. A trailing newline will only be printed
// when a [*File] is used.
func (p *Printer) Print(w io.Writer, node Node) error {
	p.reset()

	if p.minify && p.singleLine {
		return fmt.Errorf("Minify and SingleLine together are not supported yet; please file an issue describing your use case: https://github.com/mvdan/sh/issues")
	}
	if p.funcNextLine && p.blockNextLine {
		return fmt.Errorf("FunctionNextLine and BlockNextLine cannot be used at the same time; note that FunctionNextLine is deprecated")
	}

	// TODO: consider adding a raw mode to skip the tab writer, much like in
	// go/printer.
	p.tabWriter.Init(w, 0, 0, 1, ' ', tabwriter.StripEscape)
	p.cols.reset(p.tabWriter)
	p.w = &p.cols
	switch node := node.(type) {
	case *File:
		p.stmtList(node.Stmts, node.Last)
		p.newline(Pos{})
	case *Stmt:
		p.stmtList([]*Stmt{node}, nil)
	case Command:
		p.command(node, nil)
	case *Word:
		p.line = node.Pos().Line()
		p.word(node)
	case WordPart:
		p.line = node.Pos().Line()
		p.wordPart(node, nil)
	case *Assign:
		p.line = node.Pos().Line()
		p.assigns([]*Assign{node})
	default:
		return fmt.Errorf("unsupported node type: %T", node)
	}
	p.flushHeredocs()
	p.flushComments()

	// flush the writers
	if err := p.cols.flush(); err != nil {
		return err
	}
	return p.tabWriter.Flush()
}

type bufWriter interface {
	Write([]byte) (int, error)
	WriteString(string) (int, error)
	WriteByte(byte) error
	lineBreaks() int
}

// colCounter buffers the printer's output like a [bufio.Writer], keeping track
// of the current column. It writes whole lines to the underlying writer,
// so that [colCounter.width] can measure the current line.
type colCounter struct {
	buf []byte
	w   io.Writer
	err error

	column    int
	lineStart bool
	escaped   bool // within a tabwriter escape sequence
	breaks    int
}

// lineBufferSize is how many bytes [colCounter] holds before writing them.
// It keeps the current line, or its last half as many bytes if it is longer,
// so that [colCounter.width] knows a line's width up to that length.
const lineBufferSize = 4096

func (c *colCounter) reset(w io.Writer) {
	*c = colCounter{buf: c.buf[:0], w: w, column: 1, lineStart: true}
}

// lineBreaks returns the number of line breaks printed so far.
func (c *colCounter) lineBreaks() int { return c.breaks }

func (c *colCounter) addByte(b byte) {
	switch b {
	case '\n', '\f':
		if c.escaped {
			c.lineStart = false // literal content, not a line break
			break
		}
		c.breaks++
		c.column = 0
		c.lineStart = true
	case tabwriter.Escape:
		c.escaped = !c.escaped
	case '\t', '\v', ' ':
	default:
		c.lineStart = false
	}
	c.column++
}

func (c *colCounter) WriteByte(b byte) error {
	c.addByte(b)
	c.buf = append(c.buf, b)
	if len(c.buf) >= lineBufferSize {
		c.flushLines()
	}
	return nil
}

func (c *colCounter) Write(b []byte) (int, error) {
	for _, x := range b {
		c.addByte(x)
	}
	c.buf = append(c.buf, b...)
	if len(c.buf) >= lineBufferSize {
		c.flushLines()
	}
	return len(b), nil
}

func (c *colCounter) WriteString(s string) (int, error) {
	for _, b := range []byte(s) {
		c.addByte(b)
	}
	c.buf = append(c.buf, s...)
	if len(c.buf) >= lineBufferSize {
		c.flushLines()
	}
	return len(s), nil
}

// flushLines writes all whole lines, and the start of the current one too
// if it is long.
func (c *colCounter) flushLines() {
	i := bytes.LastIndexAny(c.buf, "\n\f") + 1
	i = max(i, len(c.buf)-lineBufferSize/2)
	c.write(c.buf[:i])
	c.buf = c.buf[:copy(c.buf, c.buf[i:])]
}

func (c *colCounter) flush() error {
	c.write(c.buf)
	c.buf = c.buf[:0]
	return c.err
}

func (c *colCounter) write(p []byte) {
	if c.err == nil {
		_, c.err = c.w.Write(p)
	}
}

// width returns the number of characters in the current line, or 0 if it
// is too long to keep or holds a tab or another character of unknown width.
// An escaped formfeed, from a literal, is taken as a line break.
func (c *colCounter) width() int {
	line := c.buf
	if i := bytes.LastIndexAny(line, "\n\f"); i >= 0 {
		line = line[i+1:]
	}
	if len(line) >= lineBufferSize/2 || bytes.ContainsAny(line, "\t\v") {
		return 0
	}
	return utf8.RuneCount(line) - bytes.Count(line, []byte{tabwriter.Escape})
}

// printerOptions holds the options set via [PrinterOption].
type printerOptions struct {
	indentSpaces   uint
	binNextLine    bool
	swtCaseIndent  bool
	spaceRedirects bool
	keepPadding    bool
	minify         bool
	singleLine     bool
	funcNextLine   bool
	blockNextLine  bool
}

// Printer holds the internal state of the printing mechanism of a
// program.
type Printer struct {
	w         bufWriter
	tabWriter *tabwriter.Writer
	cols      colCounter

	printerOptions
	printerState
}

// printerState holds the state which [Printer.reset] clears for each node printed.
type printerState struct {
	wantSpace wantSpaceState // whether space is required or has been written

	wantNewline bool // newline is wanted for pretty-printing; ignored by singleLine
	mustNewline bool // newline is required to keep shell syntax valid
	wroteSemi   bool // the last token written, such as ';' or ';;', ends a statement

	// pendingComments are any comments in the current line or statement
	// that we have yet to print. This is useful because that way, we can
	// ensure that all comments are written immediately before a newline.
	// Otherwise, in some edge cases we might wrongly place words after a
	// comment in the same line, breaking programs.
	pendingComments []Comment

	// firstLine means we are still writing the first line
	firstLine bool
	// line is the current line number
	line uint

	// lastLevel is the last level of indentation that was used.
	lastLevel uint
	// level is the current level of indentation.
	level uint
	// levelIncs records, for each section started by [Printer.incLevel],
	// whether it holds an increment of level to revert once it ends.
	levelIncs []levelInc

	// alignOffset is added to the indentation with spaces,
	// aligning the lines of an array with its first element,
	// as well as the lines nested within those.
	alignOffset int

	nestedBinary bool

	// keepParamBraces is set within a zsh nested parameter expansion,
	// where minifying must not drop the braces of a parameter expansion.
	keepParamBraces bool

	// escapeArithmNewlines is set within array indices and slices,
	// where newlines in arithmetic expressions must be escaped,
	// even within a nested arithmetic expansion.
	escapeArithmNewlines bool

	// letArithm is set within let, whose arithmetic expressions are
	// single words which spaces would split. Even an escaped newline
	// would be preceded by a space or followed by indentation,
	// so the lines are joined.
	letArithm bool

	// pendingHdocs is the list of pending heredocs to write.
	pendingHdocs []*Redirect

	// inSubst is set within a command or process substitution,
	// whose heredoc bodies must end before its closing token.
	inSubst bool
}

func (p *Printer) reset() {
	p.printerState = printerState{
		wantSpace: spaceWritten,
		firstLine: !p.minify, // minification uses its own newline logic

		// Reuse the allocated memory.
		pendingComments: p.pendingComments[:0],
		levelIncs:       p.levelIncs[:0],
		pendingHdocs:    p.pendingHdocs[:0],
	}
}

func (p *Printer) spaces(n uint) {
	for range n {
		p.w.WriteByte(' ')
	}
}

func (p *Printer) space() {
	p.w.WriteByte(' ')
	p.wantSpace = spaceWritten
}

func (p *Printer) spacePad(pos Pos) {
	if p.keepPadding && p.cols.lineStart && p.indentSpaces == 0 {
		// Never add padding at the start of a line unless we are indenting
		// with spaces, since this may result in mixing of spaces and tabs.
		return
	}
	if p.wantSpace == spaceRequired {
		p.w.WriteByte(' ')
		p.wantSpace = spaceWritten
	}
	for p.keepPadding && p.cols.column > 0 && p.cols.column < int(pos.Col()) {
		p.w.WriteByte(' ')
	}
}

// wantsNewline reports whether we want to print at least one newline before
// printing a node at a given position. A zero position can be given to simply
// tell if we want a newline following what's just been printed.
func (p *Printer) wantsNewline(pos Pos, escapingNewline bool) bool {
	if p.mustNewline {
		// We must have a newline here.
		return true
	}
	if p.singleLine && len(p.pendingComments) == 0 {
		// The newline is optional, and singleLine skips it.
		// Don't skip if there are any pending comments,
		// as that might move them further down to the wrong place.
		// A substitution's heredoc bodies must end before it does.
		return !escapingNewline && p.inSubst && len(p.pendingHdocs) > 0
	}
	if escapingNewline && p.minify {
		return false
	}
	// The newline is optional, and we want it via either wantNewline or via
	// the position's line.
	return p.wantNewline || pos.Line() > p.line
}

func (p *Printer) bslashNewl() {
	if p.wantSpace == spaceRequired {
		p.space()
	}
	p.w.WriteString("\\\n")
	p.line++
	p.indent()
}

// bslashNewlIfWanted escapes a newline before pos within a command,
// indenting the following line like [Printer.wordJoin] does.
func (p *Printer) bslashNewlIfWanted(pos Pos) {
	if p.wantsNewline(pos, true) {
		p.incLevel()
		p.bslashNewl()
		p.decLevel()
	}
}

func (p *Printer) spacedString(s string, pos Pos) {
	p.spacePad(pos)
	p.writeLit(s)
	p.wantSpace = spaceRequired
}

func (p *Printer) spacedToken(s string, pos Pos) {
	if p.minify {
		p.w.WriteString(s)
		p.wantSpace = spaceNotRequired
		return
	}
	p.spacePad(pos)
	p.w.WriteString(s)
	p.wantSpace = spaceRequired
}

func (p *Printer) semiOrNewl(s string, pos Pos) {
	if p.wantsNewline(Pos{}, false) || len(p.pendingHdocs) > 0 {
		p.dedentUnused()
		p.newline(pos)
	} else {
		if !p.wroteSemi {
			p.w.WriteByte(';')
		}
		if !p.minify {
			p.space()
		}
		p.advanceLine(pos.Line())
	}
	p.w.WriteString(s)
	p.wantSpace = spaceRequired
	p.wroteSemi = false
}

// litEscaper wraps each byte which the tabwriter would otherwise treat as a
// cell or line terminator in [tabwriter.Escape], which is "\xff".
var (
	litEscaper       = strings.NewReplacer("\t", "\xff\t\xff", "\v", "\xff\v\xff", "\f", "\xff\f\xff")
	litEscaperNoTabs = strings.NewReplacer("\v", "\xff\v\xff", "\f", "\xff\f\xff")
)

// writeLit writes literal text, escaping it via [litEscaper]. Tabs are left
// alone when writing to an extraIndenter, which tells the leading tabs of a
// '<<-' heredoc body line apart from literal ones itself.
func (p *Printer) writeLit(s string) {
	if _, ok := p.w.(*extraIndenter); ok {
		litEscaperNoTabs.WriteString(p.w, s)
	} else {
		litEscaper.WriteString(p.w, s)
	}
}

type levelInc struct {
	inc      bool // holds an increment of level
	borrowed bool // took the increment over from the parent section
}

func (p *Printer) incLevel() {
	inc := levelInc{inc: true}
	if p.level <= p.lastLevel {
		p.level++
	} else {
		// No line was indented at the current level yet,
		// so share the increment rather than indenting twice.
		p.levelIncs[len(p.levelIncs)-1].inc = false
		inc.borrowed = true
	}
	p.levelIncs = append(p.levelIncs, inc)
}

func (p *Printer) decLevel() {
	n := len(p.levelIncs)
	inc := p.levelIncs[n-1]
	p.levelIncs = p.levelIncs[:n-1]
	if !inc.inc {
		return
	}
	if inc.borrowed && p.lastLevel < p.level {
		// No line was indented with the borrowed increment,
		// as in "foo=$(bar) \", so give it back.
		p.levelIncs[n-2].inc = true
		return
	}
	p.level--
}

// dedentUnused drops the current section's increment of level if no line
// was indented with it. Tokens such as "do", "esac", or ")" call it before
// starting a new line, so that they line up with their compound command,
// as with "esac" in "foo=$(case bar in baz) ;;\nesac)".
func (p *Printer) dedentUnused() {
	if p.lastLevel < p.level {
		p.levelIncs[len(p.levelIncs)-1].inc = false
		p.level--
	}
}

func (p *Printer) indent() {
	if p.minify {
		return
	}
	p.lastLevel = p.level
	switch {
	case p.indentSpaces > 0:
		// A negative offset is not meant to go below zero; guard the conversion.
		p.spaces(uint(max(0, int(p.indentSpaces*p.level)+p.alignOffset)))
	case p.level > 0:
		p.w.WriteByte(tabwriter.Escape)
		for range p.level {
			p.w.WriteByte('\t')
		}
		p.w.WriteByte(tabwriter.Escape)
	}
}

// newline prints one newline and advances p.line to pos.Line(),
// then indents the new line.
func (p *Printer) newline(pos Pos) {
	p.breakLine(pos, false)
}

// breakLine prints one newline, or two to preserve an empty line if keepEmpty,
// and advances p.line to pos.Line(), then indents the new line.
func (p *Printer) breakLine(pos Pos, keepEmpty bool) {
	if len(p.pendingHdocs) > 0 && pos.Line() > p.line {
		// Any escaped newlines before pos are not part of the heredoc body.
		if start := hdocStart(p.pendingHdocs[0]); start.After(pos) {
			p.advanceLine(start.Line() - 1)
		}
	}
	p.flushHeredocs()
	p.flushComments()
	p.lineBreak()
	p.wantSpace = spaceWritten
	p.wantNewline, p.mustNewline = false, false
	if keepEmpty && pos.Line() > p.line+1 && !p.minify && !p.singleLine {
		p.w.WriteByte('\n') // preserve single empty lines
	}
	p.advanceLine(pos.Line())
	p.indent()
}

// lineBreak ends the current line, with a formfeed when the indentation
// changes so that the tabwriter only aligns trailing comments at the same
// level. Lines which never carry a comment, like blank lines, write a newline
// directly. Minified output has no comments to align, and does not track
// the indentation level.
func (p *Printer) lineBreak() {
	if !p.minify && p.level != p.lastLevel {
		p.w.WriteByte('\f')
	} else {
		p.w.WriteByte('\n')
	}
}

func (p *Printer) advanceLine(line uint) {
	p.line = max(p.line, line)
}

// hdocStart returns where a heredoc's body starts, which is its closing word
// if the body is empty, or an invalid position if it lacks that too.
func hdocStart(r *Redirect) Pos {
	if r.Hdoc != nil {
		return r.Hdoc.Pos()
	}
	return r.ClosePos
}

// pendingHdocBefore reports whether a pending heredoc body starts before pos.
func (p *Printer) pendingHdocBefore(pos Pos) bool {
	return slices.ContainsFunc(p.pendingHdocs, func(r *Redirect) bool {
		start := hdocStart(r)
		return start.IsValid() && pos.After(start)
	})
}

func (p *Printer) flushHeredocs() {
	if len(p.pendingHdocs) == 0 {
		return
	}
	hdocs := p.pendingHdocs
	// Don't reuse the backing array, as the bodies may hold more heredocs.
	p.pendingHdocs = nil
	coms := p.pendingComments
	p.pendingComments = nil
	if len(coms) > 0 {
		c := coms[0]
		if c.Pos().Line() == p.line {
			p.pendingComments = append(p.pendingComments, c)
			p.flushComments()
			coms = coms[1:]
		}
	}

	// Reuse the last indentation level, as
	// indentation levels are usually changed before
	// newlines are printed along with their
	// subsequent indentation characters.
	newLevel := p.level
	p.level = p.lastLevel

	for _, r := range hdocs {
		p.line++
		// The body's first line may carry a comment, as in "$({ # c",
		// so end the column block as with an indentation change.
		p.w.WriteByte('\f')
		p.wantSpace = spaceWritten
		p.wantNewline, p.mustNewline = false, false
		if r.Op == DashHdoc && p.indentSpaces == 0 && !p.minify {
			if r.Hdoc != nil {
				extra := extraIndenter{
					bufWriter:   p.w,
					baseIndent:  int(p.level + 1),
					firstIndent: -1,
				}
				tabsPrinter := &Printer{
					w:              &extra,
					printerOptions: p.printerOptions,
					printerState:   printerState{line: r.Hdoc.Pos().Line()},
				}
				tabsPrinter.hdocBody(r)
			}
			p.indent()
			p.unquotedWord(r.Word)
		} else {
			w := p.w
			if e, ok := p.w.(*extraIndenter); ok {
				// We are a nested printer inside a '<<-' heredoc
				// body, and this heredoc has no dashes: its body and
				// delimiter must not gain any indentation, so print
				// them directly to the writer behind the indenters,
				// just like a top-level heredoc without dashes.
				p.w = e.sink()
			}
			if r.Hdoc != nil {
				p.hdocBody(r)
			}
			if r.Op == DashHdoc && !p.minify && r.ClosePos.IsValid() {
				// Keep the closing line's leading tabs, like the body's.
				// The column is zero if it overflowed.
				p.writeLit(strings.Repeat("\t", max(0, int(r.ClosePos.Col())-1)))
			}
			p.unquotedWord(r.Word)
			p.w = w
		}
		// Overwrite p.line, since printing r.Word again can set
		// p.line to the beginning of the heredoc again.
		if r.ClosePos.IsValid() {
			p.advanceLine(r.ClosePos.Line())
		} else if r.Hdoc != nil { // ended by EOF or a closing backquote
			p.advanceLine(r.Hdoc.End().Line())
		}
	}
	p.level = newLevel
	p.pendingComments = coms
	p.mustNewline = true
}

// holdPending calls f to print a substitution closed at right, holding back
// the pending heredocs as its newlines cannot start their bodies, as in
// `cat <<EOF | tee $(a; b)`, and the pending comments which come after it.
func (p *Printer) holdPending(right Pos, f func()) {
	outer, outerSubst := p.pendingHdocs, p.inSubst
	p.pendingHdocs, p.inSubst = nil, true
	var after []Comment
	p.pendingComments, after = splitComments(p.pendingComments, right)
	f()
	p.pendingComments = append(p.pendingComments, after...)
	p.pendingHdocs, p.inSubst = append(outer, p.pendingHdocs...), outerSubst
}

// hasUnclosedHdoc reports whether s has a heredoc without its closing word.
func hasUnclosedHdoc(s *Stmt) bool {
	for node := range Preorder(s) {
		if r, ok := node.(*Redirect); ok && (r.Op == Hdoc || r.Op == DashHdoc) && !r.ClosePos.IsValid() {
			return true
		}
	}
	return false
}

// hdocsEndBefore reports whether s is a simple command or pipeline, such as
// `$(cat <<EOF`, whose heredocs directly follow the first operator's line
// and end right before closing. Lines the printer adds to that line, such as
// within `cat <<EOF | tee $(a; b)`, or before the operator move the body alike.
func hdocsEndBefore(s *Stmt, closing Pos) bool {
	var first *Redirect
	var end uint // line of the last closing word
	var words []*Word
	var visit func(s *Stmt) bool
	visit = func(s *Stmt) bool {
		switch cmd := s.Cmd.(type) {
		case *BinaryCmd:
			return visit(cmd.X) && visit(cmd.Y)
		case nil, *CallExpr:
		default:
			return false // may be printed across multiple lines
		}
		Walk(s, func(node Node) bool {
			switch node := node.(type) {
			case *Word:
				words = append(words, node)
				return false
			case *Redirect:
				words = append(words, node.Word)
				if node.Op == Hdoc || node.Op == DashHdoc {
					if first == nil {
						first = node
					}
					end = max(end, node.ClosePos.Line())
				}
				return false // skip the heredoc body
			}
			return true
		})
		return true
	}
	if !visit(s) || first == nil {
		return false
	}
	body := hdocStart(first)
	// Bash starts the body right after the operator's line, so any line
	// break before it must be within a word, such as a substitution,
	// rather than an escaped newline which the printer may move.
	line := first.OpPos.Line()
	for _, w := range words {
		if w.Pos().After(first.OpPos) && body.After(w.Pos()) {
			line += w.End().Line() - w.Pos().Line()
		}
	}
	// Any token between the last heredoc and the closing token would also
	// move the body down.
	return line+1 == body.Line() && end+1 == closing.Line()
}

// hdocBody prints a heredoc's body, ending it with a newline if it lacks one,
// as the parser ends a heredoc at EOF or a closing backquote.
func (p *Printer) hdocBody(r *Redirect) {
	parts := r.Hdoc.Parts
	lit, isLit := parts[0].(*Lit)
	if _, quoted := unquotedWordBytes(r.Word); quoted && isLit && len(parts) == 1 {
		// Backslashes are literal here, so print the body as-is,
		// as [Printer.wordPart] would escape a trailing backslash.
		p.writeLit(lit.Value)
	} else {
		p.wordParts(parts, true)
	}
	if hdocNeedsNewline(r) {
		p.w.WriteByte('\n')
		p.line++
	}
}

// hdocNeedsNewline reports whether a heredoc's body was cut short
// in the middle of a line, by EOF or by a closing backquote.
// Keep in sync with the copy in the interp package.
func hdocNeedsNewline(r *Redirect) bool {
	if r.Hdoc == nil || r.ClosePos.IsValid() {
		return false
	}
	lit, ok := r.Hdoc.Parts[len(r.Hdoc.Parts)-1].(*Lit)
	return !ok || !strings.HasSuffix(lit.Value, "\n")
}

// newline prints between zero and two newlines.
// If any newlines are printed, it advances p.line to pos.Line().
func (p *Printer) newlines(pos Pos) {
	if p.firstLine && len(p.pendingComments) == 0 {
		p.firstLine = false
		return // no empty lines at the top
	}
	if p.wantsNewline(pos, false) {
		p.breakLine(pos, true)
	}
}

// rightParenNewline reports whether [Printer.rightParen] starts a new line.
func (p *Printer) rightParenNewline(pos Pos) bool {
	return (len(p.pendingHdocs) > 0 || !p.minify) && p.wantsNewline(pos, false)
}

func (p *Printer) rightParen(pos Pos) {
	if p.rightParenNewline(pos) {
		p.dedentUnused()
		p.newlines(pos)
	} else {
		// The newline wanted after the last nested statement
		// is not wanted after the parenthesis.
		p.wantNewline = false
	}
	p.w.WriteByte(')')
	p.wantSpace = spaceRequired
	p.wroteSemi = false
}

// closingParen prints a closing parenthesis at closePos, separating it from a
// preceding closing parenthesis on the same line to mirror the `( (` spacing
// that startsWithLparen adds to the matching opening parenthesis.
func (p *Printer) closingParen(stmts []*Stmt, closePos Pos) {
	p.wantSpace = spaceNotRequired
	if !p.rightParenNewline(closePos) {
		p.semiAfterLoneKeyword(stmts)
		if len(stmts) == 1 && endsWithRparen(stmts[0]) {
			p.wantSpace = spaceRequired
		}
	}
	p.spacePad(closePos)
	p.rightParen(closePos)
}

// semiAfterLoneKeyword writes a semicolon if stmts ends with a lone `!` or
// `time` without one, as Bash only accepts those before a newline, `;`, or `&`.
// The caller writes a closing token on the same line next.
func (p *Printer) semiAfterLoneKeyword(stmts []*Stmt) {
	if len(stmts) > 0 && !p.wroteSemi && endsWithLoneKeyword(stmts[len(stmts)-1]) {
		p.w.WriteByte(';')
		p.wroteSemi = true
	}
}

func (p *Printer) semiRsrv(s string, pos Pos) {
	if p.wantsNewline(pos, false) {
		p.dedentUnused()
		p.newlines(pos)
	} else {
		if !p.wroteSemi {
			p.w.WriteByte(';')
		}
		if !p.minify {
			p.spacePad(pos)
		}
	}
	p.w.WriteString(s)
	p.wantSpace = spaceRequired
	p.wroteSemi = false
}

func (p *Printer) flushComments() {
	if len(p.pendingComments) > 0 {
		// Flush any pending heredocs first. Otherwise, the comments would
		// become part of a heredoc body. flushHeredocs may print and consume
		// an inline comment, so range over pendingComments only after flushing,
		// not over a stale copy that would reprint it after the heredoc.
		p.flushHeredocs()
	}
	for i, c := range p.pendingComments {
		p.firstLine = false
		// We can't call any of the newline methods, as they call this
		// function and we'd recurse forever.
		cline := c.Hash.Line()
		switch {
		case p.mustNewline, i > 0, cline > p.line && p.line > 0:
			p.lineBreak()
			if cline > p.line+1 && !p.singleLine {
				p.w.WriteByte('\n')
			}
			p.indent()
			p.wantSpace = spaceWritten
			p.spacePad(c.Pos())
		case p.wantSpace == spaceRequired:
			if p.keepPadding {
				p.spacePad(c.Pos())
			} else {
				// A vertical tab ends a tabwriter cell like a tab,
				// without an extraIndenter escaping it as a literal tab.
				p.w.WriteByte('\v')
			}
		case p.wantSpace != spaceWritten:
			p.space()
		}
		// don't go back one line, which may happen in some edge cases
		p.advanceLine(cline)
		p.w.WriteByte('#')
		p.writeLit(strings.TrimRightFunc(c.Text, unicode.IsSpace))
		p.mustNewline = true
	}
	p.pendingComments = nil
}

func (p *Printer) comments(comments ...Comment) {
	if p.minify {
		for _, c := range comments {
			if fileutil.Shebang([]byte("#"+c.Text)) != "" && c.Hash.Col() == 1 && c.Hash.Line() == 1 {
				p.writeLit(strings.TrimRightFunc("#"+c.Text, unicode.IsSpace))
				p.w.WriteString("\n")
			}
		}
		return
	}
	p.pendingComments = append(p.pendingComments, comments...)
}

func (p *Printer) wordParts(wps []WordPart, quoted bool) {
	for i, wp := range wps {
		var next WordPart
		if i+1 < len(wps) {
			next = wps[i+1]
		}
		// Keep escaped newlines separating word parts when quoted.
		// Note that those escaped newlines don't cause indentaiton.
		// When not quoted, we strip them out consistently,
		// because attempting to keep them would prevent indentation.
		// Can't use p.wantsNewline here, since this is only about
		// escaped newlines.
		for quoted && !p.singleLine && wp.Pos().Line() > p.line {
			p.w.WriteString("\\\n")
			p.line++
		}
		if !quoted {
			p.advanceLine(wp.Pos().Line())
		}
		p.wordPart(wp, next)
		p.advanceLine(wp.End().Line())
	}
}

func (p *Printer) wordPart(wp, next WordPart) {
	switch wp := wp.(type) {
	case *Lit:
		value := wp.Value
		// Backquotes are printed as `$(`, which would turn a literal dollar
		// right before them into the `$$` parameter; escape it.
		if cs, ok := next.(*CmdSubst); ok && !inlineComment(cs) {
			value = escapeLastDollar(value)
		}
		p.writeLit(value)
		// An odd number of trailing backslashes would escape whatever
		// follows, such as the newline ending a file; escape the last
		// backslash to keep the literal value intact. Parsed source can
		// only hit this case via a lone backslash at the end of a file.
		if n := len(wp.Value) - len(strings.TrimRight(wp.Value, `\`)); n%2 == 1 {
			p.w.WriteByte('\\')
		}
	case *SglQuoted:
		if wp.Dollar {
			p.w.WriteByte('$')
		}
		p.w.WriteByte('\'')
		p.writeLit(wp.Value)
		p.w.WriteByte('\'')
	case *DblQuoted:
		p.dblQuoted(wp)
	case *CmdSubst:
		p.advanceLine(wp.Pos().Line())
		p.holdPending(wp.Right, func() { p.cmdSubst(wp) })
	case *ParamExp:
		litCont := ";"
		if nextLit, ok := next.(*Lit); ok && nextLit.Value != "" {
			litCont = nextLit.Value[:1]
		}
		if p.minify && !p.keepParamBraces && !wp.Short && wp.simple() {
			name := wp.Param.Value
			switch {
			case len(name) > 1 && !ValidName(name): // ${10}
			case numberLiteral(name) && asciiDigit(litCont[0]): // ${1}0, which zsh would read as $10
			case name == "#" && paramNameStartRune(litCont[0]): // ${#}x, which zsh would read as ${#x}
			case ValidName(name + litCont): // ${var}cont
			default:
				x2 := *wp
				x2.Short = true
				p.paramExp(&x2)
				return
			}
		}
		p.paramExp(wp)
	case *ArithmExp:
		p.w.WriteString("$((")
		if wp.Unsigned {
			p.w.WriteByte('#')
			p.arithmSpace(wp.X)
		}
		p.arithmExpr(wp.X, false)
		p.w.WriteString("))")
	case *ExtGlob:
		p.w.WriteString(wp.Op.String())
		p.writeLit(wp.Pattern.Value)
		p.w.WriteByte(')')
	case *BraceExp:
		sep := ","
		if wp.Sequence {
			sep = ".."
		}
		p.w.WriteByte('{')
		for i, elem := range wp.Elems {
			if i > 0 {
				p.w.WriteString(sep)
			}
			p.wordParts(elem.Parts, false)
		}
		p.w.WriteByte('}')
	case *ProcSubst:
		p.w.WriteString(wp.Op.String())
		p.wantSpace = spaceNotRequired
		p.holdPending(wp.Rparen, func() {
			p.nestedStmts(wp.Stmts, wp.Last, wp.Rparen)
			if !p.rightParenNewline(wp.Rparen) {
				p.semiAfterLoneKeyword(wp.Stmts)
			}
			p.rightParen(wp.Rparen)
		})
	}
}

// escapeLastDollar escapes the dollar ending a literal, if it isn't already.
func escapeLastDollar(s string) string {
	before, ok := strings.CutSuffix(s, "$")
	if n := len(before) - len(strings.TrimRight(before, `\`)); ok && n%2 == 0 {
		return before + `\$`
	}
	return s
}

func (p *Printer) dblQuoted(dq *DblQuoted) {
	if dq.Dollar {
		p.w.WriteByte('$')
	}
	p.w.WriteByte('"')
	p.wordParts(dq.Parts, true)
	// Add any trailing escaped newlines.
	for p.line < dq.Right.Line() {
		p.w.WriteString("\\\n")
		p.line++
	}
	p.w.WriteByte('"')
}

func (p *Printer) wroteIndex(index ArithmExpr) bool {
	if index == nil {
		return false
	}
	p.w.WriteByte('[')
	saved := p.escapeArithmNewlines
	p.escapeArithmNewlines = true
	// Spaces around a comma would split an assignment word like a[1,3]=x,
	// so keep Bash and mksh commas compact. Zsh subscripts are words,
	// printed as they were written.
	switch index := index.(type) {
	case *Word:
		p.nestedWord(index)
	case *FlagsArithm:
		p.w.WriteByte('(')
		p.writeLit(index.Flags.Value)
		p.w.WriteByte(')')
		if w, ok := index.X.(*Word); ok {
			p.nestedWord(w)
		} else if index.X != nil {
			p.arithmExpr(index.X, false)
		}
	default:
		binary, ok := index.(*BinaryArithm)
		compact := p.letArithm || (ok && binary.Op == Comma)
		p.arithmExpr(index, compact)
	}
	p.escapeArithmNewlines = saved
	p.w.WriteByte(']')
	return true
}

// nestedWord prints a word within a parameter expansion,
// such as the one in `${a:-b}` or a zsh subscript, like a double-quoted string.
// Escaped newlines are kept as they are, as any spaces or indentation
// added around them would become part of the word.
func (p *Printer) nestedWord(w *Word) {
	p.wordParts(w.Parts, true)
	p.wantSpace = spaceRequired
}

func (p *Printer) paramExp(pe *ParamExp) {
	if pe.nakedIndex() { // arr[x]
		p.writeLit(pe.Param.Value)
		p.wroteIndex(pe.Index)
		return
	}
	p.w.WriteByte('$')
	if !pe.Short {
		p.w.WriteByte('{')
	}
	if pe.Flags != nil {
		p.w.WriteByte('(')
		p.writeLit(pe.Flags.Value)
		p.w.WriteByte(')')
	}
	for _, pre := range [...]struct {
		c     byte
		state OptState
	}{
		{'=', pe.Split},
		{'~', pe.GlobSubst},
		{'^', pe.RcExpand},
	} {
		if pre.state == OptUnset {
			continue
		}
		p.w.WriteByte(pre.c)
		if pre.state == OptOff {
			p.w.WriteByte(pre.c)
		}
	}
	// Zsh only reads prefixes like ${=#a} in this order.
	switch {
	case pe.Length:
		p.w.WriteByte('#')
	case pe.Width:
		p.w.WriteByte('%')
	case pe.IsSet:
		p.w.WriteByte('+')
	case pe.Excl:
		p.w.WriteByte('!')
	}
	switch {
	case pe.Param != nil:
		p.writeLit(pe.Param.Value)
	case pe.NestedParam != nil:
		// Note that Zsh supports ${${nested}} but not ${$nested},
		// so we need to avoid that simplification here.
		saved := p.keepParamBraces
		p.keepParamBraces = true
		p.wordPart(pe.NestedParam, nil)
		p.keepParamBraces = saved
	}
	p.wroteIndex(pe.Index)
	for _, sub := range pe.Subscripts {
		p.wroteIndex(sub)
	}
	switch {
	case len(pe.Modifiers) > 0:
		for _, lit := range pe.Modifiers {
			p.w.WriteByte(':')
			p.writeLit(lit.Value)
		}
	case pe.Slice != nil:
		saved := p.escapeArithmNewlines
		p.escapeArithmNewlines = true
		p.w.WriteByte(':')
		if b := arithmFirstByte(pe.Slice.Offset); b == '+' || b == '-' {
			p.space() // "${a: -1}" must not become "${a:-1}"
		}
		p.arithmExpr(pe.Slice.Offset, true)
		if pe.Slice.Length != nil {
			p.w.WriteByte(':')
			p.arithmExpr(pe.Slice.Length, true)
		}
		p.escapeArithmNewlines = saved
	case pe.Repl != nil:
		if pe.Repl.All {
			p.w.WriteByte('/')
		}
		p.w.WriteByte('/')
		if pe.Repl.Orig != nil {
			p.nestedWord(pe.Repl.Orig)
		}
		// Another slash in ${a/} or ${a//} would add to the operator or the pattern.
		if pe.Repl.Orig != nil || pe.Repl.With != nil {
			p.w.WriteByte('/')
		}
		if pe.Repl.With != nil {
			p.nestedWord(pe.Repl.With)
		}
	case pe.Names != 0:
		p.writeLit(pe.Names.String())
	case pe.Exp != nil:
		p.w.WriteString(pe.Exp.Op.String())
		if pe.Exp.Word != nil {
			p.nestedWord(pe.Exp.Word)
		}
	}
	if !pe.Short {
		p.w.WriteByte('}')
	}
}

// inlineComment reports whether cs is a `# inline comment`,
// which we print as it is, keeping its backquotes.
func inlineComment(cs *CmdSubst) bool {
	return cs.Backquotes && len(cs.Stmts) == 0 && len(cs.Last) == 1 &&
		cs.Left.Line() == cs.Right.Line()
}

func (p *Printer) cmdSubst(cs *CmdSubst) {
	switch {
	case cs.TempFile, cs.ReplyVar:
		if cs.TempFile {
			p.w.WriteString("${")
			p.wantSpace = spaceRequired
		} else {
			p.w.WriteString("${|")
		}
		p.nestedStmts(cs.Stmts, cs.Last, cs.Right)
		p.wantSpace = spaceNotRequired
		if len(cs.Stmts) == 0 && !p.wantsNewline(cs.Right, false) {
			// Bash and mksh reject `${;}`.
			p.space()
			p.wroteSemi = true
		}
		p.semiRsrv("}", cs.Right)
	case inlineComment(cs):
		p.w.WriteString("`#")
		p.writeLit(cs.Last[0].Text)
		p.w.WriteString("`")
	default:
		p.w.WriteString("$(")
		if len(cs.Stmts) > 0 && startsWithLparen(cs.Stmts[0]) {
			p.wantSpace = spaceRequired
		} else {
			p.wantSpace = spaceNotRequired
		}
		if cs.Backquotes && len(cs.Stmts) > 0 && hasUnclosedHdoc(cs.Stmts[len(cs.Stmts)-1]) {
			// Force a newline if the closing backquote ended a heredoc,
			// as the heredoc's closing line will be printed before it:
			//     `cat <<EOF
			//     body`
			p.wantNewline = true
		}
		if p.singleLineIFSPair(cs.Stmts, cs.Last, cs.Right) {
			p.incLevel()
			p.stmtList(cs.Stmts, cs.Last)
			p.flushComments()
			p.decLevel()
			p.wantNewline = false
		} else {
			p.nestedStmts(cs.Stmts, cs.Last, cs.Right)
		}
		p.closingParen(cs.Stmts, cs.Right)
	}
}

// inKeyword prints the "in" of a for or case clause.
// Comments before it must end their line.
func (p *Printer) inKeyword(pos Pos, coms *[]Comment) {
	p.heldBreak(pos, coms)
	p.spacedString("in", Pos{})
	p.advanceLine(pos.Line())
}

func (p *Printer) loop(loop Loop) {
	coms, after := p.holdComments(loop.Pos(), loop.End())
	switch loop := loop.(type) {
	case *WordIter:
		if loop.Name != nil {
			p.writeLit(loop.Name.Value)
		} else {
			for i, name := range loop.Names {
				if i > 0 {
					p.space()
					p.bslashNewlIfWanted(name.Pos())
				}
				p.writeLit(name.Value)
			}
		}
		p.wantSpace = spaceRequired // a comment may follow
		switch {
		case loop.Lparen.IsValid():
			p.spacedString("(", Pos{})
			p.wantSpace = spaceNotRequired
			p.incLevel()
			for _, w := range loop.Items {
				// Like in arrays, newlines between the words need no escaping.
				p.heldSeparate(w.Pos(), &coms)
				p.word(w)
			}
			p.closingComments(coms)
			p.decLevel()
			if len(loop.Items) == 0 && !p.rightParenNewline(loop.Rparen) {
				p.space() // `()` would be an anonymous function
			}
			p.rightParen(loop.Rparen)
		case loop.InPos.IsValid():
			p.inKeyword(loop.InPos, &coms)
			p.wordJoin(loop.Items)
		}
	case *CStyleLoop:
		p.w.WriteString("((")
		if loop.Init == nil {
			p.space()
		}
		p.arithmExpr(loop.Init, false)
		p.w.WriteByte(';')
		p.arithmSpace(loop.Cond)
		p.arithmExpr(loop.Cond, false)
		p.w.WriteByte(';')
		p.arithmSpace(loop.Post)
		p.arithmExpr(loop.Post, false)
		p.w.WriteString("))")
	}
	p.pendingComments = append(p.pendingComments, after...)
}

func (p *Printer) arithmExpr(expr ArithmExpr, compact bool) {
	if p.minify {
		compact = true
	}
	p.arithmExprRecurse(expr, compact)
}

// arithmWantsNewline is like [Printer.wantsNewline] for arithmetic
// expressions, which never start a new line within let.
func (p *Printer) arithmWantsNewline(pos Pos) bool {
	return !p.letArithm && p.wantsNewline(pos, true)
}

// arithmNewl starts a new line within an arithmetic expression.
func (p *Printer) arithmNewl() {
	if p.escapeArithmNewlines {
		p.bslashNewl()
	} else {
		p.w.WriteByte('\n')
		p.indent()
		p.wantSpace = spaceWritten
	}
}

// arithmSpace writes a space before x, unless x starts a plain new line.
func (p *Printer) arithmSpace(x ArithmExpr) {
	if x == nil || p.escapeArithmNewlines || !p.arithmWantsNewline(x.Pos()) {
		p.space()
	}
}

// arithmOp writes an operator before its operand x, separated by a space
// if both signs would merge, such as "- -a" becoming "--a".
func (p *Printer) arithmOp(op string, x ArithmExpr) {
	p.w.WriteString(op)
	last := op[len(op)-1]
	if (last == '+' || last == '-') && arithmFirstByte(x) == last {
		p.arithmSpace(x)
	}
}

// arithmFirstByte returns the first byte of an arithmetic expression's
// leading operator, or zero if it does not start with an operator.
func arithmFirstByte(x ArithmExpr) byte {
	for {
		switch y := x.(type) {
		case *BinaryArithm:
			x = y.X
		case *UnaryArithm:
			if !y.Post {
				return y.Op.String()[0]
			}
			x = y.X
		default:
			return 0
		}
	}
}

// arithmEndsInDollarHash reports whether an arithmetic expression ends with $#,
// which zsh would read as a length if an operator like `*` followed, as in $#*.
func arithmEndsInDollarHash(x ArithmExpr) bool {
	for {
		switch y := x.(type) {
		case *BinaryArithm:
			x = y.Y
		case *UnaryArithm:
			if y.Post {
				return false
			}
			x = y.X
		case *Word:
			pe, ok := y.Parts[len(y.Parts)-1].(*ParamExp)
			return ok && pe.simple() && pe.Param.Value == "#"
		default:
			return false
		}
	}
}

func (p *Printer) arithmExprRecurse(expr ArithmExpr, compact bool) {
	// A binary expression starts with its X operand,
	// whose own call starts any new line.
	if _, ok := expr.(*BinaryArithm); !ok && expr != nil {
		pos := expr.Pos()
		if p.arithmWantsNewline(pos) {
			p.arithmNewl()
		}
		p.advanceLine(pos.Line())
	}
	switch expr := expr.(type) {
	case *Word:
		p.word(expr)
	case *BinaryArithm:
		p.arithmExprRecurse(expr.X, compact)
		if compact {
			op := expr.Op.String()
			if paramNameStartRune(op[0]) && arithmEndsInDollarHash(expr.X) {
				p.space()
			}
			p.arithmOp(op, expr.Y)
			p.arithmExprRecurse(expr.Y, compact)
		} else {
			nextLine := p.binNextLine && expr.Op != Comma &&
				p.arithmWantsNewline(expr.Y.Pos())
			switch {
			case nextLine:
				p.incLevel()
				p.arithmNewl()
				p.advanceLine(expr.Y.Pos().Line())
			case expr.Op != Comma:
				p.space()
			}
			p.w.WriteString(expr.Op.String())
			p.arithmSpace(expr.Y)
			p.arithmExprRecurse(expr.Y, compact)
			if nextLine {
				p.decLevel()
			}
		}
	case *UnaryArithm:
		if expr.Post {
			p.arithmExprRecurse(expr.X, compact)
			p.w.WriteString(expr.Op.String())
		} else {
			p.arithmOp(expr.Op.String(), expr.X)
			if expr.Op == Not && !compact {
				// "!" followed by a word triggers history expansion
				// in interactive shells; a space prevents that.
				p.arithmSpace(expr.X)
			}
			p.arithmExprRecurse(expr.X, compact)
		}
	case *ParenArithm:
		p.w.WriteByte('(')
		p.arithmExprRecurse(expr.X, false)
		p.w.WriteByte(')')
	case *FlagsArithm:
		p.w.WriteByte('(')
		p.writeLit(expr.Flags.Value)
		p.w.WriteByte(')')
		if expr.X != nil {
			p.arithmExprRecurse(expr.X, compact)
		}
	case *CallArithm:
		p.w.WriteString(expr.Name.Value)
		p.w.WriteByte('(')
		for i, arg := range expr.Args {
			if i > 0 {
				p.w.WriteByte(',')
				p.arithmSpace(arg)
			}
			p.arithmExprRecurse(arg, false)
		}
		p.w.WriteByte(')')
	}
	if expr != nil {
		p.advanceLine(expr.End().Line())
	}
}

// testExpr prints a test expression,
// where coms holds the comments inside the test yet to be printed.
func (p *Printer) testExpr(expr TestExpr, coms *[]Comment) {
	// Multi-line test expressions don't need to escape newlines.
	p.heldSeparate(expr.Pos(), coms)
	p.testExprSameLine(expr, coms)
}

// holdComments holds back the pending comments between left and right,
// so that each is printed at the line break after it rather than at the first one,
// which may be inside a command substitution.
// The caller adds the comments after right back once it has printed right.
func (p *Printer) holdComments(left, right Pos) (held, after []Comment) {
	before, held := splitComments(p.pendingComments, left)
	held, after = splitComments(held, right)
	p.pendingComments = before
	return held, after
}

// heldSeparate separates the next item at pos from what was printed so far,
// printing the held back comments in coms, if any, if pos is on a later line.
func (p *Printer) heldSeparate(pos Pos, coms *[]Comment) {
	if pos.Line() > p.line {
		p.heldNewlines(pos, coms)
		p.spacePad(pos)
	} else if p.wantSpace == spaceRequired {
		p.space()
	}
}

// heldNewlines is like [Printer.newlines],
// first printing the held back comments in coms which come before pos.
func (p *Printer) heldNewlines(pos Pos, coms *[]Comment) {
	if coms != nil {
		var before []Comment
		before, *coms = splitComments(*coms, pos)
		p.comments(before...)
	}
	p.newlines(pos)
}

// heldBefore reports whether any of the held back comments in coms come before pos.
func heldBefore(pos Pos, coms *[]Comment) bool {
	return len(*coms) > 0 && pos.After((*coms)[0].Pos())
}

// heldBreak is like [Printer.heldNewlines] if any of the held back comments
// in coms come before pos, reporting whether they did.
func (p *Printer) heldBreak(pos Pos, coms *[]Comment) bool {
	if !heldBefore(pos, coms) {
		return false
	}
	p.heldNewlines(pos, coms)
	return true
}

func (p *Printer) testExprSameLine(expr TestExpr, coms *[]Comment) {
	p.advanceLine(expr.Pos().Line())
	switch expr := expr.(type) {
	case *Word:
		p.word(expr)
	case *BinaryTest:
		p.testExprSameLine(expr.X, coms)
		switch expr.Op {
		case AndTest, OrTest:
			yPos := expr.Y.Pos()
			switch {
			case endsWithLoneWord(expr.X):
				// A comment cannot follow an escaped newline.
				if p.binNextLine && p.wantsNewline(yPos, true) && !heldBefore(yPos, coms) {
					p.bslashNewl()
					p.advanceLine(yPos.Line())
				} else {
					p.space()
				}
			case p.heldBreak(expr.OpPos, coms):
				// Keep a comment before the operator in place.
			case p.binNextLine && p.wantsNewline(yPos, false):
				// No need to escape the newlines here.
				p.heldNewlines(yPos, coms)
			default:
				p.space()
			}
			p.w.WriteString(expr.Op.String())
			p.wantSpace = spaceRequired
			p.testExpr(expr.Y, coms)
		default:
			// Only zsh allows comments around these operators.
			p.heldBreak(expr.OpPos, coms)
			p.spacedString(expr.Op.String(), Pos{})
			p.testOperand(expr.Y, coms)
		}
	case *UnaryTest:
		p.w.WriteString(expr.Op.String())
		p.testOperand(expr.X, coms)
	case *ParenTest:
		p.w.WriteByte('(')
		if startsWithLparen(expr.X) {
			p.wantSpace = spaceRequired
		} else {
			p.wantSpace = spaceNotRequired
		}
		p.testExpr(expr.X, coms)
		// Keep a comment before ")" in place.
		p.heldBreak(expr.Rparen, coms)
		p.w.WriteByte(')')
		p.wantSpace = spaceRequired
	}
	p.advanceLine(expr.End().Line())
}

// testOperand prints the operand after a test operator,
// keeping any comments between the two in place.
func (p *Printer) testOperand(expr TestExpr, coms *[]Comment) {
	p.wantSpace = spaceRequired
	if p.heldBreak(expr.Pos(), coms) {
		p.spacePad(expr.Pos())
	} else {
		p.space()
	}
	p.testExprSameLine(expr, coms)
}

// endsWithLoneWord reports whether x ends with a word without an operator,
// after which Bash and mksh reject an unescaped newline.
func endsWithLoneWord(x TestExpr) bool {
	switch x := x.(type) {
	case *Word:
		return true
	case *BinaryTest:
		return (x.Op == AndTest || x.Op == OrTest) && endsWithLoneWord(x.Y)
	case *UnaryTest:
		return x.Op == TsNot && endsWithLoneWord(x.X)
	}
	return false
}

// splitComments splits coms, sorted by position, at pos.
func splitComments(coms []Comment, pos Pos) (before, after []Comment) {
	i := 0
	for i < len(coms) && pos.After(coms[i].Pos()) {
		i++
	}
	return coms[:i:i], coms[i:]
}

func (p *Printer) word(w *Word) {
	// We disallow unquoted escaped newlines between word parts below.
	// However, we want to allow a leading escaped newline for cases such as:
	//
	//   foo <<< \
	//     "bar baz"
	if !p.singleLine && w.Parts[0].Pos().Line() > p.line {
		p.bslashNewl()
	}
	p.wordParts(w.Parts, false)
	p.wantSpace = spaceRequired
}

// unquotedWord prints a heredoc's closing word,
// which must match how the parser finds the end of its body.
func (p *Printer) unquotedWord(w *Word) {
	stop, _ := unquotedWordBytes(w)
	p.writeLit(string(stop))
}

func (p *Printer) wordJoin(ws []*Word) {
	anyNewline := false
	for _, w := range ws {
		if pos := w.Pos(); pos.Line() > p.line && !p.singleLine {
			if !anyNewline {
				p.incLevel()
				anyNewline = true
			}
			p.bslashNewl()
		}
		p.spacePad(w.Pos())
		p.word(w)
	}
	if anyNewline {
		p.decLevel()
	}
}

func (p *Printer) casePatternJoin(pats []*Word) {
	anyNewline := false
	for i, w := range pats {
		if i > 0 {
			p.spacedToken("|", Pos{})
		}
		if p.wantsNewline(w.Pos(), true) {
			if !anyNewline {
				p.incLevel()
				anyNewline = true
			}
			p.bslashNewl()
		} else {
			p.spacePad(w.Pos())
		}
		p.word(w)
	}
	if anyNewline {
		p.decLevel()
	}
}

func (p *Printer) elemJoin(elems []*ArrayElem, last []Comment) {
	p.incLevel()
	// With spaces, lines starting with an element or a comment are aligned
	// with the first element if it follows the opening parenthesis.
	// KeepPadding keeps the padding from the source instead.
	alignCol := 0
	if p.indentSpaces > 0 && !p.keepPadding && len(elems) > 0 && elems[0].Pos().Line() <= p.line {
		alignCol = p.cols.width()
	}
	outerOffset := p.alignOffset
	// align sets the offset for the next line from the current level,
	// which a nested section such as "$(" in the first element may lower.
	align := func() {
		if alignCol > 0 {
			p.alignOffset = alignCol - int(p.indentSpaces*p.level)
		}
	}
	for _, el := range elems {
		before, left := splitComments(el.Comments, el.Pos())
		p.comments(before...)
		if el.Pos().Line() > p.line {
			align()
		}
		// Multi-line array expressions don't need to escape newlines.
		p.heldSeparate(el.Pos(), nil)
		if p.wroteIndex(el.Index) {
			p.w.WriteByte('=')
		}
		if el.Value != nil {
			// Like in [Printer.assigns], avoid an escaped newline after '='.
			p.advanceLine(el.Value.Pos().Line())
			p.word(el.Value)
		}
		p.comments(left...)
	}
	align()
	p.closingComments(last)
	p.alignOffset = outerOffset
	p.decLevel()
}

// closingComments prints the comments in a multi-line list before its closing token,
// indented like the list's elements.
func (p *Printer) closingComments(coms []Comment) {
	if len(coms) > 0 {
		p.comments(coms...)
		p.flushComments()
	}
}

func (p *Printer) stmt(s *Stmt) {
	p.wroteSemi = false
	if s.Negated {
		p.spacedString("!", s.Pos())
	}
	var startRedirs int
	if s.Cmd != nil {
		startRedirs = p.command(s.Cmd, s.Redirs)
		// Don't skip past a heredoc body which is yet to be printed.
		if end := s.Cmd.End(); !p.pendingHdocBefore(end) {
			p.advanceLine(end.Line())
		}
	}
	p.incLevel()
	for _, r := range s.Redirs[startRedirs:] {
		if p.wantsNewline(r.OpPos, true) {
			p.bslashNewl()
		}
		p.redirect(r)
		if r.Op == Hdoc || r.Op == DashHdoc {
			p.pendingHdocs = append(p.pendingHdocs, r)
		}
	}
	// A terminator on its own line is only useful to end a list of lines,
	// so only keep it there if the statement ended on a continuation line.
	sep := s.Semicolon.Line() > p.line && !p.singleLine && p.lastLevel >= p.level
	if sep || s.Background || s.Coprocess || s.Disown {
		if sep {
			p.bslashNewl()
		} else if !p.minify {
			p.space()
		}
		if s.Background {
			p.w.WriteString("&")
		} else if s.Coprocess {
			p.w.WriteString("|&")
		} else if s.Disown {
			p.w.WriteString("&|")
		} else {
			p.w.WriteString(";")
		}
		p.wroteSemi = true
		p.wantSpace = spaceRequired
	}
	p.advanceLine(s.Semicolon.Line())
	p.decLevel()
}

func (p *Printer) redirect(r *Redirect) {
	// We may already be past the redirect's line, such as when it comes before
	// the command. Go back to print it, as its newlines depend on p.line.
	line := p.line
	p.line = min(line, r.Word.Pos().Line())
	if p.wantSpace == spaceRequired {
		p.spacePad(r.Pos())
	}
	if r.N != nil {
		p.writeLit(r.N.Value)
	}
	p.w.WriteString(r.Op.String())
	// A process substitution always needs a space,
	// as `< <(a)` would otherwise become the heredoc `<<(a)`.
	if _, ok := r.Word.Parts[0].(*ProcSubst); ok ||
		(p.spaceRedirects && r.Op != DplIn && r.Op != DplOut) {
		p.space()
	} else {
		p.wantSpace = spaceRequired
	}
	p.word(r.Word)
	p.advanceLine(line)
}

func (p *Printer) printRedirsUntil(redirs []*Redirect, startRedirs int, pos Pos) int {
	for _, r := range redirs[startRedirs:] {
		if r.Pos().After(pos) || r.Op == Hdoc || r.Op == DashHdoc {
			break
		}
		p.redirect(r)
		startRedirs++
	}
	return startRedirs
}

func (p *Printer) command(cmd Command, redirs []*Redirect) (startRedirs int) {
	p.advanceLine(cmd.Pos().Line())
	p.spacePad(cmd.Pos())
	switch cmd := cmd.(type) {
	case *CallExpr:
		p.assigns(cmd.Assigns)
		if len(cmd.Args) > 0 {
			startRedirs = p.printRedirsUntil(redirs, startRedirs, cmd.Args[0].Pos())
		}
		if len(cmd.Args) <= 1 {
			p.wordJoin(cmd.Args)
			return startRedirs
		}
		p.wordJoin(cmd.Args[:1])
		startRedirs = p.printRedirsUntil(redirs, startRedirs, cmd.Args[1].Pos())
		p.wordJoin(cmd.Args[1:])
	case *Block:
		p.w.WriteByte('{')
		// avoid ; in an empty block
		p.wroteSemi = true
		p.wantSpace = spaceRequired
		// Forbid "foo()\n{ bar; }"
		p.wantNewline = p.wantNewline || p.funcNextLine
		p.nestedStmts(cmd.Stmts, cmd.Last, cmd.Rbrace)
		if len(cmd.Stmts) == 0 && p.minify && !p.wantsNewline(cmd.Rbrace, false) {
			// Keep an empty block like `{ }` from becoming the word `{}`.
			p.space()
		}
		p.semiRsrv("}", cmd.Rbrace)
	case *TryClause:
		p.command(cmd.Try, nil)
		p.spacedString("always", cmd.AlwaysPos)
		p.command(cmd.Always, nil)
	case *IfClause:
		p.spacedString("if", cmd.Pos())
		p.ifClause(cmd)
	case *Subshell:
		p.w.WriteByte('(')
		stmts := cmd.Stmts
		p.wantSpace = spaceNotRequired
		if len(stmts) > 0 && startsWithLparen(stmts[0]) {
			// Separate nested parentheses on the same line,
			// to avoid the ambiguity between `((` and `( (`.
			// Breaking the line drops the space.
			p.wantSpace = spaceRequired
			if p.minify &&
				(cmd.Lparen.Line() != stmts[0].Pos().Line() || len(stmts) > 1) {
				p.wantSpace = spaceNotRequired
				p.mustNewline = true
			}
		}
		if p.minify || p.wantSpace != spaceRequired {
			p.spacePad(stmtsPos(cmd.Stmts, cmd.Last))
		}
		p.nestedStmts(cmd.Stmts, cmd.Last, cmd.Rparen)
		if len(stmts) == 0 && !p.rightParenNewline(cmd.Rparen) {
			// Zsh allows empty subshells, but prevent `()`
			// from looking like `() { anon-func; }`.
			p.space()
		}
		p.closingParen(cmd.Stmts, cmd.Rparen)
	case *WhileClause:
		if cmd.Until {
			p.spacedString("until", cmd.Pos())
		} else {
			p.spacedString("while", cmd.Pos())
		}
		start := p.w.lineBreaks()
		p.nestedStmts(cmd.Cond, cmd.CondLast, Pos{})
		p.doBlock(start, cmd.Short, cmd.DoPos, cmd.Do, cmd.DoLast, cmd.DonePos)
	case *ForClause:
		if cmd.Select {
			p.w.WriteString("select ")
		} else {
			p.w.WriteString("for ")
		}
		start := p.w.lineBreaks()
		p.loop(cmd.Loop)
		p.doBlock(start, cmd.Short, cmd.DoPos, cmd.Do, cmd.DoLast, cmd.DonePos)
	case *RepeatClause:
		p.w.WriteString("repeat ")
		start := p.w.lineBreaks()
		p.word(cmd.Count)
		p.doBlock(start, cmd.Short, cmd.DoPos, cmd.Do, cmd.DoLast, cmd.DonePos)
	case *BinaryCmd:
		// Only binary operands continue a chain which is already indented,
		// so that chains within other operands such as blocks are indented.
		// Every operand gets the flag right before it is printed,
		// so it needs no resetting.
		nested := p.nestedBinary
		_, xBinary := cmd.X.Cmd.(*BinaryCmd)
		_, yBinary := cmd.Y.Cmd.(*BinaryCmd)
		p.nestedBinary = nested && xBinary
		p.stmt(cmd.X)
		coms := cmd.Y.Comments
		var indent bool
		if p.minify || p.singleLine || cmd.Y.Pos().Line() <= p.line {
			p.spacedToken(cmd.Op.String(), cmd.OpPos)
			// If X ended on a continuation line, such as the last operand
			// of a split chain, indent Y as if it followed a line break.
			indent = p.lastLevel > p.level
			if indent {
				p.incLevel()
			}
		} else {
			indent = !nested
			if indent {
				p.incLevel()
			}
			// Only the comments before cmd.Y go on the lines before it;
			// any inside it, such as in a multi-line test, are printed with it.
			var lead []Comment
			lead, coms = splitComments(coms, cmd.Y.Pos())
			// The operator cannot follow a heredoc body, so leave it before one.
			if p.binNextLine && !p.pendingHdocBefore(cmd.Y.Pos()) {
				p.bslashNewl()
				p.spacedToken(cmd.Op.String(), cmd.OpPos)
				if len(lead) > 0 {
					p.newline(cmd.Y.Pos())
					p.comments(lead...)
					p.newline(Pos{})
				}
			} else {
				p.spacedToken(cmd.Op.String(), cmd.OpPos)
				if len(lead) > 0 {
					p.advanceLine(cmd.OpPos.Line())
					p.comments(lead...)
				}
				p.newline(cmd.Y.Pos())
			}
		}
		p.advanceLine(cmd.Y.Pos().Line())
		p.comments(coms...)
		p.nestedBinary = (nested || indent) && yBinary
		p.stmt(cmd.Y)
		if indent {
			p.decLevel()
		}
	case *FuncDecl:
		if cmd.RsrvWord {
			p.spacedString("function", Pos{})
		}
		if cmd.Name != nil {
			p.spacedString(cmd.Name.Value, Pos{})
		} else {
			for _, name := range cmd.Names {
				p.spacedString(name.Value, Pos{})
			}
		}
		block, _ := cmd.Body.Cmd.(*Block)
		// Without parentheses, only a block can follow the name on the same line,
		// as any other body would be read as more names or as the parentheses.
		needParens := (block == nil || cmd.Body.Negated) && !p.funcNextLine
		if !cmd.RsrvWord || cmd.Parens || needParens {
			p.w.WriteString("()")
			p.wantSpace = spaceNotRequired
		}
		// BlockNextLine only affects braces, not other bodies like subshells.
		braceNextLine := block != nil && p.blockNewline(block.Stmts, block.Last, block.Rbrace)
		if p.funcNextLine || braceNextLine {
			p.dedentUnused()
			p.newline(Pos{})
			if braceNextLine {
				// Forbid "foo()\n{ bar; }"; the Block case
				// below only does so for funcNextLine.
				p.wantNewline = true
			}
		} else if !p.minify {
			p.space()
		}
		p.advanceLine(cmd.Body.Pos().Line())
		p.nestedStmt(cmd.Body)
		p.wordJoin(cmd.Args)
	case *CaseClause:
		p.w.WriteString("case ")
		coms, after := p.holdComments(cmd.Case, cmd.In)
		p.word(cmd.Word)
		p.inKeyword(cmd.In, &coms)
		p.pendingComments = append(p.pendingComments, after...)
		if p.swtCaseIndent {
			p.incLevel()
		}
		if len(cmd.Items) == 0 {
			// Apparently "case x in; esac" is invalid shell.
			p.mustNewline = true
		}
		// Keep the optional opening parens only if all items use them,
		// and drop them when minifying.
		keepLparens := !p.minify && !slices.ContainsFunc(cmd.Items, func(ci *CaseItem) bool {
			return !ci.Lparen.IsValid()
		})
		for i, ci := range cmd.Items {
			before, last := splitComments(ci.Comments, ci.Pos())
			p.comments(before...)
			// A literal 'esac' pattern is only valid with a preceding left paren.
			lparen := keepLparens || ci.Patterns[0].Lit() == "esac"
			// Lay out the item from the "(" only if we print it.
			pos := ci.Patterns[0].Pos()
			if lparen {
				pos = ci.Pos()
			}
			p.newlines(pos)
			p.spacePad(pos)
			if lparen {
				p.w.WriteByte('(')
			}
			p.casePatternJoin(ci.Patterns)
			p.w.WriteByte(')')
			// zsh reads "(esac)foo" as a single pattern.
			if p.minify && !lparen {
				p.wantSpace = spaceNotRequired
			}

			p.nestedStmts(ci.Stmts, ci.Last, ci.OpPos)
			p.level++
			if !p.minify || i != len(cmd.Items)-1 {
				if p.wantsNewline(ci.OpPos, false) {
					p.newlines(ci.OpPos)
					p.wantNewline = true
				} else {
					p.semiAfterLoneKeyword(ci.Stmts)
				}
				if p.minify && p.wroteSemi && len(ci.Stmts) > 0 {
					// Keep a semicolon apart from the case operator,
					// as in `foo; ;;`, rather than joining them.
					last := ci.Stmts[len(ci.Stmts)-1]
					if !last.Background && !last.Coprocess && !last.Disown {
						p.space()
					}
				}
				p.spacedToken(ci.Op.String(), ci.OpPos)
				p.advanceLine(ci.OpPos.Line())
				// avoid ; directly after tokens like ;;
				p.wroteSemi = true
			} else if len(ci.Stmts) == 0 {
				// "case x in y);esac" is invalid; print "y)esac".
				if lparen && !p.wantsNewline(cmd.Esac, false) {
					p.space()
				}
				p.wroteSemi = true
			}
			p.comments(last...)
			p.flushComments()
			p.level--
		}
		p.comments(cmd.Last...)
		if p.swtCaseIndent {
			p.flushComments()
			p.decLevel()
		}
		p.semiRsrv("esac", cmd.Esac)
	case *ArithmCmd:
		p.w.WriteString("((")
		if cmd.Unsigned {
			p.w.WriteByte('#')
			p.arithmSpace(cmd.X)
		}
		p.arithmExpr(cmd.X, false)
		p.w.WriteString("))")
		p.wantSpace = spaceRequired
	case *TestClause:
		p.w.WriteString("[[")
		p.wantSpace = spaceRequired
		coms, after := p.holdComments(cmd.Left, cmd.Right)
		p.incLevel()
		p.testExpr(cmd.X, &coms)
		p.decLevel()
		// Comments right before "]]" must end their line.
		p.heldBreak(cmd.Right, &coms)
		p.spacedString("]]", cmd.Right)
		p.pendingComments = append(p.pendingComments, after...)
	case *DeclClause:
		if len(cmd.Assigns) > 0 {
			p.assigns(cmd.Assigns)
			p.bslashNewlIfWanted(cmd.Variant.Pos())
		}
		p.spacedString(cmd.Variant.Value, cmd.Variant.Pos())
		p.assigns(cmd.Args)
	case *TimeClause:
		p.spacedString("time", cmd.Pos())
		if cmd.PosixFormat {
			p.spacedString("-p", cmd.Pos())
		}
		if cmd.DashDash.IsValid() {
			p.spacedString("--", cmd.DashDash)
		}
		if cmd.Stmt != nil {
			p.nestedStmt(cmd.Stmt)
		}
	case *CoprocClause:
		p.spacedString("coproc", cmd.Pos())
		if cmd.Name != nil {
			p.space()
			p.word(cmd.Name)
		}
		p.space()
		p.nestedStmt(cmd.Stmt)
	case *LetClause:
		p.spacedString("let", cmd.Pos())
		saved := p.letArithm
		p.letArithm = true
		for _, n := range cmd.Exprs {
			p.space()
			p.arithmExpr(n, true)
		}
		p.letArithm = saved
	case *TestDecl:
		p.spacedString("@test", cmd.Pos())
		p.space()
		p.word(cmd.Description)
		p.space()
		p.nestedStmt(cmd.Body)
	default:
		panic(fmt.Sprintf("syntax.Printer: unexpected node type %T", cmd))
	}
	return startRedirs
}

// nestedStmt prints a statement which a command holds on its own,
// such as a function body, along with its comments,
// as [Printer.stmtList] does for each statement in a list.
func (p *Printer) nestedStmt(s *Stmt) {
	p.comments(s.Comments...)
	p.stmt(s)
}

// ifClause prints an if clause following its "if" or "elif" token.
func (p *Printer) ifClause(ic *IfClause) {
	start := p.w.lineBreaks()
	p.nestedStmts(ic.Cond, ic.CondLast, Pos{})
	thenEnd := ic.FiPos
	el := ic.Else
	if el != nil {
		thenEnd = el.Position
	}
	if p.blockNewline(ic.Then, ic.ThenLast, thenEnd) || p.keepBlockNewline(start, ic.ThenPos) {
		p.wantNewline = true
	}
	p.semiOrNewl("then", ic.ThenPos)
	p.nestedStmts(ic.Then, ic.ThenLast, thenEnd)

	switch {
	case el == nil:
		p.comments(ic.Last...)
	case el.ThenPos.IsValid():
		p.comments(ic.Last...)
		p.semiRsrv("elif", el.Position)
		p.ifClause(el)
		return
	default:
		before, left := splitComments(ic.Last, el.Position)
		p.comments(before...)
		p.semiRsrv("else", el.Position)
		p.comments(left...)
		p.nestedStmts(el.Then, el.ThenLast, ic.FiPos)
		p.comments(el.Last...)
	}
	p.semiRsrv("fi", ic.FiPos)
}

func (p *Printer) stmtList(stmts []*Stmt, last []Comment) {
	sep := p.wantNewline || (len(stmts) > 0 && stmts[0].Pos().Line() > p.line)
	for i, s := range stmts {
		if i > 0 && p.singleLine && !p.wroteSemi {
			// In singleLine mode, ensure we use semicolons between
			// statements.
			p.w.WriteByte(';')
			p.wantSpace = spaceRequired
		}
		pos := s.Pos()
		var midComs, endComs []Comment
		for _, c := range s.Comments {
			// Comments after the end of this command. Note that
			// this includes "<<EOF # comment".
			if c.Pos().After(pos) && (s.Cmd == nil || c.End().After(s.Cmd.End())) {
				endComs = append(endComs, c)
				break
			}
			// Comments between the beginning of the statement and
			// the end of the command.
			if c.Pos().After(pos) {
				midComs = append(midComs, c)
				continue
			}
			// The rest of the comments are before the entire
			// statement.
			p.comments(c)
		}
		if i > 0 && p.staysOnSameLine(stmts[i-1], s, pos) {
			// Write the semicolon ourselves, as no newline will
			// separate the two statements below.
			p.wantNewline = false
			if !p.wroteSemi {
				p.w.WriteByte(';')
				p.wantSpace = spaceRequired
			}
		}
		if p.mustNewline || !p.minify || p.wantSpace == spaceRequired {
			p.newlines(pos)
		}
		p.advanceLine(pos.Line())
		p.comments(midComs...)
		p.stmt(s)
		for _, c := range endComs {
			// A trailing comment may follow escaped newlines.
			p.bslashNewlIfWanted(c.Pos())
			p.advanceLine(c.Pos().Line())
		}
		p.comments(endComs...)
		p.wantNewline = true
	}
	if len(stmts) == 1 && !sep {
		p.wantNewline = false
	}
	p.comments(last...)
}

// staysOnSameLine reports whether a statement which followed another on the
// same line should stay there. We allow this for a few control-flow commands,
// as splitting pairs like `foo; exit $?` or `arg=$1; shift` into two lines
// would break exit guards or lose intent; see issues #564 and #679.
// We also allow `IFS=value; command...` pairs; see issue #1243.
// Note that singleLine mode joins statements earlier in [Printer.stmtList].
func (p *Printer) staysOnSameLine(prev, s *Stmt, pos Pos) bool {
	if p.minify || p.singleLine || p.mustNewline || pos.Line() != p.line {
		return false
	}
	if isIFSPair(prev, s) {
		return true
	}
	call, ok := s.Cmd.(*CallExpr)
	if !ok || len(call.Args) == 0 || len(call.Args[0].Parts) != 1 {
		return false
	}
	lit, ok := call.Args[0].Parts[0].(*Lit)
	if !ok {
		return false
	}
	switch lit.Value {
	case "exit", "return", "shift", "break", "continue":
		return true
	}
	return false
}

// isIFSPair reports whether prev and cur form an `IFS=value; command...` pair.
func isIFSPair(prev, cur *Stmt) bool {
	if prev == nil || prev.Background || prev.Negated || prev.Coprocess || len(prev.Redirs) > 0 {
		return false
	}
	pcall, ok := prev.Cmd.(*CallExpr)
	if !ok || len(pcall.Args) != 0 || len(pcall.Assigns) != 1 {
		return false
	}
	a := pcall.Assigns[0]
	if a.Name == nil || a.Name.Value != "IFS" ||
		a.Index != nil || a.Append || a.Naked || a.Array != nil {
		return false
	}
	call, ok := cur.Cmd.(*CallExpr)
	return ok && len(call.Args) > 0
}

// singleLineIFSPair reports whether stmts is a single-line
// `IFS=value; command...` pair with no comments or heredocs,
// which may stay inline inside a command substitution; see issue #1243.
func (p *Printer) singleLineIFSPair(stmts []*Stmt, last []Comment, closing Pos) bool {
	if p.minify || p.singleLine || p.mustNewline || p.wantNewline ||
		len(stmts) != 2 || len(last) > 0 || len(p.pendingComments) > 0 ||
		len(stmts[0].Comments) > 0 || len(stmts[1].Comments) > 0 ||
		!isIFSPair(stmts[0], stmts[1]) {
		return false
	}
	if stmts[0].Pos().Line() != p.line ||
		stmts[1].Pos().Line() != stmts[0].End().Line() ||
		closing.Line() != stmts[1].End().Line() {
		return false
	}
	for _, r := range stmts[1].Redirs {
		if r.Hdoc != nil {
			return false
		}
	}
	return true
}

// stmtsForceNewline reports whether a list of statements followed by a
// closing token must begin on a new line.
func (p *Printer) stmtsForceNewline(stmts []*Stmt, last []Comment, closing Pos) bool {
	switch {
	case len(stmts) > 1:
		// Force a newline if we find:
		//     { stmt; stmt; }
		return true
	case closing.Line() > p.line && len(stmts) > 0 &&
		stmtsEnd(stmts, last).Line() < closing.Line() &&
		!hdocsEndBefore(stmts[0], closing):
		// Force a newline if we find:
		//     { stmt
		//     }
		// unless only its heredocs separate it from the closing token.
		return true
	case len(p.pendingComments) > 0 && len(stmts) > 0:
		// Force a newline if we find:
		//     for i in a b # stmt
		//     do foo; done
		return true
	case !p.minify && len(stmts) > 0 && len(stmts[0].Comments) > 0 &&
		stmts[0].Comments[0].Pos().Line() < p.line:
		// Force a newline if a comment precedes the opening token
		// which moved up to the current line, as in:
		//     { foo; } always # stmt
		//     { bar; }
		return true
	}
	return false
}

// blockNewline reports whether [BlockNextLine] should place the token opening
// a block, such as "{" or "do", on its own line, which is the case when the
// block's statements are about to be printed across multiple lines.
func (p *Printer) blockNewline(stmts []*Stmt, last []Comment, closing Pos) bool {
	if !p.blockNextLine || p.minify || p.singleLine || len(stmts) == 0 {
		return false
	}
	return p.stmtsForceNewline(stmts, last, closing) ||
		p.wantNewline || stmts[0].Pos().Line() > p.line
}

// keepBlockNewline reports whether a "then" or "do" token on its own line
// should stay there, which we allow when the condition or loop before it
// was printed across multiple lines, having started after start line breaks.
func (p *Printer) keepBlockNewline(start int, pos Pos) bool {
	if p.minify || p.singleLine {
		return false
	}
	return p.w.lineBreaks() > start && pos.Line() > p.line
}

// doBlock prints the body of a loop whose header started after start line breaks,
// as `do` and `done` with the statements nested between them.
func (p *Printer) doBlock(start int, short bool, doPos Pos, do []*Stmt, last []Comment, donePos Pos) {
	// Zsh's forms without `do` must not keep it on its own line,
	// so that they all print alike after a multi-line header.
	if p.blockNewline(do, last, donePos) || p.keepBlockNewline(start, doPos) {
		p.wantNewline = true
	}
	if short && len(do) > 0 {
		// Place the missing `do` right before the body.
		doPos = do[0].Pos()
	}
	p.semiOrNewl("do", doPos)
	p.nestedStmts(do, last, donePos)
	p.semiRsrv("done", donePos)
}

func (p *Printer) nestedStmts(stmts []*Stmt, last []Comment, closing Pos) {
	p.incLevel()
	if p.stmtsForceNewline(stmts, last, closing) {
		p.wantNewline = true
	}
	p.stmtList(stmts, last)
	if closing.IsValid() {
		p.flushComments()
	}
	p.decLevel()
}

func (p *Printer) assigns(assigns []*Assign) {
	p.incLevel()
	for _, a := range assigns {
		if p.wantsNewline(a.Pos(), true) {
			p.bslashNewl()
		} else {
			p.spacePad(a.Pos())
		}
		if a.Name != nil {
			p.writeLit(a.Name.Value)
			p.wroteIndex(a.Index)
			if a.Append {
				p.w.WriteByte('+')
			}
			if !a.Naked {
				p.w.WriteByte('=')
			}
		}
		if a.Value != nil {
			// Ensure we don't use an escaped newline after '=',
			// because that can result in indentation, thus
			// splitting "foo=bar" into "foo= bar".
			p.advanceLine(a.Value.Pos().Line())
			p.word(a.Value)
		} else if a.Array != nil {
			p.wantSpace = spaceNotRequired
			p.w.WriteByte('(')
			p.elemJoin(a.Array.Elems, a.Array.Last)
			p.rightParen(a.Array.Rparen)
		}
		p.wantSpace = spaceRequired
	}
	p.decLevel()
}

type wantSpaceState uint8

const (
	spaceNotRequired wantSpaceState = iota
	spaceRequired                   // we should generally print a space or a newline next
	spaceWritten                    // we have just written a space or newline
)

// extraIndenter ensures that all lines in a '<<-' heredoc body have at least
// baseIndent leading tabs. Those that had more tab indentation than the first
// heredoc line will keep that relative indentation.
type extraIndenter struct {
	bufWriter
	baseIndent int

	firstIndent int // the first line's leading tabs, or negative before it
	curLine     []byte
	escaped     bool // within a tabwriter escape sequence
}

func (e *extraIndenter) WriteByte(b byte) error {
	switch {
	case b == tabwriter.Escape:
		e.escaped = !e.escaped
	case b == '\t' && !e.escaped && len(bytes.TrimLeft(e.curLine, "\t")) > 0:
		// A tab after the leading indentation is literal content.
		e.curLine = append(e.curLine, tabwriter.Escape, '\t', tabwriter.Escape)
		return nil
	}
	e.curLine = append(e.curLine, b)
	// A line ends with a newline, or with an unescaped formfeed
	// from [Printer.lineBreak]; an escaped one is literal content.
	if b != '\n' && (b != '\f' || e.escaped) {
		return nil
	}
	trimmed := bytes.TrimLeft(e.curLine, "\t")
	if len(trimmed) == 1 {
		// no tabs if this is an empty line, i.e. "\n" or "\f"
		e.bufWriter.Write(trimmed)
		e.curLine = e.curLine[:0]
		return nil
	}

	lineIndent := len(e.curLine) - len(trimmed)
	if e.firstIndent < 0 {
		e.firstIndent = lineIndent
	}
	lineIndent = e.baseIndent + max(0, lineIndent-e.firstIndent)
	e.bufWriter.WriteByte(tabwriter.Escape)
	for range lineIndent {
		e.bufWriter.WriteByte('\t')
	}
	e.bufWriter.WriteByte(tabwriter.Escape)
	e.bufWriter.Write(trimmed)
	e.curLine = e.curLine[:0]
	return nil
}

// sink returns the writer that this indenter, and any enclosing indenters
// from outer '<<-' heredocs, ultimately write to. Note that all of them
// only ever write entire lines to it, so as long as the current output ends
// with a newline, writing to the sink directly cannot reorder any bytes.
func (e *extraIndenter) sink() bufWriter {
	if outer, ok := e.bufWriter.(*extraIndenter); ok {
		return outer.sink()
	}
	return e.bufWriter
}

func (e *extraIndenter) WriteString(s string) (int, error) {
	for i := range len(s) {
		e.WriteByte(s[i])
	}
	return len(s), nil
}

func (e *extraIndenter) Write(b []byte) (int, error) {
	for _, c := range b {
		e.WriteByte(c)
	}
	return len(b), nil
}

func startsWithLparen(node Node) bool {
	switch node := node.(type) {
	case *Stmt:
		return startsWithLparen(node.Cmd)
	case *BinaryCmd:
		return startsWithLparen(node.X)
	case *Subshell:
		return true // keep ( (
	case *ArithmCmd:
		return true // keep ( ((
	case *BinaryTest:
		return startsWithLparen(node.X)
	case *ParenTest:
		return true // keep ( ( as mksh rejects (( in a test
	}
	return false
}

// endsWithLoneKeyword reports whether s ends with a `!` or `time` keyword
// which has no command after it.
func endsWithLoneKeyword(s *Stmt) bool {
	for {
		if s = trailingStmt(s); s == nil {
			return false
		}
		switch cmd := s.Cmd.(type) {
		case nil:
			return s.Negated
		case *TimeClause:
			if cmd.Stmt == nil {
				return true
			}
			s = cmd.Stmt
		default:
			return false
		}
	}
}

func endsWithRparen(s *Stmt) bool {
	if s = trailingStmt(s); s == nil {
		return false
	}
	switch s.Cmd.(type) {
	case *Subshell:
		return true // keep ) )
	case *ArithmCmd:
		return true // keep )) )
	}
	return false
}

// trailingStmt returns the last statement of the binary commands in s, or nil
// if anything such as `&` or a redirect follows its command.
func trailingStmt(s *Stmt) *Stmt {
	for {
		if s.Background || s.Coprocess || s.Disown || len(s.Redirs) > 0 {
			return nil
		}
		bc, ok := s.Cmd.(*BinaryCmd)
		if !ok {
			return s
		}
		s = bc.Y
	}
}
