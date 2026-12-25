// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package expand

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mvdan.cc/sh/v3/internal"
	"mvdan.cc/sh/v3/internal/arithm"
	"mvdan.cc/sh/v3/pattern"
	"mvdan.cc/sh/v3/syntax"
)

func nodeLit(node syntax.Node) string {
	if word, ok := node.(*syntax.Word); ok {
		return word.Lit()
	}
	return ""
}

// assocKey expands an associative array subscript into its key.
func (e *expander) assocKey(idx syntax.ArithmExpr) (string, error) {
	return e.literal(arithm.Word(idx))
}

// listIndex reports whether an index is "@" or "*", expanding a list.
func listIndex(index syntax.ArithmExpr) bool {
	switch nodeLit(index) {
	case "@", "*":
		return true
	}
	return false
}

// joinElems joins the elements of a list expansion: with the first IFS
// character for the "*" forms, and with a space otherwise.
func (e *expander) joinElems(elems []string, star bool) (string, error) {
	sep := " "
	if star {
		sep = e.ifsSep()
	}
	return joinLimited(elems, sep)
}

// joinsNull reports whether [expander.joinElems] would give an empty string.
func (e *expander) joinsNull(elems []string, star bool) bool {
	if len(elems) > 1 && (!star || e.ifs != "") {
		return false // joined by a separator
	}
	return !slices.ContainsFunc(elems, func(elem string) bool { return elem != "" })
}

// testResult is the outcome of an operator like ${x-y}; see [testParamOp].
type testResult uint8

const (
	testKeep   testResult = iota // the parameter's own value is used
	testArg                      // the operator's word is used instead
	testAssign                   // like testArg, but the word is assigned too
	testFail                     // the expansion fails with the operator's word
)

// testParamOp applies one of the operators which test whether a parameter
// is set or null, such as ${x-y}, ${x:+y}, or ${x:?y}.
func testParamOp(op syntax.ParExpOperator, set, null bool) testResult {
	switch op {
	case syntax.AlternateUnsetOrNull, syntax.DefaultUnsetOrNull,
		syntax.ErrorUnsetOrNull, syntax.AssignUnsetOrNull:
		set = !null // with a colon, null counts as unset
	}
	switch op {
	case syntax.AlternateUnset, syntax.AlternateUnsetOrNull:
		if set {
			return testArg
		}
	case syntax.DefaultUnset, syntax.DefaultUnsetOrNull:
		if !set {
			return testArg
		}
	case syntax.AssignUnset, syntax.AssignUnsetOrNull:
		if !set {
			return testAssign
		}
	case syntax.ErrorUnset, syntax.ErrorUnsetOrNull:
		if !set {
			return testFail
		}
	}
	return testKeep
}

// param describes the parameter which an expansion refers to.
type param struct {
	name  string
	index syntax.ArithmExpr // [i], or a "@" or "*" word for $@ and $*
	vr    Variable          // with any nameref followed
}

// namesExp reports whether an expansion lists names like ${!prefix*}, or
// keys like ${!name[@]}, rather than being indirect like ${!name}.
func namesExp(pe *syntax.ParamExp) bool {
	return pe.Excl && (pe.Names != 0 || listIndex(pe.Index))
}

// unsupportedParam reports whether an expansion uses syntax
// which only other language variants parse, such as zsh's.
func unsupportedParam(pe *syntax.ParamExp) bool {
	switch {
	case pe.Param == nil, len(pe.Subscripts) > 0: // ${} or ${a[1][2]}
		return true
	case pe.Flags != nil, len(pe.Modifiers) > 0: // ${(U)a} or ${a:h}
		return true
	case pe.Short && pe.Index != nil && pe.Dollar.IsValid(): // $a[1], unlike a[1] in arithmetic
		return true
	case pe.Length && (pe.Short || pe.Slice != nil || pe.Repl != nil || pe.Exp != nil): // $#a or ${#a:-b}
		return true
	case pe.Width, pe.IsSet: // ${%a} or ${+a}
		return true
	case pe.Split != syntax.OptUnset, pe.GlobSubst != syntax.OptUnset,
		pe.RcExpand != syntax.OptUnset: // ${=a}, ${~a}, or ${^a}
		return true
	}
	if pe.Exp != nil {
		switch pe.Exp.Op {
		case syntax.MatchEmpty, syntax.ArrayExclude, syntax.ArrayIntersect: // ${a:#x}, ${a:|b}, or ${a:*b}
			return true
		case syntax.OtherParamOps: // ${a@#}
			return pe.Exp.Word != nil && pe.Exp.Word.Lit() == "#"
		}
	}
	return false
}

