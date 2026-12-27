package syntax

import "slices"

// compact specifies whether spaces end an expression, as in let.
func (p *Parser) arithmExpr(compact bool) ArithmExpr {
	p.enterNode()
	defer p.leaveNode()
	return p.arithmExprBinary(compact, 0)
}

// These function names are inspired by Bash's expr.c

func (p *Parser) arithmExprAssign(compact bool) ArithmExpr {
	// Assign is different from the other binary operators because it's
	// right-associative and needs to check that it's placed after a name
	value := p.arithmExprTernary(compact)
	switch BinAritOperator(p.tok) {
	case AddAssgn, SubAssgn, MulAssgn, QuoAssgn, RemAssgn, AndAssgn,
		OrAssgn, XorAssgn, ShlAssgn, ShrAssgn, Assgn,
		AndBoolAssgn, OrBoolAssgn, XorBoolAssgn, PowAssgn:
		if compact && p.spaced {
			return value
		}
		if !p.isArithAssignTarget(value) {
			p.posErr(p.pos, "%#q must follow a name", p.tok)
		}
		pos := p.pos
		tok := p.tok
		p.nextArithOp(compact)
		p.enterNode()
		y := p.arithmExprAssign(compact)
		p.leaveNode()
		if y == nil {
			p.followErrExp(pos, tok)
		}
		return &BinaryArithm{
			OpPos: pos,
			Op:    BinAritOperator(tok),
			X:     value,
			Y:     y,
		}
	}
	return value
}

func (p *Parser) arithmExprTernary(compact bool) ArithmExpr {
	value := p.arithmExprBinary(compact, 1) // all but commas
	if BinAritOperator(p.tok) != TernQuest || (compact && p.spaced) {
		return value
	}

	if value == nil {
		p.curErr("%#q must follow an expression", p.tok)
	}
	questPos := p.pos
	p.nextArithOp(compact)
	if BinAritOperator(p.tok) == TernColon {
		p.followErrExp(questPos, TernQuest)
	}
	trueExpr := p.arithmExpr(compact)
	if trueExpr == nil {
		p.followErrExp(questPos, TernQuest)
	}
	if BinAritOperator(p.tok) != TernColon {
		p.posErr(questPos, "ternary operator missing %#q after %#q", colon, quest)
	}
	colonPos := p.pos
	p.nextArithOp(compact)
	p.enterNode()
	falseExpr := p.arithmExprTernary(compact)
	p.leaveNode()
	if falseExpr == nil {
		p.followErrExp(colonPos, TernColon)
	}
	return &BinaryArithm{
		OpPos: questPos,
		Op:    TernQuest,
		X:     value,
		Y: &BinaryArithm{
			OpPos: colonPos,
			Op:    TernColon,
			X:     trueExpr,
			Y:     falseExpr,
		},
	}
}

func (p *Parser) arithmExprPower(compact bool) ArithmExpr {
	// Power is different from the other binary operators because it's right-associative
	value := p.arithmExprUnary(compact)
	if BinAritOperator(p.tok) != Pow || (compact && p.spaced) {
		return value
	}

	if value == nil {
		p.curErr("%#q must follow an expression", p.tok)
	}

	op := p.tok
	pos := p.pos
	p.nextArithOp(compact)
	p.enterNode()
	y := p.arithmExprPower(compact)
	p.leaveNode()
	if y == nil {
		p.followErrExp(pos, op)
	}
	return &BinaryArithm{
		OpPos: pos,
		Op:    BinAritOperator(op),
		X:     value,
		Y:     y,
	}
}

func (p *Parser) arithmExprUnary(compact bool) ArithmExpr {
	if !compact {
		p.got(_Newl)
	}

	switch UnAritOperator(p.tok) {
	case Not, BitNegation, Plus, Minus:
		ue := &UnaryArithm{OpPos: p.pos, Op: UnAritOperator(p.tok)}
		p.nextArithOp(compact)
		p.enterNode()
		ue.X = p.arithmExprUnary(compact)
		p.leaveNode()
		if ue.X == nil {
			p.followErrExp(ue.OpPos, ue.Op)
		}
		return ue
	}
	return p.arithmExprValue(compact)
}

