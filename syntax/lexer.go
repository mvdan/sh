// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"bytes"
	"io"
	"unicode/utf8"
)

func asciiLetter[T rune | byte](r T) bool {
	return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')
}

func asciiDigit[T rune | byte](r T) bool {
	return r >= '0' && r <= '9'
}

// bytes that form or start a token
func regOps(r rune) bool {
	switch r {
	case ';', '"', '\'', '(', ')', '$', '|', '&', '>', '<', '`':
		return true
	}
	return false
}

// tokenize these inside arithmetic expansions
func arithmOps(r rune) bool {
	switch r {
	case '+', '-', '!', '~', '*', '/', '%', '(', ')', '^', '<', '>', ':', '=',
		',', '?', '|', '&', '[', ']', '#':
		return true
	}
	return false
}

// letMetaRune reports whether r is a shell metacharacter which ends a let argument
// rather than being an arithmetic operator, as let arguments are regular words.
func letMetaRune(r rune) bool {
	switch r {
	case '|', '&', '<', '>':
		return true
	}
	return false
}

func bquoteEscaped(b byte) bool {
	switch b {
	case '$', '`', '\\':
		return true
	}
	return false
}

func dquoteEscaped(b byte) bool {
	switch b {
	case '$', '`', '"', '\\':
		return true
	}
	return false
}

// Sentinel rune values used by [Parser.rune]. They are above [utf8.MaxRune]
// so that they can never collide with runes decoded from the input.
const (
	runeEOF rune = utf8.MaxRune + 1 // the input ran out, or we stopped early
	escNewl rune = utf8.MaxRune + 2 // an escaped newline, "\\\n"
)

func (p *Parser) rune() rune {
	if p.r == runeEOF {
		return runeEOF // the input ran out, or we stopped early
	}
	if p.r == '\n' || p.r == escNewl {
		p.line++
		p.lineStart = p.offs + int64(p.bsp)
	}
	bquotes := 0
retry:
	if p.bsp >= len(p.bs) && p.fill() == 0 {
		p.r, p.w = runeEOF, 0
		return p.r
	}
	if b := p.bs[p.bsp]; b < utf8.RuneSelf {
		p.bsp++
		switch b {
		case '\x00':
			// Ignore null bytes while parsing, like bash.
			p.litSkip(1)
			goto retry
		case '\r':
			if p.peek() == '\n' { // \r\n turns into \n
				p.litSkip(1)
				goto retry
			}
		case '\\':
			// Like Bash, remove line continuations in the input, where each
			// backslash removed for backquotes so far escapes the next,
			// and then those which form once backslashes are removed.
			escaped := p.r == '\\' && p.bsEscapes
			rawEscaped := (p.r == '\\' && p.rawBsEscapes) != (bquotes%2 == 1)
			if !rawEscaped || (!escaped && bquotes > 0) {
				if p.peek() == '\n' {
					return p.escapedNewline(1, bquotes)
				} else if p.peek() == '\r' && p.peekAt(1) == '\n' { // \\\r\n turns into \\\n
					return p.escapedNewline(2, bquotes)
				}
			}
			if p.openBquotes > 0 &&
				((bquotes < p.openBquotes && bquoteEscaped(p.peek())) ||
					// Backquotes within double quotes also escape double quotes.
					(bquotes < p.openBquoteDbls && p.peek() == '"')) {
				// We turn backquote command substitutions into $(),
				// so we remove the extra backslashes needed by the backquotes.
				bquotes++
				p.litSkip(1)
				goto retry
			}
			p.bsEscapes, p.rawBsEscapes = !escaped, !rawEscaped
		}
		if b == '`' {
			p.lastBquoteEsc = bquotes
		}
		p.w, p.r = 1, rune(b)
		return p.r
	}
decodeRune:
	var w int
	p.r, w = utf8.DecodeRune(p.bs[p.bsp:])
	if p.r == utf8.RuneError && !utf8.FullRune(p.bs[p.bsp:]) {
		// we need more bytes to read a full non-ascii rune
		if p.fill() > 0 {
			goto decodeRune
		}
	}
	p.bsp += w
	p.w = w
	if p.r == utf8.RuneError && w == 1 {
		p.posErr(p.nextPos(), "invalid UTF-8 encoding")
	}
	return p.r
}

// runeSkipName is like [Parser.rune], but first consumes any run of name
// bytes like `foo_1`, which its callers must not treat specially. It does
// not skip past a newline, which [Parser.rune] and [Parser.advanceLitHdoc]
// must see.
func (p *Parser) runeSkipName() rune {
	if p.r < utf8.RuneSelf && p.r != '\n' {
		rest := p.bs[p.bsp:]
		n := 0
		for n < len(rest) && paramNameRune(rest[n]) {
			n++
		}
		if n > 0 {
			p.bsp += n
			p.r, p.w = rune(rest[n-1]), 1
		}
	}
	return p.rune()
}

// escapedNewline consumes the newline of width w after the backslash just
// read, and records where its run of escaped newlines starts and ends.
// bquotes is the number of backslashes before it removed for backquotes.
func (p *Parser) escapedNewline(w, bquotes int) rune {
	first := p.r != escNewl
	p.bsp += w
	p.litSkip(1 + w) // the backslash and newline
	// Its width and position cover the backslashes too.
	p.w, p.r = bquotes+1+w, escNewl
	p.litEscNewl = p.openBquotes == 0 || bquotes > 0
	if first {
		p.escNewlPos = p.nextPos()
	}
	p.escNewlEnd = p.offs + int64(p.bsp)
	return escNewl
}

// plainNewline turns the escaped newline just read into the plain newline
// it ends with, for when its backslash is kept as part of a literal.
func (p *Parser) plainNewline() {
	p.r, p.w = '\n', 1
}

