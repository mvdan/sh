// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"bytes"
	"fmt"
	"io"
	"iter"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"
)

// ParserOption is a function which can be passed to NewParser
// to alter its behavior. To apply option to existing Parser
// call it directly, for example KeepComments(true)(parser).
type ParserOption func(*Parser)

// KeepComments makes the parser parse comments and attach them to
// nodes, as opposed to discarding them.
func KeepComments(enabled bool) ParserOption {
	return func(p *Parser) { p.keepComments = enabled }
}

// LangVariant describes a shell language variant to use when tokenizing and
// parsing shell code. The zero value is [LangBash].
//
// This type implements [flag.Value] so that it can be used as a CLI flag.
type LangVariant int

const (
	// LangBash corresponds to the GNU Bash language, as described in its
	// manual at https://www.gnu.org/software/bash/manual/bash.html.
	//
	// We currently follow Bash version 5.2.
	//
	// Its string representation is "bash".
	LangBash LangVariant = 1 << iota

	// LangPOSIX corresponds to the POSIX Shell language, as described at
	// https://pubs.opengroup.org/onlinepubs/9799919799/utilities/V3_chap02.html.
	//
	// We currently follow POSIX.1-2024, also known as Issue 8,
	// which added `$'` quotes and `;&` to case clauses.
	// Some shells such as dash do not support all of its additions yet.
	//
	// The words `[[`, `]]`, `select`, and `function`, which POSIX says may be
	// reserved with unspecified results, are rejected at the start of a command,
	// as they are reserved in the other dialects.
	//
	// Its string representation is "posix" or "sh".
	LangPOSIX

	// LangMirBSDKorn corresponds to the MirBSD Korn Shell, also known as
	// mksh, as described at http://www.mirbsd.org/htman/i386/man1/mksh.htm.
	// Note that it shares some features with Bash, due to the shared
	// ancestry that is ksh.
	//
	// We currently follow mksh version 59.
	//
	// Its string representation is "mksh".
	LangMirBSDKorn

	// LangBats corresponds to the Bash Automated Testing System language,
	// as described at https://github.com/bats-core/bats-core. Note that
	// it's just a small extension of the Bash language.
	//
	// Its string representation is "bats".
	LangBats

	// LangZsh corresponds to the Z shell, as described at https://www.zsh.org/.
	//
	// Note that its support in the syntax package is experimental and
	// incomplete for now. See https://github.com/mvdan/sh/issues/120.
	//
	// We currently follow Zsh version 5.9.
	//
	// Its string representation is "zsh".
	LangZsh

	// langResolvedVariantsCount is the number of variants declared above,
	// that is, langResolvedVariants.count() as a constant.
	langResolvedVariantsCount = iota

	// LangAuto corresponds to automatic language detection,
	// commonly used by end-user applications like shfmt,
	// which can guess a file's language variant given its filename or shebang.
	//
	// At this time, [Variant] does not support LangAuto.
	LangAuto LangVariant = 1 << langResolvedVariantsCount

	// langBashLegacy is what [LangBash] used to be, when it was zero.
	// We still support it for the sake of backwards compatibility.
	langBashLegacy LangVariant = 0

	// langResolvedVariants contains all known variants except [LangAuto],
	// which is meant to resolve to another variant.
	langResolvedVariants = LangBash | LangPOSIX | LangMirBSDKorn | LangBats | LangZsh

	// langBashLike contains Bash plus all variants which are extensions of it.
	langBashLike = LangBash | LangBats
)

// Variant changes the shell language variant that the parser will
// accept.
//
// The passed language variant must be one of the constant values defined in
// this package.
func Variant(l LangVariant) ParserOption {
	switch l {
	case langBashLegacy:
		l = LangBash
	case LangBash, LangPOSIX, LangMirBSDKorn, LangBats, LangZsh:
	case LangAuto:
		panic("LangAuto is not supported by the parser at this time")
	default:
		panic(fmt.Sprintf("unknown shell language variant: %#b", l))
	}
	return func(p *Parser) { p.lang = l }
}

func (l LangVariant) String() string {
	switch l {
	case langBashLegacy, LangBash:
		return "bash"
	case LangPOSIX:
		return "posix"
	case LangMirBSDKorn:
		return "mksh"
	case LangBats:
		return "bats"
	case LangZsh:
		return "zsh"
	case LangAuto:
		return "auto"
	}
	return "unknown shell language variant"
}

func (l *LangVariant) Set(s string) error {
	switch s {
	case "bash":
		*l = LangBash
	case "posix", "sh", "dash":
		*l = LangPOSIX
	case "mksh":
		*l = LangMirBSDKorn
	case "bats":
		*l = LangBats
	case "zsh":
		*l = LangZsh
	case "auto":
		*l = LangAuto
	default:
		return fmt.Errorf("unknown shell language variant: %q", s)
	}
	return nil
}

func (l LangVariant) in(l2 LangVariant) bool {
	return l&l2 == l
}

func (l LangVariant) count() int {
	return bits.OnesCount32(uint32(l))
}

func (l LangVariant) index() int {
	return bits.TrailingZeros32(uint32(l))
}

func (l LangVariant) bits() iter.Seq[LangVariant] {
	return func(yield func(LangVariant) bool) {
		for n := LangVariant(1); n < langResolvedVariants; n <<= 1 {
			if l&n == 0 {
				continue
			}
			if !yield(n) {
				return
			}
		}
	}
}

// StopAt configures the lexer to stop at an arbitrary word, treating it
// as if it were the end of the input. It can contain any characters
// except whitespace, and cannot be over four bytes in size.
//
// This can be useful to embed shell code within another language, as
// one can use a special word to mark the delimiters between the two.
//
// As a word, it will only apply when following whitespace or a
// separating token. For example, StopAt("$$") will act on the inputs
// "foo $$" and "foo;$$", but not on "foo '$$'".
//
// The match is done by prefix, so the example above will also act on
// "foo $$bar".
func StopAt(word string) ParserOption {
	if len(word) > 4 {
		panic("stop word can't be over four bytes in size")
	}
	if strings.ContainsAny(word, " \t\n\r") {
		panic("stop word can't contain whitespace characters")
	}
	return func(p *Parser) { p.stopAt = []byte(word) }
}

// RecoverErrors allows the parser to skip up to a maximum number of
// errors in the given input on a best-effort basis.
// This can be useful to tab-complete an interactive shell prompt,
// or when providing diagnostics on slightly incomplete shell source.
//
// Currently, this only helps with mandatory tokens from the shell grammar
// which are not present in the input. They result in position fields
// or nodes whose position report [Pos.IsRecovered] as true.
//
// For example, given the input
//
//	(foo |
//
// the result will contain two recovered positions; first, the pipe requires
// a statement to follow, and as [Stmt.Pos] reports, the entire node is recovered.
// Second, the subshell needs to be closed, so [Subshell.Rparen] is recovered.
func RecoverErrors(maximum int) ParserOption {
	return func(p *Parser) { p.recoverErrorsMax = maximum }
}

// NewParser allocates a new [Parser] and applies any number of options.
func NewParser(options ...ParserOption) *Parser {
	p := &Parser{
		lang: LangBash,
	}
	for _, opt := range options {
		opt(p)
	}
	return p
}

// Parse reads and parses a shell program with an optional name. It
// returns the parsed program if no issues were encountered. Otherwise,
// an error is returned. Reads from r are buffered.
//
// Parse can be called more than once, but not concurrently. That is, a
// Parser can be reused once it is done working.
func (p *Parser) Parse(r io.Reader, name string) (*File, error) {
	p.reset(r, name)
	p.rune()
	p.next()
	f := &File{Name: name}
	f.Stmts, f.Last = p.stmtList()
	if p.err == nil {
		// EOF immediately after heredoc word so no newline to
		// trigger the parsing error.
		p.doHeredocs()
	}
	return f, p.err
}

// Stmts is a pre-iterators API which now wraps [Parser.StmtsSeq].
//
// Deprecated: use [Parser.StmtsSeq].
func (p *Parser) Stmts(r io.Reader, fn func(*Stmt) bool) error {
	for stmt, err := range p.StmtsSeq(r) {
		if err != nil {
			return err
		}
		if !fn(stmt) {
			break
		}
	}
	return nil
}

// StmtsSeq reads and parses statements one at a time via an iterator.
func (p *Parser) StmtsSeq(r io.Reader) iter.Seq2[*Stmt, error] {
	p.reset(r, "")
	return func(yield func(*Stmt, error) bool) {
		p.rune()
		p.next()
		if !p.stmts(yield) {
			return
		}
		if p.err == nil {
			// EOF immediately after heredoc word so no newline to
			// trigger the parsing error.
			p.doHeredocs()
		}
		if p.err != nil {
			// Yield any final error from the parser.
			yield(nil, p.err)
		}
	}
}

type wrappedReader struct {
	p  *Parser
	rd io.Reader

	// line is the line which the next read continues or starts,
	// and newline is whether the last read ended a line.
	line    int64
	newline bool

	lastLine    int64
	accumulated []*Stmt
	yield       func([]*Stmt, error) bool
	stopped     bool // yield returned false
}

// send calls yield, unless it already returned false.
func (w *wrappedReader) send(stmts []*Stmt, err error) bool {
	w.stopped = w.stopped || !w.yield(stmts, err)
	return !w.stopped
}

func (w *wrappedReader) Read(p []byte) (n int, err error) {
	// If the parser lexes or peeks past the end of a line for the first time,
	// we just finished a line, so we may need to give a callback
	// for the edge cases below not covered by [Parser.Stmts].
	if w.newline && w.line > w.lastLine {
		if w.p.Incomplete() {
			// Incomplete statement; call back to print "> ".
			if !w.send(w.accumulated, w.p.err) {
				return 0, io.EOF
			}
		} else if len(w.accumulated) == 0 {
			// Nothing was parsed; call back to print another "$ ".
			if !w.send(nil, w.p.err) {
				return 0, io.EOF
			}
		}
		w.lastLine = w.line
	}
	n, err = w.rd.Read(p)
	if n > 0 {
		w.line += int64(bytes.Count(p[:n], []byte("\n")))
		w.newline = p[n-1] == '\n'
	}
	return n, err
}

// Interactive is a pre-iterators API which now wraps [Parser.InteractiveSeq].
//
// Deprecated: use [Parser.InteractiveSeq].
func (p *Parser) Interactive(r io.Reader, fn func([]*Stmt) bool) error {
	for stmts, err := range p.InteractiveSeq(r) {
		if err != nil {
			return err
		}
		if !fn(stmts) {
			break
		}
	}
	return nil
}

// InteractiveSeq implements what is necessary to parse statements in an
// interactive shell. The parser will call the given function under two
// circumstances outlined below.
//
// If a line containing any number of statements is parsed, the function will be
// called with said statements.
//
// If a line ending in an incomplete statement is parsed, the function will be
// called with any fully parsed statements, and [Parser.Incomplete] will return true.
//
// Once the input ends without an error, the function is called with any
// statements left, such as on a last line without a newline,
// or with a heredoc ended by EOF.
//
// One can imagine a simple interactive shell implementation as follows:
//
//	fmt.Fprintf(os.Stdout, "$ ")
//	parser.Interactive(os.Stdin, func(stmts []*syntax.Stmt) bool {
//		if parser.Incomplete() {
//			fmt.Fprintf(os.Stdout, "> ")
//			return true
//		}
//		run(stmts)
//		fmt.Fprintf(os.Stdout, "$ ")
//		return true
//	}
//
// If the callback function returns false, parsing is stopped and the function
// is not called again.
func (p *Parser) InteractiveSeq(r io.Reader) iter.Seq2[[]*Stmt, error] {
	return func(yield func([]*Stmt, error) bool) {
		w := wrappedReader{p: p, rd: r, yield: yield, line: 1}
		for stmts, err := range p.StmtsSeq(&w) {
			w.accumulated = append(w.accumulated, stmts)
			if err != nil {
				if !w.send(w.accumulated, err) {
					break
				}
				// If the caller wishes, they can continue in the presence of parse errors.
				// TODO: does this even work? Write tests for it. This only came up
				continue
			}
			// We finished parsing a statement and we're at a newline token,
			// so we finished fully parsing a number of statements. Call
			// back to run the statements and print "$ ".
			if p.tok == _Newl {
				if !w.send(w.accumulated, nil) {
					break
				}
				w.accumulated = w.accumulated[:0]
				// The callback above would already print "$ ", so we
				// don't want the subsequent wrappedReader.Read to cause
				// another "$ " print thinking that nothing was parsed.
				w.lastLine = w.p.line + 1
			}
		}
		// Like Bash, run the statements on a last line without a newline,
		// including any heredoc ended by EOF.
		if p.err == nil && len(w.accumulated) > 0 {
			w.send(w.accumulated, nil)
		}
	}
}

// Words is a pre-iterators API which now wraps [Parser.WordsSeq].
//
// Deprecated: use [Parser.WordsSeq].
func (p *Parser) Words(r io.Reader, fn func(*Word) bool) error {
	for w, err := range p.WordsSeq(r) {
		if err != nil {
			return err
		}
		if !fn(w) {
			break
		}
	}
	return nil
}

// WordsSeq reads and parses a sequence of words alongside any error encountered.
//
// Newlines are skipped, meaning that multi-line input will work fine. If the
// parser encounters a token that isn't a word, such as a semicolon, an error
// will be returned.
//
// Note that the lexer doesn't currently tokenize spaces, so it may need to read
// a non-space byte such as a newline or a letter before finishing the parsing
// of a word. This will be fixed in the future.
func (p *Parser) WordsSeq(r io.Reader) iter.Seq2[*Word, error] {
	p.reset(r, "")
	return func(yield func(*Word, error) bool) {
		p.rune()
		p.next()
		for {
			p.got(_Newl)
			w := p.getWord()
			if w == nil {
				if p.tok != _EOF {
					p.curErr("%#q is not a valid word", p.tok)
				}
				if p.err != nil {
					yield(nil, p.err)
				}
				return
			}
			if !yield(w, nil) {
				return
			}
		}
	}
}

// Document parses a single here-document word. That is, it parses the input as
// if they were lines following a <<EOF redirection.
//
// In practice, this is the same as parsing the input as if it were within
// double quotes, but without having to escape all double quote characters.
// Similarly, the here-document word parsed here cannot be ended by any
// delimiter other than reaching the end of the input.
func (p *Parser) Document(r io.Reader) (*Word, error) {
	p.reset(r, "")
	p.rune()
	p.quote = hdocBody
	// No line can match this stop word, as lines never contain newlines.
	p.hdocStops = [][]byte{[]byte("\n")}
	p.next()
	w := p.getWord()
	return w, p.err
}

// Arithmetic parses a single arithmetic expression. That is, as if the input
// were within the $(( and )) tokens.
func (p *Parser) Arithmetic(r io.Reader) (ArithmExpr, error) {
	p.reset(r, "")
	p.rune()
	p.quote = arithmExpr
	p.next()
	expr := p.arithmExpr(false)
	if p.err == nil && p.tok != _EOF {
		var unexpected any = p.tok
		if p.tok == _LitWord {
			unexpected = p.val
		}
		p.curErr("unexpected %#q after the arithmetic expression", unexpected)
	}
	return expr, p.err
}

