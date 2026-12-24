// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
)

// TestWalkFileTests checks that Walk visits every node type, every node which
// is reachable from a parsed file via reflection, each node's children in
// source order, and comments in source order.
func TestWalkFileTests(t *testing.T) {
	t.Parallel()
	wantTypes := []string{
		"*syntax.File",
		"*syntax.Comment",
		"*syntax.Stmt",
		"*syntax.Assign",
		"*syntax.Redirect",
		"*syntax.CallExpr",
		"*syntax.Subshell",
		"*syntax.Block",
		"*syntax.TryClause",
		"*syntax.IfClause",
		"*syntax.WhileClause",
		"*syntax.ForClause",
		"*syntax.RepeatClause",
		"*syntax.WordIter",
		"*syntax.CStyleLoop",
		"*syntax.BinaryCmd",
		"*syntax.FuncDecl",
		"*syntax.Word",
		"*syntax.Lit",
		"*syntax.SglQuoted",
		"*syntax.DblQuoted",
		"*syntax.BraceExp",
		"*syntax.CmdSubst",
		"*syntax.ParamExp",
		"*syntax.ArithmExp",
		"*syntax.ArithmCmd",
		"*syntax.BinaryArithm",
		"*syntax.UnaryArithm",
		"*syntax.ParenArithm",
		"*syntax.FlagsArithm",
		"*syntax.CallArithm",
		"*syntax.CaseClause",
		"*syntax.CaseItem",
		"*syntax.TestClause",
		"*syntax.BinaryTest",
		"*syntax.UnaryTest",
		"*syntax.ParenTest",
		"*syntax.DeclClause",
		"*syntax.ArrayExpr",
		"*syntax.ArrayElem",
		"*syntax.ExtGlob",
		"*syntax.ProcSubst",
		"*syntax.TimeClause",
		"*syntax.CoprocClause",
		"*syntax.LetClause",
		"*syntax.TestDecl",
	}
	seen := make(map[string]bool)
	unvisited := make(map[string]bool)
	unordered := make(map[string]bool)
	walkTest := func(p *Parser, lang LangVariant, in string) {
		comment := qt.Commentf("%s: %q", lang, in)
		f, err := p.Parse(strings.NewReader(in), "")
		qt.Assert(t, qt.IsNil(err), comment)
		// The parser never produces BraceExp nodes.
		for node := range Preorder(f) {
			if w, ok := node.(*Word); ok {
				SplitBraces(w)
			}
		}
		reachable := make(map[Node]string)
		reachableValues(reflect.ValueOf(f), "File", func(v reflect.Value, field string) {
			if v.Kind() == reflect.Pointer && v.Type().Implements(nodeType) {
				reachable[v.Interface().(Node)] = field
			}
		})

		var parents []Node
		lastChild := make(map[Node]Node)
		var lastComment uint
		Walk(f, func(node Node) bool {
			if node == nil {
				parents = parents[:len(parents)-1]
				return true
			}
			seen[fmt.Sprintf("%T", node)] = true
			delete(reachable, node)
			if len(parents) > 0 {
				parent := parents[len(parents)-1]
				anyOrder := false
				switch parent := parent.(type) {
				case *Stmt:
					// A statement's comments and redirections
					// may come before or after its command.
					anyOrder = true
				case *IfClause:
					// Comments after an "else" token are in IfClause.Last,
					// so they come after the start of IfClause.Else.
					anyOrder = node == parent.Else
				}
				if last := lastChild[parent]; !anyOrder && last != nil && node.Pos().Offset() < last.Pos().Offset() {
					unordered[fmt.Sprintf("%T", parent)] = true
				}
				lastChild[parent] = node
			}
			if c, ok := node.(*Comment); ok {
				offs := c.Pos().Offset()
				qt.Check(t, qt.IsTrue(offs >= lastComment), qt.Commentf("comment offset goes back"), comment)
				lastComment = offs
			}
			parents = append(parents, node)
			return true
		})
		for _, field := range reachable {
			unvisited[field] = true
		}
	}
	eachFileTestInput(walkTest)
	eachPrintTableInput(walkTest)
	qt.Check(t, qt.DeepEquals(slices.Sorted(maps.Keys(unvisited)), []string(nil)))
	qt.Check(t, qt.DeepEquals(slices.Sorted(maps.Keys(unordered)), []string(nil)))
	slices.Sort(wantTypes)
	qt.Check(t, qt.DeepEquals(slices.Sorted(maps.Keys(seen)), wantTypes))
}

var nodeType = reflect.TypeFor[Node]()

// eachFileTestInput calls fn with each input of the file test cases
// which a language parses without error, and a parser for that language.
func eachFileTestInput(fn func(p *Parser, lang LangVariant, in string)) {
	for lang := range langResolvedVariants.bits() {
		p := NewParser(Variant(lang), KeepComments(true))
		for _, c := range slices.Concat(fileTests, fileTestsKeepComments) {
			if _, ok := c.byLangIndex[lang.index()].(*File); !ok {
				continue
			}
			for _, in := range c.inputs {
				fn(p, lang, in)
			}
		}
	}
}

