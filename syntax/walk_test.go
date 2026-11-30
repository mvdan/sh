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

func TestWalk(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{
		"*syntax.File":         false,
		"*syntax.Comment":      false,
		"*syntax.Stmt":         false,
		"*syntax.Assign":       false,
		"*syntax.Redirect":     false,
		"*syntax.CallExpr":     false,
		"*syntax.Subshell":     false,
		"*syntax.Block":        false,
		"*syntax.IfClause":     false,
		"*syntax.WhileClause":  false,
		"*syntax.ForClause":    false,
		"*syntax.WordIter":     false,
		"*syntax.CStyleLoop":   false,
		"*syntax.BinaryCmd":    false,
		"*syntax.FuncDecl":     false,
		"*syntax.Word":         false,
		"*syntax.Lit":          false,
		"*syntax.SglQuoted":    false,
		"*syntax.DblQuoted":    false,
		"*syntax.BraceExp":     false,
		"*syntax.CmdSubst":     false,
		"*syntax.ParamExp":     false,
		"*syntax.ArithmExp":    false,
		"*syntax.ArithmCmd":    false,
		"*syntax.BinaryArithm": false,
		"*syntax.UnaryArithm":  false,
		"*syntax.ParenArithm":  false,
		"*syntax.CaseClause":   false,
		"*syntax.CaseItem":     false,
		"*syntax.TestClause":   false,
		"*syntax.BinaryTest":   false,
		"*syntax.UnaryTest":    false,
		"*syntax.ParenTest":    false,
		"*syntax.DeclClause":   false,
		"*syntax.ArrayExpr":    false,
		"*syntax.ArrayElem":    false,
		"*syntax.ExtGlob":      false,
		"*syntax.ProcSubst":    false,
		"*syntax.TimeClause":   false,
		"*syntax.CoprocClause": false,
		"*syntax.LetClause":    false,
	}
	parser := NewParser(KeepComments(true))
	var allStrs []string
	for _, c := range fileTests {
		allStrs = append(allStrs, c.inputs[0])
	}
	for _, c := range printTests {
		allStrs = append(allStrs, c.in)
	}
	countRan := 0
	for _, in := range allStrs {
		t.Run("", func(t *testing.T) {
			t.Logf("input: %s", in)
			countRan++
			prog, err := parser.Parse(strings.NewReader(in), "")
			if err != nil {
				// good enough for now, as the bash parser
				// ignoring errors covers what we need.
				return
			}
			lastOffs := uint(0)
			Walk(prog, func(node Node) bool {
				if node == nil {
					return false
				}
				tstr := reflect.TypeOf(node).String()
				if _, ok := seen[tstr]; !ok {
					t.Errorf("unexpected type: %s", tstr)
				} else {
					seen[tstr] = true
				}
				switch node := node.(type) {
				case *Word:
					// The parser never produces BraceExp nodes.
					SplitBraces(node)
					return true
				case *Lit:
					return false
				case *Comment:
				default:
					return true
				}
				offs := node.Pos().Offset()
				if offs >= lastOffs {
					lastOffs = offs
				} else {
					t.Errorf("comment offset goes back")
				}
				return true
			})
		})
	}
	// If we're running a subset of the tests,
	// we can't expect to have seen all node types.
	if countRan == len(allStrs) {
		for tstr, tseen := range seen {
			if !tseen {
				t.Errorf("type not seen: %s", tstr)
			}
		}
	}
}

// TestWalkFileTests checks that Walk visits every node which is reachable
// from a parsed file via reflection, and each node's children in source order.
func TestWalkFileTests(t *testing.T) {
	t.Parallel()
	unvisited := make(map[string]bool)
	unordered := make(map[string]bool)
	for lang := range langResolvedVariants.bits() {
		p := NewParser(Variant(lang), KeepComments(true))
		for _, c := range slices.Concat(fileTests, fileTestsNoPrint, fileTestsKeepComments) {
			if _, ok := c.byLangIndex[lang.index()].(*File); !ok {
				continue
			}
			for _, in := range c.inputs {
				f, err := p.Parse(strings.NewReader(in), "")
				qt.Assert(t, qt.IsNil(err), qt.Commentf("%s: %q", lang, in))
				reachable := make(map[Node]string)
				reachableNodes(reflect.ValueOf(f), "File", reachable)

				var parents []Node
				lastChild := make(map[Node]Node)
				Walk(f, func(node Node) bool {
					if node == nil {
						parents = parents[:len(parents)-1]
						return true
					}
					delete(reachable, node)
					if len(parents) > 0 {
						parent := parents[len(parents)-1]
						// A statement's comments and redirections
						// may come before or after its command.
						_, isStmt := parent.(*Stmt)
						if last := lastChild[parent]; !isStmt && last != nil && node.Pos().Offset() < last.Pos().Offset() {
							unordered[fmt.Sprintf("%T", parent)] = true
						}
						lastChild[parent] = node
					}
					parents = append(parents, node)
					return true
				})
				for _, field := range reachable {
					unvisited[field] = true
				}
			}
		}
	}
	// These should be empty.
	qt.Check(t, qt.DeepEquals(slices.Sorted(maps.Keys(unvisited)), []string{"DeclClause.Variant", "ParamExp.Modifiers"}))
	qt.Check(t, qt.DeepEquals(slices.Sorted(maps.Keys(unordered)), []string{"*syntax.Assign"}))
}

var nodeType = reflect.TypeFor[Node]()

// reachableNodes adds the nodes reachable from v to nodes,
// recording the struct field which holds each of them.
func reachableNodes(v reflect.Value, field string, nodes map[Node]string) {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return
		}
		if v.Kind() == reflect.Pointer && v.Type().Implements(nodeType) {
			nodes[v.Interface().(Node)] = field
		}
		reachableNodes(v.Elem(), field, nodes)
	case reflect.Slice:
		for i := range v.Len() {
			elem := v.Index(i)
			if elem.Kind() == reflect.Struct {
				elem = elem.Addr() // like []Comment
			}
			reachableNodes(elem, field, nodes)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			name := v.Type().Name() + "." + v.Type().Field(i).Name
			reachableNodes(v.Field(i), name, nodes)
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
		if err != nil {
			t.Fatal(err)
		}
		var comments []string
		for node := range Preorder(prog) {
			if c, ok := node.(*Comment); ok {
				comments = append(comments, c.Text)
			}
		}
		if !slices.Equal(comments, test.want) {
			t.Errorf("walked comments %q in %q, want %q", comments, test.in, test.want)
		}
	}
}

func TestPreorder(t *testing.T) {
	t.Parallel()
	in := "echo ${foo:-bar}; { baz >f; } # comment"
	prog, err := NewParser(KeepComments(true)).Parse(strings.NewReader(in), "")
	if err != nil {
		t.Fatal(err)
	}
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
	if !slices.Equal(collected, walked) {
		t.Errorf("Preorder visited %q, Walk visited %q in preorder", collected, walked)
	}
	var stopped []string
	for node := range Preorder(prog) {
		stopped = append(stopped, describe(node))
		if len(stopped) == 3 {
			break
		}
	}
	if !slices.Equal(stopped, walked[:3]) {
		t.Errorf("stopping early visited %q, want %q", stopped, walked[:3])
	}
}

type newNode struct{}

func (newNode) Pos() Pos { return Pos{} }
func (newNode) End() Pos { return Pos{} }

func TestWalkUnexpectedType(t *testing.T) {
	t.Parallel()
	defer func() {
		if r := recover(); r == nil {
			t.Errorf("did not panic")
		}
	}()
	Walk(newNode{}, func(node Node) bool {
		return true
	})
}
