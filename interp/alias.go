// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Placeholders for what surrounds an alias in a simple command, so that
// its text can be parsed on its own. The original nodes then replace them.
const (
	aliasPlaceholder  = "__sh_alias_"
	aliasRedirsBefore = aliasPlaceholder + "redirs_before"
	aliasAssigns      = aliasPlaceholder + "assigns"
	aliasArgs         = aliasPlaceholder + "args"
	aliasRedirsAfter  = aliasPlaceholder + "redirs_after"
)

// expandAlias returns the statements which replace st if it is a simple
// command naming an alias. The statements do not need expanding again.
//
// Bash expands aliases as it reads its input, before parsing it. We are given
// a syntax tree, so we can only support aliases whose text forms entire
// statements, once followed by the rest of the simple command. When st is an
// operand, such as in `foo | st` or `foo && st`, so are all of the statements.
func (r *Runner) expandAlias(ctx context.Context, st *syntax.Stmt) (_ []*syntax.Stmt, ok bool) {
	if len(r.alias) == 0 || !r.opts[optExpandAliases] {
		return nil, false
	}
	stmts, ok, err := r.expandAliasStmt(ctx, newAliasStmt(st), nil)
	if ok && r.stop(ctx) {
		return nil, true // cancelled while expanding
	}
	if err != nil {
		// Like a syntax error in an interactive shell.
		r.errf("%v\n", err)
		r.exit = exitStatus{}
		r.exit.discard()
		r.exit.code = 2
		r.lastExit = r.exit
		return nil, true
	}
	return stmts, ok
}

// wordAliases records which aliases a word's text comes from, if any.
// Like in Bash, a word does not expand any of them again.
type wordAliases map[*syntax.Word][]string

// aliasStmt is a statement which may use an alias.
type aliasStmt struct {
	*syntax.Stmt

	// before is how many of the redirections come before the command's name.
	before int
}

// newAliasStmt must be called while the nodes have their source positions.
func newAliasStmt(st *syntax.Stmt) aliasStmt {
	as := aliasStmt{Stmt: st}
	if call, _ := st.Cmd.(*syntax.CallExpr); call != nil && len(call.Args) > 0 {
		for _, rd := range st.Redirs {
			// Our own redirections, like the one for |&, have no position.
			if rd.OpPos.IsValid() && call.Args[0].Pos().After(rd.OpPos) {
				as.before++
			}
		}
	}
	return as
}

// aliasName returns the alias which a word may expand to, if any.
func aliasName(word *syntax.Word) string {
	if len(word.Parts) != 1 {
		return "" // such as from doneAliasWord
	}
	return word.Lit()
}

// doneAliasWord returns a literal word which is not expanded as an alias.
// It ends with an empty literal, so that it is still printed as it was written,
// such as by `jobs`.
func doneAliasWord(name string, pos syntax.Pos) *syntax.Word {
	return &syntax.Word{Parts: []syntax.WordPart{
		&syntax.Lit{ValuePos: pos, ValueEnd: pos, Value: name},
		&syntax.Lit{ValuePos: pos, ValueEnd: pos},
	}}
}

// expandAliasStmt implements [Runner.expandAlias].
// It only modifies st if from is not nil, as then st comes from an alias.
func (r *Runner) expandAliasStmt(ctx context.Context, st aliasStmt, from wordAliases) (_ []*syntax.Stmt, ok bool, _ error) {
	call, _ := st.Cmd.(*syntax.CallExpr)
	if call == nil || len(call.Args) == 0 {
		return nil, false, nil
	}
	name, pos := aliasName(call.Args[0]), call.Args[0].Pos()
	if _, ok := r.alias[name]; !ok || slices.Contains(from[call.Args[0]], name) {
		if from != nil && name != "" {
			// Like in Bash, an alias defined later does not matter.
			call.Args[0] = doneAliasWord(name, pos)
		}
		return nil, false, nil
	}
	if ctx.Err() != nil {
		return nil, true, nil // a few aliases can expand to endless statements
	}
	if r.stmtDepth >= maxStmtDepth {
		return nil, true, fmt.Errorf("alias nesting is deeper than %d levels", maxStmtDepth)
	}
	r.stmtDepth++
	defer func() { r.stmtDepth-- }()
	if from == nil {
		from = make(wordAliases)
	}

	around := aliasContext{
		redirsBefore: st.Redirs[:st.before],
		assigns:      call.Assigns,
		args:         call.Args,
		redirsAfter:  st.Redirs[st.before:],
	}
	file, inner, err := r.parseAlias(&around, from)
	if err != nil {
		return nil, true, fmt.Errorf("alias %s: %w", name, err)
	}
	for _, st := range inner {
		around.fill(&st)
		nested, ok, err := r.expandAliasStmt(ctx, st, from)
		if err != nil {
			return nil, true, err
		}
		if !ok {
			continue
		}
		if i := slices.Index(file.Stmts, st.Stmt); i >= 0 {
			file.Stmts = slices.Replace(file.Stmts, i, i+1, nested...)
		} else {
			*st.Stmt = *joinStmts(nested, pos)
		}
	}
	if around.placeholders != 0 {
		return nil, true, fmt.Errorf("alias %s: unsupported before more words or redirects", name)
	}
	return modifyStmts(file.Stmts, st.Stmt, pos), true, nil
}