// Parser holds the internal state of the parsing mechanism of a
// program.
type Parser struct {
	src io.Reader
	bs  []byte // current chunk of read bytes
	bsp int    // offset within [Parser.bs] for the rune after [Parser.r]
	r   rune   // next rune; [runeEOF] when it went past EOF, or we stopped
	w   int    // width of [Parser.r]

	// Whether [Parser.r], if a backslash, escapes the next byte,
	// once backslashes are removed for backquotes and in the input.
	bsEscapes, rawBsEscapes bool

	// litEscNewl reports whether the last escaped newline is kept in a literal,
	// such as single quotes. Within backquotes, Bash only keeps those which
	// form once backslashes are removed for backquotes.
	litEscNewl bool

	name string // [File.Name] for errors

	spaced bool // whether [Parser.tok] has whitespace on its left, or otherwise starts a new word

	err     error // lexer/parser error
	readErr error // got a read error, but bytes left

	tok token  // current token
	val string // current value (valid if tok is _Lit*)

	// offs is the input offset of bs, line is the line of [Parser.r],
	// and lineStart is the input offset where that line starts.
	offs, line, lineStart int64

	// escNewlPos is the position of the backslash starting the last run of
	// escaped newlines, and escNewlEnd is the offset right after the run;
	// see [Parser.litEnd].
	escNewlPos Pos
	escNewlEnd int64

	pos Pos // position of tok

	quote   quoteState // current lexer state
	eqlOffs int        // position of '=' in [Parser.val] when [Parser.tok].isLit is true, or -1

	// nakedIndex makes the lexer split words like `a[i]` even without
	// a following '=', as in `declare a[i]`.
	nakedIndex bool

	// nestDepth counts the unclosed brackets within the current zsh subscript
	// or extended glob, as they nest and only a matching one ends it.
	nestDepth int

	// zshBraceDepth counts the unmatched '{' within the current unquoted zsh word.
	zshBraceDepth int
	// zshRbrace is the position of a '}' split off the end of a zsh word
	// after lexing it, to be returned as the next token.
	zshRbrace Pos
	// zshSplit is set when the current token is a '}' split off the end of a zsh word.
	zshSplit bool
	// zshKeptRbrace is the position of an unmatched '}' kept at the end of a zsh word
	// right before a split '}', as in `{ foo bar}}`; see [Parser.gotRsrv].
	zshKeptRbrace Pos

	keepComments bool
	lang         LangVariant

	stopAt []byte

	recoveredErrors  int
	recoverErrorsMax int

	forbidNested bool

	// list of pending heredoc bodies
	buriedHdocs int
	heredocs    []*Redirect

	hdocStops [][]byte // stack of end words for open heredocs

	hdocClosePos Pos // position of the last closing heredoc word

	// hdocParenEnd is whether a heredoc's closing word can be followed by `)`,
	// as Bash and mksh allow inside `$(` and `<(`.
	hdocParenEnd bool

	// openNodes tracks how many entire statements, words, or expressions
	// we're currently parsing.
	// A non-zero number means that we require certain tokens or words before
	// reaching EOF, used for [Parser.Incomplete].
	// It is also the nesting depth, limited by [maxNesting].
	openNodes int
	// openBquotes is how many levels of backquotes are open at the moment.
	openBquotes int
	// openBquoteDbls is how many of those backquote levels began inside
	// double quotes, where backslashes also escape double quotes.
	openBquoteDbls int

	// lastBquoteEsc is how many times the last backquote token was escaped
	lastBquoteEsc int

	rxOpenParens int

	// wordCont is set while parsing the parts of a word, when the next token
	// may continue the word, like the '#' in $foo#bar.
	wordCont bool

	accComs []Comment
	curComs *[]Comment

	// stops holds the reserved words which end the statement list
	// being parsed, such as "fi", "elif", and "else" in an if body.
	// An array, unlike a slice, does not make the stop words escape.
	stops [3]string

	// unsepEnds is set before parsing a statement list which ends at
	// a statement not followed by a separator, like zsh's loop conditions.
	// The list consumes it, so that nested lists do not see it.
	unsepEnds bool

	// lineCom is the position of the comment which ended the logical line
	// of the token before the current one, if any. Such a comment may be
	// on a later line when it follows escaped newlines.
	lineCom Pos

	litBatch  []Lit
	wordBatch []wordAlloc
	stmtBatch []Stmt

	readBuf [bufSize]byte
	litBuf  [bufSize]byte
	// The current literal is litBs followed by bs[litSpan:bsp], as most are
	// verbatim input; litBs only holds bytes where a literal diverges from
	// the input or a refill drops them. litSpan is negative outside literals.
	litBs   []byte
	litSpan int

	// bsStr is a copy of bs, made lazily when it is first needed.
	bsStr string
}

// Incomplete reports whether the parser needs more input bytes
// to finish properly parsing a statement or word.
//
// It is only safe to call while the parser is blocked on a read. For an example
// use case, see [Parser.Interactive].
func (p *Parser) Incomplete() bool {
	// If there are any open nodes, we need to finish them.
	// If we're constructing a literal, we need to finish it.
	return p.openNodes > 0 || (p.litSpan >= 0 && p.litSize() > 0)
}

const bufSize = 1 << 10

// maxNesting is how deeply statements, words, and expressions may be nested,
// so that a small input cannot overflow the Go stack when recursively parsing
// or walking the syntax tree. Bash fails at a few thousand nested subshells.
// [SplitBraces] applies it to brace expansions too.
const maxNesting = 10_000

// enterNode increments [Parser.openNodes], failing if [maxNesting] is exceeded.
// It must be paired with a call to [Parser.leaveNode],
// or with restoring [Parser.openNodes] to its previous value.
func (p *Parser) enterNode() {
	p.openNodes++
	if p.openNodes > maxNesting {
		p.curErr("nesting is deeper than %d levels", maxNesting)
	}
}

func (p *Parser) leaveNode() { p.openNodes-- }

func (p *Parser) reset(r io.Reader, name string) {
	p.src, p.name = r, name
	p.tok, p.val = illegalTok, ""
	p.bs, p.bsp, p.bsStr = nil, 0, ""
	p.offs, p.line, p.lineStart = 0, 1, 0
	p.escNewlPos, p.escNewlEnd = Pos{}, -1
	p.r, p.w = 0, 0
	p.err, p.readErr = nil, nil
	p.quote, p.forbidNested, p.wordCont = noState, false, false
	p.zshBraceDepth, p.zshRbrace, p.zshSplit, p.zshKeptRbrace = 0, Pos{}, false, Pos{}
	p.openNodes = 0
	p.recoveredErrors = 0
	p.heredocs, p.buriedHdocs = p.heredocs[:0], 0
	p.hdocStops, p.hdocParenEnd = nil, false
	p.openBquotes = 0
	p.openBquoteDbls = 0
	p.accComs, p.curComs = nil, &p.accComs
	p.litBatch = nil
	p.wordBatch = nil
	p.stmtBatch = nil
	p.litBs, p.litSpan = nil, -1
}

// nextPos returns the position of the next rune, [Parser.r].
func (p *Parser) nextPos() Pos {
	offs := p.offs + int64(p.bsp) - int64(p.w)
	line, col := p.line, offs-p.lineStart+1
	if bits.UintSize == 32 && offs > offsetMax {
		// Clamp before converting to a 32-bit uint; line and col are at most offs.
		offs, line, col = offsetMax, min(line, lineMax+1), min(col, colMax+1)
	}
	return NewPos(uint(offs), uint(line), uint(col))
}

// litEnd returns the end of a literal starting at pos and followed by [Parser.r],
// or by a '}' split off it at [Parser.zshRbrace].
// Escaped newlines between them belong to neither,
// so that `foo\` followed by a newline ends where `foo \` does.
func (p *Parser) litEnd(pos Pos) Pos {
	end := p.zshRbrace
	if !end.IsValid() {
		end = p.nextPos()
	}
	// The last run of escaped newlines ends right before end, or with [Parser.r].
	if p.escNewlEnd == int64(end.Offset()) || p.r == escNewl {
		if pos.After(p.escNewlPos) {
			return pos // an empty literal after the escaped newlines
		}
		return p.escNewlPos
	}
	return end
}

// batchNew allocates common nodes in batches, which double in size up to
// maxSize, so that small inputs allocate little.
func batchNew[T any](batch *[]T, maxSize int) *T {
	b := *batch
	if len(b) == cap(b) {
		b = make([]T, 0, min(max(2*cap(b), 4), maxSize))
	}
	b = b[:len(b)+1]
	*batch = b
	return &b[len(b)-1]
}

func (p *Parser) lit(pos Pos, val string) *Lit {
	l := batchNew(&p.litBatch, 32)
	l.ValuePos = pos
	l.ValueEnd = p.litEnd(pos)
	l.Value = val
	return l
}

type wordAlloc struct {
	word  Word
	parts [1]WordPart
}

func (p *Parser) newStmt(pos Pos) *Stmt {
	s := batchNew(&p.stmtBatch, 16)
	s.Position = pos
	return s
}

func (p *Parser) wordAnyNumber() *Word {
	alloc := batchNew(&p.wordBatch, 32)
	w := &alloc.word
	w.Parts = p.wordParts(alloc.parts[:0])
	return w
}

func (p *Parser) wordOne(part WordPart) *Word {
	alloc := batchNew(&p.wordBatch, 32)
	w := &alloc.word
	w.Parts = alloc.parts[:1]
	w.Parts[0] = part
	return w
}

func (p *Parser) call(w *Word) *CallExpr {
	var alloc struct {
		ce CallExpr
		ws [4]*Word
	}
	ce := &alloc.ce
	ce.Args = alloc.ws[:1]
	ce.Args[0] = w
	return ce
}

type quoteState uint32

const (
	// The initial state of the parser.
	noState quoteState = 1 << iota

	// Used when parsing parameter expansions; use with [Parser.rune],
	// [Parser.next] always returns [illegalTok].
	runeByRune

	subCmd
	subCmdBckquo
	// subCmdBraces is like subCmd, but for `${ stmts;}` and `${|stmts;}`,
	// whose bodies end at a word beginning with `}`.
	subCmdBraces
	dblQuotes
	hdocWord
	hdocBody
	hdocBodyTabs
	arithmExpr
	arithmExprLet
	testExpr
	testExprRegexp
	switchCase
	// paramExpArithm is a subscript like ${a[i]}, which can be a string key
	// rather than an arithmetic expression when the array is associative.
	// Only used by Bash and mksh; see zshSubscript.
	paramExpArithm
	// zshSubscript is a subscript with [LangZsh], lexed like a double-quoted
	// string where brackets nest unless escaped; see [Assign.Index].
	zshSubscript
	// extGlobPattern is the pattern list of an extended glob like `@(a|b)`,
	// where blanks and operators are literal and parentheses nest.
	extGlobPattern
	// paramExpSlice is a slice like ${a:i:j}, which is always arithmetic.
	paramExpSlice
	paramExpRepl
	paramExpExp
	// paramExpExpDbl is paramExpExp for `-`, `+` or `=` within double quotes,
	// where single quotes are literal, as in `"${a:-'b'}"`.
	paramExpExpDbl
	arrayElems

	allKeepSpaces = runeByRune | paramExpRepl | dblQuotes | hdocBody |
		hdocBodyTabs | allParamExpExp | zshSubscript | extGlobPattern
	allRegTokens = noState | subCmd | subCmdBckquo | subCmdBraces |
		hdocWord | switchCase | arrayElems | testExpr
	allArithmExpr = arithmExpr | arithmExprLet |
		paramExpArithm | paramExpSlice
	allParamExp    = paramExpArithm | paramExpSlice | paramExpRepl | allParamExpExp
	allParamExpExp = paramExpExp | paramExpExpDbl
)

type saveState struct {
	quote         quoteState
	buriedHdocs   int
	zshBraceDepth int
	rxOpenParens  int
	wordCont      bool
	nakedIndex    bool
	hdocParenEnd  bool
	accComs       []Comment
}

func (p *Parser) preNested(quote quoteState) (s saveState) {
	s.quote, s.buriedHdocs, s.zshBraceDepth = p.quote, p.buriedHdocs, p.zshBraceDepth
	s.rxOpenParens, s.wordCont, s.nakedIndex = p.rxOpenParens, p.wordCont, p.nakedIndex
	p.buriedHdocs, p.quote, p.zshBraceDepth = len(p.heredocs), quote, 0
	p.rxOpenParens = 0
	s.hdocParenEnd, p.hdocParenEnd = p.hdocParenEnd, false
	p.wordCont, p.nakedIndex = false, false
	s.accComs, p.accComs = p.accComs, nil
	return s
}

func (p *Parser) postNested(s saveState) {
	p.quote, p.buriedHdocs, p.zshBraceDepth = s.quote, s.buriedHdocs, s.zshBraceDepth
	p.rxOpenParens, p.wordCont, p.nakedIndex = s.rxOpenParens, s.wordCont, s.nakedIndex
	p.hdocParenEnd = s.hdocParenEnd
	p.accComs = append(s.accComs, p.accComs...)
}

func unquotedWordBytes(w *Word) (buf []byte, quoted bool) {
	buf = make([]byte, 0, 4)
	for _, wp := range w.Parts {
		var partQuoted bool
		buf, partQuoted = unquotedWordPart(buf, wp, false)
		quoted = quoted || partQuoted
	}
	return buf, quoted
}

func unquotedWordPart(buf []byte, wp WordPart, quotes bool) (_ []byte, quoted bool) {
	switch wp := wp.(type) {
	case *Lit:
		for i := 0; i < len(wp.Value); i++ {
			// Within double quotes, only some backslashes are escapes.
			if b := wp.Value[i]; b == '\\' && (!quotes ||
				(i+1 < len(wp.Value) && dquoteEscaped(wp.Value[i+1]))) {
				if i++; i < len(wp.Value) {
					buf = append(buf, wp.Value[i])
				}
				quoted = true
			} else {
				buf = append(buf, b)
			}
		}
	case *SglQuoted:
		buf = append(buf, []byte(wp.Value)...)
		quoted = true
	case *DblQuoted:
		for _, wp2 := range wp.Parts {
			buf, _ = unquotedWordPart(buf, wp2, true)
		}
		quoted = true
	}
	return buf, quoted
}

func (p *Parser) doHeredocs() {
	hdocs := p.heredocs[p.buriedHdocs:]
	if len(hdocs) == 0 {
		// Nothing do do; don't even issue a read.
		return
	}
	p.rune() // consume '\n', since we know p.tok == _Newl
	old := p.quote
	p.heredocs = p.heredocs[:p.buriedHdocs]
	for i, r := range hdocs {
		if p.err != nil {
			break
		}
		p.quote = hdocBody
		if r.Op == DashHdoc {
			p.quote = hdocBodyTabs
		}
		stop, quoted := unquotedWordBytes(r.Word)
		p.hdocStops = append(p.hdocStops, stop)
		if i > 0 && p.r == '\n' {
			p.rune()
		}
		if quoted {
			r.Hdoc = p.quotedHdocWord()
		} else {
			p.next()
			r.Hdoc = p.getWord()
		}
		if p.hdocStops[len(p.hdocStops)-1] == nil {
			r.ClosePos = p.hdocClosePos
		} else {
			p.unclosedHdoc(r)
		}
		p.hdocStops = p.hdocStops[:len(p.hdocStops)-1]
	}
	p.quote = old
}

// unclosedHdoc handles a heredoc which ended without its closing word.
func (p *Parser) unclosedHdoc(r *Redirect) {
	// Like mksh, reject an unclosed heredoc;
	// other shells end it at EOF or a closing backquote.
	if p.lang.in(LangMirBSDKorn) {
		stop, _ := unquotedWordBytes(r.Word)
		p.posErr(r.Pos(), "unclosed here-document %#q", stop)
	}
}

func (p *Parser) got(tok token) bool {
	if p.tok == tok {
		p.next()
		return true
	}
	return false
}

func (p *Parser) gotRsrv(val string) (Pos, bool) {
	pos, _, ok := p.gotRsrvEnd(val)
	return pos, ok
}

// gotRsrvEnd is like [Parser.gotRsrv], also returning the end of the reserved word,
// which is past its length when it contains escaped newlines.
func (p *Parser) gotRsrvEnd(val string) (pos, end Pos, ok bool) {
	pos = p.pos
	if p.tok == _LitWord && p.val == val {
		if p.zshSplit && p.zshKeptRbrace.IsValid() {
			// zsh keeps the first `}` in a word like `bar}}`, but it would
			// close the block too once separated by a space or semicolon,
			// so the input cannot be formatted.
			p.posErr(p.zshKeptRbrace, "%#q ending a word before a closing %#q must be quoted or escaped", rightBrace, rightBrace)
			return pos, Pos{}, false
		}
		end = p.litEnd(pos)
		p.next()
		return pos, end, true
	}
	return pos, Pos{}, false
}

