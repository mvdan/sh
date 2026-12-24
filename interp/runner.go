// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/internal"
	"mvdan.cc/sh/v3/internal/arithm"
	"mvdan.cc/sh/v3/pattern"
	"mvdan.cc/sh/v3/syntax"
)

const (
	// shellReplyPS3Var, or PS3, is a special variable in Bash used by the select command,
	// while the shell is awaiting for input. the default value is [shellDefaultPS3]
	shellReplyPS3Var = "PS3"
	// shellDefaultPS3, or #?, is PS3's default value
	shellDefaultPS3 = "#? "
	// shellReplyVar, or REPLY, is a special variable in Bash that is used to store the result of
	// the select command or of the read command, when no variable name is specified
	shellReplyVar = "REPLY"
)

// cmdSubstWriter collects the output of a command substitution, which may
// be written concurrently or after it is done, such as by background jobs.
// Once a write fails, such as over the limits in [expand], every runner
// within it stops; see [Runner.stop].
type cmdSubstWriter struct {
	parent *cmdSubstWriter // the enclosing command substitution, if any
	failed atomic.Bool

	mu sync.Mutex
	w  io.Writer // [io.Discard] once the substitution is done
}

func (cw *cmdSubstWriter) Write(p []byte) (int, error) {
	return cw.write(func(w io.Writer) (int, error) { return w.Write(p) })
}

// WriteString avoids copying s, as builtins like echo write strings.
func (cw *cmdSubstWriter) WriteString(s string) (int, error) {
	return cw.write(func(w io.Writer) (int, error) { return io.WriteString(w, s) })
}

func (cw *cmdSubstWriter) write(fn func(io.Writer) (int, error)) (int, error) {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	n, err := fn(cw.w)
	if err != nil {
		cw.failed.Store(true)
	}
	return n, err
}

func (r *Runner) fillExpandConfig(ctx context.Context) {
	r.ectx = ctx
	r.ecfg = &expand.Config{
		Env: expandEnv{r},
		CmdSubst: func(w io.Writer, cs *syntax.CmdSubst) error {
			r.reportBgStart(0) // runs arbitrary shell code
			if nw, ok := w.(internal.NestingWriter); ok {
				// The expansion's nesting is on the Go stack too,
				// including for the expansion of a $(<file) path.
				nesting := nw.Nesting()
				r.stmtDepth += nesting
				defer func() { r.stmtDepth -= nesting }()
			}
			switch len(cs.Stmts) {
			case 0: // nothing to do
				return nil
			case 1: // $(<file)
				word := catShortcutArg(cs.Stmts[0])
				if word == nil {
					break
				}
				// The caller reports an error expanding the path.
				path, err := expand.Literal(r.ecfg, word)
				if err != nil {
					return err
				}
				// Like Bash, a file which cannot be opened only sets
				// the exit status to 1, and read errors are ignored.
				r.lastExpandExit = exitStatus{}
				f, err := r.open(ctx, path, os.O_RDONLY, 0)
				if _, ok := err.(*os.PathError); ok {
					r.errf("%v\n", err)
					r.lastExpandExit.code = 1
					return nil
				} else if err != nil {
					return err
				}
				io.Copy(w, f)
				f.Close()
				return nil
			}
			r2 := r.subshell(false)
			cw := &cmdSubstWriter{parent: r.cmdSubst, w: w}
			r2.stdout, r2.cmdSubst = cw, cw
			r2.stmts(ctx, cs.Stmts)
			r2.exitSubshell()
			cw.mu.Lock()
			cw.w = io.Discard // w may be reused once we return
			cw.mu.Unlock()
			r.lastExpandExit = r2.exit
			if r2.exit.fatalExit {
				r.exit = r2.exit // surface fatal errors immediately
				return r2.exit.err
			}
			return nil
		},
		ProcSubst: func(ps *syntax.ProcSubst) (string, error) {
			if ps.Op == syntax.CmdInTemp { // zsh's =(...)
				return "", fmt.Errorf("unsupported")
			}
			if len(ps.Stmts) == 0 {
				return "", nil // like Bash, expand to nothing
			}

			psf, err := r.procSubstHandler(r.handlerCtx(ctx, handlerKindProcSubst, ps.OpPos), ps.Op)
			if err != nil {
				return "", err
			}
			r.procSubsts.add(psf)

			r2 := r.bgSubshell()
			// Nothing may ever open the process substitution,
			// so it is only waited on while it may still be used.
			openCtx, cancel := context.WithCancel(ctx)
			r.hold(cancelCloser(cancel), nil)
			stdout := r.baseStdio.stdout
			// TODO: note that `man bash` mentions that `wait` only waits for the last
			// process substitution as long as it is $!; the logic here would mean we wait for all of them.
			bg := r.newBgProc()
			bg.procSubst = true
			r.bgProcs = append(r.bgProcs, bg)
			r.bgJobs.Go(func() {
				defer func() {
					*bg.exit = r2.exit
					close(bg.done)
				}()
				defer r2.releaseHolds(0)
				defer func() {
					r.procSubsts.remove(psf)
					if psf.Cleanup == nil {
						return
					}
					if err := psf.Cleanup(); err != nil {
						r.errf("cleaning up process substitution: %v\n", err)
					}
				}()
				f, err := psf.OpenSubshell(openCtx)
				if err != nil {
					r.errf("cannot open process substitution: %v\n", err)
					return
				}
				defer func() {
					if err := f.Close(); err != nil {
						r.errf("closing process substitution: %v\n", err)
					}
				}()
				switch ps.Op {
				case syntax.CmdIn:
					r2.stdout = f
				case syntax.CmdOut:
					stdin, err := newStdinFile(f)
					if err != nil {
						r.errf("cannot use process substitution as stdin: %v\n", err)
						return
					}
					r2.stdin = stdin
					r2.stdout = stdout
				default:
					// Should only happen if we forgot a case above.
					panic(fmt.Sprintf("unexpected process substitution operator: %q", ps.Op))
				}
				r2.dropUnusedHolds(len(r2.holds))
				r2.stmts(ctx, ps.Stmts)
				r2.exitSubshell()
			})
			return psf.Path, nil
		},
	}
	r.updateExpandOpts()
}

// catShortcutArg checks if a statement is of the form "$(<file)". The redirect
// word is returned if there's a match, and nil otherwise.
func catShortcutArg(stmt *syntax.Stmt) *syntax.Word {
	if stmt.Cmd != nil || stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Disown {
		return nil
	}
	if len(stmt.Redirs) != 1 {
		return nil
	}
	redir := stmt.Redirs[0]
	if redir.Op != syntax.RdrIn {
		return nil
	}
	return redir.Word
}

func (r *Runner) updateExpandOpts() {
	if r.opts[optNoGlob] {
		r.ecfg.ReadDir2 = nil
	} else {
		r.ecfg.ReadDir2 = func(s string) ([]fs.DirEntry, error) {
			return r.readDirHandler(r.handlerCtx(r.ectx, handlerKindReadDir, todoPos), s)
		}
	}
	r.ecfg.GlobStar = r.opts[optGlobStar]
	r.ecfg.DotGlob = r.opts[optDotGlob]
	r.ecfg.NoCaseGlob = r.opts[optNoCaseGlob]
	r.ecfg.NullGlob = r.opts[optNullGlob]
	r.ecfg.NoUnset = r.opts[optNoUnset]
	r.ecfg.ExtGlob = r.opts[optExtGlob]
}

func (r *Runner) expandErr(err error) {
	if err == nil || r.exit.fatalExit {
		// A fatal error, such as from a handler, is reported by [Runner.Run].
		return
	}
	fmt.Fprintln(r.stderr, err)
	_, unsetParam := errors.AsType[expand.UnsetParameterError](err)
	_, fatal := errors.AsType[internal.FatalError](err)
	switch {
	case unsetParam:
		// Like in Bash, ${x?} and nounset exit a non-interactive shell.
		r.exit.code = 1
		r.exit.exiting = true
		r.exit.aborting = true
	case fatal, errors.Is(err, errReadOnly):
		// Others abandon the current commands, including an expansion
		// which assigns to a read-only variable, like ${i=3} or $((i=3)).
		r.exit.discard()
	}
}

