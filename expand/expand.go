// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package expand

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"os/user"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"mvdan.cc/sh/v3/internal"
	"mvdan.cc/sh/v3/pattern"
	"mvdan.cc/sh/v3/syntax"
)

// A Config specifies details about how shell expansion should be performed. The
// zero value is a valid configuration.
//
// Expanding never modifies a Config, so it can be reused and shared by
// concurrent calls, as long as fields like Env are safe for concurrent use.
type Config struct {
	// Env is used to get and set environment variables when performing
	// shell expansions. Some special parameters are also expanded via this
	// interface, such as:
	//
	//   * "#", "@", "*", "0"-"9" for the shell's parameters
	//   * "?", "$", "PPID" for the shell's status and process
	//   * "HOME foo" to retrieve user foo's home directory (if unset,
	//     os/user.Lookup will be used)
	//
	// If nil, there are no environment variables set. Use
	// ListEnviron(os.Environ()...) to use the system's environment
	// variables. Expansions which assign, like ${x:=y}, require
	// a [WriteEnviron].
	Env Environ

	// CmdSubst expands a command substitution node, writing its standard
	// output to the provided [io.Writer]. Writes fail once the output
	// is too large, failing the expansion too.
	//
	// If nil, encountering a command substitution will result in an
	// UnexpectedCommandError.
	CmdSubst func(io.Writer, *syntax.CmdSubst) error

	// ProcSubst expands a process substitution node.
	//
	// If nil, encountering a process substitution will result in an error.
	ProcSubst func(*syntax.ProcSubst) (string, error)

	// ReadDir is the older form of [ReadDir2], before io/fs.
	//
	// Deprecated: use ReadDir2 instead.
	ReadDir func(string) ([]fs.FileInfo, error)

	// ReadDir2 is used for file path globbing.
	// If nil, and [ReadDir] is nil as well, globbing is disabled.
	// Use [os.ReadDir] to use the filesystem directly.
	ReadDir2 func(string) ([]fs.DirEntry, error)

	// GlobStar corresponds to the shell option which allows globbing with "**".
	GlobStar bool

	// DotGlob corresponds to the shell option which allows filenames beginning
	// with a dot to be matched by a pattern which does not begin with a dot.
	DotGlob bool

	// NoCaseGlob corresponds to the shell option which causes case-insensitive
	// pattern matching in pathname expansion.
	NoCaseGlob bool

	// NullGlob corresponds to the shell option which allows globbing
	// patterns which match nothing to result in zero fields.
	NullGlob bool

	// NoUnset corresponds to the shell option which treats unset variables
	// as errors.
	NoUnset bool

	// ExtGlob corresponds to the shell option which allows using extended
	// pattern matching features when performing pathname expansion (globbing).
	ExtGlob bool
}

// UnexpectedCommandError is returned if a command substitution is encountered
// when [Config.CmdSubst] is nil.
type UnexpectedCommandError struct {
	Node *syntax.CmdSubst
}

func (u UnexpectedCommandError) Error() string {
	return fmt.Sprintf("unexpected command substitution at %s", u.Node.Pos())
}

// UnexpectedProcessError is returned if a process substitution is encountered
// when [Config.ProcSubst] is nil.
type UnexpectedProcessError struct {
	Node *syntax.ProcSubst
}

func (u UnexpectedProcessError) Error() string {
	return fmt.Sprintf("unexpected process substitution at %s", u.Node.Pos())
}

// expander holds the state for a single expansion call with a copy of
// a [Config], so that the caller's can be reused and shared by concurrent calls.
type expander struct {
	Config

	ifs string

	bufferAlloc strings.Builder
	fieldAlloc  [4]fieldPart
	fieldsAlloc [4][]fieldPart

	// arithmRecursion counts the variables whose values are being
	// evaluated as nested arithmetic expressions; see [expander.arithmValue].
	arithmRecursion int
	// arithmParser parses those values and the subscripts of indirect
	// expansions via [expander.parseArithm]. It is only allocated when
	// needed, and kept across [expander.release].
	arithmParser *syntax.Parser

	// depth counts the levels of recursion in the expansion,
	// reported to [Config.CmdSubst] via [internal.NestingWriter].
	depth int

	// fields counts the fields produced so far, including glob matches,
	// which may not exceed [internal.MaxExpandFields].
	fields int

	// substFailed records a failed write by [nestingWriter],
	// in case [Config.CmdSubst] ignores the error.
	substFailed bool
}

var (
	errTooLarge      = internal.Fatalf("expansion would exceed %d bytes", internal.MaxExpandSize)
	errTooManyFields = internal.Fatalf("expansion would exceed %d fields", internal.MaxExpandFields)
)

// joinLimited is like [strings.Join], failing if the result would exceed
// [internal.MaxExpandSize].
func joinLimited(strs []string, sep string) (string, error) {
	size := -len(sep)
	for _, s := range strs {
		if size += len(sep) + len(s); size > internal.MaxExpandSize {
			return "", errTooLarge
		}
	}
	return strings.Join(strs, sep), nil
}

// nestingWriter is the [internal.NestingWriter] given to [Config.CmdSubst],
// which writes to the expander's buffer, failing once the output would
// exceed [internal.MaxExpandSize].
type nestingWriter struct{ e *expander }

func (w nestingWriter) Write(p []byte) (int, error) {
	if !w.fits(len(p)) {
		return 0, errTooLarge
	}
	return w.e.bufferAlloc.Write(p)
}

func (w nestingWriter) WriteString(s string) (int, error) {
	if !w.fits(len(s)) {
		return 0, errTooLarge
	}
	return w.e.bufferAlloc.WriteString(s)
}

func (w nestingWriter) fits(n int) bool {
	if w.e.bufferAlloc.Len()+n > internal.MaxExpandSize {
		w.e.substFailed = true
		return false
	}
	return true
}

func (w nestingWriter) Nesting() int { return w.e.depth }

// expanderPool avoids allocating an expander for each expansion call,
// as the interpreter makes many of them.
var expanderPool = sync.Pool{New: func() any { return new(expander) }}

// newExpander returns an expander for cfg,
// which must be released once its results are no longer used.
func newExpander(cfg *Config) *expander {
	e := expanderPool.Get().(*expander)
	if cfg != nil {
		e.Config = *cfg
	}
	if e.Env == nil {
		e.Env = FuncEnviron(func(string) string { return "" })
	}
	e.updateIFS()
	return e
}

func (e *expander) release() {
	*e = expander{arithmParser: e.arithmParser}
	expanderPool.Put(e)
}

// parseArithm parses an arithmetic expression held in a string.
func (e *expander) parseArithm(src string) (syntax.ArithmExpr, error) {
	if e.arithmParser == nil {
		e.arithmParser = syntax.NewParser()
	}
	return e.arithmParser.Arithmetic(strings.NewReader(src))
}

// readDir2 uses [Config.ReadDir2], falling back to [Config.ReadDir].
func (e *expander) readDir2(path string) ([]fs.DirEntry, error) {
	if e.ReadDir2 != nil {
		return e.ReadDir2(path)
	}
	infos, err := e.ReadDir(path)
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, len(infos))
	for i, info := range infos {
		entries[i] = fs.FileInfoToDirEntry(info)
	}
	return entries, nil
}