func (p *Parser) recoverError() bool {
	if p.recoveredErrors < p.recoverErrorsMax {
		p.recoveredErrors++
		return true
	}
	return false
}

type noQuote string

func (s noQuote) Format(f fmt.State, verb rune) {
	f.Write([]byte(s))
}

func (t token) Format(f fmt.State, verb rune) {
	if t < _realTokenBoundary && verb == 'q' {
		// EOF, Lit and the others should not be quoted in error messages
		// as they are not real shell syntax like `if` or `{`.
		f.Write([]byte(t.String()))
	} else {
		fmt.Fprintf(f, fmt.FormatString(f, verb), t.String())
	}
}

func (p *Parser) followErr(pos Pos, left, right any) {
	p.posErr(pos, "%#q must be followed by %#q", left, right)
}

func (p *Parser) followErrExp(pos Pos, left any) {
	p.followErr(pos, left, noQuote("an expression"))
}

func (p *Parser) follow(lpos Pos, left string, tok token) {
	if !p.got(tok) {
		p.followErr(lpos, left, tok)
	}
}

func (p *Parser) followRsrv(lpos Pos, left, val string) Pos {
	pos, ok := p.gotRsrv(val)
	if !ok {
		if p.recoverError() {
			return recoveredPos
		}
		p.followErr(lpos, left, val)
	}
	return pos
}

func (p *Parser) followStmts(left string, lpos Pos, stops ...string) ([]*Stmt, []Comment) {
	// Language variants disallowing empty command lists:
	// * [LangPOSIX]: "A list is a sequence of one or more AND-OR lists...".
	// * [LangBash]: "A list is a sequence of one or more pipelines..."
	//
	// Language variants allowing empty command lists:
	// * [LangZsh]: "A list is a sequence of zero or more sublists...".
	// * [LangMirBSDKorn]: "Lists of commands can be created by separating pipelines...";
	//   note that the man page is not explicit, but the shell clearly allows e.g. `{ }`.
	if p.got(semicolon) {
		if p.lang.in(LangZsh | LangMirBSDKorn) {
			return nil, nil // allow an empty list
		}
		p.followErr(lpos, left, noQuote("a statement list"))
		return nil, nil
	}
	stmts, last := p.stmtList(stops...)
	if len(stmts) < 1 && !p.lang.in(LangZsh|LangMirBSDKorn) {
		if p.recoverError() {
			return []*Stmt{{Position: recoveredPos}}, nil
		}
		p.followErr(lpos, left, noQuote("a statement list"))
	}
	return stmts, last
}

func (p *Parser) followWordTok(tok any, pos Pos) *Word {
	w := p.getWord()
	if w == nil {
		if p.recoverError() {
			return p.wordOne(&Lit{ValuePos: recoveredPos})
		}
		p.followErr(pos, tok, noQuote("a word"))
	}
	return w
}

// stmtEnd parses the reserved word closing a compound command,
// returning its position and end.
func (p *Parser) stmtEnd(n Node, start, stop string) (pos, end Pos) {
	pos, end, ok := p.gotRsrvEnd(stop)
	if !ok {
		if p.recoverError() {
			return recoveredPos, Pos{}
		}
		p.posErr(n.Pos(), "%#q statement must end with %#q", start, stop)
	}
	return pos, end
}

func (p *Parser) quoteErr(lpos Pos, quote token) {
	p.posErr(lpos, "reached %#q without closing quote %#q", p.tok, quote)
}

func (p *Parser) matchingErr(lpos Pos, left, right token) {
	p.posErr(lpos, "reached %#q without matching %#q with %#q", p.tok, left, right)
}

// closedQuote is like [Parser.matched] for quotes.
func (p *Parser) closedQuote(lpos Pos, quote token) Pos {
	pos := p.pos
	if !p.got(quote) {
		if p.recoverError() {
			return recoveredPos
		}
		p.quoteErr(lpos, quote)
	}
	return pos
}

// matchedRsrv is like [Parser.matched] for closing reserved words,
// also returning the end of the reserved word.
func (p *Parser) matchedRsrv(lpos Pos, left, right token) (pos, end Pos) {
	pos, end, ok := p.gotRsrvEnd(right.String())
	if !ok {
		if p.recoverError() {
			return recoveredPos, Pos{}
		}
		p.matchingErr(lpos, left, right)
	}
	return pos, end
}

func (p *Parser) matched(lpos Pos, left, right token) Pos {
	pos := p.pos
	if !p.got(right) {
		if p.recoverError() {
			return recoveredPos
		}
		p.matchingErr(lpos, left, right)
	}
	return pos
}

func (p *Parser) errPass(err error) {
	if p.err == nil {
		p.err = err
		p.r, p.w = runeEOF, 0
		p.tok = _EOF
	}
}

// IsIncomplete reports whether a Parser error could have been avoided with
// extra input bytes. For example, if an [io.EOF] was encountered while there was
// an unclosed quote or parenthesis.
func IsIncomplete(err error) bool {
	perr, ok := err.(ParseError)
	return ok && perr.Incomplete
}

// IsKeyword returns true if the given word is a language keyword
// in POSIX Shell or Bash.
func IsKeyword(word string) bool {
	// This list has been copied from the bash 5.1 source code, file y.tab.c +4460
	switch word {
	case
		"!",
		"[[", // only if COND_COMMAND is defined
		"]]", // only if COND_COMMAND is defined
		"case",
		"coproc", // only if COPROCESS_SUPPORT is defined
		"do",
		"done",
		"elif",
		"else",
		"esac",
		"fi",
		"for",
		"function",
		"if",
		"in",
		"select", // only if SELECT_COMMAND is defined
		"then",
		"time", // only if COMMAND_TIMING is defined
		"until",
		"while",
		"{",
		"}":
		return true
	}
	return false
}

// isKeyword is like [IsKeyword], but also covers the reserved words
// of other language variants, such as zsh's.
//
// Zsh's declaration builtins like `typeset` are reserved words too,
// but they only differ from the builtins in how they parse assignment
// arguments, so they are only included when decl is true.
func isKeyword(word string, lang LangVariant, decl bool) bool {
	if IsKeyword(word) {
		return true
	}
	if lang.in(LangZsh) {
		// See the "Reserved Words" section of the zshmisc manual.
		switch word {
		case "end", "foreach", "nocorrect", "repeat":
			return true
		case "declare", "export", "float", "integer", "local", "readonly", "typeset":
			return decl
		}
	}
	return false
}

// ParseError represents an error found when parsing a source file, from which
// the parser cannot recover.
type ParseError struct {
	Filename string
	Pos      Pos
	Text     string

	Incomplete bool
}

func (e ParseError) Error() string {
	if e.Filename == "" {
		return fmt.Sprintf("%s: %s", e.Pos, e.Text)
	}
	return fmt.Sprintf("%s:%s: %s", e.Filename, e.Pos, e.Text)
}

// LangError is returned when the parser encounters code that is only valid in
// other shell language variants. The error includes what feature is not present
// in the current language variant, and what languages support it.
type LangError struct {
	Filename string
	Pos      Pos

	// Feature briefly describes which language feature caused the error.
	Feature string
	// Langs lists some of the language variants which support the feature.
	Langs []LangVariant
	// LangUsed is the language variant used which led to the error.
	LangUsed LangVariant
}

func (e LangError) Error() string {
	var sb strings.Builder
	if e.Filename != "" {
		sb.WriteString(e.Filename)
		sb.WriteString(":")
	}
	sb.WriteString(e.Pos.String())
	sb.WriteString(": ")
	sb.WriteString(e.Feature)
	if strings.HasSuffix(e.Feature, "s") {
		sb.WriteString(" are a ")
	} else {
		sb.WriteString(" is a ")
	}
	for i, lang := range e.Langs {
		if i > 0 {
			sb.WriteString("/")
		}
		sb.WriteString(lang.String())
	}
	sb.WriteString(" feature; tried parsing as ")
	sb.WriteString(e.LangUsed.String())
	return sb.String()
}

func (p *Parser) posErr(pos Pos, format string, args ...any) {
	p.errPass(ParseError{
		Filename:   p.name,
		Pos:        pos,
		Text:       fmt.Sprintf(format, args...),
		Incomplete: p.tok == _EOF && p.Incomplete(),
	})
}

func (p *Parser) curErr(format string, args ...any) {
	p.posErr(p.pos, format, args...)
}

func (p *Parser) checkLang(pos Pos, langSet LangVariant, format string, a ...any) {
	if p.lang.in(langSet) {
		return
	}
	if langBashLike.in(langSet) {
		// If we're reporting an error because a feature is for bash-like funcs,
		// just mention "bash" rather than "bash/bats" for the sake of clarity.
		langSet &^= LangBats
	}
	p.errPass(LangError{
		Filename: p.name,
		Pos:      pos,
		Feature:  fmt.Sprintf(format, a...),
		Langs:    slices.Collect(langSet.bits()),
		LangUsed: p.lang,
	})
}

// stmts reports false if yield stopped it.
func (p *Parser) stmts(yield func(*Stmt, error) bool, stops ...string) bool {
	defer func(old [3]string) { p.stops = old }(p.stops)
	p.stops = [3]string{}
	copy(p.stops[:], stops)
	unsepEnds := p.unsepEnds
	p.unsepEnds = false
	gotEnd := true
loop:
	for p.tok != _EOF {
		newLine := p.got(_Newl)
		if !newLine && !gotEnd && unsepEnds {
			break
		}
		switch p.tok {
		case _LitWord:
			if slices.Contains(stops, p.val) {
				break loop
			}
			if p.val == "}" {
				p.curErr(`%#q can only be used to close a block`, rightBrace)
			}
		case rightParen:
			if p.quote == subCmd {
				break loop
			}
		case bckQuote:
			if p.backquoteEnd() {
				break loop
			}
		case dblSemicolon, semiAnd, dblSemiAnd, semiOr:
			if p.quote == switchCase {
				break loop
			}
			p.curErr("%#q can only be used in a case clause", p.tok)
		}
		if !newLine && !gotEnd {
			p.curErr("statements must be separated by &, ; or a newline")
		}
		if p.tok == _EOF {
			break
		}
		s := p.getStmt(true, false)
		if s == nil {
			p.invalidStmtStart()
			break
		}
		gotEnd = s.Semicolon.IsValid()
		if !yield(s, p.err) {
			return false
		}
	}
	return true
}

func (p *Parser) stmtList(stops ...string) ([]*Stmt, []Comment) {
	var stmts []*Stmt
	var last []Comment
	fn := func(s *Stmt, err error) bool {
		stmts = append(stmts, s)
		return true
	}
	p.stmts(fn, stops...)
	split := len(p.accComs)
	if p.tok == _LitWord && (p.val == "elif" || p.val == "else" || p.val == "fi") {
		// Split the comments, so that any aligned with an opening token
		// get attached to it. For example:
		//
		//     if foo; then
		//         # inside the body
		//     # document the else
		//     else
		//     fi
		split = p.alignedComsStart()
	}
	if split > 0 { // keep last nil if empty
		last = p.accComs[:split]
	}
	p.accComs = p.accComs[split:]
	return stmts, last
}

// alignedComsStart returns the index into p.accComs where the trailing
// comments aligned with the current token begin.
func (p *Parser) alignedComsStart() int {
	split := len(p.accComs)
	for i, c := range slices.Backward(p.accComs) {
		if c.Pos().Col() != p.pos.Col() {
			break
		}
		split = i
	}
	return split
}

func (p *Parser) invalidStmtStart() {
	switch p.tok {
	case semicolon, and, or, andAnd, orOr, andPipe, andBang:
		p.curErr("%#q can only immediately follow a statement", p.tok)
	case rightParen:
		p.curErr("%#q can only be used to close a subshell", p.tok)
	default:
		p.curErr("%#q is not a valid start for a statement", p.tok)
	}
}

func (p *Parser) getWord() *Word {
	if w := p.wordAnyNumber(); len(w.Parts) > 0 && p.err == nil {
		return w
	}
	return nil
}

func (p *Parser) getLit() *Lit {
	if p.tok.isLit() {
		l := p.lit(p.pos, p.val)
		p.next()
		return l
	}
	return nil
}

func (p *Parser) wordParts(wps []WordPart) []WordPart {
	oldCont := p.wordCont
	p.wordCont = true
loop:
	for {
		p.enterNode()
		switch p.tok {
		case globQuest, globStar, globPlus, globAt, globExcl:
			wps = p.extGlob(wps)
		default:
			wp := p.wordPart()
			if wp == nil {
				p.leaveNode()
				break loop
			}
			wps = append(wps, wp)
		}
		p.leaveNode()
		if p.spaced {
			break
		}
	}
	p.wordCont = oldCont
	if len(wps) == 0 {
		return nil // normalize empty lists into nil
	}
	return wps
}

func (p *Parser) ensureNoNested(pos Pos) {
	if p.forbidNested {
		p.posErr(pos, "expansions not allowed in heredoc words")
	}
}