func (p *Parser) arithmExprValue(compact bool) ArithmExpr {
	var x ArithmExpr
	switch p.tok {
	case addAdd, subSub:
		ue := &UnaryArithm{OpPos: p.pos, Op: UnAritOperator(p.tok)}
		p.nextArith(compact)
		if p.tok != _LitWord {
			p.followErr(ue.OpPos, ue.Op, noQuote("a literal"))
		}
		ue.X = p.arithmExprValue(compact)
		return ue
	case leftParen:
		pe := &ParenArithm{Lparen: p.pos}
		p.nextArithOp(compact)
		pe.X = p.followArithm(leftParen, pe.Lparen)
		pe.Rparen = p.matched(pe.Lparen, leftParen, rightParen)
		if p.quote == paramExpArithm && p.tok == _LitWord {
			// Zsh subscripts never get here, so this only reports the error.
			p.checkLang(pe.Lparen, LangZsh, "subscript flags")
		}
		x = pe
	case leftBrack:
		p.curErr("%#q must follow a name like a[i]", p.tok)
	case colon:
		p.curErr("ternary operator missing %#q before %#q", quest, colon)
	case _LitWord:
		l := p.getLit()
		if p.tok == leftParen && !p.spaced && ValidName(l.Value) {
			x = p.callArithm(l)
			break
		}
		if p.tok != leftBrack {
			x = p.wordOne(l)
			break
		}
		p.checkLang(p.pos, langBashLike|LangMirBSDKorn|LangZsh, "arrays")
		pe := &ParamExp{Short: true, Param: l}
		pe.Index = p.eitherIndex()
		x = p.wordOne(pe)
	default:
		if w := p.getWord(); w != nil {
			x = w
		} else {
			return nil
		}
	}

	if compact && p.spaced {
		return x
	}
	if !compact {
		p.got(_Newl)
	}

	// we want real nil, not (*Word)(nil) as that
	// sets the type to non-nil and then x != nil
	if p.tok == addAdd || p.tok == subSub {
		if !p.isArithAssignTarget(x) {
			p.curErr("%#q must follow a name", p.tok)
		}
		u := &UnaryArithm{
			Post:  true,
			OpPos: p.pos,
			Op:    UnAritOperator(p.tok),
			X:     x,
		}
		p.nextArith(compact)
		return u
	}
	return x
}

// callArithm parses a zsh math function call like atan(y, x),
// whose arguments are separated by commas.
func (p *Parser) callArithm(name *Lit) *CallArithm {
	p.checkLang(p.pos, LangZsh, "math function calls")
	ca := &CallArithm{Name: name, Lparen: p.pos}
	p.enterNode()
	p.nextArith(false)
	sepTok, sepPos := leftParen, ca.Lparen
	for p.tok != rightParen || len(ca.Args) > 0 {
		arg := p.arithmExprAssign(false)
		if arg == nil {
			p.followErrExp(sepPos, sepTok)
		}
		ca.Args = append(ca.Args, arg)
		if BinAritOperator(p.tok) != Comma {
			break
		}
		sepTok, sepPos = p.tok, p.pos
		p.nextArith(false)
	}
	p.leaveNode()
	ca.Rparen = p.matched(ca.Lparen, leftParen, rightParen)
	return ca
}

// nextArith consumes a token.
// It returns true if compact and the token was followed by spaces
func (p *Parser) nextArith(compact bool) bool {
	p.next()
	if compact && p.spaced {
		return true
	}
	if !compact {
		p.got(_Newl)
	}
	return false
}

func (p *Parser) nextArithOp(compact bool) {
	pos := p.pos
	tok := p.tok
	if p.nextArith(compact) {
		p.followErrExp(pos, tok)
	}
}