func (e *expander) updateIFS() {
	e.ifs = " \t\n"
	if vr := e.Env.Get("IFS"); vr.IsSet() {
		e.ifs = vr.String()
	}
}

func (e *expander) ifsRune(r rune) bool {
	return strings.ContainsRune(e.ifs, r)
}

// ifsWhitespace reports whether r is IFS whitespace, which like in Bash
// is any ASCII space character present in IFS.
func (e *expander) ifsWhitespace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return e.ifsRune(r)
	}
	return false
}

// ifsSep returns the first character of IFS, not the first byte,
// or an empty string if IFS is empty.
func (e *expander) ifsSep() string {
	_, size := utf8.DecodeRuneInString(e.ifs)
	return e.ifs[:size]
}

func (e *expander) ifsJoin(strs []string) (string, error) {
	return joinLimited(strs, e.ifsSep())
}

func (e *expander) strBuilder() *strings.Builder {
	b := &e.bufferAlloc
	b.Reset()
	return b
}

func (e *expander) envGet(name string) string {
	_, vr := e.Env.Get(name).Resolve(e.Env)
	return vr.String()
}

// Literal expands a single shell word. It is similar to [Fields], but the result
// is a single string, without brace expansion, word splitting, or globbing,
// such as for the operand of a test expression.
//
// The config specifies shell expansion options; nil behaves the same as an
// empty config.
func Literal(cfg *Config, word *syntax.Word) (string, error) {
	e := newExpander(cfg)
	defer e.release()
	return e.literal(word)
}

// AssignValue expands a single shell word as the value in a shell variable
// assignment. It is similar to [Literal], but tilde expansion also happens
// after each unquoted colon, as in PATH=$PATH:~/bin.
//
// The config specifies shell expansion options; nil behaves the same as an
// empty config.
func AssignValue(cfg *Config, word *syntax.Word) (string, error) {
	e := newExpander(cfg)
	defer e.release()
	return e.wordString(word, quoteNone, true)
}

func (e *expander) literal(word *syntax.Word) (string, error) {
	return e.wordString(word, quoteNone, false)
}

// wordString expands a word into a single string; see [expander.wordField].
func (e *expander) wordString(word *syntax.Word, ql quoteLevel, assign bool) (string, error) {
	if word == nil {
		return "", nil
	}
	field, err := e.wordField(word.Parts, ql, assign)
	if err != nil {
		return "", err
	}
	return e.fieldJoin(field)
}

// Document expands a single shell word as if it were a here-document body.
// It is similar to [Literal], but without tilde expansion.
//
// The config specifies shell expansion options; nil behaves the same as an
// empty config.
func Document(cfg *Config, word *syntax.Word) (string, error) {
	e := newExpander(cfg)
	defer e.release()
	return e.wordString(word, quoteHeredoc, false)
}

// Pattern expands a single shell word as a pattern, quoting any quoted parts of
// the input word so that they match literally. The result can be used on
// [pattern.Regexp] directly.
//
// The config specifies shell expansion options; nil behaves the same as an
// empty config.
func Pattern(cfg *Config, word *syntax.Word) (string, error) {
	e := newExpander(cfg)
	defer e.release()
	return e.pattern(word)
}

func (e *expander) pattern(word *syntax.Word) (string, error) {
	if word == nil {
		return "", nil
	}
	field, err := e.wordField(word.Parts, quoteNone, false)
	if err != nil {
		return "", err
	}
	return e.patternField(field)
}

// patternField joins an expanded field into a pattern, quoting its quoted
// parts and limiting its size.
func (e *expander) patternField(field []fieldPart) (string, error) {
	sb := e.strBuilder()
	for _, part := range field {
		if part.quoted {
			patternQuoter.WriteString(sb, part.val)
		} else {
			sb.WriteString(part.val)
		}
	}
	if sb.Len() > internal.MaxPatternSize {
		return "", internal.ErrPatternTooLarge
	}
	return sb.String(), nil
}