func (p *Parser) wordPart() WordPart {
	switch p.tok {
	case _Lit, _LitWord, _LitRedir:
		l := p.lit(p.pos, p.val)
		p.next()
		return l
	case dollBrace:
		p.ensureNoNested(p.pos)
		switch p.r {
		case '|':
			p.checkLang(p.pos, langBashLike|LangMirBSDKorn, "`${|stmts;}`")
			fallthrough
		case ' ', '\t', '\n':
			p.checkLang(p.pos, langBashLike|LangMirBSDKorn, "`${ stmts;}`")
			cs := &CmdSubst{
				Left:     p.pos,
				TempFile: p.r != '|',
				ReplyVar: p.r == '|',
			}
			old := p.preNested(subCmdBraces)
			p.rune() // don't tokenize '|'
			p.next()
			cs.Stmts, cs.Last = p.stmtList("}")
			p.postNested(old)
			cs.Right, _ = p.matchedRsrv(cs.Left, dollBrace, rightBrace)
			return cs
		default:
			return p.paramExp()
		}
	case dollDblParen, dollBrack:
		p.ensureNoNested(p.pos)
		left := p.tok
		ar := &ArithmExp{Left: p.pos, Bracket: left == dollBrack}
		old := p.preNested(arithmExpr)
		p.next()
		if p.got(hash) {
			p.checkLang(ar.Pos(), LangMirBSDKorn, "unsigned expressions")
			ar.Unsigned = true
		}
		ar.X = p.arithmExpr(false) // can be empty, as in $(( ))
		if ar.Bracket {
			if p.tok != rightBrack {
				if p.recoverError() {
					ar.Right = recoveredPos
					return ar
				}
				p.arithmMatchingErr(ar.Left, dollBrack, rightBrack)
			}
			p.postNested(old)
			ar.Right = p.pos
			p.next()
		} else {
			ar.Right = p.arithmEnd(dollDblParen, ar.Left, old)
		}
		return ar
	case dollParen:
		p.ensureNoNested(p.pos)
		return p.cmdSubst()
	case dollar:
		pe := p.paramExp()
		if pe == nil { // was not actually a parameter expansion, like: "foo$"
			l := p.lit(p.pos, "$")
			p.next()
			return l
		}
		p.ensureNoNested(pe.Dollar)
		return pe
	case assgnParen:
		p.checkLang(p.pos, LangZsh, `%#q process substitutions`, p.tok)
		fallthrough
	case cmdIn, cmdOut:
		p.ensureNoNested(p.pos)
		ps := &ProcSubst{Op: ProcOperator(p.tok), OpPos: p.pos}
		ps.Stmts, ps.Last = p.substStmts()
		ps.Rparen = p.matched(ps.OpPos, token(ps.Op), rightParen)
		return ps
	case sglQuote, dollSglQuote:
		sq := &SglQuoted{Left: p.pos, Dollar: p.tok == dollSglQuote}
		r := p.r
		for p.newLit(r); ; r = p.runeSkipName() {
			switch r {
			case '\\':
				if sq.Dollar {
					p.rune()
				}
			case '\'':
				sq.Right = p.nextPos()
				sq.Value = p.endLit()

				p.rune()
				p.next()
				return sq
			case escNewl:
				if p.litEscNewl {
					p.litKeepEscNewl()
				}
			case runeEOF:
				p.tok = _EOF
				if p.recoverError() {
					sq.Right = recoveredPos
					return sq
				}
				p.quoteErr(sq.Pos(), sglQuote)
				return nil
			}
		}
	case dblQuote, dollDblQuote:
		if p.quote == dblQuotes {
			// p.tok == dblQuote, as "foo$" puts $ in the lit
			return nil
		}
		return p.dblQuoted()
	case bckQuote:
		if p.backquoteEnd() {
			return nil
		}
		p.ensureNoNested(p.pos)
		cs := &CmdSubst{Left: p.pos, Backquotes: true}
		old := p.preNested(subCmdBckquo)
		p.openBquotes++
		if old.quote == dblQuotes {
			p.openBquoteDbls++
		}

		// The lexer didn't call p.rune for us, so that it could have
		// the right p.openBquotes to properly handle backslashes.
		p.rune()

		p.next()
		cs.Stmts, cs.Last = p.stmtList()
		if p.tok == bckQuote && p.lastBquoteEsc < p.openBquotes-1 {
			// e.g. found ` before the nested backquote \` was closed.
			p.tok = _EOF
			p.quoteErr(cs.Pos(), bckQuote)
		}
		// Like other shells, end heredocs whose bodies did not start
		// before the closing backquote, unlike with "$(".
		for _, r := range p.heredocs[p.buriedHdocs:] {
			p.unclosedHdoc(r)
		}
		p.heredocs = p.heredocs[:p.buriedHdocs]
		p.postNested(old)
		p.openBquotes--
		if old.quote == dblQuotes {
			p.openBquoteDbls--
		}
		// Like above, the lexer didn't call p.rune for us.
		p.rune()
		cs.Right = p.closedQuote(cs.Pos(), bckQuote)
		return cs
	case leftParen:
		if p.lang.in(LangZsh) && p.r != ')' {
			// Zsh glob qualifier like *(N) or .(:a); the only case where
			// ( immediately after a word is not a glob qualifier is ()
			// for a function declaration, which the parser handles earlier.
			pos := p.pos
			p.pos = p.nextPos()
			lparens := 1
		groupLoop:
			for p.newLit(p.r); p.r != runeEOF; p.rune() {
				switch p.r {
				case '\\':
					p.rune() // like `\(`, which does not count
				case '(':
					lparens++
				case ')':
					if lparens--; lparens == 0 {
						break groupLoop
					}
				}
			}
			if p.r != ')' {
				p.tok = _EOF // we can only get here due to EOF
				p.matchingErr(pos, leftParen, rightParen)
			}
			p.rune()
			p.val = p.endLit()
			l := p.lit(pos, "("+p.val)
			p.next()
			return l
		}
		return nil
	default:
		return nil
	}
}

// extGlob parses an extended glob like `@(a|b)` and appends it to wps.
// If its pattern list holds quotes or expansions, as in `@($x|b)`, it is
// appended as literal text around those word parts rather than as an
// [ExtGlob], along with any literal which follows it.
func (p *Parser) extGlob(wps []WordPart) []WordPart {
	p.checkLang(p.pos, langBashLike|LangMirBSDKorn, "extended globs")
	eg := &ExtGlob{Op: GlobOperator(p.tok), OpPos: p.pos}
	old, oldDepth := p.quote, p.nestDepth
	p.quote, p.nestDepth = extGlobPattern, 0
	p.next()
	parts := p.wordParts(nil)
	p.quote, p.nestDepth = old, oldDepth
	rparen := p.pos
	if p.tok != rightParen {
		p.matchingErr(eg.OpPos, token(eg.Op), rightParen)
	}
	p.next()
	// Join literals, as a lone `$` is one too, like in `@(a$)`.
	// Starting from an empty one covers an empty pattern list.
	start := posAddCol(eg.OpPos, 2)
	pat := []WordPart{&Lit{ValuePos: start, ValueEnd: start}}
	for _, wp := range parts {
		pat = appendLit(pat, wp)
	}
	if len(pat) == 1 {
		eg.Pattern = pat[0].(*Lit)
		return append(wps, eg)
	}
	wps = appendLit(wps, &Lit{ValuePos: eg.OpPos, ValueEnd: posAddCol(eg.OpPos, 2), Value: eg.Op.String()})
	for _, wp := range pat {
		wps = appendLit(wps, wp)
	}
	wps = appendLit(wps, &Lit{ValuePos: rparen, ValueEnd: posAddCol(rparen, 1), Value: ")"})
	if !p.spaced && p.tok.isLit() {
		wps = appendLit(wps, p.getLit())
	}
	return wps
}

// appendLit appends wp to wps, joining it with the last part
// if both are literals.
func appendLit(wps []WordPart, wp WordPart) []WordPart {
	if l, ok := wp.(*Lit); ok && len(wps) > 0 {
		if last, ok := wps[len(wps)-1].(*Lit); ok {
			last.Value += l.Value
			last.ValueEnd = l.ValueEnd
			return wps
		}
	}
	return append(wps, wp)
}

func (p *Parser) cmdSubst() *CmdSubst {
	cs := &CmdSubst{Left: p.pos}
	cs.Stmts, cs.Last = p.substStmts()
	cs.Right = p.matched(cs.Left, dollParen, rightParen)
	return cs
}

// substStmts parses the statements in a substitution ended by `)`.
func (p *Parser) substStmts() ([]*Stmt, []Comment) {
	old := p.preNested(subCmd)
	p.hdocParenEnd = p.lang.in(langBashLike | LangMirBSDKorn)
	p.next()
	stmts, last := p.stmtList()
	p.postNested(old)
	return stmts, last
}

func (p *Parser) dblQuoted() *DblQuoted {
	alloc := &struct {
		quoted DblQuoted
		parts  [1]WordPart
	}{
		quoted: DblQuoted{Left: p.pos, Dollar: p.tok == dollDblQuote},
	}
	q := &alloc.quoted
	old := p.quote
	p.quote = dblQuotes
	p.next()
	q.Parts = p.wordParts(alloc.parts[:0])
	p.quote = old
	q.Right = p.closedQuote(q.Pos(), dblQuote)
	return q
}

// paramExp parses a short or full parameter expansion, depending on whether
// [Parser.tok] is [dollar] or [dollBrace]. It returns nil if a [dollar] token
// does not form a valid parameter expansion, in which case it should be parsed
// as a literal.
func (p *Parser) paramExp() *ParamExp {
	old := p.quote
	inDblQuotes := old&(dblQuotes|hdocBody|hdocBodyTabs|paramExpExpDbl) != 0
	p.quote = runeByRune
	// [ParamExp.Short] means we are parsing $exp rather than ${exp}.
	pe := &ParamExp{
		Dollar: p.pos,
		Short:  p.tok == dollar,
	}
	if !pe.Short && p.r == '(' {
		p.checkLang(pe.Pos(), LangZsh, `parameter expansion flags`)
		pe.Flags = p.zshFlags()
	}
	// Zsh-only prefixes that change how the parameter is expanded.
	// They may appear in any combination, like ${=^name}.
	// Doubling the rune (${==a}, ${~~a}, ${^^a}) forces the option off.
zshPrefixLoop:
	for p.lang.in(LangZsh) {
		var field *OptState
		switch p.r {
		case '=':
			field = &pe.Split
		case '~':
			field = &pe.GlobSubst
		case '^':
			field = &pe.RcExpand
		default:
			break zshPrefixLoop
		}
		state, i := OptOn, 0
		if rune(p.peek()) == p.r {
			state, i = OptOff, 1
		}
		check := p.peekAt(i)
		if check < 0 || check == '}' {
			break zshPrefixLoop
		}
		// For the short form, only treat as a prefix if followed by something
		// that could start a parameter name or another zsh prefix.
		if pe.Short && check != '=' && check != '~' && check != '^' &&
			!paramNameStartRune(byte(check)) {
			break zshPrefixLoop
		}
		if state == OptOff {
			p.rune() // consume the first of the doubled pair
		}
		p.rune()
		*field = state
	}
	if !pe.Short || p.lang.in(LangZsh) {
		// Prefixes, like ${#name} to get the length of a variable.
		// Note that zsh allows the short forms $#name and $+name too,
		// but not $%name nor $!name.
		switch p.r {
		case '#':
			// ${##x}, ${#-x}, and ${#?x} are $# with an operator, unlike ${#-},
			// but zsh reads the last two as the length of $- and $? instead.
			r := p.peek()
			dollarHashOp := r == '#' || (!p.lang.in(LangZsh) && (r == '-' || r == '?'))
			if dollarHashOp && p.peekAt(1) != '}' {
				break
			}
			if p.paramNameStart(pe) {
				pe.Length = true
			}
		case '%':
			if !pe.Short && p.paramNameStart(pe) {
				p.checkLang(pe.Pos(), LangMirBSDKorn, "`${%%foo}`")
				pe.Width = true
			}
		case '!':
			// ${!-x} is $! with an operator, as are ${!?x} and ${!#x}
			// except in bash, which reads ${!#} as ${!foo}.
			if r := p.peek(); r == '-' || ((r == '?' || r == '#') && !p.lang.in(langBashLike)) {
				break
			}
			if !pe.Short && p.paramNameStart(pe) {
				p.checkLang(pe.Pos(), langBashLike|LangMirBSDKorn, "`${!foo}`")
				pe.Excl = true
			}
		case '+':
			if p.paramNameStart(pe) {
				p.checkLang(pe.Pos(), LangZsh, "`${+foo}`")
				pe.IsSet = true
			}
		}
	}
	if pe = p.paramExpParameter(pe); pe == nil {
		p.quote = old
		return nil // just "$"
	}
	// In short mode, any indexing or suffixes is not allowed, and we don't require '}'.
	// Zsh is an exception: $foo[1] and $foo[1,3] are valid,
	// but positional parameters like $1[x] are not indexed.
	if pe.Short {
		if name := pe.Param.Value; p.lang.in(LangZsh) && p.r == '[' && !(numberLiteral(name) && name != "0") {
			p.pos = p.nextPos()
			p.rune()
			pe.Index = p.eitherIndex()
		}
		p.quote = old
		p.next()
		return pe
	}
	// Index expressions like ${foo[1]}. Note that expansion suffixes can be combined,
	// like ${foo[@]//replace/with}.
	if p.r == '[' {
		p.checkLang(p.nextPos(), langBashLike|LangMirBSDKorn|LangZsh, "arrays")
		// In zsh some of these like ${@[-1]} or ${*[1,3]} work,
		// so we don't do this sort of check at all.
		if !p.lang.in(LangZsh) && pe.Param != nil && !ValidName(pe.Param.Value) {
			p.posErr(p.nextPos(), "cannot index a special parameter name")
		}
		p.pos = p.nextPos()
		p.rune()
		pe.Index = p.eitherIndex()
		for p.r == '[' {
			p.checkLang(p.nextPos(), LangZsh, "multiple subscripts")
			p.pos = p.nextPos()
			p.rune()
			pe.Subscripts = append(pe.Subscripts, p.eitherIndex())
		}
	}
	tokRune := p.r
	p.pos = p.nextPos()
	p.nextParamToken()
	if p.tok == rightBrace {
		pe.Rbrace = p.pos
		p.quote = old
		p.next()
		return pe
	}
	// Zsh allows ${#foo:-bar} to take the length of ${foo:-bar}.
	if p.tok != _EOF && (pe.Width || pe.IsSet || (pe.Length && !p.lang.in(LangZsh))) {
		p.curErr("cannot combine multiple parameter expansion operators")
	}
	switch p.tok {
	case slash, dblSlash: // pattern search and replace
		p.checkLang(p.pos, langBashLike|LangMirBSDKorn|LangZsh, "search and replace")
		pe.Repl = &Replace{All: p.tok == dblSlash}
		p.quote = paramExpRepl
		p.next()
		pe.Repl.Orig = p.getWord()
		p.quote = paramExpExp
		if p.got(slash) {
			pe.Repl.With = p.getWord()
		}
	case colon: // slicing
		if p.lang.in(LangZsh) && (p.r == '&' || asciiLetter(p.r)) {
			pos := p.nextPos()
		loop:
			for p.newLit(p.r); ; p.rune() {
				switch p.r {
				case runeEOF:
					p.tok = _EOF
					p.matchingErr(pe.Dollar, dollBrace, rightBrace)
					break loop
				case '}':
					pe.Modifiers = append(pe.Modifiers, p.lit(pos, p.endLit()))
					pe.Rbrace = p.nextPos()
					p.rune()
					break loop
				case ':':
					pe.Modifiers = append(pe.Modifiers, p.lit(pos, p.endLit()))
					p.rune()
					pos = p.nextPos()
					p.newLit(p.r)
				}
			}
			p.quote = old
			p.next()
			return pe
		}
		p.checkLang(p.pos, langBashLike|LangMirBSDKorn|LangZsh, "slicing")
		pe.Slice = &Slice{}
		colonPos := p.pos
		p.quote = paramExpSlice
		if p.next(); p.tok != colon {
			pe.Slice.Offset = p.followArithm(colon, colonPos)
		}
		colonPos = p.pos
		if p.got(colon) {
			pe.Slice.Length = p.followArithm(colon, colonPos)
		}
		// Need to use a different matched style so arithm errors
		// get reported correctly
		p.quote = old
		pe.Rbrace = p.pos
		p.matchedArithm(pe.Dollar, dollBrace, rightBrace)
		return pe
	case caret, dblCaret, comma, dblComma: // upper/lower case
		p.checkLang(p.pos, langBashLike, "this expansion operator")
		pe.Exp = p.paramExpExp(inDblQuotes)
	case at, star:
		switch {
		case p.tok == star && !pe.Excl:
			p.curErr("not a valid parameter expansion operator: %#q", p.tok)
		case pe.Excl && p.r == '}':
			p.checkLang(pe.Pos(), langBashLike, "`${!foo%s}`", p.tok)
			pe.Names = ParNamesOperator(p.tok)
			p.next()
		case p.tok == at:
			p.checkLang(p.pos, langBashLike|LangMirBSDKorn, "this expansion operator")
			fallthrough
		default:
			pe.Exp = p.paramExpExp(inDblQuotes)
		}
	case plus, colPlus, minus, colMinus, quest, colQuest, assgn, colAssgn,
		perc, dblPerc, hash, dblHash, colHash, colPipe, colStar:
		pe.Exp = p.paramExpExp(inDblQuotes)
	case _EOF:
	default:
		if paramNameRune(tokRune) {
			if pe.Param != nil {
				p.curErr("%#q cannot be followed by a word", pe.Param.Value)
			} else {
				p.curErr("nested parameter expansion cannot be followed by a word")
			}
		} else {
			p.curErr("not a valid parameter expansion operator: %#q", string(tokRune))
		}
	}
	if p.tok != _EOF && p.tok != rightBrace {
		p.nextParamToken()
	}
	p.quote = old
	pe.Rbrace = p.matched(pe.Dollar, dollBrace, rightBrace)
	return pe
}

// paramNameStart reports whether a parameter name can begin after a prefix rune
// such as the '#' in ${#foo}, consuming the prefix rune if so.
// Only the long form allows a quoted nested expansion like ${#"$(foo)"} or EOF;
// in the short form the prefix rune is the parameter itself, as in "$#" or $#"$foo".
func (p *Parser) paramNameStart(pe *ParamExp) bool {
	r := p.peek()
	if paramNameStartRune(r) || (!pe.Short && (r == '"' || r == utf8.RuneSelf)) {
		p.rune()
		return true
	}
	return false
}