// fill reads more bytes from the input src into readBuf.
// Any bytes that had not yet been used at the end of the buffer
// are slid into the beginning of the buffer.
// The number of read bytes is returned, which is at least one
// unless a read error occurred, such as [io.EOF].
func (p *Parser) fill() (n int) {
	if p.readErr == io.EOF || p.r == runeEOF {
		// If the reader already gave us [io.EOF], do not try again.
		// If we decided to stop for any reason, do not bother reading either.
		return 0
	}
	p.offs += int64(p.bsp)
	if p.litSpan >= 0 {
		// The bytes before bsp are about to be dropped.
		p.litBs = append(p.litBs, p.bs[p.litSpan:p.bsp]...)
		p.litSpan = p.bsp
	}
	left := len(p.bs) - p.bsp
	copy(p.readBuf[:left], p.readBuf[p.bsp:])
	err := p.readErr
	for n == 0 && err == nil {
		n, err = p.src.Read(p.readBuf[left:])
		p.readErr = err
	}
	if n == 0 && err != io.EOF {
		// don't use p.errPass as we don't want to overwrite p.tok
		p.err = err
	}
	p.bs, p.bsp = p.readBuf[:left+n], 0
	p.bsStr = ""
	if p.litSpan >= 0 {
		p.litSpan = 0
	}
	return n
}

func (p *Parser) nextKeepSpaces() {
	r := p.r
	if p.quote != hdocBody && p.quote != hdocBodyTabs {
		// Heredocs handle escaped newlines in a special way, but others do not.
		for r == escNewl {
			r = p.rune()
		}
	}
	p.pos = p.nextPos()
	switch p.quote {
	case runeByRune:
		p.tok = illegalTok
	case dblQuotes:
		switch r {
		case '`', '"', '$':
			p.tok = p.dqToken(r)
		default:
			p.advanceLitDquote(r)
		}
	case zshSubscript:
		switch {
		case r == '`', r == '$':
			p.tok = p.dqToken(r)
		case r == ']' && p.nestDepth == 0:
			p.tok = p.advance(rightBrack)
		default:
			p.advanceLitNested(r, '[', ']')
		}
	case extGlobPattern:
		switch {
		case r == '\'', r == '"', r == '`', r == '$':
			p.tok = p.regToken(r)
		case r == ')' && p.nestDepth == 0:
			p.tok = p.advance(rightParen)
		default:
			p.advanceLitNested(r, '(', ')')
		}
	case hdocBody, hdocBodyTabs:
		switch r {
		case '$':
			if p.tok == _Newl && p.dollarInStop([]byte{'$'}) {
				p.advanceLitHdoc(r)
				break
			}
			fallthrough
		case '`':
			p.tok = p.dqToken(r)
		default:
			p.advanceLitHdoc(r)
		}
	case paramExpRepl:
		// In Bash, the pattern after // may start with a slash, as in ${a////-}.
		if r == '/' && (p.tok != dblSlash || !p.lang.in(langBashLike)) {
			p.tok = p.advance(slash)
			break
		}
		fallthrough
	case paramExpExp, paramExpExpDbl:
		switch {
		case r == '}':
			p.tok = p.paramToken(r)
		case r == '`', r == '"', r == '$', (r == '\'' && p.quote != paramExpExpDbl):
			p.tok = p.regToken(r)
		default:
			p.advanceLitOther(r)
		}
	}
	if p.err != nil {
		p.tok = _EOF
	}
}

func (p *Parser) next() {
	p.lineCom, p.eqlOffs = Pos{}, -1
	if p.zshSplit {
		p.zshSplit, p.zshKeptRbrace = false, Pos{}
	}
	if p.zshRbrace.IsValid() {
		p.tok, p.val, p.pos = _LitWord, "}", p.zshRbrace
		p.spaced, p.zshSplit = true, true
		p.zshRbrace = Pos{}
		return
	}
	if p.r == runeEOF {
		p.tok = _EOF
		return
	}
	p.spaced = false
	if p.quote&allKeepSpaces != 0 {
		p.nextKeepSpaces()
		return
	}
	r := p.r
	if p.quote == testExprRegexp && p.rxOpenParens > 0 {
		// Within parentheses, a regex continues past blanks and operators,
		// even after an expansion like in `(a $b c)`.
		p.pos = p.nextPos()
		switch r {
		case '"', '\'', '$', '`':
			p.tok = p.regToken(r)
		default:
			p.advanceLitRe(r)
		}
		return
	}
skipSpace:
	for {
		switch r {
		case runeEOF:
			p.tok = _EOF
			return
		case escNewl:
			r = p.rune()
		case ' ', '\t', '\r':
			p.spaced = true
			r = p.rune()
		case '\n':
			if p.tok == _Newl {
				// merge consecutive newline tokens
				r = p.rune()
				continue
			}
			p.spaced = true
			p.tok = _Newl
			// A newline in arithmetic does not start a heredoc body,
			// except in let, as its arguments are regular words.
			if p.quote&(hdocWord|(allArithmExpr&^arithmExprLet)) == 0 && len(p.heredocs) > p.buriedHdocs {
				p.doHeredocs()
			}
			return
		default:
			break skipSpace
		}
	}
	if p.lang.in(LangZsh) && p.zshWordStart() {
		p.zshBraceDepth = 0 // unmatched braces start over in a new word
	}
	if p.stopAt != nil && (p.spaced || p.tok == illegalTok || p.stopToken()) && p.atStopWord(r) {
		p.r = runeEOF // p.w is kept, so that the end position is the stop word's
		p.tok = _EOF
		return
	}
	p.pos = p.nextPos()
	switch {
	case p.quote&allRegTokens != 0:
		switch r {
		case ';', '"', '\'', '(', ')', '$', '|', '&', '>', '<', '`':
			if r == '<' && p.lang.in(LangZsh) && p.zshNumRange() {
				p.advanceLitNone(r)
				return
			}
			p.tok = p.regToken(r)
		case '#':
			// If we're parsing $foo#bar, ${foo}#bar, 'foo'#bar, or "foo"#bar,
			// #bar is a continuation of the same word, not a comment.
			if !p.spaced && p.wordCont {
				p.advanceLitNone(r)
				return
			}
			p.comment()
		case '[':
			// `[` only starts an `[idx]=val` element when it begins a new word;
			// otherwise it continues a glob like `foo[0-9]`.
			if p.quote == arrayElems && (p.spaced || p.tok == leftParen || p.tok == _Newl) {
				p.tok = p.advance(leftBrack)
			} else {
				p.advanceLitNone(r)
			}
		case '=':
			if p.peek() == '(' {
				p.rune()
				p.rune()
				p.tok = assgnParen
			} else if p.quote == arrayElems && p.tok == rightBrack && !p.spaced && !p.wordCont {
				// Only the `=` in an `[idx]=val` element is an operator;
				// any other is part of a word, like in `$foo=bar`.
				p.tok = p.advance(assgn)
			} else {
				p.advanceLitNone(r)
			}
		case '?', '*', '+', '@', '!':
			if p.extendedGlob() {
				switch r {
				case '?':
					p.tok = globQuest
				case '*':
					p.tok = globStar
				case '+':
					p.tok = globPlus
				case '@':
					p.tok = globAt
				case '!':
					p.tok = globExcl
				}
				p.rune()
				p.rune()
			} else {
				p.advanceLitNone(r)
			}
		default:
			p.advanceLitNone(r)
		}
	case p.quote == paramExpArithm && r == '#':
		// '#' is mksh's unsigned prefix, which only [ArithmExp] and [ArithmCmd]
		// can represent, so in a subscript it starts a literal instead;
		// it can be part of an associative array key, like in ${args[cmd,#]}.
		p.advanceLitOther(r)
	case p.quote == arithmExprLet && r == '#' && p.spaced:
		// Like elsewhere in a command, a '#' starting a word begins a comment.
		p.comment()
	case p.quote == arithmExprLet && letMetaRune(r):
		// Like a blank, a shell metacharacter ends a let argument.
		p.spaced = true
		p.tok = p.regToken(r)
	case p.quote&allArithmExpr != 0 && arithmOps(r):
		p.tok = p.arithmToken(r)
	case p.quote&allParamExp != 0 && (r == '}' || r == '@'):
		p.tok = p.paramToken(r)
	case p.quote == testExprRegexp:
		if p.wordCont && p.spaced {
			p.quote = testExpr
			goto skipSpace
		}
		switch r {
		case ';', '"', '\'', '$', '&', '>', '<', '`':
			p.tok = p.regToken(r)
		case ')':
			p.tok = rightParen
			p.quote = testExpr
			p.rune() // we are tokenizing manually
		case '#':
			if p.tok == _Newl || p.spaced {
				// zsh allows spaces, newlines, and comments before the regex.
				p.comment()
			} else {
				p.advanceLitRe(r)
			}
		default: // including '(', '|'
			p.advanceLitRe(r)
		}
	case regOps(r):
		p.tok = p.regToken(r)
	default:
		p.advanceLitOther(r)
	}
	if p.err != nil {
		p.tok = _EOF
	}
}