// patternQuoter quotes every character which can be special in a pattern,
// such as "-" in a bracket expression or "@" before "(", which [pattern.QuoteMeta] does not.
var patternQuoter = strings.NewReplacer(
	"*", `\*`, "?", `\?`, "[", `\[`, `\`, `\\`, "]", `\]`, "-", `\-`, "!", `\!`, "^", `\^`,
	":", `\:`, ".", `\.`, "=", `\=`, "(", `\(`, ")", `\)`, "|", `\|`, "+", `\+`, "@", `\@`,
)

// Format expands a format string with a number of arguments, following the
// shell's format specifications. These include printf(1), among others.
//
// The resulting string is returned, along with the number of arguments used.
// Note that the resulting string may contain null bytes, for example
// if the format string used `\x00`.
//
// A `\c` escape in a `%b` argument, or anywhere if args is nil,
// stops all further output and uses all arguments,
// so that a caller repeating the format until all arguments are used stops too.
//
// To decode an ANSI-C quoted string like `$'foo'`, which supports escapes
// such as `\cX` that printf does not, use [Literal].
//
// The config is currently unused; nil is allowed.
func Format(cfg *Config, format string, args []string) (string, int, error) {
	var sb strings.Builder
	consumed, _, err := formatInto(&sb, format, args, false)
	if err != nil {
		return "", 0, err
	}
	return sb.String(), consumed, nil
}

// ansiCQuoted decodes the contents of an ANSI-C quoted string like $'...',
// which ends at the first null byte.
func (e *expander) ansiCQuoted(s string) string {
	sb := e.strBuilder()
	formatInto(sb, s, nil, true) // cannot error or stop
	s, _, _ = strings.Cut(sb.String(), "\x00")
	return s
}

// formatInto implements [Format], also reporting whether a `\c` escape
// stopped all output. With ansiC, it decodes an ANSI-C quoted string instead,
// where `\cX` is a control character.
func formatInto(sb *strings.Builder, format string, args []string, ansiC bool) (consumed int, stop bool, _ error) {
	var fmts []byte
	initialArgs := len(args)
	percentB := args == nil && !ansiC // a %b argument, or echo -e

	for i := 0; i < len(format); i++ {
		// readDigits reads from 0 to max digits, all of them in valid.
		readDigits := func(max int, valid string) string {
			j := 0
			for j < max && i+j < len(format) && strings.IndexByte(valid, format[i+j]) >= 0 {
				j++
			}
			digits := format[i : i+j]
			i += j - 1 // -1 since the outer loop does i++
			return digits
		}
		c := format[i]
		switch {
		case c == '\\': // escaped
			i++
			if i >= len(format) {
				sb.WriteByte('\\')
				break
			}
			switch c = format[i]; c {
			case 'a': // bell
				sb.WriteByte('\a')
			case 'b': // backspace
				sb.WriteByte('\b')
			case 'e', 'E': // escape
				sb.WriteByte('\x1b')
			case 'f': // form feed
				sb.WriteByte('\f')
			case 'n': // new line
				sb.WriteByte('\n')
			case 'r': // carriage return
				sb.WriteByte('\r')
			case 't': // horizontal tab
				sb.WriteByte('\t')
			case 'v': // vertical tab
				sb.WriteByte('\v')
			case '\\', '\'', '"', '?': // just the character
				if percentB && c != '\\' {
					sb.WriteByte('\\') // not an escape sequence
				}
				sb.WriteByte(c)
			case '0', '1', '2', '3', '4', '5', '6', '7':
				if c == '0' && percentB {
					i++ // %b takes three digits after the zero
				}
				digits := readDigits(3, "01234567")
				n, _ := strconv.ParseUint(digits, 8, 16)
				sb.WriteByte(byte(n)) // like Bash, only keep the low 8 bits
			case 'c':
				if percentB {
					return 0, true, nil // stop output, as in echo -e
				}
				if !ansiC || i+1 >= len(format) {
					sb.WriteString(`\c`)
					break
				}
				// control character; a backslash may be escaped as \c\\
				i++
				c = format[i]
				if c == '\\' && i+1 < len(format) && format[i+1] == '\\' {
					i++
				}
				if c == '?' {
					sb.WriteByte(0x7f)
				} else {
					sb.WriteByte(c & 0x1f)
				}
			case 'x', 'u', 'U':
				i++
				max := 2
				switch c {
				case 'u':
					max = 4
				case 'U':
					max = 8
				}
				digits := readDigits(max, "0123456789abcdefABCDEF")
				if len(digits) > 0 {
					// can't error
					n, _ := strconv.ParseUint(digits, 16, 32)
					if c == 'x' {
						// always as a single byte
						sb.WriteByte(byte(n))
					} else {
						sb.WriteRune(rune(n))
					}
					break
				}
				fallthrough
			default: // no escape sequence
				sb.WriteByte('\\')
				sb.WriteByte(c)
			}
		case len(fmts) > 0:
			switch c {
			case '%':
				sb.WriteByte('%')
				fmts = nil
			case 'c':
				var b byte
				if len(args) > 0 {
					arg := ""
					arg, args = args[0], args[1:]
					if len(arg) > 0 {
						b = arg[0]
					}
				}
				sb.WriteByte(b)
				fmts = nil
			case '+', '-', ' ':
				if len(fmts) > 1 {
					return 0, false, fmt.Errorf("invalid format char: %c", c)
				}
				fmts = append(fmts, c)
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				fmts = append(fmts, c)
			case '.':
				if slices.Contains(fmts, '.') {
					return 0, false, fmt.Errorf("invalid format char: %c", c)
				}
				fmts = append(fmts, c)
			case 's', 'b', 'd', 'i', 'u', 'o', 'x', 'X', 'e', 'E', 'f', 'F', 'g', 'G':
				widthStr, precStr, hasPrec := strings.Cut(strings.TrimLeft(string(fmts[1:]), "+- "), ".")
				width, _ := strconv.Atoi(widthStr)
				prec, _ := strconv.Atoi(precStr)
				// Go's fmt prints an error for widths and precisions over ten million.
				if max(width, prec) > 10_000_000 {
					return 0, false, errTooLarge
				}
				arg := ""
				if len(args) > 0 {
					arg, args = args[0], args[1:]
				}
				var farg any
				switch c {
				case 'b':
					// Passing in nil for args ensures that % format
					// strings aren't processed; only escape sequences
					// will be handled.
					var argSb strings.Builder
					_, stop, _ = formatInto(&argSb, arg, nil, false)
					arg = argSb.String()
					c = 's'
					fallthrough
				case 's':
					if hasPrec {
						// Like Bash, count bytes, whereas Go counts runes.
						arg = arg[:min(prec, len(arg))]
					}
					farg = arg
				case 'd', 'i':
					n, _ := strconv.ParseInt(arg, 0, 0)
					farg = int(n)
					c = 'd'
				case 'u', 'o', 'x', 'X':
					n, _ := strconv.ParseInt(arg, 0, 0)
					farg = uint(n)
					if c == 'u' {
						c = 'd'
					}
				default:
					n, err := strconv.ParseFloat(arg, 64)
					if errors.Is(err, strconv.ErrSyntax) {
						// Go requires an exponent in hexadecimal floats.
						n, _ = strconv.ParseFloat(arg+"p0", 64)
					}
					farg = n
					if !hasPrec {
						// Go's %g defaults to the shortest representation.
						fmts = append(fmts, ".6"...)
					}
				}
				fmts = append(fmts, c)
				fmt.Fprintf(sb, string(fmts), farg)
				if stop {
					return initialArgs, true, nil
				}
				fmts = nil
				// A format can repeat a large argument or width many times.
				if sb.Len() > internal.MaxExpandSize {
					return 0, false, errTooLarge
				}
			default:
				return 0, false, fmt.Errorf("invalid format char: %c", c)
			}
		case args != nil && c == '%':
			// if args == nil, we are not doing format
			// arguments
			fmts = []byte{c}
		default:
			sb.WriteByte(c)
		}
	}
	if len(fmts) > 0 {
		return 0, false, fmt.Errorf("missing format char")
	}
	return initialArgs - len(args), false, nil
}

// fieldJoin joins the parts of a field, failing if the result would exceed
// [internal.MaxExpandSize].
func (e *expander) fieldJoin(parts []fieldPart) (string, error) {
	size := 0
	for _, part := range parts {
		if size += len(part.val); size > internal.MaxExpandSize {
			return "", errTooLarge
		}
	}
	switch len(parts) {
	case 0:
		return "", nil
	case 1: // short-cut without a string copy
		return parts[0].val, nil
	}
	sb := e.strBuilder()
	for _, part := range parts {
		sb.WriteString(part.val)
	}
	return sb.String(), nil
}

// escapedGlobField splits a field into the root of an absolute path, such as
// `C:\`, and the elements to glob, quoting its quoted parts. glob is false if
// globbing is disabled or no element is a pattern.
func (e *expander) escapedGlobField(ps internal.Paths, parts []fieldPart) (root string, elems []string, glob bool) {
	if e.ReadDir2 == nil && e.ReadDir == nil {
		return "", nil, false
	}
	candidate := false
	for _, part := range parts {
		if !part.quoted && (strings.ContainsAny(part.val, "*?[") ||
			(e.ExtGlob && strings.Contains(part.val, "("))) {
			candidate = true
			break
		}
	}
	if !candidate {
		return "", nil, false
	}
	// Separate the elements with slashes before quoting,
	// as a backslash is also a path separator on Windows.
	sep := ps.Separator()
	sb := e.strBuilder()
	for _, part := range parts {
		s := part.val
		if sep != "/" {
			s = strings.ReplaceAll(s, sep, "/")
		}
		if part.quoted {
			patternQuoter.WriteString(sb, s)
		} else {
			sb.WriteString(s)
		}
	}
	pat := sb.String()
	if !e.hasMeta(pat) {
		return "", nil, false
	}
	elems = strings.Split(pat, "/")
	if len(elems) > 1 {
		if r := internal.UnescapeMeta(elems[0]) + sep; ps.IsAbs(r) {
			root, elems = r, elems[1:]
		}
	}
	return root, elems, slices.ContainsFunc(elems, e.hasMeta)
}

// hasMeta is like [pattern.HasMeta], but also reports extended globbing
// operators like `@(` when [Config.ExtGlob] is set.
func (e *expander) hasMeta(pat string) bool {
	return pattern.HasMeta(pat, 0) || (e.ExtGlob && hasExtGlobOp(pat))
}

// hasExtGlobOp reports whether pat holds an unescaped extended globbing
// operator like `@(`.
func hasExtGlobOp(pat string) bool {
	for i := 0; i+1 < len(pat); i++ {
		switch pat[i] {
		case '\\':
			i++
		case '?', '*', '+', '@', '!':
			if pat[i+1] == '(' {
				return true
			}
		}
	}
	return false
}

// Fields is a pre-iterators API which now wraps [FieldsSeq].
func Fields(cfg *Config, words ...*syntax.Word) ([]string, error) {
	var fields []string
	for s, err := range FieldsSeq(cfg, words...) {
		if err != nil {
			return nil, err
		}
		fields = append(fields, s)
	}
	return fields, nil
}

// FieldsSeq expands a number of words as if they were arguments in a shell
// command. This includes brace expansion, tilde expansion, parameter expansion,
// command substitution, arithmetic expansion, quote removal, and globbing.
func FieldsSeq(cfg *Config, words ...*syntax.Word) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		e := newExpander(cfg)
		defer e.release()
		e.fieldsSeq(words, yield)
	}
}

// fieldsSeq implements [FieldsSeq]. It is a separate method as a defer
// alongside range-over-func loops would move more variables to the heap.
func (e *expander) fieldsSeq(words []*syntax.Word, yield func(string, error) bool) {
	dir := e.envGet("PWD")
	ps := internal.PathsFor(dir)
	// yieldField yields a field, failing once the fields would exceed
	// [internal.MaxExpandSize] in total, as an expansion like {1..1000}$x
	// can repeat a large value many times.
	size := 0
	yieldField := func(s string, err error) bool {
		if size += len(s); err == nil && size > internal.MaxExpandSize {
			err = errTooLarge
		}
		if err != nil {
			yield("", err)
			return false
		}
		return yield(s, nil)
	}
	expandWord := func(w *syntax.Word) (stop bool) {
		wfields, err := e.wordFields(w.Parts)
		if err != nil {
			yield("", err)
			return true
		}
		for _, field := range wfields {
			if root, elems, ok := e.escapedGlobField(ps, field); ok {
				// Note that globbing requires keeping a slice state, so it doesn't
				// really benefit from using an iterator.
				matches, err := e.glob(ps, dir, root, elems)
				if err != nil {
					yield("", err)
					return true
				}
				if len(matches) > 0 || e.NullGlob {
					// The matches replace the field, already counted.
					if e.fields += len(matches) - 1; e.fields > internal.MaxExpandFields {
						yield("", errTooManyFields)
						return true
					}
					for _, m := range matches {
						if !yieldField(m, nil) {
							return true
						}
					}
					continue
				}
			}
			if !yieldField(e.fieldJoin(field)) {
				return true
			}
		}
		return false
	}
	for _, word := range words {
		word := *word // make a copy, since SplitBraces replaces the Parts slice
		if !syntax.SplitBraces(&word) {
			if expandWord(&word) {
				return
			}
			continue
		}
		if !bracesSeq(&word, func(w *syntax.Word, depth int, err error) bool {
			if err != nil {
				yield("", err)
				return false
			}
			// Each word is expanded within the recursion of brace expansion.
			e.depth += depth
			stop := expandWord(w)
			e.depth -= depth
			return !stop
		}) {
			return
		}
	}
}

type fieldPart struct {
	val    string
	quoted bool
}

type quoteLevel uint

const (
	quoteNone quoteLevel = iota
	quoteDouble
	quoteHeredoc

	// quoteDoubleOperand is quoteDouble in a word like "${x:-word}", which
	// also removes backslashes before '}'.
	quoteDoubleOperand
)

// wordField expands a word into a single field. With assign set, tilde
// prefixes may also follow and end at unquoted colons, as in an assignment.
func (e *expander) wordField(wps []syntax.WordPart, ql quoteLevel, assign bool) ([]fieldPart, error) {
	e.depth++
	defer func() { e.depth-- }()
	var field []fieldPart
	for i, wp := range wps {
		switch wp := wp.(type) {
		case *syntax.Lit:
			s := wp.Value
			if ql == quoteNone {
				more := i < len(wps)-1
				tilde := i == 0
				for {
					if tilde {
						// The home directory may be empty, so check whether the tilde was consumed.
						if prefix, rest := e.expandUser(s, more, assign); rest != s {
							// Quoted, so that patterns match the home directory literally.
							field = append(field, fieldPart{quoted: true, val: prefix})
							s = rest
						}
					}
					j := -1
					if assign {
						j = colonTilde(s)
					}
					if j < 0 {
						break
					}
					var head string
					field, head = appendUnescaped(field, s[:j])
					field = append(field, fieldPart{val: head})
					s, tilde = s[j:], true
				}
				field, s = appendUnescaped(field, s)
			} else if strings.Contains(s, "\\") {
				sb := e.strBuilder()
				for i := 0; i < len(s); i++ {
					b := s[i]
					if b == '\\' && i+1 < len(s) {
						switch c := s[i+1]; {
						case c == '\\', c == '$', c == '`', // special chars
							c == '"' && ql != quoteHeredoc,
							c == '}' && ql == quoteDoubleOperand:
							i++
							b = s[i] // write the special char, skipping the backslash
						}
					}
					sb.WriteByte(b)
				}
				s = sb.String()
			}
			// The parser drops null bytes, but a hand-built [syntax.Lit] may
			// contain them; end the string there, like Bash's C strings.
			s, _, _ = strings.Cut(s, "\x00")
			field = append(field, fieldPart{val: s})
		case *syntax.SglQuoted:
			fp := fieldPart{quoted: true, val: wp.Value}
			if wp.Dollar {
				fp.val = e.ansiCQuoted(fp.val)
			}
			field = append(field, fp)
		case *syntax.DblQuoted:
			var err error
			// The operand stays one in nested quotes, as in "${x:-"word"}".
			if field, err = e.appendDblQuoted(field, wp.Parts, ql == quoteDoubleOperand); err != nil {
				return nil, err
			}
		case *syntax.ParamExp:
			val, err := e.paramExp(wp, ql != quoteNone)
			if err != nil {
				return nil, err
			}
			field = append(field, fieldPart{val: val})
		case *syntax.CmdSubst:
			val, err := e.cmdSubst(wp)
			if err != nil {
				return nil, err
			}
			field = append(field, fieldPart{val: val})
		case *syntax.ArithmExp:
			val, err := e.arithmExpansion(wp)
			if err != nil {
				return nil, err
			}
			field = append(field, fieldPart{val: val})
		case *syntax.ProcSubst:
			path, err := e.procSubst(wp)
			if err != nil {
				return nil, err
			}
			field = append(field, fieldPart{val: path})
		case *syntax.ExtGlob:
			// Like how [expander.wordFields] deals with [syntax.ExtGlob],
			// except that we allow these through even when [Config.ExtGlob]
			// is false, as it only applies to pathname expansion.
			field = append(field, fieldPart{val: wp.Op.String() + wp.Pattern.Value + ")"})
		default:
			panic(fmt.Sprintf("unhandled word part: %T", wp))
		}
	}
	return field, nil
}