// eachPrintTableInput is like [eachFileTestInput] for the cases of [printTables].
func eachPrintTableInput(fn func(p *Parser, lang LangVariant, in string)) {
	for _, table := range printTables {
		p := NewParser(Variant(table.variant()), KeepComments(true))
		for _, c := range table.cases {
			fn(p, table.variant(), c.in)
		}
	}
}

// reachableValues calls fn with v and each value reachable from it via
// non-nil pointers and interfaces, slices, and struct fields,
// along with the name of the struct field which holds each value,
// unless field is empty, which skips building the names.
func reachableValues(v reflect.Value, field string, fn func(v reflect.Value, field string)) {
	if (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) && v.IsNil() {
		return
	}
	fn(v, field)
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		reachableValues(v.Elem(), field, fn)
	case reflect.Slice:
		for i := range v.Len() {
			elem := v.Index(i)
			if elem.Kind() == reflect.Struct {
				elem = elem.Addr() // like []Comment
			}
			reachableValues(elem, field, fn)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if field != "" {
				field = v.Type().Name() + "." + v.Type().Field(i).Name
			}
			reachableValues(v.Field(i), field, fn)
		}
	}
}

func TestWalkComments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want []string
	}{
		// Comments aligned with "else" or "fi" are attached to IfClause.Last.
		{
			"if a; then\n\tb\n# document the else\nelse\n\tc\n# document the fi\nfi\n",
			[]string{" document the else", " document the fi"},
		},
		// Comments after ";;" are attached to the previous CaseItem.Comments,
		// except those right before the next pattern and aligned with it.
		{
			"case x in\n  a) : ;; # inline\n  # standalone\nb) : ;;\nesac\n",
			[]string{" inline", " standalone"},
		},
		{
			"case i in\nx)\n\ta\n\t;;\n\t#a\n#b\n\t#c\ny) ;;\nesac\n",
			[]string{"a", "b", "c"},
		},
	}
	for _, test := range tests {
		prog, err := NewParser(KeepComments(true)).Parse(strings.NewReader(test.in), "")
		qt.Assert(t, qt.IsNil(err))
		var comments []string
		for node := range Preorder(prog) {
			if c, ok := node.(*Comment); ok {
				comments = append(comments, c.Text)
			}
		}
		qt.Check(t, qt.DeepEquals(comments, test.want), qt.Commentf("input: %q", test.in))
	}
}

func TestWalkCommentParent(t *testing.T) {
	t.Parallel()
	// TODO: comments after a node should be visited under it, not its parent.
	tests := []struct {
		in   string
		want string // type of the node which the comment is visited under
	}{
		{"# c\nfoo", "*syntax.Stmt"},
		{"foo # c", "*syntax.File"},
		{"foo\n# c", "*syntax.File"},
		{"{ foo; } # c", "*syntax.File"},
		{"a=(b # c\n)", "*syntax.ArrayExpr"},
		{"case x in\na) foo ;; # c\nesac", "*syntax.CaseClause"},
	}
	for _, test := range tests {
		prog, err := NewParser(KeepComments(true)).Parse(strings.NewReader(test.in), "")
		qt.Assert(t, qt.IsNil(err))
		var parents []Node
		got := ""
		Walk(prog, func(node Node) bool {
			if node == nil {
				parents = parents[:len(parents)-1]
				return false
			}
			if _, ok := node.(*Comment); ok {
				got = fmt.Sprintf("%T", parents[len(parents)-1])
			}
			parents = append(parents, node)
			return true
		})
		qt.Check(t, qt.Equals(got, test.want), qt.Commentf("input: %q", test.in))
		qt.Check(t, qt.HasLen(parents, 0))
	}
}

func TestPreorder(t *testing.T) {
	t.Parallel()
	in := "echo ${foo:-bar}; { baz >f; } # comment"
	prog, err := NewParser(KeepComments(true)).Parse(strings.NewReader(in), "")
	qt.Assert(t, qt.IsNil(err))
	describe := func(node Node) string {
		return fmt.Sprintf("%T@%d", node, node.Pos().Offset())
	}
	var walked []string
	Walk(prog, func(node Node) bool {
		if node != nil {
			walked = append(walked, describe(node))
		}
		return true
	})
	var collected []string
	for node := range Preorder(prog) {
		collected = append(collected, describe(node))
	}
	qt.Check(t, qt.DeepEquals(collected, walked))
	var stopped []string
	for node := range Preorder(prog) {
		stopped = append(stopped, describe(node))
		if len(stopped) == 3 {
			break
		}
	}
	qt.Check(t, qt.DeepEquals(stopped, walked[:3]))
}

type newNode struct{}

func (newNode) Pos() Pos { return Pos{} }
func (newNode) End() Pos { return Pos{} }

func TestWalkUnexpectedType(t *testing.T) {
	t.Parallel()
	qt.Check(t, qt.PanicMatches(func() {
		Walk(newNode{}, func(node Node) bool {
			return true
		})
	}, `syntax.Walk: unexpected node type syntax.newNode`))
}