// arithm evaluates an arithmetic expression, reporting any error, which is
// returned too.
func (r *Runner) arithm(expr syntax.ArithmExpr) (int, error) {
	n, err := expand.Arithm(r.ecfg, expr)
	if err != nil && r.arithmErr(err) {
		// Unlike an expansion, the arithmetic command ((i=3)) and let
		// fail without exiting the shell when evaluating the expression.
		r.exit.code = 1
	}
	return n, err
}

// arithmErr reports an arithmetic error, returning false if it abandons
// the current commands like an expansion error.
func (r *Runner) arithmErr(err error) bool {
	_, expandErr := errors.AsType[internal.ArithmExpandError](err)
	_, fatal := errors.AsType[internal.FatalError](err)
	if expandErr || fatal {
		// Expanding a word like ${x:?msg} fails like in any expansion,
		// as does an error in a subscript like a[1/0].
		r.expandErr(err)
		return false
	}
	r.errf("%v\n", err)
	return true
}

// arithmCmd is like [Runner.arithm] for an arithmetic command like ((expr))
// or a C-style for loop, whose expression follows double-quote rules.
func (r *Runner) arithmCmd(expr syntax.ArithmExpr) int {
	if err := arithm.CheckQuotes(expr); err != nil {
		r.errf("%v\n", err)
		r.exit.code = 1
		return 0
	}
	n, _ := r.arithm(expr)
	return n
}

// subscript evaluates the subscript of an indexed array element, like i+1
// in a[i+1]=x. Like in Bash, an error doing so abandons the current commands.
func (r *Runner) subscript(expr syntax.ArithmExpr) (int, error) {
	n, err := expand.Arithm(r.ecfg, expr)
	err = internal.Fatal(err)
	r.expandErr(err)
	return n, err
}

func (r *Runner) fields(words ...*syntax.Word) []string {
	strs, err := expand.Fields(r.ecfg, words...)
	r.expandErr(err)
	return strs
}

func (r *Runner) literal(word *syntax.Word) string {
	str, err := expand.Literal(r.ecfg, word)
	r.expandErr(err)
	return str
}

func (r *Runner) assignWord(word *syntax.Word) string {
	str, err := expand.AssignValue(r.ecfg, word)
	r.expandErr(err)
	return str
}

func (r *Runner) document(word *syntax.Word) string {
	str, err := expand.Document(r.ecfg, word)
	r.expandErr(err)
	return str
}

func (r *Runner) pattern(word *syntax.Word) string {
	str, err := expand.Pattern(r.ecfg, word)
	r.expandErr(err)
	return str
}

// expandEnviron exposes [Runner]'s variables to the expand package.
type expandEnv struct {
	r *Runner
}

var _ expand.WriteEnviron = expandEnv{}

func (e expandEnv) Get(name string) expand.Variable {
	return e.r.lookupVar(name)
}

func (e expandEnv) Set(name string, vr expand.Variable) error {
	return e.r.setVarIn(name, vr, declPlain)
}

func (e expandEnv) Each(fn func(name string, vr expand.Variable) bool) {
	e.r.writeEnv.Each(fn)
}

var _ expand.WriteEnviron = (*overlayEnviron)(nil)

var todoPos syntax.Pos // for handlerCtx callers where we don't yet have a position

func (r *Runner) handlerCtx(ctx context.Context, kind handlerKind, pos syntax.Pos) context.Context {
	hc := HandlerContext{
		runner:         r,
		kind:           kind,
		Env:            &overlayEnviron{parent: r.writeEnv},
		Dir:            r.Dir,
		Pos:            pos,
		Stdout:         r.stdout,
		Stderr:         r.stderr,
		LastExitStatus: int(r.lastExit.code),
	}
	if r.stdin != nil { // do not leave hc.Stdin as a typed nil
		hc.Stdin = r.stdin
	}
	return context.WithValue(ctx, handlerCtxKey{}, hc)
}

func (r *Runner) out(s string) {
	io.WriteString(r.stdout, s)
}

func (r *Runner) outf(format string, a ...any) {
	fmt.Fprintf(r.stdout, format, a...)
}

func (r *Runner) errf(format string, a ...any) {
	fmt.Fprintf(r.stderr, format, a...)
}

// unsupported reports syntax which only other language variants support.
func (r *Runner) unsupported() {
	r.errf("unsupported\n")
	r.exit.code = 1
	if r.opts[optErrExit] && !r.noErrExit {
		r.exit.exiting = true // as compound commands skip errexit
	}
}

// loopVarErr fails a for or select loop which could not assign its variable.
func (r *Runner) loopVarErr(err error) {
	r.exit.code = 1
	if errors.Is(err, errReadOnly) && r.opts[optErrExit] {
		r.exit.exiting = true // like Bash, even where errexit is ignored
	}
}

func (r *Runner) stop(ctx context.Context) bool {
	if r.exit.returning || r.exit.exiting {
		return true
	}
	for cw := r.cmdSubst; cw != nil; cw = cw.parent {
		if cw.failed.Load() {
			return true
		}
	}
	if err := ctx.Err(); err != nil {
		r.exit.fatal(err)
		return true
	}
	if r.opts[optNoExec] {
		return true
	}
	return false
}

// maxStmtDepth is the maximum number of nested statements.
// Each nested call counted by [maxCallDepth] may itself nest many statements,
// such as a recursive function with a deeply nested body.
const maxStmtDepth = 10_000

func (r *Runner) stmt(ctx context.Context, st *syntax.Stmt) {
	if r.stop(ctx) {
		return
	}
	if r.stmtDepth >= maxStmtDepth {
		r.exit.fatal(fmt.Errorf("statement nesting is deeper than %d levels", maxStmtDepth))
		return
	}
	r.stmtDepth++
	defer func() { r.stmtDepth-- }()
	r.exit = exitStatus{}
	if st.Disown || st.Coprocess { // zsh's &| or &!, or mksh's |&
		r.unsupported()
	} else if st.Background {
		r2 := r.bgSubshell()
		r2.bgJobs = new(sync.WaitGroup)
		st2 := *st
		st2.Background = false
		// Bash only negates the status of a pipeline it waits for,
		// but it ignores errexit within any negated one.
		st2.Negated = false
		r2.noErrExit = r2.noErrExit || st.Negated
		r2.jobStmt = bgJobStmt
		bg := r.newBgProc()
		parent, stopAfter := ctx, func() bool { return false }
		if r.jobsCtx != nil {
			// The job outlives the statement, keeping only its values.
			parent = context.WithoutCancel(ctx)
		}
		bgCtx, cancel := context.WithCancelCause(parent)
		if r.jobsCtx != nil {
			// Like the SIGHUP which Bash sends its jobs when its terminal hangs up.
			stopAfter = context.AfterFunc(r.jobsCtx, func() { cancel(killSignal(1)) })
			r2.jobsCtx = nil // nested jobs follow the job which started them
		}
		bg.stmt, bg.cancel = &st2, cancel
		bg.num = 1
		for _, prev := range slices.Backward(r.bgProcs) {
			if !prev.procSubst {
				bg.num = prev.num + 1
				break
			}
		}
		// A plain command call may amount to starting exactly one external
		// program, in which case $! expands to its real PID like in other
		// shells, which fork background statements as child processes.
		// Only the default exec handler reports a started program; custom
		// call or exec handlers may run commands in arbitrary ways.
		if ce, ok := st.Cmd.(*syntax.CallExpr); ok && len(ce.Args) > 0 &&
			r.execHandlerIsDefault && r.callHandler == nil {
			bg.started = make(chan int, 1)
			r2.bgStarted = bg.started
		}
		r.bgProcs = append(r.bgProcs, bg)
		r.bgJobs.Go(func() {
			r2.Run(bgCtx, &st2)
			r2.reportBgStart(0) // in case we didn't get to start a program
			r2.exitSubshell()
			r2.releaseHolds(0)
			if sig, ok := context.Cause(bgCtx).(killSignal); ok {
				r2.exit = exitStatus{code: 128 + uint8(sig)} // like Bash
			}
			*bg.exit = r2.exit
			close(bg.done)
			// The jobs started within this one, including those of its
			// subshells, follow its context; release it once they are done.
			// As each of them waits in turn, this covers all descendants.
			r2.bgJobs.Wait()
			stopAfter()
			cancel(nil)
		})
	} else {
		r.stmtSync(ctx, st)
	}
	r.lastExit = r.exit
}