func (p *Parser) nestedParameterStart(pe *ParamExp) (left token, quotePos Pos) {
	if pe.Short {
		return illegalTok, Pos{}
	}
	if p.r == '"' {
		quotePos = p.nextPos()
		p.rune()
	}
	if p.r != '$' {
		if quotePos.IsValid() {
			return dollar, quotePos
		}
		return illegalTok, Pos{}
	}
	switch p1 := p.peek(); p1 {
	case '{', '(':
		p.pos = p.nextPos()
		p.checkLang(p.pos, LangZsh, "nested parameter expansions")
		if p.err != nil {
			return illegalTok, Pos{}
		}
		p.rune()
		p.rune()
		if p1 == '{' {
			left = dollBrace
		} else { // '('
			left = dollParen
		}
	}
	return left, quotePos
}

func (p *Parser) paramExpParameter(pe *ParamExp) *ParamExp {
	// Check for Zsh nested parameter expressions like ${(f)"$(foo)"}.
	if left, quotePos := p.nestedParameterStart(pe); left != illegalTok {
		var wp WordPart
		switch p.tok = left; p.tok {
		case dollBrace: // ${#${nested parameter}}
			p.enterNode()
			wp = p.paramExp()
			p.leaveNode()
		case dollParen: // ${#$(nested command)}
			wp = p.cmdSubst()
		default: // dollar
			p.posErr(pe.Pos(), "invalid nested parameter expansion")
		}
		if quotePos.IsValid() {
			if p.r != '"' {
				p.nextParamToken()
				if p.tok == illegalTok {
					p.posErr(pe.Pos(), "invalid nested parameter expansion")
				} else {
					p.quoteErr(quotePos, dblQuote)
				}
			}
			pe.NestedParam = &DblQuoted{
				Left:  quotePos,
				Right: p.nextPos(),
				Parts: []WordPart{wp},
			}
			p.rune()
		} else {
			pe.NestedParam = wp
		}
		return pe
	}
	// The parameter name itself, like $foo or $?.
	switch p.r {
	case '@', '*', '#', '$', '?', '!', '-':
		r, pos := p.r, p.nextPos()
		p.rune()
		pe.Param = p.lit(pos, string(r))
	default:
		// Note that $1a is equivalent to ${1}a, but ${1a} is not.
		// POSIX Shell says the latter is unspecified behavior, so match Bash's behavior.
		pos := p.nextPos()
		if pe.Short && asciiDigit(p.r) && p.lang.in(LangZsh) {
			// Unlike other shells, zsh reads $10 as the tenth parameter.
			for p.newLit(p.r); asciiDigit(p.r) || p.r == escNewl; p.rune() {
			}
			p.val = p.endLit()
		} else if pe.Short && singleRuneParam(p.r) {
			p.val = string(p.r)
			p.rune()
		} else {
			for p.newLit(p.r); p.r != runeEOF; p.runeSkipName() {
				if !paramNameRune(p.r) && p.r != escNewl {
					break
				}
			}
			p.val = p.endLit()
			if !numberLiteral(p.val) && !ValidName(p.val) {
				if pe.Short {
					return nil // just "$"
				}
				if p.lang.in(LangZsh) && p.val == "" {
					// Zsh allows omitting the parameter name, e.g. ${:-word}.
					return pe
				}
				p.posErr(pos, "invalid parameter name")
			}
		}
		pe.Param = p.lit(pos, p.val)
	}
	return pe
}

func (p *Parser) paramExpExp(inDblQuotes bool) *Expansion {
	op := ParExpOperator(p.tok)
	p.quote = paramExpExp
	switch op {
	case MatchEmpty, ArrayExclude, ArrayIntersect:
		p.checkLang(p.pos, LangZsh, "${name%sarg}", op)
	case AlternateUnset, AlternateUnsetOrNull, DefaultUnset, DefaultUnsetOrNull,
		AssignUnset, AssignUnsetOrNull:
		if inDblQuotes {
			p.quote = paramExpExpDbl // unlike in patterns or Bash's error messages
		}
	}
	p.next()
	if op == OtherParamOps {
		if !p.tok.isLit() {
			p.curErr("@ expansion operator requires a literal")
		}
		switch p.val {
		case "a", "k", "u", "A", "E", "K", "L", "P", "U":
			p.checkLang(p.pos, langBashLike, "this expansion operator")
		case "#":
			p.checkLang(p.pos, LangMirBSDKorn, "this expansion operator")
		case "Q":
		default:
			p.curErr("invalid @ expansion operator %#q", p.val)
		}
	}
	return &Expansion{Op: op, Word: p.getWord()}
}

func (p *Parser) eitherIndex() ArithmExpr {
	lpos := p.pos
	if p.lang.in(LangZsh) {
		return p.zshSubscript(lpos)
	}
	old := p.quote
	p.quote = paramExpArithm
	p.next()
	if p.tok == star || p.tok == at {
		p.tok, p.val = _LitWord, p.tok.String()
	}
	expr := p.followArithm(leftBrack, lpos)
	p.quote = old
	p.matchedArithm(lpos, leftBrack, rightBrack)
	return expr
}

// zshSubscript parses a subscript as a word, as zsh treats the text between
// the brackets like a double-quoted string; see [Assign.Index].
func (p *Parser) zshSubscript(lpos Pos) ArithmExpr {
	var flags *FlagsArithm
	var paren *Lit // leading parentheses which are not flags, kept as text
	if p.r == '(' {
		l := p.zshFlags()
		if zshSubFlagsValid(l.Value) {
			flags = &FlagsArithm{Flags: l}
		} else {
			// zsh evaluates ${a[(1+1)*2]} as arithmetic rather than flags.
			l.Value = "(" + l.Value + ")"
			l.ValuePos = posAddCol(l.ValuePos, -1)
			l.ValueEnd = posAddCol(l.ValueEnd, 1)
			paren = l
		}
	}
	old, oldDepth := p.quote, p.nestDepth
	p.quote, p.nestDepth = zshSubscript, 0
	p.next()
	w := p.getWord()
	p.quote, p.nestDepth = old, oldDepth
	p.matchedArithm(lpos, leftBrack, rightBrack)
	if paren != nil {
		if w == nil {
			w = p.wordOne(paren)
		} else if first, ok := w.Parts[0].(*Lit); ok {
			first.Value = paren.Value + first.Value
			first.ValuePos = paren.ValuePos
		} else {
			w.Parts = append([]WordPart{paren}, w.Parts...)
		}
	}
	if flags != nil {
		if w != nil {
			flags.X = w
		}
		return flags
	}
	if w == nil {
		p.followErrExp(lpos, leftBrack)
		return nil
	}
	return w
}

// zshSubFlagsValid reports whether the text between the parentheses starting
// a zsh subscript is a sequence of subscript flags. The flags s, n, and b take
// an argument between a repeated delimiter, like (s:.:w).
func zshSubFlagsValid(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'w', 'p', 'f', 'r', 'R', 'i', 'I', 'k', 'K', 'e':
		case 's', 'n', 'b':
			i++
			if i >= len(s) {
				return false
			}
			end := strings.IndexByte(s[i+1:], s[i])
			if end < 0 {
				return false
			}
			i += 1 + end
		default:
			return false
		}
	}
	return true
}

// zshFlags lexes parenthesized zsh flags like ${(flags)name} or ${a[(flags)b]},
// with [Parser.r] at the opening paren, leaving the rune after ')' as next.
//
// For now, for simplicity, we parse flags as just a literal.
// In the future, parsing as a word is better for cases like `${(ps.$sep.)val}`.
func (p *Parser) zshFlags() *Lit {
	lparen := p.nextPos()
	p.rune()
	p.pos = p.nextPos()
	for p.newLit(p.r); p.r != runeEOF && p.r != ')'; p.rune() {
	}
	p.val = p.endLit()
	if p.r != ')' {
		p.tok = _EOF // we can only get here due to EOF
		p.matchingErr(lparen, leftParen, rightParen)
	}
	flags := p.lit(p.pos, p.val)
	p.rune()
	return flags
}

func (p *Parser) stopToken() bool {
	switch p.tok {
	case _EOF, _Newl, semicolon, and, or, andAnd, orOr, orAnd, andPipe, andBang,
		dblSemicolon, semiAnd, dblSemiAnd, semiOr, rightParen:
		return true
	case bckQuote:
		return p.backquoteEnd()
	case _LitWord:
		// Zsh does not require a semicolon to close a block.
		return p.lang.in(LangZsh) && p.val == "}"
	}
	return false
}

func (p *Parser) backquoteEnd() bool {
	return p.lastBquoteEsc < p.openBquotes
}

// ValidName returns whether val is a valid name as per the POSIX spec.
func ValidName(val string) bool { return validName(val) }

func validName[T string | []byte](val T) bool {
	if len(val) == 0 {
		return false
	}
	if asciiDigit(val[0]) {
		return false
	}
	// Names are ASCII, so there is no need to decode runes.
	for i := range len(val) {
		if !paramNameRune(val[i]) {
			return false
		}
	}
	return true
}

func numberLiteral[T string | []byte](val T) bool {
	if len(val) == 0 {
		return false
	}
	for i := range len(val) {
		if !asciiDigit(val[i]) {
			return false
		}
	}
	return true
}

// validFuncName reports whether name is a valid function name.
// Bash allows names like `a[i]`, unlike mksh.
func (p *Parser) validFuncName(name string) bool {
	switch {
	case p.lang.in(LangPOSIX):
		return ValidName(name)
	case p.lang.in(LangMirBSDKorn):
		return !strings.ContainsAny(name, "*?[]")
	}
	return true
}

func (p *Parser) hasValidIdent() bool {
	if !p.tok.isLit() {
		return false
	}
	if end := p.eqlOffs; end > 0 {
		if p.val[end-1] == '+' && p.lang.in(langBashLike|LangMirBSDKorn|LangZsh) {
			end-- // a+=x
		}
		return ValidName(p.val[:end])
	}
	return p.r == '[' // a[i]=x, as the lexer only splits after a valid name
}

func (p *Parser) getAssign(needEqual bool) *Assign {
	as := p.assign(needEqual)
	if as == nil || as.Naked || as.Array != nil || !p.zshSplit {
		return as
	}
	// Zsh does not split a '}' off the end of an assignment like `a=b}`.
	if as.Value == nil {
		as.Value = p.wordOne(p.lit(p.pos, p.val))
	} else if l, ok := as.Value.Parts[len(as.Value.Parts)-1].(*Lit); ok && l.ValueEnd == p.pos {
		l.Value += p.val
		l.ValueEnd = p.litEnd(l.ValuePos)
	} else {
		as.Value.Parts = append(as.Value.Parts, p.lit(p.pos, p.val))
	}
	p.next()
	return as
}

// assign parses an assignment, which [Parser.getAssign] wraps to keep
// a trailing '}' in its value with [LangZsh].
func (p *Parser) assign(needEqual bool) *Assign {
	as := &Assign{}
	if p.eqlOffs > 0 { // foo=bar
		nameEnd := p.eqlOffs
		if p.lang.in(langBashLike|LangMirBSDKorn|LangZsh) && p.val[p.eqlOffs-1] == '+' {
			// a+=b
			as.Append = true
			nameEnd--
		}
		as.Name = p.lit(p.pos, p.val[:nameEnd])
		// since we're not using the entire p.val
		as.Name.ValueEnd = posAddCol(as.Name.ValuePos, nameEnd)
		left := p.lit(posAddCol(p.pos, 1), p.val[p.eqlOffs+1:])
		if left.Value != "" {
			left.ValuePos = posAddCol(left.ValuePos, p.eqlOffs)
			as.Value = p.wordOne(left)
		}
		p.next()
	} else { // foo[x]=bar
		as.Name = p.lit(p.pos, p.val)
		// hasValidIdent already checks p.r is '['
		p.rune()
		p.pos = posAddCol(p.pos, 1)
		as.Index = p.eitherIndex()
		if p.spaced || p.stopToken() {
			if needEqual {
				p.followErr(as.Pos(), "a[b]", assgn)
			} else {
				as.Naked = true
				return as
			}
		}
		if p.tok == assgnParen {
			if !p.lang.in(LangZsh) {
				p.curErr("arrays cannot be nested")
				return nil
			}
			// zsh allows a[i]=(values...).
			// assgnParen consumed both '=' and '(',
			// so rewrite as leftParen for array parsing below.
			p.tok = leftParen
			p.pos = posAddCol(p.pos, 1)
		} else {
			if len(p.val) > 0 && p.val[0] == '+' {
				as.Append = true
				p.val = p.val[1:]
				p.pos = posAddCol(p.pos, 1)
			}
			if len(p.val) < 1 || p.val[0] != '=' {
				if as.Append {
					p.followErr(as.Pos(), "a[b]+", assgn)
				} else {
					p.followErr(as.Pos(), "a[b]", assgn)
				}
				return nil
			}
			p.pos = posAddCol(p.pos, 1)
			p.val = p.val[1:]
			if p.val == "" {
				p.next()
			}
		}
	}
	if p.spaced || p.stopToken() {
		return as
	}
	if as.Value == nil && p.tok == leftParen {
		p.checkLang(p.pos, langBashLike|LangMirBSDKorn|LangZsh, "arrays")
		as.Array = &ArrayExpr{Lparen: p.pos}
		newQuote := p.quote
		if p.lang.in(langBashLike | LangZsh) {
			newQuote = arrayElems
		}
		old := p.preNested(newQuote)
		p.next()
		p.got(_Newl)
		for p.tok != _EOF && p.tok != rightParen {
			ae := &ArrayElem{}
			ae.Comments, p.accComs = p.accComs, nil
			if p.tok == leftBrack {
				left := p.pos
				ae.Index = p.eitherIndex()
				if p.tok == assgnParen {
					p.curErr("arrays cannot be nested")
					return nil
				}
				p.follow(left, `[x]`, assgn)
			}
			if ae.Value = p.getWord(); ae.Value == nil {
				switch p.tok {
				case _Newl, rightParen, leftBrack:
					// an empty value, like in "[0]= [1]=x"
				default:
					p.curErr("array element values must be words")
					return nil
				}
			}
			if len(p.accComs) > 0 {
				c := p.accComs[0]
				if c.Pos().Line() == ae.End().Line() {
					ae.Comments = append(ae.Comments, c)
					p.accComs = p.accComs[1:]
				}
			}
			as.Array.Elems = append(as.Array.Elems, ae)
			p.got(_Newl)
		}
		as.Array.Last, p.accComs = p.accComs, nil
		p.postNested(old)
		as.Array.Rparen = p.matched(as.Array.Lparen, leftParen, rightParen)
	} else if w := p.getWord(); w != nil {
		if as.Value == nil {
			as.Value = w
		} else {
			as.Value.Parts = append(as.Value.Parts, w.Parts...)
		}
	}
	return as
}

func (p *Parser) peekRedir() bool {
	switch p.tok {
	case _LitRedir, rdrOut, appOut, rdrIn, rdrInOut, dplIn, dplOut,
		rdrClob, appClob, hdoc, dashHdoc, wordHdoc,
		rdrAll, rdrAllClob, appAll, appAllClob:
		return true
	}
	return false
}

