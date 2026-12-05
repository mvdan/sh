// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package syntax_test

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/go-quicktest/qt"

	"mvdan.cc/sh/v3/syntax"
)

func TestOperatorJSON(t *testing.T) {
	t.Parallel()
	for _, typ := range []reflect.Type{
		reflect.TypeFor[syntax.RedirOperator](),
		reflect.TypeFor[syntax.ProcOperator](),
		reflect.TypeFor[syntax.GlobOperator](),
		reflect.TypeFor[syntax.BinCmdOperator](),
		reflect.TypeFor[syntax.CaseOperator](),
		reflect.TypeFor[syntax.ParNamesOperator](),
		reflect.TypeFor[syntax.ParExpOperator](),
		reflect.TypeFor[syntax.UnAritOperator](),
		reflect.TypeFor[syntax.BinAritOperator](),
		reflect.TypeFor[syntax.UnTestOperator](),
		reflect.TypeFor[syntax.BinTestOperator](),
	} {
		t.Run(typ.Name(), func(t *testing.T) {
			t.Parallel()
			// Try every token until the stringer runs out of names,
			// keeping the zero value and those valid for this type.
			count := 0
			for i := uint64(0); ; i++ {
				op := reflect.New(typ).Elem()
				op.SetUint(i)
				str := fmt.Sprint(op)
				if strings.HasPrefix(str, "token(") {
					break
				}
				if i == 0 {
					// The zero value means no operator, as in [syntax.ParamExp.Names].
					str = ""
				} else {
					dst := reflect.New(typ).Interface().(encoding.TextUnmarshaler)
					if err := dst.UnmarshalText([]byte(str)); err != nil {
						continue
					}
				}
				count++
				data, err := json.Marshal(op.Interface())
				qt.Assert(t, qt.IsNil(err))
				var enc any
				qt.Assert(t, qt.IsNil(json.Unmarshal(data, &enc)))
				// Operators encode as numbers, which they do not decode from.
				qt.Assert(t, qt.Equals(enc, any(float64(i))), qt.Commentf("%q", str))
				got := reflect.New(typ)
				err = json.Unmarshal(data, got.Interface())
				qt.Assert(t, qt.IsNotNil(err), qt.Commentf("%q", str))
			}
			qt.Assert(t, qt.IsTrue(count > 1))
		})
	}
}
