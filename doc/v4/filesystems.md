# Filesystems as io/fs

One `fs.FS` option replaces the open, stat, read directory, and access
handlers, so that a sandbox or a virtual filesystem is written once, as a
value which works without an interpreter. Reading is plain `io/fs`, while
writing and access checks are optional interfaces. The shell gives the
filesystem `fs.ValidPath` names, resolves `..` like the kernel does, and
prints file errors like Bash does.

## One filesystem option

**Today.** v3 has a handler per operation: `OpenHandler`, `StatHandler`,
`ReadDirHandler`, `ReadDirHandler2`, and `AccessHandler`. Each is set on
its own, yet they are customized together in practice.

**Change.** Replace them with a single `fs.FS` option (#630).
`ProcSubstHandler` stays separate. A filesystem value has three advantages
over handlers:

- It composes by embedding one implementation in another and overriding
  some methods, without a middleware chain per operation.
- It can be written, wrapped, and tested without an interpreter.
- The same value can be given to `expand.Config`.

As a draft:

```go
// Among the Runner options:
//
//	// FS is the filesystem which the shell reads and writes files with,
//	// such as in redirections, globbing, test, cd, and source.
//	// Writing requires [WriteFS]. If nil, the OS is used.
//	FS fs.FS

// WriteFS is a filesystem which can open files for writing and create
// them. Its OpenFile mirrors that of fsx.WriteFS.
type WriteFS interface {
	fs.FS
	OpenFile(name string, flag int, perm fs.FileMode) (interface {
		fs.File
		io.Writer
	}, error)
}

// AccessFS is a filesystem which checks permissions like access(2).
// The mode is any of the bits 0o4 to read, 0o2 to write, and 0o1 to
// execute or search, or zero to check that the file exists.
type AccessFS interface {
	fs.FS
	Access(name string, mode fs.FileMode) error
}

// FSName maps an absolute shell path without ".." elements
// to a name for a filesystem, as per [fs.ValidPath].
// dir reports a trailing slash, which only a directory satisfies.
func FSName(path string) (name string, dir bool, err error)
```

A shell which reads from a virtual filesystem and cannot write. In v3:

```go
fsys := fstest.MapFS{"etc/motd": {Data: []byte("hi\n")}}
r, err := interp.New(
	interp.OpenHandler(func(
		ctx context.Context, path string, flag int, perm os.FileMode,
	) (io.ReadWriteCloser, error) {
		if flag != os.O_RDONLY {
			return nil, &fs.PathError{
				Op: "open", Path: path, Err: fs.ErrPermission,
			}
		}
		// name joins a relative path with the current directory
		// from HandlerCtx, and strips the leading slash.
		f, err := fsys.Open(name(ctx, path))
		if err != nil {
			return nil, err
		}
		return readOnly{f}, nil // adds a failing Write to an fs.File
	}),
	interp.StatHandler(stat),        // fs.Stat(fsys, name(ctx, path))
	interp.ReadDirHandler2(readDir), // fs.ReadDir(fsys, name(ctx, path))
	interp.AccessHandler(access),    // the same fs.Stat, for its error
)
```

In v4:

```go
r, err := interp.New(&interp.Options{
	FS: fstest.MapFS{"etc/motd": {Data: []byte("hi\n")}},
})
```

- **What it covers.** A filesystem of any kind, confined or virtual, only
  covers the file access done by the shell itself and by middlewares which
  use it: redirections, globbing, `test`, `cd`, `source`, and so on.
  External programs are not confined by it, so a sandbox must restrict the
  exec handlers as well. Document this on the option.
- **Reading** is plain `io/fs`, via `fs.Stat`, `fs.ReadDir`, and
  `fs.ReadLinkFS` for `Lstat`, with `fs.DirEntry`, `fs.FileInfo`, and
  `fs.FileMode`. Any `fs.FS`, such as `os.DirFS` or `fstest.MapFS`, then
  works for scripts which only read.
- **Writing** needs `WriteFS`, an optional interface found by type
  assertion, like those of
  [`charm.land/turtle/fsx`](https://pkg.go.dev/charm.land/turtle/fsx),
  which it follows. A redirection which creates or writes a file, such as
  `>`, `>>`, or `<>`, fails without it like on a read-only mount. The
  shell itself needs nothing else from `fsx`; utilities like `mkdir` and
  `rm` are programs. See [The dependency on fsx](#the-dependency-on-fsx).
- **Middlewares** get the same value in a new `HandlerContext.FS` field, so
  that they read and write files where the shell does.
- **The default** is the OS, rooted at `/`, and is our own, about a hundred
  lines over `os`. `fsx.SystemFS` cannot be it, as it takes OS paths rather
  than the names described in [Names](#names).
- **Files which never reach it.** The interpreter resolves `/dev/stdin`,
  `/dev/stdout`, `/dev/stderr`, and `/dev/fd/N` in redirections to its own
  streams, like Bash does where the OS lacks those files. It also opens
  `/dev/null` itself, as Windows and virtual filesystems lack one. v3
  already does both.

What the design cannot do is in [Known limitations](#known-limitations).

## Names

**Today.** v3 gives its open handler the path as the shell has it, which
may be relative to the current directory, and leaves the handler to join
and clean it.

**Change.** Names given to the filesystem follow `fs.ValidPath`, so the
filesystem is rooted at `/`. They are mapped from the shell's absolute
paths, described in
[Paths and variable names on Windows](platforms.md#paths-and-variable-names-on-windows).
Before calling the filesystem, the interpreter joins a relative path with
the current directory and resolves `..`, which `fs.ValidPath` rejects. The
mapping is exported as `FSName`, so that middlewares name files the same
way:

| Shell path | Name | Notes |
| --- | --- | --- |
| `/` | `.` | |
| `/usr/bin/x`, `//usr///bin/./x` | `usr/bin/x` | on Windows, `//` starts a UNC path |
| `/usr/bin/`, `/usr/bin/.` | `usr/bin` | must be a directory |
| `C:/`, `c:\` | `C:` | the volume is the first element |
| `C:\foo\bar` | `C:/foo/bar` | |
| `//srv/share/x` | `\\srv/share/x` | no file name holds a backslash |
| `/foo` on Windows | `foo` | the current volume |
| `C:foo`, `//srv`, `C:/f/a:b` | invalid | |

- **A trailing slash** is dropped from the name, but the interpreter
  remembers it, as only a directory satisfies it in Bash. With a regular
  file `file` and a symlink `link` to a directory:

  | Script | Bash | v3 |
  | --- | --- | --- |
  | `test -e file/` | false | true |
  | `test -L link/` | false, as it follows the link | true |
  | `echo x >new/` | fails with "Is a directory" | creates `new` |

- **Windows volumes** have no clean names. The root of a volume, `C:/`,
  maps to the name `C:`. Windows reads that as the current directory on
  drive `C`, so the default filesystem turns it into `C:\`. UNC paths
  start with empty elements, which `fs.ValidPath` rejects, hence `\\srv`
  as the first element.
- **Backslashes and colons** within elements are accepted by
  `fs.ValidPath`, but Windows treats them as separators and volume
  markers. Backslashes become separators before mapping, and a colon past
  the volume is invalid.

## Resolving `..`

**Today.** Bash leaves `..` to the kernel, where `link/..` is the parent of
the link's target. Only `cd` without `-P` removes `..` as text, after
checking that what it removes is a directory. v3 cleans every relative
path, and every path given to `test` and `cd`, as text and without that
check. With a symlink `link` to the directory `real/inner`, and no
`missing`:

| Script | Bash | v3 |
| --- | --- | --- |
| `cat <link/../file` | reads `real/file` | reads `file` |
| `cat <missing/../file` | No such file or directory | reads `file` |
| `test -e missing/../file` | false | true |
| `cd missing/..` | No such file or directory | succeeds |
| `cd link/..` | stays in the directory holding `link` | the same |
| `cd -P link/..` | changes to `real` | fails, as there is no `-P` |

**Change.** Resolve `..` like the kernel, other than for `cd` without `-P`:

- For each `..`, one `Lstat` of the element which it removes.
- For each symlink found, a `ReadLink` and one more `Lstat`, failing with
  `ELOOP` past forty links.
- Without `fs.ReadLinkFS`, check that the removed element is a directory.

Paths without `..` cost nothing, as the filesystem follows other links
itself. A symlink changed between the check and the operation cannot
escape a confined filesystem, which still enforces the final name. This
needs no breaking change, so it
[lands in v3 first](../plan-v4.md#changes-to-land-in-v3).

## Access checks

**Today.** v3 has an `AccessHandler`, whose default asks the OS on Unix
and reads the mode bits elsewhere. Neither `io/fs` nor `fsx` has
`access(2)`. Deriving the answer to `test -r` and friends from the mode
bits is wrong for root, with ACLs, on read-only mounts, and on Windows,
which has no executable bit.

**Change.** `AccessFS` is an optional interface of our own. Its mode is
plain `fs.FileMode` bits, so that a filesystem outside this module
implements it with standard types alone. The default filesystem asks the
OS. Others fall back to the owner's mode bits, and cannot be written to
without `WriteFS`.

## Error messages

**Today.** Bash prints the word from the script and the C library's text.
v3 prints Go's error, which holds the path given to the OS and a text in
lower case. With a regular file `file` and a directory `dir`, in the
directory `/cur`:

| Script | Bash | v3 |
| --- | --- | --- |
| `cat </p` | `/p: No such file or directory` | `open /p: no such file or directory` |
| `cat <file/x` | `file/x: Not a directory` | `open /cur/file/x: not a directory` |
| `echo x >dir` | `dir: Is a directory` | `open /cur/dir: is a directory` |

A virtual filesystem returns sentinel errors with yet another text, such
as `file does not exist`.

**Change.** Print the script's word, never the path in an `*fs.PathError`,
which is the filesystem's name. Follow it with the text for the first
match of:

1. a `syscall.Errno`, capitalized, which on Linux matches glibc for every
   value but `EHWPOISON`. It goes first, as `ENOTEMPTY` is also
   `fs.ErrExist`;
2. `fs.ErrNotExist`, `fs.ErrExist`, `fs.ErrPermission`, `fs.ErrInvalid`,
   and `fsx.ErrNotEmpty`, with the text of `ENOENT`, `EEXIST`, `EACCES`,
   `EINVAL`, and `ENOTEMPTY`;
3. the innermost error.

This needs no breaking change either, so it
[lands in v3 first](../plan-v4.md#changes-to-land-in-v3).

## The dependency on fsx

`WriteFS` follows `fsx` rather than being an interface of our own, as v3's
handlers were, for three reasons:

- **The standard library will not provide writes.** The proposal for
  writable `io/fs` interfaces, golang/go#45757, was declined in 2023. We
  tried an `io/fs`-based handler set in #799, and gave up for lack of
  writes and of absolute Windows paths, golang/go#44279. `fsx` fills the
  first gap while staying an `fs.FS`, and [Names](#names) the second.
- **The Go coreutils already take an `fsx.FS`.** They are in
  `charm.land/turtle/coreutils`, and `shcoreutils` plugs them into `interp`
  as an exec middleware (#93). With one filesystem type, a sandbox gives
  the shell and its Go coreutils the same confined filesystem value, so
  `echo x >f` and `cp f g` are confined alike.
- **`fsx` ships the implementations we would otherwise have to.** Those
  are `RootFS`, confined via an `*os.Root`, and `MemoryFS`, for tests and
  virtual filesystems. `RootFS` inherits the limits of `os.Root`. It
  rejects every symlink with an absolute target, such as `/dev/stdin` on
  Linux, even when the root is `/`, so it cannot back an unconfined shell.
  It also needs one root per Windows volume.

Whether v4 imports `fsx` depends on how `fsx` declares its `File` type:

- **As `fsx` stands**, an implementation's `OpenFile` must return exactly
  `fsx.File` for a type assertion to match, as Go method signatures must be
  identical. Importing `fsx` ties v4 to its major version, which is still
  v0, and to the Go version which its `go.mod` requires.
- **If `fsx` declares `File` as an alias** of the interface literal with
  `fs.File` and `io.Writer`, its implementations satisfy the `WriteFS`
  drafted in [One filesystem option](#one-filesystem-option), and we do
  not import `fsx` at all.
- **Failing that**, import it once it reaches v1, or have our `OpenFile`
  return an `io.ReadWriteCloser` like v3's handler, with an adapter in
  `shcoreutils`.

What to ask of its maintainers is in
[Appendix: requests for fsx](#appendix-requests-for-fsx).

## Known limitations

None of these block the design.

- **Concurrent use.** Implementations must be safe for concurrent use, as
  pipelines and background subshells share their `Runner`'s filesystem
  from several goroutines. `MemoryFS` is a plain map without locking, so
  `echo a >x & echo b >y` races on it.
- **No context.** A blocking operation cannot be cancelled, such as
  opening a FIFO which has no writer or a file on a hung network
  filesystem. The interpreter checks for cancellation between operations.
  Of the downstream open handlers read, one passes its context on and none
  watches it, and neither does v3's default.
- **No `HandlerContext`.** A filesystem cannot tell which position in the
  script caused an operation, as audit logging in a sandbox would want,
  nor which `Runner` or subshell is calling. A filesystem which must
  differ per `Runner` needs a value per `Runner`, and subshells share
  their parent's. The other uses which downstream file handlers make of
  theirs are covered, as the interpreter now does them first: joining a
  relative path with the current directory, and serving `/dev/stdout` and
  `/dev/null`. One addition makes up for some of the loss: a filesystem
  error which wraps a fatal `ExitError` halts the shell, as a downstream
  sandbox does from its open handler on a policy violation.
- **External programs see pipes.** A file opened through a virtual
  filesystem is not an `*os.File`. When it is redirected to an external
  program, `os/exec` copies it through a pipe, so the program cannot seek
  it nor stat its size. This is the same as v3 with a custom open handler,
  and the default filesystem returns `*os.File`.
- **External programs run on the OS.** They run in an OS directory, which
  a virtual filesystem's current directory may not be. `LookPathDir` finds
  them in the `Runner`'s filesystem rather than via `os.Stat`, but the OS
  starts them. With a confined or virtual filesystem, the last exec
  handler then finds no program via `PATH`, or starts whatever the OS has
  at the same path; see [Open questions](#open-questions).
- **Umask applied twice.** The interpreter applies its own umask, which
  starts at `022`, before calling `OpenFile`. For the default filesystem,
  the kernel applies the process umask on top, as in v3, while `MemoryFS`
  only gets ours. It only shows when the two differ. Document it, as
  setting the mode again after creating each file costs a system call.

## Appendix: requests for fsx

To ask of the `fsx` and turtle maintainers, checked against `fsx` v0.3.0,
whose `go.mod` requires Go 1.26.8:

- declare `File` as an alias of its interface literal;
- have every implementation, and the coreutils, take `fs.ValidPath` names.
  `MemoryFS` and `RootFS` do, while `SystemFS` takes OS paths, and the
  coreutils pass absolute slash paths whenever a working directory is set,
  which only `SystemFS` accepts;
- take the filesystem from `HandlerContext` in `shcoreutils`, which always
  builds one of its own on the OS today;
- make `MemoryFS` safe for concurrent use, writes to open files included;
- return `syscall.ENOTDIR`, `EISDIR`, and `ELOOP` rather than unexported
  errors, so that messages match; `fstest.MapFS` has the same gap, as
  `file/x` is a plain `fs.ErrNotExist` there;
- implement `Access` in their filesystems, and use it in `test`;
- export a way to tell whether two `fs.FileInfo` values are the same file,
  which `cp`, `ln`, `test`, and others each have privately.

## Open questions

- **[The dependency on fsx](#the-dependency-on-fsx):** whether v4 imports
  `fsx` at all, which depends on whether its maintainers declare `File` as
  an alias.
- **[One filesystem option](#one-filesystem-option):** whether the default
  filesystem is exported, so that another filesystem can embed it and
  override some methods, as a v3 handler can call `DefaultOpenHandler`.
- **[One filesystem option](#one-filesystem-option):** how `test -ef`,
  `-O`, and `-G`, and `pwd -P`, work on a filesystem other than the OS,
  which takes more than an `fs.FileInfo`: optional interfaces of ours, or
  helpers in `fsx`.
- **[Known limitations](#known-limitations):** whether downstream sandboxes
  accept having no context and no `HandlerContext`, which is
  [confirmed before the first alpha](../plan-v4.md#to-confirm-with-users-first).
- **[Known limitations](#known-limitations):** where programs are looked
  up with a confined or virtual filesystem: on the OS, or nowhere, so that
  such a `Runner` runs no programs unless a middleware does. v3 already
  has the mismatch: `command -v` finds a program via the `StatHandler`,
  which `DefaultExecHandler` then starts from the OS (#1503).
- **[Known limitations](#known-limitations):** how the exported `LookPath`,
  which takes no filesystem in v3, is given one: as a parameter, or by
  becoming a method of `HandlerContext`.
- **[Access checks](#access-checks):** what the `Access` of the default
  filesystem asks on Windows, where v3 reads the mode bits.
- **[Names](#names):** whether `\\srv` is the right spelling of a UNC host
  in a filesystem name.
- **[Names](#names):** how `FSName` learns the current volume for a path
  like `/foo` on Windows.
- **[Names](#names):** whether device paths like `//./pipe/x` and
  alternate data streams, which need a colon, are worth supporting on
  Windows.
- **[Names](#names):** where a symlink with a target on another volume
  leads on Windows.