func (e *expander) procSubst(ps *syntax.ProcSubst) (string, error) {
	if e.ProcSubst == nil {
		return "", UnexpectedProcessError{Node: ps}
	}
	return e.ProcSubst(ps)
}

func (e *expander) arithmExpansion(ae *syntax.ArithmExp) (string, error) {
	if ae.Unsigned { // mksh's $((# expr))
		return "", internal.Fatalf("unsupported")
	}
	n, err := e.arithmExp(ae.X)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(n), nil
}

func (e *expander) cmdSubst(cs *syntax.CmdSubst) (string, error) {
	if e.CmdSubst == nil {
		return "", UnexpectedCommandError{Node: cs}
	}
	sb := e.strBuilder()
	if err := e.CmdSubst(nestingWriter{e}, cs); err != nil {
		return "", err
	}
	if e.substFailed {
		return "", errTooLarge // even if the handler ignored the write error
	}
	out := sb.String()
	out = strings.ReplaceAll(out, "\x00", "")
	return strings.TrimRight(out, "\n"), nil
}

var errExtGlob = errors.New("extended globbing operator used without the \"extglob\" option set")

func (e *expander) wordFields(wps []syntax.WordPart) ([][]fieldPart, error) {
	fields := e.fieldsAlloc[:0]
	curField := e.fieldAlloc[:0]
	// flush ends the current field, if any,
	// reporting false once there are too many fields.
	flush := func() bool {
		if len(curField) > 0 {
			fields = append(fields, curField)
			curField = nil
			e.fields++
		}
		return e.fields <= internal.MaxExpandFields
	}
	// wsDelim reports whether the last field ended at IFS whitespace,
	// which absorbs a following non-whitespace IFS character.
	wsDelim := false
	// splitAdd adds val, split into fields, reporting false like flush.
	// Like Bash, IFS whitespace is skipped where no field is in progress,
	// while any other IFS character always delimits a field, even an empty one.
	splitAdd := func(val string) bool {
		fieldStart := -1
		for i, r := range val {
			if !e.ifsRune(r) {
				if fieldStart < 0 { // starting a new field
					fieldStart = i
				}
				continue
			}
			if fieldStart >= 0 { // ending a field
				curField = append(curField, fieldPart{val: val[fieldStart:i]})
				fieldStart = -1
			}
			ws := e.ifsWhitespace(r)
			switch {
			case len(curField) > 0: // r ends the field in progress
			case ws: // whitespace between fields
				continue
			case wsDelim: // r joins the whitespace delimiter before it
				wsDelim = false
				continue
			default:
				curField = append(curField, fieldPart{}) // an empty field
			}
			wsDelim = ws
			if !flush() {
				return false
			}
		}
		if fieldStart >= 0 { // ending a field without IFS
			curField = append(curField, fieldPart{val: val[fieldStart:]})
		}
		return true
	}
	for i, wp := range wps {
		switch wp := wp.(type) {
		case *syntax.Lit:
			s := wp.Value
			// The parser keeps an extended glob holding quotes or expansions
			// as literal text around them, rather than as [syntax.ExtGlob].
			if !e.ExtGlob && hasExtGlobOp(s) {
				return nil, errExtGlob
			}
			if i == 0 {
				prefix, rest := e.expandUser(s, len(wps) > 1, false)
				curField = append(curField, fieldPart{
					quoted: true,
					val:    prefix,
				})
				s = rest
			}
			curField, s = appendUnescaped(curField, s)
			curField = append(curField, fieldPart{val: s})
		case *syntax.SglQuoted:
			fp := fieldPart{quoted: true, val: wp.Value}
			if wp.Dollar {
				fp.val = e.ansiCQuoted(fp.val)
			}
			curField = append(curField, fp)
		case *syntax.DblQuoted:
			// A list expansion like "${a[@]}" produces one field per
			// element, and zero fields when the list is empty.
			// Within a longer string like "x${a[@]}y", the other parts
			// join the first and last elements. Like in Bash, the string
			// produces an empty field unless it holds such a list and
			// expands to nothing, so that "$@$x" produces no fields when
			// there are no parameters and x is empty.
			start := len(curField)
			list, listElems := false, false
			// A word used by an operator, as in "${x-word}", continues
			// the string, and any list in it splits fields just the same,
			// but it does not allow the string to produce no fields.
			var appendParts func(parts []syntax.WordPart, operand bool) error
			appendParts = func(parts []syntax.WordPart, operand bool) error {
				for j, part := range parts {
					if dq, ok := part.(*syntax.DblQuoted); ok && operand {
						if err := appendParts(dq.Parts, true); err != nil {
							return err
						}
						continue
					}
					pe, ok := part.(*syntax.ParamExp)
					if !ok {
						var err error
						if curField, err = e.appendDblQuoted(curField, parts[j:j+1], operand); err != nil {
							return err
						}
						continue
					}
					p, err := e.resolveParam(pe)
					if err != nil {
						return err
					}
					if word, ok, err := e.operandWord(pe, &p); err != nil {
						return err
					} else if ok {
						if word != nil {
							e.depth++
							err := appendParts(word.Parts, true)
							e.depth--
							if err != nil {
								return err
							}
						}
						continue
					}
					elems, star, err := e.quotedElemFields(pe, p)
					if err != nil {
						return err
					}
					if elems != nil {
						if !star && !operand {
							list = true
							listElems = listElems || len(elems) > 0
						}
						for k, elem := range elems {
							if k > 0 && !flush() {
								return errTooManyFields
							}
							curField = append(curField, fieldPart{
								quoted: true,
								val:    elem,
							})
						}
						continue
					}
					val, err := e.paramExpResolved(pe, p, true)
					if err != nil {
						return err
					}
					curField = append(curField, fieldPart{quoted: true, val: val})
				}
				return nil
			}
			if err := appendParts(wp.Parts, false); err != nil {
				return nil, err
			}
			if list && !listElems && !slices.ContainsFunc(curField[start:], func(part fieldPart) bool { return part.val != "" }) {
				curField = curField[:start] // the empty parts produce no field
			} else if len(curField) == 0 {
				// Mark the field as started, even if empty.
				curField = append(curField, fieldPart{quoted: true})
			}
		case *syntax.ParamExp:
			p, err := e.resolveParam(wp)
			if err != nil {
				return nil, err
			}
			if elems, ok, err := e.unquotedElemFields(wp, p); err != nil {
				return nil, err
			} else if ok {
				// Unquoted "*" or "@" expansions split their elements
				// as if joined by the first character of IFS.
				// When IFS is empty, each element is its own field.
				sep := e.ifsSep()
				for j, elem := range elems {
					if j > 0 {
						ok := false
						if sep == "" {
							ok = flush()
						} else {
							ok = splitAdd(sep)
						}
						if !ok {
							return nil, errTooManyFields
						}
					}
					if !splitAdd(elem) {
						return nil, errTooManyFields
					}
				}
				continue
			}
			val, err := e.paramExpResolved(wp, p, false)
			if err != nil {
				return nil, err
			}
			if !splitAdd(val) {
				return nil, errTooManyFields
			}
		case *syntax.CmdSubst:
			val, err := e.cmdSubst(wp)
			if err != nil {
				return nil, err
			}
			if !splitAdd(val) {
				return nil, errTooManyFields
			}
		case *syntax.ArithmExp:
			val, err := e.arithmExpansion(wp)
			if err != nil {
				return nil, err
			}
			curField = append(curField, fieldPart{val: val})
		case *syntax.ProcSubst:
			path, err := e.procSubst(wp)
			if err != nil {
				return nil, err
			}
			if !splitAdd(path) {
				return nil, errTooManyFields
			}
		case *syntax.ExtGlob:
			if !e.ExtGlob {
				return nil, errExtGlob
			}
			// We don't translate or interpret the pattern here in any way;
			// that's done later when globbing takes place via [pattern.Regexp].
			// Here, all we do is keep the extended globbing expression in string form.
			curField = append(curField, fieldPart{val: wp.Op.String() + wp.Pattern.Value + ")"})
		default:
			panic(fmt.Sprintf("unhandled word part: %T", wp))
		}
	}
	if !flush() {
		return nil, errTooManyFields
	}
	return fields, nil
}