func (p *Parser) doRedirect(s *Stmt) {
	r := &Redirect{}
	s.Redirs = append(s.Redirs, r)
	r.N = p.getLit()
	if r.N != nil && r.N.Value[0] == '{' {
		p.checkLang(r.N.Pos(), langBashLike|LangZsh, "`{varname}` redirects")
	}
	r.Op, r.OpPos = RedirOperator(p.tok), p.pos
	switch r.Op {
	case RdrAll, AppAll:
		p.checkLang(p.pos, langBashLike|LangMirBSDKorn|LangZsh, "%#q redirects", r.Op)
	case AppClob, RdrAllClob, AppAllClob:
		p.checkLang(p.pos, LangZsh, "%#q redirects", r.Op)
	}
	p.next()
	switch r.Op {
	case Hdoc, DashHdoc:
		old := p.quote
		p.quote, p.forbidNested = hdocWord, true
		r.Word = p.followWordTok(token(r.Op), r.OpPos)
		if r.Word != nil {
			// Only queue heredocs with a word, unlike a broken "<<" alone.
			p.heredocs = append(p.heredocs, r)
		}
		p.quote, p.forbidNested = old, false
		if p.tok == _Newl {
			p.gotLineCom(s)
			p.doHeredocs()
		}
	case WordHdoc:
		p.checkLang(r.OpPos, langBashLike|LangMirBSDKorn|LangZsh, "herestrings")
		fallthrough
	default:
		r.Word = p.followWordTok(token(r.Op), r.OpPos)
	}
}

func (p *Parser) getStmt(readEnd, binCmd bool) *Stmt {
	n := p.openNodes
	s := p.getStmtNested(readEnd, binCmd)
	p.openNodes = n
	return s
}

func (p *Parser) getStmtNested(readEnd, binCmd bool) *Stmt {
	p.enterNode()
	s := p.newStmt(p.pos)
	if p.atZshCoproc() {
		s.Comments, p.accComs = p.accComs, nil
		if p.coprocClause(s); p.err != nil {
			return nil
		}
	} else if p.gotNegation(s) {
		s.Comments, p.accComs = p.accComs, nil
	} else if s = p.gotStmtPipe(s, false); s == nil || p.err != nil {
		return nil
	}
	// instead of using recursion, iterate manually
	for p.tok == andAnd || p.tok == orOr {
		if binCmd {
			// left associativity: in a list of BinaryCmds, the
			// right recursion should only read a single element
			return s
		}
		// Each operator in a chain nests the syntax tree one level deeper.
		p.enterNode()
		b := &BinaryCmd{
			OpPos: p.pos,
			Op:    BinCmdOperator(p.tok),
			X:     s,
		}
		p.next()
		p.got(_Newl)
		b.Y = p.getStmt(false, true)
		if b.Y == nil || p.err != nil {
			if p.recoverError() {
				b.Y = &Stmt{Position: recoveredPos}
			} else {
				p.followErr(b.OpPos, b.Op, noQuote("a statement"))
				return nil
			}
		}
		s = p.newStmt(s.Position)
		s.Cmd = b
		s.Comments, b.X.Comments = b.X.Comments, nil
	}
	if readEnd {
		switch p.tok {
		case semicolon, and, orAnd, andPipe, andBang:
			s.Background = p.tok == and
			s.Coprocess = p.tok == orAnd
			s.Disown = p.tok == andPipe || p.tok == andBang
			s.Semicolon = p.pos
			p.next()
		}
		p.gotLineCom(s)
	}
	return s
}

// gotNegation parses a leading `!` into s, reporting whether it is a lone `!`
// with no command to negate, which Bash and Zsh accept.
func (p *Parser) gotNegation(s *Stmt) (lone bool) {
	if _, ok := p.gotRsrv("!"); !ok {
		return false
	}
	s.Negated = true
	if p.stopToken() {
		switch {
		case p.lang.in(langBashLike):
			if p.bashListEnd() {
				return true
			}
		case p.lang.in(LangZsh):
			// Not in a pipeline nor before `&`.
			switch p.tok {
			case or, orAnd, and, andPipe, andBang:
			default:
				return true
			}
		}
		p.posErr(s.Pos(), `%#q cannot form a statement alone`, exclMark)
	}
	if _, ok := p.gotRsrv("!"); ok {
		p.posErr(s.Pos(), `cannot negate a command multiple times`)
	}
	return false
}

// bashListEnd reports whether the current token may end a whole list in Bash,
// which is the only place where it accepts a `!` or `time` without a command.
func (p *Parser) bashListEnd() bool {
	switch p.tok {
	case _EOF, _Newl, semicolon, and, bckQuote:
		return true
	}
	return false
}

// gotLineCom attaches the comment which ended the logical line to s.
func (p *Parser) gotLineCom(s *Stmt) {
	if len(p.accComs) > 0 && p.accComs[0].Hash == p.lineCom {
		s.Comments = append(s.Comments, p.accComs[0])
		p.accComs = p.accComs[1:]
	}
}

// posixReserved reports a word which POSIX says may be reserved with
// unspecified results, as an error is more helpful than parsing it as a
// command name. It is only reserved when it starts a command,
// so not after a redirect.
func (p *Parser) posixReserved(s *Stmt, pos Pos, feature string) {
	if len(s.Redirs) == 0 {
		p.checkLang(pos, langBashLike|LangMirBSDKorn|LangZsh, "%s", feature)
	}
}

func (p *Parser) gotStmtPipe(s *Stmt, binCmd bool) *Stmt {
	s.Comments, p.accComs = p.accComs, nil
	for p.peekRedir() {
		p.doRedirect(s)
	}
	redirsStart := len(s.Redirs)
	switch p.tok {
	case _LitWord:
		if p.gotBlock(s) {
			break
		}
		// Set for POSIX words which [Parser.posixReserved] rejects
		// unless they name a func declaration.
		var rsrvFeature string
		switch p.val {
		case "if":
			p.ifClause(s)
		case "while", "until":
			p.whileClause(s)
		case "for":
			p.forClause(s)
		case "foreach":
			if p.lang.in(LangZsh) {
				p.forClause(s)
			}
		case "repeat":
			if p.lang.in(LangZsh) {
				p.repeatClause(s)
			}
		case "end":
			if p.lang.in(LangZsh) {
				p.curErr("%#q can only be used to end a `foreach`", p.val)
			}
		case "case":
			p.caseClause(s)
		case "}", "then", "elif", "else", "fi", "do", "done", "esac", "!":
			// Only reserved as the first word, so not after a redirect,
			// except in zsh.
			if redirsStart > 0 && !p.lang.in(LangZsh) {
				break
			}
			switch p.val {
			case "}":
				p.curErr(`%#q can only be used to close a block`, rightBrace)
			case "then", "elif", "else":
				p.curErr("%#q can only be used in an `if`", p.val)
			case "fi":
				p.curErr("%#q can only be used to end an `if`", p.val)
			case "do":
				p.curErr(`%#q can only be used in a loop`, p.val)
			case "done":
				p.curErr(`%#q can only be used to end a loop`, p.val)
			case "esac":
				p.curErr("%#q can only be used to end a `case`", p.val)
			case "!":
				if !s.Negated {
					p.curErr(`%#q can only be used in full statements`, exclMark)
				}
			}
		case "in":
			// Like the words above, but zsh does not reserve it.
			if redirsStart == 0 && !p.lang.in(LangZsh) {
				p.curErr("%#q can only be used in a `for` or `case`", p.val)
			}
		case "[[", "]]":
			if !p.lang.in(langBashLike | LangMirBSDKorn | LangZsh) {
				// Unlike `function` and `select`, not valid func names either.
				p.posixReserved(s, p.pos, "`[[ ]]` tests")
			} else if p.val == "[[" {
				p.testClause(s)
			} else {
				p.curErr(`%#q can only be used to close a test`, dblRightBrack)
			}
		case "let":
			if p.lang.in(langBashLike | LangMirBSDKorn | LangZsh) {
				p.letClause(s)
			}
		case "function":
			if p.lang.in(langBashLike | LangMirBSDKorn | LangZsh) {
				p.bashFuncDecl(s)
			} else {
				rsrvFeature = "`function` declarations"
			}
		case "declare", "local", "export", "readonly", "typeset", "nameref":
			if p.isDeclKeyword() {
				p.declClause(s, nil)
			}
		case "time":
			// Bash's grammar only has `time` before a whole pipeline, so it is
			// a command name after a pipe, even though its manual lists `time`
			// among the words reserved as the first word of any command.
			// mksh and zsh time the rest of the pipeline instead.
			if p.lang.in(LangMirBSDKorn|LangZsh) || (p.lang.in(langBashLike) && !binCmd) {
				p.timeClause(s)
			}
		case "coproc":
			switch {
			case p.lang.in(langBashLike): // Note that mksh lacks this one.
				p.coprocClause(s)
			case p.lang.in(LangZsh):
				// Like `!`, parsed by getStmt and timeClause before a pipeline.
				if s.Negated {
					p.curErr("%#q cannot be negated", p.val)
				} else {
					p.curErr("%#q can only be used to start a pipeline", p.val)
				}
			}
		case "select":
			if p.lang.in(langBashLike | LangMirBSDKorn | LangZsh) {
				p.forClause(s)
			} else {
				rsrvFeature = "`select` loops"
			}
		case "@test":
			if p.lang.in(LangBats) {
				p.testDecl(s)
			}
		}
		if s.Cmd != nil {
			break
		}
		if p.hasValidIdent() {
			p.callExpr(s, nil)
			break
		}
		name := p.lit(p.pos, p.val)
		p.next()
		// In zsh, ( after a word is a glob qualifier unless followed
		// immediately by ), which is the func declaration syntax.
		if p.tok == leftParen && (!p.lang.in(LangZsh) || p.r == ')') {
			p.next()
			p.follow(name.ValuePos, "foo(", rightParen)
			if !p.validFuncName(name.Value) {
				p.posErr(name.Pos(), "invalid func name")
			}
			p.funcDecl(s, name.ValuePos, false, true, name)
		} else {
			if rsrvFeature != "" {
				p.posixReserved(s, name.ValuePos, rsrvFeature)
			}
			w := p.wordOne(name)
			if p.lang.in(LangZsh) && !p.spaced {
				w.Parts = append(w.Parts, p.wordParts(nil)...)
			}
			p.callExpr(s, w)
		}
	case bckQuote:
		if p.backquoteEnd() {
			break
		}
		fallthrough
	case _Lit, dollBrace, dollDblParen, dollParen, dollar, cmdIn, assgnParen, cmdOut,
		sglQuote, dollSglQuote, dblQuote, dollDblQuote, dollBrack,
		globQuest, globStar, globPlus, globAt, globExcl:
		if p.gotBlock(s) {
			break
		}
		if p.hasValidIdent() {
			p.callExpr(s, nil)
			break
		}
		w := p.wordAnyNumber()
		if p.got(leftParen) {
			p.posErr(w.Pos(), "invalid func name")
		}
		p.callExpr(s, w)
	case leftParen:
		// In mksh, `()` is an empty subshell.
		if p.r == ')' && !p.lang.in(LangMirBSDKorn) {
			p.rune()
			fpos := p.pos
			p.next()
			p.checkLang(fpos, LangZsh, "anonymous functions")
			p.funcDecl(s, fpos, false, true)
			break
		}
		p.subshell(s)
	case dblLeftParen:
		if p.dblParenArithm() {
			p.rune()
			p.arithmExpCmd(s)
		} else {
			p.subshell(s)
		}
	}
	if s.Cmd == nil && len(s.Redirs) == 0 {
		// No statement found; leave the comments for the caller.
		p.accComs = append(s.Comments, p.accComs...)
		return nil
	}
	if redirsStart > 0 && s.Cmd != nil {
		if _, ok := s.Cmd.(*CallExpr); !ok {
			p.checkLang(s.Pos(), LangZsh, "redirects before compound commands")
		}
	}
	for p.peekRedir() {
		p.doRedirect(s)
	}
	// instead of using recursion, iterate manually
	openNodes := p.openNodes
	for p.tok == or || p.tok == orAnd {
		if binCmd {
			// left associativity: in a list of BinaryCmds, the
			// right recursion should only read a single element
			break
		}
		if p.tok == orAnd && p.lang.in(LangMirBSDKorn) {
			// No need to check for LangPOSIX, as on that language
			// we parse |& as two tokens.
			break
		}
		// Each operator in a chain nests the syntax tree one level deeper.
		p.enterNode()
		b := &BinaryCmd{OpPos: p.pos, Op: BinCmdOperator(p.tok), X: s}
		p.next()
		p.got(_Newl)
		if b.Y = p.gotStmtPipe(p.newStmt(p.pos), true); b.Y == nil || p.err != nil {
			if p.recoverError() {
				b.Y = &Stmt{Position: recoveredPos}
			} else {
				p.followErr(b.OpPos, b.Op, noQuote("a statement"))
				break
			}
		}
		s = p.newStmt(s.Position)
		s.Cmd = b
		s.Comments, b.X.Comments = b.X.Comments, nil
		// in "! x | y", the bang applies to the entire pipeline
		s.Negated = b.X.Negated
		b.X.Negated = false
	}
	p.openNodes = openNodes
	return s
}

func (p *Parser) subshell(s *Stmt) {
	sub := &Subshell{Lparen: p.pos}
	old := p.preNested(subCmd)
	// Unlike command substitutions, a subshell reads pending heredocs
	// at its first newline.
	p.buriedHdocs = old.buriedHdocs
	p.hdocParenEnd = old.hdocParenEnd // only within a substitution
	p.next()
	sub.Stmts, sub.Last = p.followStmts("(", sub.Lparen)
	p.postNested(old)
	sub.Rparen = p.matched(sub.Lparen, leftParen, rightParen)
	s.Cmd = sub
}

func (p *Parser) arithmExpCmd(s *Stmt) {
	ar := &ArithmCmd{Left: p.pos}
	old := p.preNested(arithmExpr)
	p.next()
	if p.got(hash) {
		p.checkLang(ar.Pos(), LangMirBSDKorn, "unsigned expressions")
		ar.Unsigned = true
	}
	ar.X = p.arithmExpr(false) // can be empty, as in (( ))
	ar.Right = p.arithmEnd(dblLeftParen, ar.Left, old)
	s.Cmd = ar
}

// gotBlock parses a block if the current token in command position opens one,
// as well as a zsh `{ try-list } always { always-list }`.
func (p *Parser) gotBlock(s *Stmt) bool {
	b := p.openBlock()
	if b == nil {
		return false
	}
	if p.tok != _LitWord || p.val != "always" {
		s.Cmd = b
		return true
	}
	// "always" must directly follow the closing brace on the same line.
	p.checkLang(p.pos, LangZsh, "`always` blocks")
	tc := &TryClause{Try: b, AlwaysPos: p.pos}
	p.next()
	for p.got(_Newl) || p.got(semicolon) {
	}
	if tc.Always = p.openBlock(); tc.Always == nil {
		if !p.recoverError() {
			p.followErr(tc.AlwaysPos, "always", "{")
		}
		// Keep the node complete even in a partial tree after an error.
		tc.Always = &Block{Lbrace: recoveredPos, Rbrace: recoveredPos}
	}
	s.Cmd = tc
	return true
}

// openBlock parses a block if the current token in command position opens one,
// returning nil otherwise. Zsh also allows `{}`, and splits a leading `{`
// off any longer word, as in `{foo bar}`.
func (p *Parser) openBlock() *Block {
	lbrace := p.pos
	switch {
	case p.tok == _LitWord && p.val == "{":
		p.next()
		return p.blockBody(lbrace)
	case p.tok == _LitWord && p.val == "{}" && p.lang.in(LangZsh):
		b := &Block{Lbrace: lbrace, Rbrace: posAddCol(lbrace, 1)}
		b.Last, p.accComs = p.accComs, nil // e.g. `always # c\n{}`
		p.next()
		return b
	case !p.lang.in(LangZsh), p.tok != _LitWord && p.tok != _Lit,
		!strings.HasPrefix(p.val, "{"), p.val == "{}",
		strings.HasPrefix(p.val, "{#"): // would start a comment
		return nil
	}
	end := zshLbraceEnd(p.val)
	if end == 0 && p.zshBraceDepth > 0 {
		p.zshBraceDepth-- // the lexer counted the leading '{' as open
	}
	rest := p.val[1:]
	if rest == "" { // followed by a quote or expansion, as in `{$foo}`
		p.next()
		return p.blockBody(lbrace)
	}
	p.pos = posAddCol(p.pos, 1)
	if p.eqlOffs > 0 {
		p.eqlOffs--
	}
	if p.tok == _LitWord && end == len(p.val) {
		// The '}' closing the leading '{' ends the word, and is now unmatched.
		rbrace := posAddCol(p.pos, len(rest)-1)
		if p.zshRbrace.IsValid() {
			// A '}' was already split off the word, as in `{{foo}}`.
			p.zshKeptRbrace = rbrace
		} else if p.r != '(' && !strings.Contains(rest, "\n") {
			rest = rest[:len(rest)-1]
			p.zshRbrace = rbrace
		}
	}
	p.val = rest
	return p.blockBody(lbrace)
}

