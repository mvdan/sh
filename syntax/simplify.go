// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"slices"
	"strings"
)

// Simplify modifies a node to remove redundant pieces of syntax, and returns
// whether any changes were made.
//
// The changes currently applied are:
//
//	Remove clearly useless parentheses       $(( (expr) ))
//	Remove dollars from vars in exprs        (($var))
//	Remove duplicate subshells               $( (stmts) )
//	Remove redundant quotes                  [[ "$var" == str ]]
//	Remove parentheses around tests          [[ (a) ]]
//	Merge negations with test operators      [[ ! -n $var ]]
//	Use == rather than = in tests            [[ $var = str ]]
//	Use single quotes to shorten literals    "\$foo"
//	Join lists of test clauses               [[ a ]] || [[ b ]]
func Simplify(n Node) bool {
	s := simplifier{inIndex: make(map[ArithmExpr]bool)}
	for node := range Preorder(n) {
		s.visit(node)
	}
	return s.modified
}

type simplifier struct {
	modified bool

	// inIndex holds arithmetic nodes within an array index
	// or a math function call; see [simplifier.markIndex].
	inIndex map[ArithmExpr]bool

	// comments holds those in the statements visited so far;
	// see [simplifier.removeParensTest].
	comments []Comment
}

// markIndex records an array index so that its parentheses are not removed
// and its parameters are not inlined, as x[i], x[(i)], and x[$i] differ
// when x is an associative array.
// Nested arithmetic expansions like x[$((i))] are left out,
// as those are always arithmetic and never string keys.
func (s *simplifier) markIndex(expr ArithmExpr) {
	switch expr := expr.(type) {
	case *BinaryArithm:
		s.inIndex[expr] = true
		s.markIndex(expr.X)
		s.markIndex(expr.Y)
	case *ParenArithm:
		s.inIndex[expr] = true
		s.markIndex(expr.X)
	case *UnaryArithm:
		// visit never inlines the parameters of a unary expression.
		s.markIndex(expr.X)
	}
}

func (s *simplifier) visit(node Node) {
	switch node := node.(type) {
	case *Stmt:
		s.joinTestClauses(node, false)
	case *IfClause:
		for _, st := range node.Cond {
			s.joinTestClauses(st, true)
		}
	case *WhileClause:
		for _, st := range node.Cond {
			s.joinTestClauses(st, true)
		}
	case *Assign:
		s.markIndex(node.Index)
	case *ArrayElem:
		s.markIndex(node.Index)
	case *CallArithm:
		// Zsh math functions declared with "functions -s -M"
		// take their argument as a string.
		for _, arg := range node.Args {
			s.markIndex(arg)
		}
	case *ParamExp:
		s.markIndex(node.Index)
		for _, sub := range node.Subscripts {
			s.markIndex(sub)
		}

		if node.Slice == nil {
			break
		}
		node.Slice.Offset = s.removeParensArithm(node.Slice.Offset)
		node.Slice.Offset = s.inlineSimpleParams(node.Slice.Offset)
		node.Slice.Length = s.removeParensArithm(node.Slice.Length)
		node.Slice.Length = s.inlineSimpleParams(node.Slice.Length)
	case *ArithmExp:
		node.X = s.removeParensArithm(node.X)
		node.X = s.inlineSimpleParams(node.X)
	case *ArithmCmd:
		node.X = s.removeParensArithm(node.X)
		node.X = s.inlineSimpleParams(node.X)
	case *ParenArithm:
		if !s.inIndex[node] {
			node.X = s.removeParensArithm(node.X)
			node.X = s.inlineSimpleParams(node.X)
		}
	case *BinaryArithm:
		if !s.inIndex[node] {
			node.X = s.inlineSimpleParams(node.X)
			node.Y = s.inlineSimpleParams(node.Y)
		}
	case *CmdSubst:
		node.Stmts = s.inlineSubshell(node.Stmts)
	case *Subshell:
		node.Stmts = s.inlineSubshell(node.Stmts)
	case *Word:
		node.Parts = s.simplifyWord(node.Parts)
	case *TestClause:
		node.X = s.removeParensTest(node.X, node.Right)
		node.X = s.removeNegateTest(node.X)
	case *ParenTest:
		node.X = s.removeParensTest(node.X, node.Rparen)
		node.X = s.removeNegateTest(node.X)
	case *BinaryTest:
		node.X = s.unquoteParams(node.X)
		node.X = s.removeNegateTest(node.X)
		if node.Op == TsMatchShort {
			s.modified = true
			node.Op = TsMatch
		}
		switch node.Op {
		case TsMatch, TsNoMatch:
			// unquoting enables globbing
		case TsReMatch:
			// unquoting turns a literal string into a regular expression
		default:
			node.Y = s.unquoteParams(node.Y)
		}
		node.Y = s.removeNegateTest(node.Y)
	case *UnaryTest:
		node.X = s.unquoteParams(node.X)
	}
}

