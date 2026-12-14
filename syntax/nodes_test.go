// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax

import (
	"encoding/json"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
)

// TestNilFields checks that the node fields of a pointer or interface type
// which the parser leaves nil in some test case are exactly those which
// nodes.go documents as such, as described in [Node],
// and those which typedjson/schema.json does not require.
func TestNilFields(t *testing.T) {
	t.Parallel()

	// Whether each field is nil in the tree of any test case.
	parsedNil := make(map[string]bool)
	recordNil := func(v reflect.Value, _ string) {
		if v.Kind() != reflect.Struct {
			return
		}
		for sf, fv := range v.Fields() {
			if kind := fv.Kind(); kind == reflect.Pointer || kind == reflect.Interface {
				name := v.Type().Name() + "." + sf.Name
				parsedNil[name] = parsedNil[name] || fv.IsNil()
			}
		}
	}
	eachFileTestInput(func(p *Parser, lang LangVariant, in string) {
		f, err := p.Parse(strings.NewReader(in), "")
		qt.Assert(t, qt.IsNil(err), qt.Commentf("%s: %q", lang, in))
		reachableValues(reflect.ValueOf(f), "File", recordNil)
	})

	// Whether the documentation of each field says that it can be nil.
	file, err := goparser.ParseFile(gotoken.NewFileSet(), "nodes.go", nil, goparser.ParseComments)
	qt.Assert(t, qt.IsNil(err))
	rxNil := regexp.MustCompile(`\b(if any|nil)\b`)
	docNil := make(map[string]bool)
	for node := range ast.Preorder(file) {
		spec, ok := node.(*ast.TypeSpec)
		if !ok {
			continue
		}
		typ, ok := spec.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, field := range typ.Fields.List {
			for _, name := range field.Names {
				docNil[spec.Name.Name+"."+name.Name] = rxNil.MatchString(field.Doc.Text() + field.Comment.Text())
			}
		}
	}

	// Whether the JSON schema requires each field.
	data, err := os.ReadFile("typedjson/schema.json")
	qt.Assert(t, qt.IsNil(err))
	var schema struct {
		Defs map[string]struct {
			Required []string `json:"required"`
		} `json:"$defs"`
	}
	qt.Assert(t, qt.IsNil(json.Unmarshal(data, &schema)))
	var gotRequired []string
	for typ, def := range schema.Defs {
		for _, name := range def.Required {
			if name != "Type" && typ != "Pos" {
				gotRequired = append(gotRequired, typ+"."+name)
			}
		}
	}
	slices.Sort(gotRequired)

	var wantNil, gotDocNil, wantRequired []string
	for _, name := range slices.Sorted(maps.Keys(parsedNil)) {
		if parsedNil[name] {
			wantNil = append(wantNil, name)
		} else {
			wantRequired = append(wantRequired, name)
		}
		if docNil[name] {
			gotDocNil = append(gotDocNil, name)
		}
	}
	qt.Check(t, qt.DeepEquals(gotDocNil, wantNil))
	qt.Check(t, qt.DeepEquals(gotRequired, wantRequired))
}