// resolveParam finds the parameter which an expansion refers to. For an
// indirect expansion like ${!n}, that is the parameter named by the value
// of n, which may be a list like @ or a subscripted name like a[1], so
// that any operators apply to that parameter.
func (e *expander) resolveParam(pe *syntax.ParamExp) (param, error) {
	if unsupportedParam(pe) {
		return param{}, fmt.Errorf("unsupported")
	}
	p := e.lookupParam(pe, pe.Param.Value, pe.Index)
	if !pe.Excl || namesExp(pe) {
		return p, nil
	}
	if ref := e.Env.Get(pe.Param.Value); ref.Kind == NameRef {
		// ${!ref} on a nameref expands to the name it refers to.
		p.vr = Variable{Set: true, Kind: String, Str: ref.Str}
		p.index = nil
		return p, nil
	}
	str, set, err := e.varInd(p.name, p.vr, p.index, false)
	if err != nil {
		return p, err
	}
	if !set || str == "" {
		if specialParam(pe.Param.Value) {
			// Like Bash, ${!@} or ${!1} with no parameters expand to nothing.
			return param{}, nil
		}
		if !set {
			return p, internal.Fatalf("%s: invalid indirect expansion", pe.Param.Value)
		}
	}
	name, sub := str, ""
	if i := strings.IndexByte(str, '['); i > 0 && strings.HasSuffix(str, "]") {
		name, sub = str[:i], str[i+1:len(str)-1]
	}
	if !syntax.ValidName(name) && !specialParam(name) {
		return p, internal.Fatalf("%s: invalid variable name", str)
	}
	var index syntax.ArithmExpr
	switch {
	case sub == "":
	case sub == "@":
		index = indexAt
	case sub == "*":
		index = indexStar
	default:
		if _, vr := e.Env.Get(name).Resolve(e.Env); vr.Kind == Associative {
			// The key of an associative array is taken as-is.
			index = &syntax.Word{Parts: []syntax.WordPart{&syntax.SglQuoted{Value: sub}}}
			break
		}
		index, err = e.parseArithm(sub)
		if err != nil {
			return p, internal.Fatalf("%s: bad array subscript", str)
		}
	}
	return e.lookupParam(pe, name, index), nil
}

// specialParam reports whether name is a positional or special parameter,
// such as 3, @, or ?.
func specialParam(name string) bool {
	if name == "" {
		return false
	}
	if strings.Trim(name, "0123456789") == "" {
		return true
	}
	return len(name) == 1 && strings.ContainsRune("@*#?-$!", rune(name[0]))
}

// The index words which $@ and $* behave like, for [expander.lookupParam].
var (
	indexAt   = &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: "@"}}}
	indexStar = &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: "*"}}}
)

// lookupParam implements [expander.resolveParam] for a parameter name.
func (e *expander) lookupParam(pe *syntax.ParamExp, name string, index syntax.ArithmExpr) param {
	p := param{name: name, index: index}
	switch name {
	case "":
		return p
	case "@":
		p.index = indexAt
	case "*":
		p.index = indexStar
	case "LINENO":
		// This is the only parameter expansion that the environment
		// interface cannot satisfy.
		line := uint64(pe.Pos().Line())
		p.vr = Variable{Set: true, Kind: String, Str: strconv.FormatUint(line, 10)}
	}
	if p.vr.Kind == Unknown {
		p.vr = e.Env.Get(name)
	}
	if n, v := p.vr.Resolve(e.Env); n != "" {
		p.name, p.vr = n, v
	}
	return p
}

// UnsetParameterError is returned when a parameter expansion encounters an
// unset variable with [Config.NoUnset], or when ${name:?message} fails.
type UnsetParameterError struct {
	Node    *syntax.ParamExp
	Message string
}

func (u UnsetParameterError) Error() string {
	return fmt.Sprintf("%s: %s", u.Node.Param.Value, u.Message)
}