// appendUnescaped appends the parts of an unquoted literal up to its last
// backslash escape, returning the rest. Each escaped character is quoted,
// so that it is not treated as a metacharacter when globbing. A trailing
// backslash is kept as-is.
func appendUnescaped(parts []fieldPart, s string) ([]fieldPart, string) {
	for {
		before, escaped, after, ok := internal.CutEscape(s)
		if !ok {
			return parts, s
		}
		parts = append(parts,
			fieldPart{val: before},
			fieldPart{quoted: true, val: escaped},
		)
		s = after
	}
}

// listElems returns the elements of a "*" or "@" expansion of a list, like
// $@ or ${arr[*]}, with star set for the "*" forms which join into a single
// field when quoted. ok is false for any other parameter expansion.
func (e *expander) listElems(pe *syntax.ParamExp, p param) (elems []string, star, ok bool, err error) {
	switch p.name {
	case "*", "@":
		elems, err = e.sliceElems(pe, p.vr.List, nil, true)
		return elems, p.name == "*", true, err
	}
	switch lit := nodeLit(p.index); lit {
	case "@", "*":
		switch vr := p.vr; vr.Kind {
		case Indexed:
			elems, err = e.sliceElems(pe, vr.List, vr.Indexes, false)
			return elems, lit == "*", true, err
		case Associative:
			// We do not slice associative arrays, but still evaluate
			// the offset and length like Bash.
			elems = vr.assocVals()
			_, err = e.sliceElems(pe, elems, nil, false)
			return elems, lit == "*", true, err
		}
	}
	return nil, false, false, nil
}

