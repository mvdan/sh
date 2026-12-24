// Copyright (c) 2016, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

// shfmt formats shell programs.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	maybeio "github.com/google/renameio/v2/maybe"
	diffpkg "github.com/rogpeppe/go-internal/diff"
	"golang.org/x/term"
	"mvdan.cc/editorconfig"

	"mvdan.cc/sh/v3/fileutil"
	"mvdan.cc/sh/v3/syntax"
	"mvdan.cc/sh/v3/syntax/typedjson"
)

type boolStringValue string

func (b *boolStringValue) Set(val string) error {
	*b = boolStringValue(val)
	return nil
}

func (b *boolStringValue) String() string {
	return string(*b)
}
func (*boolStringValue) IsBoolFlag() bool { return true }

func boolStringVar(p *string, name string, value string, usage string) {
	*p = value
	flag.Var((*boolStringValue)(p), name, usage)
}

func langVariantVar(p *syntax.LangVariant, name string, value syntax.LangVariant, usage string) {
	*p = value
	flag.Var(p, name, usage)
}

type multiFlag[T any] struct {
	short string
	val   T
}

func flagVal[T any](short, long string, val T, register func(*T, string, T, string)) *multiFlag[T] {
	f := &multiFlag[T]{short, val}
	if short != "" {
		register(&f.val, short, val, "")
	}
	register(&f.val, long, val, "")
	return f
}

// formatFlags holds the names of the parser and printer flags as grouped in
// ./shfmt.1.scd; using any of them disables EditorConfig.
var formatFlags = make(map[string]bool)

// formatFlagVal is like [flagVal], but also records the flag in [formatFlags].
func formatFlagVal[T any](short, long string, val T, register func(*T, string, T, string)) *multiFlag[T] {
	formatFlags[short] = true
	formatFlags[long] = true
	return flagVal(short, long, val, register)
}

var (
	// Generic flags.
	versionFlag = flagVal("", "version", false, flag.BoolVar)
	list        = flagVal("l", "list", "false", boolStringVar)
	write       = flagVal("w", "write", false, flag.BoolVar)
	diff        = flagVal("d", "diff", false, flag.BoolVar)
	applyIgnore = flagVal("", "apply-ignore", false, flag.BoolVar)
	detect      = flagVal("", "detect", "default", flag.StringVar)
	filename    = flagVal("", "filename", "", flag.StringVar)

	// Parser flags.
	lang       = formatFlagVal("ln", "language-dialect", syntax.LangAuto, langVariantVar)
	posix      = formatFlagVal("p", "posix", false, flag.BoolVar)
	simplify   = formatFlagVal("s", "simplify", false, flag.BoolVar)
	expRecover = flagVal("", "exp.recover", 0, flag.IntVar)

	// Printer flags.
	indent      = formatFlagVal("i", "indent", 0, flag.UintVar)
	binNext     = formatFlagVal("bn", "binary-next-line", false, flag.BoolVar)
	caseIndent  = formatFlagVal("ci", "case-indent", false, flag.BoolVar)
	spaceRedirs = formatFlagVal("sr", "space-redirects", false, flag.BoolVar)
	keepPadding = formatFlagVal("kp", "keep-padding", false, flag.BoolVar)
	funcNext    = formatFlagVal("fn", "func-next-line", false, flag.BoolVar)
	blockNext   = formatFlagVal("bl", "block-next-line", false, flag.BoolVar)
	minify      = formatFlagVal("mn", "minify", false, flag.BoolVar)

	// Utility flags.
	find     = flagVal("f", "find", "false", boolStringVar)
	toJSON   = flagVal("tojson", "to-json", false, flag.BoolVar)
	fromJSON = flagVal("", "from-json", false, flag.BoolVar)

	// useEditorConfig will be false if any parser or printer flags were used.
	useEditorConfig = true

	parser            *syntax.Parser
	printer           *syntax.Printer
	readBuf, writeBuf bytes.Buffer
	color             bool

	// Linux reads at most 256 bytes of a shebang line.
	shebangBuf [256]byte
)