func overridingUnset(pe *syntax.ParamExp) bool {
	if pe.Exp == nil {
		return false
	}
	switch pe.Exp.Op {
	case syntax.AlternateUnset, syntax.AlternateUnsetOrNull,
		syntax.DefaultUnset, syntax.DefaultUnsetOrNull,
		syntax.ErrorUnset, syntax.ErrorUnsetOrNull,
		syntax.AssignUnset, syntax.AssignUnsetOrNull:
		return true
	}
	return false
}

// operandWord reports whether an expansion like ${x-word} or ${x:+word}
// results in the operator's word rather than the parameter's value,
// returning the word, which may be nil. A list like ${a[@]} is tested as a
// whole: it is set when it has any elements, and null when they join into
// an empty string. An element like ${a[i]} is replaced in p by its value,
// so that its subscript is not evaluated again.
func (e *expander) operandWord(pe *syntax.ParamExp, p *param) (*syntax.Word, bool, error) {
	if pe.Exp == nil || namesExp(pe) {
		return nil, false, nil
	}
	switch pe.Exp.Op {
	case syntax.AlternateUnset, syntax.AlternateUnsetOrNull,
		syntax.DefaultUnset, syntax.DefaultUnsetOrNull:
	default:
		return nil, false, nil
	}
	var set, null bool
	if elems, ok, err := e.listElems(pe, *p); err != nil {
		return nil, false, err
	} else if ok {
		set, null = len(elems) > 0, e.joinsNull(elems, star(pe, *p))
	} else {
		str, isSet, err := e.varInd(p.name, p.vr, p.index, false)
		if err != nil {
			return nil, false, err
		}
		set, null = isSet, str == ""
		p.vr, p.index = Variable{Set: isSet, Kind: String, Str: str}, nil
	}
	if testParamOp(pe.Exp.Op, set, null) != testArg {
		return nil, false, nil
	}
	return pe.Exp.Word, true, nil
}

// paramExp expands a parameter expansion, where quoted reports whether it is
// within double quotes or a here-document.
func (e *expander) paramExp(pe *syntax.ParamExp, quoted bool) (string, error) {
	p, err := e.resolveParam(pe)
	if err != nil {
		return "", err
	}
	elems, _, err := e.paramElems(pe, p, quoted, true)
	if err != nil {
		return "", err
	}
	return elems[0], nil
}

// star reports whether a list expansion is one of the "*" forms like ${*},
// ${arr[*]}, or ${!prefix*}, which join their elements with the first IFS
// character rather than a space, and do so when quoted.
func star(pe *syntax.ParamExp, p param) bool {
	return nodeLit(p.index) == "*" || pe.Names == syntax.NamesPrefix
}