// arithmBinaryOps lists the left-associative binary operators by precedence,
// from loosest to tightest.
var arithmBinaryOps = [...][]BinAritOperator{
	{Comma}, // assignments and ternaries bind tighter than this level only
	{OrArit, XorBool},
	{AndArit},
	{Or},
	{Xor},
	{And},
	{Eql, Neq},
	{Lss, Gtr, Leq, Geq},
	{Shl, Shr},
	{Add, Sub},
	{Mul, Quo, Rem},
}

// arithmExprBinary parses an expression whose left-associative binary operators
// bind at least as tightly as level, an index into [arithmBinaryOps].
func (p *Parser) arithmExprBinary(compact bool, level int) ArithmExpr {
	openNodes := p.openNodes
	value := p.arithmExprOperand(compact, level)
	for {
		foundOp := BinAritOperator(p.tok)
		if !slices.Contains(arithmBinaryOps[level], foundOp) || (compact && p.spaced) {
			p.openNodes = openNodes
			return value
		}

		if value == nil {
			p.curErr("%#q must follow an expression", p.tok)
		}
		// Each operator in a chain nests the syntax tree one level deeper.
		p.enterNode()

		pos := p.pos
		p.nextArithOp(compact)
		y := p.arithmExprOperand(compact, level)
		if y == nil {
			p.followErrExp(pos, foundOp)
		}

		value = &BinaryArithm{
			OpPos: pos,
			Op:    foundOp,
			X:     value,
			Y:     y,
		}
	}
}

// arithmExprOperand parses an operand of the binary operators at level.
func (p *Parser) arithmExprOperand(compact bool, level int) ArithmExpr {
	switch level {
	case 0:
		return p.arithmExprAssign(compact)
	case len(arithmBinaryOps) - 1:
		return p.arithmExprPower(compact)
	}
	return p.arithmExprBinary(compact, level+1)
}

// isArithAssignTarget reports whether left can be assigned to in an
// arithmetic expression, as in "x=1" or "x++".
func (p *Parser) isArithAssignTarget(left ArithmExpr) bool {
	if isArithName(left) {
		return true
	}
	if p.quote != arithmExprLet {
		return false
	}
	// The arguments to let are words which are expanded before the
	// arithmetic is evaluated, so an expansion can supply the name
	// being assigned to, as in "let $1=$1+1".
	w, ok := left.(*Word)
	if !ok {
		return false
	}
	for _, part := range w.Parts {
		if _, isLit := part.(*Lit); !isLit {
			return true
		}
	}
	return false
}

func isArithName(left ArithmExpr) bool {
	w, ok := left.(*Word)
	if !ok || len(w.Parts) != 1 {
		return false
	}
	switch wp := w.Parts[0].(type) {
	case *Lit:
		return ValidName(wp.Value)
	case *ParamExp:
		return wp.nakedIndex()
	default:
		return false
	}
}

func (p *Parser) followArithm(ftok token, fpos Pos) ArithmExpr {
	x := p.arithmExpr(false)
	if x == nil {
		p.followErrExp(fpos, ftok)
	}
	return x
}

func (p *Parser) arithmMatchingErr(pos Pos, left, right token) {
	switch p.tok {
	case _Lit, _LitWord:
		p.curErr("not a valid arithmetic operator: %#q", p.val)
	case leftBrack:
		p.curErr("%#q must follow a name like a[i]", leftBrack)
	case colon:
		p.curErr("ternary operator missing %#q before %#q", quest, colon)
	case rightParen, _EOF:
		p.matchingErr(pos, left, right)
	default:
		if p.quote&allArithmExpr != 0 {
			p.curErr("not a valid arithmetic operator: %#q", p.tok)
		}
		p.matchingErr(pos, left, right)
	}
}

func (p *Parser) matchedArithm(lpos Pos, left, right token) {
	if !p.got(right) {
		p.arithmMatchingErr(lpos, left, right)
	}
}

func (p *Parser) arithmEnd(ltok token, lpos Pos, old nestedState) Pos {
	if p.tok != rightParen || p.r != ')' {
		if p.recoverError() {
			return recoveredPos
		}
		p.arithmMatchingErr(lpos, ltok, dblRightParen)
	}
	p.rune()
	p.postNested(old)
	pos := p.pos
	p.next()
	return pos
}