// stmtHold is a file opened by a redirection, or a process substitution which
// may still be opened, shared by its statement, by exec, and by background
// subshells. The last user to release it closes it.
type stmtHold struct {
	users  atomic.Int32
	closer io.Closer

	// file is the stdin, stdout, or stderr value which uses the hold,
	// or nil to always keep it, as process substitutions are opened by path.
	file any
}

func (h *stmtHold) acquire() { h.users.Add(1) }

func (h *stmtHold) release() {
	if h.users.Add(-1) == 0 {
		h.closer.Close()
	}
}

// cancelCloser lets a process substitution be held like a file.
type cancelCloser context.CancelFunc

func (c cancelCloser) Close() error { c(); return nil }

// hold records a new hold for the current statement.
func (r *Runner) hold(closer io.Closer, file any) *stmtHold {
	h := &stmtHold{closer: closer, file: file}
	h.acquire()
	r.holds = append(r.holds, h)
	return h
}

// releaseHolds releases the holds recorded since there were n of them,
// as their statement is done.
func (r *Runner) releaseHolds(n int) {
	for _, h := range r.holds[n:] {
		h.release()
	}
	r.holds = slices.Delete(r.holds, n, len(r.holds))
}

// inheritedHolds returns the holds a subshell inherits, including exec's.
func (r *Runner) inheritedHolds() []*stmtHold {
	if len(r.keptFiles) == 0 {
		return slices.Clip(r.holds)
	}
	return slices.Concat(r.holds, r.keptFiles)
}

// bgSubshell creates a background subshell which holds what it inherits
// until it calls [Runner.releaseHolds] with zero.
func (r *Runner) bgSubshell() *Runner {
	r2 := r.subshell(true)
	// Its own list, as the parent releases its holds while the subshell runs.
	r2.holds = slices.Clone(r2.holds)
	for _, h := range r2.holds {
		h.acquire()
	}
	return r2
}

// dropUnusedHolds releases the holds before index n which a background
// subshell does not use as stdin, stdout, or stderr, so that e.g. a FIFO's
// reader can see EOF, and returns how many are left.
func (r *Runner) dropUnusedHolds(n int) int {
	kept := r.holds[:0]
	for _, h := range r.holds[:n] {
		switch {
		case h.file == nil,
			!reflect.ValueOf(h.file).Comparable(), // comparing it could panic
			h.file == any(r.stdin), h.file == any(r.stdout), h.file == any(r.stderr):
			kept = append(kept, h)
		default:
			h.release()
		}
	}
	r.holds = slices.Delete(r.holds, len(kept), n)
	return len(kept)
}

// execStarted closes [Runner.execHolds] once a program started with the given
// streams inherits them, like a forking shell, so that e.g. a pipe's reader
// sees EOF in time.
func (r *Runner) execStarted(stdin io.Reader, stdout, stderr io.Writer) {
	for _, h := range r.execHolds {
		// Unless shared, e.g. with a process substitution.
		// Closing an [os.File] again on release is a no-op.
		if h.users.Load() != 1 {
			continue
		}
		// A middleware which replaced a stream, such as to capture output,
		// may use the file after calling the next handler.
		if r.execHandlerIsDefault || h.file == any(stdin) || h.file == any(stdout) || h.file == any(stderr) {
			h.closer.Close()
		}
	}
	r.execHolds = nil
}

// reportBgStart is called by a background subshell once we first know whether
// its statement amounts to starting exactly one external program, with its
// process ID, or with zero when that is not the case. No-op for any other
// runner, or when called again. See [Runner.bgStarted].
//
// The parent shell blocks on this report when expanding $!, and we must never
// delay it noticeably nor deadlock with it, so a zero report must happen
// before any operation which could block indefinitely or run arbitrary user
// code, as the call sites explain: expanding a command substitution, calling
// a custom handler, or opening a redirection file, given that e.g. a FIFO
// opened for writing blocks until a reader opens the other end.
func (r *Runner) reportBgStart(pid int) {
	if r.bgStarted != nil {
		r.bgStarted <- pid
		r.bgStarted = nil
	}
}

// isCompound reports whether cm is a compound command other than a subshell,
// `[[`, or `((`, or an `&&` or `||` list. Its status comes from the commands within it.
func isCompound(cm syntax.Command) bool {
	switch cm := cm.(type) {
	case *syntax.Block, *syntax.IfClause, *syntax.WhileClause,
		*syntax.ForClause, *syntax.CaseClause, *syntax.TimeClause:
		return true
	case *syntax.BinaryCmd:
		return cm.Op == syntax.AndStmt || cm.Op == syntax.OrStmt
	}
	return false
}

func (r *Runner) stmtSync(ctx context.Context, st *syntax.Stmt) {
	job := r.jobStmt
	r.jobStmt = 0
	// Like Bash, only run the ERR trap if it was set before the command ran,
	// and skip it for a background job's or pipeline element's own status.
	errTrap := r.trapErr != "" && job == 0
	oldStdio := r.stdio
	n := len(r.holds)
	defer func() { r.releaseHolds(n) }()
	var files []*stmtHold // excluding process substitutions, for exec
	if len(st.Redirs) > 0 {
		r.reportBgStart(0) // opening a file may block
	}
	for _, rd := range st.Redirs {
		h, err := r.redir(ctx, rd)
		if err != nil {
			if !r.exit.fatalExit {
				// A fatal error from a handler is reported by [Runner.Run].
				r.errf("%v\n", err)
			}
			r.exit.code = 1
			break
		}
		if h != nil {
			files = append(files, h)
		}
	}
	if job == bgJobStmt {
		// The job's own redirections may replace what it inherited.
		n = r.dropUnusedHolds(n)
	}
	ran := r.exit.ok() && st.Cmd != nil
	if ran {
		if _, ok := st.Cmd.(*syntax.CallExpr); ok {
			for _, h := range files {
				// Rather than copied by goroutines while the program runs.
				if f, ok := h.closer.(*os.File); ok && h.file == any(f) {
					r.execHolds = append(r.execHolds, h)
				}
			}
		}
		oldNoErrExit := r.noErrExit
		r.noErrExit = oldNoErrExit || st.Negated
		r.cmd(ctx, st.Cmd)
		r.noErrExit = oldNoErrExit
		r.execHolds = nil
	}
	if r.exit.exiting || r.exit.returning {
		// Like in Bash, exit, return, and abandoning the current commands
		// skip a negation, the ERR trap, and errexit.
	} else if st.Negated {
		if r.exit.ok() {
			r.exit.code = 1
		} else {
			r.exit.clear()
		}
	} else if ran && isCompound(st.Cmd) {
		// Like in Bash, a failed command within already ran the ERR trap
		// and errexit, unless it was exempt from them.
	} else if !r.exit.ok() && !r.noErrExit {
		if errTrap {
			r.trapCallback(ctx, r.trapErr, "error")
		}
		// If the "errexit" option is set and a command failed, exit the shell. Exceptions:
		//
		//   conditions (if <cond>, while <cond>, etc)
		//   part of && or || lists; excluded via isCompound above
		//   preceded by !; excluded above
		if r.opts[optErrExit] && !r.exit.returning {
			// A return within the ERR trap leaves errexit to the caller.
			r.exit.exiting = true
		}
	}
	if r.keepRedirs {
		// The exec builtin made this statement's redirections apply to the
		// shell itself, so don't undo them, and give it a hold on their files.
		r.keepRedirs = false
		for _, h := range files {
			h.acquire()
		}
		r.keptFiles = append(r.keptFiles, files...)
	} else if len(st.Redirs) > 0 {
		r.stdio = oldStdio
	}
}

// exitSubshell cleans up once a subshell is done, without exiting its parent
// unless there was a fatal error.
func (r *Runner) exitSubshell() {
	r.exit.exiting = r.exit.fatalExit
	r.exit.aborting = false
	r.exit.discarding = false
	r.exit.returning = false // a return only exits the subshell
	r.closeKeptFiles()
}