// paramElems expands a resolved parameter into the elements of a list like
// $@, ${foo[@]#x}, or ${!foo[@]}, which may be none, reporting isList.
// Any other expansion, or a list with join set, results in a single element.
func (e *expander) paramElems(pe *syntax.ParamExp, p param, quoted, join bool) (elems []string, isList bool, err error) {
	name, index, vr := p.name, p.index, p.vr
	one := func(s string, err error) ([]string, bool, error) { return []string{s}, false, err }
	if namesExp(pe) {
		elems = e.expNames(pe, vr)
		if join {
			return one(e.joinElems(elems, star(pe, p)))
		}
		return elems, true, nil
	}

	var str string
	var set, unbound bool
	elems, isList, err = e.listElems(pe, p)
	if err != nil {
		return nil, false, err
	}
	if isList {
		// Like Bash, a list is set when it has any elements,
		// so that ${a[@]-x} works on an empty array.
		set = len(elems) > 0
		unbound = pe.Length && !vr.IsSet() // only ${#a[@]}
	} else {
		str, set, err = e.varInd(name, vr, index, pe.Length)
		if err != nil {
			return nil, false, err
		}
		// Like Bash, an unset element is unbound too,
		// except for ${#a[i]} and arithmetic like $((a[i])).
		arithElem := pe.Short && pe.Index != nil
		unbound = !vr.IsSet() || (!set && !pe.Length && !arithElem)
		elems = []string{str}
	}
	if e.NoUnset && unbound && !overridingUnset(pe) {
		return nil, false, UnsetParameterError{Node: pe, Message: "unbound variable"}
	}

	switch {
	case pe.Length:
		n := len(elems)
		if !listIndex(index) {
			n = utf8.RuneCountInString(str)
		}
		return one(strconv.Itoa(n), nil)
	case pe.Slice != nil && !isList && vr.IsSet(): // lists are already sliced
		// The offset and length are in characters, and like in Bash,
		// are not evaluated for an unset variable.
		rs := []rune(str)
		if pe.Slice.Offset != nil {
			n, err := e.arithmExp(pe.Slice.Offset)
			if err != nil {
				return nil, false, err
			}
			rs = rs[slicePos(n, len(rs)):]
		}
		if pe.Slice.Length != nil {
			n, err := e.arithmExp(pe.Slice.Length)
			if err != nil {
				return nil, false, err
			}
			rs = rs[:slicePos(n, len(rs))]
		}
		return one(string(rs), nil)
	case overridingUnset(pe):
		// A list is tested as a whole, like in [expander.operandWord].
		result := testParamOp(pe.Exp.Op, set, e.joinsNull(elems, star(pe, p)))
		if result == testKeep {
			break
		}
		// Like in Bash, a quoted word follows the rules of double quotes,
		// so that only a backslash before a special character is removed.
		ql := quoteNone
		if quoted {
			ql = quoteDoubleOperand
		}
		arg, err := e.wordString(pe.Exp.Word, ql, false)
		if err != nil {
			return nil, false, err
		}
		switch result {
		case testFail:
			return nil, false, UnsetParameterError{Node: pe, Message: arg}
		case testAssign:
			err = e.assignElem(name, vr, index, arg)
		}
		return one(arg, err)
	case pe.Exp != nil && pe.Exp.Op == syntax.OtherParamOps:
		op := pe.Exp.Word.Lit()
		if !isList {
			return one(e.paramOp(op, p, str, set))
		}
		// Unquoted, any words are joined with spaces before splitting on IFS.
		elems, err = e.listParamOp(op, p, elems, join || (!quoted && e.ifs != ""))
	case set: // like in Bash, an unset parameter does not expand any operand
		elems, err = e.perElemOps(pe, elems)
	}
	if err != nil {
		return nil, false, err
	}
	if isList && join {
		// Only join the elements when the result uses them as a whole,
		// as they may be too large.
		return one(e.joinElems(elems, star(pe, p)))
	}
	return elems, isList, nil
}

// expNames returns the variable names listed by an expansion like
// ${!prefix*}, or the keys listed by one like ${!name[@]}; see [namesExp].
func (e *expander) expNames(pe *syntax.ParamExp, vr Variable) []string {
	switch {
	case pe.Names != 0:
		return e.namesByPrefix(pe.Param.Value)
	case vr.Kind == Indexed:
		return vr.indexedKeys()
	case vr.Kind == Associative:
		return vr.assocKeys()
	case vr.IsSet():
		return []string{"0"}
	}
	return nil
}

// The helpers below never modify elems in place, as it may alias a
// variable's list of elements.

// perElemOps applies pattern removal, replacement, or case conversion to
// each element, if there is any such operator.
func (e *expander) perElemOps(pe *syntax.ParamExp, elems []string) ([]string, error) {
	switch {
	case pe.Repl != nil:
		return e.replaceElems(pe.Repl, elems)
	case pe.Exp != nil:
		arg, err := e.pattern(pe.Exp.Word)
		if err != nil {
			return nil, err
		}
		switch op := pe.Exp.Op; op {
		case syntax.RemSmallPrefix, syntax.RemLargePrefix,
			syntax.RemSmallSuffix, syntax.RemLargeSuffix:
			return e.removePatternElems(op, arg, elems), nil
		case syntax.UpperFirst, syntax.UpperAll,
			syntax.LowerFirst, syntax.LowerAll:
			return e.caseConvElems(op, arg, elems)
		}
	}
	return elems, nil
}