// aliasContext is what surrounds the alias text in a simple command.
type aliasContext struct {
	redirsBefore, redirsAfter []*syntax.Redirect
	assigns                   []*syntax.Assign
	args                      []*syntax.Word

	placeholders int // how many were parsed and not yet filled
}

// parseAlias parses the text of the aliases at the start of c.args, removing
// them, with placeholders for the rest of c. It returns all the statements
// inside the file too, to be found before any original nodes are added.
func (r *Runner) parseAlias(c *aliasContext, from wordAliases) (*syntax.File, []aliasStmt, error) {
	pos := c.args[0].Pos()
	var sb strings.Builder
	if len(c.redirsBefore) > 0 {
		sb.WriteString(">" + aliasRedirsBefore + " ")
	}
	if len(c.assigns) > 0 {
		sb.WriteString(aliasAssigns + "= ")
	}
	// Each piece of the text ends at an offset and comes from some aliases.
	type piece struct {
		end     int
		aliases []string
	}
	var pieces []piece
	for len(c.args) > 0 {
		word := c.args[0]
		name := aliasName(word)
		src, ok := r.alias[name]
		if !ok || slices.Contains(from[word], name) {
			break
		}
		sb.WriteString(src)
		pieces = append(pieces, piece{sb.Len(), append(slices.Clip(from[word]), name)})
		c.args = c.args[1:]
		// An alias ending with a blank expands the next word too.
		if !strings.HasSuffix(src, " ") && !strings.HasSuffix(src, "\t") {
			break
		}
	}
	if len(c.args) > 0 {
		sb.WriteString(" " + aliasArgs)
	}
	if len(c.redirsAfter) > 0 {
		sb.WriteString(" >" + aliasRedirsAfter)
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(sb.String()), "")
	if err != nil {
		return nil, nil, err
	}

	var inner []aliasStmt
	syntax.Walk(file, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.Stmt:
			inner = append(inner, newAliasStmt(node))
		case *syntax.CallExpr:
			for _, arg := range node.Args {
				offs := int(arg.Pos().Offset())
				if i := slices.IndexFunc(pieces, func(p piece) bool { return offs < p.end }); i >= 0 {
					from[arg] = pieces[i].aliases
				}
			}
		case *syntax.Lit:
			c.placeholders += strings.Count(node.Value, aliasPlaceholder)
		}
		moveNode(node, pos)
		return true
	})
	return file, inner, nil
}

// fill replaces the placeholders directly in st with the original nodes.
func (c *aliasContext) fill(st *aliasStmt) {
	before := c.fillRedirs(st.Redirs[:st.before])
	st.Redirs = append(before, c.fillRedirs(st.Redirs[st.before:])...)
	st.before = len(before)

	switch cm := st.Cmd.(type) {
	case *syntax.CallExpr:
		cm.Assigns = c.fillAssigns(cm.Assigns)
		if last := len(cm.Args) - 1; last >= 0 && cm.Args[last].Lit() == aliasArgs {
			c.placeholders--
			cm.Args = slices.Concat(cm.Args[:last], c.args)
		}
	case *syntax.DeclClause:
		cm.Assigns = c.fillAssigns(cm.Assigns)
		if last := len(cm.Args) - 1; last >= 0 && cm.Args[last].Name != nil && cm.Args[last].Name.Value == aliasArgs {
			c.placeholders--
			cm.Args = cm.Args[:last]
			for _, word := range c.args {
				cm.Args = append(cm.Args, wordAssign(word))
			}
		}
	case *syntax.LetClause:
		last := len(cm.Exprs) - 1
		if word, ok := cm.Exprs[last].(*syntax.Word); ok && word.Lit() == aliasArgs {
			c.placeholders--
			cm.Exprs = cm.Exprs[:last]
			for _, word := range c.args {
				cm.Exprs = append(cm.Exprs, word)
			}
		}
	}
}