// colonTilde returns the index of the first tilde in an unquoted literal
// which follows a colon not escaped by a backslash, or -1 if there is none.
func colonTilde(s string) int {
	for i := 0; i < len(s)-1; i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == ':' && s[i+1] == '~':
			return i + 1
		}
	}
	return -1
}

// appendDblQuoted appends the field parts of a double-quoted string,
// within a parameter expansion's operand word if operand is set.
func (e *expander) appendDblQuoted(field []fieldPart, wps []syntax.WordPart, operand bool) ([]fieldPart, error) {
	ql := quoteDouble
	if operand {
		ql = quoteDoubleOperand
	}
	wfield, err := e.wordField(wps, ql, false)
	if err != nil {
		return nil, err
	}
	for _, part := range wfield {
		part.quoted = true
		field = append(field, part)
	}
	return field, nil
}

// unquotedElemFields returns the elements of an unquoted "*" or "@" list
// expansion like $* or ${foo[@]}, given its resolved parameter;
// ok is false for any other expansion.
func (e *expander) unquotedElemFields(pe *syntax.ParamExp, p param) (elems []string, ok bool, err error) {
	if !mayExpandList(pe) || namesExp(pe) || pe.Length || pe.Repl != nil || pe.Exp != nil {
		return nil, false, nil
	}
	elems, _, ok, err = e.listElems(pe, p)
	return elems, ok, err
}

// quotedElemFields returns the list of elements resulting from a quoted
// parameter expansion that should be treated especially, like "${foo[@]}",
// given its resolved parameter. The result is nil for any other parameter
// expansion. The "*" forms like "${foo[*]}" join the elements into a single
// one and report star.
func (e *expander) quotedElemFields(pe *syntax.ParamExp, p param) (elems []string, star bool, err error) {
	if !mayExpandList(pe) || pe.Length {
		return nil, false, nil
	}
	if namesExp(pe) {
		switch pe.Names {
		case syntax.NamesPrefixWords: // "${!prefix@}"
			return e.namesByPrefix(pe.Param.Value), false, nil
		case syntax.NamesPrefix: // "${!prefix*}"
			return nil, false, nil
		}
		switch nodeLit(pe.Index) {
		case "@": // "${!name[@]}"
			switch vr := p.vr; vr.Kind {
			case Indexed:
				return vr.indexedKeys(), false, nil
			case Associative:
				return vr.assocKeys(), false, nil
			}
		}
		return nil, false, nil
	}
	elems, star, ok, err := e.listElems(pe, p)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		if nodeLit(p.index) == "@" && !overridingUnset(pe) && !p.vr.IsSet() {
			// An unset "${name[@]}" produces zero fields, like an empty array.
			return []string{}, false, nil
		}
		return nil, false, nil
	}
	if elems == nil {
		elems = []string{} // an empty list still produces zero fields
	}
	var arg string
	if pe.Exp != nil {
		if arg, err = e.expArg(pe.Exp, true); err != nil {
			return nil, false, err
		}
		switch op := pe.Exp.Op; op {
		case syntax.ErrorUnset, syntax.ErrorUnsetOrNull:
			// Like in [expander.operandWord], the list is tested as a whole.
			null := op == syntax.ErrorUnsetOrNull && e.joinsNull(elems, star)
			if testParamOp(op, len(elems) > 0, null) == testFail {
				return nil, false, UnsetParameterError{Node: pe, Message: arg}
			}
		case syntax.OtherParamOps:
			if elems, err = e.listParamOp(arg, p, elems, star); err != nil {
				return nil, false, err
			}
		}
	}
	// Operators like "${foo[@]#prefix}" apply to each element.
	elems, err = e.perElemOps(pe, arg, elems)
	if err != nil {
		return nil, false, err
	}
	if star {
		joined, err := e.ifsJoin(elems)
		return []string{joined}, true, err
	}
	return elems, false, nil
}

// slicePos clamps a slice offset or length n to a sequence of the given size,
// where a negative n counts from the end.
func slicePos(n, size int) int {
	if n < 0 {
		n = size + n
		if n < 0 {
			n = size
		}
	} else if n > size {
		n = size
	}
	return n
}