// paramOp applies a ${var@op} operator to str, the single value of p,
// where set reports whether the value is set.
func (e *expander) paramOp(op string, p param, str string, set bool) (string, error) {
	switch op {
	case "Q", "K", "k": // [expander.listParamOp] lists the keys of arrays
		if !set {
			return "", nil // like Bash, an unset value is not quoted
		}
		return syntax.Quote(str, syntax.LangBash)
	case "E":
		return e.ansiCQuoted(str), nil
	case "P":
		// TODO: implement prompt expansion (\u, \h, \w, etc.).
		return str, nil
	case "U":
		return strings.ToUpper(str), nil
	case "u":
		rs := []rune(str)
		if len(rs) > 0 {
			rs[0] = unicode.ToUpper(rs[0])
		}
		return string(rs), nil
	case "L":
		return strings.ToLower(str), nil
	case "a", "A":
		if specialParam(p.name) {
			// Like Bash; these have no attributes.
			return "", nil
		}
		flags := p.vr.Flags()
		if op == "a" {
			return flags, nil
		}
		// A declare command which recreates the variable.
		quoted, err := syntax.Quote(str, syntax.LangBash)
		if err != nil {
			return "", err
		}
		switch {
		case !set && flags == "":
			return "", nil
		case !set:
			return fmt.Sprintf("declare -%s %s", flags, p.name), nil
		case flags == "":
			return fmt.Sprintf("%s=%s", p.name, quoted), nil
		default:
			return fmt.Sprintf("declare -%s %s=%s", flags, p.name, quoted), nil
		}
	}
	panic(fmt.Sprintf("unexpected @%s param expansion", op))
}

// listParamOp applies a ${var@op} operator to a list like ${a[@]} or $@,
// returning its words. @A gives a set or declare command, as one word with
// join; unlike Bash, its words are not split on IFS.
func (e *expander) listParamOp(op string, p param, elems []string, join bool) ([]string, error) {
	positional := specialParam(p.name)
	array := p.vr.Kind == Indexed || p.vr.Kind == Associative
	var words []string
	switch {
	case op == "A" && positional:
		if len(elems) == 0 {
			return nil, nil
		}
		quoted, err := quoteElems(elems)
		if err != nil {
			return nil, err
		}
		words = append([]string{"set", "--"}, quoted...)
	case !p.vr.IsSet() && !positional && (op == "a" || (op == "A" && !array)):
		// An unset variable has no elements, but can have attributes.
		str, err := e.paramOp(op, p, "", false)
		if str == "" {
			return nil, err
		}
		return []string{str}, nil
	case op == "A":
		words = []string{"declare", "-" + p.vr.Flags(), p.name}
		if p.vr.IsSet() {
			list, err := arrayAssign(p.vr)
			if err != nil {
				return nil, err
			}
			words[2] += "=" + list
		}
	case op == "k" && !positional:
		return arrayPairs(p.vr), nil
	case op == "K" && !positional:
		// One word with the keys and quoted values.
		pairs, err := quoteElems(arrayPairs(p.vr))
		if err != nil || len(pairs) == 0 {
			return pairs, err
		}
		words, join = pairs, true
	default:
		return mapElems(elems, func(elem string) (string, error) {
			return e.paramOp(op, p, elem, true)
		})
	}
	if join {
		joined, err := joinLimited(words, " ")
		return []string{joined}, err
	}
	return words, nil
}

// arrayPairs returns the keys and values of an array, interleaved.
func arrayPairs(vr Variable) []string {
	var keys, vals []string
	if vr.Kind == Associative {
		keys, vals = vr.assocKeys(), vr.assocVals()
	} else {
		keys, vals = vr.indexedKeys(), vr.List
	}
	pairs := make([]string, 0, 2*len(keys))
	for i, key := range keys {
		pairs = append(pairs, key, vals[i])
	}
	return pairs
}

// arrayAssign returns a list like ([0]=x [1]=y) which recreates an array.
func arrayAssign(vr Variable) (string, error) {
	quoted, err := quoteElems(arrayPairs(vr))
	if err != nil {
		return "", err
	}
	elems := make([]string, 0, len(quoted)/2)
	for i := 0; i < len(quoted); i += 2 {
		elems = append(elems, "["+quoted[i]+"]="+quoted[i+1])
	}
	joined, err := joinLimited(elems, " ")
	return "(" + joined + ")", err
}

// quoteElems quotes each element as a single Bash word.
func quoteElems(elems []string) ([]string, error) {
	return mapElems(elems, func(elem string) (string, error) {
		return syntax.Quote(elem, syntax.LangBash)
	})
}

