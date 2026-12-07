// Copyright (c) 2026, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package internal

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/pattern"
)

// ExtendedPatternMatcher returns a [regexp.Regexp.MatchString]-like function
// to support !(pattern-list) extended patterns where possible.
// It can be used instead of [pattern.Regexp] for narrow use cases.
func ExtendedPatternMatcher(pat string, mode pattern.Mode) (func(string) bool, error) {
	if mode&pattern.ExtendedOperators != 0 && mode&pattern.EntireString == 0 {
		// In the future we could try to support !(pattern) without matching
		// the entire input, ensuring we add enough test cases.
		panic("ExtendedOperators is only supported with EntireString")
	}

	if len(pat) > MaxPatternSize {
		return nil, ErrPatternTooLarge
	}
	// Extended pattern matching operators are always on outside of pathname expansion.
	expr, err := pattern.Regexp(pat, mode)
	if err != nil {
		// Handle !(pattern-list) negation: when Regexp returns NegExtglobError,
		// match the inner pattern and negate the result.
		negErr, ok := errors.AsType[*pattern.NegExtGlobError](err)
		if !ok {
			return nil, err
		}
		return extNegatedMatcher(pat, mode, negErr.Groups)
	}
	// Compiling can still fail, such as when nesting too deeply.
	rx, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	return rx.MatchString, nil
}

// extNegatedMatcher handles !(pattern-list) extglob negation.
// Only a single !(...) group with fixed-string prefix and suffix is supported.
func extNegatedMatcher(pat string, mode pattern.Mode, groups []pattern.NegExtGlobGroup) (func(string) bool, error) {
	if len(groups) != 1 {
		return nil, fmt.Errorf("multiple extglob !(...) groups are not supported yet")
	}
	g := groups[0]
	prefix := pat[:g.Start]
	suffix := pat[g.End:]

	// Capture the part of the name between the prefix and suffix.
	rxPrefix, err := fixedRegexp(prefix, mode)
	if err != nil {
		return nil, err
	}
	rxSuffix, err := fixedRegexp(suffix, mode)
	if err != nil {
		return nil, err
	}
	outer, err := regexp.Compile(`(?s)^(?:` + rxPrefix + `)(.*)(?:` + rxSuffix + `)$`)
	if err != nil {
		return nil, err
	}

	// Use @(inner) to compile the pattern list, then negate the match.
	inner := pat[g.Start+len("!(") : g.End-len(")")]
	expr, err := pattern.Regexp("@("+inner+")", mode)
	if err != nil {
		return nil, err
	}
	rx, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	// Like in Bash, a leading negation does not match a leading dot.
	skipDot := prefix == "" && mode&pattern.Filenames != 0 && mode&pattern.GlobLeadingDot == 0

	return func(name string) bool {
		if skipDot && strings.HasPrefix(name, ".") {
			return false
		}
		m := outer.FindStringSubmatch(name)
		return m != nil && !rx.MatchString(m[1])
	}, nil
}

var errNotFixed = errors.New("extglob !(...) is only supported with a fixed prefix and suffix")

// fixedRegexp is like [pattern.Regexp] with only the case sensitivity of mode,
// failing if pat has any wildcards or extended operator groups.
func fixedRegexp(pat string, mode pattern.Mode) (string, error) {
	mode &= pattern.NoGlobCase
	if pattern.HasMeta(pat, 0) {
		return "", errNotFixed
	}
	expr, err := pattern.Regexp(pat, mode)
	if err != nil {
		return "", err
	}
	// Only a closed group changes the expression; an unclosed one is literal.
	if extExpr, err := pattern.Regexp(pat, mode|pattern.ExtendedOperators); err != nil || extExpr != expr {
		return "", errNotFixed
	}
	return expr, nil
}