// extendedGlob determines whether we're parsing a Bash extended globbing expression.
// For example, whether `*` or `@` are followed by `(` to form `@(foo)`.
func (p *Parser) extendedGlob() bool {
	if p.lang.in(LangZsh) {
		// Zsh supports Bash extended globs via the KSH_GLOB option.
		// In Bash we would parse extended globs as [ExtGlob] nodes,
		// but trying to do that in Zsh would cause ambiguity with glob qualifiers.
		// Just like glob qualifiers, parse extended globs as literals in Zsh.
		return false
	}
	if p.peek() == '(' {
		// NOTE: empty pattern list is a valid globbing syntax like `@()`,
		// but we'll operate on the "likelihood" that it is a function;
		// only tokenize if its a non-empty pattern list.
		// We do this after peeking for just one byte, so that the input `echo *`
		// followed by a newline does not hang an interactive shell parser until
		// another byte is input.
		return p.peekAt(1) != ')'
	}
	return false
}

// peek returns the byte after [Parser.r] without consuming it,
// or [utf8.RuneSelf] if the input ends first.
func (p *Parser) peek() byte {
	if b := p.peekAt(0); b >= 0 {
		return byte(b)
	}
	return utf8.RuneSelf
}

const (
	peekEOF  = -1 // the input ends first
	peekFull = -2 // the read buffer cannot fit that many bytes
)

// peekAt returns the byte i positions after [Parser.r] without consuming it,
// reading more input as needed, or [peekEOF] or [peekFull].
func (p *Parser) peekAt(i int) int {
	for p.bsp+i >= len(p.bs) {
		if i >= len(p.readBuf) {
			return peekFull
		}
		if p.fill() == 0 {
			return peekEOF
		}
	}
	return int(p.bs[p.bsp+i])
}

// atStopWord reports whether [Parser.stopAt] starts at r.
func (p *Parser) atStopWord(r rune) bool {
	var buf [utf8.UTFMax]byte
	rest, ok := bytes.CutPrefix(p.stopAt, utf8.AppendRune(buf[:0], r))
	return ok && p.peekHasPrefix(rest)
}

// peekHasPrefix reports whether the bytes after [Parser.r] start with prefix.
func (p *Parser) peekHasPrefix(prefix []byte) bool {
	for i, b := range prefix {
		if p.peekAt(i) != int(b) {
			return false
		}
	}
	return true
}

// comment lexes a comment, with p.r on its leading '#'.
func (p *Parser) comment() {
	r := p.rune()
	p.newLit(r)
runeLoop:
	for {
		switch r {
		case '\n', runeEOF:
			break runeLoop
		case escNewl:
			if !p.litEscNewl {
				break // removed, so the comment goes on
			}
			// A backslash has no meaning in a comment, so treat the
			// escaped newline as a backslash and a plain newline.
			p.litKeepEscNewl()
			p.plainNewline()
			break runeLoop
		case '`':
			if p.backquoteEnd() {
				break runeLoop
			}
		}
		r = p.runeSkipName()
	}
	if p.keepComments {
		*p.curComs = append(*p.curComs, Comment{
			Hash: p.pos,
			Text: p.endLit(),
		})
	} else {
		p.litSpan = -1
	}
	hash, trailing := p.pos, p.tok != _Newl
	p.next()
	if trailing {
		p.lineCom = hash
	}
}

// advance moves past [Parser.r], the last rune of tok.
func (p *Parser) advance(tok token) token {
	p.rune()
	return tok
}