// closeKeptFiles closes the files kept open by "exec", as the shell exits.
// A background subshell which inherited one keeps it open until it is done.
func (r *Runner) closeKeptFiles() {
	for _, h := range r.keptFiles {
		h.release()
	}
	r.keptFiles = nil
}

func (r *Runner) cmd(ctx context.Context, cm syntax.Command) {
	if r.stop(ctx) {
		return
	}

	trace := r.tracer()

	switch cm := cm.(type) {
	case *syntax.Block:
		r.stmts(ctx, cm.Stmts)
	case *syntax.Subshell:
		r2 := r.subshell(false)
		r2.stmts(ctx, cm.Stmts)
		r2.exitSubshell()
		r.exit = r2.exit
	case *syntax.CallExpr:
		// Build new slices, to not modify the caller's AST
		// nor the slices in the alias map.
		args := cm.Args
		for i := 0; i < len(args); {
			if !r.opts[optExpandAliases] {
				break
			}
			als, ok := r.alias[args[i].Lit()]
			if !ok {
				break
			}
			args = slices.Concat(args[:i], als.args, args[i+1:])
			if !als.blank {
				break
			}
			i += len(als.args)
		}
		r.lastExpandExit = exitStatus{}
		fields := r.fields(args...)
		if len(fields) == 0 {
			for _, as := range cm.Assigns {
				name := as.Name.Value
				prev := r.lookupVar(name)
				name, vr, err := r.assignVal(name, prev, as, "")
				if err == nil {
					err = r.setVar(name, vr)
				}
				if err != nil {
					// Like Bash, an assignment error such as writing to a
					// read-only variable abandons the current commands.
					r.exit.discard()
					break
				}

				if trace == nil {
					continue
				}

				// Strangely enough, it seems like Bash prints original
				// source for arrays, but the expanded value otherwise.
				// We do the same for element assignments like `x[i]=y`,
				// and unlike bash, we print the entire value in `x+=y`.
				if as.Array != nil || as.Index != nil {
					trace.expr(as)
				} else if as.Value != nil {
					trace.stringf("%s=%s", name, quoteBash(vr.String()))
				}
				trace.newLineFlush()
			}
			// If interpreting the last expansion like $(foo) failed,
			// and the expansion and assignments otherwise succeeded,
			// we need to surface that last exit code.
			if r.exit.ok() {
				r.exit = r.lastExpandExit
			}
			break
		}

		origEnv := r.writeEnv
		var temp *overlayEnviron
		if len(cm.Assigns) > 0 {
			temp = r.prefixAssigns(cm.Assigns)
			r.writeEnv = temp
		}

		trace.call(fields)
		trace.newLineFlush()

		r.call(ctx, cm.Args[0].Pos(), fields, temp)
		r.writeEnv = origEnv
	case *syntax.BinaryCmd:
		switch cm.Op {
		case syntax.AndStmt, syntax.OrStmt:
			oldNoErrExit := r.noErrExit
			r.noErrExit = true
			r.stmt(ctx, cm.X)
			r.noErrExit = oldNoErrExit
			if r.exit.ok() == (cm.Op == syntax.AndStmt) {
				r.stmt(ctx, cm.Y)
			}
		case syntax.Pipe, syntax.PipeAll:
			pr, pw, err := newPipe()
			if err != nil {
				r.exit.fatal(err) // not being able to create a pipe is rare but critical
				return
			}
			left := cm.X
			if cm.Op == syntax.PipeAll {
				left = withStderrToStdout(left)
			}
			r2 := r.subshell(true)
			r2.loopDepth = r.loopDepth
			r2.stdout = pw
			handed := r.execHolds // when running a pipeline element
			r.execHolds = nil
			var wg sync.WaitGroup
			wg.Go(func() {
				r2.pipeElem(ctx, left, pw, nil)
				r2.exitSubshell()
			})
			if r.opts[optLastPipe] {
				// Like Bash, the shell holds its stdin while the command runs.
				oldIn := r.stdin
				r.stdin = pr
				r.stmt(ctx, cm.Y)
				r.stdin = oldIn
				pr.Close()
			} else {
				// Like Bash, the last command runs in a subshell too,
				// so `cmd | read x` does not set x in the current shell.
				r3 := r.subshell(false)
				r3.loopDepth = r.loopDepth
				r3.stdin = pr
				r3.pipeElem(ctx, cm.Y, pr, handed)
				r3.exitSubshell()
				r.exit = r3.exit
				// Its background jobs are not the parent shell's,
				// but keep waiting on any process substitutions it started.
				// Forget those which finished, to not grow without bound.
				r.pipeProcSubsts = slices.DeleteFunc(r.pipeProcSubsts, isDone)
				for _, bg := range r3.bgProcs {
					if bg.procSubst {
						r.pipeProcSubsts = append(r.pipeProcSubsts, bg.done)
					}
				}
				r.pipeProcSubsts = append(r.pipeProcSubsts, r3.pipeProcSubsts...)
			}
			wg.Wait()
			if r.opts[optPipeFail] && !r2.exit.ok() && r.exit.ok() {
				r.exit = r2.exit
			}
			if r2.exit.fatalExit {
				r.exit.fatal(r2.exit.err) // surface fatal errors immediately
			}
		}
	case *syntax.IfClause:
		// Iterate over the elif and else clauses rather than recursing,
		// as a long chain of them could otherwise overflow the stack.
		for {
			oldNoErrExit := r.noErrExit
			r.noErrExit = true
			r.stmts(ctx, cm.Cond)
			r.noErrExit = oldNoErrExit

			if r.exit.ok() {
				r.stmts(ctx, cm.Then)
				break
			}
			r.exit.clear()
			if cm = cm.Else; cm == nil || r.stop(ctx) {
				break
			}
		}
	case *syntax.WhileClause:
		if cm.Braces || cm.Short { // zsh's alternate forms
			r.unsupported()
			break
		}
		// The status is that of the last body command run, or zero.
		var body exitStatus
		for !r.stop(ctx) {
			oldNoErrExit := r.noErrExit
			r.noErrExit = true
			// Like in Bash, the condition is part of the loop.
			broken := r.loopStmtsBroken(ctx, cm.Cond)
			r.noErrExit = oldNoErrExit
			if broken {
				break
			}
			if r.exit.ok() == cm.Until {
				if !r.exit.returning && !r.exit.exiting {
					r.exit = body
				}
				break
			}
			broken = r.loopStmtsBroken(ctx, cm.Do)
			body = r.exit
			if broken {
				break
			}
		}
	case *syntax.ForClause:
		if cm.Foreach || cm.Short { // zsh's alternate forms
			r.unsupported()
			break
		}
		switch y := cm.Loop.(type) {
		case *syntax.WordIter:
			if y.Name == nil || y.Lparen.IsValid() { // e.g. zsh's multi-name for loops, or for i (words)
				r.unsupported()
				break
			}
			name := y.Name.Value
			items := r.Params // for i; do ...

			inToken := y.InPos.IsValid()
			if inToken {
				items = r.fields(y.Items...) // for i in ...; do ...
			}

			if cm.Select {
				ps3 := cmp.Or(r.envGet(shellReplyPS3Var), shellDefaultPS3)

				// Like Bash, never prompt without any words.
				for menu := true; len(items) > 0; {
					if menu {
						// display menu
						for i, word := range items {
							r.errf("%d) %v\n", i+1, word)
						}
						menu = false
					}
					r.errf("%s", ps3)

					line, err := r.readLine(ctx, true, '\n', -1)
					if err != nil {
						r.errf("\n")
						r.exit.code = 1
						break
					}
					if len(line) == 0 {
						menu = true // no reply; show the menu again
						continue
					}

					reply := string(line)
					r.setVarString(shellReplyVar, reply)

					value := ""
					if c, _ := strconv.Atoi(reply); c > 0 && c <= len(items) {
						value = items[c-1]
					}
					if err := r.setVarString(name, value); err != nil {
						r.loopVarErr(err)
						break
					}

					// execute commands until break or return is encountered
					if r.loopStmtsBroken(ctx, cm.Do) {
						break
					}
				}
				break
			}

			for _, field := range items {
				var err error
				if vr := r.lookupVar(name); vr.Kind != expand.NameRef {
					err = r.setVar(name, expand.Variable{Set: true, Exported: vr.Exported, Kind: expand.String, Str: field})
				} else {
					// Like Bash, a nameref refers to each word in turn.
					err = r.setNameRef(name, vr, field, false)
				}
				if err != nil {
					r.loopVarErr(err)
					break
				}
				trace.stringf("for %s in", y.Name.Value)
				if inToken {
					for _, item := range y.Items {
						trace.string(" ")
						trace.expr(item)
					}
				} else {
					trace.string(` "$@"`)
				}
				trace.newLineFlush()
				if r.loopStmtsBroken(ctx, cm.Do) {
					break
				}
			}
		case *syntax.CStyleLoop:
			if y.Init != nil {
				r.arithmCmd(y.Init)
			}
			// The status is that of the last body command run, or zero,
			// unless evaluating an expression fails.
			var body exitStatus
			for r.exit.ok() {
				if y.Cond != nil && r.arithmCmd(y.Cond) == 0 {
					if r.exit.ok() {
						r.exit = body
					}
					break
				}
				if r.loopStmtsBroken(ctx, cm.Do) || r.stop(ctx) {
					break
				}
				body, r.exit = r.exit, exitStatus{}
				if y.Post != nil {
					r.arithmCmd(y.Post)
				}
			}
		}
	case *syntax.RepeatClause: // only with zsh
		r.unsupported()
	case *syntax.FuncDecl:
		if cm.Name == nil { // e.g. zsh's anonymous or multi-name functions
			r.unsupported()
			break
		}
		r.setFunc(cm.Name.Value, cm.Body)
	case *syntax.ArithmCmd:
		if cm.Unsigned { // mksh's ((# expr))
			r.unsupported()
			break
		}
		r.exit.oneIf(r.arithmCmd(cm.X) == 0)
	case *syntax.LetClause:
		if trace != nil {
			trace.string("let")
			for _, expr := range cm.Exprs {
				trace.stringf(" %s", r.letArgString(trace.printer, expr))
			}
			trace.newLineFlush()
		}
		r.letClause(cm.Exprs)
	case *syntax.CaseClause:
		if slices.ContainsFunc(cm.Items, func(ci *syntax.CaseItem) bool {
			return ci.Op == syntax.ResumeKorn // mksh's and zsh's ;|
		}) {
			r.unsupported()
			break
		}
		trace.string("case ")
		trace.expr(cm.Word)
		trace.string(" in")
		trace.newLineFlush()
		str := r.literal(cm.Word)
		runNext := false // whether the previous item ended with ";&"
		for _, ci := range cm.Items {
			if !runNext && !slices.ContainsFunc(ci.Patterns, func(word *syntax.Word) bool {
				return r.match(r.pattern(word), str)
			}) {
				continue
			}
			r.stmts(ctx, ci.Stmts)
			switch ci.Op {
			case syntax.Fallthrough: // ";&" runs the next item unconditionally
				runNext = true
			case syntax.Resume: // ";;&" resumes matching
				runNext = false
			default: // ";;" or the last item stop
				return
			}
		}
	case *syntax.TestClause:
		if r.bashTest(ctx, cm.X, false) == "" && r.exit.ok() {
			// to preserve exit status code 2 for regex errors, etc
			r.exit.code = 1
		}
	case *syntax.DeclClause:
		// Like Bash, the arguments are expanded and assigned outside of
		// the temporary environment, which only provides the values of
		// the variables it holds.
		var temp *overlayEnviron
		if len(cm.Assigns) > 0 {
			temp = r.prefixAssigns(cm.Assigns)
		}
		r.declClause(ctx, cm.Variant.Value, cm.Args, temp)
	case *syntax.TimeClause:
		start := time.Now()
		if cm.Stmt != nil {
			r.stmt(ctx, cm.Stmt)
		}
		posix := cm.PosixFormat || cm.DashDash.IsValid()
		format := "%s\t%s\n"
		if posix {
			format = "%s %s\n"
		} else {
			r.outf("\n")
		}
		real := time.Since(start)
		r.outf(format, "real", elapsedString(real, posix))
		// TODO: can we do these?
		r.outf(format, "user", elapsedString(0, posix))
		r.outf(format, "sys", elapsedString(0, posix))
	default:
		// Should only happen if we forgot a case above.
		r.errf("unhandled command node: %T\n", cm)
		r.exit.code = 1
	}
}