// sliceElems applies ${var:offset:length} slicing to a list of elements.
// When positional is true, $0 is prepended to the list before slicing.
// In bash, positional parameter offsets ($@ and $*) are 1-based and
// offset 0 includes $0 (the shell or script name). Negative offsets
// count from $# + 1, so $0 is reachable via large enough negative values.
// A non-nil indexes records the index of each element in a sparse array;
// see [Variable.Indexes].
func (e *expander) sliceElems(pe *syntax.ParamExp, elems []string, indexes []int, positional bool) ([]string, error) {
	if pe.Slice == nil {
		return elems, nil
	}
	if positional {
		elems = append([]string{e.Env.Get("0").Str}, elems...)
	} else if len(elems) == 0 {
		// Bash does not evaluate the slice of an empty array.
		return elems, nil
	}
	if pe.Slice.Offset != nil {
		offset, err := e.arithmExp(pe.Slice.Offset)
		if err != nil {
			return nil, err
		}
		if len(indexes) > 0 {
			// Sparse arrays slice by index: a negative offset counts
			// from one past the maximum index, and the result begins
			// with the first element whose index is at least the offset.
			if offset < 0 {
				offset += indexes[len(indexes)-1] + 1
				if offset < 0 {
					offset = indexes[len(indexes)-1] + 1
				}
			}
			pos, _ := slices.BinarySearch(indexes, offset)
			elems = elems[pos:]
		} else {
			elems = elems[slicePos(offset, len(elems)):]
		}
	}
	if pe.Slice.Length != nil {
		length, err := e.arithmExp(pe.Slice.Length)
		if err != nil {
			return nil, err
		}
		elems = elems[:slicePos(length, len(elems))]
	}
	return elems, nil
}

// expandUser expands a tilde prefix at the start of an unquoted literal,
// which ends at the first slash, or also at a colon with assign set.
func (e *expander) expandUser(field string, moreFields, assign bool) (prefix, rest string) {
	name, ok := strings.CutPrefix(field, "~")
	if !ok {
		// No tilde prefix to expand, e.g. "foo".
		return "", field
	}
	end := "/"
	if assign {
		end = "/:"
	}
	i := strings.IndexAny(name, end)
	if i < 0 && moreFields {
		// There is a tilde prefix, but followed by more fields, e.g. "~'foo'".
		// We only proceed if the prefix ended in this field, e.g. "~/'foo'".
		return "", field
	}
	if i >= 0 {
		rest = name[i:]
		name = name[:i]
	}
	if name == "" {
		// Current user; try via "HOME", otherwise fall back to the
		// system's appropriate home dir env var. Don't use os/user, as
		// that's overkill. We can't use [os.UserHomeDir], because we want
		// to use e.Env, and we always want to check "HOME" first.

		if vr := e.Env.Get("HOME"); vr.IsSet() {
			return vr.String(), rest
		}

		if runtime.GOOS == "windows" {
			if vr := e.Env.Get("USERPROFILE"); vr.IsSet() {
				return vr.String(), rest
			}
		}
		return "", field
	}

	// Not the current user; try via "HOME <name>", otherwise fall back to
	// os/user, which may only read /etc/passwd without cgo.

	if vr := e.Env.Get("HOME " + name); vr.IsSet() {
		return vr.String(), rest
	}

	u, err := user.Lookup(name)
	if err != nil {
		return "", field
	}
	return u.HomeDir, rest
}

// compilePattern compiles a shell pattern into a regular expression,
// or returns nil if it cannot. An anchor of '#' or '%' anchors the
// pattern at the start or end of the string.
func compilePattern(pat string, anchor byte) *regexp.Regexp {
	expr, err := pattern.Regexp(pat, 0)
	if err != nil {
		return nil
	}
	switch anchor {
	case '#':
		expr = "^(?:" + expr + ")"
	case '%':
		expr = "(?:" + expr + ")$"
	}
	rx, err := regexp.Compile(expr)
	if err != nil {
		return nil
	}
	return rx
}

// pathJoin2 is a simpler version of [filepath.Join] without cleaning the result,
// since that's needed for globbing.
func pathJoin2(sep, elem1, elem2 string) string {
	if elem1 == "" {
		return elem2
	}
	if strings.HasSuffix(elem1, sep) {
		return elem1 + elem2
	}
	return elem1 + sep + elem2
}