func (p *Parser) regToken(r rune) token {
	switch r {
	case '\'':
		return p.advance(sglQuote)
	case '"':
		return p.advance(dblQuote)
	case '`':
		// Don't call p.rune, as we need to work out p.openBquotes to
		// properly handle backslashes in the lexer.
		return bckQuote
	case '&':
		switch p.rune() {
		case '&':
			return p.advance(andAnd)
		case '>':
			switch p.rune() {
			case '|':
				return p.advance(rdrAllClob)
			case '!':
				if p.lang.in(LangZsh) {
					return p.advance(rdrAllClob)
				}
			case '>':
				switch p.rune() {
				case '|':
					return p.advance(appAllClob)
				case '!':
					if p.lang.in(LangZsh) {
						return p.advance(appAllClob)
					}
				}
				return appAll
			}
			return rdrAll
		case '|':
			if p.lang.in(LangZsh) {
				return p.advance(andPipe)
			}
		case '!':
			if p.lang.in(LangZsh) {
				return p.advance(andBang)
			}
		}
		return and
	case '|':
		switch p.rune() {
		case '|':
			return p.advance(orOr)
		case '&':
			if !p.lang.in(langBashLike | LangMirBSDKorn | LangZsh) {
				break
			}
			return p.advance(orAnd)
		}
		return or
	case '$':
		switch p.rune() {
		case '\'':
			// In every variant, as POSIX.1-2024 added it.
			// Unlike Bash, POSIX keeps it literal in `"${a:-$'b'}"`.
			if p.lang.in(LangPOSIX) && p.quote == paramExpExpDbl {
				break
			}
			return p.advance(dollSglQuote)
		case '"':
			if !p.lang.in(langBashLike | LangMirBSDKorn) {
				break
			}
			return p.advance(dollDblQuote)
		}
		return p.dollarToken()
	case '(':
		if p.rune() == '(' && p.lang.in(langBashLike|LangMirBSDKorn|LangZsh) && p.quote != testExpr {
			// Leave the second parenthesis for [Parser.dblParenArithm],
			// as only a command can start nested subshells.
			return dblLeftParen
		}
		return leftParen
	case ')':
		return p.advance(rightParen)
	case ';':
		switch p.rune() {
		case ';':
			if p.rune() == '&' && p.lang.in(langBashLike) {
				return p.advance(dblSemiAnd)
			}
			return dblSemicolon
		case '&': // in every variant, as POSIX.1-2024 added it
			return p.advance(semiAnd)
		case '|':
			if !p.lang.in(LangMirBSDKorn | LangZsh) {
				break
			}
			return p.advance(semiOr)
		}
		return semicolon
	case '<':
		switch p.rune() {
		case '<':
			switch p.rune() {
			case '-':
				return p.advance(dashHdoc)
			case '<':
				return p.advance(wordHdoc)
			}
			return hdoc
		case '>':
			return p.advance(rdrInOut)
		case '&':
			return p.advance(dplIn)
		case '(':
			if !p.lang.in(langBashLike | LangZsh) {
				break
			}
			return p.advance(cmdIn)
		}
		return rdrIn
	case '>':
		switch p.rune() {
		case '>':
			switch p.rune() {
			case '|':
				return p.advance(appClob)
			case '!':
				if p.lang.in(LangZsh) {
					return p.advance(appClob)
				}
			case '&':
				if !p.lang.in(LangZsh) {
					break
				}
				switch p.rune() {
				case '|':
					return p.advance(appAllClob) // >>&| is an alias for &>>|
				case '!':
					return p.advance(appAllClob) // >>&! is an alias for &>>|
				}
				return appAll // >>& is an alias for &>>
			}
			return appOut
		case '&':
			r = p.rune()
			if p.lang.in(LangZsh) {
				switch r {
				case '|':
					return p.advance(rdrAllClob) // >&| is an alias for &>|
				case '!':
					return p.advance(rdrAllClob) // >&! is an alias for &>|
				}
			}
			return dplOut
		case '|':
			return p.advance(rdrClob)
		case '!':
			if p.lang.in(LangZsh) {
				return p.advance(rdrClob)
			}
		case '(':
			if !p.lang.in(langBashLike | LangZsh) {
				break
			}
			return p.advance(cmdOut)
		}
		return rdrOut
	}
	panic("unreachable")
}

func (p *Parser) dqToken(r rune) token {
	switch r {
	case '"':
		return p.advance(dblQuote)
	case '`':
		// Don't call p.rune, as we need to work out p.openBquotes to
		// properly handle backslashes in the lexer.
		return bckQuote
	case '$':
		p.rune()
		return p.dollarToken()
	}
	panic("unreachable")
}

// dblParenArithm reports whether the "((" or "$((" whose second parenthesis
// is [Parser.r] starts arithmetic rather than a nested subshell: like in Bash,
// whether the first unbalanced ')' is followed by another, skipping quotes
// and escapes. Input which does not fit in the read buffer is arithmetic.
func (p *Parser) dblParenArithm() bool {
	// Reading ahead may wait for more lines, like the rest of the expression.
	p.openNodes++
	defer p.leaveNode()
	depth := 0
	quote := 0   // the quote character to close, if any
	raw := false // inside '', where backslashes do not escape
	for i := 0; ; i++ {
		b := p.peekAt(i)
		switch {
		case b == peekEOF, b == peekFull:
			return true
		case b == '\\' && !raw:
			i++
		case quote != 0:
			if b == quote {
				quote, raw = 0, false
			}
		case b == '$' && p.peekAt(i+1) == '\'':
			i++
			quote = '\''
		case b == '\'', b == '"', b == '`':
			quote, raw = b, b == '\''
		case b == '(':
			depth++
		case b == ')':
			if depth == 0 {
				return p.peekAt(i+1) == ')'
			}
			depth--
		}
	}
}

// dollarToken lexes a token starting with '$', with [Parser.r] right after it.
func (p *Parser) dollarToken() token {
	switch p.r {
	case '{':
		return p.advance(dollBrace)
	case '[':
		if !p.lang.in(langBashLike) {
			break
		}
		return p.advance(dollBrack)
	case '(':
		if p.rune() == '(' && p.dblParenArithm() {
			return p.advance(dollDblParen)
		}
		return dollParen
	}
	return dollar
}

// nextParamToken sets [Parser.tok] from [Parser.paramToken],
// or to [_EOF] once an error is recorded, like [Parser.next].
func (p *Parser) nextParamToken() {
	p.tok = p.paramToken(p.r)
	if p.err != nil {
		p.tok = _EOF
	}
}