// printDeclare prints a declare command which recreates a variable,
// like Bash's `declare -p`.
// Values are quoted differently than in Bash,
// and associative array keys are sorted.
func (r *Runner) printDeclare(name string, vr expand.Variable) {
	flags := vr.Flags()
	if flags == "" {
		flags = "-"
	}
	r.outf("declare -%s %s", flags, name)
	if !vr.IsSet() {
		r.out("\n")
		return
	}
	switch vr.Kind {
	case expand.Indexed:
		r.out("=(")
		for i, v := range vr.List {
			if i > 0 {
				r.out(" ")
			}
			idx := i
			if vr.Indexes != nil {
				idx = vr.Indexes[i]
			}
			r.outf("[%d]=%s", idx, quoteBash(v))
		}
		r.out(")\n")
	case expand.Associative:
		r.out("=(")
		sep := ""
		for _, k := range slices.Sorted(maps.Keys(vr.Map)) {
			r.outf("%s[%s]=%s", sep, quoteBash(k), quoteBash(vr.Map[k]))
			sep = " "
		}
		r.out(")\n")
	default:
		r.outf("=%s\n", quoteBash(vr.Str))
	}
}

// listDecls lists variables like Bash's declaration builtins when given no names.
// The local builtin lists the local variables of the current function.
func (r *Runner) listDecls(local bool, modes []string, valType, declQuery string) {
	switch {
	case declQuery == "-f":
		// TODO: list all functions; "declare -F" is not supported at all yet.
		return
	case !local && len(modes) == 0 && valType == "" && declQuery == "":
		// TODO: list variables and functions like Bash's `set` builtin.
		return
	}
	names := make(map[string]string) // normalized to original names
	for name := range r.writeEnv.Each {
		if syntax.ValidName(name) {
			names[r.writeEnv.normalize(name)] = name
		}
	}
	for _, name := range slices.Sorted(maps.Values(names)) {
		if local && !r.writeEnv.localInFunc(name) {
			continue
		}
		vr := r.lookupVar(name)
		if !vr.Declared() {
			continue
		}
		if !local && !declMatches(vr, modes, valType) {
			continue
		}
		r.printDeclare(name, vr)
	}
}

// declMatches reports whether a declaration builtin with no names lists a variable.
// Like Bash, -a and -A require an array type, and the other attributes
// match any variable which has any of them.
func declMatches(vr expand.Variable, modes []string, valType string) bool {
	switch valType {
	case "-a":
		if vr.Kind != expand.Indexed {
			return false
		}
	case "-A":
		if vr.Kind != expand.Associative {
			return false
		}
	case "-n":
		modes = append(slices.Clip(modes), valType)
	}
	if len(modes) == 0 {
		return true
	}
	for _, mode := range modes {
		switch {
		case mode == "-x" && vr.Exported,
			mode == "-r" && vr.ReadOnly,
			mode == "-n" && vr.Kind == expand.NameRef:
			return true
		}
	}
	return false
}

func (r *Runner) trapCallback(ctx context.Context, callback, name string) {
	if callback == "" {
		return // nothing to do
	}
	if r.trap != nil {
		return // don't recurse, as that could lead to cycles
	}

	p := syntax.NewParser()
	// Like Bash, parse the callback when the trap runs, not when it is set.
	file, err := p.Parse(strings.NewReader(callback), name+" trap")
	if err != nil {
		r.errf(name+"trap: %v\n", err)
		// ignore errors in the callback
		return
	}
	oldExit, oldLastExit := r.exit, r.lastExit
	r.trap = &trapState{
		exit:      exitStatus{code: r.exit.code, err: r.exit.err},
		callDepth: r.callDepth,
	}
	defer func() { r.trap = nil }()
	r.lastExit = r.trap.exit
	// Run the trap with a clear status, so that it runs as the shell exits,
	// and so that exit, return, and errexit within it take effect.
	r.exit = exitStatus{}
	r.scriptStmts(ctx, file.Stmts)
	if r.exit.aborting && !oldExit.fatalExit {
		// Like Bash, an error exits with the status from before the trap.
		oldExit.exiting = true
	} else if (r.exit.exiting || r.exit.returning) && !oldExit.fatalExit {
		return // keep the trap's own status, like Bash
	}
	r.exit, r.lastExit = oldExit, oldLastExit
}