func (s *simplifier) simplifyWord(wps []WordPart) []WordPart {
parts:
	for i, wp := range wps {
		dq, _ := wp.(*DblQuoted)
		if dq == nil || dq.Dollar || len(dq.Parts) != 1 {
			break
		}
		lit, _ := dq.Parts[0].(*Lit)
		if lit == nil {
			break
		}
		var sb strings.Builder
		escaped := false
		for _, r := range lit.Value {
			switch r {
			case '\\':
				escaped = !escaped
				if escaped {
					continue
				}
			case '\'':
				continue parts
			case '$', '"', '`':
				escaped = false
			default:
				if escaped {
					continue parts
				}
			}
			sb.WriteRune(r)
		}
		newVal := sb.String()
		if newVal == lit.Value {
			break
		}
		s.modified = true
		wps[i] = &SglQuoted{
			Left:  dq.Pos(),
			Right: dq.End(),
			Value: newVal,
		}
	}
	return wps
}

func (s *simplifier) removeParensArithm(x ArithmExpr) ArithmExpr {
	for {
		par, _ := x.(*ParenArithm)
		if par == nil {
			return x
		}
		s.modified = true
		x = par.X
	}
}

func (s *simplifier) inlineSimpleParams(x ArithmExpr) ArithmExpr {
	w, _ := x.(*Word)
	if w == nil || len(w.Parts) != 1 {
		return x
	}
	pe, _ := w.Parts[0].(*ParamExp)
	if pe == nil || pe.Param == nil || !ValidName(pe.Param.Value) {
		// Not a POSIX-like parameter expansion, or not a valid name without `$`, like $3.
		return x
	}
	if !pe.simple() {
		// A complex parameter expansion can't be simplified.
		//
		// Note that index expressions can't generally be simplified
		// either. It's fine to turn ${a[0]} into a[0], but others like
		// a[*] are invalid in many shells including Bash.
		return x
	}
	s.modified = true
	return &Word{Parts: []WordPart{pe.Param}}
}

func (s *simplifier) inlineSubshell(stmts []*Stmt) []*Stmt {
	for len(stmts) == 1 {
		st := stmts[0]
		if !plainStmt(st) {
			break
		}
		sub, _ := st.Cmd.(*Subshell)
		if sub == nil || len(st.Comments) > 0 || len(sub.Last) > 0 {
			break // these comments would have no statement to belong to
		}
		s.modified = true
		stmts = sub.Stmts
	}
	return stmts
}

// joinTestClauses joins a list like "[[ a ]] && [[ b ]]" into "[[ a && b ]]".
//
// "set -e" and the ERR trap ignore the failure of "[[ a ]]" but not of "[[ a && b ]]",
// so "&&" is only joined if errexitIgnored says that they ignore the failure of st too.
// An "||" list fails only when its last command does, so it can always be joined.
func (s *simplifier) joinTestClauses(st *Stmt, errexitIgnored bool) {
	s.comments = append(s.comments, st.Comments...)
	bc, _ := st.Cmd.(*BinaryCmd)
	if bc == nil || (bc.Op != AndStmt && bc.Op != OrStmt) {
		return
	}
	s.joinTestClauses(bc.X, true) // longer lists nest on the left
	liftComments(st, bc.X)
	if bc.Op == AndStmt && !errexitIgnored {
		return
	}
	x, y := plainTestClause(bc.X), plainTestClause(bc.Y)
	if x == nil || y == nil || readsStatus(y) {
		return
	}
	s.comments = append(s.comments, bc.Y.Comments...)
	// Remove any outer parentheses, as the walk has yet to reach these.
	s.visit(x)
	s.visit(y)
	s.modified = true
	op := BinTestOperator(bc.Op) // "&&" and "||" share their tokens
	if op == AndTest {
		// "&&" binds more tightly than "||".
		x.X, y.X = parenOrTest(x), parenOrTest(y)
	}
	st.Cmd = &TestClause{
		Left:     x.Left,
		Right:    y.Right,
		RightEnd: y.RightEnd,
		X:        joinTests(op, bc.OpPos, x.X, y.X),
	}
	liftComments(st, bc.Y)
}