func (p *Parser) paramToken(r rune) token {
	switch r {
	case '}':
		return p.advance(rightBrace)
	case ':':
		switch p.rune() {
		case '+':
			return p.advance(colPlus)
		case '-':
			return p.advance(colMinus)
		case '?':
			return p.advance(colQuest)
		case '=':
			return p.advance(colAssgn)
		case '#':
			return p.advance(colHash)
		case '|':
			return p.advance(colPipe)
		case '*':
			return p.advance(colStar)
		}
		return colon
	case '+':
		return p.advance(plus)
	case '-':
		return p.advance(minus)
	case '?':
		return p.advance(quest)
	case '=':
		return p.advance(assgn)
	case '%':
		if p.rune() == '%' {
			return p.advance(dblPerc)
		}
		return perc
	case '#':
		if p.rune() == '#' {
			return p.advance(dblHash)
		}
		return hash
	case '!':
		return p.advance(exclMark)
	case ']':
		return p.advance(rightBrack)
	case '/':
		if p.rune() == '/' {
			return p.advance(dblSlash)
		}
		return slash
	case '^':
		if p.rune() == '^' {
			return p.advance(dblCaret)
		}
		return caret
	case ',':
		if p.rune() == ',' {
			return p.advance(dblComma)
		}
		return comma
	case '@':
		return p.advance(at)
	case '*':
		return p.advance(star)

	// This func gets called by the parser in [runeByRune] mode;
	// we need to handle EOF and unexpected runes.
	case runeEOF:
		return _EOF
	default:
		return illegalTok
	}
}

func (p *Parser) arithmToken(r rune) token {
	switch r {
	case '!':
		if p.rune() == '=' {
			return p.advance(nequal)
		}
		return exclMark
	case '=':
		if p.rune() == '=' {
			return p.advance(equal)
		}
		return assgn
	case '~':
		return p.advance(tilde)
	case '(':
		return p.advance(leftParen)
	case ')':
		return p.advance(rightParen)
	case '&':
		switch p.rune() {
		case '&':
			if p.rune() == '=' && p.lang.in(LangZsh) {
				return p.advance(andBoolAssgn)
			}
			return andAnd
		case '=':
			return p.advance(andAssgn)
		}
		return and
	case '|':
		switch p.rune() {
		case '|':
			if p.rune() == '=' && p.lang.in(LangZsh) {
				return p.advance(orBoolAssgn)
			}
			return orOr
		case '=':
			return p.advance(orAssgn)
		}
		return or
	case '<':
		switch p.rune() {
		case '<':
			if p.rune() == '=' {
				return p.advance(shlAssgn)
			}
			return hdoc
		case '=':
			return p.advance(lequal)
		}
		return rdrIn
	case '>':
		switch p.rune() {
		case '>':
			if p.rune() == '=' {
				return p.advance(shrAssgn)
			}
			return appOut
		case '=':
			return p.advance(gequal)
		}
		return rdrOut
	case '+':
		switch p.rune() {
		case '+':
			return p.advance(addAdd)
		case '=':
			return p.advance(addAssgn)
		}
		return plus
	case '-':
		switch p.rune() {
		case '-':
			return p.advance(subSub)
		case '=':
			return p.advance(subAssgn)
		}
		return minus
	case '%':
		if p.rune() == '=' {
			return p.advance(remAssgn)
		}
		return perc
	case '*':
		switch p.rune() {
		case '*':
			if p.rune() == '=' && p.lang.in(LangZsh) {
				return p.advance(powAssgn)
			}
			return power
		case '=':
			return p.advance(mulAssgn)
		}
		return star
	case '/':
		if p.rune() == '=' {
			return p.advance(quoAssgn)
		}
		return slash
	case '^':
		switch p.rune() {
		case '^':
			if p.rune() == '=' && p.lang.in(LangZsh) {
				return p.advance(xorBoolAssgn)
			}
			return dblCaret
		case '=':
			return p.advance(xorAssgn)
		}
		return caret
	case '[':
		return p.advance(leftBrack)
	case ']':
		return p.advance(rightBrack)
	case ',':
		return p.advance(comma)
	case '?':
		return p.advance(quest)
	case ':':
		return p.advance(colon)
	case '#':
		return p.advance(hash)
	}
	panic("unreachable")
}

// newLit starts a literal at r.
func (p *Parser) newLit(r rune) {
	p.litBs, p.litSpan = p.litBuf[:0], p.bsp
	if r != runeEOF && r != escNewl { // sentinel runes not present in the input as-is
		if p.bsp >= p.w {
			p.litSpan -= p.w
		} else {
			// Peeking may have refilled the read buffer, dropping r.
			p.litBs = utf8.AppendRune(p.litBs, r)
		}
	}
}

// litSkip leaves the last n bytes read out of the current literal, if any.
func (p *Parser) litSkip(n int) {
	if p.litSpan < 0 {
		return
	}
	if end := p.bsp - n; end >= p.litSpan {
		p.litBs = append(p.litBs, p.bs[p.litSpan:end]...)
	} else {
		// A refill while peeking already moved some of them to litBs.
		p.litBs = p.litBs[:len(p.litBs)-(p.litSpan-end)]
	}
	p.litSpan = p.bsp
}

// litKeepEscNewl adds the escaped newline just read to the current literal.
func (p *Parser) litKeepEscNewl() {
	p.litBs = append(p.litBs, p.bs[p.litSpan:p.bsp]...)
	p.litBs = append(p.litBs, '\\', '\n')
	p.litSpan = p.bsp
}

// litBytes returns the bytes of the current literal, including [Parser.r].
func (p *Parser) litBytes() []byte {
	if len(p.litBs) == 0 {
		return p.bs[p.litSpan:p.bsp]
	}
	p.litBs = append(p.litBs, p.bs[p.litSpan:p.bsp]...)
	p.litSpan = p.bsp
	return p.litBs
}

// litSize returns the length of [Parser.litBytes].
func (p *Parser) litSize() int {
	return len(p.litBs) + p.bsp - p.litSpan
}

func (p *Parser) endLit() string {
	n, start := p.litLen(), p.litSpan
	p.litSpan = -1
	if len(p.litBs) > 0 {
		return string(append(p.litBs, p.bs[start:p.bsp]...)[:n])
	}
	if n < 2 {
		return string(p.bs[start : start+n]) // no allocation for len < 2
	}
	if p.bsStr == "" {
		p.bsStr = string(p.bs)
	}
	return p.bsStr[start : start+n]
}

