# Filesystems

One filesystem value replaces the open, stat, read directory, and access
handlers, so that a sandbox or a virtual filesystem is written once, as a
value which works without an interpreter. Its methods are those handlers,
each taking a context and an absolute path, and an adapter turns any
`fs.FS` into a read-only one. The shell resolves `..` like the kernel
does, and prints file errors like Bash does.

## One filesystem value

**Today.** v3 has a handler per operation: `OpenHandler`, `StatHandler`,
`ReadDirHandler`, `ReadDirHandler2`, and `AccessHandler`. Each is set on
its own, yet they are customized together in practice.

**Change.** Replace them with a single `FS` option, an interface whose
methods are those handlers (#630). `ProcSubstHandler` stays separate. A
filesystem value has three advantages over handlers:

- It composes by embedding one filesystem in another and overriding some
  methods, without a middleware chain per operation.
- It can be written, wrapped, and tested without an interpreter.
- Its `ReadDir` method can be given to `expand.Config` as it is.

As a draft:

```go
// FS is the filesystem which the shell reads and writes files with,
// such as in redirections, globbing, test, cd, and source.
//
// Each path is absolute and clean, in the shell's spelling:
// separated by slashes, after a volume prefix on Windows.
// Implementations must be safe for concurrent use.
type FS interface {
	// OpenFile opens a file like [os.OpenFile].
	OpenFile(
		ctx context.Context, path string, flag int, perm fs.FileMode,
	) (io.ReadWriteCloser, error)
	// Stat and Lstat describe a file like [os.Stat] and [os.Lstat].
	Stat(ctx context.Context, path string) (fs.FileInfo, error)
	Lstat(ctx context.Context, path string) (fs.FileInfo, error)
	// ReadLink reads the target of a symbolic link like [os.Readlink].
	ReadLink(ctx context.Context, path string) (string, error)
	// ReadDir lists a directory like [os.ReadDir].
	ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error)
	// Access checks permissions like access(2). The mode is any of the
	// bits 0o4 to read, 0o2 to write, and 0o1 to execute or search,
	// or zero to check that the file exists.
	Access(ctx context.Context, path string, mode fs.FileMode) error
}

// OSFS returns the default filesystem, which is that of the OS.
func OSFS() FS

// FromFS returns a read-only filesystem which reads from fsys.
func FromFS(fsys fs.FS) FS

// MemFS is a filesystem held in memory, which is safe for concurrent
// use. The zero value is an empty root directory.
type MemFS struct{ /* unexported */ }

// Among the Runner options:
//
//	// FS is the filesystem of the shell. If nil, [OSFS] is used.
//	FS FS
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
	FS: interp.FromFS(fstest.MapFS{"etc/motd": {Data: []byte("hi\n")}}),
})
```

A filesystem which wraps another, such as `interp.OSFS()`, to log what is
opened. The other five methods are those of the one it embeds:

```go
type logOpens struct{ interp.FS }

func (l logOpens) OpenFile(
	ctx context.Context, path string, flag int, perm fs.FileMode,
) (io.ReadWriteCloser, error) {
	log.Printf("open %s", path)
	return l.FS.OpenFile(ctx, path, flag, perm)
}
```

- **What it covers.** A filesystem of any kind, confined or virtual, only
  covers the file access done by the shell itself and by middlewares which
  use it: redirections, globbing, `test`, `cd`, `source`, and so on.
  External programs are not confined by it, so a sandbox must restrict the
  exec handlers as well. Document this on the option.
- **The methods are v3's handlers**, with the same parameters. The stat
  handler's boolean to follow symlinks becomes `Lstat`, and `ReadLink` is
  new, for [resolving `..`](#resolving-). A v3 handler moves by becoming a
  method.
- **Standard types only.** No method mentions a type of this module, so a
  filesystem elsewhere implements `FS` without importing it. That is why
  the mode of `Access` is plain `fs.FileMode` bits rather than v3's
  `AccessMode`.
- **Every method is required**, rather than found by type assertion. A
  filesystem which embeds another then keeps all of it, and one which
  cannot write says so by failing `OpenFile`: a redirection which creates
  or writes a file, such as `>`, `>>`, or `<>`, fails like on a read-only
  mount.
- **The default** is the OS, and is exported as `OSFS`, so that a sandbox
  embeds it and overrides what it confines, as a v3 handler calls
  `DefaultOpenHandler`. It converts each path at the OS boundary.
- **Any `fs.FS`** is adapted by `FromFS`, so `os.DirFS`, `fstest.MapFS`,
  or an `embed.FS` works for scripts which only read; see
  [io/fs and fsx](#iofs-and-fsx).
- **Middlewares** get the same value in a new `HandlerContext.FS` field, so
  that they read and write files where the shell does.
- **Files which never reach it.** The interpreter resolves `/dev/stdin`,
  `/dev/stdout`, `/dev/stderr`, and `/dev/fd/N` in redirections to its own
  streams, like Bash does where the OS lacks those files. It also serves
  `/dev/null` itself, as Windows and virtual filesystems lack one: the
  null device of the OS, which a program can inherit, or one in memory
  where there is none. v3 does all but the last, so `>/dev/null` fails in
  a browser.
- **In v3 first.** The option needs no breaking change, so it
  [lands in v3](../plan-v4.md#changes-to-land-in-v3) next to the handlers.
  When set, it is used in place of all five, which are deprecated in its
  favor. Downstream sandboxes and virtual filesystems can then move to it,
  and say what it lacks, before v4 removes the handlers. On Windows it is
  given v3's paths until the
  [path model](platforms.md#one-path-model) changes them.

What the design cannot do is in [Known limitations](#known-limitations).

**Rejected.**

- **An `fs.FS` as the option**, with writes and access checks as optional
  interfaces of ours. Any `fs.FS` would fit as it is, and the Go coreutils
  described in [io/fs and fsx](#iofs-and-fsx) would share the value. But
  `io/fs` was made for reading a tree, and each gap needs a workaround
  which becomes part of our API:
  - Its names are neither absolute nor hold a volume, golang/go#44279, so
    every path would be mapped to a name, with spellings of our own for
    Windows volumes and UNC hosts. #799 gave up on an `io/fs` handler for
    this reason and the next.
  - It has no writes, and the proposal to add them, golang/go#45757, was
    declined in 2023. The interface for them would be that of `fsx`,
    whose `OpenFile` returns a type of its own, tying v4 to a module which
    is still v0 or to a change in it.
  - Its methods take no context.
  - A filesystem which embeds an `fs.FS` to override `Open` hides the
    optional methods of the one inside, and silently becomes read-only.
- **A `HandlerContext` parameter on each method.** A filesystem could then
  not be used without an interpreter, nor by `expand`.

## Paths

**Today.** v3 gives its open handler the path as the shell has it, which
may be relative to the current directory, and leaves the handler to join
and clean it.

**Change.** Every path given to a filesystem is absolute and clean, in the
spelling described in
[Paths and variable names on Windows](platforms.md#paths-and-variable-names-on-windows).
Before calling the filesystem, the interpreter joins a relative path with
the current directory, resolves `..`, and drops a trailing slash:

| Shell path | Given to the filesystem | Notes |
| --- | --- | --- |
| `x`, in the directory `/cur` | `/cur/x` | |
| `/usr/bin/x`, `//usr///bin/./x` | `/usr/bin/x` | on Windows, `//` starts a UNC path |
| `/usr/bin/`, `/usr/bin/.` | `/usr/bin` | must be a directory |
| `C:\foo\bar`, held in a variable | `C:/foo/bar` | |
| `/foo` on Windows | `C:/foo` | the volume of the current directory, if it has one |
| `C:foo` | invalid | |

Middlewares resolve a path the same way via a method, as a draft:

```go
// AbsPath resolves a path like the shell does before it calls the
// filesystem. dir reports a trailing slash, which only a directory
// satisfies.
func (hc HandlerContext) AbsPath(
	ctx context.Context, path string,
) (abs string, dir bool, err error)
```

- **A trailing slash** is dropped from the path, but the interpreter
  remembers it, as only a directory satisfies it in Bash. With a regular
  file `file` and a symlink `link` to a directory:

  | Script | Bash | v3 |
  | --- | --- | --- |
  | `test -e file/` | false | true |
  | `test -L link/` | false, as it follows the link | true |
  | `echo x >new/` | fails with "Is a directory" | creates `new` |

- **A volume** is part of the path, so a filesystem with Unix paths has
  none on any platform, and its `Runner` starts in `/`. That includes any
  filesystem from `FromFS`.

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

- For each `..`, one `Lstat` of the element which it removes, which must
  be a directory or a symlink to one.
- For each symlink found, a `ReadLink` and one more `Lstat`, failing with
  `ELOOP` past forty links.

Paths without `..` cost nothing, as the filesystem follows other links
itself, and a filesystem never sees a `..`. A symlink changed between the
check and the operation cannot escape a confined filesystem, which still
enforces the final path. This needs no breaking change, so it
[lands in v3 first](../plan-v4.md#changes-to-land-in-v3).

## Access checks

**Today.** v3 has an `AccessHandler`, whose default asks the OS on Unix
and reads the mode bits elsewhere. Deriving the answer to `test -r` and
friends from the mode bits is wrong for root, with ACLs, on read-only
mounts, and on Windows, which has no executable bit.

**Change.** `Access` is a method of `FS`. `OSFS` asks the OS. A filesystem
from `FromFS` falls back to the owner's mode bits, and never allows
writing.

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
which is the one given to the filesystem. Follow it with the text for the
first match of:

1. a `syscall.Errno`, capitalized, which on Linux matches glibc for every
   value but `EHWPOISON`;
2. `fs.ErrNotExist`, `fs.ErrExist`, `fs.ErrPermission`, and
   `fs.ErrInvalid`, with the text of `ENOENT`, `EEXIST`, `EACCES`, and
   `EINVAL`;
3. the innermost error.

This needs no breaking change either, so it
[lands in v3 first](../plan-v4.md#changes-to-land-in-v3).

## io/fs and fsx

`FS` is an interface of our own, as v3's handlers were, and other kinds of
filesystem reach it through an adapter:

- **`FromFS` adapts any `fs.FS`**, read-only. It maps a path to an
  `fs.ValidPath` name by dropping the leading slash, so `/` is `.`, and a
  path with a volume prefix does not exist. `Lstat` and `ReadLink` use
  `fs.ReadLinkFS` where the filesystem has it, and report no links
  otherwise.
- **The Go coreutils take an `fsx.FS`.** They are in
  `charm.land/turtle/coreutils`, and `shcoreutils` plugs them into `interp`
  as an exec middleware (#93).
  [`charm.land/turtle/fsx`](https://pkg.go.dev/charm.land/turtle/fsx) adds
  writes to `io/fs`, and ships `RootFS`, confined via an `*os.Root`, and
  `MemoryFS`, for tests and virtual filesystems.
- **An adapter between the two belongs in `shcoreutils`**, which imports
  both modules. From an `fsx.FS` to an `FS`, a sandbox gives the shell and
  its Go coreutils the same confined value, so `echo x >f` and `cp f g`
  are confined alike. The other way, the coreutils act on
  `HandlerContext.FS`, whatever it is.
- **v4 does not import `fsx`**, which is still v0. As `FS` only uses
  standard types, `fsx` could also implement it itself.

What such an adapter runs into is in
[Appendix: notes for an fsx adapter](#appendix-notes-for-an-fsx-adapter).

## An in-memory filesystem

**Today.** A host without a filesystem writes its own behind the file
handlers, which takes about a hundred lines. `fsx.MemoryFS` is not safe for
concurrent use, and `fstest.MapFS` cannot be written to.

**Change.** The module ships `MemFS`, a filesystem held in memory which
implements `FS`, writes included.

- **It serves [platforms without processes](platforms.md#platforms-without-processes)**,
  where a shell in a browser would otherwise have nowhere to write.
- **It serves our own tests**, which need a filesystem other than the OS
  to check [paths](#paths), `..`, and errors on every platform.
- **It is safe for concurrent use**, as pipelines and background jobs need;
  see [Known limitations](#known-limitations).
- **In v3 first**, along with the option.

## Known limitations

None of these block the design.

- **Concurrent use.** Implementations must be safe for concurrent use, as
  pipelines and background subshells share their `Runner`'s filesystem
  from several goroutines. On one which is a plain map without locking,
  `echo a >x & echo b >y` races.
- **The default does not watch its context.** A blocking operation on the
  OS cannot be cancelled, such as opening a FIFO which has no writer or a
  file on a hung network filesystem, as in v3. The interpreter checks for
  cancellation between operations.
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
  the kernel applies the process umask on top, as in v3, while a virtual
  one only gets ours. It only shows when the two differ. Document it, as
  setting the mode again after creating each file costs a system call.

## Appendix: notes for an fsx adapter

For whoever writes the adapter in `shcoreutils`, checked against `fsx`
v0.3.0:

- `MemoryFS` and `RootFS` take `fs.ValidPath` names, mapped as in
  `FromFS`. `SystemFS` takes OS paths, and the coreutils pass absolute
  slash paths whenever a working directory is set, which only `SystemFS`
  accepts.
- `OpenFile` returns an `fs.File` which is also an `io.Writer`, so it is
  the `io.ReadWriteCloser` which `FS` wants.
- `MemoryFS` is a plain map without locking, so it needs a lock around
  it, writes to open files included.
- They return unexported errors rather than `syscall.ENOTDIR`, `EISDIR`,
  and `ELOOP`, so [messages](#error-messages) differ; `fstest.MapFS` has
  the same gap, as `file/x` is a plain `fs.ErrNotExist` there.
- Neither has `access(2)`, so `Access` falls back to the mode bits.
- `RootFS` inherits the limits of `os.Root`. It rejects every symlink with
  an absolute target, such as `/dev/stdin` on Linux, even when the root is
  `/`, and it needs one root per Windows volume.
- `shcoreutils` always builds a filesystem of its own on the OS today,
  rather than taking the one in `HandlerContext`.

## Open questions

- **[One filesystem value](#one-filesystem-value):** what the option is
  called in v3, and whether setting it along with one of the handlers is
  an error.
- **[An in-memory filesystem](#an-in-memory-filesystem):** which
  operations `MemFS` has beyond those of `FS`, for commands such as
  `mkdir`, `rm`, and `mv`, which the shell itself lacks: a few methods of
  its own, or none, leaving those to `fsx.MemoryFS` behind its adapter.
- **[One filesystem value](#one-filesystem-value):** how `test -ef`, `-O`,
  and `-G`, and `pwd -P`, work on a filesystem other than the OS, which
  takes more than an `fs.FileInfo`: more methods, or optional ones.
- **[Known limitations](#known-limitations):** whether downstream sandboxes
  accept having no `HandlerContext`, which is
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
- **[Paths](#paths):** whether device paths like `//./pipe/x` are worth
  supporting on Windows.