// liftComments moves the comments in child to its parent st, like the parser does
// for test clauses and the first command of a list.
func liftComments(st, child *Stmt) {
	if len(child.Comments) == 0 {
		return
	}
	before, after := splitComments(st.Comments, child.Comments[0].Pos())
	st.Comments = slices.Concat(before, child.Comments, after)
	child.Comments = nil
}

// plainStmt reports whether st is just its command, without the likes of "!" or "&".
func plainStmt(st *Stmt) bool {
	return !st.Negated && !st.Background && !st.Coprocess && !st.Disown &&
		len(st.Redirs) == 0
}

// plainTestClause returns the test clause in st, if st is plain.
func plainTestClause(st *Stmt) *TestClause {
	if !plainStmt(st) {
		return nil
	}
	tc, _ := st.Cmd.(*TestClause)
	return tc
}

// readsStatus reports whether node may read the exit status of the previous command.
// It matches any literal, as arithmetic can use the names without a dollar.
func readsStatus(node Node) bool {
	for node := range Preorder(node) {
		if lit, _ := node.(*Lit); lit != nil {
			switch lit.Value {
			case "?", "PIPESTATUS", "status", "pipestatus": // the last two are from Zsh
				return true
			}
		}
	}
	return false
}

// parenOrTest returns the test in tc, in parentheses if it is an "||" test.
func parenOrTest(tc *TestClause) TestExpr {
	if b, _ := tc.X.(*BinaryTest); b != nil && b.Op == OrTest {
		return &ParenTest{Lparen: tc.Left, Rparen: tc.Right, X: b}
	}
	return tc.X
}

// joinTests joins x and y with op, nesting chains to the right like the parser does.
func joinTests(op BinTestOperator, opPos Pos, x, y TestExpr) TestExpr {
	if b, _ := x.(*BinaryTest); b != nil && b.Op == op {
		b.Y = joinTests(op, opPos, b.Y, y)
		return b
	}
	return &BinaryTest{OpPos: opPos, Op: op, X: x, Y: y}
}

func (s *simplifier) unquoteParams(x TestExpr) TestExpr {
	w, _ := x.(*Word)
	if w == nil || len(w.Parts) != 1 {
		return x
	}
	dq, _ := w.Parts[0].(*DblQuoted)
	if dq == nil || len(dq.Parts) != 1 {
		return x
	}
	if _, ok := dq.Parts[0].(*ParamExp); !ok {
		return x
	}
	s.modified = true
	w.Parts = dq.Parts
	return w
}

// removeParensTest removes the parentheses around x, which is followed by a token at next.
// If there is a comment in between, a lone word keeps its parentheses,
// as Bash and mksh reject the newline ending the comment otherwise.
func (s *simplifier) removeParensTest(x TestExpr, next Pos) TestExpr {
	for {
		par, _ := x.(*ParenTest)
		if par == nil {
			return x
		}
		if endsWithLoneWord(par.X) && slices.ContainsFunc(s.comments, func(c Comment) bool {
			return c.Pos().After(par.Rparen) && next.After(c.Pos())
		}) {
			return x
		}
		s.modified = true
		x = par.X
	}
}

func (s *simplifier) removeNegateTest(x TestExpr) TestExpr {
	u, _ := x.(*UnaryTest)
	if u == nil || u.Op != TsNot {
		return x
	}
	switch y := u.X.(type) {
	case *UnaryTest:
		switch y.Op {
		case TsEmpStr:
			y.Op = TsNempStr
			s.modified = true
			return y
		case TsNempStr:
			y.Op = TsEmpStr
			s.modified = true
			return y
		case TsNot:
			s.modified = true
			return y.X
		}
	case *BinaryTest:
		switch y.Op {
		case TsMatch:
			y.Op = TsNoMatch
			s.modified = true
			return y
		case TsNoMatch:
			y.Op = TsMatch
			s.modified = true
			return y
		}
	}
	return x
}