// litLen returns the length of [Parser.litBytes] without [Parser.r],
// whose bytes are not in it when it is [escNewl].
func (p *Parser) litLen() int {
	if p.r == escNewl {
		return p.litSize()
	}
	return p.litSize() - p.w
}

func (p *Parser) isLitRedir() bool {
	lit := p.litBytes()
	lit = lit[:len(lit)-1]
	if lit[0] == '{' && lit[len(lit)-1] == '}' {
		name := lit[1 : len(lit)-1]
		// Bash also allows an array element such as {name[idx]}.
		// Zsh treats it as a word, while we reject it in mksh and POSIX
		// as we do with {name}, which they also treat as a word.
		if !p.lang.in(LangZsh) && len(name) > 0 && name[len(name)-1] == ']' {
			if i := bytes.IndexByte(name, '['); i > 0 && i < len(name)-2 {
				name = name[:i]
			}
		}
		return validName(name)
	}
	return numberLiteral(lit)
}

func singleRuneParam[T rune | byte](r T) bool {
	switch r {
	case '@', '*', '#', '$', '?', '!', '-':
		return true
	}
	return asciiDigit(r)
}

func paramNameRune[T rune | byte](r T) bool {
	return asciiLetter(r) || asciiDigit(r) || r == '_'
}

// paramNameStartRune reports whether a parameter name can begin with r,
// be it a single-rune name like $@ or a regular name like $foo.
func paramNameStartRune[T rune | byte](r T) bool {
	return singleRuneParam(r) || paramNameRune(r)
}

func (p *Parser) advanceLitOther(r rune) {
	tok := _LitWord
	rbraceEnd, rbrace := -1, Pos{} // an unmatched `}` in a let argument
loop:
	for p.newLit(r); r != runeEOF; r = p.runeSkipName() {
		switch r {
		case '\\': // escaped byte follows
			p.rune()
		case '\'':
			if p.quote != paramExpExpDbl {
				tok = _Lit
				break loop
			}
		case '`':
			if !p.backquoteEnd() {
				tok = _Lit
			}
			break loop
		case '"', '$':
			tok = _Lit
			break loop
		case '}':
			if p.quote&allParamExp != 0 {
				break loop
			}
			if p.quote == arithmExprLet {
				rbraceEnd, rbrace = p.litSize(), p.nextPos()
			}
		case '/':
			if p.quote&allParamExpExp == 0 && p.litSize() > 1 {
				break loop
			}
		case ':', '=', '%', '^', ',', '?', '!', '~', '*':
			if p.quote&allArithmExpr != 0 {
				break loop
			}
		case '[', ']', '+', '-', ' ', '\t', ';', '&', '>', '<', '|', '(', ')', '\n', '\r':
			if p.quote&allKeepSpaces == 0 {
				// A redirect operand must be a whole word, unlike in `let a=2>f`.
				if p.quote == arithmExprLet && p.spaced && (r == '>' || r == '<') &&
					p.peek() != '(' && p.isLitRedir() {
					tok = _LitRedir
				}
				break loop
			}
		}
	}
	val := p.endLit()
	// let arguments are words too, as in `{ let x=1}`.
	if tok == _LitWord && rbraceEnd == len(val) && p.lang.in(LangZsh) && p.zshWordEnd(p.r) {
		val = p.zshSplitRbrace(val, rbrace, -1)
	}
	p.tok, p.val = tok, val
}

// zshNumRange peeks at the bytes after '<' to check for a zsh numeric
// range glob pattern like <->, <5->, <-10>, or <5-10>.
func (p *Parser) zshNumRange() bool {
	i := 0
	for asciiDigit(rune(p.peekAt(i))) {
		i++
	}
	if p.peekAt(i) != '-' {
		return false
	}
	i++
	for asciiDigit(rune(p.peekAt(i))) {
		i++
	}
	return p.peekAt(i) == '>'
}

// zshBraces reports whether we are lexing unquoted zsh words,
// where braces are tracked via [Parser.zshBraceDepth].
// Like zsh, this covers all words besides array elements,
// where shfmt keeps a trailing '}' rather than reject it.
func (p *Parser) zshBraces() bool {
	return p.lang.in(LangZsh) && p.quote&(allRegTokens&^(subCmdBraces|arrayElems)) != 0
}

// zshWordEnd reports whether r, which follows a `}`, ends an unquoted zsh word.
func (p *Parser) zshWordEnd(r rune) bool {
	switch r {
	case ' ', '\t', '\r', '\n', ';', '&', '|', ')', '<', '>', runeEOF:
		return true
	case '`':
		return p.backquoteEnd()
	}
	return false
}

// zshSplitRbrace splits an unmatched '}' at rbrace off the end of the zsh word val,
// so that it can close a block, as in `{ foo bar}`. prevEnd is the end of
// the unmatched '}' before it in val, or -1 if there is none.
func (p *Parser) zshSplitRbrace(val string, rbrace Pos, prevEnd int) string {
	if len(val) == 1 {
		p.zshSplit = !p.zshWordStart() // even when following `$foo` or `"foo"`
		p.spaced = true
		return val
	}
	// A lone `}` before it, as in `}}`, is not kept in a word.
	if prevEnd == len(val)-1 && (prevEnd > 1 || !p.zshWordStart()) {
		p.zshKeptRbrace = posAddCol(p.pos, prevEnd-1)
	}
	p.zshRbrace = rbrace
	return val[:len(val)-1]
}

// zshWordStart reports whether the token being lexed begins a zsh word,
// which is not the case after a glob qualifier like `{a(N)}`.
func (p *Parser) zshWordStart() bool {
	switch p.tok {
	case illegalTok, _Newl, semicolon, and, or, andAnd, orOr, orAnd, andPipe, andBang,
		dblSemicolon, semiAnd, dblSemiAnd, semiOr:
		return true
	}
	return p.spaced || p.peekRedir()
}