// pipeElem runs a pipeline element holding its end of the pipe,
// which a nested pipeline hands to its last element.
func (r *Runner) pipeElem(ctx context.Context, st *syntax.Stmt, end io.Closer, handed []*stmtHold) {
	n := len(r.holds)
	h := r.hold(end, end)
	if pipeElemInLoop(st) {
		r.execHolds = append(handed, h)
	} else {
		r.loopDepth = 0
	}
	r.jobStmt = pipeElemStmt
	r.stmt(ctx, st)
	r.releaseHolds(n)
}

// withStderrToStdout returns a copy of the statement before a |&,
// with the 2>&1 it implies after its own redirections, like Bash.
// In a pipeline like `a | b |& c`, only b gets it.
func withStderrToStdout(st *syntax.Stmt) *syntax.Stmt {
	st2 := *st
	if x, ok := st.Cmd.(*syntax.BinaryCmd); ok && (x.Op == syntax.Pipe || x.Op == syntax.PipeAll) {
		x2 := *x
		x2.Y = withStderrToStdout(x.Y)
		st2.Cmd = &x2
	} else {
		st2.Redirs = append(slices.Clip(st.Redirs), dupStderrToStdout)
	}
	return &st2
}

var dupStderrToStdout = &syntax.Redirect{
	Op:   syntax.DplOut,
	N:    &syntax.Lit{Value: "2"},
	Word: &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: "1"}}},
}

// pipeElemInLoop reports whether a pipeline element keeps the enclosing loop.
// Like in Bash, a simple command does, so that break or continue only end
// its subshell, whereas a compound command like { break; } does not.
func pipeElemInLoop(st *syntax.Stmt) bool {
	switch cm := st.Cmd.(type) {
	case *syntax.CallExpr:
		return true
	case *syntax.BinaryCmd: // the elements of a longer pipeline
		return cm.Op == syntax.Pipe || cm.Op == syntax.PipeAll
	}
	return false
}

// prefixAssigns returns a temporary environment for a command's prefix
// assignments. Like in Bash, a function sees it as its caller's scope,
// and each assignment after the first expands within it.
func (r *Runner) prefixAssigns(assigns []*syntax.Assign) *overlayEnviron {
	parent := r.writeEnv
	temp := &overlayEnviron{parent: parent, kind: scopeTemp}
	r.writeEnv = temp
	for _, as := range assigns {
		// The temporary variable starts from the string value,
		// so that x+=y appends and arrays are replaced.
		name, prev := r.resolveName(as.Name.Value)
		scalar := expand.Variable{Set: prev.IsSet(), Kind: expand.String, Str: prev.String()}
		name, vr, err := r.assignVal(name, scalar, as, "")
		if err == errAbandoned {
			break
		} else if err != nil {
			continue
		}
		vr.Exported = true // always exported
		// Like Bash, report any error and run the command anyway.
		r.varErr(temp.set(name, vr))
	}
	r.writeEnv = parent
	return temp
}

func (r *Runner) flattenAssigns(args []*syntax.Assign) iter.Seq[*syntax.Assign] {
	return func(yield func(*syntax.Assign) bool) {
		for _, as := range args {
			// Convert "declare $x" into "declare value".
			// Don't use syntax.Parser here, as we only want the basic
			// splitting by '='.
			if as.Name != nil {
				if !yield(as) {
					return
				}
				continue
			}
			for _, field := range r.fields(as.Value) {
				if !yield(fieldAssign(field)) {
					return
				}
			}
		}
	}
}

// fieldAssign splits an expanded field like "name=value" into an assignment,
// or a naked one if there is no "=".
func fieldAssign(field string) *syntax.Assign {
	name, val, ok := strings.Cut(field, "=")
	as := &syntax.Assign{Name: &syntax.Lit{Value: name}}
	if !ok {
		as.Naked = true
	} else {
		as.Value = expandedWord(val)
	}
	return as
}

// letClause evaluates the expressions of a let clause.
func (r *Runner) letClause(exprs []syntax.ArithmExpr) {
	var val int
	for _, expr := range exprs {
		var err error
		if val, err = r.arithm(expr); err != nil {
			break // like Bash, stop at the first error
		}
	}
	r.exit.oneIf(val == 0)
}

// declClause runs a declaration clause like `declare -x name=value`,
// where temp holds the variables of its prefix assignments, if any.
func (r *Runner) declClause(ctx context.Context, variant string, args []*syntax.Assign, temp *overlayEnviron) {
	scope := declPlain
	named := false
	var modes []string
	valType := ""
	declQuery := "" // "-f" or "-p" for query mode
	switch variant {
	case "declare", "typeset":
		// When used in a function, "declare" acts as "local"
		// unless the "-g" option is used.
		if r.inFunc {
			scope = declLocal
		}
	case "local":
		if !r.inFunc {
			r.errf("local: can only be used in a function\n")
			r.exit.code = 1
			return
		}
		scope = declLocal
	case "export":
		modes = append(modes, "-x")
	case "readonly":
		modes = append(modes, "-r")
	case "nameref":
		valType = "-n"
	}
	flagsDone := false
	for as := range r.flattenAssigns(args) {
		if r.stop(ctx) {
			return // like Bash, an error abandons the rest
		}
		// Like Bash, flags are only parsed before the first name,
		// and "--" ends them, so that a name may start with a dash.
		if !flagsDone && as.Name.Value == "--" {
			flagsDone = true
			continue
		}
		if fp := (flagParser{remaining: []string{as.Name.Value}, plus: true}); !flagsDone && fp.more() {
			for fp.more() {
				switch flag := fp.flag(); flag {
				case "-x", "-r":
					modes = append(modes, flag)
				case "-a", "-A", "-n":
					valType = flag
				case "-g":
					scope = declGlobal
				case "-f", "-p":
					declQuery = flag
				default:
					r.errf("declare: invalid option %q\n", flag)
					r.exit.code = 2
					return
				}
			}
			continue
		}
		named, flagsDone = true, true
		name := as.Name.Value
		if !syntax.ValidName(name) {
			arg := name
			if !as.Naked {
				arg += "=" + r.literal(as.Value)
			}
			r.exit.code = r.invalidIdent(variant, arg)
			continue
		}
		if declQuery == "-f" {
			// declare -f name: print function definition.
			// Bash silently returns exit 1 for missing functions.
			if body := r.Funcs[name]; body != nil {
				r.outf("%s()\n", name)
				syntax.NewPrinter().Print(r.stdout, body)
				r.out("\n")
			} else {
				r.exit.code = 1
			}
			continue
		}
		vr, inTemp := temp.own(name)
		if !inTemp {
			vr = r.lookupVar(name)
		}
		if declQuery == "-p" {
			// declare -p name: print variable with attributes.
			if !vr.Declared() {
				r.errf("declare: %s: not found\n", name)
				r.exit.code = 1
				continue
			}
			r.printDeclare(name, vr)
			continue
		}
		if inTemp {
			// Like Bash, a temporary variable is discarded with its
			// environment, unless it is exported, made read-only, or
			// declared as a local variable which starts from its value.
			if len(modes) == 0 && scope != declLocal {
				continue
			}
		} else if as.Naked && valType != "-n" {
			// Attributes apply to the variable a nameref refers to.
			name, vr = r.resolveName(name)
		}
		// Like Bash, a new local variable starts without a value,
		// inheriting only the export attribute.
		newLocal := scope == declLocal && !inTemp && !r.writeEnv.localInFunc(name)
		if newLocal {
			vr = expand.Variable{Exported: vr.Exported}
		}
		if as.Naked {
			switch {
			case valType == "-n":
				// A nameref without a target yet; assigning to it
				// sets the target.
				vr.Kind, vr.Str = expand.NameRef, ""
			case valType == "-a" || valType == "-A":
				var err error
				if vr, err = r.convertKind(name, vr, valType); err != nil {
					r.exit.code = 1
					continue
				}
			case newLocal || !vr.Declared():
				// Like Bash, declare a string variable without a value.
				vr.Kind = expand.String
			case inTemp:
				// Keep the temporary value.
			default:
				vr.Kind = expand.KeepValue
			}
		} else {
			var err error
			if name, vr, err = r.assignVal(name, vr, as, valType); err != nil {
				r.exit.code = 1
				continue
			}
		}
		if vr.Kind == expand.NameRef && vr.Str != "" {
			if r.checkNameRefTarget(variant, name, vr.Str, false) != nil {
				r.exit.code = 1
				continue
			}
		}
		for _, mode := range modes {
			switch mode {
			case "-x":
				vr.Exported = true
			case "-r":
				vr.ReadOnly = true
			}
		}
		if err := r.setVarIn(name, vr, scope); err != nil {
			r.varErr(fmt.Errorf("%s: %w", variant, err))
			r.exit.code = 1
		}
	}
	if !named {
		r.listDecls(variant == "local", modes, valType, declQuery)
	}
}