// replaceElems applies a ${var/pattern/repl} replacement to each element.
func (e *expander) replaceElems(repl *syntax.Replace, elems []string) ([]string, error) {
	if repl.Orig == nil {
		return elems, nil // nothing to replace
	}
	field, err := e.wordField(repl.Orig.Parts, quoteNone, false)
	if err != nil {
		return nil, err
	}
	// Only a single replacement may be anchored; with //, Bash treats
	// a leading '#' or '%' as part of the pattern.
	var anchor byte
	if !repl.All {
		anchor = cutAnchor(field)
	}
	orig, err := e.patternField(field)
	if err != nil {
		return nil, err
	}
	if orig == "" && anchor == 0 {
		return elems, nil // nothing to replace
	}
	with, err := e.literal(repl.With)
	if err != nil {
		return nil, err
	}
	rx := compilePattern(orig, 0, anchor)
	if rx == nil {
		return elems, nil
	}
	// Stop replacing once the replacements alone would not fit,
	// before mapElems checks the results in total.
	left := internal.MaxExpandSize
	return mapElems(elems, func(elem string) (string, error) {
		if !repl.All {
			if loc := rx.FindStringIndex(elem); loc != nil {
				elem = elem[:loc[0]] + with + elem[loc[1]:]
			}
			return elem, nil
		}
		elem = rx.ReplaceAllStringFunc(elem, func(string) string {
			if len(with) > left {
				left = -1 // stop for good
				return ""
			}
			left -= len(with)
			return with
		})
		if left < 0 {
			return "", errTooLarge
		}
		return elem, nil
	})
}

// cutAnchor removes and returns the first byte of an expanded pattern
// if it is an unquoted '#' or '%', as in ${var/#pattern/string}.
func cutAnchor(field []fieldPart) byte {
	for i, part := range field {
		if part.val == "" {
			continue
		}
		if b := part.val[0]; !part.quoted && (b == '#' || b == '%') {
			field[i].val = part.val[1:]
			return b
		}
		break
	}
	return 0
}

// removePatternElems applies a pattern removal operator to each element.
// Unlike [mapElems], it needs no size limit, as each result is a substring.
func (e *expander) removePatternElems(op syntax.ParExpOperator, arg string, elems []string) []string {
	var mode pattern.Mode
	if op == syntax.RemSmallPrefix || op == syntax.RemSmallSuffix {
		mode = pattern.Shortest
	}
	anchor := byte('#')
	if op == syntax.RemSmallSuffix || op == syntax.RemLargeSuffix {
		anchor = '%'
	}
	rx := compilePattern(arg, mode, anchor)
	if rx == nil {
		return elems
	}
	out := slices.Clone(elems)
	for i, elem := range elems {
		if loc := rx.FindStringSubmatchIndex(elem); loc != nil {
			// remove the original pattern (the submatch)
			out[i] = elem[:loc[2]] + elem[loc[3]:]
		}
	}
	return out
}

// mapElems applies fn to each element, failing once the results would
// exceed [internal.MaxExpandSize] in total, as the elements may all share
// one large string which fn copies.
func mapElems(elems []string, fn func(string) (string, error)) ([]string, error) {
	out := make([]string, len(elems))
	size := 0
	for i, elem := range elems {
		s, err := fn(elem)
		if err != nil {
			return nil, err
		}
		if size += len(s); size > internal.MaxExpandSize {
			return nil, errTooLarge
		}
		out[i] = s
	}
	return out, nil
}

// caseConvElems applies a case conversion operator to each element.
func (e *expander) caseConvElems(op syntax.ParExpOperator, arg string, elems []string) ([]string, error) {
	caseFunc := unicode.ToLower
	if op == syntax.UpperFirst || op == syntax.UpperAll {
		caseFunc = unicode.ToUpper
	}
	all := op == syntax.UpperAll || op == syntax.LowerAll

	// empty string means '?'; nothing to do there
	rx := compilePattern(arg, 0, 0)
	if rx == nil {
		return elems, nil
	}
	return mapElems(elems, func(elem string) (string, error) {
		rs := []rune(elem)
		for ri, r := range rs {
			if rx.MatchString(string(r)) {
				rs[ri] = caseFunc(r)
			}
			if !all {
				break // only the first character is considered
			}
		}
		return string(rs), nil
	})
}