func (c *aliasContext) fillRedirs(redirs []*syntax.Redirect) []*syntax.Redirect {
	var filled []*syntax.Redirect
	for _, rd := range redirs {
		switch rd.Word.Lit() {
		case aliasRedirsBefore:
			c.placeholders--
			filled = append(filled, c.redirsBefore...)
		case aliasRedirsAfter:
			c.placeholders--
			filled = append(filled, c.redirsAfter...)
		default:
			filled = append(filled, rd)
		}
	}
	return filled
}

func (c *aliasContext) fillAssigns(assigns []*syntax.Assign) []*syntax.Assign {
	if len(assigns) == 0 || assigns[0].Name.Value != aliasAssigns {
		return assigns
	}
	c.placeholders--
	return slices.Concat(c.assigns, assigns[1:])
}

// modifyStmts applies the `!`, `&`, and similar of the original statement
// to those which replace it.
func modifyStmts(stmts []*syntax.Stmt, orig *syntax.Stmt, pos syntax.Pos) []*syntax.Stmt {
	if len(stmts) == 0 {
		if orig.Negated { // like a lone `!`
			return []*syntax.Stmt{{Position: pos, Negated: true}}
		}
		return nil
	}
	// A negation applies to the first pipeline, and `&` to the last list.
	first, last := stmts[0], stmts[len(stmts)-1]
	if orig.Negated {
		for {
			list, ok := first.Cmd.(*syntax.BinaryCmd)
			if !ok || (list.Op != syntax.AndStmt && list.Op != syntax.OrStmt) {
				break
			}
			first = list.X
		}
		first.Negated = !first.Negated
	}
	last.Background = last.Background || orig.Background
	last.Coprocess = last.Coprocess || orig.Coprocess
	last.Disown = last.Disown || orig.Disown
	return stmts
}

// joinStmts returns a single statement which runs all of stmts.
func joinStmts(stmts []*syntax.Stmt, pos syntax.Pos) *syntax.Stmt {
	if len(stmts) == 1 {
		return stmts[0]
	}
	st := &syntax.Stmt{Position: pos}
	if len(stmts) > 0 {
		st.Cmd = &syntax.Block{Lbrace: pos, Rbrace: pos, Stmts: stmts}
	}
	return st
}

// moveNode gives a node from an alias the position where the alias is used,
// as seen by handlers and $LINENO.
func moveNode(node syntax.Node, pos syntax.Pos) {
	switch node := node.(type) {
	case *syntax.Stmt:
		node.Position = pos
	case *syntax.Redirect:
		node.OpPos = pos
	case *syntax.Lit:
		node.ValuePos, node.ValueEnd = pos, pos
	case *syntax.SglQuoted:
		node.Left = pos
	case *syntax.DblQuoted:
		node.Left = pos
	case *syntax.ParamExp:
		if node.Dollar.IsValid() { // unlike `a[i]` in arithmetic
			node.Dollar = pos
		}
	case *syntax.CmdSubst:
		node.Left = pos
	}
}

// wordAssign parses the argument to a command as one to a declaration clause,
// where it may be an assignment.
func wordAssign(word *syntax.Word) *syntax.Assign {
	naked := &syntax.Assign{Naked: true, Value: word}
	var sb strings.Builder
	sb.WriteString("declare ")
	if err := syntax.NewPrinter().Print(&sb, word); err != nil {
		return naked
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(sb.String()), "")
	if err != nil || len(file.Stmts) != 1 {
		return naked
	}
	decl, _ := file.Stmts[0].Cmd.(*syntax.DeclClause)
	if decl == nil || len(decl.Args) != 1 {
		return naked
	}
	syntax.Walk(decl, func(node syntax.Node) bool {
		moveNode(node, word.Pos())
		return true
	})
	return decl.Args[0]
}