// glob expands the path elements of a pattern from [expander.escapedGlobField].
func (e *expander) glob(ps internal.Paths, base, root string, elems []string) ([]string, error) {
	sep := ps.Separator()
	matches := []string{root}
	// TODO: we could reduce the number of ReadDir2 calls.
	// Each literal element is read to check that it exists as a directory,
	// so /foo/* ends up reading "/foo" twice:
	//
	//    ReadDir2("/foo") to ensure that "/foo/" exists and only matches a directory
	//    ReadDir2("/foo") glob "*"

	for i, part := range elems {
		// Keep around for debugging.
		// log.Printf("matches %q part %d %q", matches, i, part)

		wantDir := i < len(elems)-1
		switch {
		case part == "", part == ".", part == "..":
			for i, dir := range matches {
				matches[i] = pathJoin2(sep, dir, part)
			}
			continue
		case !e.hasMeta(part):
			part = internal.UnescapeMeta(part)
			var newMatches []string
			for _, dir := range matches {
				match := dir
				if !ps.IsAbs(match) {
					match = ps.Join(base, match)
				}
				match = pathJoin2(sep, match, part)
				// We can't use [Config.ReadDir2] on the parent and match the directory
				// entry by name, because short paths on Windows break that.
				// Our only option is to [Config.ReadDir2] on the directory entry itself,
				// which can be wasteful if we only want to see if it exists,
				// but at least it's correct in all scenarios.
				if _, err := e.readDir2(match); err != nil {
					if errors.Is(err, syscall.ENOTDIR) {
						// Reading a regular file as a directory.
						// Note that on Windows this error also satisfies
						// [fs.ErrNotExist], so it must be checked first;
						// see https://github.com/golang/go/issues/46734.
					} else if errors.Is(err, fs.ErrNotExist) {
						continue // simply doesn't exist
					}
					if wantDir {
						continue // exists but not a directory
					}
				}
				newMatches = append(newMatches, pathJoin2(sep, dir, part))
			}
			matches = newMatches
			continue
		case part == "**" && e.GlobStar:
			next := i + 1 // the next non-empty path element
			for next < len(elems) && elems[next] == "" {
				next++
			}
			if next < len(elems) && elems[next] == "**" {
				// Like Bash, treat consecutive "**" as one, even with
				// extra slashes between them, as each would walk
				// the entire tree and repeat matches.
				continue
			}
			// Find all recursive matches for "**".
			// Note that we need the results to be in depth-first order,
			// and to avoid recursion, we use a slice as a stack.
			// Since we pop from the back, we populate the stack backwards.
			type walkDir struct {
				path string
				link bool
			}
			stack := make([]walkDir, 0, len(matches))
			for _, match := range slices.Backward(matches) {
				// "a/**" should match "a/ a/b a/b/cfg ...";
				// note how the zero-match case there has a trailing separator.
				stack = append(stack, walkDir{path: pathJoin2(sep, match, "")})
			}
			// Like Bash, don't walk symbolic links, which may form loops,
			// and only match them when "**" is the last path element.
			last := next == len(elems)
			matches = matches[:0]
			for len(stack) > 0 {
				dir := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				matches = append(matches, dir.path)
				if dir.link {
					continue
				}

				// If dir is not a directory, we keep the stack as-is and continue.
				matcher := func(name string) bool { return e.DotGlob || !strings.HasPrefix(name, ".") }
				n := len(stack)
				e.globDir(ps, base, dir.path, matcher, wantDir, last, func(path string, link bool) {
					stack = append(stack, walkDir{path: path, link: link})
				})
				slices.Reverse(stack[n:])
			}
			continue
		}
		// Leading dots are handled below.
		mode := pattern.Filenames | pattern.EntireString | pattern.NoGlobStar | pattern.GlobLeadingDot
		if e.NoCaseGlob {
			mode |= pattern.NoGlobCase
		}
		if e.ExtGlob {
			mode |= pattern.ExtendedOperators
		}
		matcher, err := internal.ExtendedPatternMatcher(part, mode)
		if _, ok := errors.AsType[*pattern.SyntaxError](err); ok || err == internal.ErrPatternTooLarge {
			// Malformed patterns have no matches, although Bash only ignores
			// the invalid items in a bracket, as in "[z-ab]". The same goes for
			// those too large to compile, as no file name is nearly as long.
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		if !e.DotGlob && !hasLeadingDot(part, e.ExtGlob) {
			// Like in Bash, only a literal dot matches a leading dot.
			match := matcher
			matcher = func(name string) bool { return !strings.HasPrefix(name, ".") && match(name) }
		}
		var newMatches []string
		for _, dir := range matches {
			if err := e.globDir(ps, base, dir, matcher, wantDir, true, func(path string, _ bool) {
				newMatches = append(newMatches, path)
			}); err != nil {
				return nil, err
			}
		}
		matches = newMatches
	}
	// Note that the results need to be sorted.
	slices.Sort(matches)
	// Remove any empty matches left behind from "**".
	if len(matches) > 0 && matches[0] == "" {
		matches = matches[1:]
	}
	return matches, nil
}

// hasLeadingDot reports whether pat may begin with a literal dot, including as
// an alternative of an extended globbing operator or after an optional one.
func hasLeadingDot(pat string, extGlob bool) bool {
	var groups []byte // operators of the open groups; '(' if not at the start
	start := true     // whether pat[i] may be at the start of a name
	for i := 0; i < len(pat) && (start || len(groups) > 0); i++ {
		last := len(groups) - 1
		switch c := pat[i]; {
		case start && (c == '.' || strings.HasPrefix(pat[i:], `\.`)):
			return true
		case c == '\\':
			i++
			start = false
		case start && extGlob && strings.IndexByte("?*+@", c) >= 0 && strings.HasPrefix(pat[i+1:], "("):
			i++
			groups = append(groups, c)
		case c == '(':
			groups = append(groups, c)
			start = false
		case c == '|' && last >= 0:
			start = groups[last] != '('
		case c == ')' && last >= 0:
			start = groups[last] == '?' || groups[last] == '*' // may match nothing
			groups = groups[:last]
		default:
			start = false
		}
	}
	return false
}

// globDir calls match with the path of each entry in dir accepted by matcher,
// only including directories if wantDir is set and symbolic links if links is set,
// and whether the entry is a symbolic link.
func (e *expander) globDir(ps internal.Paths, base, dir string, matcher func(string) bool, wantDir, links bool, match func(path string, link bool)) error {
	fullDir := dir
	if !ps.IsAbs(dir) {
		fullDir = ps.Join(base, dir)
	}
	infos, err := e.readDir2(fullDir)
	if err != nil {
		return err
	}
	for _, info := range infos {
		name := info.Name()
		mode := info.Type()
		link := mode&os.ModeSymlink != 0
		if link && !links {
			continue
		}
		if !wantDir {
			// No filtering.
		} else if link {
			// We need to know if the symlink points to a directory.
			// This requires an extra syscall, as [Config.ReadDir2] on the parent directory
			// does not follow symlinks for each of the directory entries.
			// ReadDir is somewhat wasteful here, as we only want its error result,
			// but we could try to reuse its result as per the TODO in [expander.glob].
			if _, err := e.readDir2(ps.Join(fullDir, name)); err != nil {
				continue
			}
		} else if !mode.IsDir() {
			// Not a symlink nor a directory.
			continue
		}
		if matcher(name) {
			match(pathJoin2(ps.Separator(), dir, name), link)
		}
	}
	return nil
}

// ReadFields splits and returns n fields from s, like the "read" shell builtin.
// If raw is set, backslash escape sequences are not interpreted.
//
// The config specifies shell expansion options; nil behaves the same as an
// empty config.
func ReadFields(cfg *Config, s string, n int, raw bool) []string {
	e := newExpander(cfg)
	defer e.release()

	// Decode the line, where a backslash escapes the next character unless raw.
	type char struct {
		r   rune
		esc bool
	}
	chars := make([]char, 0, len(s))
	esc := false
	for _, r := range s {
		if r == '\\' && !raw && !esc {
			esc = true
			continue
		}
		chars = append(chars, char{r, esc})
		esc = false
	}
	isIFS := func(c char) bool { return !c.esc && e.ifsRune(c.r) }
	isSpace := func(c char) bool { return !c.esc && e.ifsWhitespace(c.r) }
	skipSpace := func(cs []char) []char {
		for len(cs) > 0 && isSpace(cs[0]) {
			cs = cs[1:]
		}
		return cs
	}
	text := func(cs []char) string {
		sb := e.strBuilder()
		sb.Grow(len(cs))
		for _, c := range cs {
			sb.WriteRune(c.r)
		}
		return sb.String()
	}
	// word extracts the next field like Bash: it skips leading IFS
	// whitespace, takes the characters up to an IFS character, and
	// consumes that delimiter along with any IFS whitespace around it.
	word := func(cs []char) ([]char, []char) {
		cs = skipSpace(cs)
		i := 0
		for i < len(cs) && !isIFS(cs[i]) {
			i++
		}
		w, cs := cs[:i], cs[i:]
		if len(cs) > 0 {
			if isSpace(cs[0]) {
				cs = skipSpace(cs)
				if len(cs) > 0 && isIFS(cs[0]) {
					cs = skipSpace(cs[1:])
				}
			} else {
				cs = skipSpace(cs[1:])
			}
		}
		return w, cs
	}

	var fields []string
	var w []char
	if n < 0 {
		for len(skipSpace(chars)) > 0 {
			w, chars = word(chars)
			fields = append(fields, text(w))
		}
		return fields
	}
	for range n - 1 {
		w, chars = word(chars)
		fields = append(fields, text(w))
	}
	// Like Bash, the last field is the rest of the line without leading or
	// trailing IFS whitespace, unless it holds a single word, in which
	// case a delimiter following it is dropped as well.
	chars = skipSpace(chars)
	if w, rest := word(chars); len(rest) == 0 {
		chars = w
	} else {
		for len(chars) > 0 && isSpace(chars[len(chars)-1]) {
			chars = chars[:len(chars)-1]
		}
	}
	return append(fields, text(chars))
}