// varInd expands an indexed variable expansion like ${a[i]}, also reporting
// whether the resulting element is set, which may be false for missing array
// elements such as the holes in a sparse array. length is set for the length
// of an element like ${#a[i]}.
func (e *expander) varInd(name string, vr Variable, idx syntax.ArithmExpr, length bool) (string, bool, error) {
	if idx == nil {
		switch vr.Kind {
		case Indexed:
			// A bare $a is the element at index zero, which may be unset.
			str, ok := vr.indexedVal(0)
			return str, ok, nil
		case Associative:
			str, ok := vr.Map["0"]
			return str, ok, nil
		}
		return vr.String(), vr.IsSet(), nil
	}
	switch vr.Kind {
	case String:
		if listIndex(idx) {
			return vr.Str, vr.IsSet(), nil
		}
		n, err := e.subscript(idx)
		if err != nil {
			return "", false, err
		}
		if n == 0 {
			return vr.Str, vr.IsSet(), nil
		}
	case Indexed:
		if listIndex(idx) {
			return strings.Join(vr.List, " "), vr.IsSet(), nil
		}
		i, err := e.subscript(idx)
		if err != nil {
			return "", false, err
		}
		i, ok := internal.IndexedAbs(vr.List, vr.Indexes, i)
		if !ok {
			// Like Bash, an element before the start of the array is unset,
			// and its length is an error which abandons the current commands.
			// Bash also prints a bad subscript error for the former.
			if length {
				return "", false, internal.Fatalf("%s: bad array subscript", name)
			}
			return "", false, nil
		}
		if str, ok := vr.indexedVal(i); ok {
			return str, true, nil
		}
	case Associative:
		val, err := e.assocKey(idx)
		if err != nil {
			return "", false, err
		}
		str, ok := vr.Map[val]
		return str, ok, nil
	}
	return "", false, nil
}

// assignElem assigns a variable via an expansion like ${a=val} or
// ${a[i]=val}, setting a single element when the variable is an array or is
// indexed, like Bash. ${a[i]=val} on a whole scalar converts it to an array.
func (e *expander) assignElem(name string, vr Variable, idx syntax.ArithmExpr, val string) error {
	if specialParam(name) {
		return internal.Fatalf("$%s: cannot assign in this way", name)
	}
	wenv, ok := e.Env.(WriteEnviron)
	if !ok {
		return fmt.Errorf("environment is read-only")
	}
	if listIndex(idx) && vr.Kind != Associative { // which has "@" and "*" as keys
		return internal.Fatalf("%s[%s]: bad array subscript", name, nodeLit(idx))
	}
	if idx == nil && vr.Kind != Indexed && vr.Kind != Associative {
		// A plain scalar assignment like ${x=val}.
		if err := wenv.Set(name, Variable{Set: true, Exported: vr.Exported, Kind: String, Str: val}); err != nil {
			return err
		}
		if name == "IFS" {
			// Assignments like ${IFS=:} affect the rest of the expansion.
			e.updateIFS()
		}
		return nil
	}
	switch vr.Kind {
	case Associative:
		key := "0"
		if idx != nil {
			var err error
			if key, err = e.assocKey(idx); err != nil {
				return err
			}
		}
		vr.Map = maps.Clone(vr.Map)
		if vr.Map == nil {
			vr.Map = make(map[string]string, 1)
		}
		vr.Map[key] = val
	default: // assign a single indexed element
		i := 0
		if idx != nil {
			var err error
			if i, err = e.subscript(idx); err != nil {
				return err
			}
			var ok bool
			if i, ok = internal.IndexedAbs(vr.List, vr.Indexes, i); !ok {
				return fmt.Errorf("negative array index")
			}
		}
		list, indexes := slices.Clone(vr.List), slices.Clone(vr.Indexes)
		if vr.Kind == String && vr.IsSet() {
			list, indexes = []string{vr.Str}, nil
		}
		list, indexes = internal.SetIndexedElem(list, indexes, i, val)
		vr.Kind, vr.Str, vr.List, vr.Indexes = Indexed, "", list, indexes
	}
	vr.Set = true
	return wenv.Set(name, vr)
}

func (e *expander) namesByPrefix(prefix string) []string {
	// Later occurrences of a name take priority, as documented by [Environ.Each].
	// Like Bash, only list variables with a value, and do not let a local
	// variable without a value hide an outer variable.
	names := make(map[string]bool)
	for name, vr := range e.Env.Each {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if vr.IsSet() {
			names[name] = true
		} else if !vr.Local {
			delete(names, name)
		}
	}
	return slices.Sorted(maps.Keys(names))
}