// letArgString reproduces one expression of a let clause as bash would print it
// when tracing, that is, as the single quoted word that bash's let receives.
func (r *Runner) letArgString(printer *syntax.Printer, expr syntax.ArithmExpr) string {
	if word, ok := expr.(*syntax.Word); ok {
		return quoteBash(r.literal(word))
	}
	// The printer only prints an arithmetic expression as part of a parent node,
	// so print a let clause holding just this expression and drop the keyword.
	// The keyword borrows the expression's position to stay on the same line.
	var sb strings.Builder
	if err := printer.Print(&sb, &syntax.LetClause{
		Let:   expr.Pos(),
		Exprs: []syntax.ArithmExpr{expr},
	}); err != nil { // should never happen
		panic(err)
	}
	return strings.TrimPrefix(sb.String(), "let ")
}

func (r *Runner) match(pat, name string) bool {
	matcher, err := internal.ExtendedPatternMatcher(pat, pattern.EntireString|pattern.ExtendedOperators)
	if err != nil {
		// A malformed pattern simply does not match, like in bash.
		// Any other error, such as an unsupported extended pattern, is reported.
		if _, ok := errors.AsType[*pattern.SyntaxError](err); !ok {
			r.expandErr(err)
		}
		return false
	}
	return matcher(name)
}

func elapsedString(d time.Duration, posix bool) string {
	if posix {
		return fmt.Sprintf("%.2f", d.Seconds())
	}
	mins := int(d.Minutes())
	sec := math.Mod(d.Seconds(), 60.0)
	return fmt.Sprintf("%dm%.3fs", mins, sec)
}

func (r *Runner) stmts(ctx context.Context, stmts []*syntax.Stmt) {
	for _, stmt := range stmts {
		r.stmt(ctx, stmt)
	}
}

// scriptStmts runs the statements of a script, such as a file or the
// argument to eval. Bash reads and runs a script one line at a time, and an
// error such as assigning to a read-only variable abandons the commands
// being run without exiting the shell, so we skip the rest of the line
// and resume at the next one. With errexit, the shell exits instead.
func (r *Runner) scriptStmts(ctx context.Context, stmts []*syntax.Stmt) {
	for i := 0; i < len(stmts); i++ {
		r.stmt(ctx, stmts[i])
		if !r.endDiscard() {
			continue
		}
		// Only a separator lets the next statement start on the same line.
		for i+1 < len(stmts) && stmts[i].Semicolon.IsValid() &&
			stmts[i+1].Pos().Line() == stmts[i].Semicolon.Line() {
			i++
		}
	}
}

// endDiscard stops abandoning commands after an error, reporting whether
// the shell carries on rather than exit; see [Runner.scriptStmts].
func (r *Runner) endDiscard() bool {
	if !r.exit.discarding {
		return false
	}
	r.exit.discarding = false
	if r.opts[optErrExit] {
		return false
	}
	r.exit.exiting = false
	return true
}

// stdinString sets stdin to a pipe which reads s.
func (r *Runner) stdinString(s string) (*stmtHold, error) {
	pr, pw, err := newPipe()
	if err != nil {
		return nil, err
	}
	// We write to the pipe in a new goroutine,
	// as pipe writes may block once the buffer gets full.
	go func() {
		io.WriteString(pw, s)
		pw.Close()
	}()
	r.stdin = pr
	return r.hold(pr, pr), nil
}

// hdocQuotedDelim reports whether a here-document delimiter word is quoted,
// as in "<<'EOF'" or "<<\EOF", which makes its body literal.
// Keep in sync with unquotedWordBytes in the syntax package.
func hdocQuotedDelim(word *syntax.Word) bool {
	for _, wp := range word.Parts {
		switch wp := wp.(type) {
		case *syntax.Lit:
			if strings.Contains(wp.Value, "\\") {
				return true
			}
		case *syntax.SglQuoted, *syntax.DblQuoted:
			return true
		}
	}
	return false
}

// hdocWord returns a here-document body, or one of its lines, as a string.
// A quoted delimiter, as in "<<'EOF'", makes the body literal,
// in which case the parser only gives us literal parts.
func (r *Runner) hdocWord(word *syntax.Word, quoted bool) string {
	if quoted {
		return word.Lit()
	}
	return r.document(word)
}

// hdocString returns the body of a here-document as a string.
func (r *Runner) hdocString(rd *syntax.Redirect) string {
	if rd.Hdoc == nil {
		return "" // an empty here-document
	}
	quoted := hdocQuotedDelim(rd.Word)
	if rd.Op != syntax.DashHdoc {
		return r.hdocWord(rd.Hdoc, quoted)
	}
	// Strip the leading tabs from each line.
	var buf strings.Builder
	var cur []syntax.WordPart
	flushLine := func() {
		buf.WriteString(r.hdocWord(&syntax.Word{Parts: cur}, quoted))
		cur = cur[:0]
	}
	for _, wp := range rd.Hdoc.Parts {
		lit, ok := wp.(*syntax.Lit)
		if !ok {
			cur = append(cur, wp)
			continue
		}
		first := true
		for part := range strings.SplitSeq(lit.Value, "\n") {
			if !first {
				flushLine()
				buf.WriteByte('\n')
			}
			first = false
			if len(cur) == 0 { // not after an expansion or escaped newline
				part = strings.TrimLeft(part, "\t")
			}
			cur = append(cur, &syntax.Lit{Value: part})
		}
	}
	flushLine()
	return buf.String()
}

// hdocNeedsNewline reports whether a here-document body was cut short
// in the middle of a line, by EOF or by a closing backquote.
// Keep in sync with the copy in the syntax package's printer.
func hdocNeedsNewline(rd *syntax.Redirect) bool {
	if rd.Hdoc == nil || rd.ClosePos.IsValid() {
		return false
	}
	lit, ok := rd.Hdoc.Parts[len(rd.Hdoc.Parts)-1].(*syntax.Lit)
	return !ok || !strings.HasSuffix(lit.Value, "\n")
}