func (p *Parser) advanceLitNone(r rune) {
	tok := _LitWord
	// The end of the last two unmatched `}` in the word, and the last one's position.
	rbraceEnd, prevEnd, rbrace := -1, -1, Pos{}
	sawBrack := false
loop:
	for p.newLit(r); r != runeEOF; r = p.runeSkipName() {
		switch r {
		case ' ', '\t', '\n', '\r', '&', '|', ';', ')':
			break loop
		case '(':
			break loop
		case '\\': // escaped byte follows
			p.rune()
		case '>', '<':
			if r == '<' && p.lang.in(LangZsh) && p.zshNumRange() {
				// Zsh numeric range glob like <-> or <1-100>; consume until '>'.
				for {
					if r = p.rune(); r == '>' || r == runeEOF {
						break
					}
				}
				continue
			}
			if p.peek() == '(' {
				tok = _Lit
			} else if p.isLitRedir() {
				tok = _LitRedir
			}
			break loop
		case '`':
			if !p.backquoteEnd() {
				tok = _Lit
			}
			break loop
		case '"', '\'', '$':
			tok = _Lit
			break loop
		case '?', '*', '+', '@', '!':
			if p.extendedGlob() {
				tok = _Lit
				break loop
			}
		case '=':
			if p.eqlOffs < 0 {
				p.eqlOffs = p.litSize() - 1
			}
		case '}':
			if p.quote == subCmdBraces && p.litSize() == 1 {
				// A word-initial `}` closes the substitution even if
				// more characters follow, as in `${ foo;}bar`.
				p.rune()
				break loop
			}
			switch {
			case !p.zshBraces():
			case p.zshBraceDepth > 0:
				p.zshBraceDepth--
			default:
				prevEnd, rbraceEnd, rbrace = rbraceEnd, p.litSize(), p.nextPos()
			}
		case '{':
			if p.zshBraces() {
				p.zshBraceDepth++
			}
		case '[':
			// Split `a[` off so that the parser can read an assignment index
			// as arithmetic, unless the word cannot be an assignment.
			// Words like `{a[i]}` are kept whole to prefix a redirect operator.
			// Only the first '[' can follow a name.
			if !sawBrack && p.lang.in(langBashLike|LangMirBSDKorn|LangZsh) &&
				validName(p.litBytes()[:p.litSize()-1]) &&
				(p.nakedIndex || p.indexAssign()) {
				tok = _Lit
				break loop
			}
			sawBrack = true
		}
	}
	val := p.endLit()
	// The word ends here, unless a glob qualifier like `a}(N)` follows.
	if tok == _LitWord && rbraceEnd == len(val) && p.r != '(' {
		val = p.zshSplitRbrace(val, rbrace, prevEnd)
	}
	p.tok, p.val = tok, val
}

// indexAssign peeks past the '[' just read to report whether the index is
// followed by '=' or "+=". When unsure, such as with an index which is not
// a plain literal or which does not fit in the buffer, it reports true.
func (p *Parser) indexAssign() bool {
	i := 0
	for b := p.peekAt(i); b != ']'; b = p.peekAt(i) {
		switch b {
		case peekEOF, peekFull, ' ', '\t', '\r', '\n', '\\', '[', '{', '}':
			return true
		}
		if regOps(rune(b)) {
			return true
		}
		i++
	}
	// next returns the following byte, skipping line continuations like bash.
	next := func() int {
		i++
		for p.peekAt(i) == '\\' {
			n := p.peekAt(i + 1)
			if n == '\r' {
				n = p.peekAt(i + 2)
				i++
			}
			switch n {
			case '\n':
				i += 2
			case peekFull:
				return peekFull
			default:
				return '\\'
			}
		}
		return p.peekAt(i)
	}
	b := next()
	if b == '+' {
		b = next()
	}
	return b == '=' || b == peekFull
}

func (p *Parser) advanceLitDquote(r rune) {
	tok := _LitWord
loop:
	for p.newLit(r); r != runeEOF; r = p.runeSkipName() {
		switch r {
		case '"':
			break loop
		case '\\': // escaped byte follows
			p.rune()
		case escNewl, '`', '$':
			tok = _Lit
			break loop
		}
	}
	p.tok, p.val = tok, p.endLit()
}

// advanceLitNested lexes a literal in a zsh subscript or an extended glob,
// which ends at the bracket matching the opening one. A backslash escapes the
// next byte, which is how zsh allows a literal bracket in a key, and quotes
// are literal in zsh subscripts.
func (p *Parser) advanceLitNested(r, opening, closing rune) {
	tok := _LitWord
loop:
	for p.newLit(r); r != runeEOF; r = p.runeSkipName() {
		switch r {
		case '\\': // escaped byte follows
			p.rune()
		case opening:
			p.nestDepth++
		case closing:
			if p.nestDepth == 0 {
				break loop
			}
			p.nestDepth--
		case '\'', '"':
			if p.quote == extGlobPattern {
				tok = _Lit
				break loop
			}
		case escNewl, '`', '$':
			tok = _Lit
			break loop
		}
	}
	p.tok, p.val = tok, p.endLit()
}

func (p *Parser) advanceLitHdoc(r rune) {
	stop := p.hdocStops[len(p.hdocStops)-1]
	if stop == nil {
		// The heredoc is closed; this is the newline after its closing word.
		p.tok = _Newl
		return
	}
	// Unlike the rest of nextKeepSpaces quote states, we handle escaped
	// newlines here. The first line can only end the heredoc if it starts
	// right after a newline, rather than after an expansion or mid-line.
	lineStart := p.tok == _Newl
	for r == escNewl {
		r = p.rune()
	}
	p.pos = p.nextPos()

	p.tok = _Lit
	p.newLit(r)
	var lBeg int   // the start of the current line in litBs
	var lStart int // the same, after any skipped tabs and line continuations
	var lPos Pos
	for atLineStart := true; ; r = p.runeSkipName() {
		if atLineStart {
			lBeg = p.litLen()
			// Like Bash, skip line continuations and, with <<-, leading tabs,
			// in any order.
			for lineStart && (r == escNewl || (p.quote == hdocBodyTabs && r == '\t')) {
				r = p.rune()
			}
			lStart = p.litLen()
			lPos = p.nextPos() // the first rune in the line
			atLineStart = false
		}
		switch r {
		case '$':
			if lineStart && p.dollarInStop(p.litBytes()[lStart:]) {
				break // a literal '$' in the closing word
			}
			fallthrough
		case escNewl:
			p.val = p.endLit()
			return
		case '\\': // escaped byte follows
			p.rune()
		case '`':
			if !p.backquoteEnd() {
				p.val = p.endLit()
				return
			}
			fallthrough
		case ')', '\n', runeEOF:
			if lineStart && p.closesHdoc(lStart, r, lPos) {
				p.tok = _LitWord
				p.val = p.endLit()[:lBeg]
				if p.val == "" {
					p.tok = _Newl
				}
				return
			}
			if r == ')' {
				break // part of the body
			}
			if r != '\n' {
				// Like other shells, end an unclosed heredoc
				// at EOF or at a closing backquote.
				if p.val = p.endLit(); p.val == "" {
					p.next()
				}
				return
			}
			lineStart, atLineStart = true, true
		}
	}
}

