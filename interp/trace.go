package interp

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// tracer prints expressions like a shell would do if its
// options '-o' is set to either 'xtrace' or its shorthand, '-x'.
type tracer struct {
	buf     bytes.Buffer // the current line, without its "+ " prefix
	printer *syntax.Printer
	output  io.Writer
}

func (r *Runner) tracer() *tracer {
	if !r.opts[optXTrace] {
		return nil
	}
	return &tracer{printer: syntax.NewPrinter(), output: r.stderr}
}

// string adds s to the current line if tracer is non-nil.
func (t *tracer) string(s string) {
	if t != nil {
		t.buf.WriteString(s)
	}
}

func (t *tracer) stringf(f string, a ...any) {
	if t != nil {
		fmt.Fprintf(&t.buf, f, a...)
	}
}

// expr adds the source of x to the current line if tracer is non-nil.
func (t *tracer) expr(x syntax.Node) {
	if t == nil {
		return
	}
	if err := t.printer.Print(&t.buf, x); err != nil {
		panic(err)
	}
}

// newLineFlush prints the current line and starts a new one.
func (t *tracer) newLineFlush() {
	if t == nil {
		return
	}
	fmt.Fprintf(t.output, "+ %s\n", t.buf.Bytes())
	t.buf.Reset()
}

// quoteBash quotes s as a single Bash word.
// Null bytes are dropped, as Bash strings cannot hold them.
func quoteBash(s string) string {
	qs, err := syntax.Quote(strings.ReplaceAll(s, "\x00", ""), syntax.LangBash)
	if err != nil { // should never happen
		panic(err)
	}
	return qs
}

// call prints the fields of a command, each quoted as a separate Bash word.
func (t *tracer) call(fields []string) {
	if t == nil {
		return
	}
	for i, field := range fields {
		if i > 0 {
			t.string(" ")
		}
		t.string(quoteBash(field))
	}
}