// redir applies a redirection, returning a hold on the file it opened, if any.
func (r *Runner) redir(ctx context.Context, rd *syntax.Redirect) (*stmtHold, error) {
	// Note that Hdoc is nil for an empty here-document.
	if rd.Op == syntax.Hdoc || rd.Op == syntax.DashHdoc {
		hdoc := r.hdocString(rd)
		if hdocNeedsNewline(rd) {
			// Like Bash, end a body cut short by EOF or a backquote with a newline.
			hdoc += "\n"
		}
		return r.stdinString(hdoc)
	}

	orig := &r.stdout
	if rd.N != nil {
		switch rd.N.Value {
		case "0":
			// Note that the input redirects below always use stdin (0)
			// because we don't support anything else right now.
		case "1":
			// The default for the output redirects below.
		case "2":
			orig = &r.stderr
		default:
			return nil, fmt.Errorf("unsupported redirect fd: %v", rd.N.Value)
		}
	}
	arg := r.literal(rd.Word)
	switch rd.Op {
	case syntax.WordHdoc:
		return r.stdinString(arg + "\n")
	case syntax.DplOut:
		switch arg {
		case "1":
			*orig = r.stdout
		case "2":
			*orig = r.stderr
		case "-":
			*orig = io.Discard // closing the output writer
		default:
			return nil, fmt.Errorf("unhandled %v arg: %q", rd.Op, arg)
		}
		return nil, nil
	case syntax.RdrIn, syntax.RdrOut, syntax.AppOut,
		syntax.RdrAll, syntax.AppAll:
		// done further below
	case syntax.DplIn:
		switch arg {
		case "-":
			r.stdin = nil // closing the input file
		default:
			return nil, fmt.Errorf("unhandled %v arg: %q", rd.Op, arg)
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("unhandled redirect op: %v", rd.Op)
	}
	// Like Bash on systems without these files, duplicate the shell's streams.
	var out io.Writer
	var hold *stmtHold
	switch fd := devFD(arg); {
	case rd.Op == syntax.RdrIn:
		if fd == 0 && r.stdin != nil {
			return nil, nil
		}
		f, err := r.open(ctx, arg, os.O_RDONLY, 0o666)
		if err != nil {
			return nil, err
		}
		stdin, err := newStdinFile(f)
		if err != nil {
			return nil, err
		}
		r.stdin = stdin
		return r.hold(f, stdin), nil
	case fd == 1:
		out = r.stdout
	case fd == 2:
		out = r.stderr
	default:
		mode := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if rd.Op == syntax.AppOut || rd.Op == syntax.AppAll {
			mode = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		f, err := r.open(ctx, arg, mode, 0o666)
		if err != nil {
			return nil, err
		}
		out, hold = f, r.hold(f, f)
	}
	switch rd.Op {
	case syntax.RdrOut, syntax.AppOut:
		*orig = out
	case syntax.RdrAll, syntax.AppAll:
		r.stdout, r.stderr = out, out
	}
	return hold, nil
}

// devFD returns the file descriptor which a path like /dev/stdout
// or /dev/fd/3 refers to, or -1 if it refers to none.
func devFD(path string) int {
	switch path {
	case "/dev/stdin":
		return 0
	case "/dev/stdout":
		return 1
	case "/dev/stderr":
		return 2
	}
	if s, ok := strings.CutPrefix(path, "/dev/fd/"); ok {
		if fd, err := strconv.Atoi(s); err == nil && fd >= 0 {
			return fd
		}
	}
	return -1
}

func (r *Runner) loopStmtsBroken(ctx context.Context, stmts []*syntax.Stmt) bool {
	r.loopDepth++
	defer func() { r.loopDepth-- }()
	for _, stmt := range stmts {
		r.stmt(ctx, stmt)
		if r.contnEnclosing > 0 {
			r.contnEnclosing--
			return r.contnEnclosing > 0
		}
		if r.breakEnclosing > 0 {
			r.breakEnclosing--
			return true
		}
	}
	return false
}

// call runs a simple command, where temp holds the variables of its
// prefix assignments, if any.
func (r *Runner) call(ctx context.Context, pos syntax.Pos, args []string, temp *overlayEnviron) {
	if r.stop(ctx) {
		return
	}
	if r.callHandler != nil {
		var err error
		args, err = r.callHandler(r.handlerCtx(ctx, handlerKindCall, pos), args)
		if err != nil {
			// handler's custom fatal error
			r.exit.fatal(err)
			return
		}
	}
	name := args[0]
	if body := r.Funcs[name]; body != nil {
		r.execHolds = nil  // the files may be used after any program they start
		r.reportBgStart(0) // not one external program
		if !r.enterCall(name, &r.callDepth) {
			return
		}
		// stack them to support nested func calls
		oldParams := r.Params
		r.Params = args[1:]
		oldInFunc := r.inFunc
		r.inFunc = true
		oldLoopDepth := r.loopDepth
		r.loopDepth = 0

		// Functions run in a nested scope.
		origEnv := r.writeEnv
		r.writeEnv = &overlayEnviron{parent: r.writeEnv, kind: scopeFunc}

		// Without errtrace, the ERR trap is not inherited by functions,
		// and it is restored afterward unless the function set a new one.
		oldErr := r.trapErr
		errTrace := r.opts[optErrTrace]
		if !errTrace {
			r.trapErr = ""
		}

		r.stmt(ctx, body)

		if !errTrace && r.trapErr == "" {
			r.trapErr = oldErr
		}
		r.writeEnv = origEnv

		r.Params = oldParams
		r.inFunc = oldInFunc
		r.loopDepth = oldLoopDepth
		r.callDepth--
		r.exit.returning = false
		return
	}
	if r.isBuiltin(name) {
		r.execHolds = nil
		r.reportBgStart(0) // not one external program
		exiting := r.exit.exiting
		exit := r.builtin(ctx, pos, name, args[1:], temp)
		if r.exit.exiting && !exiting {
			// An expansion error within the builtin, like in the subscript
			// of `unset 'a[1/0]'`, abandons the line or exits the shell.
			return
		}
		r.exit = exit
		return
	}
	r.exec(ctx, pos, args)
}

// maxCallDepth is the maximum number of nested function calls and sourced files,
// similar to FUNCNEST in Bash and Zsh. Nested eval calls are limited separately.
const maxCallDepth = 1000

// enterCall increments depth, or reports false along with
// a fatal error if [maxCallDepth] is reached.
func (r *Runner) enterCall(name string, depth *int) bool {
	if *depth >= maxCallDepth {
		r.exit.fatal(fmt.Errorf("%s: maximum nesting level exceeded (%d)", name, maxCallDepth))
		return false
	}
	*depth++
	return true
}

func (r *Runner) exec(ctx context.Context, pos syntax.Pos, args []string) {
	r.exit.fromHandlerError(r.execHandler(r.handlerCtx(ctx, handlerKindExec, pos), args))
}

func (r *Runner) open(ctx context.Context, path string, flags int, mode os.FileMode) (io.ReadWriteCloser, error) {
	// The path of an active process substitution is opened by its own
	// handler; for example, the named pipes created by the default handler
	// can only be opened directly via [os.OpenFile].
	if open := r.procSubsts.lookup(path); open != nil {
		return open(ctx, flags)
	}
	if path == "/dev/null" {
		// Not every filesystem has one, such as on Windows or a virtual one.
		return openDevNull(flags)
	}
	if fd := devFD(path); fd >= 0 {
		// Such as `source /dev/stdin`; redirections are handled by [Runner.redir].
		// Never open the files of the process, which are not the shell's.
		if fd == 0 && flags == os.O_RDONLY && r.stdin != nil {
			return readNopCloser{r.stdin}, nil
		}
		return nil, &os.PathError{Op: "open", Path: path, Err: errors.New("bad file descriptor")}
	}

	mode &^= r.umask // like bash, apply the shell's umask to created files
	f, err := r.openHandler(r.handlerCtx(ctx, handlerKindOpen, todoPos), path, flags, mode)
	// TODO: support wrapped PathError returned from openHandler.
	switch err.(type) {
	case nil:
		return f, nil
	case *os.PathError: // reported by the caller, if at all
	default: // handler's custom fatal error
		r.exit.fatal(err)
	}
	return nil, err
}

// openDevNull opens the null device, which is NUL on Windows.
func openDevNull(flag int) (io.ReadWriteCloser, error) {
	// Truncating NUL fails under Wine, which reports it as existing with O_CREATE,
	// and on Windows without O_CREATE; see https://go.dev/issue/71752.
	f, err := os.OpenFile(os.DevNull, flag&^os.O_TRUNC, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// readNopCloser reads from the shell's stdin, which it must not close.
type readNopCloser struct{ io.Reader }

func (readNopCloser) Write([]byte) (int, error) { return 0, os.ErrInvalid }
func (readNopCloser) Close() error              { return nil }

func (r *Runner) stat(ctx context.Context, name string) (fs.FileInfo, error) {
	path := absPath(r.Dir, name)
	return r.statHandler(r.handlerCtx(ctx, handlerKindStat, todoPos), path, true)
}

func (r *Runner) lstat(ctx context.Context, name string) (fs.FileInfo, error) {
	path := absPath(r.Dir, name)
	return r.statHandler(r.handlerCtx(ctx, handlerKindStat, todoPos), path, false)
}

func (r *Runner) access(ctx context.Context, name string, mode AccessMode) error {
	path := absPath(r.Dir, name)
	return r.accessHandler(r.handlerCtx(ctx, handlerKindAccess, todoPos), path, mode)
}