func (p *Parser) quotedHdocWord() *Word {
	r := p.r
	p.newLit(r)
	pos := p.nextPos()
	for ; r != runeEOF; r = p.rune() {
		lBeg := p.litLen()
		for p.quote == hdocBodyTabs && r == '\t' {
			r = p.rune()
		}
		lStart := p.litLen()
		lPos := p.nextPos()
		closed := false
	runeLoop:
		for {
			switch r {
			case runeEOF, '\n':
				break runeLoop
			case '`':
				if p.backquoteEnd() {
					break runeLoop
				}
			case ')':
				if closed = p.closesHdoc(lStart, r, lPos); closed {
					break runeLoop
				}
			case escNewl:
				if !p.litEscNewl {
					break // removed, so the line goes on
				}
				p.litKeepEscNewl()
				p.escNewlEnd = -1 // part of the literal, not removed
				break runeLoop
			}
			r = p.rune()
		}
		if closed || p.closesHdoc(lStart, r, lPos) {
			if r == escNewl {
				// The closing line is a lone backslash, so its newline
				// ends the heredoc like any other, as in [Parser.comment].
				p.plainNewline()
			}
			val := p.endLit()[:lBeg]
			if val == "" {
				return nil
			}
			return p.wordOne(p.lit(pos, val))
		}
		if r == '`' {
			break // closing backquote
		}
	}
	// Like other shells, end an unclosed heredoc
	// at EOF or at a closing backquote.
	if val := p.endLit(); val != "" {
		return p.wordOne(p.lit(pos, val))
	}
	return nil
}

// dollarInStop reports whether a heredoc line so far, ending at a '$' in [Parser.r],
// continues with the rest of the innermost heredoc's stop word and then ends,
// so that the '$' is a literal part of its closing word.
func (p *Parser) dollarInStop(line []byte) bool {
	rest, ok := bytes.CutPrefix(p.hdocStops[len(p.hdocStops)-1], line)
	if !ok || !p.peekHasPrefix(rest) {
		return false
	}
	switch p.peekAt(len(rest)) {
	case '\n', peekEOF:
		return true
	case '`':
		return p.backquoteEnd()
	case ')':
		return p.hdocParenEnd
	}
	return false
}

// closesHdoc reports whether the line in [Parser.litBytes] from lStart,
// ending at r, is the stop word of the innermost heredoc.
// If so, it closes the heredoc, whose closing word is at lPos.
func (p *Parser) closesHdoc(lStart int, r rune, lPos Pos) bool {
	if r == ')' && !p.hdocParenEnd {
		return false
	}
	line := p.litBytes()[lStart:]
	if r != runeEOF && len(line) > 0 {
		line = line[:len(line)-1] // minus the trailing newline, backquote, or parenthesis
	}
	if !bytes.Equal(line, p.hdocStops[len(p.hdocStops)-1]) {
		return false
	}
	p.hdocClosePos = lPos
	p.hdocStops[len(p.hdocStops)-1] = nil
	return true
}

func (p *Parser) advanceLitRe(r rune) {
	for p.newLit(r); ; r = p.rune() {
		switch r {
		case '\\':
			p.rune()
		case '(':
			p.rxOpenParens++
		case ')':
			if p.rxOpenParens--; p.rxOpenParens < 0 {
				p.tok, p.val = _LitWord, p.endLit()
				p.quote = testExpr
				return
			}
		case ' ', '\t', '\r', '\n', ';', '&', '>', '<':
			if p.rxOpenParens <= 0 {
				p.tok, p.val = _LitWord, p.endLit()
				p.quote = testExpr
				return
			}
		case '"', '\'', '$', '`':
			p.tok, p.val = _Lit, p.endLit()
			return
		case runeEOF:
			p.tok, p.val = _LitWord, p.endLit()
			return
		}
	}
}

func testUnaryOp(val string) UnTestOperator {
	switch val {
	case "!":
		return TsNot
	case "-e", "-a":
		return TsExists
	case "-f":
		return TsRegFile
	case "-d":
		return TsDirect
	case "-c":
		return TsCharSp
	case "-b":
		return TsBlckSp
	case "-p":
		return TsNmPipe
	case "-S":
		return TsSocket
	case "-L", "-h":
		return TsSmbLink
	case "-k":
		return TsSticky
	case "-g":
		return TsGIDSet
	case "-u":
		return TsUIDSet
	case "-G":
		return TsGrpOwn
	case "-O":
		return TsUsrOwn
	case "-N":
		return TsModif
	case "-r":
		return TsRead
	case "-w":
		return TsWrite
	case "-x":
		return TsExec
	case "-s":
		return TsNoEmpty
	case "-t":
		return TsFdTerm
	case "-z":
		return TsEmpStr
	case "-n":
		return TsNempStr
	case "-o":
		return TsOptSet
	case "-v":
		return TsVarSet
	case "-R":
		return TsRefVar
	default:
		return 0
	}
}

func testBinaryOp(val string) BinTestOperator {
	switch val {
	case "=":
		return TsMatchShort
	case "==":
		return TsMatch
	case "!=":
		return TsNoMatch
	case "=~":
		return TsReMatch
	case "-nt":
		return TsNewer
	case "-ot":
		return TsOlder
	case "-ef":
		return TsDevIno
	case "-eq":
		return TsEql
	case "-ne":
		return TsNeq
	case "-le":
		return TsLeq
	case "-ge":
		return TsGeq
	case "-lt":
		return TsLss
	case "-gt":
		return TsGtr
	default:
		return 0
	}
}