func main() {
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shfmt [flags] [path ...]

shfmt formats shell programs. If the only argument is a dash ('-') or no
arguments are given, standard input will be used, unless it is a terminal.
If a given path is a directory, all shell scripts found under that directory
will be used.

  --version  show version and exit

  -l[=0], --list[=0]  error with a list of files whose formatting differs from shfmt;
                      paths are separated by a newline or a null character if -l=0
  -w,     --write     write result to file instead of stdout
  -d,     --diff      error with a diff when the formatting differs
  --apply-ignore      always apply EditorConfig ignore rules
  --detect str        how to detect shell files when walking: default, exec, or all
  --filename str      provide a name for the standard input file

Parser options:

  -ln, --language-dialect str  bash/posix/mksh/bats/zsh, default "auto"
  -p,  --posix                 shorthand for -ln=posix
  -s,  --simplify              simplify the code

Printer options:

  -i,  --indent uint       0 for tabs (default), >0 for number of spaces
  -bn, --binary-next-line  binary ops like && and | may start a line
  -ci, --case-indent       switch cases will be indented
  -sr, --space-redirects   redirect operators will be followed by a space
  -kp, --keep-padding      keep column alignment paddings
  -fn, --func-next-line    function opening braces are placed on a separate line (deprecated; use -bl)
  -bl, --block-next-line   function '{', 'then', and 'do' are placed on a separate line in multi-line blocks
  -mn, --minify             minify the code to reduce its size (implies -s)

Utilities:

  -f[=0], --find[=0]  recursively find all shell files of any dialect and print the paths;
                      paths are separated by a newline or a null character if -f=0
  --to-json           print syntax tree to stdout as a typed JSON
  --from-json         read syntax tree from stdin as a typed JSON

Formatting options can also be read from EditorConfig files; see 'man shfmt'
for a detailed description of the tool's behavior.
For more information and to report bugs, see https://github.com/mvdan/sh.
`)
	}
	flag.Parse()

	if versionFlag.val {
		version := "(unknown)"
		if info, ok := debug.ReadBuildInfo(); ok {
			mod := &info.Main
			if mod.Replace != nil {
				mod = mod.Replace
			}
			version = mod.Version
		}
		fmt.Println(version)
		return
	}
	if posix.val && lang.val != syntax.LangAuto {
		fmt.Fprintf(os.Stderr, "-p and -ln=lang cannot coexist\n")
		os.Exit(1)
	}
	if funcNext.val && blockNext.val {
		fmt.Fprintf(os.Stderr, "-fn and -bl cannot coexist; note that -fn is deprecated\n")
		os.Exit(1)
	}
	if list.val != "true" && list.val != "false" && list.val != "0" {
		fmt.Fprintf(os.Stderr, "only -l and -l=0 allowed\n")
		os.Exit(1)
	}
	if find.val != "true" && find.val != "false" && find.val != "0" {
		fmt.Fprintf(os.Stderr, "only -f and -f=0 allowed\n")
		os.Exit(1)
	}
	switch detect.val {
	case "default", "exec", "all":
	default:
		fmt.Fprintf(os.Stderr, "--detect only allows default, exec, or all\n")
		os.Exit(1)
	}
	simplify.val = simplify.val || minify.val
	flag.Visit(func(f *flag.Flag) {
		if formatFlags[f.Name] {
			useEditorConfig = false
		}
	})
	parser = syntax.NewParser(syntax.KeepComments(true), syntax.RecoverErrors(expRecover.val))
	printer = syntax.NewPrinter(syntax.Minify(minify.val))

	if !useEditorConfig {
		if posix.val {
			// -p equals -ln=posix
			lang.val = syntax.LangPOSIX
		}

		syntax.Indent(indent.val)(printer)
		syntax.BinaryNextLine(binNext.val)(printer)
		syntax.SwitchCaseIndent(caseIndent.val)(printer)
		syntax.SpaceRedirects(spaceRedirs.val)(printer)
		syntax.KeepPadding(keepPadding.val)(printer)
		syntax.FunctionNextLine(funcNext.val)(printer)
		syntax.BlockNextLine(blockNext.val)(printer)
	}

	// Decide whether or not to use color for the diff output,
	// as described in shfmt.1.scd.
	color = os.Getenv("FORCE_COLOR") != "" || (os.Getenv("NO_COLOR") == "" &&
		os.Getenv("TERM") != "dumb" && term.IsTerminal(int(os.Stdout.Fd())))
	// Like jq, show the usage text rather than reading standard input
	// when no arguments are given and stdin is a terminal,
	// as otherwise new users are confused by shfmt seemingly hanging forever.
	// An explicit dash still reads stdin, even from a terminal.
	if flag.NArg() == 0 && term.IsTerminal(int(os.Stdin.Fd())) {
		flag.Usage()
		os.Exit(2)
	}
	if flag.NArg() == 0 || (flag.NArg() == 1 && flag.Arg(0) == "-") {
		name := "<standard input>"
		if toJSON.val {
			name = "" // the default is not useful there
		}
		if filename.val != "" {
			name = filename.val
		}
		if err := formatStdin(name); err != nil {
			if err != errFormattingDiffers {
				fmt.Fprintln(os.Stderr, err)
			}
			os.Exit(1)
		}
		return
	}
	if filename.val != "" {
		fmt.Fprintln(os.Stderr, "-filename can only be used with stdin")
		os.Exit(1)
	}
	if toJSON.val {
		fmt.Fprintln(os.Stderr, "--to-json can only be used with stdin")
		os.Exit(1)
	}
	if fromJSON.val {
		fmt.Fprintln(os.Stderr, "--from-json can only be used with stdin")
		os.Exit(1)
	}
	status := 0
	for _, path := range flag.Args() {
		explicit := true
		if err := filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
			defer func() { explicit = false }()
			if err != nil {
				return err
			}
			if entry.IsDir() && vcsDir.MatchString(entry.Name()) {
				return filepath.SkipDir
			}
			// If the path is not an explicit arg, or if --apply-ignore is set,
			// we find and apply EditorConfig ignore rules.
			obeyIgnore := !explicit || applyIgnore.val
			if obeyIgnore {
				// We don't know the language variant at this point yet, as we are walking directories
				// and we first want to tell if we should skip a path entirely.
				// formatPath checks again with sections like [[bash]] once it knows the variant.
				//
				// TODO: Should there be a way to explicitly turn off ignore rules when walking?
				// Perhaps swapping the default to --apply-ignore=auto and allowing --apply-ignore=false?
				// I don't imagine it's a particularly useful scenario for now.
				ignore, err := ecIgnore(path, syntax.LangAuto)
				if err != nil {
					return err
				}
				if ignore {
					if entry.IsDir() {
						return filepath.SkipDir
					} else {
						return nil
					}
				}
			}
			conf := fileutil.ConfIsScript
			// If the path is an explicit arg and it points to a symlink,
			// resolve that symlink so that we don't try to format non-regular files.
			if explicit && entry.Type()&fs.ModeSymlink != 0 {
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				entry = fs.FileInfoToDirEntry(info)
			}
			// If the path is not an explicit arg, or it's not regular, or --find is set,
			// then we check for extensions and shebangs.
			if !explicit || !entry.Type().IsRegular() || find.val != "false" {
				conf = fileutil.CouldBeScript2(entry)
				// A regular file discarded for its non-shell extension may
				// still have its shebang read, depending on --detect.
				if conf == fileutil.ConfNotScript && entry.Type().IsRegular() && entry.Name()[0] != '.' {
					switch detect.val {
					case "exec":
						info, err := entry.Info()
						if err != nil {
							return err
						}
						if info.Mode()&0o111 != 0 {
							conf = fileutil.ConfIfShebang
						}
					case "all":
						conf = fileutil.ConfIfShebang
					}
				}
				if conf == fileutil.ConfNotScript {
					return nil
				}
			}
			err = formatPath(path, conf == fileutil.ConfIfShebang, obeyIgnore)
			if err == errFormattingDiffers {
				status = 1
				err = nil
			} else if err != nil {
				fmt.Fprintln(os.Stderr, err)
				status = 1
			}
			return nil
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			status = 1
		}
	}
	os.Exit(status)
}

var vcsDir = regexp.MustCompile(`^\.(git|svn|hg)$`)

var errFormattingDiffers = errors.New("")

func formatStdin(name string) error {
	if write.val {
		return fmt.Errorf("-w cannot be used on standard input")
	}
	src, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	l := fileLang(name)
	if l == syntax.LangAuto {
		l = langFromShebang(fileutil.Shebang(src))
	}
	if applyIgnore.val {
		ignore, err := ecIgnore(name, l)
		if err != nil {
			return err
		}
		if ignore {
			return nil
		}
	}
	return formatBytes(src, name, l)
}

// fileLang returns the language variant from the file name,
// or [syntax.LangAuto] if it must be detected via [langFromShebang].
// Any -ln flag is applied later, by [formatBytes].
func fileLang(name string) syntax.LangVariant {
	// Detect shell config files, which typically have no extension nor shebang.
	// Note that these are not matched by [fileutil.CouldBeScript2],
	// because these files are typically not part of source code projects,
	// so finding these files when formatting entire directories is unnecessary.
	switch strings.TrimPrefix(filepath.Base(name), ".") {
	case "bash_profile", "bashrc", "bash_logout":
		// Same as the usual fallback, but we can avoid trying to read a shebang.
		return syntax.LangBash
	case "zshenv", "zprofile", "zshrc", "zlogin", "zlogout":
		return syntax.LangZsh
	}

	l := syntax.LangAuto // fallback when none is found
	if ext := strings.TrimPrefix(filepath.Ext(name), "."); ext != "sh" {
		// Note that ".sh" doesn't mean it's POSIX Shell for sure.
		// A shebang in the file contents could say Bash or some other POSIX-like shell.
		l.Set(ext)
	}
	return l
}

// langFromShebang parses a [fileutil.Shebang] result, falling back to bash.
func langFromShebang(shebang string) syntax.LangVariant {
	var l syntax.LangVariant
	if err := l.Set(shebang); err != nil {
		return syntax.LangBash
	}
	return l
}

var ecQuery = editorconfig.Query{
	FileCache:   make(map[string]*editorconfig.File),
	RegexpCache: make(map[string]*regexp.Regexp),
}

// fallbackEditorConfig loads the user's fallback EditorConfig file, if any.
var fallbackEditorConfig = sync.OnceValues(func() (*editorconfig.File, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		// e.g. $HOME is unset or $XDG_CONFIG_HOME is relative;
		// skip the fallback rather than failing for every file.
		return nil, nil
	}
	path := filepath.Join(dir, "shfmt", "editorconfig")
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	file, err := editorconfig.Parse(f)
	if err != nil {
		return nil, err
	}
	// The file has no directory of its own for slashes to be relative to.
	for _, section := range file.Sections {
		if strings.Contains(section.Name, "/") {
			return nil, fmt.Errorf("%s: section [%s] must not contain a slash", path, section.Name)
		}
	}
	return file, nil
})

// ecIgnore reports whether EditorConfig sets ignore=true for path in language l,
// matching the same sections as [formatBytes].
func ecIgnore(path string, l syntax.LangVariant) (bool, error) {
	props, err := ecFind(path, editorConfigLangs(l))
	if err != nil {
		return false, err
	}
	return props.Get("ignore") == "true", nil
}

// ecFind is like [editorconfig.Query.Find] with [ecQuery],
// but properties left unset are taken from [fallbackEditorConfig],
// even past an EditorConfig file with root=true.
func ecFind(path string, langs []string) (editorconfig.Section, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return editorconfig.Section{}, err
	}
	props, err := ecQuery.Find(abs, langs)
	if err != nil {
		return props, err
	}
	addNewerProps(&props)
	fallback, err := fallbackEditorConfig()
	if fallback == nil || err != nil {
		return props, err
	}
	// The fallback file's patterns have no slashes, so they only match base names.
	fallbackProps := fallback.Filter(filepath.Base(abs), langs, ecQuery.RegexpCache)
	addNewerProps(&fallbackProps)
	props.Add(fallbackProps.Properties...)
	return props, nil
}

func propsOptions(lang syntax.LangVariant, props editorconfig.Section) (_ syntax.LangVariant, validLang bool) {
	// If language_dialect is set to a valid string, it will take precedence.
	// Just like when it is unset, "auto" keeps the detected language.
	propLang := syntax.LangAuto
	propLang.Set(props.Get("language_dialect"))
	if propLang != syntax.LangAuto {
		lang, validLang = propLang, true
	}
	syntax.Variant(lang)(parser)

	size := uint(0)
	if props.Get("indent_style") == "space" {
		size = 8
		if n := props.IndentSize(); n > 0 {
			size = uint(n)
		}
	}
	syntax.Indent(size)(printer)

	syntax.BinaryNextLine(props.Get("binary_next_line") == "true")(printer)
	syntax.SwitchCaseIndent(props.Get("case_indent") == "true")(printer)
	syntax.SpaceRedirects(props.Get("space_redirects") == "true")(printer)
	syntax.KeepPadding(props.Get("keep_padding") == "true")(printer)
	syntax.FunctionNextLine(props.Get("function_next_line") == "true")(printer)
	syntax.BlockNextLine(props.Get("block_next_line") == "true")(printer)

	minify.val = props.Get("minify") == "true"
	syntax.Minify(minify.val)(printer)
	// Note that --simplify is not actually a parser option, so we use a global var.
	// Just like the CLI flags, minify=true implies simplify=true.
	simplify.val = minify.val || props.Get("simplify") == "true"

	return lang, validLang
}

// addNewerProps sets properties named after their command line flags
// from their older spellings, which remain supported, if not already set.
func addNewerProps(props *editorconfig.Section) {
	for _, names := range [][2]string{
		{"shell_variant", "language_dialect"},
		{"switch_case_indent", "case_indent"},
	} {
		if prop := props.Lookup(names[0]); prop != nil {
			props.Add(editorconfig.Property{Name: names[1], Value: prop.Value})
		}
	}
}

func formatPath(path string, checkShebang, obeyIgnore bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	l := fileLang(path)
	shebangForAuto := l == syntax.LangAuto
	readBuf.Reset()
	if checkShebang || shebangForAuto {
		n, err := io.ReadAtLeast(f, shebangBuf[:], len("#!/bin/sh"))
		switch {
		case !checkShebang:
			// only wanted the shebang for LangAuto
		case err == io.EOF, errors.Is(err, io.ErrUnexpectedEOF):
			return nil // too short to have a shebang
		case err != nil:
			return err // some other read error
		}
		shebangLang := fileutil.Shebang(shebangBuf[:n])
		if checkShebang && shebangLang == "" {
			return nil // not a shell script
		}
		if shebangForAuto {
			l = langFromShebang(shebangLang)
		}
		readBuf.Write(shebangBuf[:n])
	}
	if obeyIgnore {
		ignore, err := ecIgnore(path, l)
		if err != nil {
			return err
		}
		if ignore {
			return nil
		}
	}
	if find.val != "false" {
		printPath(path, find.val)
		return nil
	}
	if _, err := readBuf.ReadFrom(f); err != nil {
		return err
	}
	f.Close()
	return formatBytes(readBuf.Bytes(), path, l)
}

// printPath prints a path according to the value of --list or --find.
func printPath(path, mode string) {
	switch mode {
	case "true":
		fmt.Println(path)
	case "0":
		fmt.Print(path + "\x00")
	}
}

func editorConfigLangs(l syntax.LangVariant) []string {
	// All known shells match [[shell]].
	// As a special case, bash and the bash-like bats also match [[bash]],
	// and zsh also matches [[zsh]].
	// We can later consider others like [[mksh]] or [[posix-shell]],
	// just consider what list of languages the EditorConfig spec might eventually use.
	switch l {
	case syntax.LangBash, syntax.LangBats:
		return []string{"shell", "bash"}
	case syntax.LangZsh:
		return []string{"shell", "zsh"}
	case syntax.LangPOSIX, syntax.LangMirBSDKorn, syntax.LangAuto:
		return []string{"shell"}
	}
	return nil
}

// dropComments removes the comments which could keep [syntax.Simplify] from
// removing subshells and parentheses, as minifying does not print them.
// A comment at the very start is kept, as it may be a shebang.
func dropComments(node syntax.Node) {
	for node := range syntax.Preorder(node) {
		switch node := node.(type) {
		case *syntax.Stmt:
			node.Comments = slices.DeleteFunc(node.Comments, func(c syntax.Comment) bool {
				return c.Pos().Offset() > 0
			})
		case *syntax.Subshell:
			node.Last = nil
		}
	}
}

func formatBytes(src []byte, path string, l syntax.LangVariant) error {
	fileLangFromEditorConfig := false
	if useEditorConfig {
		props, err := ecFind(path, editorConfigLangs(l))
		if err != nil {
			return err
		}
		l, fileLangFromEditorConfig = propsOptions(l, props)
	} else {
		if lang.val != syntax.LangAuto {
			l = lang.val
		}
		syntax.Variant(l)(parser)
	}
	var node syntax.Node
	var err error
	if fromJSON.val {
		node, err = typedjson.Decode(bytes.NewReader(src))
		if err != nil {
			return err
		}
	} else {
		node, err = parser.Parse(bytes.NewReader(src), path)
		if err != nil {
			if s, ok := err.(syntax.LangError); ok && lang.val == syntax.LangAuto {
				if fileLangFromEditorConfig {
					return fmt.Errorf("%w (parsed as %s via EditorConfig)", s, l)
				}
				return fmt.Errorf("%w (parsed as %s via -%s=%s)", s, l, lang.short, lang.val)
			}
			return err
		}
	}
	// Note that --simplify is treated as a parser option as it happens
	// immediately after parsing, even if it's not a [syntax.ParserOption] today.
	if simplify.val {
		if minify.val && !toJSON.val {
			dropComments(node)
		}
		syntax.Simplify(node)
	}
	if toJSON.val {
		// must be standard input; fine to return
		return typedjson.EncodeOptions{Indent: "\t"}.Encode(os.Stdout, node)
	}
	writeBuf.Reset()
	if err := printer.Print(&writeBuf, node); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	res := writeBuf.Bytes()
	if !bytes.Equal(src, res) {
		printPath(path, list.val)
		if write.val {
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("refusing to atomically replace %q with a regular file as it is not one already", path)
			}
			perm := info.Mode().Perm()
			// TODO: support atomic writes on Windows?
			if err := maybeio.WriteFile(path, res, perm); err != nil {
				return err
			}
		}
		if diff.val {
			diffBytes := diffpkg.Diff(path+".orig", src, path, res)
			if !color {
				os.Stdout.Write(diffBytes)
				return errFormattingDiffers
			}
			// The first three lines are the header with the filenames, including --- and +++,
			// and are marked in bold.
			current := terminalBold
			os.Stdout.WriteString(current)
			for i, line := range bytes.SplitAfter(diffBytes, []byte("\n")) {
				last := current
				switch {
				case i < 3: // the first three lines are bold
				case bytes.HasPrefix(line, []byte("@@")):
					current = terminalCyan
				case bytes.HasPrefix(line, []byte("-")):
					current = terminalRed
				case bytes.HasPrefix(line, []byte("+")):
					current = terminalGreen
				default:
					current = terminalReset
				}
				if current != last {
					os.Stdout.WriteString(current)
				}
				os.Stdout.Write(line)
			}
			return errFormattingDiffers
		}
		if list.val != "false" {
			return errFormattingDiffers
		}
	}
	if list.val == "false" && !write.val && !diff.val {
		os.Stdout.Write(res)
	}
	return nil
}

const (
	terminalGreen = "\u001b[32m"
	terminalRed   = "\u001b[31m"
	terminalCyan  = "\u001b[36m"
	terminalReset = "\u001b[0m"
	terminalBold  = "\u001b[1m"
)
