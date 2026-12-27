// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

package interp_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/internal/testenv"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// runnerRunTimeout is the context timeout used by any tests calling [Runner.Run].
// The timeout saves us from hangs or burning too much CPU if there are bugs.
// All the test cases are designed to be inexpensive and stop in a very short
// amount of time, so 5s should be plenty even for busy machines.
const runnerRunTimeout = 5 * time.Second

// runCtx returns a context with the [runnerRunTimeout] deadline,
// cancelled when the test finishes.
func runCtx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), runnerRunTimeout)
	t.Cleanup(cancel)
	return ctx
}

// Some program which should be in $PATH. Needs to run before runTests is
// initialized (so an init function wouldn't work), because runTest uses it.
var pathProg = func() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}()

func parse(tb testing.TB, parser *syntax.Parser, src string) *syntax.File {
	if parser == nil {
		parser = syntax.NewParser()
	}
	file, err := parser.Parse(strings.NewReader(src), "")
	if err != nil {
		tb.Fatalf("parse error in %q: %v", src, err)
	}
	return file
}

func BenchmarkRun(b *testing.B) {
	b.ReportAllocs()

	src := `
echo a b c d
echo ./$foo/etc $(echo foo bar)
foo="bar"
x=y :
fn() {
	local a=b
	for i in 1 2 3; do
		echo $i | cat
	done
}
[[ $foo == bar ]] && fn
echo a{b,c}d *.go
let i=(2 + 3)
`
	file := parse(b, nil, src)
	r, err := interp.New()
	if err != nil {
		b.Fatal(err)
	}
	ctx := b.Context()

	for b.Loop() {
		r.Reset()
		if err := r.Run(ctx, file); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("GOSH_PROG") != "" {
		switch cmd := os.Getenv("GOSH_CMD"); cmd {
		case "exit_0":
			os.Exit(0)
		case "exit_5":
			os.Exit(5)
		case "print_ok":
			fmt.Printf("exec ok\n")
			os.Exit(0)
		case "print_fail":
			fmt.Printf("exec fail\n")
			os.Exit(1)
		case "pid_and_hang":
			fmt.Println(os.Getpid())
			time.Sleep(time.Hour)
			os.Exit(0)
		case "interrupt_exit":
			// Print "ready" once interrupts are handled, and "trapped" on one.
			sigs := make(chan os.Signal, 1)
			signal.Notify(sigs, os.Interrupt)
			fmt.Println("ready")
			<-sigs
			fmt.Println("trapped")
			os.Exit(0)
		case "interrupt_ignore":
			signal.Ignore(os.Interrupt)
			fmt.Println("ready")
			time.Sleep(time.Hour)
			os.Exit(0)
		case "foo_null_bar":
			fmt.Println("foo\x00bar")
			os.Exit(0)
		case "lookpath":
			_, err := exec.LookPath(pathProg)
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			fmt.Printf("%s found\n", pathProg)
			os.Exit(0)
		}
		r := strings.NewReader(os.Args[1])
		file, err := syntax.NewParser().Parse(r, "")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		runner, err := interp.New(
			interp.StdIO(os.Stdin, os.Stdout, os.Stderr),
			interp.ExecHandlers(testExecHandler),
		)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ctx := context.Background()
		if err := runner.Run(ctx, file); err != nil {
			if es, ok := errors.AsType[interp.ExitStatus](err); ok {
				os.Exit(int(es))
			}

			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	if canExec {
		prog, err := os.Executable()
		if err != nil {
			panic(err)
		}
		os.Setenv("GOSH_PROG", prog)
	}

	defer testenv.TestMainSetup()()

	os.Setenv("INTERP_GLOBAL", "value")

	// Double check that env vars on Windows are case insensitive.
	if runtime.GOOS == "windows" {
		os.Setenv("mixedCase_INTERP_GLOBAL", "value")
	} else {
		os.Setenv("MIXEDCASE_INTERP_GLOBAL", "value")
	}

	os.Setenv("PATH_PROG", pathProg)

	// To print env vars. Only a builtin on Windows.
	if runtime.GOOS == "windows" {
		os.Setenv("ENV_PROG", "cmd /c set")
	} else {
		os.Setenv("ENV_PROG", "env")
	}

	m.Run()
}

// concBuffer wraps a [bytes.Buffer] in a mutex so that concurrent writes
// to it don't upset the race detector.
type concBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *concBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *concBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

type runTest struct {
	in, want string
}

// runTestGroup holds the cases for one feature, so that a case's subtest
// is named after its group and index, like "printf/#03".
type runTestGroup struct {
	name  string
	cases []runTest
}

var runTests = []runTestGroup{
	{"noop", []runTest{
		{"", ""},
		{"true", ""},
		{":", ""},
		{"exit", ""},
		{"exit 0", ""},
		{"{ :; }", ""},
		{"(:)", ""},
	}},
	{"help", []runTest{
		{"help -s pwd", "pwd: pwd [-LP]\n"},
		{"help -d true", "true - Return a successful result.\n"},
		// -d takes precedence over -m, which takes precedence over -s
		{"help -ds true", "true - Return a successful result.\n"},
		{"help -dm true", "true - Return a successful result.\n"},
		{"help -sm true", "NAME\n    true - Return a successful result.\n\nSYNOPSIS\n    true\n\nDESCRIPTION\n    Return a successful result.\n\n #IGNORE bash prints a longer description"},
		{"help -s ec*", "echo: echo [-neE] [arg ...]\n #IGNORE bash prints a `Shell commands matching keyword' header"},
		{"help nosuchthing", "help: no help topics match `nosuchthing'.  Try `help help'.\nexit status 1 #IGNORE bash also suggests man and info"},
		{"help -q", "help: -q: invalid option\nhelp: usage: help [-dms] [pattern ...]\nexit status 2"},
		// a builtin we recognize but do not implement is starred, so that help is
		// an honest statement of what this shell can do
		{"help -s ulimit", "ulimit: ulimit [-SHabcdefiklmnpqrstuvxPRT] [limit]\n"},
		{"help ulimit", "ulimit: ulimit [-SHabcdefiklmnpqrstuvxPRT] [limit]\n    Modify or display shell resource limits.\n    (recognized by this shell but not implemented)\n\n #IGNORE bash implements ulimit"},
	}},
	{"times", []runTest{
		{"times", "0m0.000s 0m0.000s\n0m0.000s 0m0.000s\n #SKIP we report zeros; bash reports real CPU time, which may happen to be zero"},
	}},
	{"umask", []runTest{
		{"umask", "0022\n #SKIP bash starts from the process umask"},
		{"umask 022; umask", "0022\n"},
		{"umask 022; umask -S", "u=rwx,g=rx,o=rx\n"},
		{"umask 022; umask -p", "umask 0022\n"},
		{"umask 022; umask -pS", "umask -S u=rwx,g=rx,o=rx\n"},
		{"umask 077; umask; umask -S", "0077\nu=rwx,g=,o=\n"},
		{"umask 0; umask; umask -S", "0000\nu=rwx,g=rwx,o=rwx\n"},
		{"umask -pS 077; umask", "u=rwx,g=,o=\n0077\n"},
		{"umask -p 077; umask", "0077\n"},
		{"umask -- 077; umask", "0077\n"},
		{"umask 022 077; umask", "0022\n"},
		{"umask 1777; umask", "0777\n"},
		{"umask u=rwx,g=rx,o=; umask", "0027\n"},
		{"umask 022; umask g+w; umask", "0002\n"},
		{"umask 022; umask a-w; umask", "0222\n"},
		{"umask 022; umask =r; umask", "0333\n"},
		{"umask 022; umask +w; umask", "0000\n"},
		{"umask 022; umask o-x,u-r; umask -S", "u=wx,g=rx,o=r\n"},
		{"umask 022; (umask 077; umask); umask", "0077\n0022\n"},
		{"umask 022; f() { umask 077; }; f; umask", "0077\n"},
		{"umask 8", "umask: 8: invalid mode\nexit status 1 #JUSTERR"},
		{"umask 17777", "umask: 17777: invalid mode\nexit status 1 #JUSTERR"},
		{"umask u*", "umask: u*: invalid mode\nexit status 1 #JUSTERR"},
		{"umask u=rq", "umask: u=rq: invalid mode\nexit status 1 #JUSTERR"},
		{"umask u+r-w", "umask: u+r-w: invalid mode\nexit status 1 #IGNORE bash supports chained operators"},
		{"umask -x", "umask: invalid option \"-x\"\nexit status 2 #JUSTERR"},
	}},
	{"lone-dash", []runTest{
		// A lone dash is an operand rather than an invalid option.
		{"umask -; echo $?", "0\n"},
		{"type -", "type: -: not found\nexit status 1"},
		{"jobs -", "jobs: -: no such job\nexit status 1 #JUSTERR"},
		{"shopt -", "shopt: invalid option name \"-\"\nexit status 1 #JUSTERR"},
		{"trap 'echo x' EXIT; trap - EXIT", ""},
		{"set + -o pipefail a; [[ -o pipefail ]] && echo on; echo \"$@\"", "on\na\n"},
		{"set -- + a; echo \"$@\"", "+ a\n"},
		{"set -- x; set -; echo \"$@\"", "x\n"},
		{"set - -e x; printf '<%s>' \"$@\"", "<-e><x>"},
		{"declare -x - a", "declare: `-': not a valid identifier\nexit status 1"},
		{"declare +", "declare: `+': not a valid identifier\nexit status 1"},
	}},
	{"exit-status", []runTest{
		{"exit 1", "exit status 1"},
		{"exit -1", "exit status 255"},
		{"exit 300", "exit status 44"},
		{"false", "exit status 1"},
		{"false foo", "exit status 1"},
		{"! false", ""},
		{"true foo", ""},
		{": foo", ""},
		{"! true", "exit status 1"},
		{"!; echo $?", "1\n"},
		{"false; !\necho $?", "1\n"},
		{"if !; then echo y; else echo n; fi", "n\n"},
		{"! exit 0; echo foo", ""},
		{"! exit 3; echo foo", "exit status 3"},
		{"f() { ! return 0; }; f; echo $?", "0\n"},
		{"! (exit 0); echo $?", "1\n"},
		{"! true || !; echo $?", "1\n"},
		{"false; true", ""},
		{"false; exit", "exit status 1"},
		{"exit; echo foo", ""},
		{"exit 0; echo foo", ""},
		{"printf", "usage: printf format [arguments]\nexit status 2 #JUSTERR"},
		{"break", "break is only useful in a loop\n #JUSTERR"},
		{"continue", "continue is only useful in a loop\n #JUSTERR"},
		{"cd a b", "usage: cd [dir]\nexit status 2 #JUSTERR"},
		{"shift a", "usage: shift [n]\nexit status 2 #JUSTERR"},
		{"set -- a b; shift -1; echo $? $@", "shift: -1: shift count out of range\n1 a b\n"},
		// Shifting past the end fails silently, leaving the parameters alone.
		{"set -- a b; shift 5; echo $? $#; shift 2; echo $? $#; shift; echo $? $#", "1 2\n0 0\n1 0\n"},
		{
			"shouldnotexist",
			"\"shouldnotexist\": executable file not found in $PATH\nexit status 127 #JUSTERR",
		},
		{
			"for i in 1; do continue a; done",
			"usage: continue [n]\nexit status 2 #JUSTERR",
		},
		{
			"for i in 1; do break a; done",
			"usage: break [n]\nexit status 2 #JUSTERR",
		},
		{"false; a=b", ""},
		{"false; false &", ""},
		{
			"GOSH_CMD=exit_0 $GOSH_PROG; echo next",
			"next\n",
		},
		{
			"GOSH_CMD=exit_5 $GOSH_PROG; echo next",
			"next\n",
		},
		{
			"! GOSH_CMD=exit_0 $GOSH_PROG",
			"exit status 1",
		},
		{
			"! GOSH_CMD=exit_5 $GOSH_PROG",
			"",
		},

		// we don't need to follow bash error strings
		{"exit a", "invalid exit status code: \"a\"\nexit status 2 #JUSTERR"},
		{"exit 1 2", "exit: too many arguments\nexit status 2"},
		{"f() { return a; }; f", "invalid return status code: \"a\"\nexit status 2 #JUSTERR"},
		{"exit 1 2\necho next $?", "exit: too many arguments\nnext 2\n"},
		{"exit 1 2; echo same\necho next $?", "exit: too many arguments\nsame\nnext 0\n #IGNORE bash abandons the current command list"},
		{"f() { return 1 2; echo in; }; f\necho next $?", "return: too many arguments\nin\nnext 0\n #IGNORE bash abandons the current command list"},
		{"return 1 2; echo same\necho next $?", "return: can only `return' from a function or sourced script\nsame\nnext 0\n #IGNORE bash abandons the current command list"},
	}},
	{"builtin-errors", []runTest{
		// builtins write their errors to stderr
		{"cd nonexistent 2>/dev/null; echo $?", "1\n"},
		{"cd a b 2>/dev/null; echo $?", "2\n"},
		{"pushd nonexistent 2>/dev/null; echo $?", "1\n"},
		{"popd 2>/dev/null; echo $?", "1\n"},
		{"read -X 2>/dev/null; echo $?", "2\n"},
		{"read -d 2>/dev/null; echo $?", "2\n"},
		{"mapfile -X 2>/dev/null; echo $?", "2\n"},
		{"printf 2>/dev/null; echo $?", "2\n"},
		{"printf % 2>/dev/null; echo $?", "1\n"},
		{"shift x 2>/dev/null; echo $?", "2\n"},
		{"shift -1 2>/dev/null; echo $?", "1\n"},
		{"set -U 2>/dev/null; echo $?", "2\n"},
		{"shopt -s nosuchname 2>/dev/null; echo $?", "1\n"},
		{"declare -B x 2>/dev/null; echo $?", "2\n"},
		{"export 1a 2>/dev/null; echo $?", "1\n"},
		{"local x 2>/dev/null; echo $?", "1\n"},
		{"readonly r=1; unset r 2>/dev/null; echo $?", "1\n"},
		{"type nonexistent 2>/dev/null; echo $?", "1\n"},
		{"command nonexistent 2>/dev/null; echo $?", "127\n"},
		{"source nonexistent 2>/dev/null; echo $?", "1\n"},
		{"eval '(' 2>/dev/null; echo $?", "2\n"},
		{"trap x UNKNOWN 2>/dev/null; echo $?", "1\n"},
		{"kill %9 2>/dev/null; echo $?", "1\n"},
		{"wait %9 2>/dev/null; echo $?", "127\n"},
		{"umask 999 2>/dev/null; echo $?", "1\n"},
		{`getopts a opt -z 2>/dev/null; echo $? "$opt"`, "0 ?\n"},
		{"f() { return x; }; f 2>/dev/null; echo $?", "2\n"},
	}},
	{"echo", []runTest{
		{"echo", "\n"},
		{"echo a b c", "a b c\n"},
		{"echo -n foo", "foo"},
		{`echo -e '\t'`, "\t\n"},
		{`echo -E '\t'`, "\\t\n"},
		{`echo -e 'before\x00after'`, "before\x00after\n"},
		{"echo -x foo", "-x foo\n"},
		{"echo -e -x -e foo", "-x -e foo\n"},
		{`echo -ne 'a\tb'`, "a\tb"},
		{`echo -nx 'a\tb'`, "-nx a\\tb\n"},
		{`echo - -n`, "- -n\n"},
		{`echo -e -E 'a\tb'; echo -eE 'a\tb'; echo -Ee 'a\tb'`, "a\\tb\na\\tb\na\tb\n"},
		{`echo -e 'a\cb' c; echo -e '\c'; echo -e d 'e\c' f; echo -E 'g\c'`, "ad eg\\c\n"},
		{`echo -e '%s' 'a%%b' '%'`, "%s a%%b %\n"},
	}},
	{"printf", []runTest{
		{"printf foo", "foo"},
		{"printf %%", "%"},
		{"printf %", "missing format char\nexit status 1 #JUSTERR"},
		{"printf %; echo foo", "missing format char\nfoo\n #JUSTERR"},
		{"printf %1", "missing format char\nexit status 1 #JUSTERR"},
		{"printf %+", "missing format char\nexit status 1 #JUSTERR"},
		{"printf %B foo", "invalid format char: B\nexit status 1 #JUSTERR"},
		{"printf %12-s foo", "invalid format char: -\nexit status 1 #JUSTERR"},
		{"printf ' %s \n' bar", " bar \n"},
		{"printf '\\A'", "\\A"},
		{"printf %s foo", "foo"},
		{"printf %s", ""},
		{"printf %d,%i 3 4", "3,4"},
		{"printf %d", "0"},
		{"printf %d,%d 010 0x10", "8,16"},
		{"printf %c,%c,%c foo àa", "f,\xc3,\x00"}, // %c prints one byte, like Bash
		{"printf %3s a", "  a"},
		{"printf %3i 1", "  1"},
		{"printf %+i%+d 1 -3", "+1-3"},
		{"printf %-5x 10", "a    "},
		{"printf %02x 1", "01"},
		{"printf 'a% 5s' a", "a    a"},
		{"printf 'nofmt' 1 2 3", "nofmt"},
		{"printf '%d_' 1 2 3", "1_2_3_"},
		{"printf '%02d %02d\n' 1 2 3", "01 02\n03 00\n"},
		{"printf '%.1f|%5.1f|%f|%.0f|%.f' 1.25 1.25 3 2.5 3.5", "1.2|  1.2|3.000000|2|4"},
		{"printf '%+.1f|% .1f|%-6.2f|%06.2f|%f' 1 1 1.5 -1.5", "+1.0| 1.0|1.50  |-01.50|0.000000"},
		{"printf '%.2e|%E|%g|%G|%g|%F' 12345.678 1 1e10 1e-10 0.1 0x10", "1.23e+04|1.000000E+00|1e+10|1E-10|0.1|16.000000"},
		{"printf '%.3d|%5.3d|%05.3d|%.3x|%.0d|%.3i' 5 5 5 10 0 -5", "005|  005|  005|00a||-005"},
		{"printf '%.2s|%5.2s|%-5.2s|%.s|%.9s' abcd abcd abcd abcd abcd", "ab|   ab|ab   ||abcd"},
		{"printf '%.1s|%.3s' àb àbc", "\xc3|àb"}, // counts bytes, like Bash
		{`printf '%5b|%-5b|%.1b|' 'a\tb' ab '\0101b'; printf '%5b|x' 'a\cb'`, "  a\tb|ab   |A|    a"},
		{"printf '%X|%.4X|%08X|%.1f' 255 171 10 0x1.8", "FF|00AB|0000000A|1.5"},
		{"printf %.1.2f 1", "invalid format char: .\nexit status 1 #JUSTERR"},
		{"printf %. 1", "missing format char\nexit status 1 #JUSTERR"},
		{`printf '0%s1' 'a\bc'`, `0a\bc1`},
		{`printf '0%b1' 'a\bc'`, "0a\bc1"},
		{`printf '%b|' '\0101' '\01012' '\101' '\058'; echo -e '\0101'`, "A|A2|A|\x058|A\n"},
		{`printf '\0412|\058'; echo $'\0412|\058'`, "!2|\x058!2|\x058\n"},
		{`printf '%b|' '\0401' '\0400' '\0777'; printf '\401|\400|\777'; echo $'\401|\777'`, "\x01|\x00|\xff|\x01|\x00|\xff\x01|\xff\n"},
		{`echo -e '\101'`, "A\n #IGNORE the echo builtin only supports octal escapes which start with a zero"},
		{`printf '%b|' '\"\?\\'; echo -e '\"\?\\'; printf '\"\?\\'`, "\\\"\\?\\|\\\"\\?\\\n\"?\\"},
		{"printf 'a%bc'", "ac"},
		{`printf '%b|%s\n' 'a\cb' x; printf '[%b]\n' c 'd\c' e f; printf '%s%b' 'g\c' 'h\c'`, "a[c]\n[dg\\ch"},
		{"printf 'before\\x00after'", "before\x00after"},

		// printf escape sequences at end of format string (must not panic)
		{"printf '\\0'", "\x00"},
		{"printf '\\01'", "\x01"},
		{"printf '\\x'", "\\x #IGNORE bash prints a warning to stderr"},
		{"printf 'a\\0'", "a\x00"},
		{"printf '\\\\'", "\\"},
	}},
	{"quotes", []runTest{
		{"echo  foo ", "foo\n"},
		{"echo ' foo '", " foo \n"},
		{`echo " foo "`, " foo \n"},
		{`echo a'b'c"d"e`, "abcde\n"},
		{`a=" b c "; echo $a`, "b c\n"},
		{`a=" b c "; echo "$a"`, " b c \n"},
		{`a=" b c "; echo foo${a}bar`, "foo b c bar\n"},
		{`a="b    c"; echo foo${a}bar`, "foob cbar\n"},
		{`echo "$(echo ' b c ')"`, " b c \n"},
		{"echo \"`echo \\\"foobar\\\"`\"", "foobar\n"},
		{"echo ''", "\n"},
		{`$(echo)`, ""},
		{`echo -n '\\'`, `\\`},
		{`echo -n "\\"`, `\`},
		{`set -- a b c; x="$@"; echo "$x"`, "a b c\n"},
		{`set -- b c; echo a"$@"d`, "ab cd\n"},
		{`count() { echo $#; }; set --; count "$@"`, "0\n"},
		{`count() { echo $#; }; set -- ""; count "$@"`, "1\n"},
		{`count() { echo $#; }; set -- ""; shift; count "$@"`, "0\n"},
		{`count() { echo $#; }; a=(); count "${a[@]}"`, "0\n"},
		{`count() { echo $#; }; count "${unset_var[@]}"`, "0\n"},
		{`count() { echo $#; }; a=(""); count "${a[@]}"`, "1\n"},
		{`echo $1 $3; set -- a b c; echo $1 $3`, "\na c\n"},
		{`[[ $0 == "bash" || $0 == "gosh" ]]`, ""},

		// dollar quotes
		{`echo $'foo\nbar'`, "foo\nbar\n"},
		{`echo $'\r\t\\'`, "\r\t\\\n"},
		{`echo $"foo\nbar"`, "foo\\nbar\n"},
		{`echo $'%s'`, "%s\n"},
		{`a=$'\r\t\\'; echo "$a"`, "\r\t\\\n"},
		{`a=$"foo\nbar"; echo "$a"`, "foo\\nbar\n"},
		{`echo $'\a\b\e\E\f\v'`, "\a\b\x1b\x1b\f\v\n"},
		{`echo $'\\\'\"\?'`, "\\'\"?\n"},
		{`echo $'\1\45\12345\777\9'`, "\x01%S45\xff\\9\n"},
		{`echo $'\x\xf\x09\xAB'`, "\\x\x0f\x09\xab\n"},
		{`echo $'\u\uf\u09\uABCD\u00051234'`, "\\u\u000f\u0009\uabcd\u00051234\n"},
		{`echo $'\U\Uf\U09\UABCD\U00051234'`, "\\U\u000f\u0009\uabcd\U00051234\n"},
		{`x=$'\cA'; echo ${#x}`, "1\n"},
		{`echo $'\cA\ca\c?\c[\c1\cJ'`, "\x01\x01\x7f\x1b\x11\n\n"},
		{`echo $'\c\\x\c\x' $'\c' $'a\c'`, "\x1cx\x1cx \\c a\\c\n"},
		{`echo $'a\c@b'`, "a\n"},
		{`printf 'a\cAb\n'`, "a\\cAb\n"},
		{
			"echo 'before\x00after'",
			"beforeafter\n",
		},
		{
			"echo \"before\x00after\"",
			"beforeafter\n",
		},
		{
			"echo $'before\x00after'",
			"beforeafter\n",
		},
		{
			"echo $'before\\x00after'",
			"before\n",
		},
		{
			"echo $'before\\xafter'",
			"before\xafter\n",
		},
		{
			"a='before\x00after'; eval \"echo -n ${a} ${a@Q}\";",
			"beforeafter beforeafter",
		},
		{
			"a=$'before\\x00after'; eval \"echo -n ${a} ${a@Q}\";",
			"before before",
		},
		{
			`printf 'a\0b' | { read -r x; echo "${x@Q}"; }`,
			"cannot quote character at byte 1: shell strings cannot contain null bytes\n #IGNORE bash drops null bytes when reading",
		},
		{
			"i\x00f true; then echo before\x00; \x00fi",
			"before\n",
		},
		{
			"echo $(GOSH_CMD=foo_null_bar $GOSH_PROG)",
			"foobar\n #IGNORE bash prints a warning to stderr",
		},

		// escaped chars
		{"echo a\\b", "ab\n"},
		{"echo a\\ b", "a b\n"},
		{"echo \\$a", "$a\n"},
		{"echo \"a\\b\"", "a\\b\n"},
		{"echo 'a\\b'", "a\\b\n"},
		{"echo \"a\\\nb\"", "ab\n"},
		{"echo 'a\\\nb'", "a\\\nb\n"},
		{"set -- a b; echo $\\\n# \"$\\\n#\"", "2 2\n"},
		{`echo "\""`, "\"\n"},
		{`echo \\`, "\\\n"},
		{`echo \\\\`, "\\\\\n"},
		{`echo \`, "\\\n"},
		{"echo a\\\\\\\nb", "a\\b\n"},
		{"echo \"a\\\\\\\nb\"", "a\\b\n"},
		{"echo `echo a\\\\\necho b`", "aecho b\n"},
		{"echo `echo a\\\\\\\\\necho b`", "a\\ b\n"},
		{"echo `echo a\\\\\\\necho b`", "aecho b\n"},
		{"echo `echo a\\\\\\\\\\\\\\\necho b`", "a\\echo b\n"},
		{"cat <<EOF\na\\\\\\\nb\nEOF", "a\\b\n"},
		// Bash also removes line continuations which only form
		// at an intermediate level of nested backquotes.
		{"echo `echo \\`echo a\\\\\\\\\necho x\\``", "a\\ x\n #IGNORE not worth tracking every level of nested backquotes"},
		// Within backquotes, Bash removes line continuations in the input
		// even within single quotes, before removing backquote escapes.
		{"echo `echo 'a\\\\\\\nb'`", "a\\b\n"},
		{"echo `echo 'a\\\nb'`", "ab\n"},
		{"echo `echo 'a\\\\\nb'`", "a\\ b\n"},
		{"echo `echo $'a\\\nb'`", "ab\n"},
		{"echo \"`cat <<'E'\na\\\nb\nE\n`\"", "ab\n"},
		{"echo \"`cat <<'E'\na\\\\\nb\nE\n`\"", "a\\\nb\n"},
		{"echo \"`cat <<'EF'\na\nE\\\nF\necho b\n`\"", "a\nb\n"},
		// A backslash which only escapes once backslashes are removed
		// for backquotes escapes the byte after any line continuations.
		{"echo \"`echo E\\\\\\\n\necho x`\"", "E\\\nx\n #IGNORE the line continuation stops the backslash from escaping"},
		// Within backquotes, Bash removes line continuations in the input
		// before parsing comments, so a comment goes on past them.
		{"x=`# foo \\\necho hi`; echo \"[$x]\"", "[]\n"},
		{"x=`echo a # foo \\\necho hi`; echo \"[$x]\"", "[a]\n"},
		{"x=`echo a # foo \\\\\necho hi`; echo \"[$x]\"", "[a\nhi]\n"},

		// escape characters in double quote literal
		{`echo "\\"`, "\\\n"},     // special character is preserved
		{`echo "\b"`, "\\b\n"},    // non-special character has both characters preserved
		{`echo "\\\\"`, "\\\\\n"}, // sequential backslashes (escape characters repeated sequentially)
	}},
	{"vars", []runTest{
		{"foo=bar; echo $foo", "bar\n"},
		{"foo=bar foo=etc; echo $foo", "etc\n"},
		{"foo=bar; foo=etc; echo $foo", "etc\n"},
		{"foo=bar; foo=; echo $foo", "\n"},
		{"unset foo; echo $foo", "\n"},
		{"foo=bar; unset foo; echo $foo", "\n"},
		{"echo $INTERP_GLOBAL", "value\n"},
		{"INTERP_GLOBAL=; echo $INTERP_GLOBAL", "\n"},
		{"unset INTERP_GLOBAL; echo $INTERP_GLOBAL", "\n"},
		{"echo $MIXEDCASE_INTERP_GLOBAL", "value\n"},
		{"foo=bar; foo=x true; echo $foo", "bar\n"},
		{"foo=bar; $ENV_PROG | grep '^foo='", "exit status 1"},
		{"foo=bar $ENV_PROG | grep '^foo='", "foo=bar\n"},
		{"foo=a foo=b $ENV_PROG | grep '^foo='", "foo=b\n"},
		{"$ENV_PROG | grep -i '^interp_global='", "INTERP_GLOBAL=value\n"},
		{"INTERP_GLOBAL=new; $ENV_PROG | grep -i '^interp_global='", "INTERP_GLOBAL=new\n"},
		{"INTERP_GLOBAL=; $ENV_PROG | grep -i '^interp_global='", "INTERP_GLOBAL=\n"},
		{"unset INTERP_GLOBAL; $ENV_PROG | grep -i '^interp_global='", "exit status 1"},
		{"a=b; a+=c x+=y; echo $a $x", "bc y\n"},
		{`a=" x  y"; b=$a c="$a"; echo $b; echo $c`, "x y\nx y\n"},
		{`a=" x  y"; b=$a c="$a"; echo "$b"; echo "$c"`, " x  y\n x  y\n"},
		{`arr=("foo" "bar" "lala" "foobar"); echo ${arr[@]:2}; echo ${arr[*]:2}`, "lala foobar\nlala foobar\n"},
		{`arr=("foo" "bar" "lala" "foobar"); echo ${arr[@]:2:4}; echo ${arr[*]:1:4}`, "lala foobar\nbar lala foobar\n"},
		{`arr=("foo" "bar"); echo ${arr[@]}; echo ${arr[*]}`, "foo bar\nfoo bar\n"},
		{`arr=("foo"); echo ${arr[@]:99}`, "\n"},
		{`echo ${arr[@]:1:99}; echo ${arr[*]:1:99}`, "\n\n"},
		{`arr=(0 1 2 3 4 5 6 7 8 9 0 a b c d e f g h); echo ${arr[@]:3:4}`, "3 4 5 6\n"},

		// inline variables have special scoping
		{
			"f() { echo $inline; inline=bar true; echo $inline; }; inline=foo f",
			"foo\nfoo\n",
		},
		{"v=x; read v <<< 'y'; echo $v", "y\n"},
		{"v=x; v=inline read v <<< 'y'; echo $v", "x\n"},
		{"v=x; v=inline unset v; echo $v", "x\n"},
		{"v=x; echo 'v=y' >f; v=inline source ./f; echo $v", "x\n"},
		{"declare -n v=v2; v=inline true; echo $v $v2", "\n"},
		{"f() { echo $v; }; v=x; v=y f; f", "y\nx\n"},
		{"f() { echo $v; }; v=x; v+=y f; f", "xy\nx\n"},
		{"f() { echo $v; }; declare -n v=v2; v2=x; v=y f; f", "y\nx\n"},
		{"f() { echo ${v[@]}; }; v=(e1 e2); v=y f; f", "y\ne1 e2\n"},
	}},
	{"param-exp", []runTest{
		// quoted array slicing
		{`a=(1 2 3 4 5); echo "${a[@]:2:2}"`, "3 4\n"},
		{`a=(1 2 3 4 5); echo "${a[*]:2:2}"`, "3 4\n"},
		{`a=(1 2 3 4 5); b=("${a[@]:2:2}"); echo ${#b[@]}`, "2\n"},
		{`a=(1 2 3 4 5); echo "${a[@]:3}"`, "4 5\n"},
		{`a=(1 2 3 4 5); echo "${a[@]: -2}"`, "4 5\n"},
		{`a=(1 2 3 4 5); echo "${a[@]: -99}"`, "\n"},

		// positional parameter slicing (1-based offset, $0 at offset 0)
		{`f() { echo "${@:2:2}"; }; f a b c d e`, "b c\n"},
		{`f() { echo ${@:2:2}; }; f a b c d e`, "b c\n"},
		{`f() { echo "${@:1}"; }; f a b c`, "a b c\n"},
		{`f() { echo "${*:2:2}"; }; f a b c d e`, "b c\n"},
		{`f() { echo "${@: -2}"; }; f a b c d e`, "d e\n"},
		{`f() { echo "${@: -3:2}"; }; f a b c d e`, "c d\n"},
		{`f() { echo "${@:1:0}"; }; f a b c`, "\n"},
		{`f() { echo "${@:99}"; }; f a b c`, "\n"},
		{`set -- a b c; v=("${@:0:2}"); echo "${#v[@]}"`, "2\n"},
		{`f() { for x in "${@:2:2}"; do echo "$x"; done; }; f a b c d e`, "b\nc\n"},
		{`set --; v=("${@:0}"); echo "${#v[@]}"`, "1\n"},
		{`f() { echo "${@: -10}"; }; f a b c`, "\n"},

		// The offset and length are evaluated once, after any subscript.
		{`set -- a b c d; i=1; x=${@:i++:1}; echo "$x $i"`, "a 2\n"},
		{`a=(abc def ghi); i=1; x=${a[*]:i++:1}; echo "$x $i"; j=1; echo ${a[j]:j++} $j`, "def 2\nef 2\n"},
		{`a=(); declare -A m=([k]=v); i=0; x=${a[@]:i++}; x=${m[@]:i++}; x="${m[*]:i++}"; echo $i`, "2\n"},

		{`echo ${foo[@]}; echo ${foo[*]}`, "\n\n"},
		{`$ENV_PROG 2>/dev/null | while read line; do if test -z "$line"; then echo empty; fi; break; done`, ""}, // never begin with an empty element

		// var manipulation
		{"echo ${#a} ${#a[@]}", "0 0\n"},
		{"a=bar; echo ${#a} ${#a[@]}", "3 1\n"},
		{"a=世界; echo ${#a}", "2\n"},
		{"a=(a bcd); echo ${#a} ${#a[@]} ${#a[*]} ${#a[1]}", "1 2 2 3\n"},
		{
			"a=($(echo a bcd)); echo ${#a} ${#a[@]} ${#a[*]} ${#a[1]}",
			"1 2 2 3\n",
		},
		{
			"a=([0]=$(echo a b) $(echo c d)); echo ${#a} ${#a[@]} ${#a[*]} ${#a[0]}",
			"3 3 3 3\n",
		},
		{"set -- a bc; echo ${#@} ${#*} $#", "2 2 2\n"},
		{`set -- a b; echo "[${##2}] [${###}] [${##-}] [${##}]"`, "[] [2] [2] [1]\n"},
		{`echo "[${!-x}] [${!-}]"; true & p=$!; [ "${!-x}${!-}" = "$p$p" ] && echo ok`, "[x] []\nok\n"},
		// Positional parameters beyond $9 need braces.
		{"set -- 1 2 3 4 5 6 7 8 9 10 11; echo ${10} ${11} ${!#} $#", "10 11 11 11\n"},
		{`set -- 1 2 3 4 5 6 7 8 9 10 11; echo "${10:-d}" ${10-d} ${12-d} ${#10} ${10:1}`, "10 10 d 2 0\n"},
		{
			"set --; echo ${1=x}; echo after",
			"$1: cannot assign in this way\nexit status 1",
		},
		{
			"echo ${@=x}; echo after",
			"$@: cannot assign in this way\nexit status 1",
		},
		// ++ and -- on a number rather than a variable apply the sign twice.
		{"x=5; echo $((--x)) $x $((--5)) $((++5)) $((- -5)); echo after", "4 4 5 5 5\nafter\n"},
		{
			"echo ${!a}; echo more",
			"a: invalid indirect expansion\nexit status 1",
		},
		{
			"a=b; echo ${!a}; b=c; echo ${!a}",
			"\nc\n",
		},
		{
			"a=foo_very_long; echo ${a:1}; echo ${a: -1}; echo ${a: -10}; echo ${a:5}",
			"oo_very_long\ng\n_very_long\nery_long\n",
		},
		{
			"a=foo_very_long; echo ${a::2}; echo ${a::-1}; echo ${a: -10}; echo ${a::5}",
			"fo\nfoo_very_lon\n_very_long\nfoo_v\n",
		},
		{
			"a=abc; echo ${a:1:1}",
			"b\n",
		},
		{
			`a=héllo; echo "${a:2}" "${a:1:2}" "${a::-3}" "${a: -2}"`,
			"llo él hé lo\n",
		},
		{
			"a=foo; echo ${a/no/x} ${a/o/i} ${a//o/i} ${a/fo/}",
			"foo fio fii o\n",
		},
		{
			"a=foo; echo ${a/*/xx} ${a//?/na} ${a/o*}",
			"xx nanana f\n",
		},
		{
			"a=12345; echo ${a//[42]} ${a//[^42]} ${a//[!42]}",
			"135 24 24\n",
		},
		{"a=0123456789; echo ${a//[1-35-8]}", "049\n"},
		{"a=]abc]; echo ${a//[]b]}", "ac\n"},
		{"a=-abc-; echo ${a//[-b]}", "ac\n"},
		{`a='x\y'; echo ${a//\\}`, "xy\n"},
		{"a=']'; echo ${a//[}", "]\n"},
		{"a=']'; echo ${a//[]}", "]\n"},
		{"a=']'; echo ${a//[]]}", "\n"},
		{"a='['; echo ${a//[[]}", "\n"},
		{"a=']'; echo ${a//[xy}", "]\n"},
		{"a='abc123'; echo ${a//[[:digit:]]}", "abc\n"},
		{"a='[[:wrong:]]'; echo ${a//[[:wrong:]]}", "[[:wrong:]]\n"},
		{"a='[[:wrong:]]'; echo ${a//[[:}", "[[:wrong:]]\n"},
		{"a='abcx1y'; echo ${a//x[[:digit:]]y}", "abc\n"},
		{`a=xyz; echo "${a/y/a  b}"`, "xa  bz\n"},
		{"a='foo/bar'; echo ${a//o*a/}", "fr\n"},
		{"a=foobar; echo ${a//a/} ${a///b} ${a///}", "foobr foobar foobar\n"},
		{"a=x/y//z; echo ${a/} ${a//} ${a///} ${a////} ${a///z} ${a////-}", "x/y//z x/y//z xyz xyz x/y/ x-y--z\n"},
		{
			`a="hello world"; echo "${a/#h/H}" "${a/%d/D}" "${a/#*o/X}" "${a/%o*/X}" "${a/#o/X}" "${a/%o/X}"`,
			"Hello world hello worlD Xrld hellX hello world hello world\n",
		},
		{
			`a="hello world"; echo "${a/#/>}" "${a/%/<}" "${a/#}" "${a/%d}"`,
			">hello world hello world< hello world hello worl\n",
		},
		{`e=; echo "[${e/%/X}]" "[${e/#}]"`, "[X] []\n"},
		{
			`a=(ab ba aab); echo "${a[@]/#a/X}" "${a[@]/%a/X}"`,
			"Xb ba Xab ab bX aab\n",
		},
		{
			`a='#h%'; echo "${a/"#"h/X},${a/#\#/X},${a//#h/X},${a//%/X},${a/%\%/X}"`,
			"X%,Xh%,X%,#hX,#hX\n",
		},
		{
			`a=hello x='#h' y='%o'; echo "${a/$x/H}" "${a/$y/O}" "${a/"$x"/H}" "${a/""#h/H}"`,
			"Hello hellO hello Hello\n",
		},
		{
			"echo ${a:-b}; echo $a; a=; echo ${a:-b}; a=c; echo ${a:-b}",
			"b\n\nb\nc\n",
		},
		{
			`a=xy; echo "${b:-'q'}" "${a:+'$a'}" "${b:-'\$a'}"`,
			"'q' 'xy' '$a'\n",
		},
		{
			`echo "${b-'}'}"`,
			"''}\n #IGNORE unlike other shells, Bash does not end the expansion at a quoted }",
		},
		{
			`a=xy; echo "${a#'x'}" "${b:-${c:-'q'}}" "${b:-'${c:-x}'}"`,
			"y 'q' 'x'\n",
		},
		{
			`x=abc; echo "${a:-${x/'b'/c}}" "${a:-${x/b/'c'}}" "${a:-${x//'b'}}"`,
			"acc acc ac\n",
		},
		{
			`x=abc; echo "${x:+'${x/a/c}'}" "${a:-'${x:1}'}" "${a:-'${x/b}'}"`,
			"'cbc' 'bc' 'ac'\n",
		},
		{
			`echo "${a:?'q'}"`,
			"a: q\nexit status 1",
		},
		{
			`echo "${b:-a\}}" "${b:-'a\}'}" "${b:-"a\}"}" "a\}"; c=; echo "${c:=\}}" "$c"`,
			"a} 'a}' a} a\\}\n} }\n",
		},
		{
			`set -- a b; printf '<%s>' "${b:-x\} "$@"}"; echo`,
			"<x} a><b>\n",
		},
		{
			"cat <<EOF\n${b:-a\\}}\nEOF",
			"a}\n",
		},
		{
			"cat <<EOF\n${b:-'q'}\nEOF",
			"'q'\n",
		},
		{
			"echo ${#:-never} ${?:-never} ${LINENO:-never}",
			"0 0 1\n",
		},
		{
			"echo ${1-one} ${2-two} ${3-three}",
			"one two three\n",
		},
		{
			"set -u; echo ${1}",
			"1: unbound variable\nexit status 1",
		},
		{
			"echo ${a-b}; echo $a; a=; echo ${a-b}; a=c; echo ${a-b}",
			"b\n\n\nc\n",
		},
		{
			"echo ${a:=b}; echo $a; a=; echo ${a:=b}; a=c; echo ${a:=b}",
			"b\nb\nb\nc\n",
		},
		{
			"echo ${a=b}; echo $a; a=; echo ${a=b}; a=c; echo ${a=b}",
			"b\nb\n\nc\n",
		},
		{
			"echo ${a:+b}; echo $a; a=; echo ${a:+b}; a=c; echo ${a:+b}",
			"\n\n\nb\n",
		},
		{
			"echo ${a+b}; echo $a; a=; echo ${a+b}; a=c; echo ${a+b}",
			"\n\nb\nb\n",
		},
		{
			"a=b; echo ${a:?err1}; a=; echo ${a:?err2}; unset a; echo ${a:?err3}",
			"b\na: err2\nexit status 1",
		},
		{
			"a=b; echo ${a?err1}; a=; echo ${a?err2}; unset a; echo ${a?err3}",
			"b\n\na: err3\nexit status 1",
		},
		{
			"echo ${a:?%s}",
			"a: %s\nexit status 1",
		},
		{
			"x=aaabccc; echo ${x#*a}; echo ${x##*a}",
			"aabccc\nbccc\n",
		},
		{
			"x=(__a _b c_); echo ${x[@]#_}",
			"_a b c_\n",
		},
		{
			"x=(a__ b_ _c); echo ${x[@]%%_}",
			"a_ b _c\n",
		},
		{
			"x=aaabccc; echo ${x%c*}; echo ${x%%c*}",
			"aaabcc\naaab\n",
		},
		{
			"x=aaabccc; echo ${x%%[bc}",
			"aaabccc\n",
		},
		{
			`x=$'a.\nb.c\n'; printf "<%s>" "${x%.*}" "${x%%.*}" "${x%$'\n'}"; echo`,
			"<a.\nb><a><a.\nb.c>\n",
		},
		{
			"a='àÉñ bAr'; echo ${a^}; echo ${a^^}",
			"ÀÉñ bAr\nÀÉÑ BAR\n",
		},
		{
			"a='àÉñ bAr'; echo ${a,}; echo ${a,,}",
			"àÉñ bAr\nàéñ bar\n",
		},
		{
			"a='àÉñ bAr'; echo ${a^?}; echo ${a^^[br]}",
			"ÀÉñ bAr\nàÉñ BAR\n",
		},
		{
			"a='àÉñ bAr'; echo ${a,?}; echo ${a,,[br]}",
			"àÉñ bAr\nàÉñ bAr\n",
		},
		{
			"a=foo; echo ${a^o} ${a^f}; a=OOF; echo ${a,O} ${a,,O} ${a,o}",
			"foo Foo\noOF ooF OOF\n",
		},
		{
			"a=(àÉñ bAr); echo ${a[@]^}; echo ${a[*],,}",
			"ÀÉñ BAr\nàéñ bar\n",
		},
		{
			`a=(foo boo); printf '[%s]' "${a[@]%o}"; echo; printf '[%s]' "${a[@]/o/O}"; echo; printf '[%s]' "${a[@]^}"; echo`,
			"[fo][bo]\n[fOo][bOo]\n[Foo][Boo]\n",
		},
		{
			`set -- foo boo; printf '[%s]' "${@#?}"; echo; IFS=,; echo "${*%o}"`,
			"[oo][oo]\nfo,bo\n",
		},
		{
			`a=(foo boo); IFS=,; echo "${a[*]%o}"`,
			"fo,bo\n",
		},
		{
			`a=(aax abx); echo ${a[@]/x/}; b=("${a[@]/a/z}"); echo "${b[0]}" "${b[1]}"`,
			"aa ab\nzax zbx\n",
		},
		{
			"a=(foo boo); echo ${a[@]%o}; echo ${a[@]}",
			"fo bo\nfoo boo\n",
		},
		{
			"INTERP_X_1=a INTERP_X_2=b; echo ${!INTERP_X_*}",
			"INTERP_X_1 INTERP_X_2\n",
		},
		{
			"INTERP_X_2=b INTERP_X_1=a; echo ${!INTERP_*}",
			"INTERP_GLOBAL INTERP_X_1 INTERP_X_2\n",
		},
		{
			`INTERP_X_2=b INTERP_X_1=a; set -- ${!INTERP_*}; echo $#`,
			"3\n",
		},
		{
			`INTERP_X_2=b INTERP_X_1=a; set -- "${!INTERP_*}"; echo $#`,
			"1\n",
		},
		{
			`INTERP_X_2=b INTERP_X_1=a; set -- ${!INTERP_@}; echo $#`,
			"3\n",
		},
		{
			`INTERP_X_2=b INTERP_X_1=a; set -- "${!INTERP_@}"; echo $#`,
			"3\n",
		},
		{
			`export INTERP_X_1; readonly INTERP_X_2; echo "[${!INTERP_X_*}]"`,
			"[]\n",
		},
		{
			`INTERP_X_1=a; unset INTERP_X_1; echo "[${!INTERP_X_*}]"`,
			"[]\n",
		},
		{
			`unset INTERP_GLOBAL; echo "[${!INTERP_*}]"`,
			"[]\n",
		},
		{
			`INTERP_X_1=a; f() { local INTERP_X_1=b; echo ${!INTERP_X_*}; }; f`,
			"INTERP_X_1\n",
		},
		{
			`INTERP_X_1=a; f() { local INTERP_X_1; echo ${!INTERP_X_*}; }; f`,
			"INTERP_X_1\n",
		},
		{
			`f() { local INTERP_X_1=a; unset INTERP_X_1; echo "[${!INTERP_X_*}]"; }; f`,
			"[]\n",
		},
		{
			`INTERP_X_1[3]=a; declare -A INTERP_X_2; INTERP_X_2[k]=b; mapfile INTERP_X_3 </dev/null; echo ${!INTERP_X_*}`,
			"INTERP_X_1 INTERP_X_2 INTERP_X_3\n",
		},
		{
			`a='b  c'; eval "echo -n ${a} ${a@Q}"`,
			`b c b  c`,
		},
		{
			`a='"\n'; printf "%s %s" "${a}" "${a@E}"`,
			"\"\\n \"\n",
		},
		{
			`a='a\qb\e\x41\cAc'; echo "${a@E}"`,
			"a\\qb\x1bA\x01c\n",
		},
		{
			`a="a\\'b"; echo "${a@E}"`,
			"a'b\n",
		},
		{
			`a='a\0b'; echo "${a@E}"`,
			"a\n",
		},
		{
			`a=('a\tb' 'c\qd'); printf '<%s>' "${a[@]@E}"`,
			"<a\tb><c\\qd>",
		},

		// ${var@a} and ${var@A}
		{
			`a=foo; echo "<${a@a}>"`,
			"<>\n",
		},
		{
			`declare -a arr=(1 2 3); echo "${arr@a}"`,
			"a\n",
		},
		{
			`declare -A map=([k]=v); echo "${map@a}"`,
			"A\n",
		},
		{
			`export e=1; echo "${e@a}"`,
			"x\n",
		},
		{
			`readonly ro=1; echo "${ro@a}"`,
			"r\n",
		},
		{
			`declare -a arr=(1); export arr; echo "${arr@a}"`,
			"ax\n",
		},
		{
			`a=hello; echo "${a@A}"`,
			"a=hello\n #IGNORE bash always single-quotes",
		},
		{
			`export e=1; echo "${e@A}"`,
			"declare -x e=1\n #IGNORE bash always single-quotes",
		},
		{
			`export e; echo "[${e@A}]"`,
			"[declare -x e]\n",
		},
		{
			`a=1; unset a; echo "[${a@A}]"`,
			"[]\n",
		},
		{
			`a=(); echo "[${a@A}]"`,
			"[declare -a a]\n",
		},
		{
			`a=Hello; echo "${a@U}"`,
			"HELLO\n",
		},
		{
			`a=hello; echo "${a@u}"`,
			"Hello\n",
		},
		{
			`a=HELLO; echo "${a@L}"`,
			"hello\n",
		},
		{
			`a=foo; echo "<${a@K}><${a@k}>"`,
			"<foo><foo>\n #IGNORE bash quotes the value",
		},
		{
			"declare a; a+=(b); echo ${a[@]} ${#a[@]}",
			"b 1\n",
		},
		{
			`a=""; a+=(b); echo ${a[@]} ${#a[@]}`,
			"b 2\n",
		},
		{
			"f() { local a; a=bad; a=good; echo $a; }; f",
			"good\n",
		},
		{
			`declare x; [[ -v x ]] && echo set || echo unset`,
			"unset\n",
		},
		{
			`declare x=; [[ -v x ]] && echo set || echo unset`,
			"set\n",
		},
		{
			`declare -a x; [[ -v x ]] && echo set || echo unset`,
			"unset\n",
		},
		{
			`declare -A x; [[ -v x ]] && echo set || echo unset`,
			"unset\n",
		},
		{
			`declare -r -x x; [[ -v x ]] && echo set || echo unset`,
			"unset\n",
		},
		{
			`declare -n x; [[ -v x ]] && echo set || echo unset`,
			"unset\n",
		},
		{
			`unset ''; [[ -v '' ]] || test -R '' || echo unset`,
			"unset\n",
		},
	}},
	{"special-vars", []runTest{
		{"echo $?; false; echo $?", "0\n1\n"},
		{"for i in 1 2; do\necho $LINENO\necho $LINENO\ndone", "2\n3\n2\n3\n"},
		{"[[ -n $$ && $$ -gt 0 ]]", ""},
		{"case $- in *e*) echo yes ;; *) echo no ;; esac", "no\n"},
		{"set -e; case $- in *e*) echo yes ;; *) echo no ;; esac", "yes\n"},
		// Bash's $- also holds flags which we don't support, such as h and B.
		{"set -aefu; echo $-", "aefu\n #IGNORE bash enables more options by default"},
		{"[[ $$ -eq $PPID ]]", "exit status 1"},
		{"[[ $RANDOM -eq $RANDOM ]]", "exit status 1"}, // 1 in 32k chance of a collision, 0.003%
		{
			// Assigning to RANDOM seeds it, so the sequence repeats.
			"RANDOM=42; a=$RANDOM$RANDOM; RANDOM=42; b=$RANDOM$RANDOM; [[ $a == $b ]]",
			"",
		},
		{
			"RANDOM=1; a=$RANDOM; RANDOM=2; b=$RANDOM; [[ $a != $b ]]",
			"",
		},
		{
			// A failed assignment must not seed, so that RANDOM keeps its
			// attributes like any other variable.
			"readonly RANDOM; RANDOM=99; echo $?",
			"RANDOM: readonly variable\nexit status 1",
		},
		// Bash treats a local or temporary RANDOM as a plain variable. Ours
		// always expands to random numbers, a known divergence which is not
		// worth implementing.
		{"RANDOM=3 eval '[[ $RANDOM$RANDOM == 33 ]]'; echo $?", "1\n #IGNORE it expands to random numbers; not worth implementing"},
		{"f() { [[ $RANDOM == 3 ]]; echo $?; RANDOM=9; [[ $RANDOM == 9 ]]; echo $?; }; RANDOM=3 f", "1\n1\n #IGNORE it expands to random numbers; not worth implementing"},
		{"f() { local RANDOM=3; [[ $RANDOM$RANDOM == 33 ]]; echo $?; }; f", "1\n #IGNORE it expands to random numbers; not worth implementing"},
		{"f() { local RANDOM; [[ -z $RANDOM ]]; echo $?; }; f", "1\n #IGNORE it expands to random numbers; not worth implementing"},
		{"[[ $SRANDOM -eq $SRANDOM ]]", "exit status 1"}, // 1 in 2**32 chance of a collision,
	}},
	{"arithm", []runTest{
		// Ensure that we consistently use 64 bits even on 32-bit platforms.
		// Bash doesn't do this, but we do, for portability and consistency.
		{"[[ 1000000000123 -lt 100 ]]", "exit status 1"},
		{"[[ 1000000000123 -eq 1000000000456 ]]", "exit status 1"},
		{"[[ 1000000000123 < 100 ]]", "exit status 1"},
		{"((1000000000123 == 1000000000456))", "exit status 1"},

		{
			"echo $((1 == +1))",
			"1\n",
		},
		{
			"echo $((!0))",
			"1\n",
		},
		{
			"echo $((!3))",
			"0\n",
		},
		{
			"echo $((~0))",
			"-1\n",
		},
		{
			"echo $((~3))",
			"-4\n",
		},
		{
			"echo $((1 + 2 - 3))",
			"0\n",
		},
		{
			"echo $((-1 * 6 / 2))",
			"-3\n",
		},
		{
			"a=2; echo $(( a + $a + c ))",
			"4\n",
		},
		{
			"a=b; b=c; c=5; echo $((a % 3))",
			"2\n",
		},
		{
			"echo $((2 > 2 || 2 < 2))",
			"0\n",
		},
		{
			"echo $((2 >= 2 && 2 <= 2))",
			"1\n",
		},
		{
			"x=0; echo $((0 && (x = 1))) $x",
			"0 0\n",
		},
		{
			"x=0; echo $((1 || (x = 1))) $x",
			"1 0\n",
		},
		{
			"x=0; echo $((0 && x++)) $x $((1 || x++)) $x",
			"0 0 1 0\n",
		},
		{
			"x=0; echo $((1 && (x = 1))) $x",
			"1 1\n",
		},
		{
			"x=0; echo $((0 || (x = 2))) $x",
			"1 2\n",
		},
		{
			"echo $((0 && 1/0)) $((1 || 1/0))",
			"0 1\n",
		},
		{
			"x=0; y=0; echo $((0 && (x = 1) || (y = 2))) $x $y",
			"1 0 2\n",
		},
		{
			"x=0; echo $((1/0 && x++))\necho $x",
			"division by zero\n0\n #JUSTERR",
		},
		{
			"echo $(((1 & 2) != (1 | 2)))",
			"1\n",
		},
		{
			"echo $a; echo $((a = 3 ^ 2)); echo $a",
			"\n1\n1\n",
		},
		{
			"echo $((a += 1, a *= 2, a <<= 2, a >> 1))",
			"4\n",
		},
		{
			"echo $((a -= 10, a /= 2, a >>= 1, a << 1))",
			"-6\n",
		},
		{
			"echo $((a |= 3, a &= 1, a ^= 8, a %= 5, a))",
			"4\n",
		},
		{
			"echo $((a = 3, ++a, a--))",
			"4\n",
		},
		{
			"echo $((2 ** 3)) $((1234 ** 4567))",
			"8 0\n",
		},
		{
			"let x=2**-1; echo $((2 ** -1))",
			"exponent less than 0\nexponent less than 0\nexit status 1 #JUSTERR",
		},
		{
			"echo $((1 ? 2 : 3)) $((0 ? 2 : 3))",
			"2 3\n",
		},
		{
			"echo $((2 ? 3 : 4)) $((-1 ? 3 : 4))",
			"3 3\n",
		},
		{
			"echo $((255+1))",
			"256\n",
		},
		{
			"echo $((0xff+1))",
			"256\n",
		},
		{
			"echo $((0377+1))",
			"256\n",
		},
		{
			"echo $((10#255+1))",
			"256\n",
		},
		{
			"echo $((16#ff+1))",
			"256\n",
		},
		{
			"echo $((2#11111111+1))",
			"256\n",
		},
		{
			"echo $((16#cafe+1))",
			"51967\n",
		},
		{
			"x=-010 y=+010 z=-0x10; echo $((x)) $((y)) $((z))",
			"-8 8 -16\n",
		},
		{
			"echo $((64#z)) $((64#Z)) $((40#A)) $((64#10)) $((36#z))",
			"35 61 36 64 35\n",
		},
		{
			"a=64#@ b=64#_ c=64#1_; echo $((a)) $((b)) $((c))",
			"62 63 127\n",
		},
		{
			"echo $((nope+1))",
			"1\n", // Yes, this is what bash does.
		},
		{
			"((1))",
			"",
		},
		{
			"((3 == 4))",
			"exit status 1",
		},
		// Empty arithmetic evaluates to zero.
		{"echo $(( )) $(()) $[ ]; x=$(( )); echo \"[$x]\"", "0 0 0\n[0]\n"},
		{"(( )) || echo false; (( ))", "false\nexit status 1"},
		{
			"let i=(3+4); let i++; echo $i; let i--; echo $i",
			"8\n7\n",
		},
		{
			"let 3==4",
			"exit status 1",
		},
		{"let a=1/0 2>/dev/null; echo $?", "1\n"},
		{
			"a=1; let a++; echo $a",
			"2\n",
		},
		{
			"a=$((1 + 2)); echo $a",
			"3\n",
		},
		{
			"x=3; echo $(($x)) $((x))",
			"3 3\n",
		},
		{
			"set -- 1; echo $(($@))",
			"1\n",
		},
		{
			"a=b b=a; echo $(($a))",
			"b: expression recursion level exceeded\nexit status 1 #JUSTERR",
		},
		// A variable's value is evaluated as an arithmetic expression.
		{"a='1+2'; echo $((a*2)) $((a))", "6 3\n"},
		{"x=' 5 '; echo $((x+1)); y='b+1'; b=2; echo $((y))", "6\n3\n"},
		{"x='1+2'; ((x++)); echo $x; y='1+2'; let y++; echo $y", "4\n4\n"},
		{"x=b; b=c; c=7; echo $((x))", "7\n"},
		{"a=; echo $((a+1)); unset u; echo $((u+1))", "1\n1\n"},
		{"x='2#101'; echo $((x)); x='0x1f'; echo $((x+1)); x=-3; echo $((x)) $((-x))", "5\n32\n-3 3\n"},
		{"echo $((0x)) $((0X + 5)); x=0x; echo $((x + 1))", "0 5\n1\n"},
		{"i=7; s='i=8'; echo $((s += i)) $s $i", "16 16 8\n"},
		{"s=y; y=3; echo $((s += (y = 10))) $y", "13 10\n"},
		{"a=(i=8 2); i=7; echo $((a[0] *= i)) ${a[@]}", "64 64 2\n"},
		{"let 'a = 5 + 4'; echo $a", "9\n"},
		// Arithmetic follows double-quote rules, so a single quote is literal,
		// unlike in the arguments of let.
		{`echo $(( "1" + 1 ))`, "2\n"},
		{"exec 2>/dev/null; echo $(( '1' + 1 )); echo after", "exit status 1"},
		{"exec 2>/dev/null; echo $(( $'1' )); echo after", "exit status 1"},
		{"exec 2>/dev/null; s=abc; echo ${s:'1'}; echo after", "exit status 1"},
		{"exec 2>/dev/null; (( '1' )); echo $?; for (( i='0'; i<1; i++ )); do echo in; done; echo $?", "1\n1\n"},
		{"exec 2>/dev/null; (( 1 || '1' )); echo $?; let '1'+1; echo $?", "1\n0\n"},
		{"declare -A m; m[k]=3; (( m['k'] == 3 )) && echo $(( m['k'] + 1 ))", "4\n"},
		// Bash substitutes an expansion like $x before parsing the expression,
		// so that x='1+2' gives $(($x*2)) a value of 5. We evaluate the expanded
		// word as an expression of its own, a known divergence which only shows
		// when an expansion holds an operator, and is not worth implementing.
		{"x='1+2'; echo $(($x*2)) $((${x}*2)) $((\"$x\"*2)) $(($x$x))", "6 6 6 24\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"a=1 b=2; echo $((-$a)) $(($a - -$b)) $(($a$b + 1)) $(($(echo 1+1) * 2))", "-1 3 13 4\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"x='1+2'; a=(5 6 7); i=1; echo $((a[$i] * $x)) $((${a[$i]} + $x * 2)) ${a[@]:$i:$x-2}", "18 12 6\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"i='1+1'; a=(0 1 2 3 4); echo $((a[$i*2])); ((a[$i*2] = 9)); ((a[$i*2]++)); let \"a[$i*2] += 1\"; echo ${a[@]}", "4\n0 1 2 4 10\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"x='1+2'; let r=$x*2; ((r2 = $x * 2)); echo $r $r2; (($x > 2)) && echo gt", "6 6\ngt\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"e=; echo $(($e + 1)); (echo $(($e * 2))) 2>/dev/null; echo $?", "1\n0\n0\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"x=5 y=1; echo $((- -x + $y)) $((+ +x + $y)) $((! !x + $y)) $x; x=-y y=3; echo $((- $x)) $((-$x)) $y", "6 6 2 5\n3 3 3\n #IGNORE an expansion is evaluated on its own; not worth implementing"},
		{"echo $((1 ? 2 : $(echo ran >&2; echo 3))) $((0 && $(echo ran >&2; echo 4))) $((1 || $(echo ran >&2; echo 5)))", "2 0 1\n #IGNORE skipped operands are not expanded"},
		// A value is not subject to expansions like $y or $(cmd), except
		// within an array subscript.
		{"x='$(echo 42)'; (echo $((x))) 2>/dev/null; echo $?", "1\n"},
		{"x='$(echo 42)'; (echo $(($x))) 2>/dev/null; echo $?", "1\n"},
		{"y=3; x='$y'; (echo $((x))) 2>/dev/null; echo $?", "1\n"},
		{"(let 'x=$(echo 3)') 2>/dev/null; echo $?", "1\n"},
		{"a=(1 2); x='a[$(echo 1)]'; echo $((x))", "2\n"},
		{"echo $((16#ff)) $((36#Zz)) $((37#a)) $((37#A)) $((64#_))", "255 1295 10 36 63\n"},
		// Values which are not numbers nor expressions fail, which exits
		// the shell in an expansion but not in an arithmetic command.
		{
			"echo $((08)); echo after",
			"08: value too great for base\nexit status 1 #JUSTERR",
		},
		{
			"x=1a; echo $((x+1)); echo after",
			"1a: value too great for base\nexit status 1 #JUSTERR",
		},
		{
			"false && echo $((1.5)); echo before; echo $((1.5)); echo after",
			"before\n1.5: value too great for base\nexit status 1 #JUSTERR",
		},
		{
			"x='3 4'; echo $((x+1)); echo after",
			"3 4: arithmetic syntax error in expression\nexit status 1 #JUSTERR",
		},
		{
			"a=a; echo $((a+1)); echo after",
			"a: expression recursion level exceeded\nexit status 1 #JUSTERR",
		},
		{
			"x=08; ((x)); echo after $?; let y=x+1; echo after $?",
			"08: value too great for base\nafter 1\n08: value too great for base\nafter 1\n #JUSTERR",
		},
		{"exec 2>/dev/null; let a=1/0 b=1; echo $? ${b-unset}", "1 unset\n"},
		{
			"let x=3; let 3/0; ((3/0)); let x/=0; echo $((x/y))",
			"division by zero\ndivision by zero\ndivision by zero\ndivision by zero\nexit status 1 #JUSTERR",
		},
		{
			"let x=3; let 3%0; ((3%0)); let x%=0; echo $((x%y))",
			"division by zero\ndivision by zero\ndivision by zero\ndivision by zero\nexit status 1 #JUSTERR",
		},
		// Any arithmetic error in an expansion abandons the rest of the line,
		// including a slice offset, or $((...)) within an arithmetic command.
		{
			"exec 2>/dev/null\necho $((1/0)); echo same\nx=$((08)); echo same\n((1 + $((1/0)))); echo same\nx=ab; echo ${x:1/0}; echo same\necho after",
			"after\n",
		},
		// The offset and length of an unset variable are not evaluated.
		{"echo ${u:1/0} ${u:1:1/0}; echo same", "\nsame\n"},
		// The same applies to the slice of a list, except for an empty array.
		{
			"exec 2>/dev/null; set -- a b; a=(x y); declare -A m=([k]=v)\necho \"${@:1:1/0}\"; echo same\necho ${a[@]:1/0}; echo same\necho \"${m[@]:1/0}\"; echo same\ne=(); echo \"${e[@]:1/0}\" \"${e[*]:i++}\" ${i-unset}\necho after",
			" unset\nafter\n",
		},
		{
			"let x=' 3'; echo $x",
			"3\n",
		},
		{
			"x=' 3'; let x++; echo \"$x\"",
			"4\n",
		},
	}},
	{"declare", []runTest{
		// Declaration builtins whose name is not a literal keyword.
		{`\export foo=bar; $ENV_PROG | grep '^foo='`, "foo=bar\n"},
		{`x="a b=c"; \export $x; declare -p a; echo "$b"; $ENV_PROG | grep -E '^(a|b)='`, "declare -x a\nc\nb=c\n"},
		{`x="a b"; \declare v=$x; echo "$v"`, "a\n"},
		{`c=declare; $c x=1; "let" "y=x*3"; echo $x $y`, "1 3\n"},
		{`f() { \local x=1; echo $x; }; f; echo "[$x]"`, "1\n[]\n"},
		{`\readonly r=1; (r=2) 2>/dev/null || echo read-only`, "read-only\n"},
		{`\typeset -a arr; declare -p arr`, "declare -a arr\n"},
		{`command export z=5; builtin declare w=7; $ENV_PROG | grep '^z='; echo $w`, "z=5\n7\n"},
		{`x=1 \export x; echo "[$x]"; y=1 \declare y; echo "[$y]"; z=1 command readonly z; echo "[$z]"`, "[1]\n[]\n[1]\n"},
		{`\let 0; echo $?; \let 2>/dev/null; echo $?`, "1\n1\n"},
		{`\local x=1`, "local: can only be used in a function\nexit status 1"},

		// declare -f and declare -p
		{
			`f() { echo hello; }; declare -f f`,
			"f()\n{ echo hello; }\n #IGNORE output format differs from bash",
		},
		{
			`declare -f nonexistent 2>/dev/null; echo "exit: $?"`,
			"exit: 1\n",
		},
		{
			`f() { echo hello; }; declare -f f >/dev/null && echo "f exists"`,
			"f exists\n",
		},
		{
			`a=hello; declare -p a`,
			"declare -- a=hello\n #IGNORE declare -p quotes values differently",
		},
		{
			"x='a$b`c\"d\\e'; declare -p x",
			"declare -- x='a$b`c\"d\\e'\n #IGNORE declare -p quotes values differently",
		},
		{
			`x=$'a\nb\tc'; a=($'q\nr' 's$'); declare -p x a`,
			"declare -- x=$'a\\nb\\tc'\ndeclare -a a=([0]=$'q\\nr' [1]='s$')\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -A m=(['a b']='$x' ['#k']=$'\n' ['x]']=y); s=$(declare -p m); unset m; eval "$s" 2>/dev/null; echo "${m['a b']}|${m['#k']}|${m['x]']}"`,
			"$x|\n|y\n",
		},
		{
			`declare -a arr=(1 2 3); declare -p arr`,
			"declare -a arr=([0]=1 [1]=2 [2]=3)\n #IGNORE declare -p quotes values differently",
		},
		{
			`export e=1; declare -p e`,
			"declare -x e=1\n #IGNORE declare -p quotes values differently",
		},
		{
			`readonly c=immutable; declare -p c`,
			"declare -r c=immutable\n #IGNORE declare -p quotes values differently",
		},
		{
			`export e; declare -p e`,
			"declare -x e\n",
		},
		{
			`declare -A m; declare -p m`,
			"declare -A m\n",
		},
		{
			`declare foo; declare -p foo; echo "${foo+set}|${foo@a}|"`,
			"declare -- foo\n||\n",
		},
		{
			`declare -a foo; declare -p foo; echo "${foo+set}|${foo@a}|"`,
			"declare -a foo\n|a|\n",
		},
		{
			`typeset foo; declare -p foo`,
			"declare -- foo\n",
		},
		{
			`foo=x; declare -a foo; declare -p foo`,
			"declare -a foo=([0]=x)\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -a foo; foo=x; foo+=y; declare -p foo`,
			"declare -a foo=([0]=xy)\n #IGNORE declare -p quotes values differently",
		},
		{
			`f() { declare -a foo; foo=y; declare -p foo; }; f`,
			"declare -a foo=([0]=y)\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare foo; foo[2]=x; declare bar; bar+=(y); declare baz; : ${baz[1]:=z}; declare -p foo bar baz`,
			"declare -a foo=([2]=x)\ndeclare -a bar=([0]=y)\ndeclare -a baz=([1]=z)\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -x foo; declare bar; export bar; $ENV_PROG | grep -E '^(foo|bar)='; echo $?`,
			"1\n",
		},
		{
			`readonly foo; declare foo; declare -p foo`,
			"declare -r foo\n",
		},
		{
			`export foo; unset foo; declare -A m; unset m; declare -p foo m 2>/dev/null; echo "exit: $?"`,
			"exit: 1\n",
		},
		{
			`f() { local l; declare -p l; }; f`,
			"declare -- l\n",
		},
		{
			`mapfile a </dev/null; declare -p a`,
			"declare -a a=()\n",
		},
		{
			`a=(x y); mapfile a <&-; echo $?; declare -p a`,
			"0\ndeclare -a a=()\n",
		},
		{
			`declare -p nonexistent 2>/dev/null; echo "exit: $?"`,
			"exit: 1\n",
		},
		{
			`INTERP_X_s='a b'; export INTERP_X_x=1; export INTERP_X_xu; readonly INTERP_X_r=2; declare -a INTERP_X_a=(x); declare -A INTERP_X_m; declare -n INTERP_X_n=INTERP_X_s; declare INTERP_X_u; declare -p | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'`,
			"declare -a INTERP_X_a=([0]=x)\ndeclare -A INTERP_X_m\ndeclare -n INTERP_X_n=INTERP_X_s\ndeclare -r INTERP_X_r=2\ndeclare -- INTERP_X_s='a b'\ndeclare -- INTERP_X_u\ndeclare -x INTERP_X_x=1\ndeclare -x INTERP_X_xu\n #IGNORE declare -p quotes values differently",
		},
		{
			`INTERP_X_s=1; export INTERP_X_x=1; export INTERP_X_xu; readonly INTERP_X_r=2; declare -r -x INTERP_X_rx=3; export | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'; readonly -p | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'`,
			"declare -rx INTERP_X_rx=3\ndeclare -x INTERP_X_x=1\ndeclare -x INTERP_X_xu\ndeclare -r INTERP_X_r=2\ndeclare -rx INTERP_X_rx=3\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -a INTERP_X_a=(x); declare -a -x INTERP_X_ax; declare -A INTERP_X_m; declare -n INTERP_X_n=INTERP_X_a; export INTERP_X_x; readonly INTERP_X_r; declare -a | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'; declare -A -p | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'; declare -n | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'`,
			"declare -a INTERP_X_a=([0]=x)\ndeclare -ax INTERP_X_ax\ndeclare -A INTERP_X_m\ndeclare -n INTERP_X_n=INTERP_X_a\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -a INTERP_X_a=(x); declare -a -x INTERP_X_ax; export INTERP_X_x; readonly INTERP_X_r; declare -r -x | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'; declare -a -x | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'`,
			"declare -ax INTERP_X_ax\ndeclare -r INTERP_X_r\ndeclare -x INTERP_X_x\ndeclare -ax INTERP_X_ax\n",
		},
		{
			`INTERP_X_s=outer; f() { local; echo "rc=$?"; local INTERP_X_s=loc INTERP_X_l=1; local INTERP_X_u; local -x; g; }; g() { local INTERP_X_g=1; local; }; f`,
			"rc=0\ndeclare -- INTERP_X_l=1\ndeclare -- INTERP_X_s=loc\ndeclare -- INTERP_X_u\ndeclare -- INTERP_X_g=1\n #IGNORE declare -p quotes values differently",
		},
		{
			`export INTERP_X_x=1 INTERP_X_y=1; f() { local INTERP_X_x=shadow; unset INTERP_X_y; declare -x | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'; }; f; export | grep -E '^declare -[a-zA-Z-]+ INTERP_X_'`,
			"declare -x INTERP_X_x=shadow\ndeclare -x INTERP_X_x=1\n #IGNORE declare -p quotes values differently",
		},

		// declare
		{"declare -B foo", "declare: invalid option \"-B\"\nexit status 2 #JUSTERR"},
		{"a=b; declare a; echo $a; declare a=; echo $a", "b\n\n"},
		{"a=b; declare a; echo $a", "b\n"},
		{
			"declare a=b c=(1 2); echo $a; echo ${c[@]}",
			"b\n1 2\n",
		},
		{"a=x; declare $a; echo $a $x", "x\n"},
		{"a=x=y; declare $a; echo $a $x", "x=y y\n"},
		{"a='x=(y)'; declare $a; echo $a $x", "x=(y) (y)\n"},
		{"a='x=b y=c'; declare $a; echo $x $y", "b c\n"},
		{"declare =bar", "declare: `=bar': not a valid identifier\nexit status 1"},
		{"declare $unset=$unset", "declare: `=': not a valid identifier\nexit status 1"},
		// Flags are only parsed before the first name, and other names are
		// still declared after an invalid one.
		{`declare x=1 -r z=3; echo "$? $x $z"; x=2; echo $x`, "declare: `-r': not a valid identifier\n1 1 3\n2\n"},
		{`v=1y=2; declare -x a=1 "$v" -r b=2; echo $?; declare -p a b`, "declare: `1y=2': not a valid identifier\ndeclare: `-r': not a valid identifier\n1\ndeclare -x a=1\ndeclare -x b=2\n #IGNORE declare -p quotes values differently"},
	}},
	{"if", []runTest{
		{
			"if true; then echo foo; fi",
			"foo\n",
		},
		{
			"if false; then echo foo; fi",
			"",
		},
		{
			"if GOSH_CMD=print_fail $GOSH_PROG; then echo foo; fi",
			"exec fail\n",
		},
		{
			"if true; then echo foo; else echo bar; fi",
			"foo\n",
		},
		{
			"if false; then echo foo; else echo bar; fi",
			"bar\n",
		},
		{
			"if true; then false; fi",
			"exit status 1",
		},
		{
			"if false; then :; else false; fi",
			"exit status 1",
		},
		{
			"if false; then :; elif true; then echo foo; fi",
			"foo\n",
		},
		{
			"if false; then :; elif false; then :; elif true; then echo foo; fi",
			"foo\n",
		},
		{
			"if false; then :; elif false; then :; else echo foo; fi",
			"foo\n",
		},
	}},
	{"loops", []runTest{
		// while
		{
			"while false; do echo foo; done",
			"",
		},
		{
			"while GOSH_CMD=print_fail $GOSH_PROG; do echo foo; done",
			"exec fail\n",
		},
		{
			"while true; do exit 1; done",
			"exit status 1",
		},
		{
			"while true; do break; done",
			"",
		},
		{
			"while true; do while true; do break 2; done; done",
			"",
		},
		{
			"i=0; while [ $i -lt 2 ]; do i=$((i+1)); false; done",
			"exit status 1",
		},
		{
			"false; while false; do :; done",
			"",
		},
		{
			"while true; do false; break; done",
			"",
		},
		{
			"i=0; while [ $i -lt 2 ]; do i=$((i+1)); false; continue; done",
			"",
		},
		{
			"i=0; while [ $i -lt 1 ] || exit 3; do i=1; false; done; echo never",
			"exit status 3",
		},
		{
			"f() { i=0; while [ $i -lt 1 ] || return 3; do i=1; false; done; echo never; }; f; echo $?",
			"3\n",
		},
		{
			"i=0; while [ $i -lt 2 ]; do i=$((i+1)); for j in 1; do false; continue 2; done; done",
			"",
		},

		// until
		{
			"until true; do echo foo; done",
			"",
		},
		{
			"until false; do exit 1; done",
			"exit status 1",
		},
		{
			"until false; do break; done",
			"",
		},
		{
			"i=0; until [ $i -ge 2 ]; do i=$((i+1)); false; done",
			"exit status 1",
		},
		{
			"while break; do echo body; done; echo end",
			"end\n",
		},
		{
			"for i in 1 2; do until break 2; do echo body; done; done; echo $i",
			"1\n",
		},

		// for
		{
			"for i in 1 2 3; do echo $i; done",
			"1\n2\n3\n",
		},
		{
			"for i in 1 2 3; do echo $i; exit; done",
			"1\n",
		},
		{
			"for i in 1 2 3; do echo $i; false; done",
			"1\n2\n3\nexit status 1",
		},
		{
			"for i in 1 2 3; do echo $i; break; done",
			"1\n",
		},
		{
			"for i in 1 2 3; do echo $i; continue; echo foo; done",
			"1\n2\n3\n",
		},
		{
			"for i in 1 2; do for j in a b; do echo $i $j; continue 2; done; done",
			"1 a\n2 a\n",
		},
		// A count beyond the enclosing loops stops at the outermost one,
		// and a function call cannot reach the loops of its caller.
		{
			"for i in 1; do break 5; done; for j in a b; do echo $j; done",
			"a\nb\n",
		},
		{
			"for i in 1; do continue 5; done; for j in a b; do echo $j; done",
			"a\nb\n",
		},
		{
			"f() { for k in x y; do echo $k; continue 3; done; }; for i in 1 2; do f; echo $i; done",
			"x\ny\n1\nx\ny\n2\n",
		},
		{
			"f() { break; }; for i in 1 2; do f; echo $i; done",
			"break is only useful in a loop\n1\nbreak is only useful in a loop\n2\n #JUSTERR",
		},
		// A count which is not positive fails and breaks out of all loops.
		{
			"for i in 1 2; do for j in a b; do break 0; echo no; done; echo no; done; echo $?",
			"break: 0: loop count out of range\n1\n",
		},
		{
			"for i in 1 2; do for j in a b; do continue -3; echo no; done; echo no; done; echo $?",
			"continue: -3: loop count out of range\n1\n",
		},
		{
			"f() { for j in a b; do break 0; done; echo $?; }; for i in 1 2; do f; done",
			"break: 0: loop count out of range\n1\nbreak: 0: loop count out of range\n1\n",
		},
		{
			"for ((i=0; i<3; i++)); do echo $i; done",
			"0\n1\n2\n",
		},
		// for, with missing Init, Cond, Post
		{
			"i=0; for ((; i<3; i++)); do echo $i; done",
			"0\n1\n2\n",
		},
		{
			"for ((i=0;; i++)); do if [ $i -ge 3 ]; then break; fi; echo $i; done",
			"0\n1\n2\n",
		},
		{
			"for ((i=0; i<3;)); do echo $i; i=$((i+1)); done",
			"0\n1\n2\n",
		},
		{
			"i=0; for ((;;)); do if [ $i -ge 3 ]; then break; fi; echo $i; i=$((i+1)); done",
			"0\n1\n2\n",
		},
		{
			"readonly i; for ((i=0; i<3; i++)); do echo $i; done",
			"i: readonly variable\nexit status 1",
		},
		{
			"readonly i; ((i=3)); echo $?; echo $i",
			"i: readonly variable\n1\n\n",
		},
		{
			"for ((i=5; i>0; i--)); do echo $i; break; done",
			"5\n",
		},
		{
			"for i in 1 2; do for j in a b; do echo $i $j; done; break; done",
			"1 a\n1 b\n",
		},
		{
			"for i in 1 2 3; do :; done; echo $i",
			"3\n",
		},
		{
			"for ((i=0; i<3; i++)); do :; done; echo $i",
			"3\n",
		},
		{
			"for ((i=0; i<2; i++)); do echo $i $?; false; done",
			"0 0\n1 1\nexit status 1",
		},
		{
			"false; for ((; 0;)); do :; done",
			"",
		},
		{
			"for ((i=0; i<2; i+=1/0)); do false; done",
			"division by zero\nexit status 1 #JUSTERR",
		},
		{
			"f() { for ((i=0;; i++)); do [ $i -ge 2 ] && return 3; done; }; f; echo $?",
			"3\n",
		},
		{
			"f() { for ((;;)); do return 0; done; }; f; echo $?",
			"0\n",
		},
		{
			"for ((;;)); do exit 0; done; echo never",
			"",
		},
		{
			"set -- a 'b c'; for i in; do echo $i; done",
			"",
		},
		{
			"set -- a 'b c'; for i; do echo $i; done",
			"a\nb c\n",
		},
	}},
	{"block", []runTest{
		{
			"{ echo foo; }",
			"foo\n",
		},
		{
			"{ false; }",
			"exit status 1",
		},
	}},
	{"subshell", []runTest{
		{
			"(echo foo)",
			"foo\n",
		},
		{
			"(false)",
			"exit status 1",
		},
		{
			"(exit 1)",
			"exit status 1",
		},
		{
			"(false); echo foo",
			"foo\n",
		},
		{
			"(exit 0); echo foo",
			"foo\n",
		},
		{
			"(exit 1); echo foo",
			"foo\n",
		},
		{
			"(foo=bar; echo $foo); echo $foo",
			"bar\n\n",
		},
		{
			"(echo() { printf 'bar\n'; }; echo); echo",
			"bar\n\n",
		},
		// "((" and "$((" can start nested subshells.
		{"((echo a); (echo b))", "a\nb\n"},
		{"((x=1; echo $x) ); echo ${x-unset}", "1\nunset\n"},
		{"((false) || (echo b))", "b\n"},
		{"((exit 3) )", "exit status 3"},
		{"echo $((echo a); (echo b))", "a b\n"},
		{"echo $((echo a ||\n\techo b) | cat)", "a\n"},
		{"echo \"$((echo a) | while read -r x; do echo $x$x; done)\"", "aa\n"},
		{"x=1; ((x + (x))) && echo $((x + (x)))", "2\n"},
		{
			"unset INTERP_GLOBAL & echo $INTERP_GLOBAL",
			"value\n",
		},
		{
			"(fn() { :; }) & pwd >/dev/null",
			"",
		},
		{
			"x[0]=x; (echo ${x[0]}; x[0]=y; echo ${x[0]}); echo ${x[0]}",
			"x\ny\nx\n",
		},
		{
			`x[3]=x; (x[3]=y); echo ${x[3]}`,
			"x\n",
		},
		{
			"shopt -s expand_aliases; alias f='echo x'\nf\n(f\nalias f='echo y'\neval f\n)\nf\n",
			"x\nx\ny\nx\n",
		},
		{
			"set -- a; echo $1; (echo $1; set -- b; echo $1); echo $1",
			"a\na\nb\na\n",
		},
		{"false; ( echo $? )", "1\n"},
	}},
	{"cd", []runTest{
		// cd/pwd
		{"[[ fo~ == 'fo~' ]]", ""},
		{`[[ 'ab\c' == *\\* ]]`, ""},
		{`[[ foo/bar == foo* ]]`, ""},
		{"[[ a == [ab ]]", "exit status 1"},
		{
			`x=$'\xff*'; [[ $x == "$x" ]]; echo $?; case $x in "$x") echo yes;; *) echo no;; esac`,
			"0\nyes\n",
		},
		{`x=$'\xffa'; echo "${x#$'\xff'}"`, "a\n"},
		{`x=$'\xfeX'; echo "${x#$'\xff'}"`, "X\n #IGNORE regexp reads every invalid UTF-8 byte as U+FFFD"},
		{`HOME='/*'; echo ~; echo "$HOME"`, "/*\n/*\n"},
		{
			`HOME='h*'; for v in hello 'h*'; do echo "${v/~/X}" "${v#~}"; case $v in ~) echo case;; esac; [[ $v == ~ ]] && echo test; done`,
			"hello hello\nX \ncase\ntest\n",
		},
		{`HOME='#h'; a=hello; echo "${a/~/X}"`, "hello\n"},
		{
			`HOME=; x=~/foo y=~; echo "[$x] [$y]"; v=/foo; echo "${v#~/}"; [[ $v == ~/foo ]] && echo match`,
			"[/foo] []\nfoo\nmatch\n",
		},
		{`HOME=; case /foo in ~/foo) echo match;; esac`, "match\n #IGNORE bash leaks its \177 quoted-null marker here, matching $'\177/foo' instead"},
		{`test -d ~`, ""},
		{
			`for flag in b c d e f g h k L p r s S u w x; do test -$flag ""; echo -n "$flag$? "; done`,
			`b1 c1 d1 e1 f1 g1 h1 k1 L1 p1 r1 s1 S1 u1 w1 x1 `,
		},
		{`foo=~; test -d $foo`, ""},
		{`foo=~; test -d "$foo"`, ""},
		{`foo='~'; test -d $foo`, "exit status 1"},
		{`foo='~'; [ $foo == '~' ]`, ""},
		{
			`[[ ~ == "$HOME" ]] && [[ ~/foo == "$HOME/foo" ]]`,
			"",
		},
		{
			`HOME=$PWD/home; mkdir home; touch home/f; [[ -e ~/f ]]`,
			"",
		},
		{
			`HOME=$PWD/home; mkdir home; touch home/f; [[ ~/f -ef $HOME/f ]]`,
			"",
		},
		{
			"[[ ~noexist == '~noexist' ]]",
			"",
		},
		{
			`w="$HOME"; cd; [[ $PWD == "$w" ]]`,
			"",
		},
		{
			`cd ''`,
			"cd: empty directory path\nexit status 1 #JUSTERR",
		},
		{
			`HOME=/foo; echo $HOME`,
			"/foo\n",
		},
		{
			"cd noexist",
			"cd: no such file or directory: \"noexist\"\nexit status 1 #JUSTERR",
		},
		{
			"mkdir -p a/b && cd a && cd b && cd ../..",
			"",
		},
		{
			">a && cd a",
			"cd: no such file or directory: \"a\"\nexit status 1 #JUSTERR",
		},
		{
			`[[ $PWD == "$(pwd)" ]]`,
			"",
		},
		{
			"PWD=changed; [[ $PWD == changed ]]",
			"",
		},
		{
			"PWD=changed; mkdir a; cd a; [[ $PWD == changed ]]",
			"exit status 1",
		},
		{
			`mkdir %s; old="$PWD"; cd %s; [[ $old == "$PWD" ]]`,
			"exit status 1",
		},
		{
			`old="$PWD"; mkdir a; cd a; cd ..; [[ $old == "$PWD" ]]`,
			"",
		},
		{
			`[[ $PWD == "$OLDPWD" ]]`,
			"exit status 1",
		},
		{
			`old="$PWD"; mkdir a; cd a; [[ $old == "$OLDPWD" ]]`,
			"",
		},
		{
			// Note that absolute paths need cleaning too, not just relative ones.
			// Compare against a relative cd to avoid depending on the separator.
			`mkdir -p a b; cd b; ref=$PWD; cd ..; cd $PWD/a/../b; [[ $PWD == "$ref" ]]`,
			"",
		},
		{
			`mkdir a; ln -s a b; [[ $(cd a && pwd) == "$(cd b && pwd)" ]]; echo $?`,
			"1\n",
		},
		{
			`pwd -a`,
			"invalid option: \"-a\"\nexit status 2 #JUSTERR",
		},
		{
			`pwd -L -P -a`,
			"invalid option: \"-a\"\nexit status 2 #JUSTERR",
		},
		{
			`mkdir a; ln -s a b; [[ "$(cd a && pwd -P)" == "$(cd b && pwd -P)" ]]`,
			"",
		},
		{
			`mkdir a; ln -s a b; [[ "$(cd a && pwd -P)" == "$(cd b && pwd -L)" ]]; echo $?`,
			"1\n",
		},
		{
			`orig="$PWD"; mkdir a; cd a; cd - >/dev/null; [[ "$PWD" == "$orig" ]]`,
			"",
		},
		{
			`orig="$PWD"; mkdir a; cd a; [[ $(cd -) == "$orig" ]]`,
			"",
		},
	}},
	{"dirs", []runTest{
		// dirs/pushd/popd
		{"set -- $(dirs); echo $# ${#DIRSTACK[@]}", "1 1\n"},
		{"pushd", "pushd: no other directory\nexit status 1"},
		{"pushd -n", ""},
		{"pushd foo bar", "pushd: too many arguments\nexit status 2 #IGNORE bash returns 1"},
		{"pushd does-not-exist; set -- $(dirs); echo $#", "pushd: no such file or directory: \"does-not-exist\"\n1\n #JUSTERR"},
		{"mkdir a; pushd a >/dev/null; set -- $(dirs); echo $#", "2\n"},
		{"mkdir a; set -- $(pushd a); echo $#", "2\n"},
		{`mkdir a; cd a; [[ $(dirs) == "$PWD" ]]`, ""},
		{`mkdir a b; pushd a >/dev/null; cd ../b; set -- $(dirs); [[ $1 == "$PWD" ]] && echo $#`, "2\n"},
		{`old=$PWD; mkdir a; pushd a >/dev/null; [[ ${DIRSTACK[0]} == "$PWD" && ${DIRSTACK[1]} == "$old" ]]`, ""},
		{
			`mkdir a; pushd a >/dev/null; set -- $(dirs); [[ $1 == "$HOME" ]]`,
			"exit status 1",
		},
		{
			`mkdir a; pushd a >/dev/null; [[ ${DIRSTACK[0]} == "$HOME" ]]`,
			"exit status 1",
		},
		{
			`old=$(dirs); mkdir a; pushd a >/dev/null; pushd >/dev/null; set -- $(dirs); [[ $1 == "$old" ]]`,
			"",
		},
		{
			`old=$(dirs); mkdir a; pushd a >/dev/null; pushd -n >/dev/null; set -- $(dirs); [[ $1 == "$old" ]]`,
			"exit status 1",
		},
		{
			"mkdir a; pushd a >/dev/null; pushd >/dev/null; rm -r a; pushd",
			"pushd: no such file or directory: ABS_PATH_A\nexit status 1 #JUSTERR",
		},
		{
			`old=$(dirs); mkdir a; pushd -n a >/dev/null; set -- $(dirs); [[ $1 == "$old" ]]`,
			"",
		},
		{
			`old=$(dirs); mkdir a; pushd -n a >/dev/null; pushd >/dev/null; set -- $(dirs); [[ $1 == "$old" ]]`,
			"exit status 1",
		},
		{"popd", "popd: directory stack empty\nexit status 1"},
		{"popd -n", "popd: directory stack empty\nexit status 1"},
		{"popd foo", "popd: invalid argument\nexit status 2 #JUSTERR"},
		{"old=$(dirs); mkdir a; pushd a >/dev/null; set -- $(popd); echo $#", "1\n"},
		{
			`old=$(dirs); mkdir a; pushd a >/dev/null; popd >/dev/null; [[ $(dirs) == "$old" ]]`,
			"",
		},
		{"old=$(dirs); mkdir a; pushd a >/dev/null; set -- $(popd -n); echo $#", "1\n"},
		{
			`old=$(dirs); mkdir a; pushd a >/dev/null; popd -n >/dev/null; [[ $(dirs) == "$old" ]]`,
			"exit status 1",
		},
		{
			"mkdir a; pushd a >/dev/null; pushd >/dev/null; rm -r a; popd",
			"popd: no such file or directory: ABS_PATH_A\nexit status 1 #JUSTERR",
		},
		// When popd cannot change to a directory, it stays on the stack.
		{
			"mkdir a; pushd a >/dev/null; pushd >/dev/null; rm -r a; popd 2>/dev/null; set -- $(dirs); echo $#",
			"2\n",
		},
		// When pushd cannot, the current directory takes its place.
		{
			"mkdir a; pushd a >/dev/null; pushd >/dev/null; rm -r a; pushd 2>/dev/null; pushd >/dev/null; popd >/dev/null 2>&1; echo $?",
			"0\n",
		},
	}},
	{"binary-cmd", []runTest{
		{
			"true && echo foo || echo bar",
			"foo\n",
		},
		{
			"false && echo foo || echo bar",
			"bar\n",
		},
	}},
	{"func", []runTest{
		{"f() { echo a; } && echo b; echo c; f", "b\nc\na\n"},
		{"fn1() { echo a; } | cat; type fn1 >/dev/null 2>&1 || echo undefined", "undefined\n"},
		{
			"foo() { echo bar; }; foo",
			"bar\n",
		},
		{
			"foo() { echo $1; }; foo",
			"\n",
		},
		{
			"foo() { echo $1; }; foo a b",
			"a\n",
		},
		{
			"foo() { echo $1; bar c d; echo $2; }; bar() { echo $2; }; foo a b",
			"a\nd\nb\n",
		},
		{
			"a[b]() { echo foo; }; function c[d] { echo bar; }; a[b]; f=(c[d]); ${f[0]}",
			"foo\nbar\n",
		},
		{
			`foo() { echo $#; }; foo; foo 1 2 3; foo "a b"; echo $#`,
			"0\n3\n1\n0\n",
		},
		{
			`foo() { for a in $*; do echo "$a"; done }; foo 'a  1' 'b  2'`,
			"a\n1\nb\n2\n",
		},
		{
			`foo() { for a in "$*"; do echo "$a"; done }; foo 'a  1' 'b  2'`,
			"a  1 b  2\n",
		},
		{
			`foo() { for a in "foo$*"; do echo "$a"; done }; foo 'a  1' 'b  2'`,
			"fooa  1 b  2\n",
		},
		{
			`foo() { for a in $@; do echo "$a"; done }; foo 'a  1' 'b  2'`,
			"a\n1\nb\n2\n",
		},
		{
			`foo() { for a in "$@"; do echo "$a"; done }; foo 'a  1' 'b  2'`,
			"a  1\nb  2\n",
		},
	}},
	{"alias", []runTest{
		// alias (note the input newlines)
		{
			"alias foo; alias foo=echo; alias foo; alias foo=; alias foo",
			"alias: foo: not found\nalias foo='echo'\nalias foo=''\n",
		},
		{
			"alias foo='echo   a  '; alias foo; shopt -s expand_aliases; type foo",
			"alias foo='echo   a  '\nfoo is aliased to `echo   a  '\n",
		},
		{
			`alias foo="echo 'a  b'"; alias foo`,
			`alias foo='echo '\''a  b'\'''` + "\n",
		},
		{"alias foo='a\nb'; alias foo", "alias foo='a\nb'\n"},
		{"alias b=2 c=3 a=1; alias", "alias a='1'\nalias b='2'\nalias c='3'\n"},
		{"alias a=1; alias -p c=3 a", "alias a='1'\n"},
		{"alias -- -p=1; alias -- -p", "alias -- -p='1'\n"},
		{"alias a=1; alias foo a", "alias: foo: not found\nalias a='1'\nexit status 1"},
		{"alias -x", "alias: -x: invalid option\nexit status 2 #JUSTERR"},
		{"alias a=1 b=2; unalias foo a; echo $?; alias", "unalias: foo: not found\n1\nalias b='2'\n"},
		{"alias a=1; (unalias -a; alias); alias", "alias a='1'\n"},
		{"unalias", "unalias: usage: unalias [-a] name [name ...]\nexit status 2"},
		{"unalias -x", "unalias: -x: invalid option\nexit status 2 #JUSTERR"},
		{
			"shopt -s expand_aliases; alias foo=echo\nfoo foo; foo bar",
			"foo\nbar\n",
		},
		{
			"shopt -s expand_aliases; alias true=echo\ntrue foo; unalias true\ntrue bar",
			"foo\n",
		},
		{
			"shopt -s expand_aliases; alias echo='echo a'\necho b c",
			"a b c\n",
		},
		{
			"shopt -s expand_aliases; alias foo='echo '\nfoo foo; foo bar",
			"echo\nbar\n",
		},
		{"alias =a; alias", "alias ='a'\n #IGNORE not supported yet"},

		// An alias may hold any syntax which forms entire statements,
		// once followed by the rest of the command.
		{"shopt -s expand_aliases; alias a='echo b | cat'\na", "alias: could not parse \"echo b | cat\": 1:8: `|` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo b |'\na cat", "alias: could not parse \"echo b |\": 1:8: `|` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; echo 2'\na 3", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1\necho 2'\na 3", "1 echo 2 3\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='true && echo'\na x; ! a y; echo $?", "alias: could not parse \"true && echo\": 1:6: `&&` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\n0\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='false; true'\n! a; echo $?", "alias: could not parse \"false; true\": 1:6: `;` is not a valid word\nNO_SUCH_COMMAND\n0\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='! '\na true; echo $?; ! a true; echo $?", "\"!\": executable file not found in $PATH\n127\n\"!\": executable file not found in $PATH\n0\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x &'\na\nwait", "alias: could not parse \"echo x &\": 1:8: `&` is not a valid word\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x #'\na y", "x y\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='{ echo x; }' b='(echo y)'\na | cat; b", "alias: could not parse \"{ echo x; }\": 1:9: `;` is not a valid word\nalias: could not parse \"(echo y)\": 1:1: `(` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='if true; then echo x; fi'\na >f; cat f", "alias: could not parse \"if true; then echo x; fi\": 1:8: `;` is not a valid word\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='f() { echo \"x $1\"; }; f'\na 1; f 2", "alias: could not parse \"f() { echo \\\"x $1\\\"; }; f\": 1:2: `(` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='[[ x == x ]]'\na && echo y", "\"[[\": executable file not found in $PATH\nexit status 127 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='cat <<EOF\nx\nEOF\n'\na", "alias: could not parse \"cat <<EOF\\nx\\nEOF\\n\": 1:5: `<<` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a=''\nfalse\na\necho $?; a echo x", "0\nx\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo $LINENO'\n\na", "1\n #IGNORE not supported yet"},

		// Assignments, redirections, and arguments around an alias.
		{"shopt -s expand_aliases; alias a='x=1'\na eval 'echo $x'; a; echo $x", "\"x=1\": executable file not found in $PATH\n\"x=1\": executable file not found in $PATH\n\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='eval \"echo 1 \\$x\"; echo 2'\nx=y a", "alias: could not parse \"eval \\\"echo 1 \\\\$x\\\"; echo 2\": 1:18: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; echo 2'\na >f; echo; cat f; >f a; cat f", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\n\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1 >f' b='>f echo'\na 2; [[ -e f ]] && cat f; b 3; [[ -e f ]] && cat f", "alias: could not parse \"echo 1 >f\": 1:8: `>` is not a valid word\nalias: could not parse \">f echo\": 1:1: `>` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; cat'\na <<EOF\ny\nEOF", "alias: could not parse \"echo 1; cat\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a=export\nv='1 2'; a x=$v y+=3 z; a 'w=4 5'; echo $x $y $w", "export: `2': not a valid identifier\nexport: `y+=3': not a valid identifier\n1 4 5\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='let x=1'\na y=x+1 'z = 3'; echo $x $y $z", "1 2 3\n"},
		{"shopt -s expand_aliases; alias a='{ echo x; }'\na y", "alias: could not parse \"{ echo x; }\": 1:9: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},

		{"shopt -s expand_aliases; alias a='declare -a'\ni=1; a x[i+1]=y; echo ${!x[@]} ${x[2]}", "declare: `x[i+1]=y': not a valid identifier\n\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a=\ntrue\n! a\necho $?", "1\n"},

		// Aliases expand to other aliases, but never to themselves.
		{"shopt -s expand_aliases; alias a=b b='echo x'\na y", "NO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='b; b' b='echo x'\na y", "alias: could not parse \"b; b\": 1:2: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x; { b; }' b='echo $(c)' c='echo y; echo z'\na", "alias: could not parse \"echo x; { b; }\": 1:7: `;` is not a valid word\nalias: could not parse \"echo y; echo z\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias echo='echo 1; echo'\necho 2", "alias: could not parse \"echo 1; echo\": 1:7: `;` is not a valid word\n2\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; a() { echo func; }; alias a=b b=a\na", "NO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x |' b='cat'\na b", "alias: could not parse \"echo x |\": 1:8: `|` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x' b='a '\nb y; b a", "NO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='eval ' b='echo x;'\na b b", "alias: could not parse \"echo x;\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo ' b='a '\nb a b", "NO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},

		{"shopt -s expand_aliases; alias a='echo ' b='a b -c'\nb", "NO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='eval ' b='a echo; echo x'\nb; a b", "alias: could not parse \"a echo; echo x\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; echo 2' b='a >f'\nb; >>f; cat f", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\nalias: could not parse \"a >f\": 1:3: `>` is not a valid word\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; echo 2' b='>f a'\nb; >>f; cat f", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\nalias: could not parse \">f a\": 1:1: `>` is not a valid word\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x >&2' b='a 2>/dev/null'\nb", "alias: could not parse \"echo x >&2\": 1:8: `>&` is not a valid word\nalias: could not parse \"a 2>/dev/null\": 1:4: `>` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x' b='a >f' c='b >g'\nc; >>f; >>g; cat f; echo; cat g", "alias: could not parse \"a >f\": 1:3: `>` is not a valid word\nalias: could not parse \"b >g\": 1:3: `>` is not a valid word\nNO_SUCH_COMMAND\n\n #IGNORE not supported yet"},

		{"shopt -s expand_aliases; alias a=b b='false; true'\n! a; echo $?", "alias: could not parse \"false; true\": 1:6: `;` is not a valid word\nNO_SUCH_COMMAND\n0\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x; b' b='y=1; true'\na & wait; echo $y", "alias: could not parse \"echo x; b\": 1:7: `;` is not a valid word\nalias: could not parse \"y=1; true\": 1:4: `;` is not a valid word\nNO_SUCH_COMMAND\n\n #IGNORE not supported yet"},

		// The nodes from an alias behave like any others.
		{"shopt -s expand_aliases; alias a='x[1]=5; echo $((x[1] + 1))'\na", "alias: could not parse \"x[1]=5; echo $((x[1] + 1))\": 1:7: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='declare -a'; i[1]=2\na x[i[1]]=y; echo ${!x[@]}", "declare: `x[i[1]]=y': not a valid identifier\n\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a=export b=let\n>f a x=1; >g b y=2; echo $x $y; cat f g", "1 2\n"},
		{"shopt -s expand_aliases; alias sleep='sleep 0.01'\nsleep & wait %sleep; echo $?", "0\n"},
		{"shopt -s expand_aliases; alias a='f() { b; }'\na\nb() { echo func; }\nalias b='echo alias'\nf", "alias: could not parse \"f() { b; }\": 1:2: `(` is not a valid word\nNO_SUCH_COMMAND\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a=export b='echo 1; echo 2'\na x=$(b >f); echo $x; cat f", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\n\nNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='{echo,x}' b='ech[o]'\necho >echo; a; b y", "x\ny\n"},

		// Bash expands aliases before parsing.
		{"shopt -s expand_aliases; alias a='echo 1; echo 2'\nfalse && a", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo 1; echo 2'\na | { read x; echo \"x$x\"; cat; }", "alias: could not parse \"echo 1; echo 2\": 1:7: `;` is not a valid word\nxNO_SUCH_COMMAND\n #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='echo x'\nf() { a; }; unalias a; a() { echo func; }; f", "func\n #IGNORE expanded once f is declared in bash"},
		{"shopt -s expand_aliases; alias a='echo x'; a", "x\n #IGNORE only applies from the next line in bash"},
		{"shopt -s expand_aliases; alias a='if true; then'\na echo x", "alias: could not parse \"if true; then\": 1:8: `;` is not a valid word\nNO_SUCH_COMMAND\nexit status 1 #IGNORE not supported yet"},
		{"shopt -s expand_aliases; alias a='(' b='echo x'\na; b\nb", "alias: could not parse \"(\": 1:1: `(` is not a valid word\nNO_SUCH_COMMAND\nx\nx\n #IGNORE not supported yet"},
	}},
	{"case", []runTest{
		{
			"case b in x) echo foo ;; a|b) echo bar ;; esac",
			"bar\n",
		},
		{
			"case b in x) echo foo ;; y|z) echo bar ;; esac",
			"",
		},
		{
			"case foo in bar) echo foo ;; *) echo bar ;; esac",
			"bar\n",
		},
		{
			"case foo in *o*) echo bar ;; esac",
			"bar\n",
		},
		{
			"case foo in '*') echo x ;; f*) echo y ;; esac",
			"y\n",
		},
		{
			`case 0 in [\0]) echo bar ;; esac`,
			"bar\n",
		},
		{
			`case d in [\d]) echo bar ;; esac`,
			"bar\n",
		},
		{
			`case '[' in [) echo match ;; *) echo miss ;; esac`,
			"match\n",
		},
		{
			`case '[abc' in [a*) echo match ;; *) echo miss ;; esac`,
			"match\n",
		},
		{
			`p='a\'; case 'a\' in $p) echo match ;; *) echo miss ;; esac`,
			"match\n",
		},
		{
			`p='[\'; case '[\' in $p) echo match ;; *) echo miss ;; esac; [[ '[\' == $p ]] && echo match`,
			"match\nmatch\n",
		},
		{
			`shopt -s extglob; p='@(a|b\'; case '@(a|b\' in $p) echo match ;; *) echo miss ;; esac`,
			"match\n",
		},
		{
			`x='xa\' p='a\'; echo "${x#x$p}|${x%$p}|${x/%$p/R}"`,
			"|x|xR\n",
		},
		// Bash fails to match a trailing backslash in a few places.
		{
			`x='xa\' p='a\'; echo "${x/$p/R}"`,
			"xR\n #IGNORE bash does not match a trailing backslash with ${x/pat}",
		},
		{
			`p='*\'; case 'a\' in $p) echo match ;; *) echo miss ;; esac`,
			"match\n #IGNORE bash does not match a trailing backslash after *",
		},
		{
			`for c in '[' : ']'; do case $c in [[\::]) echo "$c match" ;; *) echo "$c miss" ;; esac; done`,
			"[ match\n: match\n] miss\n",
		},
		{
			`for c in - , b; do r=; case $c in [-+]) r="$r 1";; esac; case $c in [a-c-+]) r="$r 2";; esac; echo "$c:$r"; done`,
			"-: 1 2\n,:\nb: 2\n",
		},
		{
			`for c in a ']' -; do case $c in [a\]b]) echo "$c match" ;; *) echo "$c miss" ;; esac; done`,
			"a match\n] match\n- miss\n",
		},
		{
			`for c in ']' a 1; do case $c in [[:alpha:]"]"]) echo "$c match" ;; *) echo "$c miss" ;; esac; done`,
			"] match\na match\n1 miss\n",
		},
		{
			`for c in - m; do case $c in [a"-"z]) echo "$c match" ;; *) echo "$c miss" ;; esac; done`,
			"- match\nm miss\n",
		},
		{
			`for c in a b '!' '^'; do case $c in ["!"a]) echo "$c 1" ;; esac; case $c in [\^a]) echo "$c 2" ;; esac; done`,
			"a 1\na 2\n! 1\n^ 2\n",
		},
		{
			"case ab in a*) echo one ;& *b) echo two ;; esac",
			"one\ntwo\n",
		},
		{
			"case ab in a*) echo one ;;& *b) echo two ;; esac",
			"one\ntwo\n",
		},
		{
			"case ab in a*) echo one ;;& *zz) echo two ;; esac",
			"one\n",
		},
		{
			"case ab in a*) echo one ;& *zz) echo two ;; esac",
			"one\ntwo\n",
		},
		{
			"case ab in a*) echo one ;& *zz) echo two ;& *) echo three ;; esac",
			"one\ntwo\nthree\n",
		},
		{
			"f() { case ab in a*) echo one; return ;& *) echo two ;; esac; }; f; echo end",
			"one\nend\n",
		},
		{
			`touch a b; x=']'; echo [ab$x`,
			"a b\n",
		},
	}},
	{"exec", []runTest{
		{
			"$GOSH_PROG 'echo foo'",
			"foo\n",
		},
		{
			"$GOSH_PROG 'echo foo >&2' >/dev/null",
			"foo\n",
		},
		{
			"echo foo | $GOSH_PROG 'cat >&2' >/dev/null",
			"foo\n",
		},
		{
			"$GOSH_PROG 'exit 1'",
			"exit status 1",
		},
		{
			"exec >/dev/null; echo foo",
			"",
		},
		{
			"exec >a; echo foo; cat a >&2",
			"foo\n",
		},
		{
			"exec >a; echo one >b; echo two; cat a b >&2",
			"two\none\n",
		},
		{
			"{ exec >a; echo in; } >b; echo out; cat a b >&2",
			"out\nin\n",
		},

		{"exec", ""},
		{
			"exec builtin echo foo",
			"\"builtin\": executable file not found in $PATH\nexit status 127 #JUSTERR",
		},
		{
			"exec $GOSH_PROG 'echo foo'; echo bar",
			"foo\n",
		},
	}},
	{"return", []runTest{
		{"return", "return: can only `return' from a function or sourced script\nexit status 2"},
		{"f() { return; }; f", ""},
		{"f() { return 2; }; f", "exit status 2"},
		{
			"f() { f; }; f; echo unreachable",
			"f: maximum nesting level exceeded (1000) #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			"f() { f; }; (f); echo unreachable",
			"f: maximum nesting level exceeded (1000) #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			"echo 'source ./a' >a; source ./a; echo unreachable",
			"source: maximum nesting level exceeded (1000) #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`x='eval "$x"'; eval "$x"; echo unreachable`,
			"eval: maximum nesting level exceeded (1000) #SKIP bash has no limit by default, so it may crash or hang",
		},

		{"f() { echo foo; return; echo bar; }; f", "foo\n"},
		{"f1() { :; }; f2() { f1; return; }; f2", ""},
		{"f() { false; return; }; f; echo $?", "1\n"},
		{"echo 'false; return' >a; source ./a", "exit status 1"},
		{"echo 'return' >a; source ./a", ""},
		{"echo 'return' >a; source ./a; return", "return: can only `return' from a function or sourced script\nexit status 2"},
		{"echo 'return 2' >a; source ./a", "exit status 2"},
		{"echo 'echo foo; return; echo bar' >a; source ./a", "foo\n"},
	}},
	{"memory", []runTest{
		// memory limits: strings, arrays, and command substitutions growing without bound
		{
			`s=x; for i in {1..10}; do s="$s $s"; done; a=({1..300}$s); echo ${#a[@]}`,
			"307200\n",
		},
		{
			`s=x; for i in {1..20}; do s=$s$s; done; for i in {1..20}; do a+=("$s"); done; x=${!a[@]}; echo ${#x}`,
			"49\n",
		},
		{
			"s=x; for i in {1..22}; do s=$s$s; done; y=${x:-${x:-${x:-${x:-$s}}}}; echo ${#y}",
			"4194304\n",
		},
		{
			`f() { if (($1 > 0)); then eval "f $(($1 - 1))"; fi; }; f 900; echo done`,
			"done\n",
		},
		{
			`o='{ ' c='}; '; for i in {1..10}; do o=$o$o c=$c$c; done; eval "f() { $o f; $c }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`o='(' c=')'; for i in {1..12}; do o=$o$o c=$c$c; done; eval "f() { echo \$(( $o\$(f)$c )); }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`o='${x:-' c='}'; for i in {1..13}; do o=$o$o c=$c$c; done; eval "f() { echo \"$o\$(f)$c\"; }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`o='! '; for i in {1..13}; do o=$o$o; done; eval "f() { [[ $o\$(f) ]]; }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`o='${x:-' c='}'; for i in {1..13}; do o=$o$o c=$c$c; done; eval "f() { echo \"$o\$(<\"\$(f)\")$c\"; }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`o={ c=,c}; for i in {1..13}; do o=$o$o c=$c$c; done; eval "f() { echo $o{a,b\$(f)}$c; }"; f; echo unreachable`,
			"statement nesting is deeper than 10000 levels #SKIP bash has no limit by default, so it may crash or hang",
		},
		{
			`f() { if (($1 > 0)); then echo $(( $(f $(($1 - 1))) + 1 )); else echo 0; fi; }; f 200`,
			"200\n",
		},
		{
			`set -- '!'; for i in {1..14}; do set -- "$@" "$@"; done; test "$@" x`,
			"1:58: nesting is deeper than 10000 levels\nexit status 2 #IGNORE bash has no limit",
		},
		{
			`set -- x -a; for i in {1..14}; do set -- "$@" "$@"; done; [ "$@" x ]`,
			"1:59: nesting is deeper than 10000 levels\nexit status 2 #IGNORE bash has no nesting limit",
		},
		{
			`set -- '('; for i in {1..14}; do set -- "$@" "$@"; done; test "$@" x`,
			"1:58: nesting is deeper than 10000 levels\nexit status 2 #IGNORE bash has no limit",
		},
		{
			`set -- '!' '!'; for i in {1..10}; do set -- "$@" "$@"; done; test "$@" x -a x -o '' && echo ok`,
			"ok\n",
		},
		{
			`set -- builtin; for i in {1..17}; do set -- "$@" "$@"; done; "$@" echo chained`,
			"chained\n",
		},
		{
			`set -- command; for i in {1..17}; do set -- "$@" "$@"; done; "$@" echo chained`,
			"chained\n",
		},
		{
			`e='elif false; then :; '; for i in {1..11}; do e=$e$e; done; eval "if false; then :; $e elif true; then echo last; fi"; eval "if false; then :; $e else echo else; fi"`,
			"last\nelse\n",
		},
		{
			`o='{ ' c='}; '; for i in {1..11}; do o=$o$o c=$c$c; done; eval "$o echo nested; $c"`,
			"nested\n",
		},
	}},
	{"command", []runTest{
		{"command", ""},
		{"command -o echo", "command: invalid option \"-o\"\nexit status 2 #JUSTERR"},
		{"command -vo echo", "command: invalid option \"-o\"\nexit status 2 #JUSTERR"},
		{"echo() { :; }; echo foo", ""},
		{"echo() { :; }; command echo foo", "foo\n"},
		{"command -v does-not-exist", "exit status 1"},
		{"foo() { :; }; command -v foo", "foo\n"},
		{"foo() { :; }; command -v does-not-exist foo", "foo\n"},
		{"command -v echo", "echo\n"},
		{"[[ $(command -v $PATH_PROG) == $PATH_PROG ]]", "exit status 1"},
	}},
	{"cmd-subst", []runTest{
		{
			"echo foo $(printf bar)",
			"foo bar\n",
		},
		{
			"echo foo $(echo bar)",
			"foo bar\n",
		},
		{
			"$(echo echo foo bar)",
			"foo bar\n",
		},
		{
			"for i in 1 $(echo 2 3) 4; do echo $i; done",
			"1\n2\n3\n4\n",
		},
		{
			"echo 1$(echo 2 3)4",
			"12 34\n",
		},
		{
			`mkdir d; [[ $(cd d && pwd) == "$(pwd)" ]]`,
			"exit status 1",
		},
		{
			"a=sub true & { a=main $ENV_PROG | grep '^a='; }",
			"a=main\n",
		},
		{
			"echo foo >f; echo $(cat f); echo $(<f)",
			"foo\nfoo\n",
		},
		{
			"echo foo >f; echo $(<f; echo bar)",
			"bar\n",
		},
		{
			// A missing file is reported once, failing only the substitution.
			`{ echo "a$(<nonexist)b"; echo $?; } 2>err; readarray -t l <err; echo ${#l[@]}`,
			"ab\n0\n1\n",
		},
		{
			"{ x=$(<nonexist); echo $?; } 2>/dev/null",
			"1\n",
		},
		{
			"echo a >f; x=$(false)$(<f); echo $? $x",
			"0 a\n",
		},
		{
			`( echo "a$(<${x?})b" ) 2>err; echo $?; readarray -t l <err; echo ${#l[@]}`,
			"1\n1\n",
		},
		{
			"$(false); echo $?; $(exit 3); echo $?; $(true); echo $?",
			"1\n3\n0\n",
		},
		{
			"foo=$(false); echo $?; echo foo $(false); echo $?",
			"1\nfoo\n0\n",
		},
		{
			"$(false) $(true); echo $?; $(true) $(false); echo $?",
			"0\n1\n",
		},
		{
			"foo=$(false) $(true); echo $?; foo=$(true) $(false); echo $?",
			"1\n0\n",
		},
	}},
	{"pipes", []runTest{
		{
			"echo foo | sed 's/o/a/g'",
			"faa\n",
		},
		{
			"echo foo | false | true",
			"",
		},
		{
			"true $(true) | true", // used to panic
			"",
		},
		{
			// The first command in the block used to consume stdin, even
			// though it shouldn't be. We just want to run any arbitrary
			// non-builtin program that doesn't consume stdin.
			"echo foo | { $ENV_PROG >/dev/null; cat; }",
			"foo\n",
		},
	}},
	{"redirects", []runTest{
		{"cat <<EOF && [[ a ]] && let x=1\nl1\nEOF\necho $x", "l1\n1\n"},
		{"case a in a) cat <<EOF;; b)\nl1\nEOF\nesac", "l1\n"},
		{
			"echo foo >&5",
			"unhandled >& arg: \"5\"\nexit status 1 #JUSTERR",
		},
		{
			"echo foo 5>a",
			"unsupported redirect fd: 5\nexit status 1 #IGNORE only fds 0 to 2 can be redirected",
		},
		{
			"echo foo >|a",
			"unhandled redirect op: >|\nexit status 1 #IGNORE the >| redirect is not supported",
		},
		{
			"echo foo >a; read -r line <>a",
			"unhandled redirect op: <>\nexit status 1 #IGNORE the <> redirect is not supported",
		},
		{
			"echo foo >&1 | sed 's/o/a/g'",
			"faa\n",
		},
		{
			"echo foo >&2 | sed 's/o/a/g'",
			"foo\n",
		},
		{
			// |& adds 2>&1 after the command's own redirections.
			"echo foo >&2 |& sed 's/o/a/g'",
			"foo\n",
		},
		{"{ echo foo >&2; } |& sed 's/o/a/g'", "faa\n"},
		{"{ echo foo >&2; } 2>/dev/null |& sed 's/o/a/g'", "faa\n"},
		{"if true; then echo foo >&2; fi 2>/dev/null |& sed 's/o/a/g'", "faa\n"},
		{
			// Only the command right before |& has its stderr piped.
			"{ echo foo >&2; } | { cat >/dev/null; echo bar >&2; } |& sed 's/[oa]/x/g'",
			"foo\nbxr\n",
		},
		{
			"shopt -s lastpipe; { echo foo >&2; } | { cat >/dev/null; echo bar >&2; } |& sed 's/[oa]/x/g'",
			"foo\nbxr\n",
		},
		{
			// A failed redirection is reported before the 2>&1.
			"mkdir a; { echo foo >a |& wc -l | tr -d ' '; } 2>/dev/null",
			"0\n",
		},
		{
			"echo foo >/dev/null; echo bar",
			"bar\n",
		},
		{"read x </dev/null; echo $?", "1\n"},
		// The shell's own streams, which need not be those of the process,
		// such as Go buffers given via StdIO.
		{"echo foo >/dev/stdout", "foo\n"},
		{"echo foo >/dev/stderr", "foo\n"},
		{"echo foo >>/dev/fd/1", "foo\n"},
		{"echo foo >/dev/fd/2", "foo\n"},
		{"echo foo &>/dev/stderr", "foo\n"},
		{"{ echo foo >/dev/stderr; } 2>/dev/null", ""},
		{"{ echo foo >/dev/stdout; } >a; cat a", "foo\n"},
		{"echo foo | { read x </dev/stdin; echo $x; }", "foo\n"},
		{"echo foo | { read x </dev/fd/0; echo $x; }", "foo\n"},
		{"echo foo | { x=$(</dev/stdin); echo $x; }", "foo\n"},
		{"echo 'echo foo' | source /dev/stdin", "foo\n"},
		{"echo foo >/dev/fd/7", "open /dev/fd/7: bad file descriptor\nexit status 1 #JUSTERR"},
		{"echo foo </dev/fd/9", "open /dev/fd/9: bad file descriptor\nexit status 1 #JUSTERR"},
		{"exec <&-; cat </dev/stdin", "open /dev/stdin: bad file descriptor\nexit status 1 #JUSTERR"},
		{"exec <&-; source /dev/stdin", "source: open /dev/stdin: bad file descriptor\nexit status 1 #JUSTERR"},
		{
			">a; echo foo >>b; wc -c <a >>b; cat b | tr -d ' '",
			"foo\n0\n",
		},
		{
			"echo foo >a; <a",
			"",
		},
		{
			"echo foo >a; mkdir b; cd b; cat <../a",
			"foo\n",
		},
		{
			"echo foo >a; wc -c <a | tr -d ' '",
			"4\n",
		},
		{
			"echo foo >>a; echo bar &>>a; wc -c <a | tr -d ' '",
			"8\n",
		},
		{
			"{ echo a; echo b >&2; } &>/dev/null",
			"",
		},
		{
			"sed 's/o/a/g' <<EOF\nfoo$foo\nEOF",
			"faa\n",
		},
		{
			"sed 's/o/a/g' <<'EOF'\nfoo$foo\nEOF",
			"faa$faa\n",
		},
		{
			"sed 's/o/a/g' <<EOF\n\tfoo\nEOF",
			"\tfaa\n",
		},
		{
			"sed 's/o/a/g' <<EOF\nfoo\nEOF",
			"faa\n",
		},
		{
			"cat <<EOF\n~/foo\nEOF",
			"~/foo\n",
		},
		{
			"sed 's/o/a/g' <<<foo$foo",
			"faa\n",
		},
		{
			"cat <<-EOF\n\tfoo\nEOF",
			"foo\n",
		},
		{
			"cat <<-EOF\n\tfoo\n\nEOF",
			"foo\n\n",
		},
		{
			"cat <<-EOF\n\n\tfoo\nEOF",
			"\nfoo\n",
		},
		{
			"x=v; cat <<-EOF\n$x\tfoo\n\t$x\t\tbar\nEOF",
			"v\tfoo\nv\t\tbar\n",
		},
		{
			"cat <<-EOF\nfoo\\\n\tbar\nEOF",
			"foo\tbar\n",
		},
		{
			"cat <<EOF\nfoo\\\nbar\nEOF",
			"foobar\n",
		},
		// Bash compares lines with the stop word once escaped newlines are removed.
		{
			"cat <<EOF\na\nE\\\nO\\\nF\necho b",
			"a\nEOF\necho b\n #IGNORE the escaped newlines stop the heredoc from closing",
		},
		{
			"x=v; cat <<EOF\n${x}EOF\nEOF",
			"vEOF\n",
		},
		{
			"cat <<EOF\n$(echo a)EOF\nEOF",
			"aEOF\n",
		},
		{
			"x=v; cat <<-EOF\n$x\tEOF\n\tEOF",
			"v\tEOF\n",
		},
		{
			"x=v; cat <<A; cat <<B\na\nA\n${x}B\nB",
			"a\nvB\n",
		},
		{
			"cat <<EOF\nfoo\\\nEOF\nEOF",
			"fooEOF\n",
		},
		{
			"cat <<EOF\n\\\nEOF\necho after",
			"after\n",
		},
		{
			"cat <<EOF\nfoo\n\\\nEOF\necho after",
			"foo\nafter\n",
		},
		{
			"cat <<-EOF\n\\\n\tEOF\necho after",
			"after\n",
		},
		{
			"cat <<-EOF\n\t\\\n\t\\\n\t\tEOF\necho after",
			"after\n",
		},
		{
			"cat <<'EOF'\nfoo\\\nbar\nEOF",
			"foo\\\nbar\n",
		},
		{
			"cat <<'\\'\nfoo\n\\\necho after",
			"foo\nafter\n",
		},
		{
			"cat <<'\\'\n\\\necho after",
			"after\n",
		},
		{
			"cat <<'\\'; cat <<'B'\n\\\nb\nB\necho after",
			"b\nafter\n",
		},
		{
			"cat <<'\\'; cat <<B\n\\\nB\necho after",
			"after\n",
		},
		{
			"cat <<'\\'; cat <<'\\'\n\\\nb\n\\\necho after",
			"b\nafter\n",
		},
		{
			"cat <<'EOF'\nback\\\\slash dollar\\$x tick\\`y\nEOF",
			"back\\\\slash dollar\\$x tick\\`y\n",
		},
		{
			"cat <<-'EOF'\n\ttab\\$stripped\n\tEOF",
			"tab\\$stripped\n",
		},
		{
			"cat <<\\EOF\ndollar\\$x\nEOF",
			"dollar\\$x\n",
		},
		{
			"cat <<'EOF'\n$HOME `echo hi` $(echo hi) $((1+1))\nEOF",
			"$HOME `echo hi` $(echo hi) $((1+1))\n",
		},
		{
			"cat <<\"EOF\"\ndollar\\$x\nEOF",
			"dollar\\$x\n",
		},
		{
			"x=val; cat <<'EOF'2\n$x $(echo subst)\nEOF2",
			"$x $(echo subst)\n",
		},
		{
			"x=val; cat <<\"EOF\"2\n$x $(echo subst)\nEOF2",
			"$x $(echo subst)\n",
		},
		{
			"x=' after'; cat <<\"echo\\$x\"\nbody\necho\\$x\necho$x",
			"body\necho\\$x\n",
		},
		{
			"cat <<EOF\nEOF",
			"",
		},
		{
			"cat <<'EOF'\nEOF",
			"",
		},
		{
			"cat <<-EOF\n\tEOF",
			"",
		},
		// Bash ends a heredoc at EOF or a closing backquote, warning on stderr,
		// and adds a newline to its last line if it lacks one.
		{
			"exec 2>/dev/null\ncat <<EOF",
			"",
		},
		{
			"exec 2>/dev/null\ncat <<EOF\nfoo\n",
			"foo\n",
		},
		{
			"exec 2>/dev/null\ncat <<EOF\nfoo",
			"foo\n",
		},
		{
			"exec 2>/dev/null\ncat <<EOF\nfoo $((1+2))",
			"foo 3\n",
		},
		{
			"exec 2>/dev/null\ncat <<'EOF'\nfoo\\",
			"foo\\\n",
		},
		{
			"exec 2>/dev/null\ncat <<-EOF\n\tfoo\n\tbar",
			"foo\nbar\n",
		},
		{
			"exec 2>/dev/null\ncat <<-EOF\n\tfoo\n\t",
			"foo\n\n",
		},
		{
			"exec 2>/dev/null\nx=v; cat <<-EOF\n$x\t",
			"v\t\n",
		},
		{
			"exec 2>/dev/null\ncat <<EOF 2>/dev/null || cat <<EOF\nfoo\nEOF",
			"foo\n",
		},
		{
			"exec 2>/dev/null\necho \"`cat <<EOF; echo bar\nfoo`\"",
			"foo\nbar\n",
		},
		{
			"exec 2>/dev/null\nx=`cat <<EOF`\necho \"[$x]\"",
			"[]\n",
		},
		{
			"exec 2>/dev/null\nx=$(cat <<'EOF'\nfoo\nEOF)\necho \"[$x]\"",
			"[foo]\n",
		},
		{
			"cat <<EOF\nfoo\\\"bar\\baz\nEOF",
			"foo\\\"bar\\baz\n",
		},
		{
			"cat <<EOF\n \\\\ \\$ \\` \nEOF",
			" \\ $ ` \n",
		},
		{
			// The error message is capitalized on some platforms, such as js.
			"mkdir a; { echo foo >a; } |& grep -q -i 'is a directory'",
			"",
		},
		{
			"echo foo 1>&1 | sed 's/o/a/g'",
			"faa\n",
		},
		{
			"echo foo 2>&2 |& sed 's/o/a/g'",
			"faa\n",
		},
		{
			"printf 2>&1 | sed 's/.*usage.*/foo/'",
			"foo\n",
		},
		{
			"mkdir a && cd a && echo foo >b && cd .. && cat a/b",
			"foo\n",
		},
		{
			"echo foo 2>&-; :",
			"foo\n",
		},
		{
			// `>&-` closes stdout or stderr. Note that any writes result in errors.
			"echo foo >&- 2>&-; :",
			"",
		},
		{
			"echo foo | sed $(read line 2>/dev/null; echo 's/o/a/g')",
			"",
		},
		{
			// `<&-` closes stdin, to e.g. ensure that a subshell does not consume
			// the standard input shared with the parent shell.
			// Note that any reads result in errors.
			"echo foo | sed $(exec <&-; read line 2>/dev/null; echo 's/o/a/g')",
			"faa\n",
		},
		{
			// Concurrent pipe commands used to cause races when modifying the environment.
			"a=1 b=2 c=3 d=4 e=5 : | a=1 b=2 c=3 d=4 e=5 : | a=1 b=2 c=3 d=4 e=5 : | a=1 b=2 c=3 d=4 e=5 :",
			"",
		},

		// /dev/null
		{"echo foo >/dev/null", ""},
		{"cat </dev/null", ""},
	}},
	{"jobs", []runTest{
		// background/wait
		{"wait", ""},
		{"wait foo", "wait: pid foo is not a child of this shell\nexit status 1 #JUSTERR"},
		{"sleep 0.01 & wait --; echo $?", "0\n"},
		{"{ exit 3; } & wait -- $!; echo $?", "3\n"},
		{"{ true; } & wait", ""},
		{"{ false; } & wait", ""},
		{"{ sleep 0.01; true; } & wait", ""},
		{"{ sleep 0.01; false; } & wait", ""},
		{
			"{ echo foo; } & wait; echo bar",
			"foo\nbar\n",
		},
		{
			"{ echo foo & wait; } & wait; echo bar",
			"foo\nbar\n",
		},
		{`mkdir d; old=$PWD; cd d & wait; [[ $old == "$PWD" ]]`, ""},
		{
			"f() { echo 1; }; { sleep 0.01; f; } & f() { echo 2; }; wait",
			"1\n",
		},
		{"[[ -n $! ]]", "exit status 1"},
		{"true & [[ -n $! ]]", ""},
		{"true & true;  [[ -n $! ]]", ""},
		{"true & pid=$!; wait $pid", ""},
		{"false & pid=$!; wait $pid", "exit status 1"},
		{"{ sleep 0.01; true; } & pid=$!; wait $pid", ""},
		{"{ sleep 0.01; false; } & pid=$!; wait $pid", "exit status 1"},
		{"(true) & ok=$!; (false) & fail=$!; wait $ok $fail", "exit status 1"},
		{"(true) & ok=$!; (false) & ignore=$!; wait $ok", ""},
		{"echo foo | true | false & wait $!", "exit status 1"},
		{"echo foo | false | true & wait $!", ""},
		{"f() { false & true; }; f; wait $!", "exit status 1"},
		// Bash only negates the status of a pipeline it waits for.
		{"! true & wait $!", ""},
		{"! false | false & wait $!", "exit status 1"},
		{"! & wait $!", ""},
		{"! false && false & wait $!", "exit status 1"},
		// Background jobs keep using the files redirected by their parents.
		{"{ (sleep 0.01; echo foo) & } >a; wait; cat a", "foo\n"},
		{"f() { (sleep 0.01; echo foo) & }; f >a; wait; cat a", "foo\n"},
		{`{ (sleep 0.01; read x; echo "$x") & } <<< foo; wait`, "foo\n"},
		// $! stays a fake PID here because runTests installs exec middleware;
		// TestBackgroundRealPID covers the default exec handler.
		{"sleep 0.01 & case $! in g*) echo fake ;; *) echo real ;; esac; wait", "fake\n #IGNORE bash uses real PIDs"},
		{"{ { sleep 0.1; echo child-finished; >done; } & } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},
		{"{ { { sleep 0.1; echo child-finished; >done; } & } & } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},
		{"{ ( { sleep 0.1; echo child-finished; >done; } & ); } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},
		{"{ true | { { sleep 0.1; echo child-finished; >done; } & }; } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},
		{"{ : <({ sleep 0.1; echo child-finished >&2; >done; } &); } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},
		{"{ x=$({ sleep 0.1; echo child-finished >&2; >done; } &); } & wait; until [ -e done ]; do sleep 0.01; done", "child-finished\n"},

		// job control
		{"jobs", ""},
		{"jobs -Z", "jobs: invalid option \"-Z\"\nexit status 2 #JUSTERR"},
		{"sleep 10 & jobs; kill %1", "[1]+  Running                    sleep 10 &\n"},
		{"true & wait $!; jobs $! 2>/dev/null; echo $?", "1\n"},
		{"sleep 0.01 & disown; jobs $! 2>/dev/null; echo $?", "1\n"},
		{"true & while kill -0 $! 2>/dev/null; do sleep 0.01; done; jobs %1 %1 2>/dev/null; echo $?", "[1]+  Done                       true\n1\n"},
		{"sleep 10 & sleep 10 & jobs; kill %1 %2", "[1]-  Running                    sleep 10 &\n[2]+  Running                    sleep 10 &\n"},
		{"sleep 10 & p=$!; jobs -p >out; kill %%; [[ $(<out) == \"$p\" ]]", ""},
		{"f() { until [ -e go ]; do sleep 0.01; done; false; }; f & >go; while kill -0 $! 2>/dev/null; do sleep 0.01; done; jobs -p >/dev/null; jobs; jobs", "[1]+  Exit 1                     f\n"},
		{"sleep 10 & jobs -n; jobs -n; jobs; kill %1", "[1]+  Running                    sleep 10 &\n[1]+  Running                    sleep 10 &\n"},
		{"sleep 10 & sleep 10 & jobs %1 >/dev/null; jobs -n; jobs -n %1; echo $?; kill %1 %2", "[2]+  Running                    sleep 10 &\n0\n"},
		{"sleep 10 & jobs -p >/dev/null; jobs -pn; jobs -n; kill %1", "[1]+  Running                    sleep 10 &\n"},
		{"sleep 10 & p=$!; jobs -np >out; kill %1; [[ $(<out) == \"$p\" ]]", ""},
		{"f() { until [ -e go ]; do sleep 0.01; done; false; }; f & >go; while kill -0 $! 2>/dev/null; do sleep 0.01; done; jobs -n; jobs -n", "[1]+  Exit 1                     f\n"},
		{"sleep 10 & jobs >/dev/null; kill %1; wait %1; jobs -n", ""},
		{"sleep 10 & jobs >/dev/null; kill %1; while kill -0 $! 2>/dev/null; do sleep 0.01; done; jobs -n; jobs -n", "[1]+  Terminated                 sleep 10\n"},
		{"true & wait $!; jobs -n; sleep 10 & disown; jobs -n; kill $!", ""},
		{"sleep 10 & sleep 10 & kill %sleep; echo $?; kill %1 %2", "kill: sleep: ambiguous job spec\n1\n"},
		{"sleep 10 & sleep 10 & jobs %1; kill %+ %-; wait %1; echo $?; wait %2; echo $?", "[1]-  Running                    sleep 10 &\n143\n143\n"},
		{"sleep 10 & p=$!; kill $p; wait $p; echo $?", "143\n"},
		{"sleep 10 & kill -s TERM %1; wait %1; echo $?", "143\n"},
		{"sleep 10 & kill -n 1 %1; wait $!; echo $?", "129\n #IGNORE bash prints a Hangup message"},
		{"sleep 10 & kill -0 %1; echo $?; kill %1", "0\n"},
		{"f() { until [ -e go ]; do sleep 0.01; done; false; }; f & >go; while kill -0 $! 2>/dev/null; do sleep 0.01; done; jobs; jobs", "[1]+  Exit 1                     f\n"},
		{"true & wait; sleep 10 & jobs; kill %%", "[2]+  Running                    sleep 10 &\n #IGNORE bash reuses job numbers"},
		{"sleep 0.1 & disown; jobs; wait; echo $?; kill %1", "0\nkill: %1: no such job\nexit status 1"},
		{"kill %9", "kill: %9: no such job\nexit status 1"},
		{"kill 1", "kill: 1: no such job\nexit status 1 #SKIP only our own jobs can be signalled; bash would signal init"},
		{"wait %9", "wait: %9: no such job\nexit status 127"},
		{"kill", "kill: usage: kill [-s sigspec | -n signum | -sigspec] pid | jobspec ... or kill -l [sigspec]\nexit status 2"},
		{"kill -l 9; kill -l TERM", "KILL\n15\n"},
		{"kill -l NOPE; kill -STOP %1", "kill: NOPE: invalid signal specification\nkill: STOP: invalid signal specification\nexit status 1 #JUSTERR"},
		{"fg; sleep 0.01 & bg", "fg: no job control\nbg: no job control\nexit status 1"},
		// The parent and child shells should not cause data races when setting env vars.
		// Note that we can't use `echo $var`, as it seems to write newlines separately,
		// which can cause them to get mixed up between concurrent subshells.
		{
			"{ for n in {0..9}; do { echo -n $n$'\n'; } & done; wait; } | sort",
			"0\n1\n2\n3\n4\n5\n6\n7\n8\n9\n",
		},
		{
			"outer=val; for n in {0..9}; do { echo -n $outer$'\n'; } & outer=val; done; wait",
			"val\nval\nval\nval\nval\nval\nval\nval\nval\nval\n",
		},
		{
			"for n in {0..9}; do { inner=val; } & echo $inner; done",
			"\n\n\n\n\n\n\n\n\n\n",
		},
		{
			"exit 2 & bg1=$!; exit 0 & bg2=$!; wait $bg1 $bg2; echo $?",
			"0\n",
		},
		{
			"exit 2 & bg1=$!; exit 4 & bg2=$!; wait $bg1 $bg2; echo $?",
			"4\n",
		},
	}},
	{"bash-test", []runTest{
		{
			"[[ a ]]",
			"",
		},
		{
			"[[ '' ]]",
			"exit status 1",
		},
		{
			"[[ '' ]]; [[ a ]]",
			"",
		},
		{
			"[[ ! (a == b) ]]",
			"",
		},
		{
			"[[ a != b ]]",
			"",
		},
		{
			"[[ a && '' ]]",
			"exit status 1",
		},
		{"x=0; [[ a == b && $((x++)) ]]; [[ a == a || $((x++)) ]]; echo $x", "0\n"},
		{
			"[[ a || '' ]]",
			"",
		},
		{
			"[[ a > 3 ]]",
			"",
		},
		{
			"[[ a < 3 ]]",
			"exit status 1",
		},
		{
			"[[ 3 == 03 ]]",
			"exit status 1",
		},
		{
			"[[ a -eq b ]]",
			"",
		},
		{
			"[[ 3 -eq 03 ]]",
			"",
		},
		{
			"[[ 3 -ne 4 ]]",
			"",
		},
		{
			"[[ 3 -le 4 ]]",
			"",
		},
		{
			"[[ 3 -ge 4 ]]",
			"exit status 1",
		},
		{
			"[[ 3 -ge 3 ]]",
			"",
		},
		{
			"[[ 3 -lt 4 ]]",
			"",
		},
		{
			"[[ ' 3' -lt '4 ' ]]",
			"",
		},
		{
			"[[ 3 -gt 4 ]]",
			"exit status 1",
		},
		{
			"[[ 3 -gt 3 ]]",
			"exit status 1",
		},
		// Unlike with test and [, the operands are arithmetic expressions.
		{"[[ 1+1 -eq 2 ]] && echo yes", "yes\n"},
		{"x=y y=5; [[ x -eq 5 && 'x + 1' -gt 5 && 0x10 -eq 16 ]] && echo yes", "yes\n"},
		{"x=0; [[ x++ -eq 0 ]]; echo $x", "1\n"},
		{"x=0; [[ x++ -eq $x ]] && echo $x", "1\n"},
		{"exec 2>/dev/null; [[ 1/0 -eq 0 ]]; echo $?; [[ 1/0 -eq 0 || 1 -eq 1 ]]; echo $?; [[ 08 -eq 8 ]]; echo $?", "1\n0\n1\n"},
		{
			"[[ a -nt a || a -ot a ]]",
			"exit status 1",
		},
		{
			"touch -t 202111050000.30 a b; [[ a -nt b || a -ot b ]]",
			"exit status 1",
		},
		{
			"touch -t 202111050200.00 a; touch -t 202111060100.00 b; [[ a -nt b ]]",
			"exit status 1",
		},
		{
			"touch -t 202111050000.00 a; touch -t 202111060000.00 b; [[ a -ot b ]]",
			"",
		},
		{
			">a; [[ a -nt b ]]",
			"",
		},
		{
			">a; [[ a -ot b ]]",
			"exit status 1",
		},
		{
			">b; [[ a -nt b ]]",
			"exit status 1",
		},
		{
			">b; [[ a -ot b ]]",
			"",
		},
		{
			"[[ a -ef b ]]",
			"exit status 1",
		},
		{
			">a >b; [[ a -ef b ]]",
			"exit status 1",
		},
		{
			">a; [[ a -ef a ]]",
			"",
		},
		{
			">a; ln a b; [[ a -ef b ]]",
			"",
		},
		{
			">a; ln -s a b; [[ a -ef b ]]",
			"",
		},
		{
			"[[ -z 'foo' || -n '' ]]",
			"exit status 1",
		},
		{
			"[[ -z '' && -n 'foo' ]]",
			"",
		},
		{
			"a=x b=''; [[ -v a && -v b && ! -v c ]]",
			"",
		},
		{
			"[[ abc == *b* ]]",
			"",
		},
		{
			"[[ abc != *b* ]]",
			"exit status 1",
		},
		{
			"[[ *b = '*b' ]]",
			"",
		},
		{
			"[[ ab == a. ]]",
			"exit status 1",
		},
		{
			`x='*b*'; [[ abc == $x ]]`,
			"",
		},
		{
			`x='*b*'; [[ abc == "$x" ]]`,
			"exit status 1",
		},
		{
			`[[ abc == \a\bc ]]`,
			"",
		},
		{
			"[[ abc != *b'*' ]]",
			"",
		},
		{
			"[[ a =~ b ]]",
			"exit status 1",
		},
		{
			"[[ foo =~ foo && foo =~ .* && foo =~ f.o ]]",
			"",
		},
		{
			"[[ foo =~ oo ]] && echo foo; [[ foo =~ ^oo$ ]] && echo bar || true",
			"foo\n",
		},
		{
			"[[ a =~ [ ]]",
			"exit status 2 #JUSTERR",
		},
		{
			"[[ a__b__c =~ _*(b_*) ]]; echo ${BASH_REMATCH[0]}; echo ${BASH_REMATCH[1]}",
			"__b__\nb__\n",
		},
		{
			// Quoted and escaped characters match literally.
			`[[ axb =~ a\.b ]] && echo 1; [[ axb =~ "a.b" ]] && echo 2; r=a.b; [[ axb =~ $r ]] && echo 3; [[ axb =~ "$r" ]] && echo 4; [[ 'a\b' =~ ^a\\b$ ]] && echo 5`,
			"3\n5\n",
		},
		{
			"[[ -e a ]] && echo x; >a; [[ -e a ]] && echo y",
			"y\n",
		},
		{
			"ln -s b a; [[ -e a ]] && echo x; >b; [[ -e a ]] && echo y",
			"y\n",
		},
		{
			"[[ -f a ]] && echo x; >a; [[ -f a ]] && echo y",
			"y\n",
		},
		{
			"[[ -e a ]] && echo x; mkdir a; [[ -e a ]] && echo y",
			"y\n",
		},
		{
			"[[ -d a ]] && echo x; mkdir a; [[ -d a ]] && echo y",
			"y\n",
		},
		{
			"[[ -r a ]] && echo x; >a; [[ -r a ]] && echo y",
			"y\n",
		},
		{
			"[[ -w a ]] && echo x; >a; [[ -w a ]] && echo y",
			"y\n",
		},
		{
			"[[ -s a ]] && echo x; echo body >a; [[ -s a ]] && echo y",
			"y\n",
		},
		{
			"[[ -L a ]] && echo x; ln -s b a; [[ -L a ]] && echo y;",
			"y\n",
		},
		{
			"[[ \"multiline\ntext\" == *text* ]] && echo x; [[ \"multiline\ntext\" == *multiline* ]] && echo y",
			"x\ny\n",
		},
		// * should match a newline
		{
			"[[ \"multiline\ntext\" == multiline*text ]] && echo x",
			"x\n",
		},
		{
			"[[ \"multiline\ntext\" == text ]]",
			"exit status 1",
		},
		{
			`case $'a\nb' in a*b) echo match ;; esac`,
			"match\n",
		},
		{
			`a=$'a\nb'; echo "${a/a*b/sub}"`,
			"sub\n",
		},
		{
			"mkdir a; cd a; test -f b && echo x; >b; test -f b && echo y",
			"y\n",
		},
		{
			">a; [[ -b a ]] && echo block; [[ -c a ]] && echo char; true",
			"",
		},
		{
			"[[ -e /dev/sda ]] || { echo block; exit; }; [[ -b /dev/sda ]] && echo block; [[ -c /dev/sda ]] && echo char; true",
			"block\n",
		},
		{
			"[[ -e /dev/nvme0n1 ]] || { echo block; exit; }; [[ -b /dev/nvme0n1 ]] && echo block; [[ -c /dev/nvme0n1 ]] && echo char; true",
			"block\n",
		},
		{
			"[[ -e /dev/tty ]] || { echo char; exit; }; [[ -b /dev/tty ]] && echo block; [[ -c /dev/tty ]] && echo char; true",
			"char\n",
		},
		{"[[ -t 1 ]]", "exit status 1"},
		{"[[ -t 1234 ]]", "exit status 1"},
		{"[[ -o wrong ]]", "exit status 1"},
		{"[[ -o errexit ]]", "exit status 1"},
		{"set -e; [[ -o errexit ]]", ""},
		{"[[ -o noglob ]]", "exit status 1"},
		{"set -f; [[ -o noglob ]]", ""},
		{"[[ -o allexport ]]", "exit status 1"},
		{"set -a; [[ -o allexport ]]", ""},
		{"[[ -o nounset ]]", "exit status 1"},
		{"set -u; [[ -o nounset ]]", ""},
		{"[[ -o noexec ]]", "exit status 1"},
		{"set -n; [[ -o noexec ]]", ""}, // actually does nothing, but oh well
		{"[[ -o pipefail ]]", "exit status 1"},
		{"set -o pipefail; [[ -o pipefail ]]", ""},
		{"[[ a == x && b == x || c == c ]]", ""},
		{"[[ ! a == x && b == x ]]", "exit status 1"},
		{"[[ (a == x && b == x) || c == c ]]", ""},
		{"[[ a == x && (b == x || c == c) ]]", "exit status 1"},
	}},
	{"classic-test", []runTest{
		{
			"[",
			"1:1: [: missing matching ]\nexit status 2 #JUSTERR",
		},
		{
			"[ a",
			"1:1: [: missing matching ]\nexit status 2 #JUSTERR",
		},
		{
			"[ a b c ]",
			"1:1: not a valid test operator: `b`\nexit status 2 #JUSTERR",
		},
		{
			"[ a -a ]",
			"1:1: a: unary operator expected\nexit status 2 #JUSTERR",
		},
		// Only "-a" and "-o" can join other tests.
		{"[ a = b = c ]", "1:1: = must follow a word\nexit status 2 #JUSTERR"},
		{"[ -n a = b ]", "1:1: = must follow a word\nexit status 2 #JUSTERR"},
		{"[ -n a -eq 1 ]", "1:1: -eq must follow a word\nexit status 2 #JUSTERR"},
		{"[ ! a = b = c ]", "1:1: = must follow a word\nexit status 2 #JUSTERR"},
		{"[ '(' a ')' = b ]", "1:1: = must follow a word\nexit status 2 #JUSTERR"},
		{"[ '(' a = a ')' -a b ]", ""},
		// Only the first error is reported.
		{"[ a = b c d ]", "1:1: not a valid test operator: `c`\nexit status 2 #JUSTERR"},
		{"[ a ]", ""},
		{"[ -n ]", ""},
		{"[ '-n' ]", ""},
		{"[ -z ]", ""},
		{"[ ! ]", ""},
		{"[ a != b ]", ""},
		{"[ ! a '==' a ]", "exit status 1"},
		{"[ a -a 0 -gt 1 ]", "exit status 1"},
		{"[ 0 -gt 1 -o 1 -gt 0 ]", ""},
		{"[ 3 -gt 4 ]", "exit status 1"},
		{"[ 3 -lt 4 ]", ""},
		{"[ ' 3' -lt '4 ' ]", ""},
		{
			"[ -e a ] && echo x; >a; [ -e a ] && echo y",
			"y\n",
		},
		{
			"test 3 -gt 4",
			"exit status 1",
		},
		{
			"test 3 -lt 4",
			"",
		},
		{
			"test 3 -lt",
			"1:1: 3: unary operator expected\nexit status 2 #JUSTERR",
		},
		{
			"touch -t 202111050000.00 a; touch -t 202111060000.00 b; [ a -nt b ]",
			"exit status 1",
		},
		{
			"touch -t 202111050000.00 a; touch -t 202111060000.00 b; [ a -ot b ]",
			"",
		},
		{
			">a; [ a -nt b ]",
			"",
		},
		{
			">b; [ a -ot b ]",
			"",
		},
		{
			"[ a -nt b ]",
			"exit status 1",
		},
		{
			">a; [ a -ef a ]",
			"",
		},
		{"[ 3 -eq 04 ]", "exit status 1"},
		{"[ 3 -eq 03 ]", ""},
		{"[ 3 -ne 03 ]", "exit status 1"},
		{"[ 3 -le 4 ]", ""},
		{"[ 3 -ge 4 ]", "exit status 1"},
		{
			"[ -d a ] && echo x; mkdir a; [ -d a ] && echo y",
			"y\n",
		},
		{
			"[ -r a ] && echo x; >a; [ -r a ] && echo y",
			"y\n",
		},
		{
			"[ -w a ] && echo x; >a; [ -w a ] && echo y",
			"y\n",
		},
		{
			// A directory is readable, writable, and executable.
			"mkdir d; [ -r d ] && echo r; [ -w d ] && echo w; [ -x d ] && echo x",
			"r\nw\nx\n",
		},
		{
			"test -? a",
			"1:1: -?: unary operator expected\nexit status 2 #JUSTERR",
		},
		{
			"test x -?",
			"1:1: x: unary operator expected\nexit status 2 #JUSTERR",
		},
		{
			"x='a b'; [ $x ]",
			"1:10: a: unary operator expected\nexit status 2 #JUSTERR",
		},
		{
			"[ -s a ] && echo x; echo body >a; [ -s a ] && echo y",
			"y\n",
		},
		{
			"[ -L a ] && echo x; ln -s b a; [ -L a ] && echo y;",
			"y\n",
		},
		{
			">a; [ -b a ] && echo block; [ -c a ] && echo char; true",
			"",
		},
		{"[ -t 1 ]", "exit status 1"},
		{"[ -t 1234 ]", "exit status 1"},
		{"[ -o wrong ]", "exit status 1"},
		{"[ -o errexit ]", "exit status 1"},
		{"set -e; [ -o errexit ]", ""},
		{"a=x b=''; [ -v a -a -v b -a ! -v c ]", ""},
		{"[ a = a ]", ""},
		{"[ a != a ]", "exit status 1"},
		{"[ abc = ab* ]", "exit status 1"},
		{"[ abc != ab* ]", ""},
		{"[ a = x -a b = x -o c = c ]", ""},
		{"[ ! a = x -a b = x ]", "exit status 1"},
		{`[ \( a = x -a b = x \) -o c = c ]`, ""},
		{`[ a = x -a \( b = x -o c = c \) ]`, "exit status 1"},
	}},
	{"set", []runTest{
		// set/shift
		{
			"echo $#; set foo bar; echo $#",
			"0\n2\n",
		},
		{
			"shift; set a b c; shift; echo $@",
			"b c\n",
		},
		{
			"shift 2; set a b c; shift 2; echo $@",
			"c\n",
		},
		{
			`echo $#; set '' ""; echo $#`,
			"0\n2\n",
		},
		{
			"set -- a b; echo $#",
			"2\n",
		},
		{
			"set +; echo $#",
			"0\n",
		},
		{
			"set + a b; echo $# $1 $2",
			"2 a b\n",
		},
		{
			"set -U",
			"set: invalid option: \"-U\"\nexit status 2 #JUSTERR",
		},
		{
			"set -e; false; echo foo",
			"exit status 1",
		},
		{
			"set -e; shouldnotexist; echo foo",
			"\"shouldnotexist\": executable file not found in $PATH\nexit status 127 #JUSTERR",
		},
		{
			"set -e; set +e; false; echo foo",
			"foo\n",
		},
		{
			"set -e; ! false; echo foo",
			"foo\n",
		},
		{
			"set -e; ! true; echo foo",
			"foo\n",
		},
		{
			"set -e; f() { false; echo in; }; ! f; echo $?",
			"in\n1\n",
		},
		{
			"set -e; ! (false; echo in); if (false; echo in); then echo foo; fi",
			"in\nin\nfoo\n",
		},
		{
			"set -e; f() { false; echo in; }; ! f & wait $!; echo $?",
			"in\n0\n",
		},
		{
			"trap 'echo err' ERR; ! { false; true; }; echo foo",
			"foo\n",
		},
		{
			"set -e; if false; then echo never; fi; echo foo",
			"foo\n",
		},
		{
			"set -e; while false; do echo never; done; echo foo",
			"foo\n",
		},
		{
			"set -e; false || true; echo foo",
			"foo\n",
		},
		{
			"set -e; false && true; echo foo",
			"foo\n",
		},
		{
			"set -e; true && false; echo foo",
			"exit status 1",
		},
		// Any failed command within a compound command other than a subshell
		// already triggered errexit, unless it was exempt.
		{
			"set -e; { ! true; }; echo foo",
			"foo\n",
		},
		{
			"set -e; if true; then false && true; fi; echo foo",
			"foo\n",
		},
		{
			"set -e; for i in 1; do ! true; done; echo foo",
			"foo\n",
		},
		{
			"set -e; case x in x) ! true ;; esac; echo foo",
			"foo\n",
		},
		{
			"set -e; while read a; do [ -n '' ] && echo never; done <<< a; echo foo $?",
			"foo 1\n",
		},
		{
			"set -e; ( ! true ); echo foo",
			"exit status 1",
		},
		// A function call, eval, or a redirection on a compound command
		// fails by itself, unlike a select or arithmetic for loop.
		{
			"set -e; f() { ! true; }; f; echo foo",
			"exit status 1",
		},
		{
			"set -e; eval '! true'; echo foo",
			"exit status 1",
		},
		{
			"set -e; { x=$(false); }; echo foo",
			"exit status 1",
		},
		{
			"set -e; { if true; then :; fi >missing/x; } 2>/dev/null; echo foo",
			"exit status 1",
		},
		{
			"trap 'echo err' ERR; { if true; then :; fi >missing/x; } 2>/dev/null; echo foo",
			"err\nfoo\n",
		},
		{
			"set -e; select i in a; do break; done </dev/null; echo foo $?",
			"1) a\n#? \nfoo 1\n",
		},
		{
			"set -e; for ((i=0; 1/0; )); do :; done 2>/dev/null; echo foo",
			"foo\n",
		},
		// A loop which cannot assign to its read-only variable exits the shell,
		// even where errexit is ignored.
		{
			"set -e; readonly i; for i in 1; do :; done 2>/dev/null; echo after",
			"exit status 1",
		},
		{
			"set -e; readonly i; select i in 1; do break; done <<<1 2>/dev/null; echo after",
			"exit status 1",
		},
		{
			"set -e; readonly i; for i in 1; do :; done 2>/dev/null || echo no; echo after",
			"exit status 1",
		},
		{
			"false | :",
			"",
		},
		{
			// Important that we don't print in these, as otherwise we get "broken pipe" errors.
			"GOSH_CMD=exit_5 $GOSH_PROG | GOSH_CMD=exit_0 $GOSH_PROG",
			"",
		},
		{
			"set -o pipefail; false | :",
			"exit status 1",
		},
		{
			"set -o pipefail; GOSH_CMD=exit_5 $GOSH_PROG | GOSH_CMD=exit_0 $GOSH_PROG",
			"exit status 5",
		},
		{
			"set -o pipefail; true | false | true | :",
			"exit status 1",
		},
		{
			"set -o pipefail; set -M 2>/dev/null | false",
			"exit status 1",
		},
		{
			"set -o pipefail; false | :; echo next",
			"next\n",
		},
		{
			"set -o pipefail; exit 0 | :; echo next",
			"next\n",
		},
		{
			"set -o pipefail; exit 1 | :; echo next",
			"next\n",
		},
		{
			"set -e -o pipefail; false | :; echo next",
			"exit status 1",
		},
		{
			"exit 0 && true; echo foo",
			"",
		},
		{
			"exit 1 && true; echo foo",
			"exit status 1",
		},
		{
			"set -f; >a.x; echo *.x;",
			"*.x\n",
		},
		{
			"set -f; set +f; >a.x; echo *.x;",
			"a.x\n",
		},
		{
			"set -a; foo=bar; $ENV_PROG | grep ^foo=",
			"foo=bar\n",
		},
		{
			"set -a; foo=(b a r); $ENV_PROG | grep ^foo=",
			"exit status 1",
		},
		{
			"foo=bar; set -a; $ENV_PROG | grep ^foo=",
			"exit status 1",
		},
		{
			"a=b; echo $a; set -u; echo $a",
			"b\nb\n",
		},
		{
			"echo $a; set -u; echo $a; echo extra",
			"\na: unbound variable\nexit status 1",
		},
		{
			"foo=bar; set -u; echo ${foo/bar/}",
			"\n",
		},
		{
			"foo=bar; set -u; echo ${foo#bar}",
			"\n",
		},
		{
			"set -u; echo ${foo/bar/}",
			"foo: unbound variable\nexit status 1",
		},
		{
			"set -u; echo ${foo#bar}",
			"foo: unbound variable\nexit status 1",
		},
		{
			"set -u; foo=(bar); echo $foo; echo ${foo[3]}",
			"bar\nfoo: unbound variable\nexit status 1 #JUSTERR",
		},
		{
			"set -u; declare -A m=([a]=1); echo ${m[b]}",
			"m: unbound variable\nexit status 1 #JUSTERR",
		},
		{"set -u; foo=(bar); echo ${#foo[3]} $((foo[3])) ${foo[3]-x} ${foo[3]=y}", "0 0 x y\n"},
		{
			"set -u; foo=(''); echo ${foo[0]}",
			"\n",
		},
		{
			"set -u; echo ${#foo}",
			"foo: unbound variable\nexit status 1",
		},
		{
			"set -u; echo ${foo+bar}",
			"\n",
		},
		{
			"set -u; echo ${foo:+bar}",
			"\n",
		},
		{
			"set -u; echo ${foo-bar}",
			"bar\n",
		},
		{
			"set -u; echo ${foo:-bar}",
			"bar\n",
		},
		{
			"set -u; echo ${foo=bar}",
			"bar\n",
		},
		{
			"set -u; echo ${foo:=bar}",
			"bar\n",
		},
		{
			"set -u; echo ${foo?bar}",
			"foo: bar\nexit status 1",
		},
		{
			"set -u; echo ${foo:?bar}",
			"foo: bar\nexit status 1",
		},
		{
			`set -u; declare -a a; declare -A m; f() { local -a l; echo "${l[@]}" ok; }; echo "${a[@]}" "${m[@]}" ok; f`,
			"ok\nok\n",
		},
		{
			`declare -a a; printf '<%s>' "${a[@]:-x}" "${nope[@]-y}"; echo`,
			"<x><y>\n",
		},
		{
			"set -ue; set -ueo pipefail",
			"",
		},
		{"set -n; echo foo", ""},
		{"set -n; [ wrong", ""},
		{"set -n; set +n; echo foo", ""},
		{"if ! set -n; then echo foo; fi", " #SKIP the status depends on the patch release of bash 5.3"},
		{
			"set -o foobar",
			"set: invalid option: \"foobar\"\nexit status 2 #JUSTERR",
		},
		{"set -o noexec; echo foo", ""},
		{"set +o noexec; echo foo", "foo\n"},
		{"set -e; set -o | grep -E 'errexit|noexec' | wc -l | tr -d ' '", "2\n"},
		{"set -e; set -o | grep -E 'errexit|noexec' | grep 'on$' | wc -l | tr -d ' '", "1\n"},
		{
			"set -a; set +o",
			`set -o allexport
set +o errexit
set +o errtrace
set +o noexec
set +o noglob
set +o nounset
set +o xtrace
set +o pipefail
 #IGNORE bash has more options`,
		},
		{`set - foobar; echo $@; set -; echo $@`, "foobar\nfoobar\n"},
		{
			"set -x; set -; echo hi",
			"+ set -\nhi\n",
		},
	}},
	{"unset", []runTest{
		{
			"a=1; echo $a; unset a; echo $a",
			"1\n\n",
		},
		{
			"notinpath() { echo func; }; notinpath; unset -f notinpath; notinpath",
			"func\n\"notinpath\": executable file not found in $PATH\nexit status 127 #JUSTERR",
		},
		{
			"a=1; a() { echo func; }; unset -f a; echo $a",
			"1\n",
		},
		{
			"a=1; a() { echo func; }; unset -v a; a; echo $a",
			"func\n\n",
		},
		{
			"notinpath=1; notinpath() { echo func; }; notinpath; echo $notinpath; unset notinpath; notinpath; echo $notinpath; unset notinpath; notinpath",
			"func\n1\nfunc\n\n\"notinpath\": executable file not found in $PATH\nexit status 127 #JUSTERR",
		},
		{
			"unset PATH; [[ $PATH == '' ]]",
			"",
		},
		{
			"readonly a=1; echo $a; unset a; echo $a",
			"1\na: readonly variable\n1\n #IGNORE bash prints a warning",
		},
		{
			"f() { local a=1; echo $a; unset a; echo $a; }; f",
			"1\n\n",
		},
		// Variables are dynamically scoped: a function sees and modifies
		// its caller's locals, and declare -g reaches the global scope.
		{"x=0; f() { local x=1; declare -g x=2; echo $x; }; f; echo $x", "1\n2\n"},
		{"x=0; f() { local x=1; g; echo $x; }; g() { declare -g x=2; echo $x; }; f; echo $x", "1\n1\n2\n"},
		{"f() { typeset t=1; }; f; echo \"[${t-unset}]\"", "[unset]\n"},
		{"x=g; f() { local x=l; g; echo $x; }; g() { unset x; echo ${x-unset}; }; f", "g\ng\n"},
		{"x=0; f() { local x=1; g; echo \"f: ${x-unset}\"; }; g() { unset x; x=5; echo \"g: $x\"; }; f; echo $x", "g: 5\nf: 5\n5\n"},
		{"x=0; f() { local x=1; unset x; x=2; echo \"f: $x\"; }; f; echo $x", "f: 2\n0\n"},
		{"x=0; f() { local x=1; unset x; g; }; g() { echo \"g: ${x-unset}\"; }; f", "g: unset\n"},
		{"x=g; f() { local x+=a; echo $x; }; f; echo $x", "a\ng\n"},
		{"x=(1 2); f() { local x+=(3); echo ${x[@]}; }; f", "3\n"},
		{"f() { local x=1; (x=2; echo $x); echo $x; }; f", "2\n1\n"},
		{"f() { local x=1; (unset x; echo ${x-unset}); echo $x; }; f", "unset\n1\n"},
		{"x=g; f() { local x=1; g; }; g() { (declare -g x=2; echo \"[$x]\"); echo \"[$x]\"; }; f; echo $x", "[1]\n[1]\ng\n"},
		{"f() { local x=1; readonly x; }; f; x=2; echo $x", "2\n"},
		{
			"readonly r=1; f() { local r=2; echo \"f $r\"; }; f; echo st=$?",
			"local: r: readonly variable\nf 1\nst=0\n",
		},
		{
			"f() { local x=1; readonly x; local x=2; echo st=$? $x; }; f",
			"local: x: readonly variable\nst=1 1\n",
		},
		// Bash expands all scalar values before any assignment, and then
		// applies them in order, whereas an array is assigned as soon as it is
		// expanded. We expand and assign each in turn, a known divergence
		// which only shows when a value refers to an earlier name, and is not
		// worth implementing.
		{"a=1; declare a=2 b=$a; echo $b", "2\n #IGNORE values are expanded and assigned in turn; not worth implementing"},
		{"f() { local a=1 b=$a; echo \"[$b]\"; }; f", "[1]\n #IGNORE values are expanded and assigned in turn; not worth implementing"},
		{"x=old; declare x=new x+=suffix; echo $x", "newsuffix\n"},
		{"f() { local x=1 x+=2; echo $x; }; f", "12\n"},
		{"declare a=(1 2) a[0]=9 a[1]=8; echo ${a[@]}", "9 8\n"},
		{"declare -a a=(1) a+=(2) a+=(3); echo ${a[@]}", "1 2 3\n"},
		{"declare a=(1 2) b=(\"${a[@]}\"); echo ${b[@]}", "1 2\n"},
		{"declare x=5 a=($x); echo ${#a[@]}", "1\n #IGNORE values are expanded and assigned in turn; not worth implementing"},
		{"x=(9); f() { local x=(1 2) y=(\"${x[@]}\"); echo ${y[@]}; }; f; echo ${x[@]}", "1 2\n9\n"},
		// Flags may be combined, and -- ends them.
		{"declare -rx y=1; declare -p y", "declare -rx y=1\n #IGNORE declare -p quotes values differently"},
		{"declare -- x=1; echo $x", "1\n"},
		{"declare -- -y; echo $?; declare -r -- -x >/dev/null; echo $?", "declare: `-y': not a valid identifier\n1\ndeclare: `-x': not a valid identifier\n1\n"},
		{"f() { local -- -y; echo $?; }; f; export -- -y; echo $?; readonly -- -y; echo $?", "local: `-y': not a valid identifier\n1\nexport: `-y': not a valid identifier\n1\nreadonly: `-y': not a valid identifier\n1\n"},
		{
			"declare -ar a=(1); a[1]=2; echo after",
			"a: readonly variable\nexit status 1",
		},
		// Prefix assignments form a temporary environment for the command,
		// which a function sees as its caller's scope.
		{"f() { declare -g x=2; }; x=1 f; echo $x", "2\n"},
		{"f() { x=3; }; x=1 f; echo \"[$x]\"", "[]\n"},
		{"x=0; f() { echo \"in f: $x\"; x=3; g; }; g() { echo \"in g: $x\"; }; x=1 f; echo \"[$x]\"", "in f: 1\nin g: 3\n[0]\n"},
		{"f() { echo \"$x\"; }; x=1; x=2 f; x+=3 f", "2\n13\n"},
		// Including for declaration builtins.
		{`f() { IFS=: local x=1 y=(a b); echo "$x ${y[1]}"; }; f`, "1 b\n"},
		{`x=1 declare -p x; echo "[$x]"`, "declare -x x=1\n[]\n #IGNORE declare -p quotes values differently"},
		{`x=1 declare y=2; echo "[$x] $y"`, "[] 2\n"},
		{`x=1 export y=3; echo "[$x] $y"`, "[] 3\n"},
		{`f() { IFS=: local x=($(echo a:b)); echo ${#x[@]}; }; f`, "1\n"},
		{`x=0; x=1 export y=$x; echo "[$y]"`, "[0]\n"},
		{`y=1; y=2 declare z=$y y=3; echo "[$y] $z"`, "[1] 1\n"},
		{`x=1 declare x; echo "[$x]"`, "[]\n"},
		{`x=1 export x; echo "[$x]"; declare -p x`, "[1]\ndeclare -x x=1\n #IGNORE declare -p quotes values differently"},
		{`x=0; x=1 export x=2; echo "[$x]"`, "[2]\n"},
		{`x=1 readonly x; declare -p x`, "declare -rx x=1\n #IGNORE declare -p quotes values differently"},
		{`x=1 declare -x x; echo "[$x]"`, "[1]\n"},
		{`case $(xx=1 declare -p; xx=1 export -p) in *-x\ x[x]=*) echo found ;; esac; echo end`, "end\n"},
		{`f() { x=1 local x=2; echo "[$x]"; }; f; echo "[$x]"`, "[2]\n[]\n"},
		{`f() { x=1 local x; declare -p x; }; f`, "declare -x x=1\n #IGNORE declare -p quotes values differently"},
		{`f() { local x=0; x=1 export x; echo "[$x]"; }; f; echo "[$x]"`, "[1]\n[]\n"},
		// A local declared under a temporary environment, like in eval or
		// source, belongs to the function.
		{`f() { x=1 eval 'local y=2; declare -a q=(1 2)'; echo "[$y]"; declare -p q; }; f; echo "[$y]"`, "[2]\ndeclare -a q=([0]=1 [1]=2)\n[]\n #IGNORE declare -p quotes values differently"},
		// Each prefix assignment sees the earlier ones.
		{"x=old; f() { echo $x $y; }; x=new y=$x f", "new new\n"},
		{"x=old; f() { echo $x; }; x=new x+=! f; echo $x", "new!\nold\n"},
		// Bash gives a new local the value of a temporary variable of the same
		// name. We start it empty, a known divergence which is not worth
		// implementing.
		{"f() { x=1 g; }; g() { local x; declare -p x; echo \"[$x]\"; }; f", "declare -x x\n[]\n #IGNORE a new local starts empty; not worth implementing"},
		{"x=0; f() { x=1 g; }; g() { local x; x=5; }; f; echo $x", "0\n"},
		{"f() { x=1 g; }; g() { local x=2; $ENV_PROG | grep '^x='; }; f", "x=2\n"},
		// A local under a temporary environment holding a variable of the
		// same name modifies that variable, starting empty unlike in Bash.
		{`x=0; f() { x=1 eval 'local x; echo "[$x]"; local x=2; echo "[$x]"'; echo "[$x]"; }; f; echo "[$x]"`, "[]\n[2]\n[0]\n[0]\n #IGNORE a new local starts empty; not worth implementing"},
		{
			"readonly r=1; r=2 echo hi; echo st=$?",
			"r: readonly variable\nhi\nst=0\n",
		},
		// A local variable without a value does not hide an exported
		// variable from a program, even in a pipeline.
		{"export INTERP_X=1; f() { local INTERP_X; echo | $ENV_PROG | grep ^INTERP_X=; echo \"${INTERP_X-unset}\"; }; f", "INTERP_X=1\nunset\n"},
		{"export INTERP_X=1; f() { local INTERP_X=2; $ENV_PROG | grep ^INTERP_X=; }; f", "INTERP_X=2\n"},
		// A program does not see a stale exported value.
		{"export INTERP_X=1; unset INTERP_X; INTERP_X=3; $ENV_PROG | grep ^INTERP_X=; echo st=$?", "st=1\n"},
		{
			`a=b eval 'echo $a; unset a; echo $a'`,
			"b\n\n",
		},
		{
			`$(unset INTERP_GLOBAL); echo $INTERP_GLOBAL; unset INTERP_GLOBAL; echo $INTERP_GLOBAL`,
			"value\n\n",
		},
		{
			`x=orig; f() { local x=local; unset x; x=still_local; }; f; echo $x`,
			"orig\n",
		},
		{
			`x=orig; f() { local x=local; unset x; [[ -v x ]] && echo set || echo unset; }; f`,
			"unset\n",
		},
		{
			`PS3="pick one: "; select opt in foo bar baz; do echo "Selected $opt"; break; done <<< 3`,
			"1) foo\n2) bar\n3) baz\npick one: Selected baz\n",
		},
		{
			`opts=(foo bar baz); select opt in ${opts[@]}; do echo "Selected $opt"; break; done <<< 99`,
			"1) foo\n2) bar\n3) baz\n#? Selected \n",
		},
		{
			`select opt in foo; do
	case $opt in
	foo) echo "option 1"; break;;
	*) echo "invalid option $REPLY"; break;;
	esac
done <<< 2`,
			"1) foo\n#? invalid option 2\n",
		},
		{
			"select opt in a b c; do echo \"got $opt\"; if [[ $REPLY == 2 ]]; then break; fi; done <<< $'1\n2'",
			"1) a\n2) b\n3) c\n#? got a\n#? got b\n",
		},
		{
			"select opt in a b; do break; done </dev/null; echo status $?",
			"1) a\n2) b\n#? \nstatus 1\n",
		},
		{
			"select opt in a b; do echo \"got $opt\"; done <<< 2",
			"1) a\n2) b\n#? got b\n#? \nexit status 1",
		},
		{
			"select opt in ${unset?msg}; do echo foo; done <<< 1; echo bar",
			"unset: msg\nexit status 1",
		},
		{
			"false; select opt in $unset; do echo foo; done <<< 1; echo $?",
			"0\n",
		},
		{
			"set --; select opt; do echo foo; done <<< 1; echo $?",
			"0\n",
		},
		{
			"select opt in a b; do break; done <<< $'\n1'",
			"1) a\n2) b\n#? 1) a\n2) b\n#? ",
		},
	}},
	{"shopt", []runTest{
		{"set -e; shopt -o | grep -E '^(errexit|noexec)' | wc -l | tr -d ' '", "2\n"},
		{"set -e; shopt -o | grep -E '^(errexit|noexec)' | grep 'on$' | wc -l | tr -d ' '", "1\n"},
		{"set -e; shopt | grep -E '^(errexit|noexec)' | wc -l | tr -d ' '", "0\n"},
		{"shopt -s -o noexec; echo foo", ""},
		{"shopt -so noexec; echo foo", ""},
		{"shopt -u -o noexec; echo foo", "foo\n"},
		{"shopt -u globstar; shopt globstar | grep 'off$' | wc -l | tr -d ' '", "1\n"},
		{"shopt -s globstar; shopt globstar | grep 'off$' | wc -l | tr -d ' '", "0\n"},
		{"shopt extglob | grep 'off' | wc -l | tr -d ' '", "1\n"},
		{
			"shopt -s globasciiranges inherit_errexit; shopt -u failglob; echo $?",
			"0\n",
		},
		{"shopt -q globasciiranges; echo $?", "0\n"},
		{
			"shopt inherit_errexit",
			"inherit_errexit\ton\t(\"off\" not supported)\n #IGNORE disabling inherit_errexit is not supported",
		},
		{
			"shopt -o -s pipefail; shopt -o pipefail | grep -q 'on$'",
			"",
		},
		{
			"shopt -o -u pipefail; shopt -o pipefail | grep -q 'on$'",
			"exit status 1",
		},
		{
			"shopt pipefail",
			"shopt: invalid option name \"pipefail\"\nexit status 1 #JUSTERR",
		},
		{
			"shopt -s pipefail",
			"shopt: invalid option name \"pipefail\"\nexit status 1 #JUSTERR",
		},
		{
			"shopt -o -s extglob",
			"shopt: invalid option name \"extglob\"\nexit status 1 #IGNORE bash prints the error but exits with status 0",
		},
		{
			"shopt -s login_shell",
			"shopt: unsupported option \"login_shell\"\nexit status 1 #IGNORE the login_shell option is not supported",
		},
		{
			"shopt -s interactive_comments",
			"",
		},
		{
			"shopt -s nosuchname",
			"shopt: invalid option name \"nosuchname\"\nexit status 1 #JUSTERR",
		},
		{
			"shopt -o -s nosuchname",
			"shopt: invalid option name \"nosuchname\"\nexit status 1 #IGNORE bash prints the error but exits with status 0",
		},
		{
			"touch a; shopt -s nullglob; echo x [[:foo:]] [z-a]* zz/[z-a] x; shopt -u nullglob; echo [[:foo:]] [z-a]*",
			"x x\n[[:foo:]] [z-a]*\n",
		},
		{
			"touch a b; shopt -s nullglob; echo x [[=a=]] [[.a.]] [![:foo:]] [z-ab]",
			"x\n #IGNORE bash supports collating symbols and only ignores the invalid items in a bracket",
		},
		// shopt -q queries option states without printing
		{
			"shopt -s nullglob; shopt -q nullglob; echo q=$?; shopt -u nullglob; shopt -q nullglob; echo q=$?",
			"q=0\nq=1\n",
		},
		{
			"shopt -s nullglob globstar; shopt -q nullglob globstar; echo q=$?; shopt -u nullglob; shopt -q nullglob globstar; echo q=$?",
			"q=0\nq=1\n",
		},
		{
			"shopt -q nosuchname",
			"shopt: invalid option name \"nosuchname\"\nexit status 1 #JUSTERR",
		},
		{
			"shopt -q; echo q=$?",
			"q=0\n",
		},
		{
			"touch a .b ..c; shopt -u dotglob; echo *",
			"a\n",
		},
		{
			"touch a .b ..c; shopt -s dotglob; echo *",
			"..c .b a\n",
		},
		{
			"touch a .a .b; echo ? ?? [.]a [!x]b *.a *?b; echo .? .[a] \\.a '.'?",
			"a ?? [.]a [!x]b *.a *?b\n.a .b .a .a .a .b\n",
		},
		{
			"touch a .a .b; shopt -s dotglob; echo ?? [.]a [!x]b *.a",
			".a .b .a .b .a\n",
		},
		{
			"shopt -s extglob\ntouch xa .a; echo @(?)a @(*)a ?(x)*a; echo @(.|x)a ?(.)a *(z).a @(z).a",
			"xa xa xa\n.a xa .a .a @(z).a\n",
		},
		{"shopt -s extglob\ntouch .c; echo @(@(a|b)|.c) ?(@(a|b)).c @(x|@(y|.c))", ".c .c .c\n"},
		{
			"mkdir sub .sub2; touch {sub,.sub2}/{a,.b}; shopt -s globstar; shopt -u dotglob; echo **/* | sed 's@\\\\@/@g'",
			"sub sub/a\n",
		},
		{
			"mkdir sub .sub2; touch {sub,.sub2}/{a,.b}; shopt -s globstar; shopt -s dotglob; echo **/* | sed 's@\\\\@/@g'",
			".sub2 .sub2/.b .sub2/a sub sub/.b sub/a\n",
		},
		{
			"touch a.go b.go; echo \\*.go \\[a].go a\\* 'a'\\*",
			"*.go [a].go a* a*\n",
		},
		{
			// Beware that macOS file systems are by default case-preserving but
			// case-insensitive, so e.g. "touch x X" creates only one file.
			"touch a ab Ac Ad; shopt -u nocaseglob; echo a*",
			"a ab\n",
		},
		{
			"touch a ab Ac Ad; shopt -s nocaseglob; echo a*",
			"Ac Ad a ab\n",
		},
		{
			"touch a ab abB Ac Ad; shopt -u nocaseglob; echo *b",
			"ab\n",
		},
		{
			"touch a ab abB Ac Ad; shopt -s nocaseglob; echo *b",
			"ab abB\n",
		},
		{
			"shopt -p",
			"shopt: unsupported option \"-p\"\nexit status 2 #IGNORE shopt -p is not supported",
		},
	}},
	{"ifs", []runTest{
		{`echo -n "$IFS"`, " \t\n"},
		{`a="x:y:z"; IFS=:; echo $a`, "x y z\n"},
		{`IFS=0; printf "<%s>" $((100)) x$((101))y "$((100))"; echo`, "<1><><x1><1y><100>\n"},
		{`a=(x y z); IFS=-; echo ${a[*]}`, "x y z\n"},
		{`a=(x y z); IFS=-; echo ${a[@]}`, "x y z\n"},
		{`a=(x y z); IFS=-; echo "${a[*]}"`, "x-y-z\n"},
		{`a=(x y z); IFS=-; echo "${a[@]}"`, "x y z\n"},
		{`a="  x y z"; IFS=; echo $a`, "  x y z\n"},
		{`a=(x y z); IFS=; echo "${a[*]}"`, "xyz\n"},
		{`a=(x y z); IFS=-; echo "${!a[@]}"`, "0 1 2\n"},
		{`set -- x y z; IFS=-; echo $*`, "x y z\n"},
		{`set -- x y z; IFS=-; echo "$*"`, "x-y-z\n"},
		{`set -- x y z; IFS=; echo $*`, "x y z\n"},
		{`set -- x y z; IFS=; echo "$*"`, "xyz\n"},
		{`set -- x y z; IFS=-; a=$*; echo "$a"`, "x-y-z\n"},
		{`set -- x y z; IFS=; a=$*; echo "$a"`, "xyz\n"},
		{`a=(x y z); IFS=; echo ${a[*]}; c=${a[*]}; echo "$c"`, "x y z\nxyz\n"},
		{`a=(x y z); IFS=-; b=${a[*]}; echo "$b"`, "x-y-z\n"},
		{`set -- x y; IFS=éz; a=$*; echo "$a"`, "xéy\n"},
		{`set -- xo yo; IFS=-; a=${*%o}; echo "$a"`, "x-y\n"},
		{`a=(zo wo); IFS=-; b=${a[*]^}; echo "$b"`, "Zo-Wo\n"},
		{`a=(x y z); IFS=-; echo "${!a[*]}"`, "0-1-2\n"},
		{`INTERP_Y_1=a INTERP_Y_2=b; IFS=-; echo "${!INTERP_Y_*}"`, "INTERP_Y_1-INTERP_Y_2\n"},
		{`unset IFS; set -- x y; echo "${IFS=-}$*" "$*"`, "-x-y x-y\n"},
		{`unset IFS; set -- x y; a="${IFS=-}${b:-$*}"; echo "$a"`, "-x-y\n"},
		{`unset IFS; set -- x y; a="${b:-${IFS=-}}$*"; echo "$a"`, "-x-y\n"},
		{`set -- x y; echo "$((IFS=7))$*"`, "7x7y\n"},
		{`IFS=:; a=a:b::c:; set -- $a; echo $#; printf '[%s]' $a; echo`, "4\n[a][b][][c]\n"},
		{`IFS=:; a=:a; set -- $a; echo $#; a=::; set -- $a; echo $#; a=:; set -- $a; echo $#`, "2\n2\n1\n"},
		{`IFS=:; a=:; printf '[%s]' x$a $a"x" x$a"y" ""$a $a""; echo`, "[x][][x][x][y][][][]\n"},
		{`IFS=:; a=a:; b=:b; printf '[%s]' $a$b x$(echo ::)y; echo`, "[a][][b][x][][y]\n"},
		{`IFS=' :'; a=' :a'; printf '[%s]' $a; a='a : : b'; printf '[%s]' $a; a=' : '; printf '[%s]' $a; echo`, "[][a][a][][b][]\n"},
		{`IFS=': '; a='a :: b'; printf '[%s]' $a; echo`, "[a][][b]\n"},
		{`a='b '; printf '[%s]' $a"" $a''; echo`, "[b][][b][]\n"},
		{`set -- a '' b; IFS=:; printf '[%s]' $@ x$*y; IFS=' :'; printf '[%s]' $@; echo`, "[a][][b][xa][][by][a][b]\n"},
		{`set -- 'a ' :b; IFS=': '; printf '[%s]' $@; set -- '' ''; IFS=:; printf '[%s]' $*; echo`, "[a][][b][]\n"},
		{`a=(a '' b); IFS=:; printf '[%s]' ${a[@]} ${a[*]}; echo`, "[a][][b][a][][b]\n"},
		{`IFS=' :'; a='x '; b=':y'; printf '[%s]' $a$b $a""$b; echo`, "[x][y][x][][y]\n"},
		{`IFS=$'\v:'; a=$'\vx\v\v:y\v'; printf '[%s]' $a; IFS=$'\r\f'; a=$'\rx\r\f\ry\r'; printf '[%s]' $a; echo`, "[x][y][x][y]\n"},
		{`set -- a '' b; IFS=é:; printf '[%s]' $@; set -- 'aéb' '' c; IFS=é; printf '[%s]' $*; echo`, "[a][][b][a][b][][c]\n"},
		{`set -- a ''; a=([1]=a [5]='' [9]=b); IFS=:; printf '[%s]' ${a[@]} x$@$@y; echo`, "[a][][b][xa][a][y]\n"},
		{`set -- '' ' :x'; IFS=' :'; printf '[%s]' $@; a=' :x'; printf '[%s]' $a; echo`, "[][x][][x]\n #IGNORE with list expansions, Bash skips leading IFS whitespace and the next IFS character"},
		{`set -- x y; echo "$((IFS[0]=7))$*"`, "7x y\n"},
	}},
	{"builtin", []runTest{
		{"builtin", ""},
		{"builtin noexist", "exit status 1 #JUSTERR"},
		{"builtin echo foo", "foo\n"},
		{
			"echo() { printf 'bar\n'; }; echo foo; builtin echo foo",
			"bar\nfoo\n",
		},
	}},
	{"enable", []runTest{
		{
			"enable",
			"enable .\nenable :\nenable [\nenable alias\nenable bg\nenable bind\nenable break\nenable builtin\nenable caller\nenable cd\nenable command\nenable compgen\nenable complete\nenable compopt\nenable continue\nenable declare\nenable dirs\nenable disown\nenable echo\nenable enable\nenable eval\nenable exec\nenable exit\nenable export\nenable false\nenable fc\nenable fg\nenable getopts\nenable hash\nenable help\nenable history\nenable jobs\nenable kill\nenable let\nenable local\nenable logout\nenable mapfile\nenable popd\nenable printf\nenable pushd\nenable pwd\nenable read\nenable readarray\nenable readonly\nenable return\nenable set\nenable shift\nenable shopt\nenable source\nenable suspend\nenable test\nenable times\nenable trap\nenable true\nenable type\nenable typeset\nenable ulimit\nenable umask\nenable unalias\nenable unset\nenable wait\n",
		},
		{
			"enable -s",
			"enable .\nenable :\nenable break\nenable continue\nenable eval\nenable exec\nenable exit\nenable export\nenable readonly\nenable return\nenable set\nenable shift\nenable source\nenable times\nenable trap\nenable unset\n",
		},
		{"enable -n pwd shopt; enable -n", "enable -n pwd\nenable -n shopt\n"},
		{"enable -n -- shopt; enable -n -p", "enable -n shopt\n"},
		{"enable -n pwd; enable -n trap; enable -n -s", "enable -n trap\n"},
		{"enable -n trap; enable -s -a", "enable .\nenable :\nenable break\nenable continue\nenable eval\nenable exec\nenable exit\nenable export\nenable readonly\nenable return\nenable set\nenable shift\nenable source\nenable times\nenable -n trap\nenable unset\n"},
		{"enable -n shopt; enable -s; enable -p -s", "enable .\nenable :\nenable break\nenable continue\nenable eval\nenable exec\nenable exit\nenable export\nenable readonly\nenable return\nenable set\nenable shift\nenable source\nenable times\nenable trap\nenable unset\nenable .\nenable :\nenable break\nenable continue\nenable eval\nenable exec\nenable exit\nenable export\nenable readonly\nenable return\nenable set\nenable shift\nenable source\nenable times\nenable trap\nenable unset\n"},
		{"enable nosuch 2>/dev/null; echo $?", "1\n"},
		{"enable -n for 2>/dev/null; echo $?", "1\n"},
		{"enable -z 2>/dev/null; echo $?", "2\n"},
		{"enable -n shopt; shopt -s nullglob 2>/dev/null; echo $?", "127\n"},
		{"enable -n shopt; command shopt 2>/dev/null; echo $?", "127\n"},
		{"enable -n shopt; builtin shopt 2>/dev/null; echo $?", "1\n"},
		{"enable -n shopt; type shopt 2>/dev/null; type -t shopt; command -v shopt; echo $?", "1\n"},
		{"enable -n shopt; enable shopt; shopt -q nullglob; echo $?", "1\n"},
		{"enable -n declare", "enable: declare: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n export", "enable: export: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n let", "enable: let: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n local", "enable: local: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n readonly", "enable: readonly: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n typeset", "enable: typeset: disabling this builtin is not supported\nexit status 1 #IGNORE bash can disable declaration builtins"},
		{"enable -n pwd declare shopt 2>/dev/null; echo $?; enable -n", "1\nenable -n pwd\nenable -n shopt\n #IGNORE bash can disable declaration builtins"},
		{"enable -n declare 2>/dev/null; declare x=1; echo $x", "1\n #IGNORE bash can disable declaration builtins"},
		{"enable -n newgrp 2>/dev/null; echo $?", "1\n"},
	}},
	{"type", []runTest{
		{"type", ""},
		{"type for", "for is a shell keyword\n"},
		{"type +x", "type: +x: not found\nexit status 1"},
		{"type echo", "echo is a shell builtin\n"},
		{"echo() { :; }; type echo | grep 'is a function'", "echo is a function\n"},
		{"type $PATH_PROG | grep -q -E ' is (/|[A-Z]:)'", ""},
		{"type noexist", "type: noexist: not found\nexit status 1"},
		{"type -o echo", "type: invalid option \"-o\"\nexit status 2 #JUSTERR"},
		{"PATH=/; type $PATH_PROG", "type: " + pathProg + ": not found\nexit status 1"},
		{"shopt -s expand_aliases; alias interp_foo='bar baz'\ntype interp_foo", "interp_foo is aliased to `bar baz'\n"},
		{"alias interp_foo='bar baz'\ntype interp_foo", "type: interp_foo: not found\nexit status 1"},
		{"type -p $PATH_PROG | grep -q -E '^(/|[A-Z]:)'", ""},
		{"PATH=/; type -p $PATH_PROG", "exit status 1"},
		// type -p only prints files, unlike type -P, which always searches PATH.
		{"type -p if", ""},
		{"set -- $(type -p echo $PATH_PROG); echo $#", "1\n"},
		{"interp_foo(){ :; }; type -p interp_foo", ""},
		{"shopt -s expand_aliases; alias interp_foo=bar; type -p interp_foo", ""},
		{"type -p if inexisting_dfgsdgfds", "exit status 1"},
		{"type -P $PATH_PROG | grep -q -E '^(/|[A-Z]:)'", ""},
		{"PATH=/; type -P $PATH_PROG", "exit status 1"},
		{"shopt -s expand_aliases; alias interp_foo='bar'; type -t interp_foo", "alias\n"},
		{"type -t case", "keyword\n"},
		{"type -t elif", "keyword\n"},
		{"interp_foo(){ :; }; type -t interp_foo", "function\n"},
		{"type -t type", "builtin\n"},
		{"type -t $PATH_PROG", "file\n"},
		{"type -t inexisting_dfgsdgfds", "exit status 1"},
		// -P always searches PATH, even when combined with -p or -t.
		{"eval \"$PATH_PROG() { :; }\"; type -P -p $PATH_PROG | grep -q -E '^(/|[A-Z]:)'", ""},
		{"eval \"$PATH_PROG() { :; }\"; type -tP $PATH_PROG | grep -q -E '^(/|[A-Z]:)'", ""},
		{"eval \"$PATH_PROG() { :; }\"; type -P -t $PATH_PROG", "file\n"},
		{"type -P -t if", "exit status 1"},
		{"eval \"$PATH_PROG() { :; }\"; type -pt $PATH_PROG", "function\n"},
		{"eval \"$PATH_PROG() { :; }\"; set -- $(type -tp $PATH_PROG); echo $#", "0\n"},
	}},
	{"hash", []runTest{
		{"hash $PATH_PROG", ""},
	}},
	{"trap", []runTest{
		{"trap 'echo at_exit' EXIT; true", "at_exit\n"},
		{"trap 'echo on_err' ERR; false; echo FAIL", "on_err\nFAIL\n"},
		{"trap 'echo on_err' ERR; false || true; echo OK", "OK\n"},
		{"trap 'echo on_err' ERR; { ! true; }; echo OK", "OK\n"},
		{"trap 'echo on_err' ERR; for i in 1; do false; done", "on_err\nexit status 1"},
		{"trap 'echo on_err' ERR; readonly i; for i in 1; do :; done 2>/dev/null; echo OK", "OK\n"},
		{"trap 'echo on_err' ERR; i=0; while [ $i -lt 1 ]; do i=1; false; done; echo $?", "on_err\n1\n"},
		{"trap 'echo at_exit' EXIT; trap - EXIT; echo OK", "OK\n"},
		{"set -e; trap 'echo A' ERR EXIT; false; echo FAIL", "A\nA\nexit status 1"},
		{"trap 'foobar' UNKNOWN", "trap: UNKNOWN: invalid signal specification\nexit status 1"},
		{"trap 'echo a' 0; echo b", "b\na\n"},
		{"trap 'echo a' exit Err; false", "a\na\nexit status 1"},
		{"trap 'echo a' EXIT; trap 0; echo b", "b\n"},
		{"trap 'echo a' SIGEXIT", "trap: SIGEXIT: invalid signal specification\nexit status 1"},
		{"trap 'echo a' UNKNOWN EXIT; echo $?", "trap: UNKNOWN: invalid signal specification\n1\na\n"},
		// TODO: like Bash, subshells should list the parent's traps until they set their own.
		// {"trap 'echo on_err' ERR; trap | cat", "trap -- 'echo on_err' ERR\n"},
		{"trap 'false' ERR EXIT; false", "exit status 1"},
		// A parse error in one trap callback must not disable later ones.
		{"trap '(' ERR; false; trap 'echo ok' ERR; false; :", "errortrap: error trap:1:1: `(` must be followed by a statement list\nok\n #JUSTERR"},
		// On entry to a trap, "$?" is the status of the command which triggered it.
		{"trap 'echo err $?' ERR; false; echo after $?", "err 1\nafter 1\n"},
		{"trap 'echo exit $?' EXIT; false", "exit 1\nexit status 1"},
		{"trap 'echo exit $?' EXIT; true", "exit 0\n"},
		{"trap 'false; echo next $?' EXIT; true", "next 1\n"},
		{"trap 'echo err $?' ERR; trap 'echo exit $?' EXIT; false; true", "err 1\nexit 0\n"},
		{"false; trap 'echo exit $?' EXIT; true", "exit 0\n"},
		// Without errtrace, functions do not inherit the ERR trap,
		// which is restored afterward unless they set a new one.
		{"trap 'echo e' ERR; f() { false; echo in; }; f; echo after", "in\nafter\n"},
		{"trap 'echo e' ERR; f() { false; }; f; echo r$?", "e\nr1\n"},
		{"trap 'echo e' ERR; f() { trap; }; f", ""},
		{"trap 'echo e' ERR; f() { trap 'echo f' ERR; false; true; }; f; false", "f\nf\nexit status 1"},
		{"trap 'echo e' ERR; f() { trap - ERR; }; f; false", "e\nexit status 1"},
		{"trap 'echo e' ERR; f() { trap 'echo f' ERR; g; }; g() { false; true; }; f; false", "f\nexit status 1"},
		{"trap 'echo e' ERR; (false; true); echo s", "s\n"},
		{"set -E; case $- in *E*) echo yes; esac; [[ -o errtrace ]]", "yes\n"},
		{"set -E; trap 'echo e' ERR; f() { false; true; }; f; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; f() { trap - ERR; }; f; false", "exit status 1"},
		{"set -E; trap 'echo e' ERR; f() { g; }; g() { false; true; }; f; set +E; f; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; (false; true); echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; { false; true; } | cat; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; true | false; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; (false) | cat; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; false & wait; echo s", "s\n"},
		{"set -E; trap 'echo e' ERR; { false; true; } & wait; echo s", "e\ns\n"},
		{"set -E; trap 'echo e' ERR; x=$(false; echo in); echo $x", "e in\n"},
		// The ERR trap only runs after a command if it was set before it.
		{"f() { trap 'echo t' ERR; (exit 4); }; f; echo r$?", "t\nr4\n"},
		{"f() { trap 'echo t' ERR; false; }; f; f", "t\nt\nt\nexit status 1"},
		// Exiting the shell or returning from a function skips the ERR trap and errexit.
		{"trap 'echo e' ERR; exit 3", "exit status 3"},
		{"set -E; trap 'echo e' ERR; f() { exit 3; }; f", "exit status 3"},
		{"set -E; trap 'echo e' ERR; f() { return 3; }; f; echo r$?", "e\nr3\n"},
		{"set -E; trap 'echo e' ERR; f() { false; return; }; f; echo r$?", "e\ne\nr1\n"},
		{"set -E; trap 'echo e' ERR; f() { if true; then return 3; fi; }; f; echo r$?", "e\nr3\n"},
		{"echo 'return 3' >a; trap 'echo e' ERR; source ./a; echo r$?", "e\nr3\n"},
		{"set -e; trap 'echo e' ERR; f() { false; }; f; echo no", "exit status 1"},
		{"set -eE; trap 'echo e' ERR; f() { false; }; f; echo no", "e\nexit status 1"},
		{"set -e; f() { return 1; }; f || echo caught", "caught\n"},
		// exit, return, and errexit take effect within a trap.
		{"trap 'exit 5' EXIT; exit 1", "exit status 5"},
		{"trap 'echo a; exit 3; echo b' EXIT; true", "a\nexit status 3"},
		{"f() { echo a; exit 4; echo b; }; trap f EXIT; true", "a\nexit status 4"},
		{"f() { return 2; echo no; }; trap 'f; echo r$?' EXIT; true", "r2\n"},
		{"trap 'exit 5' EXIT; trap 'exit 6' ERR; false", "exit status 5"},
		{"trap 'echo e; exit 7' ERR; false; echo after", "e\nexit status 7"},
		{"trap 'echo e; exit 7' ERR; f() { false; echo in; }; f; echo after", "in\nafter\n"},
		{"set -e; trap 'false; echo no' EXIT; true", "exit status 1"},
		{"set -e; trap 'false; echo no' ERR; false; echo no", "exit status 1"},
		{"f() { trap 'echo t; return 4; echo no' ERR; false; echo no; }; f; echo r$?", "t\nr4\n"},
		{"f() { trap 'return' ERR; false; echo no; }; f; echo r$?", "r1\n"},
		{"set -e; f() { trap 'return 0' ERR; false; echo in; }; f; echo r$?", "r0\n"},
		{"set -e; f() { trap 'echo t; return 3' ERR; false; echo no; }; f; echo no", "t\nexit status 3"},
		// A bare exit or return run by a trap uses the status from before the trap.
		{"trap 'false; exit' EXIT; exit 3", "exit status 3"},
		{"trap 'false; exit' EXIT; true", ""},
		{"g() { false; exit; }; trap g EXIT; true", ""},
		{"trap 'echo t$?; exit' EXIT; (exit 4)", "t4\nexit status 4"},
		{"trap 'false; exit' ERR; (exit 6); echo no", "exit status 6"},
		{"f() { trap 'false; return' ERR; (exit 6); echo no; }; f; echo r$?", "r6\n"},
		{"g() { false; return; }; trap 'g; echo r$?' EXIT; (exit 5)", "r1\nexit status 5"},
		// An error within a trap exits with the status from before the trap.
		{"exec 2>/dev/null; trap 'set -u; echo $y; echo no' EXIT; exit 3", "exit status 3"},
		{"exec 2>/dev/null; trap 'echo ${y?}; echo no' EXIT; true", ""},
		{"exec 2>/dev/null; trap 'echo ${y?}; echo no' ERR; false; echo no", "exit status 1"},
	}},
	{"eval", []runTest{
		{"eval", ""},
		{"eval ''", ""},
		{"eval echo foo", "foo\n"},
		{"eval 'echo foo'", "foo\n"},
		{"eval 'exit 1'", "exit status 1"},
		{"eval '(x'", "eval: 1:1: reached EOF without matching `(` with `)`\nexit status 2 #JUSTERR"},
		{"set a b; eval 'echo $@'", "a b\n"},
		{"eval 'a=foo'; echo $a", "foo\n"},
		{`a=b eval "echo $a"`, "\n"},
		{`a=b eval 'echo $a'`, "b\n"},
		{`eval 'echo "\$a"'`, "$a\n"},
		{`a=b eval 'x=y eval "echo \$a \$x"'`, "b y\n"},
		{`a=b eval 'a=y eval "echo $a \$a"'`, "b y\n"},
		{"a=b eval '(echo $a)'", "b\n"},
	}},
	{"source", []runTest{
		{
			"source",
			"1:1: source: need filename\nexit status 2 #JUSTERR",
		},
		{
			"echo 'echo foo' >a; source ./a; . ./a",
			"foo\nfoo\n",
		},
		{
			"echo 'echo $@' >a; source ./a; source ./a b c; echo $@",
			"\nb c\n\n",
		},
		{
			"echo 'foo=bar' >a; source ./a; echo $foo",
			"bar\n",
		},

		// source from PATH
		{
			"mkdir test; echo 'echo foo' >test/a; PATH=$PWD/test source a; . test/a",
			"foo\nfoo\n",
		},

		// source with set and shift
		{
			"echo 'set -- d e f' >a; source ./a; echo $@",
			"d e f\n",
		},
		{
			"echo 'echo $@' >a; set -- b c; source ./a; echo $@",
			"b c\nb c\n",
		},
		{
			"echo 'echo $@' >a; set -- b c; source ./a d e; echo $@",
			"d e\nb c\n",
		},
		{
			"echo 'shift; echo $@' >a; set -- b c; source ./a d e; echo $@",
			"e\nb c\n",
		},
		{
			"echo 'shift' >a; set -- b c; source ./a; echo $@",
			"c\n",
		},
		{
			"echo 'shift; set -- $@' >a; set -- b c; source ./a d e; echo $@",
			"e\n",
		},
		{
			"echo 'set -- g f'>b; echo 'set -- d e f; echo $@; source ./b;' >a; source ./a; echo $@",
			"d e f\ng f\n",
		},
		{
			"echo 'set -- g f'>b; echo 'echo $@; set -- d e f; source ./b;' >a; source ./a b c; echo $@",
			"b c\ng f\n",
		},
		{
			"echo 'shift; echo $@' >b; echo 'shift; echo $@; source ./b' >a; source ./a b c d; echo $@",
			"c d\nd\n\n",
		},
		{
			"echo 'set -- b c d' >b; echo 'source ./b' >a; set -- a; source ./a; echo $@",
			"b c d\n",
		},
		{
			"echo 'echo $@' >b; echo 'set -- b c d; source ./b' >a; set -- a; source ./a; echo $@",
			"b c d\nb c d\n",
		},
		{
			"echo 'shift; echo $@' >b; echo 'shift; echo $@; source ./b c d' >a; set -- a b; source ./a; echo $@",
			"b\nd\nb\n",
		},
		{
			"echo 'set -- a b c' >b; echo 'echo $@; source ./b; echo $@' >a; source ./a; echo $@",
			"\na b c\na b c\n",
		},
	}},
	{"arrays", []runTest{
		// indexed arrays
		{
			"a=foo; echo ${a[0]} ${a[@]} ${a[x]}; echo ${a[1]}",
			"foo foo foo\n\n",
		},
		{
			"a=(); echo ${a[0]} ${a[@]} ${a[x]} ${a[1]}",
			"\n",
		},
		{
			"a=(b c); echo $a; echo ${a[0]}; echo ${a[1]}; echo ${a[x]}",
			"b\nb\nc\nb\n",
		},
		{
			"a=(b c); echo ${a[@]}; echo ${a[*]}",
			"b c\nb c\n",
		},
		{
			"a=(1 2 3); echo ${a[2-1]}; echo $((a[1+1]))",
			"2\n3\n",
		},
		{
			"a=(1 2 3); ((a[1]++)); ((a[2]=9)); echo $((a[0]+=4)) ${a[@]}",
			"5 5 3 9\n",
		},
		{
			"a=(1 2 3); i=0; ((a[i++]+=5)); echo $i ${a[@]}",
			"1 6 2 3\n",
		},
		{
			"a=(1 2); ((a[0] = (a[1]=5))); ((a[-1]*=2)); echo ${a[@]}",
			"5 10\n",
		},
		{
			"a=(1 2); ((a++)); declare -p a",
			"declare -a a=([0]=2 [1]=2)\n #IGNORE declare -p quotes values differently",
		},
		{
			"s=7; ((s[0]+=1)); ((s[2]=4)); declare -p s",
			"declare -a s=([0]=8 [2]=4)\n #IGNORE declare -p quotes values differently",
		},
		{
			`declare -A m; ((m[k]+=2)); ((m[k]++)); ((m[foo-bar]=3)); echo ${m[k]} ${m["foo-bar"]}`,
			"3 3\n",
		},
		{
			"a=(1 2); ((a[*]++)); echo ${a[@]}",
			"a[*]: bad array subscript\n1 2\n #JUSTERR",
		},
		{
			"a=(1 2) x=(); a+=b x+=c; echo ${a[@]}; echo ${x[@]}",
			"1b 2\nc\n",
		},
		{
			"a=(1 2) x=(); a+=(b c) x+=(d e); echo ${a[@]}; echo ${x[@]}",
			"1 2 b c\nd e\n",
		},
		{
			"a=bbb; a+=(c d); echo ${a[@]}",
			"bbb c d\n",
		},
		{
			`a=('a  1' 'b  2'); for e in ${a[@]}; do echo "$e"; done`,
			"a\n1\nb\n2\n",
		},
		{
			`a=('a  1' 'b  2'); for e in "${a[*]}"; do echo "$e"; done`,
			"a  1 b  2\n",
		},
		{
			`a=('a  1' 'b  2'); for e in "${a[@]}"; do echo "$e"; done`,
			"a  1\nb  2\n",
		},
		{
			`declare -a a; a[0]='a  1'; a[1]='b  2'; for e in "${a[@]}"; do echo "$e"; done`,
			"a  1\nb  2\n",
		},
		{
			`a=([1]=y [0]=x); echo ${a[0]}`,
			"x\n",
		},
		{
			`a=(y); a[2]=x; echo ${a[2]}`,
			"x\n",
		},
		{
			`a="y"; a[2]=x; echo ${a[2]}`,
			"x\n",
		},
		{
			`declare -a a=(x y); echo ${a[1]}`,
			"y\n",
		},
		{
			`a=b; echo "${a[@]}"`,
			"b\n",
		},
		{
			`a=(b); echo ${a[3]}`,
			"\n",
		},
		{
			`a=(b); echo ${a[-2]}`,
			"\n #JUSTERR",
		},
		{
			`a=(b); echo ${a[-2]} x; echo st=$?`,
			"x\nst=0\n #JUSTERR",
		},
		{
			`a=(b); echo $((a[-2] + 1))`,
			"1\n #JUSTERR",
		},
		{
			`a=(b); echo ${a[-2]-def}`,
			"def\n #JUSTERR",
		},
		{
			`a=(b); echo ${#a[-2]}; echo after $?`,
			"a: bad array subscript\nexit status 1 #JUSTERR",
		},
		{
			`a=(b); (echo ${#a[-2]}; echo in); echo after $?`,
			"a: bad array subscript\nafter 1\n #JUSTERR",
		},
		{
			"a=(b)\necho ${#a[-2]}; echo same\necho after $?",
			"a: bad array subscript\nafter 1\n #JUSTERR",
		},
		{
			`a=([0]=' x ' [1]=' y '); for v in "${a[@]}"; do echo "$v"; done`,
			" x \n y \n",
		},
		{
			`a=([0]=' x ' [1]=' y '); for v in "${a[*]}"; do echo "$v"; done`,
			" x   y \n",
		},
		{
			`a=([0]=' x ' [1]=' y '); for v in "${!a[@]}"; do echo "$v"; done`,
			"0\n1\n",
		},
		{
			`a=([0]=' x ' [1]=' y '); for v in "${!a[*]}"; do echo "$v"; done`,
			"0 1\n",
		},

		// list expansions within a longer quoted string
		{`a=(1 2); printf "<%s>" "x${a[@]}y"; echo`, "<x1><2y>\n"},
		{`a=(1 2); printf "<%s>" "x${a[*]}y"; echo`, "<x1 2y>\n"},
		{`a=(); printf "<%s>" "x${a[@]}y"; echo`, "<xy>\n"},
		{`a=("" ""); printf "<%s>" "${a[@]}b" "-${a[@]}"; echo`, "<><b><-><>\n"},
		{`a=(1 2); b=(3 4); printf "<%s>" "a${a[@]}b${b[@]}c" "${a[@]}${b[@]}"; echo`, "<a1><2b3><4c><1><23><4>\n"},
		{`set -- 1 2; printf "<%s>" "x$@y" "x${@}y" "x$*y"; echo`, "<x1><2y><x1><2y><x1 2y>\n"},
		{`set --; printf "<%s>" "x$@y" "$@" "x$@"; echo`, "<xy><x>\n"},
		// A quoted string holding an empty list and no literal text produces
		// no field when it expands to nothing.
		{`a=(); x=; set --; set -- "${a[@]}${a[@]}" "$@$x" "${a[*]}$@" "$@$(true)"; echo $#`, "0\n"},
		{`a=(); e=(''); x=; set --; set -- """$@" "$@"'' "${e[@]}$x" "${a[*]}$x" "$@x"; echo $#`, "5\n"},
		// A list from an operator's word can split a string which began with an empty list.
		{`a=(); set -- 1 2; printf "<%s>" a\ "${a[@]}${u-"$@"}" x$1"${a[@]}${u:-$@}"; echo`, "<a 1><2><x11><2>\n"},
		{`a=(); set -- b ""; printf "<%s>" "${a[@]}${u-"$@"}"; echo`, "<b><>\n"},
		// Such a string expands to an empty field if the list in the word is empty too.
		{`a=(); set -- "$@${u-}"; echo $#; set -- "$@${u-$@}"; echo $#; set -- "${a[@]}${u-"${a[@]}"}"; echo $#`, "0\n1\n1\n"},

		// operators testing a list as a whole
		{`a=(); printf "<%s>" "${a[@]:+alt}"; echo; printf "<%s>" "${a[@]-d}"; echo; set --; printf "<%s>" "${@-d}"; echo`, "<>\n<d>\n<d>\n"},
		{`a=(1 2); printf "<%s>" "${a[@]:+alt}"; echo; printf "<%s>" "${a[@]-d}" "${a[@]:-d}"; echo`, "<alt>\n<1><2><1><2>\n"},
		{`a=(""); printf "<%s>" "${a[@]-d}" "${a[@]:-d}" "${a[@]:+s}" "${a[@]+s}"; echo`, "<><d><><s>\n"},
		{`a=("" ""); printf "<%s>" "${a[@]:+s}" "${a[*]:+s}"; echo`, "<s><s>\n"},
		{`declare -a a; printf "<%s>" "${a[@]-d}" "${a[@]+s}"; echo`, "<d>\n"},
		{`a=(); echo ${a[@]-d} ${a[*]:-e}; set --; echo ${@-f} ${*:-g}`, "d e\nf g\n"},
		{
			`a=(); echo "${a[@]:?err}"; echo after`,
			"a: err\nexit status 1 #JUSTERR",
		},

		// operators resulting in a word which holds a list
		{`a=(a "b c"); printf "<%s>" "${a[@]+"${a[@]}"}" "${a[@]:+${a[@]}}" "${a[*]+"${a[@]}"}"; echo`, "<a><b c><a><b c><a><b c>\n"},
		{`set -- a "b c"; printf "<%s>" "${@+"$@"}" "${u-$@}" "${u:-"$@"}"; echo`, "<a><b c><a><b c><a><b c>\n"},
		{`a=(1 2); printf "<%s>" "${a[@]+x y}" "${a[@]+p"${a[@]}"s}" "p${u-"${a[@]}"}s"; echo`, "<x y><p1><2s><p1><2s>\n"},
		{`set -- 1 2; printf "<%s>" "${u-$*}" "${u-"$*"}"; echo`, "<1 2><1 2>\n"},
		// Unlike a list of its own, an empty list in a word still produces a field.
		{`set --; a=(1); printf "<%s>" "${a[@]+"$@"}" "${u-"$@"}" "${u-$@}"; echo`, "<><><>\n"},
		// The subscript of an element is evaluated once.
		{`a=(x y z); i=0; echo "${a[i++]-d}" $i; j=0; echo "${a[j++]:+s}" $j`, "x 1\ns 1\n"},

		// operators transforming each element of a list
		{`a=(ab cd); printf "<%s>" "${a[@]@U}" "${a[@]@u}" "${a[@]@L}" "${a[@]@E}"; echo`, "<AB><CD><Ab><Cd><ab><cd><ab><cd>\n"},
		{`a=(ab cd); printf "<%s>" ${a[@]@U} ${a[*]@U}; echo`, "<AB><CD><AB><CD>\n"},
		{`a=(a b); printf "<%s>" "${a[@]@Q}"; echo`, "<a><b>\n #IGNORE bash quotes the values"},
		{`a=(x y); echo "${a[@]@a}" "${a[*]@a}"; declare -Ar m=([k]=v); echo "${m[@]@a}"`, "a a a a\nAr\n"},
		{`a=("x y" "p q"); printf "<%s>" ${a[@]@u} ${a[*]@Q}; echo`, "<X><y><P><q><'x><y'><'p><q'>\n"},
		{`a=("x y" z); IFS=; printf "<%s>" ${a[@]@U} ${a[*]@k}; echo`, "<X Y><Z><0><x y><1><z>\n"},
		// Positional parameters have no attributes, and a nameref gives those
		// of the variable it refers to.
		{`a=(x y); set -- p q; printf "<%s>" ${a[@]@a} "${@@a}" "${*@a}"; echo`, "<a><a><><>< >\n"},
		{`a=(x); declare -n r=a; x='1 2'; declare -n s=x; printf "<%s>" "${r@a}" "${r[@]@a}" "${s@a}" "${s@A}"; echo`, "<a><a><><x='1 2'>\n"},
		{`a=(x); readonly b=1; declare -n r=a s=b; printf "<%s>" "${!r@a}" "${!s@a}" "${!s}"; echo`, "<><><b>\n #IGNORE ${!ref} on a nameref has no attributes"},
		{`declare -a f; declare -A m; e=(); printf "<%s>" "${f[@]@a}" "${f[*]@a}" ${f[@]@a} "${m[@]@a}" "${e[@]@a}" "${e[*]@a}"; echo`, "<a><a><a><A><>\n"},

		// @K and @k list the keys and values of an array, and quote any other
		// value like @Q.
		{`a=("x y" b); a[5]=c; printf "<%s>" "${a[@]@k}" "${a[*]@k}" ${a[@]@k}; echo`, "<0><x y><1><b><5><c><0 x y 1 b 5 c><0><x><y><1><b><5><c>\n"},
		{`declare -A m=([k]="v w"); printf "<%s>" "${m[@]@k}" "${m[*]@k}"; echo`, "<k><v w><k v w>\n"},
		{`a=("x y" b); declare -A m=([k]="v w"); printf "<%s>" "${a[@]@K}" "${a[*]@K}" "${m[@]@K}"; echo`, "<0 'x y' 1 b><0 'x y' 1 b><k 'v w'>\n #IGNORE bash quotes the values differently"},
		{`a=("x y" '$z'); a[5]=c; eval "b=(${a[@]@K})"; printf "<%s>" "${b[@]}"; echo`, "<0><x y><1><$z><5><c>\n"},
		{`e=(); printf "<%s>" "${e[@]@K}" "${e[*]@K}" "${e[@]@k}"; echo`, "<>\n"},
		{`a=("x y" b); declare -A m=([k]="v w"); printf "<%s>" "${a[0]@K}" "${m[k]@k}" "${a@K}" "${u@Q}" "${u@K}" "${a[9]@Q}"; echo`, "<'x y'><'v w'><'x y'><><><>\n"},
		{`set -- "p q" "r s"; printf "<%s>" "${@@K}" "${*@k}"; echo`, "<'p q'><'r s'><'p q' 'r s'>\n"},

		// @A on an array gives a declare command, which a quoted "@" form
		// splits into words, and on $@ a set command.
		{`a=("x y" '$z'); a[5]=c; s=${a[@]@A}; unset a; eval "$s"; printf "<%s>" "${!a[@]}" "${a[@]}"; echo`, "<0><1><5><x y><$z><c>\n"},
		{`declare -A m=(['a b']='$x' [k]=v); s=${m[*]@A}; unset m; eval "$s"; echo "${m['a b']}|${m[k]}"`, "$x|v\n"},
		{`a=("x y" z); set -- "${a[@]@A}"; echo $#; set -- "${a[*]@A}"; echo $#`, "3\n1\n"},
		{`e=(); declare -a f; printf "<%s>" "${e[*]@A}" "${f[*]@A}" "${f[@]@A}"; echo`, "<declare -a e=()><declare -a f><declare><-a><f>\n"},
		{`a=("x y" b); declare -A m=([k]="v w"); printf "<%s>" "${a[@]@A}" "${m[*]@A}"; echo`, "<declare><-a><a=([0]='x y' [1]=b)><declare -A m=([k]='v w')>\n #IGNORE bash quotes the values differently"},
		{`set -- "p q" "r s"; printf "<%s>" "${@@A}" "${*@A}" "${1@A}" "${?@A}"; echo`, "<set><--><'p q'><'r s'><set -- 'p q' 'r s'><><>\n"},
		{`a=("x,y" z); IFS=,; set -- "${a[@]@A}"; echo $#; set -- ${a[@]@A}; echo $#; IFS=; set -- "${a[@]@A}" ${a[@]@A}; echo $#`, "3\n2\n6\n #IGNORE the quoted words are not split on IFS"},
		{`set -- "p q" "r s"; IFS=,; printf "<%s>" "${@@A}" ${@@A}; IFS=; printf "<%s>" "${@@A}" ${*@A}; echo`, "<set><--><'p q'><'r s'><set -- 'p q' 'r s'><set><--><'p q'><'r s'><set><--><'p q'><'r s'>\n #IGNORE the words are not split on IFS"},

		// Unset variables can still have attributes.
		{`declare s; declare -x x; declare -r r; printf "<%s>" "${s[*]@A}" "${x[*]@a}" ${x[@]@a} "${r[@]@A}" "${r[@]@a}"; echo`, "<><x><x><declare -r r><r>\n"},
		// Unquoted list expansions with operators split into fields for any IFS.
		{`a=(xa xb); IFS=,; printf "<%s>" ${a[@]#x} ${a[@]/x/y} ${!a[@]} ${a[@]:-z}; echo`, "<a><b><ya><yb><0><1><xa><xb>\n"},
		{`a=(xa xb); IFS=; printf "<%s>" ${a[@]/x/y} ${a[@]^} ${a[*]:-z}; echo`, "<ya><yb><Xa><Xb><xa><xb>\n"},
		// A few of them still join their elements when IFS is null.
		{`a=(xa xb); foo1=; foo2=; IFS=; printf "<%s>" ${a[@]#x} ${a[@]%b} ${!foo*}; echo`, "<a b><xa x><foo1foo2>\n"},
		{`set -u; declare -a e; x="${e[*]}"; echo "<$x>"`, "<>\n"},
		{`set -u; echo "<${!nopre*}>"`, "<>\n"},
		{`set -u; printf "<%s>" a ${u[@]} "${!u[@]}"; echo`, "<a>\n"},
		{`echo "${*:=x}"; echo unreachable`, "$*: cannot assign in this way\nexit status 1"},
		{`echo "${@:=x}"; echo unreachable`, "$@: cannot assign in this way\nexit status 1"},
		{`a=(); (echo "${a[@]:=x}"; echo unreachable) || echo failed`, "a[@]: bad array subscript\nfailed\n"},
		{`(echo ${u[*]=x}; echo unreachable) || echo failed`, "u[*]: bad array subscript\nfailed\n"},
		{`declare -A m; echo "${m[@]:=x}" ${m[@]} "${!m[@]}"`, "x x @\n"},
		// The word of an operator is only expanded when it is used.
		{`x=1; i=0; : ${x:-$((i++))} "${x-$((i++))}" ${x:=$((i++))} ${x:?$((i++))} ${u:+$((i++))}; echo $i`, "0\n"},
		{`i=0; a=(); : "${a[@]#$((i++))}" ${u/x/$((i++))} "${u[@]^^$((i++))}"; echo $i`, "0\n"},
		// The word keeps its quoting, and only its unquoted text is split.
		{`set -- "a b" c; printf "<%s>" ${1+"$@"} x${2:+"$@"}y; echo`, "<a b><c><xa b><cy>\n"},
		{`f="x y"; printf "<%s>" ${f:+--opt "$f"} ${u:-"a b"} ${u-a\ b c}; echo`, "<--opt><x y><a b><a b><c>\n"},
		{`printf "<%s>" ${u:-""} ${u-"$u"} ${u:- a }; echo`, "<><><a>\n"},
		{`printf "<%s>" ${u:-${v:-"a b" c}} ${u:-"${v:-"a b" c}"}; echo`, "<a b><c><a b c>\n"},
		{`touch aa; echo ${u:-"*"} ${u:-\*} ${u:-a*}`, "* * aa\n"},
		{`printf "<%s>" ${u:-a b@(c)} ${u-really?(y/n)}; echo`, "<a><b@(c)><really?(y/n)>\n"},
		{`HOME="/h x"; printf "<%s>" ${u:-~} ${u:-~/y}; echo`, "</h x></h x/y>\n"},
		{`IFS=:; set -- "a b" c; printf "<%s>" ${1+"$@"} ${u:-a:b "c:d"}; echo`, "<a b><c><a><b c:d>\n"},
		{`IFS=:; set -- "a b" c; printf "<%s>" ${u:-$@}; echo`, "<a b c>\n"},

		// Unquoted backslashes are removed from assignment values and
		// other words which do not undergo field splitting.
		{`x=a\ b; echo "$x"; x=\$y; echo "$x"; echo "${u-\$y}"; x=a\\b; echo "$x"; x=\"q\"; echo "$x"`, "a b\n$y\n$y\na\\b\n\"q\"\n"},
		{`f() { local x=a\ b; echo "$x"; }; f; a=([0]=x\ y); echo "${a[0]}"; x=a\*b; echo "$x"`, "a b\nx y\na*b\n"},
		{`case a\ b in "a b") echo yes;; esac; [[ a\ b == "a b" ]] && echo yes2; cat <<< a\ b`, "yes\nyes2\na b\n"},
		{`echo hi > a\ b; [[ -e "a b" ]] && cat "a b"`, "hi\n"},
		{`[[ x == \* ]] && echo m1; [[ \* == \* ]] && echo m2; case x in \*) echo m3;; esac; case "*" in \*) echo m4;; esac`, "m2\nm4\n"},
		// Within double quotes or a here-document, an operand like ${x:-word}
		// follows the rules of double quotes, and quoted pattern characters
		// match literally.
		{`echo "${x:-a\b}" "${x:-a\$b}" "${x:-a\"b}" ${x:-a\b}; a=(); echo "${a[@]:-a\b}"`, "a\\b a$b a\"b ab\na\\b\n"},
		{"cat <<EOF\n${x:-a\\b} ${x:-a\\$b}\nEOF", "a\\b a$b\n"},
		{`y='a*b'; echo ${y#a\*} ${y#"a*"} "${y#a\*}" ${y%\*b}; p='a*'; echo "${y#"$p"}"`, "b b b a\nb\n"},
		// Backslashes within expanded values are kept.
		{`x='a\b'; [ "$x" = ab ] && echo m1; [ ab = "$x" ] && echo m2; [ "$x" != ab ] && echo m3; test "$x" = 'a\b' && echo m4`, "m3\nm4\n"},
		{`v='y=a\b'; declare "$v"; echo "$y"; f() { local "$v"; echo "$y"; }; f; export "$v"; echo "$y"`, "a\\b\na\\b\na\\b\n"},

		// weird assignments
		{"a=b; a=(c d); echo ${a[@]}", "c d\n"},
		{"a=(b c); a=d; echo ${a[@]}", "d c\n"},
		{"declare -A a=([x]=b [y]=c); a=d; for e in ${a[@]}; do echo $e; done | sort", "b\nc\nd\n"},
		{"i=3; a=b; a[i]=x; echo ${a[@]}", "b x\n"},
		{"i=3; declare a=(b); a[i]=x; echo ${!a[@]}", "0 3\n"},
		{`a=(x "" y); echo ${!a[@]}; echo "${!a[@]}"`, "0 1 2\n0 1 2\n"},
		{"a=(0 1 2 3 4 5 6 7 8 9 10); echo ${!a[@]}", "0 1 2 3 4 5 6 7 8 9 10\n"},
		{"i=3; declare -A a=(['x']=b); a[i]=x; for e in ${!a[@]}; do echo $e; done | sort", "i\nx\n"},
		// Assignments take the existing kind of the variable and the
		// subscript into account.
		{"x=1; x+=; echo \"[$x]\"", "[1]\n"},
		{"a=(x y); a[1]+=Q; echo ${a[@]}", "x yQ\n"},
		{"a=(1 2 3); a[-1]+=x; echo ${a[@]}", "1 2 3x\n"},
		{"a=(1 2); a=; declare -p a", "declare -a a=([0]='' [1]=2)\n #IGNORE declare -p quotes values differently"},
		{`k=x; a=(-D$k=v = "$k"=w [5]==z); echo "${!a[@]}"; printf "<%s>" "${a[@]}"; echo`, "0 1 2 5\n<-Dx=v><=><x=w><=z>\n"},
		{`a=([1]= y [5]=z); echo "${!a[@]}"; printf "<%s>" "${a[@]}"; echo`, "1 2 5\n<><y><z>\n"},
		// TODO: support appending to array elements; eval is only needed while they fail to parse.
		{`eval 'a=(1 [0]+=v)'; echo "${a[@]}"`, "eval: 1:6: `[x]` must be followed by `=`\n\n #IGNORE TODO: bash prints 1v"},
		{`declare -A m=([k]=1); eval 'm+=([k]+=v [j]+=w)'; echo "${m[k]} ${m[j]}"`, "eval: 1:5: `[x]` must be followed by `=`\n1 \n #IGNORE TODO: bash prints 1v w"},
		{"a=([1]=x); a+=; declare -p a", "declare -a a=([0]='' [1]=x)\n #IGNORE declare -p quotes values differently"},
		{"s=x; s+=(y); declare -p s", "declare -a s=([0]=x [1]=y)\n #IGNORE declare -p quotes values differently"},
		{"declare -a x=1; declare -p x", "declare -a x=([0]=1)\n #IGNORE declare -p quotes values differently"},
		{"declare -A x=1; declare -p x", "declare -A x=([0]=1)\n #IGNORE bash prints a trailing space"},
		{"declare a[2]=x; declare -p a", "declare -a a=([2]=x)\n #IGNORE declare -p quotes values differently"},
		{"x=1; declare -A x; declare -p x", "declare -A x=([0]=1)\n #IGNORE bash prints a trailing space"},
		{"declare -A A=([k]=v); A[k]+=w; echo ${A[k]}", "vw\n"},
		{"declare -A A=([k]=v); A+=([j]=1); echo ${A[j]}${A[k]}", "1v\n"},
		{"declare -A A=([k]=v); A+=x; echo ${A[0]}${A[k]}", "xv\n"},
		{"declare -A A=([k]=v); A=x; echo ${A[0]}${A[k]}", "xv\n"},
		{"declare -A m; m=([foo]=1 [bar]=2); echo ${m[foo]} ${m[bar]}", "1 2\n"},
		{"declare -A A; A=(a 1 b); echo ${A[b]-unset}", "\n"},
		{
			"a=(1 2); declare -A a; echo st=$?; declare -p a",
			"declare: a: cannot convert indexed to associative array\nst=1\ndeclare -a a=([0]=1 [1]=2)\n #IGNORE declare -p quotes values differently",
		},
		{
			"declare -A m=([k]=v); declare -a m; echo st=$?; declare -p m",
			"declare: m: cannot convert associative to indexed array\nst=1\ndeclare -A m=([k]=v)\n #IGNORE declare -p quotes values differently",
		},
		{
			"a=(1); a[-5]=x; echo after",
			"a[-5]: bad array subscript\nexit status 1",
		},
		{
			"declare -A A; A=([k]=v w); echo after",
			"A: w: must use subscript when assigning associative array\nexit status 1",
		},
		// A subshell modifies a copy of an array.
		{"a=(x y); (a+=Z); echo ${a[@]}", "x y\n"},
		{"a=(x y); (a[0]+=Z); echo ${a[@]}", "x y\n"},
		{"declare -A A=([k]=v); (A[k]+=w); echo ${A[k]}", "v\n"},
		// A prefix assignment starts from the string value.
		{"x=1; x+=2 $ENV_PROG | grep '^x='; echo $x", "x=12\n1\n"},
		{"a=(1 2); a=x $ENV_PROG | grep '^a='; echo ${a[@]}", "a=x\n1 2\n"},

		// sparse indexed arrays
		{"a[5]=x; echo ${#a[@]} ${a[@]} ${!a[@]}", "1 x 5\n"},
		{"a=([5]=x [2]=y); echo ${!a[@]}; echo ${a[@]}", "2 5\ny x\n"},
		{"a=([5]=x y z); echo ${!a[@]}", "5 6 7\n"},
		{"a[5]=x; a[2]=y; declare -p a", "declare -a a=([2]=y [5]=x)\n #IGNORE declare -p quotes values differently"},
		{"a[5]=x; echo ${a[0]-unset} ${a[5]}; echo \"${a[@]}\"", "unset x\nx\n"},
		{"a=(x y z); unset 'a[1]'; echo ${#a[@]} ${!a[@]} ${a[@]}", "2 0 2 x z\n"},
		{"a=(x y z); unset 'a[2]'; echo ${#a[@]} ${!a[@]} ${a[@]}", "2 0 1 x y\n"},
		{"a=(x y z); unset 'a[1]'; a+=(w); echo ${!a[@]}", "0 2 3\n"},
		{"a=(x y z); unset 'a[@]'; echo ${#a[@]}", "0\n"},
		{"a=(w x y z); i=2; unset \"a[i+1]\"; echo ${!a[@]}", "0 1 2\n"},
		{"declare -A a=([x]=1 [y]=2); unset 'a[x]'; echo ${!a[@]}", "y\n"},
		{"a=(1 2 3); a[-1]=x; echo ${a[@]}", "1 2 x\n"},
		{"a=(x); a+=([5]=z w); echo ${!a[@]}; echo ${a[@]}", "0 5 6\nx z w\n"},
		{"a=s; a+=([0]=x); echo ${a[@]}", "x\n"},
		{"a=([5]=x); a+=s; echo ${!a[@]}; echo ${a[@]}", "0 5\ns x\n"},
		{"a=([1]=one [5]=five [10]=ten); echo ${a[@]:2:2}; echo ${a[@]:5}; echo ${a[@]: -1}", "five ten\nfive ten\nten\n"},
		{"a=([2]=x [5]=y); echo \"${a[@]::1}\" \"${a[@]:0}\"", "x x y\n"},
		{"a=([2]=x [5]=y); echo $a ${a[0]-unset}", "unset\n"},
		{"a=([0]=x [5]=y); echo $a", "x\n"},
		{"a=([5]=x); echo ${a+set} ${a-unset}", "unset\n"},
		{"a=(x y); : \"${a[5]=z}\"; declare -p a", "declare -a a=([0]=x [1]=y [5]=z)\n #IGNORE declare -p quotes values differently"},
		{"s=x; : \"${s[1]=z}\"; declare -p s", "declare -a s=([0]=x [1]=z)\n #IGNORE declare -p quotes values differently"},
		{"declare -A m=([k]=v); : \"${m[j]=z}\"; echo ${m[j]} ${m[k]}", "z v\n"},

		{"a=([5]=b [-1]=c d); declare -p a", "declare -a a=([5]=c [6]=d)\n #IGNORE declare -p quotes values differently"},
		{"a=(1 2 3); echo ${a[-1]} ${a[-3]}", "3 1\n"},
		{"a=(x); unset 'a[]'; echo $?; declare -p a", "0\ndeclare -a a=([0]=x)\n #IGNORE declare -p quotes values differently"},
		{"s=x; unset 's[0]'; echo ${s-unset}", "unset\n"},
		{"s=x; unset 's[5]'; echo $s", "unset: s: not an array variable\nx\n"},
		{"a=([5]=x); (a[2]=y; echo ${!a[@]}); echo ${!a[@]}", "2 5\n5\n"},
		{"a=([1]=y [0]=x); declare -p a", "declare -a a=([0]=x [1]=y)\n #IGNORE declare -p quotes values differently"},
		{"declare -n r=a; a=(1 2 3); unset 'r[1]'; echo ${!a[@]}", "0 2\n"},
	}},
	{"assoc-arrays", []runTest{
		// associative arrays
		{
			`a=foo; echo ${a[""]} ${a["x"]}`,
			"foo foo\n",
		},
		{
			`declare -A a=(); echo ${a[0]} ${a[@]} ${a[1]} ${a["x"]}`,
			"\n",
		},
		{
			`declare -A a=([x]=b [y]=c); echo $a; echo ${a[0]}; echo ${a["x"]}; echo ${a["_"]}`,
			"\n\nb\n\n",
		},
		{
			`declare -Ag a=([x]=y); echo ${a["x"]}`,
			"y\n",
		},
		{
			`declare -A a=([x]=b [y]=c); for e in ${a[@]}; do echo $e; done | sort`,
			"b\nc\n",
		},
		{
			`declare -A a=([y]=b [x]=c); for e in ${a[*]}; do echo $e; done | sort`,
			"b\nc\n",
		},
		{
			`declare -A a=([x]=a); a["y"]=d; a["x"]=c; for e in ${a[@]}; do echo $e; done | sort`,
			"c\nd\n",
		},
		{
			`declare -A a=([x]=a); a[y]=d; a[x]=c; for e in ${a[@]}; do echo $e; done | sort`,
			"c\nd\n",
		},
		{
			// cheating a little; bash just did a=c
			`a=(["x"]=b ["y"]=c); echo ${a["y"]}`,
			"c\n",
		},
		{
			`declare -A a=(['x']=b); echo ${a['x']} ${a[$'x']} ${a[$"x"]}`,
			"b b b\n",
		},
		{
			`a=(['x']=b); echo ${a['y']}`,
			"\n #IGNORE bash requires -A",
		},
		{
			`declare -A a=(['a  1']=' x ' ['b  2']=' y '); for v in "${a[@]}"; do echo "$v"; done | sort`,
			" x \n y \n",
		},
		{
			`declare -A a=(['a  1']=' x ' ['b  2']=' y '); for v in "${a[*]}"; do echo "$v"; done`,
			" x   y \n",
		},
		{
			`declare -A a=(['a  1']=' x ' ['b  2']=' y '); for v in "${!a[@]}"; do echo "$v"; done | sort`,
			"a  1\nb  2\n",
		},
		{
			`declare -A a=(['a  1']=' x ' ['b  2']=' y '); for v in "${!a[*]}"; do echo "$v"; done`,
			"a  1 b  2\n",
		},
		{
			`declare -A a; a[a]=x; a[b]=y; for v in "${!a[@]}"; do echo "$v"; done | sort`,
			"a\nb\n",
		},
		{
			`declare -A a; a[a]=x; a[b]=y; declare -A a; for v in "${!a[@]}"; do echo "$v"; done | sort`,
			"a\nb\n",
		},
		// list expansions of associative arrays
		{`declare -A A; echo "${#A[@]}" "${#A[*]}"`, "0 0\n"},
		{`declare -A A=([a]=1 [b]=2 [c]=3); echo ${#A[@]} ${#A[*]}`, "3 3\n"},
		{
			`declare -A A=([b]=2 [a]=1); echo "${!A[@]}" "${A[@]}" ${!A[*]} ${A[*]}`,
			"a b 1 2 a b 1 2\n #IGNORE bash orders the elements by hash",
		},
		{`declare -A A=([a]=x); printf "<%s>" "${A[@]@U}" "${!A[@]}"; echo`, "<X><a>\n"},

		// unquoted keys which parse as arithmetic expressions
		{`declare -A m; m[foo-bar]=1; m[a/b]=2; echo "${m["foo-bar"]}" "${m["a/b"]}"`, "1 2\n"},
		{`declare -A m=([foo-bar]=x); echo "${m[foo-bar]}"`, "x\n"},
		{`declare -A m; : "${m[x+1]=y}"; echo "${m["x+1"]}"`, "y\n"},
		{`declare -A m; x=a; m[$x-1]=v; echo "${m["a-1"]}" "${m[$x-1]}"`, "v v\n"},
		{`declare -A m=([.a]=1); m[a.b]=2; m[1.5]=3; echo "${m[".a"]}" "${m["a.b"]}" "${m["1.5"]}" "${m[a.b]}"`, "1 2 3 2\n"},
		// key-value pairs without subscripts
		{"declare -A m=(a 1 b 2); echo ${m[a]} ${m[b]}", "1 2\n"},
		{"declare -A m=(a 1 b); echo ${m[a]} ${m[b]+set}", "1 set\n"},
		{`v="p q"; declare -A m=($v "x y" z); echo "${m["p q"]}" ${m[z]+set}`, "x y set\n"},
		{`declare -A m=(a 1 [x]=2 b 3); echo "${m["[x]=2"]}" ${m[3]+set}`, "b set\n"},
		{
			"declare -A m=([x]=1 a 1)",
			"m: a: must use subscript when assigning associative array\nexit status 1 #JUSTERR",
		},
	}},
	{"export", []runTest{
		{"declare foo=bar; $ENV_PROG | grep '^foo='", "exit status 1"},
		{"declare -x foo=bar; $ENV_PROG | grep '^foo='", "foo=bar\n"},
		{"export foo=bar; $ENV_PROG | grep '^foo='", "foo=bar\n"},
		{"foo=bar; export foo; $ENV_PROG | grep '^foo='", "foo=bar\n"},
		{"export foo=bar; foo=baz; $ENV_PROG | grep '^foo='", "foo=baz\n"},
		{"export foo=bar; readonly foo=baz; $ENV_PROG | grep '^foo='", "foo=baz\n"},
		{"export foo=(1 2); $ENV_PROG | grep '^foo='", "exit status 1"},
		{"declare -A foo=([a]=b); export foo; $ENV_PROG | grep '^foo='", "exit status 1"},
		{"export foo=(b c); foo=x; $ENV_PROG | grep '^foo='", "exit status 1"},
		{"foo() { bar=foo; export bar; }; foo; $ENV_PROG | grep ^bar=", "bar=foo\n"},
		{"foo() { export bar; }; bar=foo; foo; $ENV_PROG | grep ^bar=", "bar=foo\n"},
		{"foo() { export bar; }; foo; bar=foo; $ENV_PROG | grep ^bar=", "bar=foo\n"},
		{"foo() { export bar=foo; }; foo; readonly bar; $ENV_PROG | grep ^bar=", "bar=foo\n"},
		{"export foo=0; for foo in a; do :; done; $ENV_PROG | grep '^foo='", "foo=a\n"},
		{"export foo=0; read foo <<< a; $ENV_PROG | grep '^foo='", "foo=a\n"},
		{"export foo=0; getopts a foo -a; $ENV_PROG | grep '^foo='", "foo=a\n"},
		{"export foo=0; : $((foo=1)); $ENV_PROG | grep '^foo='", "foo=1\n"},
		{"export foo; : ${foo:=a}; $ENV_PROG | grep '^foo='", "foo=a\n"},
	}},
	{"local", []runTest{
		{
			"local a=b",
			"local: can only be used in a function\nexit status 1",
		},
		{
			"local a=b 2>/dev/null; echo $a",
			"\n",
		},
		{
			"{ local a=b; }",
			"local: can only be used in a function\nexit status 1",
		},
		{
			"echo 'local a=b' >a; source ./a",
			"local: can only be used in a function\nexit status 1 #JUSTERR",
		},
		{
			"echo 'local a=b' >a; f() { source ./a; }; f; echo $a",
			"\n",
		},
		{
			"f() { local a=b; }; f; echo $a",
			"\n",
		},
		{
			"a=x; f() { local a=b; }; f; echo $a",
			"x\n",
		},
		{
			"a=x; f() { echo $a; local a=b; echo $a; }; f",
			"x\nb\n",
		},
		{
			"f1() { local a=b; }; f2() { f1; echo $a; }; f2",
			"\n",
		},
		{
			"f() { a=1; declare b=2; export c=3; readonly d=4; declare -g e=5; }; f; echo $a $b $c $d $e",
			"1 3 4 5\n",
		},
		{
			`f() { local x; [[ -v x ]] && echo set || echo unset; }; f`,
			"unset\n",
		},
		{
			`f() { local x=; [[ -v x ]] && echo set || echo unset; }; f`,
			"set\n",
		},
		{
			`export x=before; f() { local x; export x=after; $ENV_PROG | grep '^x='; }; f; echo $x`,
			"x=after\nbefore\n",
		},
		{
			`foo=x; f() { local foo; echo "${foo+set}|${foo-unset}"; declare -p foo; }; f; declare -p foo`,
			"|unset\ndeclare -- foo\ndeclare -- foo=x\n #IGNORE declare -p quotes values differently",
		},
		{
			`export foo=x; f() { local foo; declare -p foo; $ENV_PROG >env.txt; grep '^foo=' <env.txt; foo=y; $ENV_PROG | grep '^foo='; }; f; declare -p foo`,
			"declare -x foo\nfoo=x\nfoo=y\ndeclare -x foo=x\n #IGNORE declare -p quotes values differently",
		},
		{
			`readonly foo=x; f() { local foo 2>/dev/null; echo "$? ${foo+set}"; }; f`,
			"1 set\n",
		},
		{
			`foo=(a b); declare -A bar=([k]=v); f() { local foo bar; declare -p foo bar; }; f; declare -p foo`,
			"declare -- foo\ndeclare -- bar\ndeclare -a foo=([0]=a [1]=b)\n #IGNORE declare -p quotes values differently",
		},
		{
			`foo=x; f() { declare foo; echo "${foo+set}|"; }; f; echo "$foo"`,
			"|\nx\n",
		},
		{
			`foo=x; bar=x; f() { local -a foo; local -A bar; declare -p foo bar; }; f`,
			"declare -a foo\ndeclare -A bar\n",
		},
		{
			`export foo=x; f() { local -a foo; declare -p foo; }; f`,
			"declare -ax foo\n",
		},
		{
			`foo=x; f() { local -x foo; declare -p foo; $ENV_PROG | grep -q '^foo=' || echo none; }; f`,
			"declare -x foo\nnone\n",
		},
		{
			`foo=x; f() { local -r foo; declare -p foo; }; f`,
			"declare -r foo\n",
		},
		{
			`foo=x; f() { local foo=y; local foo; echo "$foo"; }; f`,
			"y\n",
		},
		{
			`f() { local -x foo=a; g; }; g() { local foo; echo "${foo-unset}"; $ENV_PROG >env.txt; grep '^foo=' <env.txt; }; f`,
			"unset\nfoo=a\n",
		},
		{
			`export foo=x; f() { local foo; unset foo; $ENV_PROG >env.txt; grep '^foo=' <env.txt; }; f`,
			"foo=x\n",
		},
		{
			"getx() { echo $X; }; f() { local X=Y; getx; echo $X; }; f",
			"Y\nY\n",
		},
		{
			"setx() { X=Y; }; f() { local X; setx; echo $X; }; f",
			"Y\n",
		},
		{
			"setx() { local X=Y; }; f() { local X; setx; echo $X; }; f",
			"\n",
		},
		{
			"setx() { declare X=Y; }; f() { local X; setx; echo $X; }; f",
			"\n",
		},
		{
			"setx() { X=Y :; }; f() { local X; setx; echo $X; }; f",
			"\n",
		},

		// unset global from inside function
		{"f() { unset foo; echo $foo; }; foo=bar; f", "\n"},
		{"f() { unset foo; }; foo=bar; f; echo $foo", "\n"},
	}},
	{"nameref", []runTest{
		{"declare -n foo=bar; bar=etc; [[ -R foo ]]", ""},
		{"declare -n foo=bar; bar=etc; [ -R foo ]", ""},
		{"nameref foo=bar; bar=etc; [[ -R foo ]]", " #IGNORE nameref is an mksh builtin which bash lacks"},
		{"declare foo=bar; bar=etc; [[ -R foo ]]", "exit status 1"},
		{
			"declare -n foo=bar; bar=etc; echo $foo; bar=zzz; echo $foo",
			"etc\nzzz\n",
		},
		{
			"declare -n foo=bar; bar=(x y); echo ${foo[1]}; bar=(a b); echo ${foo[1]}",
			"y\nb\n",
		},
		{
			"declare -n foo=bar; bar=etc; echo $foo; unset bar; echo $foo",
			"etc\n\n",
		},
		{
			"declare -n a1=a2 a2=a3 a3=a4; a4=x; echo $a1 $a3",
			"x x\n",
		},
		{
			"declare -n foo=bar bar=foo; echo $foo",
			"\n #IGNORE bash warns about the circular name reference",
		},
		{
			"declare -n foo=bar; echo $foo",
			"\n",
		},
		{
			"declare -n foo=bar; echo ${!foo}",
			"bar\n",
		},
		{
			"declare -n foo=bar; bar=etc; echo $foo; echo ${!foo}",
			"etc\nbar\n",
		},
		{
			"declare -n foo=bar; bar=etc; foo=value; echo $foo; echo $bar",
			"value\nvalue\n",
		},
		{
			"declare -n foo=bar; foo=value; echo $foo; echo $bar",
			"value\nvalue\n",
		},
		{
			"declare -n foo=bar; declare foo=value; echo $foo; echo $bar",
			"value\nvalue\n",
		},
		{
			"declare -n foo=bar bar=baz; foo=value; echo $foo; echo $bar; echo $baz",
			"value\nvalue\nvalue\n",
		},
		{
			"declare -n foo=bar; set -u; echo ${foo}",
			"foo: unbound variable\nexit status 1",
		},
		{
			"declare -n foo=bar; set -u; echo ${foo:=value}; echo $foo; echo $bar",
			"value\nvalue\nvalue\n",
		},
		{
			"declare -n foo=bar; foo=value $ENV_PROG | grep '^bar='",
			"bar=value\n",
		},
		// Namerefs are followed on every path which reads or writes a variable.
		{"g() { local -n r=$1; r=v; }; f() { local x=l; g x; echo $x; }; f", "v\n"},
		{"arr=(x y z); declare -n r=arr; r[2]=Z; echo \"${arr[@]}\"", "x y Z\n"},
		{"a=3; declare -n r=a; echo $((r+1)); ((r++)); echo $a", "4\n4\n"},
		{"declare -n r=x; x=1; read r <<< 7; echo $x; mapfile -t r <<< 8; echo ${x[@]}", "7\n8\n"},
		// A for loop makes a nameref refer to each word in turn.
		{`a=1 b=2 x=0; declare -n r=x; for r in a b; do echo "$r"; done; declare -p r x`, "1\n2\ndeclare -n r=b\ndeclare -- x=0\n #IGNORE declare -p quotes values differently"},
		{"declare -n r=x; x=1; unset r; echo \"[${x-unset}] [${r-unset}]\"; declare -p r", "[unset] [unset]\ndeclare -n r=x\n #IGNORE declare -p quotes values differently"},
		{"declare -n r=x; x=1; unset -n r; echo \"[${x-unset}] [${r-unset}]\"", "[1] [unset]\n"},
		{"declare -n r=x; x=1; unset -vn r; echo \"[${x-unset}] [${r-unset}]\"", "[1] [unset]\n"},
		// unset -n leaves alone functions and variables which aren't namerefs.
		{"a=1; unset -n a; echo \"[${a-unset}]\"", "[1]\n"},
		{"a=(1 2); unset -n 'a[0]'; echo \"${a[@]}\"", "1 2\n"},
		{"interp_f() { :; }; unset -n interp_f; type -t interp_f", "function\n"},
		{"readonly a=1; unset -n a 2>/dev/null; echo $?", "1\n"},
		{"f() { :; }; unset -fv f", "unset: cannot simultaneously unset a function and a variable\nexit status 1"},
		{"unset -x a", "unset: invalid option \"-x\"\nexit status 2 #JUSTERR"},
		{
			"declare -n r=x; x=1; readonly r; x=2; echo after",
			"x: readonly variable\nexit status 1",
		},
		{
			"declare -n r=r; echo st=$?",
			"declare: r: nameref variable self references not allowed\nst=1\n",
		},
		{
			"declare -n r='a b'; echo st=$?",
			"declare: `a b': invalid variable name for name reference\nst=1\n",
		},
		{
			"declare -n r; declare -n r='a b'; echo st=$?",
			"declare: `a b': invalid variable name for name reference\nst=1\n",
		},
		{
			"echo ${!@}-${!*}; set -- foo; echo ${!@}-${!*}-${!1}; foo=value; echo ${!@}-${!*}-${!1}",
			"-\n--\nvalue-value-value\n",
		},
		{
			"declare -n ref=arr; ref+=(x y); echo ${ref[@]} ${arr[@]}",
			"x y x y\n",
		},
		// Operators apply to the parameter named by an indirect expansion.
		{`n=x; echo "${!n:-d}"; x=abc; echo "${!n#a}" "${!n^^}" "${!n/b/X}" "${!n:1}" "${!n:+y}"`, "d\nbc ABC aXc bc y\n"},
		{`n=x; x=abc; echo "${!n@Q}" "${!n@U}"`, "abc ABC\n #IGNORE bash quotes the value"},
		{`n=x; echo ${!n=z}; echo $x`, "z\nz\n"},
		{`set -u; n=u; echo "${!n:-d}"`, "d\n"},
		{
			`x=abc; n=x; echo "${!n:?err}"; unset x; echo "${!n:?err}"`,
			"abc\nn: err\nexit status 1 #JUSTERR",
		},
		{
			`unset n; echo "${!n:-d}"; echo after`,
			"n: invalid indirect expansion\nexit status 1",
		},
		{
			`n=""; echo "${!n}"; echo after`,
			": invalid variable name\nexit status 1",
		},
		{
			`n="a b"; echo "${!n}"; echo after`,
			"a b: invalid variable name\nexit status 1",
		},
		// An indirect expansion may name an array element or a list.
		{`a=(p q); n="a[1]"; echo "${!n}"; n="a[@]"; printf "<%s>" "${!n}" "${!n@U}"; echo`, "q\n<p><q><P><Q>\n"},
		{`declare -A A=([k]=v); n="A[k]"; echo "${!n}"; n="A[@]"; echo "${!n}"`, "v\nv\n"},
		{`set -- s t; n=@; printf "<%s>" "${!n}"; echo; n="*"; printf "<%s>" "${!n}"; echo; n=2; echo "${!n}"`, "<s><t>\n<s t>\nt\n"},
		{`set --; echo "[${!1}]" "[${!@}]"`, "[] []\n"},
		{`x=1; n=x; echo "${!n[@]}" "${!n[0]}"`, "0 1\n"},
		{`n=x; declare -n x=y; y=v; echo "${!n}"`, "v\n"},
		{`declare -n r=y; y=v; echo "${!r}" "${!r:-d}"`, "y y\n"},
		{`n=LINENO; echo ${!n}`, "1\n"},
		// A nameref declared without a target gets one from its first assignment.
		{`declare -n ref; ref=x; x=5; echo "${!ref} $ref"; declare -p ref`, "x 5\ndeclare -n ref=x\n #IGNORE declare -p quotes values differently"},
		{`f() { local -n ref; ref=$1; ref=9; }; f x; echo "[$x]"`, "[9]\n"},
		// Like an assignment, read and getopts set its target.
		{`x=0; declare -n r; read r <<< x; r=5; echo $x; declare -n q; getopts a q -a; declare -p q`, "5\ndeclare -n q=a\n #IGNORE declare -p quotes values differently"},
		// Setting the target of a nameref checks that it is a valid name.
		{
			"declare -n r=x; for r in 'bad name' b; do echo in; done; echo st=$?; declare -p r",
			"`bad name': not a valid identifier\nst=1\ndeclare -n r=x\n #IGNORE declare -p quotes values differently",
		},
		{
			"declare -n r=x; for r in r b; do echo in; done; echo st=$?; declare -p r",
			"r: nameref variable self references not allowed\nst=1\ndeclare -n r=x\n #IGNORE declare -p quotes values differently",
		},
		{
			"declare -n r; read r <<< 'bad name'; echo st=$?; declare -p r",
			"`bad name': not a valid identifier\nst=1\ndeclare -n r\n #JUSTERR",
		},
		{
			"declare -n r\nr='bad name'; echo same\ndeclare -p r",
			"`bad name': not a valid identifier\ndeclare -n r\n",
		},
		{
			"a=(x y); declare -n r s\nr='a[1]'; echo same\nr=z; echo \"<$r>\"; declare -p a\nfor s in 'a[0]'; do echo \"<$s>\"; done; echo st=$?",
			"a[1]: invalid variable name for name reference\n<>\ndeclare -a a=([0]=x [1]=y)\na[0]: invalid variable name for name reference\nst=1\n #IGNORE namerefs to array elements are not supported",
		},
		// The subscript of an indirect expansion is an associative key or an
		// arithmetic expression, depending on the array.
		{`declare -A a=(["foo bar"]=1); n="a[foo bar]"; echo "${!n}"; b=(x y); n="b[1+1-1]"; echo "${!n}"; n="b[@]"; echo "${!n}"`, "1\ny\nx y\n"},
		{
			`b=(x y); n="b[1+]"; echo "${!n}"; echo after`,
			"b[1+]: bad array subscript\nexit status 1 #JUSTERR",
		},
		// The subscript of an indirect expansion is evaluated once.
		{`a=(x y); x=1; y=2; i=0; echo ${!a[i++]} $i; printf "<%s>" "${!a[i++]}"; echo " $i"; j=0; echo "${!a[j++]:-d}" $j`, "1 1\n<2> 2\n1 1\n"},
	}},
	{"readonly", []runTest{
		{"declare -r foo=bar; echo $foo", "bar\n"},
		{"readonly foo=bar; echo $foo", "bar\n"},
		{"readonly foo=bar; export foo; echo $foo", "bar\n"},
		{"readonly foo=bar; readonly bar=foo; export foo bar; echo $bar", "foo\n"},
		{
			"a=b; a=c; echo $a; readonly a; a=d",
			"c\na: readonly variable\nexit status 1",
		},
		{
			"declare -r foo=bar; foo=etc",
			"foo: readonly variable\nexit status 1",
		},
		{
			"declare -r foo=bar; export foo=",
			"export: foo: readonly variable\nexit status 1 #JUSTERR",
		},
		{
			"readonly foo=bar; foo=etc",
			"foo: readonly variable\nexit status 1",
		},
		{
			"foo() { bar=foo; readonly bar; }; foo; bar=bar",
			"bar: readonly variable\nexit status 1",
		},
		{
			"foo() { readonly bar; }; foo; bar=foo",
			"bar: readonly variable\nexit status 1",
		},
		{
			"foo() { readonly bar=foo; }; foo; export bar; $ENV_PROG | grep '^bar='",
			"bar=foo\n",
		},

		// multiple var modes at once
		{
			"declare -r -x foo=bar; $ENV_PROG | grep '^foo='",
			"foo=bar\n",
		},
		{
			"declare -r -x foo=bar; foo=x",
			"foo: readonly variable\nexit status 1",
		},
		// Builtins which fail to set a variable fail too.
		{
			"readonly i=0; unset i; echo st=$?",
			"i: readonly variable\nst=1\n #JUSTERR",
		},
		{
			"readonly i=0; read i <<< x; echo st=$?",
			"i: readonly variable\nst=1\n",
		},
		{
			"readonly i=0; read -a i <<< x; echo st=$?",
			"i: readonly variable\nst=1\n",
		},
		{
			"readonly i=0; mapfile i <<< x; echo st=$?",
			"i: readonly variable\nst=1\n",
		},
		{
			"readonly i=0; getopts a i -a; echo st=$?",
			"i: readonly variable\nst=2\n",
		},
		{
			"readonly i=0; for i in 1 2; do echo body $i; done; echo st=$?",
			"i: readonly variable\nst=1\n",
		},
		{
			"a=(1 2); unset 'a[-5]'; echo st=$?",
			"unset: a[-5]: bad array subscript\nst=1\n #JUSTERR",
		},
		{
			"s=1; unset 's[1]'; echo st=$?",
			"unset: s: not an array variable\nst=1\n",
		},
		// An assignment error abandons the rest of the line, unlike a
		// failing builtin or arithmetic command.
		{
			"readonly i=0; i=1; echo after",
			"i: readonly variable\nexit status 1",
		},
		{
			"readonly i=0; i+=1; echo after",
			"i: readonly variable\nexit status 1",
		},
		{
			"readonly a=(1); a[0]=2; echo after",
			"a: readonly variable\nexit status 1",
		},
		{
			"readonly i=0; i=1 || echo no; echo after",
			"i: readonly variable\nexit status 1",
		},
		{
			"f() { readonly i=0; i=1; echo in f; }; f; echo after",
			"i: readonly variable\nexit status 1",
		},
		{
			"(readonly i=0; i=1; echo inner); echo after",
			"i: readonly variable\nafter\n",
		},
		{
			"trap 'echo trap' EXIT; readonly i=0; i=1; echo after",
			"i: readonly variable\ntrap\nexit status 1",
		},
		{
			"readonly i; echo ${i=3}; echo after",
			"i: readonly variable\nexit status 1 #IGNORE bash fails with status 2",
		},
		{
			"readonly i; echo $((i=3)); echo after",
			"i: readonly variable\nexit status 1",
		},
		{
			"readonly i; ((i=3)); echo after",
			"i: readonly variable\nafter\n",
		},
		{
			"readonly i; let i=3; echo after",
			"i: readonly variable\nafter\n",
		},
		// The script then carries on with the next line.
		{
			"readonly i=0\ni=1; echo same\necho after $?",
			"i: readonly variable\nafter 1\n",
		},
		{
			"readonly i=0\ni=1 <<EOF; echo same\nbody\nEOF\necho after",
			"i: readonly variable\nafter\n",
		},
		{
			"readonly i=0\nf() { i=1; echo in f; }\nf || echo no; echo same\necho after",
			"i: readonly variable\nafter\n",
		},
		{
			"readonly i=0\n{ i=1\necho same\n}; echo same\necho after",
			"i: readonly variable\nafter\n",
		},
		{
			"readonly i=0\neval 'i=1; echo same\necho next'; echo after",
			"i: readonly variable\nnext\nafter\n",
		},
		{
			"readonly i\necho ${i=3}; echo same\necho $((i=3)); echo same\necho after",
			"i: readonly variable\ni: readonly variable\nafter\n",
		},
		{
			"x=08\necho $((x)); echo same\necho after",
			"08: value too great for base\nafter\n #JUSTERR",
		},
		// Any error in an array subscript abandons the rest of the line,
		// even in an arithmetic command, without modifying the array.
		{
			"a=(1 2)\na[08]=5; echo same\nx=1+\n{ a[x]=5; echo same; }\necho after; declare -p a",
			"08: value too great for base\n1+: arithmetic syntax error in expression\nafter\ndeclare -a a=([0]=1 [1]=2)\n #JUSTERR",
		},
		{
			"a=(1 2)\nunset 'a[08]'; echo same\ndeclare a[08]=5; echo same\na+=([1/0]=3); echo same\necho after; declare -p a",
			"08: value too great for base\n08: value too great for base\ndivision by zero\nafter\ndeclare -a a=([0]=1 [1]=2)\n #JUSTERR",
		},
		{
			"a=(1 2)\n((a[08] = 3)); echo same\nlet 'a[1/0] = 3' b=4; echo same\n((a[1/0])); echo same\necho ${a[1/0]}; echo same\necho after $b; declare -p a",
			"08: value too great for base\ndivision by zero\ndivision by zero\ndivision by zero\nafter\ndeclare -a a=([0]=1 [1]=2)\n #JUSTERR",
		},
		{
			"exec 2>/dev/null; a=(1 2)\na[08]=5; echo same\n((a[1/0] = 3)); echo same\necho after $?; declare -p a",
			"after 1\ndeclare -a a=([0]=1 [1]=2)\n #IGNORE declare -p quotes values differently",
		},
		{
			"exec 2>/dev/null; a=(1)\ndeclare a[1/0]=x c=2; echo same\necho ${c-unset}",
			"unset\n",
		},
		// Any error expanding a value leaves the variable unchanged.
		{
			`exec 2>/dev/null
x=old; x=new$((1/0))
unset y; y+=new$((1/0))
a=(o p); a[1]=new$((1/0))
declare -A m=([k]=old); m[k]=new$((1/0))
m[$((1/0))]=new
m[k$((1/0))]+=new
echo "$x ${y-unset} ${a[@]} ${m[k]} ${!m[@]}"`,
			"old unset o p old k\n",
		},
		// The error abandons the rest of the line, including the declaration
		// builtins' attributes and any other effect of the assignment.
		{
			`exec 2>/dev/null
x=old; y=old; x=new$((1/0)) y=new
i=0; x=$((1/0)) y=$((i++)) true
v=old; export v=new$((1/0))
unset u; export u=$((1/0))
w=old; declare -a w=(new $((1/0)))
z=old; declare -r z=new$((1/0))
z=2
echo "$x $y $z $i"; declare -p v w; declare -p u || echo unset`,
			"old old 2 0\ndeclare -- v=old\ndeclare -- w=old\nunset\n #IGNORE declare -p quotes values differently",
		},
		{
			`readonly r=1
out=$( (r=$((1/0))) 2>&1 ); [[ $out == *readonly* ]] && echo readonly error
out=$( (set -x; x=new$((1/0))) 2>&1 ); [[ $out == *+* ]] && echo traced
echo done`,
			"done\n",
		},
		// Any error expanding the elements of an array leaves it unchanged.
		{
			`exec 2>/dev/null
a=(old); a=(new $((1/0)) x)
b=(old); b=([0]=new [1]=$((1/0)))
c=(old); c+=(new $((1/0)))
declare -A m=([k]=old); m=([k]=new [j]=$((1/0)))
declare -A n=([k]=old); n=(k new j $((1/0)))
echo "${a[@]} ${b[@]} ${c[@]} ${m[@]} ${!m[@]} ${n[@]} ${!n[@]}"`,
			"old old old old k old k\n",
		},
		{
			`exec 2>/dev/null
declare -A m=([k]=old); m+=([k]=new [j]=$((1/0)))
unset a; a=(1 $((1/0)))
echo "${m[k]}"; declare -p a || echo unset`,
			"old\nunset\n #IGNORE bash keeps the elements assigned before the error in m, and declares a",
		},
		{
			"readonly i=0; trap 'echo err' ERR\ni=1\nfalse\necho after",
			"i: readonly variable\nerr\nafter\n",
		},
		{
			"set -e; readonly i=0\ni=1 || echo no\necho after",
			"i: readonly variable\nexit status 1",
		},
		{
			"((z=${q:?boom})); echo after",
			"q: boom\nexit status 1",
		},
		{
			"set -u; let x=$y+1; echo after",
			"y: unbound variable\nexit status 1",
		},
		{
			"q=1bad; for ((i=${!q}; i<1; i++)); do :; done; echo after",
			"1bad: invalid variable name\nexit status 1",
		},
		{
			"readonly i=0; declare i=2; echo st=$?",
			"declare: i: readonly variable\nst=1\n",
		},
	}},
	{"glob", []runTest{
		{"echo .", ".\n"},
		{"echo ..", "..\n"},
		{"echo ./.", "./.\n"},
		{
			">a.x >b.x >c.x; echo *.x; rm a.x b.x c.x",
			"a.x b.x c.x\n",
		},
		{
			`>a.x; echo '*.x' "*.x"; rm a.x`,
			"*.x *.x\n",
		},
		{
			`>a.x >b.y; echo *'.'x; rm a.x`,
			"a.x\n",
		},
		{
			`>a.x; echo *'.x' "a."* '*'.x; rm a.x`,
			"a.x a.x *.x\n",
		},
		{
			"echo *.x; echo foo *.y bar",
			"*.x\nfoo *.y bar\n",
		},
		{
			`>a.x >b.x >c.x; a=*.x; echo $a; echo "$a"`,
			"a.x b.x c.x\n*.x\n",
		},
		{
			`>a.x >b.x >c.x; a=(*.x); echo "${a[@]}"; echo ${a[1]}`,
			"a.x b.x c.x\nb.x\n",
		},
		{
			"mkdir a; >a/b.x; echo */*.x | sed 's@\\\\@/@g'; cd a; echo *.x",
			"a/b.x\nb.x\n",
		},
		{
			"mkdir -p a/b/c; echo a/* | sed 's@\\\\@/@g'",
			"a/b\n",
		},
		{
			">.hidden >a; echo *; echo .h*; rm .hidden a",
			"a\n.hidden\n",
		},
		{
			`mkdir d; >d/.hidden >d/a; set -- "$(echo d/*)" "$(echo d/.h*)"; echo ${#1} ${#2}; rm -r d`,
			"3 9\n",
		},
		{
			"mkdir -p a/b/c; echo a/** | sed 's@\\\\@/@g'",
			"a/b\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b/c; echo a/** | sed 's@\\\\@/@g'",
			"a/ a/b a/b/c\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b/c; echo **/c | sed 's@\\\\@/@g'",
			"a/b/c\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b; touch c; echo ** | sed 's@\\\\@/@g'",
			"a a/b c\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b; touch c; echo **/ | sed 's@\\\\@/@g'",
			"a/ a/b/\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b/c a/d; echo ** | sed 's@\\\\@/@g'",
			"a a/b a/b/c a/d\n",
		},
		{
			"shopt -s globstar; mkdir -p a/a/a/a/a/a/a/a/a/a/a/a/a/a/a/a/a/a/a/a; touch a/x; echo **/**/**/**/**/**/**/**/**/**/**/**/x **//**///**//**//**//**//**//**//**//**//**//x | sed 's@\\\\@/@g'; set -- a/a/a/a/**/**/; echo $#",
			"a/x a/x\n17\n",
		},
		{
			"shopt -s globstar; mkdir -p a.x a/b.x a/b/c.x; echo **.x ./**.x | sed 's@\\\\@/@g'",
			"a.x ./a.x\n",
		},
		{
			"shopt -s globstar; mkdir -p a/b; touch a/b/c; echo **/* | sed 's@\\\\@/@g'",
			"a a/b a/b/c\n",
		},
		{
			"shopt -s globstar; mkdir -p b; touch x2 a b/c d x1; echo **/* | sed 's@\\\\@/@g'",
			"a b b/c d x1 x2\n",
		},
		{
			"mkdir foo; touch foo/bar; echo */bar */bar/ | sed 's@\\\\@/@g'",
			"foo/bar */bar/\n",
		},
		{
			"shopt -s nullglob; touch existing-1; echo missing-* existing-*",
			"existing-1\n",
		},
		{
			// A bracket expression cannot span path elements.
			"shopt -s nullglob; x='/b]'; echo [a$x end",
			"[a/b] end\n",
		},
		{
			"touch ŀfoo; echo ŀ*",
			"ŀfoo\n",
		},
	}},
	{"extglob", []runTest{
		// Extended globbing via the extglob option.
		// Note how extglob affects Bash's own line-by-line parsing, so we set the option before a newline.
		{
			"shopt -s extglob\necho invalid-?([)",
			"invalid-?([)\n",
		},
		{
			"touch az a1z a12z a123z; echo a?([0-9])z",
			"extended globbing operator used without the \"extglob\" option set\n #IGNORE bash fails to parse it",
		},
		{
			"shopt -s extglob\ntouch az a1z a12z a123z; echo a?([0-9])z",
			"a1z az\n",
		},
		{
			"shopt -s extglob\ntouch az a1z a12z a123z; echo a*([0-9])z",
			"a123z a12z a1z az\n",
		},
		{
			"shopt -s extglob\ntouch az a1z a12z a123z; echo a+([0-9])z",
			"a123z a12z a1z\n",
		},
		{
			"shopt -s extglob\ntouch az a1z a12z a123z; echo a@([0-9])z",
			"a1z\n",
		},
		{
			"shopt -s extglob\ntouch a{1..9}0z; echo a+(0|[1-2]|8)z",
			"a10z a20z a80z\n",
		},
		{
			"shopt -s extglob\ntouch az a1z a12z a123z; echo a!([0-9])z",
			"a123z a12z az\n",
		},
		{
			"shopt -s extglob\ntouch a b c; echo @(a|b) +(c) !(a|b) @(x)",
			"a b c c @(x)\n",
		},
		{
			"shopt -s extglob\ntouch a b; x='@(a|b)'; echo $x; shopt -u extglob; echo $x",
			"a b\n@(a|b)\n",
		},
		{
			// Quoted characters which do not form an extended operator.
			"shopt -s extglob\ntouch '(x)a' '(x)b'; d='(x)'; echo \"$d\"@(a|b) \"$d\"+(a)\"|\"",
			"(x)a (x)b (x)+(a)|\n",
		},
		{
			"shopt -s extglob\ntouch .ab ab; echo !([x]) .!([x])",
			"ab .ab\n",
		},
		{
			"shopt -s extglob dotglob\ntouch .ab ab; echo !([x])",
			".ab ab\n",
		},
		{
			"shopt -s extglob nocaseglob\ntouch Ab Ac ad; echo a!([B])",
			"Ac ad\n",
		},
		// !(pattern) extglob negation in case and [[ ]] matching
		{
			"shopt -s extglob\ncase \"bar\" in !(foo)) echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\ncase \"foo\" in !(foo)) echo match;; esac",
			"",
		},
		{
			"shopt -s extglob\ncase \"\" in !(foo)) echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\ncase \"baz\" in !(foo|bar)) echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\ncase \"file.tar.gz\" in !(*.sig)) echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\ncase \"file.sig\" in !(*.sig)) echo match;; esac",
			"",
		},
		{
			"shopt -s extglob\ncase \"foo_xxx_baz\" in foo_!(bar)_baz) echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\ncase \"foo_bar_baz\" in foo_!(bar)_baz) echo match;; esac",
			"",
		},
		{
			"shopt -s extglob\ncase 'a*_x_b?' in 'a*_'!(y)'_b?') echo match;; esac",
			"match\n",
		},
		{
			"shopt -s extglob\n[[ \"bar\" == !(foo) ]] && echo match",
			"match\n",
		},
		{
			"shopt -s extglob\nfor c in a '@(a)'; do case $c in \"@(a)\") echo \"$c match\" ;; *) echo \"$c miss\" ;; esac; done",
			"a miss\n@(a) match\n",
		},
		{
			"shopt -s extglob\np='(a)'; for c in a '@(a)'; do [[ $c == \"@\"$p ]] && echo \"$c match\" || echo \"$c miss\"; done",
			"a miss\n@(a) match\n",
		},
		// Quotes and expansions inside extended patterns.
		{
			"shopt -s extglob\nx=a; for c in a b c; do case $c in @($x|b)) echo \"$c match\" ;; *) echo \"$c miss\" ;; esac; done",
			"a match\nb match\nc miss\n",
		},
		{
			"shopt -s extglob\nfor c in a '*' ')'; do case $c in @(\"*\"|\")\")) echo \"$c match\" ;; *) echo \"$c miss\" ;; esac; done",
			"a miss\n* match\n) match\n",
		},
		{
			"shopt -s extglob\nx='*'; for c in a '*'; do case $c in @(\"$x\")) echo \"$c match\" ;; *) echo \"$c miss\" ;; esac; done",
			"a miss\n* match\n",
		},
		{
			"shopt -s extglob\nx='a|b'; for c in b 'a|b'; do case $c in +($x)) echo \"$c match\" ;; *) echo \"$c miss\" ;; esac; done",
			"b match\na|b miss\n",
		},
		{
			"shopt -s extglob\ncase 'a)b' in @(a\\)b)) echo match ;; esac",
			"match\n",
		},
		{
			`x=a; for c in a '*'; do [[ $c == @($x|'*') ]] && echo "$c match"; [[ $c == @(*) ]] && echo "$c glob"; done`,
			"a match\na glob\n* match\n* glob\n",
		},
		{
			"shopt -s extglob\ntouch a b; x='a b'; printf '<%s>\\n' @($x)",
			"<@(a>\n<b)>\n",
		},
		{
			"x=a; echo @($x)",
			"extended globbing operator used without the \"extglob\" option set\n #IGNORE bash fails to parse it",
		},
		// Unsupported: multiple groups, glob prefix or suffix, or nesting.
		{
			"shopt -s extglob\ncase \"xabab\" in *a!(b)) echo match;; esac",
			"extglob !(...) is only supported with a fixed prefix and suffix\n #IGNORE glob prefix not supported",
		},
		{
			"shopt -s extglob\ncase \"baz\" in !(foo)!(bar)) echo match;; esac",
			"multiple extglob !(...) groups are not supported yet\n #IGNORE multiple extglob negation groups not supported",
		},
		{
			"shopt -s extglob\ncase \".bar\" in .*!(foo)) echo match;; esac",
			"extglob !(...) is only supported with a fixed prefix and suffix\n #IGNORE glob prefix not supported",
		},
		{
			"shopt -s extglob\ncase \".foo\" in .*!(foo)) echo match;; esac",
			"extglob !(...) is only supported with a fixed prefix and suffix\n #IGNORE glob prefix not supported",
		},
		{
			"shopt -s extglob\ncase \"bar\" in .*!(foo)) echo match;; esac",
			"extglob !(...) is only supported with a fixed prefix and suffix\n #IGNORE glob prefix not supported",
		},
		{
			"shopt -s extglob\n[[ b == @(!(a)) ]] && echo match",
			"extglob !(...) within another group is not supported\nexit status 1 #IGNORE nested extglob negation not supported",
		},
		{
			"shopt -s extglob\n[[ ab == @(a)!(x) ]] && echo match",
			"extglob !(...) is only supported with a fixed prefix and suffix\nexit status 1 #IGNORE glob prefix not supported",
		},
		{
			// An unclosed group in the suffix is literal text.
			"shopt -s extglob\np='x!(a)@('; [[ 'xb@(' == $p ]] && echo match",
			"match\n",
		},
		{
			"shopt -s extglob\ntouch '(a' 'x(a'; p='?(a'; echo $p; p='*(a'; echo $p; case '(a' in $p) echo match ;; *) echo miss ;; esac",
			"?(a\n*(a\nmiss\n",
		},
		// Unsupported: parameter expansions, and braces in a literal pattern list.
		{
			"shopt -s extglob\nx='  foo  '; x=${x##+([[:space:]])}; x=${x%%+([[:space:]])}; echo \"<$x>\"",
			"<  foo  >\n #IGNORE extended globs in parameter expansions not supported",
		},
		{
			"shopt -s extglob\nx=foo.tar.gz; echo ${x%.@(gz|bz2)} ${x%%.*(tar|gz|.)}",
			"foo.tar.gz foo.tar.gz\n #IGNORE extended globs in parameter expansions not supported",
		},
		{
			"shopt -s extglob\nx=aXbYc; echo ${x/@(X|Y)/-} ${x//@(X|Y)/-}",
			"aXbYc aXbYc\n #IGNORE extended globs in parameter expansions not supported",
		},
		{
			"shopt -s extglob\ntouch a.x b.y c.z; echo !(*.{x,y})",
			"a.x b.y c.z\n #IGNORE braces in a literal extended glob not expanded",
		},
		{
			// Extended pattern matching is always available outside of pathname expansions (globbing).
			"[[ a123z == a@([0-9])z ]]; echo $?; [[ a123z == a+([0-9])z ]]; echo $?",
			"1\n0\n",
		},
		{
			// An unclosed extended pattern group is literal text, like in Bash.
			"p='@(a'; case '@(a' in $p) echo lit;; esac; [[ a == $p ]]; echo $?",
			"lit\n1\n",
		},
		{
			`p='@(' q=')'; for i in {1..11}; do p=$p$p q=$q$q; done; [[ x == $p$q ]]; echo $?`,
			"1\n",
		},
		{
			`p='@(a|'; for i in {1..9}; do p=$p$p; done; case $p in $p) echo lit;; esac; [[ x == $p ]]; echo $?`,
			"lit\n1\n",
		},
		{
			`p='['; for i in {1..15}; do p=$p$p; done; case $p in $p) echo lit;; esac; [[ x == $p ]]; echo $?`,
			"lit\n1\n",
		},
		{
			`x=a p='*'; for i in {1..13}; do x=$x$x p=$p$p; done; y=${x##${p}b} z=${x//${p}b/c} u=${x^^$p}; echo ${#y} ${#z} ${#u}; [[ $x == ${p}b ]]; echo $?`,
			"8192 8192 8192\n1\n",
		},
		// A lone "[" is not a pattern, so nullglob does not remove it.
		{
			"shopt -s nullglob; [ -n butter ] && echo bubbles",
			"bubbles\n",
		},
		{
			"cat <<EOF\n{foo,bar}\nEOF",
			"{foo,bar}\n",
		},
		{
			"cat <<EOF\n*.go\nEOF",
			"*.go\n",
		},
		{
			"mkdir -p a/b a/c; echo ./a/* | sed 's@\\\\@/@g'",
			"./a/b ./a/c\n",
		},
		{
			"mkdir -p a/b a/c d; cd d; echo ../a/* | sed 's@\\\\@/@g'",
			"../a/b ../a/c\n",
		},
		{
			"mkdir x-d1 x-d2; >x-f; echo x-*/ | sed 's@\\\\@/@g'",
			"x-d1/ x-d2/\n",
		},
		{
			"mkdir x-d1 x-d2; >x-f; echo ././x-*/// | sed 's@\\\\@/@g'",
			"././x-d1/ ././x-d2/\n",
		},
		{
			"mkdir -p x-d1/a x-d2/b; >x-f; echo x-*/* | sed 's@\\\\@/@g'",
			"x-d1/a x-d2/b\n",
		},
		{
			"mkdir -p foo/bar; ln -s foo sym; echo sy*/; echo sym/b*",
			"sym/\nsym/bar\n",
		},
		{
			">foo; ln -s foo sym; echo sy*; echo sy*/",
			"sym\nsy*/\n",
		},
		{
			"mkdir x-d; >x-f; test -d $PWD/x-*/",
			"",
		},
		{
			"mkdir dir; >dir/x-f; ln -s dir sym; cd sym; test -f $PWD/x-*",
			"",
		},
	}},
	{"braces", []runTest{
		// brace expansion; there are also some tests in the expand package
		{"echo a}b", "a}b\n"},
		{"echo {a,b{c,d}", "{a,bc {a,bd\n"},
		{"echo a{b}", "a{b}\n"},
		{"echo a{à,世界}", "aà a世界\n"},
		{"echo a{b,c}d{e,f}g", "abdeg abdfg acdeg acdfg\n"},
		{"echo a{b{x,y},c}d", "abxd abyd acd\n"},
		{"echo {foo},1} {a},b} {{a}},b} {a..},b}", "foo} 1 a} b {a}} b a..} b\n"},
		{"echo x{a},b} {x{a},b} x{},a} {},a}", "xa} xb x{a} b x} xa {},a}\n"},
		{`x=v; echo {$x},a} {"}",a}`, "v} a } a\n"},
		{"echo a{1..", "a{1..\n"},
		{
			"echo {00..2}; echo {01..10}; echo {1..10..-2}; echo {10..1..2}; echo {-03..3}",
			"00 01 02\n01 02 03 04 05 06 07 08 09 10\n1 3 5 7 9\n10 8 6 4 2\n-03 -02 -01 000 001 002 003\n",
		},
		{"echo a{1..2}b{4..5}c", "a1b4c a1b5c a2b4c a2b5c\n"},
		{"echo a{c..f}", "ac ad ae af\n"},
		{"echo a{4..1..1}", "a4 a3 a2 a1\n"},
		{"echo {1..2{a,b}} {x..2{a,b}} {a.{x,y}..b}", "{1..2{a,b}} {x..2a} {x..2b} {a.{x,y}..b}\n"},
		{"b=c; echo ${b}a{4..1..1}", "ca4 ca3 ca2 ca1\n"},
		{"b=c; echo a{1,2}$b", "a1c a2c\n"},
		{"echo a{1,2}'bc'", "a1bc a2bc\n"},
		{`echo a\{1,2}b`, "a{1,2}b\n"},
		{`echo a{1,2\`, "a{1,2\\\n"},
		{`echo a{1,2\}b`, "a{1,2}b\n"},
		{`echo a{1\,2,3}b`, "a1,2b a3b\n"},
		{`echo a{1\}2,3}b`, "a1}2b a3b\n"},
		{`echo a{1\..2}b`, "a{1..2}b\n"},
		{`echo \{\{iriname\}\}`, "{{iriname}}\n"},
		{
			"a=({1..100000}); echo ${#a[@]} ${a[-1]}",
			"100000 100000\n",
		},
		{
			"echo {9223372036854775806..9223372036854775807} {-9223372036854775807..-9223372036854775808} {1..10..9223372036854775807} {a..z..9223372036854775807}",
			"9223372036854775806 9223372036854775807 -9223372036854775807 -9223372036854775808 1 a\n",
		},
		{
			`o={ c=,c}; for i in {1..10}; do o=$o$o c=$c$c; done; eval "set -- $o{a,b}$c"; echo $#`,
			"1026\n",
		},
		{
			`o={ c=,c}; for i in {1..14}; do o=$o$o c=$c$c; done; eval ": $o{a,b}$c"`,
			"brace expansion is deeper than 10000 levels\n #SKIP bash has no limit, so it may run out of memory or time",
		},
		{
			`b={a,b}; for i in {1..14}; do b=$b$b; done; eval ": $b"`,
			"brace expansion is deeper than 10000 levels\n #SKIP bash has no limit, so it may run out of memory or time",
		},

		// brace expansion in declarations
		{"declare {A,B}_VAR=1; echo $A_VAR $B_VAR", "1 1\n"},
		{"declare {x,y}=val; echo $x $y", "val val\n"},
		{"declare -x RUN_{VERY_,}EXPENSIVE_TESTS=yes; echo $RUN_EXPENSIVE_TESTS", "yes\n"},
		{"declare {A,B}_VAR; A_VAR=1; B_VAR=2; echo $A_VAR $B_VAR", "1 2\n"},
		{"declare {foo=x,bar=y}; echo $foo $bar", "x y\n"},
		{`declare foo{bar=baz`, "declare: `foo{bar=baz': not a valid identifier\nexit status 1"},
		{"{a,b}=value", "\"a=value\": executable file not found in $PATH\nexit status 127 #JUSTERR"},
	}},
	{"tilde", []runTest{
		{
			"[[ '~/foo' == ~/foo ]] || [[ ~/foo == '~/foo' ]]",
			"exit status 1",
		},
		{
			"case '~/foo' in ~/foo) echo match ;; esac",
			"",
		},
		{
			"a=~/foo; [[ $a == '~/foo' ]]",
			"exit status 1",
		},
		{
			`a=$(echo "~/foo"); [[ $a == '~/foo' ]]`,
			"",
		},
		{
			`HOME=/foo; rel=/bar; echo ~/bar ~/'bar' ~/"bar" ~/$rel ~/"$rel"`,
			"/foo/bar /foo/bar /foo/bar /foo//bar /foo//bar\n",
		},
		{
			`HOME=/foo; rel=/bar; echo ~'/bar' ~"/bar" ~$rel ~"/$rel"`,
			"~/bar ~/bar ~/bar ~//bar\n",
		},
		{
			`HOME=/foo; echo ~ ~/ ~/'' ~'' ~""`,
			"/foo /foo/ /foo/ ~ ~\n",
		},
		{
			`HOME=/foo; x=a:~/b y=~:~ z=~/a:~:b; echo "$x $y $z"`,
			"a:/foo/b /foo:/foo /foo/a:/foo:b\n",
		},
		{
			`HOME=/foo; x=a\:~ y=a':'~ z="a:"~/b w=a:~'/b' v=a:~"b"; echo "$x $y $z $w $v"`,
			"a:~ a:~ a:~/b a:~/b a:~b\n",
		},
		{
			`HOME=/foo; x=a; x+=:~; declare y=a:~; export z=a:~; f() { local w=a:~; echo "$x $y $z $w"; }; f`,
			"a:/foo a:/foo a:/foo a:/foo\n",
		},
		{
			`HOME=/foo; a=(a:~ [3]=b:~); declare -A m=([k]=c:~); echo "${a[@]} ${m[k]}"`,
			"a:~ b:/foo c:/foo\n",
		},
		{
			`HOME=/foo; echo a:~ ${u:-a:~}; [[ a:~ == a:/foo ]] || echo no`,
			"a:~ a:~\nno\n",
		},
	}},
	{"time", []runTest{
		// time - real would be slow and flaky; see TestElapsedString
		{"{ time; } |& wc | tr -s ' '", " 4 6 42\n"},
		{"{ time echo -n; } |& wc | tr -s ' '", " 4 6 42\n"},
		{"{ time -p; } |& wc | tr -s ' '", " 3 6 29\n"},
		{"{ time -p echo -n; } |& wc | tr -s ' '", " 3 6 29\n"},
		{"{ time ! true; } >/dev/null 2>&1; echo $?", "1\n"},
		{"{ time -p ! false | true; } >/dev/null 2>&1; echo $?", "1\n"},
		{"{ time --; } |& wc | tr -s ' '", " 3 6 29\n"},
		{"{ time -- echo -n; } |& wc | tr -s ' '", " 3 6 29\n"},
		{"{ time -p -- false; } >/dev/null 2>&1; echo $?", "1\n"},
		{"{ time -- ! false; } >/dev/null 2>&1; echo $?", "0\n"},
		{"{ time !; } >/dev/null 2>&1; echo $?", "1\n"},
		{"{ ! time !; } >/dev/null 2>&1; echo $?", "0\n"},
	}},
	{"read", []runTest{
		{
			"read </dev/null",
			"exit status 1",
		},
		{
			"read 1</dev/null",
			"exit status 1",
		},
		{
			"read -X",
			"read: invalid option \"-X\"\nexit status 2 #JUSTERR",
		},
		{
			"read -rX",
			"read: invalid option \"-X\"\nexit status 2 #JUSTERR",
		},
		{
			"read 0ab",
			"read: `0ab': not a valid identifier\nexit status 1",
		},
		// An invalid identifier exits with status 1, unlike an invalid option.
		{"read - <<< x 2>/dev/null; echo $?", "1\n"},
		{"mapfile - <<< x 2>/dev/null; echo $?", "1\n"},
		{"getopts a - 2>/dev/null; echo $?", "1\n"},
		{"readarray 1a <<< x", "readarray: `1a': not a valid identifier\nexit status 1"},
		{
			"read <<< foo; echo $REPLY",
			"foo\n",
		},
		{
			"read <<<'  a  b  c  '; echo \"$REPLY\"",
			"  a  b  c  \n",
		},
		{
			"read <<< 'y\nn\n'; echo $REPLY",
			"y\n",
		},
		{
			"read a_0 <<< foo; echo $a_0",
			"foo\n",
		},
		{
			"read a b <<< 'foo  bar  baz  '; echo \"$a\"; echo \"$b\"",
			"foo\nbar  baz\n",
		},
		{
			"while read a; do echo $a; done <<< 'a\nb\nc'",
			"a\nb\nc\n",
		},
		{
			"while read a b; do echo -e \"$a\n$b\"; done <<< '1 2\n3'",
			"1\n2\n3\n\n",
		},
		{
			`read a <<< '\\'; echo "$a"`,
			"\\\n",
		},
		{
			`read a <<< '\a\b\c'; echo "$a"`,
			"abc\n",
		},
		{
			"read -r a b <<< '1\\\t2'; echo $a; echo $b;",
			"1\\\n2\n",
		},
		// Every command of a pipeline runs in a subshell, unless lastpipe is set.
		{"n=0; printf 'a\\nb\\n' | while read l; do n=$((n+1)); done; echo $n", "0\n"},
		{"n=0; shopt -s lastpipe; printf 'a\\nb\\n' | while read l; do n=$((n+1)); done; echo $n", "2\n"},
		{"echo | exit 3; echo after $?", "after 3\n"},
		{"shopt -s lastpipe; echo | exit 3; echo after", "exit status 3"},
		{"echo foo | read; echo \"[$REPLY]\"; shopt -s lastpipe; echo foo | read; echo \"[$REPLY]\"", "[]\n[foo]\n"},
		// Functions and aliases changed by a subshell do not affect its parent.
		{"fn() { echo a; }; (fn() { echo b; }; fn); fn; echo | { fn() { echo c; }; fn; }; fn; x=$(unset -f fn; type fn >/dev/null 2>&1 || echo d); echo $x; fn", "b\na\nc\na\nd\na\n"},
		{"shopt -s expand_aliases; alias g='echo a'\n(alias g='echo b'; unalias g; alias h='echo c')\ng; alias", "a\nalias g='echo a'\n"},
		{"f() { echo | x=1; echo \"[$x]\"; }; f; echo \"[$x]\"", "[]\n[]\n"},
		{"f() { echo | return 3; echo after; }; f; echo st=$?", "after\nst=0\n"},
		// A simple command keeps the enclosing loop, ending only its subshell.
		{`for i in 1 2; do true | break; break | cat; true | true | continue; echo $i; done`, "1\n2\n"},
		// Background jobs started by the last command are not the shell's.
		{`true & p=$!; echo | { false & }; [ "$p" = "$!" ] && echo same; wait $!; echo st=$?`, "same\nst=0\n"},
		{"f() { (return 3); echo after; }; f; echo st=$?", "after\nst=0\n"},
		{"f() { local x=1; (local x; echo \"[$x]\"); }; f", "[1]\n"},
		{"set -o pipefail; echo | false; echo $?; false | echo; echo $?", "1\n\n1\n"},
		{
			"echo line\\\ncontinuation | while read a; do echo $a; done",
			"linecontinuation\n",
		},
		{
			"read x <<< $'foo\\\\\nbar'; echo \"$x\"",
			"foobar\n",
		},
		{
			"read x <<< $'a\\\\\nb\\\\\nc'; echo \"$x\"",
			"abc\n",
		},
		{
			"read -r x <<< $'foo\\\\\nbar'; echo \"$x\"",
			"foo\\\n",
		},
		{
			"while read a; do echo $a; GOSH_CMD=print_ok $GOSH_PROG; done <<< 'a\nb\nc'",
			"a\nexec ok\nb\nexec ok\nc\nexec ok\n",
		},
		{
			"while read a; do echo $a; GOSH_CMD=print_ok $GOSH_PROG; done <<EOF\na\nb\nc\nEOF",
			"a\nexec ok\nb\nexec ok\nc\nexec ok\n",
		},
		{
			"echo file1 >f; echo file2 >>f; while read a; do echo $a; done <f",
			"file1\nfile2\n",
		},
		{
			"while read a; do echo $a; GOSH_CMD=print_fail $GOSH_PROG; done <<< 'a\nb\nc'",
			"a\nexec fail\nb\nexec fail\nc\nexec fail\nexit status 1",
		},
		{
			`read -r a <<< '\\'; echo "$a"`,
			"\\\\\n",
		},
		{
			"read -r a <<< '\\a\\b\\c'; echo $a",
			"\\a\\b\\c\n",
		},
		{
			"IFS=: read a b c <<< '1:2:3'; echo $a; echo $b; echo $c",
			"1\n2\n3\n",
		},
		{
			"IFS=: read a b c <<< '1\\:2:3'; echo \"$a\"; echo $b; echo $c",
			"1:2\n3\n\n",
		},
		{
			`read x <<< '  a  b  '; echo "[$x]"`,
			"[a  b]\n",
		},
		{
			`IFS=' :' read x <<< ' :a b: '; echo "[$x]"`,
			"[:a b:]\n",
		},
		{
			`IFS=: read x <<< ':a:b:'; echo "[$x]"`,
			"[:a:b:]\n",
		},
		// A non-whitespace IFS character delimits empty fields, and the last
		// name takes the rest of the line unless it holds a single word.
		{`IFS=: read a b c <<< 'x::y'; echo "[$a][$b][$c]"`, "[x][][y]\n"},
		{`IFS=: read a b <<< 'x:y:z:'; echo "[$a][$b]"`, "[x][y:z:]\n"},
		{`IFS=: read a b <<< 'x:y:'; echo "[$a][$b]"; IFS=: read a b <<< 'x:y::'; echo "[$a][$b]"`, "[x][y]\n[x][y::]\n"},
		{`IFS=: read a b <<< 'x::'; echo "[$a][$b]"; IFS=: read a b <<< ':x'; echo "[$a][$b]"`, "[x][]\n[][x]\n"},
		{`IFS=: read a b c <<< 'x:y::'; echo "[$a][$b][$c]"; IFS=: read a <<< 'x::'; echo "[$a]"`, "[x][y][]\n[x::]\n"},
		{`IFS=, read -a arr <<< 'a,,b,'; echo ${#arr[@]}; IFS=: read -a arr <<< 'a::b::'; echo ${#arr[@]}`, "3\n4\n"},
		{`IFS=' :' read a b c <<< ' a : b : c '; echo "[$a][$b][$c]"`, "[a][b][c]\n"},
		{`IFS=': ' read a b <<< 'x :: y'; echo "[$a][$b]"; IFS=': ' read a b <<< 'x : y : '; echo "[$a][$b]"`, "[x][: y]\n[x][y]\n"},
		{`IFS=': ' read -a arr <<< '  x : : y  '; echo ${#arr[@]} "${arr[@]}"`, "3 x  y\n"},
		{`IFS=: read a b <<< 'x\:y:z'; echo "[$a][$b]"; IFS=: read -r a b <<< 'x\:y:z'; echo "[$a][$b]"`, "[x:y][z]\n[x\\][y:z]\n"},
		{`IFS=$'\v' read -r a b c <<< $'\vx\v\vy'; echo "[$a][$b][$c]"`, "[x][y][]\n"},
		{
			`read <<< '  a \b  '; echo "[$REPLY]"; read -r <<< ' a\b '; echo "[$REPLY]"`,
			"[  a b  ]\n[ a\\b ]\n",
		},
		{
			"read -p",
			"read: -p: option requires an argument\nexit status 2 #JUSTERR",
		},
		{
			"read -X -p",
			"read: invalid option \"-X\"\nexit status 2 #JUSTERR",
		},
		{
			"read -p 'Display me as a prompt. Continue? (y/n) ' choice <<< 'y'; echo $choice",
			"Display me as a prompt. Continue? (y/n) y\n #IGNORE bash requires a terminal",
		},
		{
			"read -r -p 'Prompt and raw flag together: ' a <<< '\\a\\b\\c'; echo $a",
			"Prompt and raw flag together: \\a\\b\\c\n #IGNORE bash requires a terminal",
		},

		// read -s
		{
			"read -r -s x <<< hi; echo \"[$x]\"",
			"[hi]\n",
		},
		{
			"printf 'a b\\n' | { read -s -r a b; echo \"[$a][$b]\"; }",
			"[a][b]\n",
		},

		// read -a
		{
			`echo "1 2 3" | { read -a arr; echo "${arr[0]} ${arr[1]} ${arr[2]}"; }`,
			"1 2 3\n",
		},
		{
			`echo "a b c" | { read -a arr; echo "${#arr[@]}"; }`,
			"3\n",
		},
		{
			`echo "" | { read -a arr; echo "${#arr[@]}"; }`,
			"0\n",
		},
		{
			`echo 'a\tb' | { read -ra arr; echo "${#arr[@]} ${arr[0]}"; }`,
			"1 a\\tb\n",
		},
		{
			`a=a; echo | (read a; echo -n "$a")`,
			"",
		},
		{
			`a=b; read a < /dev/null; echo -n "$a"`,
			"",
		},
		{
			"a=c; echo x | (read a; echo -n $a)",
			"x",
		},
		{
			"a=d; echo -n y | (read a; echo -n $a)",
			"y",
		},

		// read -d
		{`read -d : x <<< 'a:b'; echo "[$x]"; read -d :: x <<< 'c:d'; echo "[$x]"`, "[a]\n[c]\n"},
		{`printf 'a:b' | { read -d: x; read -rd: y; echo "[$x][$y]"; }`, "[a][b]\n"},
		{`printf 'a\0b' | { read -d '' x; echo "$? [$x]"; read -d '' y; echo "$? [$y]"; }`, "0 [a]\n1 [b]\n"},
		{`printf 'a,b\0c,d\0' | while IFS=, read -rd '' x y; do echo "[$x][$y]"; done`, "[a][b]\n[c][d]\n"},
		{`printf 'a\nb:c' | { read -d : x; read y; echo "[$x][$y]"; }`, "[a\nb][c]\n"},
		{`printf 'a\nb:c' | { read -d : x y; echo "[$x][$y]"; }`, "[a][b]\n"},
		{`printf 'a:b\n' | { read -d ''; echo "$? [$REPLY]"; }`, "1 [a:b\n]\n"},
		{`read -d : x <<< 'abc'; echo "$? [$x]"`, "1 [abc]\n"},
		// A backslash escapes the delimiter, and still continues a line.
		{`read -d : x <<< 'a\:b:c'; echo "[$x]"; read -rd : x <<< 'a\:b:c'; echo "[$x]"`, "[a:b]\n[a\\]\n"},
		{`printf 'a\\\nb:c' | { read -d : x; echo "[$x]"; }`, "[ab]\n"},
		{`printf 'a\\b:c' | { read -d '\' x; echo "[$x]"; read -rd '\' x; echo "[$x]"; }`, "[ab:c]\n[]\n"},
		{"read -d", "read: -d: option requires an argument\nexit status 2 #JUSTERR"},

		// read -n and -N
		{`read -n 3 x <<< abcdef; echo "[$x]"; read -n3 x <<< abcdef; echo "[$x]"; read -rn1 x <<< abc; echo "[$x]"`, "[abc]\n[abc]\n[a]\n"},
		{`printf 'abcd' | { read -n 2 x; read y; echo "[$x][$y]"; }`, "[ab][cd]\n"},
		{`printf 'ab\ncd' | { read -n 5 x; read y; echo "[$x][$y]"; }`, "[ab][cd]\n"},
		{`printf 'ab:cd' | { read -n 5 -d : x; read y; echo "[$x][$y]"; }`, "[ab][cd]\n"},
		{`read -n 3 x <<< ab; echo "$? [$x]"; printf ab | { read -n 3 x; echo "$? [$x]"; }`, "0 [ab]\n1 [ab]\n"},
		{`printf ' a b ' | { read -n 5 x y; echo "[$x][$y]"; }`, "[a][b]\n"},
		{`printf 'a b c d' | { read -n 7 -a arr; echo "${#arr[@]} [${arr[0]}]"; }`, "4 [a]\n"},
		{`printf 'x y\n' | { while read -n1 c; do printf '<%s>' "$c"; done; echo; }`, "<x><><y><>\n"},
		{`x=foo; printf 'abc' | { read -n 0 x; echo "$? [$x]"; read -N 0 x; read y; echo "[$x][$y]"; }`, "0 []\n[][abc]\n"},
		{`printf 'a\nbcd' | { read -N 3 x; read y; echo "[$x][$y]"; }`, "[a\nb][cd]\n"},
		{`printf 'ab:cd' | { read -N 5 -d : x; read -d : -N 1 y; echo "$? [$x][$y]"; }`, "0 [ab][c]\n #IGNORE bash ignores -d after -N"},
		{`printf 'ab' | { read -N 3 x; echo "$? [$x]"; }`, "1 [ab]\n"},
		{`printf 'x y\nz' | { while read -rN1 c; do printf '<%s>' "$c"; done; echo; }`, "<x>< ><y><\n><z>\n"},
		// The last of -n and -N sets the count, and -N ignores the delimiter.
		{`printf 'abcd' | { read -n 1 -N 3 x; echo "[$x]"; }; printf 'a\nbcd' | { read -N 1 -n 3 x; echo "[$x]"; }`, "[abc]\n[a\nb]\n"},
		// -N does not split fields.
		{`printf ' a b c d' | { read -N 6 x y; echo "[$x][$y]"; }`, "[ a b c][]\n"},
		{`printf ' a b ' | { read -N 5 -a arr; echo "${#arr[@]} [${arr[0]}]"; }; printf '' | { read -N 1 -a arr; echo "${#arr[@]}"; }`, "1 [ a b ]\n1\n #IGNORE bash assigns no elements for empty input"},
		// Backslash escapes and line continuations do not count as characters.
		{`printf '\\abc' | { read -n 2 x; read y; echo "[$x][$y]"; }`, "[ab][c]\n"},
		{`printf '\\abc' | { read -rN 2 x; read y; echo "[$x][$y]"; }`, "[\\a][bc]\n"},
		{`printf 'ab\\\\cd' | { read -n 3 x; read y; echo "[$x][$y]"; }`, "[ab\\][cd]\n"},
		{`printf 'a\\\nbc' | { read -N 2 x; read y; echo "[$x][$y]"; }`, "[ab][c]\n"},
		{`printf ' a\\ b ' | { read -N 7 x; echo "[$x]"; }`, "[ a b ]\n"},
		// Characters are counted rather than bytes.
		{`printf 'héllo' | { read -n 2 x; read y; echo "[$x][$y]"; }`, "[hé][llo]\n"},
		{`read -n +3 x <<< abcdef; echo "[$x]"; read -n 03 x <<< abcdef; echo "[$x]"`, "[abc]\n[abc]\n"},
		{`read -n ' 3' x <<< abcdef; echo "$? [$x]"`, "read: invalid number \" 3\"\n1 []\n #IGNORE bash trims whitespace"},
		{"read -n", "read: -n: option requires an argument\nexit status 2 #JUSTERR"},
		{"read -n x", "read: invalid number \"x\"\nexit status 1 #JUSTERR"},
		{"read -N -1", "read: invalid number \"-1\"\nexit status 1 #JUSTERR"},
		{"read -n ''", "read: invalid number \"\"\nexit status 1 #JUSTERR"},
	}},
	{"getopts", []runTest{
		{
			"getopts",
			"getopts: usage: getopts optstring name [arg ...]\nexit status 2",
		},
		{
			"getopts a a:b",
			"getopts: `a:b': not a valid identifier\nexit status 1",
		},
		{
			"getopts abc opt -a; echo $opt; $optarg",
			"a\n",
		},
		{
			"getopts abc opt -z",
			"getopts: illegal option -- \"z\"\n #JUSTERR",
		},
		{
			"getopts a: opt -a",
			"getopts: option requires an argument -- \"a\"\n #JUSTERR",
		},
		{
			"getopts :abc opt -z; echo $opt; echo $OPTARG",
			"?\nz\n",
		},
		{
			"getopts :a: opt -a; echo $opt; echo $OPTARG",
			":\na\n",
		},
		{
			"getopts abc opt foo -a; echo $opt; echo $OPTIND",
			"?\n1\n",
		},
		{
			"getopts abc opt -a foo; echo $opt; echo $OPTIND",
			"a\n2\n",
		},
		{
			"OPTIND=3; getopts abc opt -a -b -c; echo $opt;",
			"c\n",
		},
		{
			"OPTIND=100; getopts abc opt -a -b -c; echo $opt;",
			"?\n",
		},
		{
			"OPTIND=foo; getopts abc opt -a -b -c; echo $opt;",
			"a\n",
		},
		{
			"while getopts ab:c opt -c -b arg -a foo; do echo $opt $OPTARG $OPTIND; done",
			"c 2\nb arg 4\na 5\n",
		},
		{
			"while getopts abc opt -ba -c foo; do echo $opt $OPTARG $OPTIND; done",
			"b 1\na 2\nc 3\n",
		},
		{
			"while getopts ab: opt -a -bval -a; do echo $opt $OPTARG $OPTIND; done",
			"a 2\nb val 3\na 4\n",
		},
		{
			"while getopts b: opt -bval foo; do echo $opt $OPTARG $OPTIND; done",
			"b val 2\n",
		},
		{
			"while getopts ab: opt -ab val; do echo $opt $OPTARG $OPTIND; done",
			"a 1\nb val 3\n",
		},
		{
			"a() { while getopts abc: opt; do echo $opt $OPTARG; done }; a -a -b -c arg",
			"a\nb\nc arg\n",
		},
		{
			"set -- -abc; getopts abc opt; set -- -a; getopts abc opt; echo $opt $OPTIND",
			"a 2\n",
		},
	}},
	{"mapfile", []runTest{
		{
			"mapfile <<EOF\na\nb\nc\nEOF\n" + `for x in "${MAPFILE[@]}"; do echo "$x"; done`,
			"a\n\nb\n\nc\n\n",
		},
		{
			"mapfile -t <<EOF\na\nb\nc\nEOF\n" + `for x in "${MAPFILE[@]}"; do echo "$x"; done`,
			"a\nb\nc\n",
		},
		{
			"mapfile -t -d b <<EOF\nabc\nEOF\n" + `for x in "${MAPFILE[@]}"; do echo "$x"; done`,
			"a\nc\n\n",
		},
		{
			`mapfile -td, <<<'a,b'; printf '<%s>' "${MAPFILE[@]}"`,
			"<a><b\n>",
		},
		{
			`s=x; for i in {1..17}; do s=$s$s; done; mapfile -t a <<<$s; echo ${#a[0]}`,
			"131072\n",
		},
		{
			"mapfile -t butter <<EOF\na\nb\nc\nEOF\n" + `for x in "${butter[@]}"; do echo "$x"; done`,
			"a\nb\nc\n",
		},
	}},
}

// runTestsLimits hit the limits on the size of expansions, which bash does
// not have. Allocating up to a million fields or 16MiB is slow, so they are
// skipped in short mode, and [TestRunnerRunConfirm] does not run them.
var runTestsLimits = runTestGroup{"limits", []runTest{
	// memory limits: strings, arrays, and command substitutions growing without bound
	{
		"s=x; for i in {1..25}; do s=$s$s; done; echo ${#s}",
		"expansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		"s=x; for i in {1..24}; do s=$s$s; done; t=${s:0:256}; t=${t//x/$s}",
		"expansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..20}; do s=$s$s; done; : {1..15}"$s"; echo ok; : {1..17}"$s"; echo unreachable`,
		"ok\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..10}; do s="$s $s"; done; a=({1..1024}); (: {1..1025}$s); : {1..1025}"${a[@]}"`,
		"expansion would exceed 1048576 fields\nexpansion would exceed 1048576 fields\nexit status 1",
	},
	{
		`a=({1..1024}); w=; for i in {1..1024}; do w+='${a[@]}'; done; f() { echo $#; }; eval "f \"$w\"; f \"$w\${a[@]}\""`,
		"1047553\nexpansion would exceed 1048576 fields\nexit status 1",
	},
	{
		`s=x; for i in {1..19}; do s="$s $s"; done; a=($s); a+=($s); echo ${#a[@]}; a+=(x); echo unreachable`,
		"1048576\na: value would exceed 1048576 elements\nexit status 1",
	},
	{
		"a=({1..600000} {1..600000} $(echo unreachable >&2))",
		"a: value would exceed 1048576 elements\nexit status 1",
	},
	{
		`f() { echo $#; }; f ""{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}; f ""{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,} ""{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}{,}; echo unreachable`,
		"524288\nexpansion would exceed 1048576 fields\nexit status 1",
	},
	{
		`s=x; for i in {1..22}; do s=$s$s; done; a=("$s" "$s" "$s" "$s" "$s"); echo ${#a[@]}
f() { echo $#; }; f "${a[@]:2}"; f "${a[@]}"; echo unreachable`,
		"5\n3\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..20}; do s=$s$s; done; for i in {1..20}; do a+=("$s"); done
(b="${a[*]}"); b=("${a[@]/x/y}")`,
		"expansion would exceed 16777216 bytes\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..20}; do s=$s$s; done; for i in {1..20}; do a+=("$s"); done
(: "${a[@]@U}"); (: "${a[@]^}"); : ${a[*],}`,
		"expansion would exceed 16777216 bytes\nexpansion would exceed 16777216 bytes\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=y; for i in {1..22}; do s=$s$s; done; for i in {1..5}; do a+=("x$s"); done
echo ${a[@]+set} ${a[*]:+set}; [[ ${a[@]:+y} == y ]] && echo y; x=${a[@]:0:1}; echo ${#x}; x=${a[@]?}; b=${a[@]:-x}`,
		"set set\ny\n4194305\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..23}; do s=$s$s; done; for i in 1 2 3; do echo $s; done >f
(x=$(<f)); x=$(echo $s; echo $s; echo $s)`,
		"expansion would exceed 16777216 bytes\nexpansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		"s=x; for i in {1..20}; do s=$s$s; done; x=$( (while :; do echo $s; done) & : $(while :; do : | :; done))",
		"expansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..22}; do s=$s$s; done; t=$s$s$s; t+=$s; echo ${#t}; (a[1]=$t; a[1]+=x); t+=x; echo unreachable`,
		"16777216\na: value would exceed 16777216 bytes\nt: value would exceed 16777216 bytes\nexit status 1",
	},
	{"printf %12000000d 1", "printf: expansion would exceed 16777216 bytes\nexit status 1"},
	{"printf %.12000000f 1", "printf: expansion would exceed 16777216 bytes\nexit status 1"},
	{
		`(printf %99999999999s x); f=%999999s; for i in {1..10}; do f=$f$f; done; printf "$f"; echo unreachable`,
		"printf: expansion would exceed 16777216 bytes\nprintf: expansion would exceed 16777216 bytes\nexit status 1",
	},
	{
		`s=x; for i in {1..15}; do s=$s$s; done; for i in {1..600}; do echo $s; done >f; mapfile a <f; echo unreachable`,
		"mapfile: input would exceed 16777216 bytes\nexit status 1",
	},
	{
		`touch x{1..1024}; s="x*"; for i in {1..10}; do s="$s $s"; done; f() { echo $#; }; set -f; f $s; set +f; f $s; echo unreachable`,
		"1024\nexpansion would exceed 1048576 fields\nexit status 1",
	},
	// Patterns are compiled into regular expressions, taking far more memory.
	{
		`s=x; for i in {1..17}; do s=$s$s; done; x=$(echo $s*); echo ${#x}
(: ${s//"$s"/y}); ([[ $s =~ "$s" ]]); [[ x == $s* ]]; echo unreachable`,
		"131073\npattern would exceed 65536 bytes\npattern would exceed 65536 bytes\npattern would exceed 65536 bytes\nexit status 1",
	},
	// Bash limits sequence bounds to a C long, so 32-bit bash leaves this literal.
	{
		"echo a{0..9999999999}b",
		"expansion would exceed 1048576 fields\nexit status 1",
	},
}}

var runTestsUnix = []runTest{
	{"shopt -s expand_aliases; HOME=$PWD; alias a='~/x'\necho 'echo x' >x; chmod +x x; a y", "x\n"},
	// Windows uses backslashes as path separators.
	{
		"mkdir d; touch d/a d/.a; echo d/?a d/[.]a */.a",
		"d/?a d/[.]a d/.a\n",
	},
	{"shopt -s extglob\ntouch .a; echo @(\\.)a", ".a\n"},
	// Windows does not allow "|" in file names.
	{
		"shopt -s extglob\ntouch a b 'a|b'; x=a; echo @($x|\"b\") @(\"a|b\"|c) x@(\"$x\")",
		"a b a|b x@(a)\n",
	},
	{
		// Read errors in $(<file), such as for a directory, are ignored.
		`mkdir d; { echo "a$(<d)b"; x=$(<d); echo $?; } 2>err; readarray -t l <err; echo ${#l[@]}`,
		"ab\n0\n0\n",
	},
	// Redirections create files with 0666 masked by the shell's umask.
	{"umask 077; echo x >f; ls -l f | cut -c1-10", "-rw-------\n"},
	{"umask 027; echo x >>f; ls -l f | cut -c1-10", "-rw-r-----\n"},
	{
		// A background job may outlive its command substitution,
		// where its output is discarded.
		`x=$( { until [[ -e go ]]; do :; done; echo late | cat; echo "st $?" >st; touch done; } & echo hi )
touch go; until [[ -e done ]]; do :; done; cat st; echo "$x"`,
		"st 0\nhi\n #SKIP bash waits for the job, which never ends",
	},
	{
		// Like Bash, globstar does not walk symbolic links, which may form loops.
		"shopt -s globstar; mkdir -p d/e; touch d/e/f; ln -s d l; ln -s . x; ln -s . y; echo **; echo **/; echo **//; echo **/f; echo */**/f",
		"d d/e d/e/f l x y\nd/ d/e/ l/ x/ y/\nd/ d/e/ l/ x/ y/\nd/e/f\nd/e/f l/e/f x/d/e/f y/d/e/f\n",
	},
	{
		// Absolute paths are looked up as they are, without cleaning them.
		`mkdir -p bin real/bin real/sub; ln -s real/sub link; >bin/a; >real/bin/b; chmod +x bin/a real/bin/b
for p in bin/a bin/a/ bin/a/. missing/../bin/a link/../bin/b; do
	command -v "$PWD/$p" >/dev/null && echo "command $p"
	type -P "$PWD/$p" >/dev/null && echo "type $p"
done; :`,
		"command bin/a\ntype bin/a\ncommand link/../bin/b\ntype link/../bin/b\n",
	},
	{"[[ -n $PPID && $PPID -ge 0 ]]", ""}, // can be 0 if running as the init process
	{`$ENV_PROG | grep -q "^PWD=$PWD\$"`, ""},
	{`mkdir a; cd a; $ENV_PROG | grep -q "^PWD=$PWD\$"`, ""},
	{`export OLDPWD; mkdir a; cd a; $ENV_PROG | grep -q "^OLDPWD=$OLDPWD\$"`, ""},
	{`unset OLDPWD; mkdir a; cd a; $ENV_PROG | grep -q "^OLDPWD="`, "exit status 1"},
	{
		// no root user on windows
		"[[ ~root == '~root' ]]",
		"exit status 1",
	},

	// windows does not support paths with '*'
	{
		"mkdir -p '*/a.z' 'b/a.z'; cd '*'; set -- *.z; echo $#",
		"1\n",
	},
	{
		"mkdir -p 'a-*/d'; test -d $PWD/a-*/*",
		"",
	},
	// A path element whose metacharacters are all quoted or escaped matches
	// by the name it quotes. A backslash from an unquoted expansion escapes
	// the next character, including a slash.
	{
		`mkdir 'a\b' 'a*' 'c[1]'; touch 'a\b/f' 'a*/g' 'c[1]/h' 'a*/i*j'; echo "a\b"/* "a*"/* "c[1]"/*; echo a\*/*; echo */"i*j" a?/'i*j'`,
		"a\\b/f a*/g a*/i*j c[1]/h\na*/g a*/i*j\na*/i*j a*/i*j\n",
	},
	{
		`mkdir 'a\b' ab d; touch 'a\b/f' ab/g 'd/a\b' d/ab; x='a\b'; echo "$x"/* $x/*; echo */"$x" */$x`,
		"a\\b/f ab/g\nd/a\\b d/ab\n",
	},
	{
		`mkdir a 'a\' 'a*'; touch a/b 'a\/e' 'a*/c'; x='a\'; echo $x/*; x='a*/c\'; echo $x`,
		"a/b\na*/c\n",
	},
	{
		`mkdir 'ab\'; touch 'ab\/c' 'ab\d'; x='a?\'; echo $x; x='a?\/c'; echo $x`,
		"ab\\\nab\\/c\n",
	},
	{
		`shopt -s globstar; mkdir 'a*'; touch 'a*/b'; echo "**"/* "a*"/**`,
		"**/* a*/ a*/b\n",
	},
	{
		`shopt -s extglob; touch a m z b 'a(b)'; echo [a"-"z] *"(b)"`,
		"a z a(b)\n",
	},

	// windows does not reliably track last-access time, so -N is unix-only
	{
		">a; cat a; sleep 0.01; echo 'Hello' >> a; test -N a && echo yes",
		"yes\n",
	},
	{
		"test -N nonexistent",
		"exit status 1",
	},
	{
		">a; sleep 0.01; cat a; test -N a; echo $?",
		"1\n",
	},

	// no fifos on windows
	{
		"[ -p a ] && echo x; mkfifo a; [ -p a ] && echo y",
		"y\n",
	},
	{
		"[[ -p a ]] && echo x; mkfifo a; [[ -p a ]] && echo y",
		"y\n",
	},

	{"sh() { :; }; sh -c 'echo foo'", ""},
	{"sh() { :; }; command sh -c 'echo foo'", "foo\n"},

	// files without a shebang line are run as shell scripts; see issue #1065
	{
		"echo 'echo foo' >a; chmod +x a; ./a",
		"foo\n",
	},
	{
		"echo 'echo $#: $1' >a; chmod +x a; ./a one two",
		"2: one\n",
	},
	{
		"echo 'echo \"[$foo][$bar]\"' >a; chmod +x a; foo=1; export bar=2; ./a",
		"[][2]\n",
	},
	{
		"echo 'exit 5' >a; chmod +x a; ./a",
		"exit status 5",
	},
	{
		"printf '\\0\\n' >a; chmod +x a; ./a",
		"./a: cannot execute binary file\nexit status 126 #JUSTERR",
	},
	{
		"echo 'if' >a; chmod +x a; ./a",
		"./a:1:1: `if` must be followed by a statement list\nexit status 2 #JUSTERR",
	},

	// chmod is practically useless on Windows
	{
		"[ -x a ] && echo x; >a; chmod 0755 a; [ -x a ] && echo y",
		"y\n",
	},
	{
		"[[ -x a ]] && echo x; >a; chmod 0755 a; [[ -x a ]] && echo y",
		"y\n",
	},
	{
		">a; [ -k a ] && echo x; chmod +t a; [ -k a ] && echo y",
		"y\n",
	},
	{
		">a; [ -u a ] && echo x; chmod u+s a; [ -u a ] && echo y",
		"y\n",
	},
	{
		">a; [ -g a ] && echo x; chmod g+s a; [ -g a ] && echo y",
		"y\n",
	},
	{
		">a; [[ -k a ]] && echo x; chmod +t a; [[ -k a ]] && echo y",
		"y\n",
	},
	{
		">a; [[ -u a ]] && echo x; chmod u+s a; [[ -u a ]] && echo y",
		"y\n",
	},
	{
		">a; [[ -g a ]] && echo x; chmod g+s a; [[ -g a ]] && echo y",
		"y\n",
	},
	{
		`mkdir a; chmod 0100 a; cd a`,
		"",
	},
	// Note that these will succeed if we're root.
	{
		`mkdir a; chmod 0000 a; cd a`,
		"cd: permission denied: \"a\"\nexit status 1 #JUSTERR",
	},
	{
		`mkdir a; chmod 0222 a; cd a`,
		"cd: permission denied: \"a\"\nexit status 1 #JUSTERR",
	},
	{
		`mkdir a; chmod 0444 a; cd a`,
		"cd: permission denied: \"a\"\nexit status 1 #JUSTERR",
	},
	{
		`mkdir a; chmod 0010 a; cd a`,
		"cd: permission denied: \"a\"\nexit status 1 #JUSTERR",
	},
	{
		`mkdir a; chmod 0001 a; cd a`,
		"cd: permission denied: \"a\"\nexit status 1 #JUSTERR",
	},
	{
		`unset UID`,
		"UID: readonly variable\nexit status 1 #JUSTERR",
	},
	{
		`test -n "$EUID" && echo OK`,
		"OK\n",
	},
	{
		`set EUID=newvalue; test EUID != newvalue && echo OK || echo EUID=$EUID`,
		"OK\n",
	},
	{
		`unset EUID`,
		"EUID: readonly variable\nexit status 1 #JUSTERR",
	},
	// GID is not set in bash
	{
		`unset GID`,
		"GID: readonly variable\nexit status 1 #IGNORE bash has no GID variable",
	},
	{
		`[[ -z $GID ]] && echo "GID not set"`,
		"exit status 1 #IGNORE bash has no GID variable",
	},

	// Unix-y PATH
	{
		"PATH=; bash -c 'echo foo'",
		"\"bash\": executable file not found in $PATH\nexit status 127 #JUSTERR",
	},
	{
		"cd /; sure/is/missing",
		"stat /sure/is/missing: no such file or directory\nexit status 127 #JUSTERR",
	},
	{
		"echo '#!/bin/sh\necho b' >a; chmod 0755 a; PATH=; a",
		"b\n",
	},
	{
		"mkdir c; cd c; echo '#!/bin/sh\necho b' >a; chmod 0755 a; PATH=; a",
		"b\n",
	},
	{
		"mkdir c; echo '#!/bin/sh\necho b' >c/a; chmod 0755 c/a; c/a",
		"b\n",
	},
	{
		"GOSH_CMD=lookpath $GOSH_PROG",
		"sh found\n",
	},

	// error strings which are too different on Windows
	{
		"echo foo >/shouldnotexist/file",
		"open /shouldnotexist/file: no such file or directory\nexit status 1 #JUSTERR",
	},
	{
		"set -e; echo foo >/shouldnotexist/file; echo foo",
		"open /shouldnotexist/file: no such file or directory\nexit status 1 #JUSTERR",
	},

	// process substitution; named pipes (fifos) are not supported on Windows yet, see #995
	{
		"sed 's/o/e/g' <(echo foo bar)",
		"fee bar\n",
	},
	{
		"cat <(echo foo) <(echo bar) <(echo baz)",
		"foo\nbar\nbaz\n",
	},
	{
		"cat <(cat <(echo nested))",
		"nested\n",
	},
	{
		`f() { echo $#; }; f <(); f >(); x=<(); echo "[$x]" a<()b`,
		"0\n0\n[] ab\n",
	},
	{
		"cat < <()",
		"open : no such file or directory\nexit status 1 #JUSTERR",
	},
	{
		// The tests here use "wait" because otherwise the parent may finish before
		// the subprocess has had time to process the input and print the result.
		"echo foo bar > >(sed 's/o/e/g'); wait",
		"fee bar\n",
	},
	{
		"echo foo bar | tee >(sed 's/o/e/g') >/dev/null; wait",
		"fee bar\n",
	},
	{
		"echo nested > >(cat > >(cat); wait); wait",
		"nested\n",
	},
	{
		"cat <(exit 0); wait $!; echo $?",
		"0\n",
	},
	{
		"cat <(exit 5); wait $!; echo $?",
		"5\n",
	},
	{
		// The reader here does not consume the named pipe.
		"test -e <(echo foo)",
		"",
	},
	{
		"for i in {1..200}; do : <(:) >(:); done; wait; echo done",
		"done\n",
	},
	{
		"f() { cat $1; }; f <(echo foo)",
		"foo\n",
	},
	{
		`f() { { sleep 0.1; cat "$1"; } & }; f <(echo foo); wait`,
		"foo\n",
	},
	{
		`f() { : <(sleep 0.1; cat "$1" >&2); }; f <(echo foo); wait`,
		"foo\n",
	},
	{
		`f() { { sleep 0.1; : & wait; cat "$1"; } & }; f <(echo foo); wait`,
		"foo\n",
	},
	{
		"for f in <(echo foo) <(echo bar); do cat $f; done",
		"foo\nbar\n",
	},
	// echo trace
	{
		`printf 'a\0b' | { read -r x; set -x; : "$x"; }`,
		"+ : ab\n",
	},
	{
		`set -x; animals=("dog", "cat", "otter"); echo "hello ${animals[*]}"`,
		`+ animals=("dog", "cat", "otter")
+ echo 'hello dog, cat, otter'
hello dog, cat, otter
`,
	},
	{
		`set -x; s="always print a decimal point for %e, %E, %f, %F, %g and %G; do not remove trailing zeros for %g and %G"; echo "$s"`,
		`+ s='always print a decimal point for %e, %E, %f, %F, %g and %G; do not remove trailing zeros for %g and %G'
+ echo 'always print a decimal point for %e, %E, %f, %F, %g and %G; do not remove trailing zeros for %g and %G'
always print a decimal point for %e, %E, %f, %F, %g and %G; do not remove trailing zeros for %g and %G
`,
	},
	{
		`set -x
x=without; echo "$x"
x="double quote"; echo "$x"
x='single quote'; echo "$x"`,
		`+ x=without
+ echo without
without
+ x='double quote'
+ echo 'double quote'
double quote
+ x='single quote'
+ echo 'single quote'
single quote
`,
	},
	// command field quoting
	{
		`set -x; x=1; [ $x -le 5 ]`,
		"+ x=1\n+ '[' 1 -le 5 ']'\n",
	},
	{
		`set -x; echo "a b" c; echo "" x`,
		"+ echo 'a b' c\na b c\n+ echo '' x\n x\n",
	},
	{
		`set -x; f() { :; }; f "a b" c`,
		"+ f 'a b' c\n+ :\n",
	},
	{
		`set -x; : '*' '$x' ']'`,
		"+ : '*' '$x' ']'\n",
	},
	// for trace
	{
		`set -x
exec >/dev/null
echo "trace should go to stderr"`,
		`+ exec
+ echo 'trace should go to stderr'
`,
	},
	{
		`set -x
animals=(dog, cat, otter)
for i in ${animals[@]}
do
   echo "hello ${i}"
done
`,
		`+ animals=(dog, cat, otter)
+ for i in ${animals[@]}
+ echo 'hello dog,'
hello dog,
+ for i in ${animals[@]}
+ echo 'hello cat,'
hello cat,
+ for i in ${animals[@]}
+ echo 'hello otter'
hello otter
`,
	},
	{
		`set -x
loop() {
    for i do
        echo "something with $i"
    done
}
loop 1 2 3`,
		`+ loop 1 2 3
+ for i in "$@"
+ echo 'something with 1'
something with 1
+ for i in "$@"
+ echo 'something with 2'
something with 2
+ for i in "$@"
+ echo 'something with 3'
something with 3
`,
	},
	{
		`set -x; animals=(dog, cat, otter); for i in ${animals[@]}; do echo "hello ${i}"; done`,
		`+ animals=(dog, cat, otter)
+ for i in ${animals[@]}
+ echo 'hello dog,'
hello dog,
+ for i in ${animals[@]}
+ echo 'hello cat,'
hello cat,
+ for i in ${animals[@]}
+ echo 'hello otter'
hello otter
`,
	},
	{
		"set -x; set -e; echo hi",
		"+ set -e\n+ echo hi\nhi\n",
	},
	{
		"set -x; set +x; echo hi",
		"+ set +x\nhi\n",
	},
	{
		`set -x; a=(x y); a[1]=z`,
		"+ a=(x y)\n+ a[1]=z\n",
	},
	{
		// TODO: bash prints `a+=bar`, that is, the value being appended
		// rather than the resulting value.
		`set -x; a=foo; a+=bar`,
		"+ a=foo\n+ a=foobar\n #IGNORE bash traces a+=bar as written",
	},
	{
		`set -x; a=; b=""`,
		"+ a=''\n+ b=''\n #IGNORE bash does not quote the empty values",
	},
	{
		`set -x; a=(x); a+=(y)`,
		"+ a=(x)\n+ a+=(y)\n",
	},
	{
		`set -x; a=x"y"$z b=(foo bar $none '')`,
		"+ a=xy\n+ b=(foo bar $none '')\n",
	},
	{
		`set -x; for i in a b; do echo $i; done`,
		`+ for i in a b
+ echo a
a
+ for i in a b
+ echo b
b
`,
	},
	{
		`set -x; for i in $none_a $none_b; do echo $i; done`,
		``,
	},
	// case trace
	{
		`set -x; pet=dog; case $pet in 'dog') echo "barks";; *) echo "unknown";; esac`,
		`+ pet=dog
+ case $pet in
+ echo barks
barks
`,
	},
	{
		`set -x
pet="dog"
case $pet in
  dog)
    echo "barks"
    ;;
  *)
    echo "unknown"
    ;;
esac`,
		`+ pet=dog
+ case $pet in
+ echo barks
barks
`,
	},
	// arithmetic
	{
		`set -x
a=$(( 4 + 5 )); echo $a
a=$((3+5)); echo $a`,
		`+ a=9
+ echo 9
9
+ a=8
+ echo 8
8
`,
	},
	{
		`set -x;
let a=5+4; echo $a
let "a = 5 + 4"; echo $a
let a++; echo $a`,
		`+ let a=5+4
+ echo 9
9
+ let 'a = 5 + 4'
+ echo 9
9
+ let a++
+ echo 10
10
`,
	},
	{
		`set -x; let a=1 b=2`,
		"+ let a=1 b=2\n",
	},
	{
		// Note that bash cannot parse `let (a=3)` at all.
		`set -x; let (a=3)`,
		"+ let (a = 3)\n #IGNORE bash cannot parse let (a=3)",
	},
	// functions
	{
		`set -x; function with_function () { echo 'hello, world'; }; with_function`,
		`+ with_function
+ echo 'hello, world'
hello, world
`,
	},
	{
		`set -x; without_function () { echo 'hello, world'; }; without_function`,
		`+ without_function
+ echo 'hello, world'
hello, world
`,
	},
	{
		// globbing wildcard as function name
		`@() { echo "$@"; }; @ lala; function +() { echo "$@"; }; + foo`,
		"lala\nfoo\n",
	},
	{
		`      @() { echo "$@"; }; @ lala;`,
		"lala\n",
	},
	{
		// globbing wildcard as function name but with space after the name
		`+ () { echo "$@"; }; + foo; @ () { echo "$@"; }; @ lala; ? () { echo "$@"; }; ? bar`,
		"foo\nlala\nbar\n",
	},
	// mapfile, no process substitution yet on Windows
	{
		`mapfile -t -d "" < <(printf "a\0b\n"); for x in "${MAPFILE[@]}"; do echo "$x"; done`,
		"a\nb\n\n",
	},
	// Windows does not support having a `\n` in a filename
	{
		`> $'bar\nbaz'; echo bar*baz`,
		"bar\nbaz\n",
	},
}

// waitMarker is a script for an external program which waits up to two seconds
// for the marker file, created by the other side of a pipe once it sees
// EOF or SIGPIPE, and then reports whether it was created.
const waitMarker = `i=0; while [ ! -e marker ] && [ $i -lt 200 ]; do sleep 0.01; i=$((i+1)); done; [ -e marker ] && echo seen >&2`

// runTestsDefaultExec are Unix tests which run without [testExecHandler],
// as their behavior depends on [interp.DefaultExecHandler] being the only one.
var runTestsDefaultExec = runTestGroup{"default-exec", []runTest{
	// Like a forking shell, once a simple command starts an external program,
	// only the program holds the pipe ends and redirected files it inherits,
	// so the other side sees EOF or SIGPIPE when the program closes them.
	{"sh -c 'exec >/dev/null; " + waitMarker + "' | { cat; >marker; }", "seen\n"},
	{"sh -c 'exec >/dev/null; " + waitMarker + "' | cat | { cat; >marker; }", "seen\n"},
	{"{ yes; >marker; } | sh -c 'exec </dev/null; " + waitMarker + "'", "seen\n"},
	{"{ yes; >marker; } | sh -c 'exec </dev/null; " + waitMarker + "' | cat", "seen\n"},
	{"mkfifo f; sh -c 'exec >/dev/null; " + waitMarker + "' >f & { cat; >marker; } <f; wait", "seen\n"},
	{"mkfifo f; { yes; >marker; } >f & sh -c 'exec </dev/null; " + waitMarker + "' <f; wait", "seen\n"},
	// A compound command or function call keeps holding them for the rest of its commands.
	{"{ sh -c 'exec >/dev/null'; echo after; } | cat", "after\n"},
	{"{ sh -c 'exec >/dev/null'; echo after; } | cat | cat", "after\n"},
	{"f() { sh -c 'exec >/dev/null'; echo after; }; f | cat", "after\n"},
	{"echo foo | { sh -c 'exec </dev/null'; cat; }", "foo\n"},
	{"{ sh -c 'exec >/dev/null'; echo after; } >f; cat f", "after\n"},
}}

var runTestsWindows = []runTest{
	{"[[ -n $PPID || $PPID -gt 0 ]]", ""}, // os.Getppid can be 0 on windows
	{"cmd() { :; }; cmd /c 'echo foo'", ""},
	{"cmd() { :; }; command cmd /c 'echo foo'", "foo\r\n"},
	{"cmd /c 'exit 255'; echo $?", "255\n"},
	{"cmd /c 'exit 300'; echo $?", "255\n"},
	{"cmd /c 'exit 256'; echo $?", "255\n"},
	{"cmd /c 'exit -1073741819'; echo $?", "255\n"}, // STATUS_ACCESS_VIOLATION
	{"cmd /c 'exit 256'", "exit status 255"},
	{
		"GOSH_CMD=lookpath $GOSH_PROG",
		"cmd found\n",
	},
	{
		"localCase=camel; LocalCase=pascal; echo $localcase",
		"pascal\n",
	},
	{
		// Matching the env var name set as a global
		// in a case sensitive way.
		"$ENV_PROG | grep -i '^mixedCase_interp'",
		"mixedCase_INTERP_GLOBAL=value\n",
	},
	{
		// Overwriting the env var set as a global
		// in a case insensitive way.
		"MIXEDCASE_interp_global=replaced; echo $MIXEDCASE_interp_GLOBAL",
		"replaced\n",
	},
	{
		"MIXEDCASE_interp_global=replaced; $ENV_PROG | grep -i '^mixedcase_interp'",
		"MIXEDCASE_interp_global=replaced\n",
	},
	{
		// Quoted characters must stay literal, even though a backslash
		// is also a path separator on Windows.
		"shopt -s extglob\ntouch a b; p='(a)' l='@(a' r='b)'; echo $l\"|\"$r \"@\"$p \"+\"$p \"!\"$p",
		"@(a|b) @(a) +(a) !(a)\n",
	},
	{
		"shopt -s extglob\ntouch a1 c; p='(a)' l='@(a' rc='b|c)'; echo \"@\"$p* $l\"|\"$rc",
		"@(a)* c\n",
	},
	{
		// Quoted wildcards and bracket expression characters.
		"mkdir a; touch a/b a1 b1 c '[a]1'; echo \"a*\"b? \"*\"* \"[a]\"* [a\"-\"c] [\"!\"a]1 [a\"]\"b]",
		"a*b? ** [a]1 a c a1 a\n",
	},
}

// These tests are specific to 64-bit architectures, and that's fine. We don't
// need to add explicit versions for 32-bit.
var runTests64bit = []runTest{
	// Numbers wrap around like in Bash.
	{"echo $((9223372036854775808)) $((18446744073709551617)) $((-9223372036854775809)) $((0xFFFFFFFFFFFFFFFF))", "-9223372036854775808 1 9223372036854775807 -1\n"},
	{"x=99999999999999999999; echo $((x)) $((36#ZZZZZZZZZZZZZZ))", "7766279631452241919 -1823562080465190913\n"},
	{"echo $((16#badc0ffee+1))", "50159747055\n"},
	{"printf %i,%u -3 -3", "-3,18446744073709551613"},
	{"printf %o -3", "1777777777777777777775"},
	{"printf %x -3", "fffffffffffffffd"},
	// The array's size, one past the maximum index, overflows.
	{"a[0]=x; a[9223372036854775807]=y; echo \"${a[@]:1}\"", "y\n"},
}

func init() {
	switch {
	case runtime.GOOS == "windows":
		runTests = append(runTests, runTestGroup{"windows", runTestsWindows})
	case runtime.GOOS == "js":
		// Neither Unix-y nor Windows: js/wasm has no subprocesses,
		// and its file modes and syscall errors differ from Unix.
	default: // Unix-y
		runTests = append(runTests, runTestGroup{"unix", runTestsUnix}, runTestsDefaultExec)
	}
	if bits.UintSize == 64 {
		runTests = append(runTests, runTestGroup{"64bit", runTests64bit})
	}
}

// ln -s: wine doesn't implement symlinks; see https://bugs.winehq.org/show_bug.cgi?id=44948
// process substitutions are not supported on Windows
var skipOnWindows = regexp.MustCompile(`ln -s|<\(`)

// process substitutions seemflaky on mac; see https://github.com/mvdan/sh/issues/576
var skipOnMac = regexp.MustCompile(`>\(|<\(`)

// canExec reports whether the platform can run external programs.
// js/wasm has no subprocesses at all.
const canExec = runtime.GOOS != "js"

// Without subprocesses we can't run the test binary as a helper program,
// nor any external program, nor create the named pipes used by process
// substitutions.
var skipWithoutExec = regexp.MustCompile(`GOSH_PROG|ENV_PROG|PATH_PROG|>\(|<\(`)

func skipIfUnsupported(tb testing.TB, src string) {
	switch {
	case runtime.GOOS == "windows" && skipOnWindows.MatchString(src):
		tb.Skipf("skipping non-portable test on windows")
	case runtime.GOOS == "darwin" && skipOnMac.MatchString(src):
		tb.Skipf("skipping non-portable test on mac")
	case !canExec && skipWithoutExec.MatchString(src):
		tb.Skipf("skipping test needing subprocesses on %s", runtime.GOOS)
	}
}

// runsConcurrently reports whether a program runs any commands concurrently,
// such as background jobs, pipelines, or process substitutions.
func runsConcurrently(node syntax.Node) bool {
	found := false
	syntax.Walk(node, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.Stmt:
			found = found || node.Background || node.Coprocess
		case *syntax.BinaryCmd:
			found = found || node.Op == syntax.Pipe || node.Op == syntax.PipeAll
		case *syntax.ProcSubst:
			found = true
		}
		return !found
	})
	return found
}

var (
	// anyMarker matches a marker anywhere, to catch misplaced ones.
	anyMarker = regexp.MustCompile(` #(IGNORE|JUSTERR|SKIP)`)
	// wantMarker matches the marker which may end a [runTest.want],
	// recording how bash diverges from it; see [TestRunnerRunConfirm].
	wantMarker = regexp.MustCompile(anyMarker.String() + `(?: (.+))?$`)
)

// parseWant splits a [runTest.want] into the output and its marker, if any,
// replacing ABS_PATH_A with the quoted path to "a" in dir.
func parseWant(tb testing.TB, want, dir string) (out, marker, reason string) {
	out = want
	if m := wantMarker.FindStringSubmatch(want); m != nil {
		out, marker, reason = strings.TrimSuffix(want, m[0]), m[1], m[2]
	}
	if marker != "" && marker != "JUSTERR" && reason == "" {
		tb.Fatalf("#%s needs a reason in %q", marker, want)
	}
	if anyMarker.MatchString(out) {
		tb.Fatalf("misplaced marker in %q", want)
	}
	// Some builtins like "pushd" can show absolute paths as part of error messages.
	// Allow a very simple search-and-replace for the equivalent to "$PWD/a".
	out = strings.ReplaceAll(out, "ABS_PATH_A", fmt.Sprintf("%q", filepath.Join(dir, "a")))
	return out, marker, reason
}

// runTestName names the subtest of a case by its group and index.
func runTestName(g runTestGroup, i int) string {
	return fmt.Sprintf("%s/#%02d", g.name, i)
}

func TestRunnerRun(t *testing.T) {
	t.Parallel()

	p := syntax.NewParser()
	for _, g := range slices.Concat(runTests, []runTestGroup{runTestsLimits}) {
		limit := g.name == runTestsLimits.name
		defaultExec := g.name == runTestsDefaultExec.name
		for i, c := range g.cases {
			t.Run(runTestName(g, i), func(t *testing.T) {
				skipIfUnsupported(t, c.in)

				// Parse first, as we reuse a single parser.
				file := parse(t, p, c.in)

				if limit {
					// Hitting the expansion limits allocates up to a million fields
					// or 16MiB, which is many times slower with the race detector.
					// Keep the concurrent cases there, as it may find bugs in them.
					if testing.Short() {
						t.Skip("skipping expansion limit test in short mode")
					}
					if raceEnabled && !runsConcurrently(file) {
						t.Skip("skipping expansion limit test with the race detector")
					}
				}

				t.Parallel()

				tdir := t.TempDir()
				var opts []interp.RunnerOption
				if !defaultExec {
					opts = append(opts, interp.ExecHandlers(testExecHandler))
				}
				got := runOutputIn(t, tdir, file, opts...)
				want, marker, reason := parseWant(t, c.want, tdir)
				if got != want {
					// Cut very long output, such as from hitting an expansion limit,
					// to its start and end.
					const maxLen = 4 << 10
					if len(got) > maxLen {
						got = got[:maxLen/2] + "…" + got[len(got)-maxLen/2:]
					}
					comments := []qt.Comment{qt.Commentf("input: %q", c.in)}
					if marker != "" {
						comments = append(comments, qt.Commentf("marked as #%s", strings.TrimSpace(marker+" "+reason)))
					}
					qt.Assert(t, qt.Equals(got, want), comments...)
				}
			})
		}
	}
}

func TestRunnerUnsupported(t *testing.T) {
	t.Parallel()

	// Features from language variants that the interpreter does not
	// support, such as zsh, should error rather than panic.
	tests := []struct {
		lang syntax.LangVariant
		in   string
		want string
	}{
		{syntax.LangZsh, "echo x${}y", "unsupported\n"},
		{syntax.LangZsh, `echo "${}"`, "unsupported\n"},
		{syntax.LangZsh, "echo ${:-foo}", "unsupported\n"},
		{syntax.LangZsh, "echo ${+a}", "unsupported\n"},
		{syntax.LangZsh, "set -u; echo ${+a}", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo ${a[(r)b]}", "unsupported\nexit status 1"},
		{syntax.LangZsh, "echo $(( abs(-5) ))", "unsupported\nexit status 1"},
		{syntax.LangZsh, "(( abs(-5) ))", "unsupported\nexit status 1"},
		{syntax.LangZsh, "a=(abc); echo ${a[1][2]}", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo ${(U)a}", "unsupported\n"},
		{syntax.LangZsh, "a=/x/y; echo ${a:h}", "unsupported\n"},
		{syntax.LangZsh, "a='x y'; printf '<%s>' ${==a}", "unsupported\n"},
		{syntax.LangZsh, "a='*'; case x in ${~~a}) echo match; esac", "unsupported\n"},
		{syntax.LangZsh, "a=(x y); echo ${^a}", "unsupported\n"},
		{syntax.LangZsh, "a=(x y); echo ${a:#x}", "unsupported\n"},
		{syntax.LangZsh, "a=(x y) b=(x); echo ${a:|b}", "unsupported\n"},
		{syntax.LangZsh, "a=(x y) b=(y); echo ${a:*b}", "unsupported\n"},
		{syntax.LangZsh, "a=(x y); echo $a[1]", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo $#a", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo ${#a:-xy}", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo ${#a/b/xy}", "unsupported\n"},
		{syntax.LangZsh, "a=abc; echo ${#a:1:1}", "unsupported\n"},
		{syntax.LangZsh, "() { echo anon; }", "unsupported\nexit status 1"},
		{syntax.LangZsh, "function { echo anon; }", "unsupported\nexit status 1"},
		{syntax.LangZsh, "() { echo $1; } a b", "unsupported\nexit status 1"},
		{syntax.LangZsh, "function f g { echo multi; }", "unsupported\nexit status 1"},
		{syntax.LangZsh, "for a b in 1 2; do echo $a $b; done", "unsupported\nexit status 1"},
		{syntax.LangZsh, "for i (a b); do echo $i; done", "unsupported\nexit status 1"},
		{syntax.LangZsh, "set -e; for i (a b); do echo $i; done; echo after", "unsupported\nexit status 1"},
		{syntax.LangZsh, "set -e; if for i (a b); do echo $i; done; then :; fi; echo after", "unsupported\nafter\n"},
		{syntax.LangZsh, "foreach i (a b); echo $i; end", "unsupported\nexit status 1"},
		{syntax.LangZsh, "select i in a b; echo $i", "unsupported\nexit status 1"},
		{syntax.LangZsh, "while ((0)) { echo x; }", "unsupported\nexit status 1"},
		{syntax.LangZsh, "until ((1)) echo x", "unsupported\nexit status 1"},
		{syntax.LangZsh, "repeat 2 do echo x; done", "unsupported\nexit status 1"},
		{syntax.LangZsh, "cat =(echo hi)", "unsupported\n"},
		{syntax.LangZsh, "echo x &|", "unsupported\nexit status 1"},
		{syntax.LangZsh, "echo x &!", "unsupported\nexit status 1"},
		{syntax.LangMirBSDKorn, "echo ${%a}", "unsupported\n"},
		{syntax.LangMirBSDKorn, "set -u; echo ${%a}", "unsupported\n"},
		{syntax.LangMirBSDKorn, "set -u; echo ${a@#}", "unsupported\n"},
		{syntax.LangMirBSDKorn, "echo $((# -1))", "unsupported\nexit status 1"},
		{syntax.LangMirBSDKorn, "((# -1 > 0)) && echo unsigned", "unsupported\nexit status 1"},
		{syntax.LangMirBSDKorn, "echo co |& echo after", "unsupported\nafter\n"},
		{syntax.LangMirBSDKorn, "case a in a) echo 1 ;| a) echo 2 ;; esac", "unsupported\nexit status 1"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			p := syntax.NewParser(syntax.Variant(tc.lang))
			file := parse(t, p, tc.in)
			qt.Assert(t, qt.Equals(runOutput(t, file), tc.want))
		})
	}
}

// runOutput runs node with a new [interp.Runner] configured by opts,
// in a temporary directory, and returns its standard output and error
// followed by any error from [interp.Runner.Run].
func runOutput(t *testing.T, node syntax.Node, opts ...interp.RunnerOption) string {
	t.Helper()
	return runOutputIn(t, t.TempDir(), node, opts...)
}

// runOutputIn is like [runOutput], but in the given directory.
func runOutputIn(t *testing.T, dir string, node syntax.Node, opts ...interp.RunnerOption) string {
	t.Helper()
	var cb concBuffer
	r, err := interp.New(slices.Concat(
		[]interp.RunnerOption{interp.Dir(dir)},
		opts,
		[]interp.RunnerOption{interp.StdIO(nil, &cb, &cb)},
	)...)
	qt.Assert(t, qt.IsNil(err))
	if err := r.Run(runCtx(t), node); err != nil {
		fmt.Fprint(&cb, err)
	}
	return cb.String()
}

func readLines(hc interp.HandlerContext) ([][]byte, error) {
	bs, err := io.ReadAll(hc.Stdin)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		bs = bytes.ReplaceAll(bs, []byte("\r\n"), []byte("\n"))
	}
	bs = bytes.TrimSuffix(bs, []byte("\n"))
	return bytes.Split(bs, []byte("\n")), nil
}

func absPath(dir, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	// Keep in sync with interp's own absPath, which explains the cleaning.
	return filepath.Clean(path)
}

var testBuiltinsMap = map[string]func(interp.HandlerContext, []string) error{
	"cat": func(hc interp.HandlerContext, args []string) error {
		if len(args) == 0 {
			if hc.Stdin == nil || hc.Stdout == nil {
				return nil
			}
			_, err := io.Copy(hc.Stdout, hc.Stdin)
			return err
		}
		for _, arg := range args {
			path := absPath(hc.Dir, arg)
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(hc.Stdout, f)
			f.Close()
			if err != nil {
				return err
			}
		}
		return nil
	},
	"wc": func(hc interp.HandlerContext, args []string) error {
		bs, err := io.ReadAll(hc.Stdin)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			fmt.Fprintf(hc.Stdout, "%7d", bytes.Count(bs, []byte("\n")))
			fmt.Fprintf(hc.Stdout, "%8d", len(bytes.Fields(bs)))
			fmt.Fprintf(hc.Stdout, "%8d\n", len(bs))
		} else if args[0] == "-c" {
			fmt.Fprintln(hc.Stdout, len(bs))
		} else if args[0] == "-l" {
			fmt.Fprintln(hc.Stdout, bytes.Count(bs, []byte("\n")))
		}
		return nil
	},
	"tr": func(hc interp.HandlerContext, args []string) error {
		if len(args) != 2 || len(args[1]) != 1 {
			return fmt.Errorf("usage: tr [-s -d] [character]")
		}
		squeeze := args[0] == "-s"
		char := args[1][0]
		bs, err := io.ReadAll(hc.Stdin)
		if err != nil {
			return err
		}
		for {
			i := bytes.IndexByte(bs, char)
			if i < 0 {
				hc.Stdout.Write(bs) // remaining
				break
			}
			hc.Stdout.Write(bs[:i]) // up to char
			bs = bs[i+1:]

			bs = bytes.TrimLeft(bs, string(char)) // remove repeats
			if squeeze {
				hc.Stdout.Write([]byte{char})
			}
		}
		return nil
	},
	"sort": func(hc interp.HandlerContext, args []string) error {
		lines, err := readLines(hc)
		if err != nil {
			return err
		}
		slices.SortFunc(lines, bytes.Compare)
		for _, line := range lines {
			fmt.Fprintf(hc.Stdout, "%s\n", line)
		}
		return nil
	},
	"grep": func(hc interp.HandlerContext, args []string) error {
		var rx *regexp.Regexp
		quiet := false
		caseInsensitive := false
		for _, arg := range args {
			if arg == "-q" {
				quiet = true
			} else if arg == "-i" {
				caseInsensitive = true
			} else if arg == "-E" {
			} else if rx == nil {
				if caseInsensitive {
					arg = "(?i)" + arg
				}
				rx = regexp.MustCompile(arg)
			} else {
				return fmt.Errorf("unexpected arg: %q", arg)
			}
		}
		lines, err := readLines(hc)
		if err != nil {
			return err
		}
		anyMatch := false
		for _, line := range lines {
			if rx.Match(line) {
				if quiet {
					return nil
				}
				anyMatch = true
				fmt.Fprintf(hc.Stdout, "%s\n", line)
			}
		}
		if !anyMatch {
			return interp.ExitStatus(1)
		}
		return nil
	},
	"sed": func(hc interp.HandlerContext, args []string) error {
		f := hc.Stdin
		switch len(args) {
		case 1:
		case 2:
			var err error
			f, err = os.Open(absPath(hc.Dir, args[1]))
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("usage: sed pattern [file]")
		}
		expr := args[0]
		if expr == "" || expr[0] != 's' {
			return fmt.Errorf("unimplemented")
		}
		sep := expr[1]
		expr = expr[2:]
		from := expr[:strings.IndexByte(expr, sep)]
		expr = expr[len(from)+1:]
		to := expr[:strings.IndexByte(expr, sep)]
		bs, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		rx := regexp.MustCompile(from)
		bs = rx.ReplaceAllLiteral(bs, []byte(to))
		_, err = hc.Stdout.Write(bs)
		return err
	},
	"mkdir": func(hc interp.HandlerContext, args []string) error {
		for _, arg := range args {
			if arg == "-p" {
				continue
			}
			path := absPath(hc.Dir, arg)
			if err := os.MkdirAll(path, 0o777); err != nil {
				return err
			}
		}
		return nil
	},
	"rm": func(hc interp.HandlerContext, args []string) error {
		for _, arg := range args {
			if arg == "-r" {
				continue
			}
			path := absPath(hc.Dir, arg)
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
		return nil
	},
	"ln": func(hc interp.HandlerContext, args []string) error {
		symbolic := args[0] == "-s"
		if symbolic {
			args = args[1:]
		}
		oldname := absPath(hc.Dir, args[0])
		newname := absPath(hc.Dir, args[1])
		if symbolic {
			return os.Symlink(oldname, newname)
		}
		return os.Link(oldname, newname)
	},
	"touch": func(hc interp.HandlerContext, args []string) error {
		newTime := time.Now()
		if args[0] == "-t" {
			var err error
			newTime, err = time.Parse("200601021504.05", args[1])
			if err != nil {
				return err
			}
			args = args[2:]
		}
		for _, arg := range args {
			path := absPath(hc.Dir, arg)
			// create the file if it does not exist
			f, err := os.OpenFile(path, os.O_CREATE, 0o666)
			if err != nil {
				return err
			}
			f.Close()
			// change the modification and access time
			if err := os.Chtimes(path, newTime, newTime); err != nil {
				return err
			}
		}
		return nil
	},
}

func testExecHandler(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		if args[0] == "sleep" { // stops when cancelled, like a killed program
			for _, arg := range args[1:] {
				// assume and default unit to be in seconds
				d, err := time.ParseDuration(arg + "s")
				if err != nil {
					return err
				}
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
		if fn := testBuiltinsMap[args[0]]; fn != nil {
			return fn(interp.HandlerCtx(ctx), args[1:])
		}
		return next(ctx, args)
	}
}

// TestRunnerRunConfirm runs the cases of [TestRunnerRun] through bash,
// which must print their want once the "bash: line N: " prefix of its errors
// is removed. A want may end with a marker for a known divergence:
//
//   - " #JUSTERR": the errors differ, but bash must exit with the same status.
//   - " #IGNORE reason": the output differs, so the case is skipped,
//     unless bash's output now matches.
//   - " #SKIP reason": bash does not run the case at all, as it would be
//     unsafe, too slow, or dependent on the environment.
func TestRunnerRunConfirm(t *testing.T) {
	if testing.Short() {
		t.Skip("calling bash is slow")
	}
	testenv.RequireBash53(t)
	t.Parallel()

	if runtime.GOOS == "windows" {
		// For example, it seems to treat environment variables as
		// case-sensitive, which isn't how Windows works.
		t.Skip("bash on Windows emulates Unix-y behavior")
	}
	if runtime.GOOS == "darwin" {
		// Homebrew's bash uses a shared readline whose tilde expansion
		// ignores HOME assignments, and macOS's stdio retains output
		// which failed to write to closed file descriptors.
		t.Skip("bash on macOS diverges from bash on Linux")
	}
	for _, g := range runTests {
		for i, c := range g.cases {
			t.Run(runTestName(g, i), func(t *testing.T) {
				t.Parallel()
				tdir := t.TempDir()
				want, marker, reason := parseWant(t, c.want, tdir)
				if marker == "SKIP" {
					t.Skip(reason)
				}
				ctx := runCtx(t)
				cmd := testenv.Command(ctx, "bash")
				cmd.Dir = tdir
				cmd.Stdin = strings.NewReader(c.in)
				// Bash has no GID variable, unlike the interpreter.
				cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
					return strings.HasPrefix(kv, "GID=")
				})
				out, err := cmd.CombinedOutput()
				got := bashErrPrefix.ReplaceAllString(string(out), "")
				if err != nil {
					if exitErr, ok := err.(*exec.ExitError); !ok || !exitErr.Exited() {
						t.Fatalf("running bash on %q: %v\n%s", c.in, err, out)
					}
					got += err.Error()
				}
				if marker != "" && got == want {
					t.Fatalf("bash output matches in %q; remove #%s", c.in, marker)
				}
				switch marker {
				case "":
					qt.Assert(t, qt.Equals(got, want), qt.Commentf("input: %q", c.in))
				case "IGNORE":
					t.Skip(reason)
				case "JUSTERR":
					wantStatus, gotStatus := exitStatusSuffix.FindString(want), exitStatusSuffix.FindString(got)
					if gotStatus != wantStatus {
						t.Fatalf("wrong bash exit status in %q:\nwant: %q\ngot:  %q",
							c.in, wantStatus, gotStatus)
					}
				}
			})
		}
	}
}

var (
	// exitStatusSuffix matches the exit status at the end of a test's output.
	exitStatusSuffix = regexp.MustCompile(`exit status \d+$`)
	// bashErrPrefix matches the prefix of bash's errors, which we don't print.
	bashErrPrefix = regexp.MustCompile(`(?m)^bash: (line \d+: )?`)
)

func opts(list ...interp.RunnerOption) []interp.RunnerOption { return list }

func TestRunnerOpts(t *testing.T) {
	t.Parallel()

	withPath := func(strs ...string) func(*interp.Runner) error {
		prefix := []string{
			"PATH=" + os.Getenv("PATH"),
			"ENV_PROG=" + os.Getenv("ENV_PROG"),
		}
		return interp.Env(expand.ListEnviron(append(prefix, strs...)...))
	}
	cases := []struct {
		name     string
		opts     []interp.RunnerOption
		in, want string
	}{
		{"EnvDefault", nil, "$ENV_PROG | grep -i '^interp_global='", "INTERP_GLOBAL=value\n"},
		{"EnvEmpty", opts(withPath()), "$ENV_PROG | grep -i '^interp_global='", "exit status 1"},
		{
			"EnvOverride", opts(withPath("INTERP_GLOBAL=bar")),
			"$ENV_PROG | grep -i '^interp_global='", "INTERP_GLOBAL=bar\n",
		},
		{"EnvLowercase", opts(withPath("a=b")), "echo $a", "b\n"},
		{"EnvPositional", opts(withPath("1=foo")), `echo "[$1]"; set -- bar; echo "[$1]"`, "[]\n[bar]\n"},
		{"EnvUppercase", opts(withPath("A=b")), "$ENV_PROG | grep '^A='; echo $A", "A=b\nb\n"},
		{"EnvDuplicate", opts(withPath("A=b", "A=c")), "$ENV_PROG | grep '^A='; echo $A", "A=c\nc\n"},
		{"EnvEmptyHome", opts(withPath("HOME=")), "echo $HOME", "\n"},
		{"EnvPWD", opts(withPath("PWD=foo")), "[[ $PWD == foo ]]", "exit status 1"},
		{"Params", opts(interp.Params("foo")), "echo $@", "foo\n"},
		{
			"ParamsNounset", opts(interp.Params("-u", "--", "foo")),
			"echo $@; echo $unset", "foo\nunset: unbound variable\nexit status 1",
		},
		{
			"ParamsNounsetDefault", opts(interp.Params("-u", "--", "foo")),
			"echo $@; echo ${unset:-default}", "foo\ndefault\n",
		},
		{"ParamsSetPrint", opts(interp.Params("foo")), "set >/dev/null; echo $@", "foo\n"},
		{"ParamsSetOpt", opts(interp.Params("foo")), "set -e; echo $@", "foo\n"},
		{"ParamsSetEmpty", opts(interp.Params("foo")), "set --; echo $@", "\n"},
		{"ParamsSetArgs", opts(interp.Params("foo")), "set bar; echo $@", "bar\n"},
		{"ParamsPrintOpts", opts(interp.Params("-o"), interp.Params("+o")), "echo foo", "foo\n"},
		{"BashOptsNone", opts(interp.BashOpts()), "echo foo", "foo\n"},
		{"Interactive", opts(interp.Interactive(true)), "alias f='echo x'\nf", "x\n"},
		{
			"BashOptsExpandAliases", opts(interp.BashOpts("-s", "expand_aliases")),
			"alias f='echo x'\nf", "x\n",
		},
		{
			"BashOptsMultiple", opts(interp.BashOpts("-s", "extglob", "nullglob")),
			"[[ abc == @(abc|def) ]] && echo yes\necho no-match-*", "yes\n\n",
		},
		{
			"BashOptsUnset", opts(interp.BashOpts("-s", "globstar"), interp.BashOpts("-u", "globstar")),
			"shopt globstar | grep -q 'off$'", "",
		},
		{
			"BashOptsPipefail", opts(interp.BashOpts("-o", "-s", "pipefail")),
			"false | true; echo $?", "1\n",
		},
		{"BashOptsNoglob", opts(interp.BashOpts("-o", "-s", "noglob")), "echo *", "*\n"},
		{
			"FuncEnviron", opts(interp.Env(expand.FuncEnviron(func(name string) string {
				if name == "foo" {
					return "bar"
				}
				return ""
			}))),
			"(echo $foo); echo x | echo $foo", "bar\nbar\n",
		},
	}
	p := syntax.NewParser()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			skipIfUnsupported(t, c.in)
			file := parse(t, p, c.in)
			t.Parallel()
			got := runOutput(t, file, append(c.opts, interp.ExecHandlers(testExecHandler))...)
			qt.Assert(t, qt.Equals(got, c.want))
		})
	}
}

func TestRunnerBashOpts(t *testing.T) {
	t.Parallel()

	// Applying the option to an existing runner takes effect right away,
	// including for the options which affect expansion.
	file := parse(t, nil, "echo no-match-*")
	var b bytes.Buffer
	r, err := interp.New(interp.StdIO(nil, &b, &b))
	qt.Assert(t, qt.IsNil(err))
	ctx := runCtx(t)
	qt.Assert(t, qt.IsNil(r.Run(ctx, file)))
	qt.Assert(t, qt.IsNil(interp.BashOpts("-s", "nullglob")(r)))
	qt.Assert(t, qt.IsNil(r.Run(ctx, file)))
	qt.Assert(t, qt.Equals(b.String(), "no-match-*\n\n"))
}

func TestRunnerBashOptsErr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-z"}, `invalid option: "-z"`},
		{[]string{"-p"}, `invalid option: "-p"`},
		{[]string{"-o", "-s", "extglob"}, `invalid option name: "extglob"`},
		{[]string{"-s", "pipefail"}, `invalid option name: "pipefail"`},
		{[]string{"extglob"}, "either -s or -u must be given to set or unset options"},
		{[]string{"-s", "nosuchname"}, `invalid option name: "nosuchname"`},
		{[]string{"-s", "login_shell"}, `unsupported option: "login_shell"`},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			_, err := interp.New(interp.BashOpts(test.args...))
			qt.Assert(t, qt.ErrorMatches(err, regexp.QuoteMeta(test.want)))
		})
	}
}

func TestRunnerBashOptsUnchanged(t *testing.T) {
	t.Parallel()

	// Unsupported options can be given the state they already have.
	_, err := interp.New(interp.BashOpts("-s", "inherit_errexit"), interp.BashOpts("-u", "failglob"))
	qt.Assert(t, qt.IsNil(err))
}

func TestRunnerContext(t *testing.T) {
	t.Parallel()

	cases := []string{
		"",
		"while true; do true; done",
		"until false; do true; done",
		"sleep 1000",
		"while true; do true; done & wait",
		"sleep 1000 & wait",
		"(while true; do true; done)",
		"$(while true; do true; done)",
		"while true; do true; done | while true; do true; done",
	}
	p := syntax.NewParser()
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			file := parse(t, p, in)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			r, err := interp.New()
			qt.Assert(t, qt.IsNil(err))
			// Run returning at all means that the program was stopped.
			if err := r.Run(ctx, file); err != nil {
				qt.Assert(t, qt.Equals(err, ctx.Err()))
			}
		})
	}
}

func TestRunnerAltNodes(t *testing.T) {
	t.Parallel()

	file := parse(t, nil, "echo foo")
	nodes := []syntax.Node{
		file,
		file.Stmts[0],
		file.Stmts[0].Cmd,
	}
	for _, node := range nodes {
		qt.Assert(t, qt.Equals(runOutput(t, node), "foo\n"), qt.Commentf("node: %T", node))
	}
}

func TestRunnerLoopsWithoutPositions(t *testing.T) {
	t.Parallel()

	// Programs built by hand may not set the positions of `do` and `done`.
	file := parse(t, nil, "for i in a b; do echo $i; done; while true; do echo c; break; done")
	syntax.Walk(file, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.ForClause:
			node.DoPos, node.DonePos = syntax.Pos{}, syntax.Pos{}
		case *syntax.WhileClause:
			node.DoPos, node.DonePos = syntax.Pos{}, syntax.Pos{}
		}
		return true
	})
	qt.Assert(t, qt.Equals(runOutput(t, file), "a\nb\nc\n"))
}

func TestRunnerDir(t *testing.T) {
	t.Parallel()

	wd, err := os.Getwd()
	qt.Assert(t, qt.IsNil(err))
	for _, test := range []struct{ name, dir string }{
		{"Missing", "missing"},
		{"NotDir", "interp_test.go"},
		{"NotDirAbs", filepath.Join(wd, "interp_test.go")},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := interp.New(interp.Dir(test.dir))
			qt.Assert(t, qt.IsNotNil(err))
		})
	}
	t.Run("Relative", func(t *testing.T) {
		// On Windows, it's impossible to make a relative path from one
		// drive to another. Use the parent directory, as that's for
		// sure in the same drive as the current directory.
		rel := ".." + string(filepath.Separator)
		r, err := interp.New(interp.Dir(rel))
		qt.Assert(t, qt.IsNil(err))
		qt.Assert(t, qt.IsTrue(filepath.IsAbs(r.Dir)), qt.Commentf("%q", r.Dir))
	})
}

func TestRunnerIncremental(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, src, want string
		wantErr         error // from the last statement which ran
	}{
		{"Exit", "echo foo; false; echo bar; exit 0; echo baz", "foo\nbar\n", nil},
		{
			"ExitTrap", "trap 'echo bye' EXIT; echo a; echo b; exit 3; echo never",
			"a\nb\nbye\n", interp.ExitStatus(3),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			file := parse(t, nil, test.src)
			var b bytes.Buffer
			r, err := interp.New(interp.StdIO(nil, &b, &b))
			qt.Assert(t, qt.IsNil(err))
			ctx := runCtx(t)
			for _, stmt := range file.Stmts {
				err = r.Run(ctx, stmt)
				if _, ok := errors.AsType[interp.ExitStatus](err); !ok {
					qt.Assert(t, qt.IsNil(err))
				}
				if r.Exited() {
					break
				}
			}
			qt.Assert(t, qt.Equals(err, test.wantErr))
			qt.Assert(t, qt.Equals(b.String(), test.want))
		})
	}
}

// countOpen wraps [interp.DefaultOpenHandler] to count the files still open.
func countOpen(open *atomic.Int64) interp.OpenHandlerFunc {
	return func(ctx context.Context, path string, flags int, mode os.FileMode) (io.ReadWriteCloser, error) {
		f, err := interp.DefaultOpenHandler()(ctx, path, flags, mode)
		if err != nil {
			return nil, err
		}
		open.Add(1)
		return &countedFile{ReadWriteCloser: f, open: open}, nil
	}
}

type countedFile struct {
	io.ReadWriteCloser
	open *atomic.Int64
}

func (f *countedFile) Close() error {
	f.open.Add(-1)
	return f.ReadWriteCloser.Close()
}

func TestRunnerCloseKeptFiles(t *testing.T) {
	t.Parallel()

	// The files kept open by exec must be closed once the shell exits,
	// which is implied by running an entire file, or the subshell exits.
	tests := []string{
		"exec >a; echo foo",
		"exec >a 2>b <a; exec >c",
		"f() { exec >a; }; f",
		"exec >a; exit 3",
		"(exec >a; echo foo)",
		"{ exec >a; echo foo; } | read x",
		"x=$(exec >a; echo foo)",
		"read x < <(exec >a; echo foo)",
		"exec >a & wait",
	}
	for _, src := range tests {
		t.Run(src, func(t *testing.T) {
			skipIfUnsupported(t, src)
			t.Parallel()
			file := parse(t, nil, src)
			var open atomic.Int64
			r, err := interp.New(interp.Dir(t.TempDir()), interp.OpenHandler(countOpen(&open)))
			qt.Assert(t, qt.IsNil(err))
			ctx := runCtx(t)
			r.Run(ctx, file)
			qt.Assert(t, qt.Equals(open.Load(), 0))
		})
	}

	// Running statements incrementally keeps the files open until Reset.
	t.Run("Incremental", func(t *testing.T) {
		t.Parallel()
		file := parse(t, nil, "exec >a; echo foo")
		var open atomic.Int64
		r, err := interp.New(interp.Dir(t.TempDir()), interp.OpenHandler(countOpen(&open)))
		qt.Assert(t, qt.IsNil(err))
		ctx := runCtx(t)
		for _, stmt := range file.Stmts {
			qt.Assert(t, qt.IsNil(r.Run(ctx, stmt)))
		}
		qt.Assert(t, qt.Equals(open.Load(), 1))
		r.Reset()
		qt.Assert(t, qt.Equals(open.Load(), 0))
	})
}

func TestRunnerResetFields(t *testing.T) {
	t.Parallel()

	tdir := t.TempDir()
	logPath := filepath.Join(tdir, "log")
	logFile, err := os.Create(logPath)
	qt.Assert(t, qt.IsNil(err))
	defer logFile.Close()
	r, err := interp.New(
		interp.Params("-f", "--", "first", tdir, logPath),
		interp.Dir(tdir),
		interp.ExecHandlers(testExecHandler),
	)
	qt.Assert(t, qt.IsNil(err))
	// Check that using option funcs and Runner fields directly is still
	// kept by Reset.
	var stderr bytes.Buffer
	qt.Assert(t, qt.IsNil(interp.StdIO(nil, logFile, &stderr)(r)))
	r.Env = expand.ListEnviron(append(os.Environ(), "GLOBAL=foo")...)

	file := parse(t, nil, `
fail() { echo "$@" >&2; exit 1; }

[[ $# -eq 3 ]] || fail "Params did not set 3 arguments: $@"
[[ $1 == "first" ]] || fail "Params did not set \$1: $1"
[[ -o noglob ]] || fail "Params did not set -f (noglob)"
[[ "$PWD" == "$2" ]] || fail "Dir did not set \$PWD: $PWD"

# stdout should go into the log file, which is at $3
echo line1
echo line2
[[ "$(wc -l <$3)" == "2" ]] || fail "StdIO did not set stdout to the log file"

[[ "$GLOBAL" == "foo" ]] || fail "the Env field did not set \$GLOBAL: $GLOBAL"

# Change all of the above within the script. Reset should undo this.
set +f -- newargs
cd
exec >/dev/null 2>/dev/null
GLOBAL=
export GLOBAL=
`)
	ctx := runCtx(t)
	for i := range 3 {
		qt.Assert(t, qt.IsNil(r.Run(ctx, file)), qt.Commentf("run number %d: %s", i, &stderr))
		r.Reset()
		// empty the log file too
		qt.Assert(t, qt.IsNil(logFile.Truncate(0)))
		_, err := logFile.Seek(0, io.SeekStart)
		qt.Assert(t, qt.IsNil(err))
	}
}

func TestRunnerManyResets(t *testing.T) {
	t.Parallel()
	r, err := interp.New()
	qt.Assert(t, qt.IsNil(err))
	for range 5 {
		r.Reset()
	}
}

func TestRunnerFilename(t *testing.T) {
	t.Parallel()

	want := "f.sh\n"
	file, err := syntax.NewParser().Parse(strings.NewReader("echo $0"), "f.sh")
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(runOutput(t, file), want))
}

func TestRunnerEnvNoModify(t *testing.T) {
	t.Parallel()

	env := expand.ListEnviron("one=1", "two=2")
	file := parse(t, nil, `echo -n "$one $two; "; one=x; unset two`)

	var b bytes.Buffer
	r, err := interp.New(interp.Env(env), interp.StdIO(nil, &b, &b))
	qt.Assert(t, qt.IsNil(err))
	ctx := runCtx(t)
	for range 3 {
		r.Reset()
		qt.Assert(t, qt.IsNil(r.Run(ctx, file)))
	}
	qt.Assert(t, qt.Equals(b.String(), "1 2; 1 2; 1 2; "))
}

func TestRunnerASTNoModify(t *testing.T) {
	t.Parallel()

	file := parse(t, nil, "shopt -s expand_aliases; alias foo=echo\nfoo bar")
	printer := syntax.NewPrinter()
	var sb strings.Builder
	printer.Print(&sb, file)
	before := sb.String()

	qt.Assert(t, qt.Equals(runOutput(t, file), "bar\n"))

	sb.Reset()
	printer.Print(&sb, file)
	qt.Assert(t, qt.Equals(sb.String(), before))
}

func TestReadShouldNotPanicWithNilStdin(t *testing.T) {
	t.Parallel()

	qt.Assert(t, qt.Equals(runOutput(t, parse(t, nil, "read foobar")), "exit status 1"))
}

func TestRunnerVars(t *testing.T) {
	t.Parallel()

	r, err := interp.New()
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(r.Run(runCtx(t), parse(t, nil, "foo=updated; BAR=new"))))
	qt.Assert(t, qt.Equals(r.Vars["foo"].String(), "updated"))
}

func TestRunnerSubshell(t *testing.T) {
	t.Parallel()

	ctx := runCtx(t)
	run := func(r *interp.Runner, src string) {
		t.Helper()
		qt.Assert(t, qt.IsNil(r.Run(ctx, parse(t, nil, src))))
	}
	r1, err := interp.New()
	qt.Assert(t, qt.IsNil(err))
	r2 := r1.Subshell()
	run(r1, "PARENT=foo")
	run(r2, "CHILD=bar")
	qt.Assert(t, qt.Equals(r1.Vars["PARENT"].String(), "foo"))
	qt.Assert(t, qt.Equals(r2.Vars["CHILD"].String(), "bar"))

	r3 := r2.Subshell()
	run(r3, "CHILD=modified")
	qt.Assert(t, qt.Equals(r2.Vars["CHILD"].String(), "bar"))
	qt.Assert(t, qt.Equals(r3.Vars["CHILD"].String(), "modified"))

	// A copy starts with the variables of the original.
	r4 := r1.Subshell()
	qt.Assert(t, qt.Equals(r4.Vars["PARENT"].String(), "foo"))
}

// TestRunnerSubshellConcurrent checks that copies made via Subshell can run
// alongside the original, each modifying state which starts as a copy,
// as the race detector would otherwise catch.
func TestRunnerSubshellConcurrent(t *testing.T) {
	t.Parallel()

	r, err := interp.New(interp.Dir(t.TempDir()))
	qt.Assert(t, qt.IsNil(err))
	ctx := runCtx(t)
	setup := parse(t, nil, `shopt -s expand_aliases; alias a='echo alias'; f() { echo func; }
arr=(x y); declare -A assoc=([k]=v)`)
	qt.Assert(t, qt.IsNil(r.Run(ctx, setup)))

	file := parse(t, nil, `a; f; echo "${arr[*]}" "${assoc[k]}"
alias a='echo changed'; unalias a; f() { :; }; unset -f f
arr+=(z); assoc[k]=changed; cd ..; shopt -s nullglob; enable -n echo`)
	runners := []*interp.Runner{r}
	for range 4 {
		runners = append(runners, r.Subshell())
	}
	var wg sync.WaitGroup
	for _, r := range runners {
		wg.Go(func() {
			var b bytes.Buffer
			qt.Check(t, qt.IsNil(interp.StdIO(nil, &b, &b)(r)))
			qt.Check(t, qt.IsNil(r.Run(ctx, file)))
			qt.Check(t, qt.Equals(b.String(), "alias\nfunc\nx y v\n"))
			r.Reset()
		})
	}
	wg.Wait()
}

func TestRunnerSubshellReset(t *testing.T) {
	t.Parallel()

	tdir := t.TempDir()
	var b bytes.Buffer
	r, err := interp.New(
		interp.Env(expand.ListEnviron("FOO=bar")),
		interp.Dir(tdir),
		interp.Params("-f", "--", "arg"),
		interp.StdIO(strings.NewReader("input\n"), &b, &b),
	)
	qt.Assert(t, qt.IsNil(err))
	ctx := runCtx(t)
	err = r.Run(ctx, parse(t, nil, "cd ..; set +f -- changed; FOO=changed"))
	qt.Assert(t, qt.IsNil(err))

	sub := r.Subshell()
	qt.Assert(t, qt.IsNil(interp.StdIO(nil, io.Discard, io.Discard)(sub)))
	sub.Reset()
	err = sub.Run(ctx, parse(t, nil, `read line; echo "$PWD" $1 $FOO $line $([[ -o noglob ]] && echo noglob); nosuchcmd`))
	qt.Assert(t, qt.ErrorMatches(err, "exit status 127"))
	out, errOut, _ := strings.Cut(b.String(), "\n")
	qt.Assert(t, qt.Equals(out, tdir+" arg bar input noglob"))
	qt.Assert(t, qt.StringContains(errOut, "nosuchcmd"))
}

func TestRunnerDirAfterReset(t *testing.T) {
	t.Parallel()

	dir1, dir2 := t.TempDir(), t.TempDir()
	for _, path := range []string{filepath.Join(dir1, "one"), filepath.Join(dir2, "two")} {
		qt.Assert(t, qt.IsNil(os.WriteFile(path, nil, 0o666)))
	}
	var b bytes.Buffer
	r, err := interp.New(
		interp.Env(expand.ListEnviron()),
		interp.Dir(dir1),
		interp.StdIO(nil, &b, &b),
	)
	qt.Assert(t, qt.IsNil(err))
	file := parse(t, nil, `echo "$PWD" "$OLDPWD"; pwd; echo *; if [[ -e two ]]; then echo two exists; fi`)
	ctx := runCtx(t)
	run := func(r *interp.Runner) string {
		b.Reset()
		err := r.Run(ctx, file)
		qt.Assert(t, qt.IsNil(err))
		return b.String()
	}
	want1 := fmt.Sprintf("%s \n%s\none\n", dir1, dir1)
	want2 := fmt.Sprintf("%s %s\n%s\ntwo\ntwo exists\n", dir2, dir1, dir2)

	qt.Assert(t, qt.Equals(run(r), want1))

	sub := r.Subshell()
	qt.Assert(t, qt.IsNil(interp.Dir(dir2)(sub)))
	qt.Assert(t, qt.Equals(run(sub), want2))

	// A relative path is resolved against the current directory, like cd.
	rel, err := filepath.Rel(dir1, dir2)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(interp.Dir(rel)(r)))
	qt.Assert(t, qt.Equals(run(r), want2))

	// Reset restores the directory which the runner started with.
	r.Reset()
	qt.Assert(t, qt.Equals(run(r), want1))

	// A readonly PWD fails without changing directory.
	qt.Assert(t, qt.IsNil(r.Run(ctx, parse(t, nil, "readonly PWD"))))
	qt.Assert(t, qt.ErrorMatches(interp.Dir(dir2)(r), "PWD: readonly variable"))
	qt.Assert(t, qt.Equals(r.Dir, dir1))
}

func TestRunnerNonFileStdin(t *testing.T) {
	const src = "while read a; do echo $a; GOSH_CMD=print_ok $GOSH_PROG; done"
	skipIfUnsupported(t, src)
	t.Parallel()

	var cb concBuffer
	r, err := interp.New(interp.StdIO(strings.NewReader("a\nb\nc\n"), &cb, &cb))
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(r.Run(runCtx(t), parse(t, nil, src))))
	qt.Assert(t, qt.Equals(cb.String(), "a\nexec ok\nb\nexec ok\nc\nexec ok\n"))
}
