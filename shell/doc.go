// Copyright (c) 2017, Daniel Martí <mvdan@mvdan.cc>
// See LICENSE for licensing information

// Package shell provides one-call helpers for common shell-like tasks,
// following Bash semantics:
//
//   - [Split] and [Join] split a command line into arguments and quote arguments
//     back into one, like Python's shlex or the shellquote and shell-words libraries.
//   - [Fields] and [Expand] expand parameters like $HOME in strings;
//     [Fields] also expands tildes and braces, and splits words.
//   - [Match] and [Glob] match names and glob with "**" using shell patterns,
//     as alternatives to [path.Match], [filepath.Glob], and [fs.Glob].
//
// The [syntax], [expand], and [pattern] packages underneath offer more options.
//
// Please note that this package uses Bash syntax. As such, path names on
// Windows need to use double backslashes or be within single quotes when given
// to functions like Fields. For example:
//
//	shell.Fields(`echo C:\\foo\\bar`, nil)
//	shell.Fields(`echo 'C:\foo\bar'`, nil)
package shell