// zshLbraceEnd returns the offset just past the '}' which closes the '{'
// starting a literal, or zero if there is none.
func zshLbraceEnd(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // escaped byte follows
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

func (p *Parser) blockBody(lbrace Pos) *Block {
	b := &Block{Lbrace: lbrace}
	b.Stmts, b.Last = p.followStmts("{", b.Lbrace, "}")
	b.Rbrace, _ = p.matchedRsrv(b.Lbrace, leftBrace, rightBrace)
	return b
}

func (p *Parser) ifClause(s *Stmt) {
	rootIf := &IfClause{Position: p.pos}
	p.next()
	rootIf.Cond, rootIf.CondLast = p.followStmts("if", rootIf.Position, "then")
	rootIf.ThenPos = p.followRsrv(rootIf.Position, "if <cond>", "then")
	rootIf.Then, rootIf.ThenLast = p.followStmts("then", rootIf.ThenPos, "fi", "elif", "else")
	curIf := rootIf
	openNodes := p.openNodes
	for p.tok == _LitWord && p.val == "elif" {
		// Each elif nests the syntax tree one level deeper.
		p.enterNode()
		elf := &IfClause{Position: p.pos}
		curIf.Last, p.accComs = p.accComs, nil
		p.next()
		elf.Cond, elf.CondLast = p.followStmts("elif", elf.Position, "then")
		elf.ThenPos = p.followRsrv(elf.Position, "elif <cond>", "then")
		elf.Then, elf.ThenLast = p.followStmts("then", elf.ThenPos, "fi", "elif", "else")
		curIf.Else = elf
		curIf = elf
	}
	if elsePos, ok := p.gotRsrv("else"); ok {
		curIf.Last, p.accComs = p.accComs, nil
		els := &IfClause{Position: elsePos}
		els.Then, els.ThenLast = p.followStmts("else", els.Position, "fi")
		curIf.Else = els
		curIf = els
	}
	curIf.Last, p.accComs = p.accComs, nil
	rootIf.FiPos, rootIf.FiEnd = p.stmtEnd(rootIf, "if", "fi")
	p.openNodes = openNodes
	for els := rootIf.Else; els != nil; els = els.Else {
		// All the nested IfClauses share the same FiPos and FiEnd.
		els.FiPos, els.FiEnd = rootIf.FiPos, rootIf.FiEnd
	}
	s.Cmd = rootIf
}

// whileClause parses a while or until loop.
func (p *Parser) whileClause(s *Stmt) {
	rsrv := p.val
	wc := &WhileClause{WhilePos: p.pos, Until: rsrv == "until"}
	p.next()
	// A zsh loop condition ends at a statement not followed by a separator,
	// so that the body can follow as in `while ((x)) { body }`.
	p.unsepEnds = p.lang.in(LangZsh)
	wc.Cond, wc.CondLast = p.followStmts(rsrv, wc.WhilePos, "do")
	p.unsepEnds = false // followStmts may return without parsing a list
	var end string
	wc.DoPos, end, wc.Do, wc.DoLast, wc.DonePos, wc.DoneEnd = p.loopBody(s, wc, rsrv)
	wc.Braces, wc.Short = end == "}", end == ""
	s.Cmd = wc
}

// forClause parses a for, foreach, or select loop.
func (p *Parser) forClause(s *Stmt) {
	rsrv := p.val
	fc := &ForClause{ForPos: p.pos, Select: rsrv == "select"}
	p.next()
	fc.Loop = p.loop(rsrv, fc.ForPos)
	var end string
	fc.DoPos, end, fc.Do, fc.DoLast, fc.DonePos, fc.DoneEnd = p.loopBody(s, fc, rsrv)
	fc.Braces, fc.Foreach, fc.Short = end == "}", end == "end", end == ""
	s.Cmd = fc
}

func (p *Parser) repeatClause(s *Stmt) {
	rc := &RepeatClause{RepeatPos: p.pos}
	p.next()
	rc.Count = p.followWordTok("repeat", rc.RepeatPos)
	var end string
	rc.DoPos, end, rc.Do, rc.DoLast, rc.DonePos, rc.DoneEnd = p.loopBody(s, rc, "repeat")
	rc.Braces, rc.Short = end == "}", end == ""
	s.Cmd = rc
}

// loopBody parses the body of the loop n, as `do list done` or `{ list }`.
// With [LangZsh], it can also be `list end` in a foreach loop,
// or a single statement in the short form, for which it returns an empty end.
func (p *Parser) loopBody(s *Stmt, n Node, rsrv string) (doPos Pos, end string, body []*Stmt, last []Comment, donePos, doneEnd Pos) {
	// Comments left over from the header go before the body,
	// including those between zsh's parenthesized words.
	s.Comments, p.accComs = append(s.Comments, p.accComs...), nil
	if p.lang.in(LangZsh) {
		for p.got(semicolon) || p.got(_Newl) {
		}
	}
	start := "do"
	end = "done"
	if pos, ok := p.gotRsrv("{"); ok {
		p.checkLang(pos, langBashLike|LangMirBSDKorn|LangZsh, "%s loops with braces", rsrv)
		doPos = pos
		start, end = "{", "}"
	} else if pos, ok := p.gotRsrv("do"); ok {
		doPos = pos
	} else if !p.lang.in(LangZsh) {
		header := rsrv + " foo [in words]"
		if _, ok := n.(*WhileClause); ok {
			header = rsrv + " <cond>"
		}
		doPos = p.followRsrv(n.Pos(), header, "do")
	} else if rsrv == "foreach" {
		start, end = "foreach", "end"
	} else {
		end = ""
	}
	switch {
	case end != "":
		body, last = p.followStmts(start, doPos, end)
		donePos, doneEnd = p.stmtEnd(n, rsrv, end)
	case p.tok == _LitWord && slices.Contains(p.stops[:], p.val):
		// The short form, allowed by zsh's SHORT_LOOPS option, which is on by default.
		// Like zsh, allow an empty body, such as before the enclosing list's closing word.
		// Any comments are left for the enclosing list.
	default:
		stmt := p.getStmt(false, false)
		switch {
		case stmt != nil:
			// Comments before the body go before the implied `do`, as with the long form.
			s.Comments, stmt.Comments = append(s.Comments, stmt.Comments...), nil
			body = []*Stmt{stmt}
		case p.tok == and || p.tok == andPipe || p.tok == andBang:
			// Unlike `|` or `&&`, zsh does not allow backgrounding an empty body.
			p.invalidStmtStart()
		}
	}
	return doPos, end, body, last, donePos, doneEnd
}

func (p *Parser) loop(ftok string, fpos Pos) Loop {
	if ftok != "for" {
		return p.wordIter(ftok, fpos)
	}
	switch p.tok {
	case leftParen, dblLeftParen:
		p.checkLang(p.pos, langBashLike|LangZsh, "c-style fors")
	}
	if p.tok == dblLeftParen {
		cl := &CStyleLoop{Lparen: p.pos}
		p.rune()
		old := p.preNested(arithmExpr)
		p.next()
		cl.Init = p.arithmExpr(false)
		if !p.got(dblSemicolon) {
			p.follow(p.pos, "expr", semicolon)
			cl.Cond = p.arithmExpr(false)
			p.follow(p.pos, "expr", semicolon)
		}
		cl.Post = p.arithmExpr(false)
		cl.Rparen = p.arithmEnd(dblLeftParen, cl.Lparen, old)
		p.got(semicolon)
		p.got(_Newl)
		return cl
	}
	return p.wordIter(ftok, fpos)
}

func (p *Parser) wordIter(ftok string, fpos Pos) *WordIter {
	wi := &WordIter{}
	if wi.Name = p.getLit(); wi.Name == nil {
		p.followErr(fpos, ftok, noQuote("a literal"))
	}
	for ftok != "select" && p.tok == _LitWord && ValidName(p.val) && !isKeyword(p.val, p.lang, true) {
		if wi.Names == nil {
			p.checkLang(fpos, LangZsh, "multi-name for loops")
			wi.Names = []*Lit{wi.Name}
			wi.Name = nil
		}
		wi.Names = append(wi.Names, p.getLit())
	}
	if p.got(semicolon) {
		p.got(_Newl)
		return wi
	}
	newLine := p.got(_Newl)
	zsh := p.lang.in(LangZsh)
	if pos, ok := p.gotRsrv("in"); ok {
		wi.InPos = pos
		for !p.stopToken() {
			p.wordIterItem(wi)
		}
		semi := p.got(semicolon)
		newl := p.got(_Newl)
		if zsh && !semi && !newl && !p.recoverError() {
			// Without the separator, zsh would not know where the words end.
			p.followErr(fpos, ftok+" foo in words", noQuote("`;` or a newline"))
		}
	} else if zsh && !newLine && p.tok == leftParen && p.r != ')' {
		// Zsh's alternate form, where newlines and semicolons may separate the words.
		wi.Lparen = p.pos
		p.next()
		for p.tok != rightParen && p.tok != _EOF {
			if !p.got(_Newl) && !p.got(semicolon) {
				p.wordIterItem(wi)
			}
		}
		wi.Rparen = p.matched(wi.Lparen, leftParen, rightParen)
	} else {
		do := p.tok == _LitWord && p.val == "do"
		// With zsh, the body can also follow in braces or in the short form,
		// like `for i\n echo $i` or `for i () echo $i` with an anonymous function.
		zshBody := zsh && (newLine || p.tok == leftParen || (p.tok == _LitWord && p.val == "{"))
		if !do && !zshBody {
			want := "`in`, `do`, `;`, or a newline"
			if zsh {
				want = "`in`, `(`, `do`, `{`, `;`, or a newline"
			}
			p.followErr(fpos, ftok+" foo", noQuote(want))
		}
	}
	return wi
}

func (p *Parser) wordIterItem(wi *WordIter) {
	if w := p.getWord(); w == nil {
		p.curErr("word list can only contain words")
	} else {
		wi.Items = append(wi.Items, w)
	}
}

func (p *Parser) caseClause(s *Stmt) {
	cc := &CaseClause{Case: p.pos}
	p.next()
	cc.Word = p.getWord()
	if cc.Word == nil {
		p.followErr(cc.Case, "case", noQuote("a word"))
	}
	end := "esac"
	p.got(_Newl)
	// Like the comments in a for clause's header,
	// the comments before "in" belong to its statement.
	s.Comments, p.accComs = append(s.Comments, p.accComs...), nil
	if pos, ok := p.gotRsrv("{"); ok {
		cc.In = pos
		cc.Braces = true
		p.checkLang(cc.Pos(), LangMirBSDKorn|LangZsh, "`case i {`")
		end = "}"
	} else {
		cc.In = p.followRsrv(cc.Case, "case x", "in")
	}
	cc.Items = p.caseItems(end)
	cc.Last, p.accComs = p.accComs, nil
	cc.Esac, cc.EsacEnd = p.stmtEnd(cc, "case", end)
	s.Cmd = cc
}

func (p *Parser) caseItems(stop string) (items []*CaseItem) {
	p.got(_Newl)
	for p.tok != _EOF && (p.tok != _LitWord || p.val != stop) {
		ci := &CaseItem{}
		ci.Comments, p.accComs = p.accComs, nil
		// A zsh glob flag like `(#i)` is part of the first pattern.
		if p.tok == leftParen && (!p.lang.in(LangZsh) || p.r != '#') {
			ci.Lparen = p.pos
			p.next()
		}
		for p.tok != _EOF {
			if w := p.getWord(); w == nil {
				p.curErr("case patterns must consist of words")
			} else {
				ci.Patterns = append(ci.Patterns, w)
			}
			if p.tok == rightParen && ci.Lparen.IsValid() && p.lang.in(LangZsh) {
				p.zshCaseGroup(ci)
			}
			if p.tok == rightParen {
				ci.Rparen = p.pos
				break
			}
			if !p.got(or) {
				p.curErr("case patterns must be separated with %#q", or)
			}
		}
		if len(ci.Patterns) == 0 { // reached EOF right after "("
			if !p.recoverError() {
				p.curErr("case patterns must consist of words")
			}
			ci.Patterns = append(ci.Patterns, p.wordOne(&Lit{ValuePos: recoveredPos}))
			ci.Rparen = recoveredPos
		}
		old := p.preNested(switchCase)
		p.next()
		ci.Stmts, ci.Last = p.stmtList(stop)
		p.postNested(old)
		switch p.tok {
		case dblSemicolon, semiAnd, dblSemiAnd, semiOr:
		default:
			ci.Op = Break
			items = append(items, ci)
			return items
		}
		ci.Last = append(ci.Last, p.accComs...)
		p.accComs = nil
		ci.OpPos = p.pos
		ci.Op = CaseOperator(p.tok)
		p.next()
		p.got(_Newl)

		// Split the comments:
		//
		// case x in
		// a)
		//   foo
		//   ;;
		//   # comment for a
		// # comment for b
		// b)
		//   [...]
		split := p.alignedComsStart()
		ci.Comments = append(ci.Comments, p.accComs[:split]...)
		p.accComs = p.accComs[split:]

		items = append(items, ci)
	}
	return items
}

// zshCaseGroup treats the parentheses around zsh case patterns as a glob group
// in the first pattern if more of it or `)` follows, like `(a|b)c)` or `(a))`.
// Only literal patterns without blanks are supported, and not `(a)|b)`.
func (p *Parser) zshCaseGroup(ci *CaseItem) {
	if strings.ContainsRune(" \t\r\n;&|<>", p.r) || p.r == runeEOF || p.r == escNewl {
		return // the parentheses surround the patterns
	}
	lits := make([]string, len(ci.Patterns))
	end := ci.Lparen
	for i, w := range ci.Patterns {
		if lits[i] = w.Lit(); lits[i] == "" || w.Pos() != posAddCol(end, 1) {
			return
		}
		end = w.End()
	}
	if p.pos != end {
		return
	}
	group := &Lit{
		ValuePos: ci.Lparen,
		ValueEnd: posAddCol(end, 1),
		Value:    "(" + strings.Join(lits, "|") + ")",
	}
	ci.Lparen = Pos{}
	wordCont := p.wordCont
	p.wordCont = true // like `(a)#b)`
	p.next()
	p.wordCont = wordCont
	ci.Patterns = []*Word{{Parts: p.wordParts([]WordPart{group})}}
}

func (p *Parser) testClause(s *Stmt) {
	tc := &TestClause{Left: p.pos}
	old := p.preNested(testExpr)
	p.next()
	if tc.X = p.testExprBinary(0); tc.X == nil {
		p.followErrExp(tc.Left, dblLeftBrack)
	}
	// Like the comments in a for clause's header,
	// the comments inside the test belong to its statement.
	s.Comments = append(s.Comments, p.accComs...)
	p.accComs = nil
	tc.Right, tc.RightEnd = p.matchedRsrv(tc.Left, dblLeftBrack, dblRightBrack)
	p.postNested(old)
	s.Cmd = tc
}

// testExprBinary parses a test whose binary operators bind at least as tightly
// as level: 0 for `||`, 1 for `&&`, and 2 for the rest. Like in Bash,
// `!` binds tighter than `&&`, which binds tighter than `||`.
func (p *Parser) testExprBinary(level int) TestExpr {
	p.got(_Newl)
	p.enterNode()
	defer p.leaveNode()
	var left TestExpr
	if level == 2 {
		left = p.testExprUnary()
	} else {
		left = p.testExprBinary(level + 1)
	}
	if left == nil {
		return left
	}
	p.got(_Newl)
	switch p.tok {
	case andAnd, orOr:
		if (p.tok == orOr && level > 0) || (p.tok == andAnd && level > 1) {
			return left
		}
	case _LitWord:
		if p.val == "]]" {
			return left
		}
		if p.tok = token(testBinaryOp(p.val)); p.tok == illegalTok {
			p.curErr("not a valid test operator: %#q", p.val)
		}
	case rdrIn, rdrOut:
	case _EOF, rightParen:
		return left
	case _Lit:
		p.curErr("test operator words must consist of a single literal")
	default:
		p.curErr("not a valid test operator: %#q", p.tok)
	}
	b := &BinaryTest{
		OpPos: p.pos,
		Op:    BinTestOperator(p.tok),
		X:     left,
	}
	switch b.Op {
	case AndTest, OrTest:
		p.next()
		if b.Y = p.testExprBinary(level); b.Y == nil {
			p.followErrExp(b.OpPos, b.Op)
		}
	case TsReMatch:
		p.checkLang(p.pos, langBashLike|LangZsh, "regex tests")
		p.rxOpenParens = 0
		p.quote = testExprRegexp
		fallthrough
	default:
		if _, ok := b.X.(*Word); !ok {
			p.posErr(b.OpPos, "expected %#q, %#q or %#q after complex expr",
				AndTest, OrTest, dblRightBrack)
		}
		p.next()
		p.testZshNewl()
		b.Y = p.followWordTok(token(b.Op), b.OpPos)
		if b.Op == TsReMatch {
			// The token after the regular expression, like a newline or `&&`,
			// may not have ended its state.
			p.quote = testExpr
		}
	}
	return b
}

func (p *Parser) testExprUnary() TestExpr {
	switch p.tok {
	case _EOF, rightParen:
		return nil
	case _LitWord:
		op := token(testUnaryOp(p.val))
		switch op {
		case illegalTok:
		case tsRefVar: // not available in mksh or zsh
			if p.lang.in(langBashLike) {
				p.tok = op
			}
		case tsModif: // not available in mksh
			if p.lang.in(langBashLike | LangZsh) {
				p.tok = op
			}
		default:
			p.tok = op
		}
	}
	switch p.tok {
	case exclMark:
		u := &UnaryTest{OpPos: p.pos, Op: TsNot}
		p.next()
		if u.X = p.testExprBinary(2); u.X == nil {
			p.followErrExp(u.OpPos, u.Op)
		}
		return u
	case tsExists, tsRegFile, tsDirect, tsCharSp, tsBlckSp, tsNmPipe,
		tsSocket, tsSmbLink, tsSticky, tsGIDSet, tsUIDSet, tsGrpOwn,
		tsUsrOwn, tsModif, tsRead, tsWrite, tsExec, tsNoEmpty,
		tsFdTerm, tsEmpStr, tsNempStr, tsOptSet, tsVarSet, tsRefVar:
		u := &UnaryTest{OpPos: p.pos, Op: UnTestOperator(p.tok)}
		p.next()
		p.testZshNewl()
		u.X = p.followWordTok(token(u.Op), u.OpPos)
		return u
	case leftParen:
		pe := &ParenTest{Lparen: p.pos}
		p.next()
		if pe.X = p.testExprBinary(0); pe.X == nil {
			p.followErrExp(pe.Lparen, leftParen)
		}
		pe.Rparen = p.matched(pe.Lparen, leftParen, rightParen)
		return pe
	case _LitWord:
		if p.val == "]]" {
			return nil
		}
		fallthrough
	default:
		if w := p.getWord(); w != nil {
			return w
		}
		// otherwise we'd return a typed nil above
		return nil
	}
}

// testZshNewl skips newlines after a test operator, which only zsh allows.
func (p *Parser) testZshNewl() {
	if p.lang.in(LangZsh) {
		p.got(_Newl)
	}
}

func (p *Parser) isDeclKeyword() bool {
	switch p.val {
	case "declare":
		return p.lang.in(langBashLike | LangZsh) // Note that mksh lacks this one.
	case "local", "export", "readonly", "typeset", "nameref":
		return p.lang.in(langBashLike | LangMirBSDKorn | LangZsh)
	}
	return false
}

func (p *Parser) declClause(s *Stmt, assigns []*Assign) {
	ds := &DeclClause{Variant: p.lit(p.pos, p.val), Assigns: assigns}
	p.nakedIndex = true
	p.next()
	for !p.stopToken() && !p.peekRedir() {
		if p.hasValidIdent() {
			ds.Args = append(ds.Args, p.getAssign(false))
		} else if p.tok.isLit() && p.eqlOffs > 0 && !strings.Contains(p.val[:p.eqlOffs], "{") {
			p.curErr("invalid var name")
		} else if p.tok == _LitWord && ValidName(p.val) {
			ds.Args = append(ds.Args, &Assign{
				Naked: true,
				Name:  p.getLit(),
			})
		} else if w := p.getWord(); w != nil {
			ds.Args = append(ds.Args, &Assign{
				Naked: true,
				Value: w,
			})
		} else {
			p.followErr(p.pos, ds.Variant.Value, noQuote("names or assignments"))
		}
	}
	p.nakedIndex = false
	s.Cmd = ds
}

// isBashCompound reports whether a token starts a compound command
// as Bash defines them.
func isBashCompound(tok token, val string) bool {
	switch tok {
	case leftParen, dblLeftParen:
		return true
	case _LitWord:
		switch val {
		case "{", "if", "for", "while", "until", "case", "select", "[[":
			return true
		}
	}
	return false
}

// isCoprocCommand reports whether a token after `coproc` starts its command
// rather than naming the coprocess: a compound command,
// or a word which the parser gives its own node, like `let` or `declare`.
func isCoprocCommand(tok token, val string) bool {
	if isBashCompound(tok, val) {
		return true
	}
	switch val {
	case "coproc", "let", "function", "declare", "local",
		"export", "readonly", "typeset", "nameref":
		return tok == _LitWord
	}
	return false
}

func (p *Parser) timeClause(s *Stmt) {
	tc := &TimeClause{Time: p.pos}
	p.next()
	_, tc.PosixFormat = p.gotRsrv("-p")
	if p.lang.in(langBashLike) {
		if pos, ok := p.gotRsrv("--"); ok {
			tc.DashDash = pos
		}
		if p.stopToken() && !p.bashListEnd() {
			p.posErr(tc.Pos(), "%#q cannot form a statement alone", "time")
		}
	}
	p.enterNode()
	st := p.newStmt(p.pos)
	if p.atZshCoproc() {
		p.coprocClause(st)
		tc.Stmt = st
	} else if p.gotNegation(st) {
		tc.Stmt = st
	} else {
		tc.Stmt = p.gotStmtPipe(st, false)
	}
	p.leaveNode()
	s.Cmd = tc
}

// coprocClause parses a coprocess, which is a single command in Bash,
// so "coproc a | b" pipes "a" into "b", and a whole pipeline in zsh.
func (p *Parser) coprocClause(s *Stmt) {
	cc := &CoprocClause{Coproc: p.pos}
	zsh := p.lang.in(LangZsh)
	p.enterNode()
	defer p.leaveNode()
	if p.next(); !zsh && !isCoprocCommand(p.tok, p.val) {
		cc.Name = p.getWord()
	}
	cc.Stmt = p.gotStmtPipe(p.newStmt(p.pos), !zsh)
	if cc.Stmt == nil {
		if cc.Name == nil {
			p.posErr(cc.Coproc, "coproc clause requires a command")
			return
		}
		// name was in fact the stmt
		cc.Stmt = &Stmt{Position: cc.Name.Pos()}
		cc.Stmt.Cmd = p.call(cc.Name)
		cc.Name = nil
	} else if cc.Name != nil {
		if call, ok := cc.Stmt.Cmd.(*CallExpr); ok {
			// name was in fact the start of a call
			call.Args = append([]*Word{cc.Name}, call.Args...)
			cc.Name = nil
		}
	}
	s.Cmd = cc
}

// atZshCoproc reports whether a zsh coproc starts here.
func (p *Parser) atZshCoproc() bool {
	return p.lang.in(LangZsh) && p.tok == _LitWord && p.val == "coproc"
}

func (p *Parser) letClause(s *Stmt) {
	lc := &LetClause{Let: p.pos}
	old := p.preNested(arithmExprLet)
	p.next()
	for !p.stopToken() && !p.peekRedir() {
		x := p.arithmExpr(true)
		if x == nil {
			break
		}
		lc.Exprs = append(lc.Exprs, x)
	}
	if len(lc.Exprs) == 0 {
		p.followErrExp(lc.Let, "let")
	}
	p.postNested(old)
	s.Cmd = lc
}

func (p *Parser) bashFuncDecl(s *Stmt) {
	fpos := p.pos
	p.next()
	var names []*Lit
	for p.tok == _LitWord && p.val != "{" {
		if !p.validFuncName(p.val) {
			p.curErr("invalid func name")
			return
		}
		names = append(names, p.lit(p.pos, p.val))
		p.next()
	}
	hasParens := p.got(leftParen)
	switch len(names) {
	case 0:
		if hasParens || (p.tok == _LitWord && p.val == "{") {
			p.checkLang(fpos, LangZsh, "anonymous functions")
		} else if !p.lang.in(LangZsh) {
			p.followErr(fpos, "function", noQuote("a name"))
		}
	case 1:
		// allowed in all variants
	default:
		p.checkLang(fpos, LangZsh, "multi-name functions")
	}
	if hasParens {
		p.follow(fpos, "function foo(", rightParen)
	}
	p.funcDecl(s, fpos, true, hasParens, names...)
}

func (p *Parser) testDecl(s *Stmt) {
	td := &TestDecl{Position: p.pos}
	p.next()
	if td.Description = p.getWord(); td.Description == nil {
		p.followErr(td.Position, "@test", noQuote("a description word"))
	}
	if td.Body = p.getStmt(false, false); td.Body == nil {
		p.followErr(td.Position, `@test "desc"`, noQuote("a statement"))
	}
	s.Cmd = td
}

func (p *Parser) unexpectedInCallExpr(ce *CallExpr) {
	// Note that we'll only keep the first error that happens.
	if len(ce.Args) > 0 {
		// Leave out select, which is also a keyword in mksh and zsh.
		if cmd := ce.Args[0].Lit(); cmd != "select" && isCoprocCommand(_LitWord, cmd) {
			p.checkLang(p.pos, langBashLike, "the %#q builtin", cmd)
		}
	}
	p.curErr("a command can only contain words and redirects; encountered %#q", p.tok)
}

func (p *Parser) callExpr(s *Stmt, w *Word) {
	ce := p.call(w)
	if w == nil {
		ce.Args = ce.Args[:0]
	}
loop:
	for {
		switch p.tok {
		case _EOF, _Newl, semicolon, and, or, andAnd, orOr, orAnd, andPipe, andBang,
			dblSemicolon, semiAnd, dblSemiAnd, semiOr:
			break loop
		case _LitWord:
			if len(ce.Args) == 0 && p.hasValidIdent() {
				ce.Assigns = append(ce.Assigns, p.getAssign(true))
				break
			}
			if len(ce.Args) == 0 && p.isDeclKeyword() {
				p.checkInlineAssigns(ce.Assigns)
				p.declClause(s, ce.Assigns)
				return
			}
			if p.stopToken() {
				break loop
			}
			w := p.wordOne(p.lit(p.pos, p.val))
			p.next()
			if p.lang.in(LangZsh) && !p.spaced {
				w.Parts = append(w.Parts, p.wordParts(nil)...)
			}
			ce.Args = append(ce.Args, w)
		case _Lit:
			if len(ce.Args) == 0 && p.hasValidIdent() {
				ce.Assigns = append(ce.Assigns, p.getAssign(true))
				break
			}
			ce.Args = append(ce.Args, p.wordAnyNumber())
		case bckQuote:
			if p.backquoteEnd() {
				break loop
			}
			fallthrough
		case dollBrace, dollDblParen, dollParen, dollar, cmdIn, assgnParen, cmdOut,
			sglQuote, dollSglQuote, dblQuote, dollDblQuote, dollBrack,
			globQuest, globStar, globPlus, globAt, globExcl:
			ce.Args = append(ce.Args, p.wordAnyNumber())
		case dblLeftParen:
			p.curErr("%#q can only be used to open an arithmetic cmd", p.tok)
		case leftParen:
			if p.lang.in(LangZsh) && p.r != ')' {
				ce.Args = append(ce.Args, p.wordAnyNumber())
				break
			}
			p.unexpectedInCallExpr(ce)
		case rightParen:
			if p.quote == subCmd {
				break loop
			}
			p.unexpectedInCallExpr(ce)
		default:
			if p.peekRedir() {
				p.doRedirect(s)
				continue
			}
			p.unexpectedInCallExpr(ce)
		}
	}
	if len(ce.Args) == 0 {
		ce.Args = nil
	} else {
		p.checkInlineAssigns(ce.Assigns)
	}
	s.Cmd = ce
}

func (p *Parser) checkInlineAssigns(assigns []*Assign) {
	for _, asgn := range assigns {
		if asgn.Index != nil || asgn.Array != nil {
			p.posErr(asgn.Pos(), "inline variables cannot be arrays")
		}
	}
}

func (p *Parser) funcDecl(s *Stmt, pos Pos, long, withParens bool, names ...*Lit) {
	fd := &FuncDecl{
		Position: pos,
		RsrvWord: long,
		Parens:   withParens,
	}
	if len(names) == 1 {
		fd.Name = names[0]
	} else {
		fd.Names = names
	}
	p.got(_Newl)
	if p.tok == _LitWord && p.val == "!" {
		// mksh accepts `foo() ! bar`, and zsh `function foo() ! bar`.
		langs := LangMirBSDKorn
		if long {
			langs = LangZsh
		}
		p.checkLang(p.pos, langs, "negated function bodies")
	}
	// Check the body's first token, as the statement may continue
	// with operators, as in `f() { :; } && echo`.
	compound := isBashCompound(p.tok, p.val)
	block := p.tok == _LitWord && p.val == "{"
	if fd.Body = p.getStmt(false, false); fd.Body == nil {
		p.followErr(fd.Pos(), "foo()", noQuote("a statement"))
	} else if tc, ok := fd.Body.Cmd.(*TryClause); ok {
		// Zsh only allows `always` after a block which is a statement by itself.
		p.posErr(tc.AlwaysPos, "`always` cannot follow a function body")
	} else if long && !block && p.lang.in(LangMirBSDKorn) {
		// mksh requires a block after `function foo`, with or without parentheses.
		p.checkLang(fd.Body.Pos(), langBashLike|LangZsh, "`function` bodies other than blocks")
	} else if !compound {
		// Bash and POSIX require a compound command; mksh and zsh accept `f() echo hi`.
		p.checkLang(fd.Body.Pos(), LangMirBSDKorn|LangZsh, "non-compound function bodies")
	}
	if len(names) == 0 && p.lang.in(LangZsh) {
		p.anonFuncArgs(s, fd)
	}
	s.Cmd = fd
}

// anonFuncArgs parses the words following a zsh anonymous function body,
// which are its arguments. Redirects may be mixed with them.
func (p *Parser) anonFuncArgs(s *Stmt, fd *FuncDecl) {
	for !p.stopToken() {
		switch {
		case p.peekRedir():
			p.doRedirect(s)
			continue
		case p.tok == leftParen && p.r == ')':
			return
		}
		w := p.getWord()
		if w == nil {
			return
		}
		fd.Args = append(fd.Args, w)
	}
}
