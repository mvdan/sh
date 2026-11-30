// Copyright (c) 2025, Ville Skyttä <ville.skytta@iki.fi>
// See LICENSE for licensing information

package fileutil_test

import (
	"strings"
	"testing"

	"github.com/go-quicktest/qt"
	"mvdan.cc/sh/v3/fileutil"
)

func TestShebang(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   []byte
		want string
	}{
		{
			in:   []byte("#!/usr/bin/env bash"),
			want: "bash",
		},
		{
			in:   []byte("#!/bin/bash"),
			want: "bash",
		},
		{
			in:   []byte("#!foo bar"),
			want: "",
		},
		{
			in:   []byte("#!/usr/bin/env -S zsh -f"),
			want: "zsh",
		},
		{
			in:   []byte("#!/usr/bin/env -Sbash -e"),
			want: "bash",
		},
		{
			in:   []byte("#!/usr/bin/env -S\tbash"),
			want: "bash",
		},
		{
			in:   []byte("#!/usr/bin/env -S FOO=1 BAR= bash -e"),
			want: "bash",
		},
		{
			in:   []byte("#!/usr/bin/env --split-string=bash -e"),
			want: "bash",
		},
		{
			in:   []byte("#!/usr/bin/env --split-string=FOO=1 zsh"),
			want: "zsh",
		},
		{
			in:   []byte("#!/usr/bin/env -S"),
			want: "",
		},
		{
			// Without -S, env takes "FOO=1 bash" as a single assignment.
			in:   []byte("#!/usr/bin/env FOO=1 bash"),
			want: "",
		},
		{
			// Without "=", env takes "--split-string bash" as a single option.
			in:   []byte("#!/usr/bin/env --split-string bash"),
			want: "",
		},
		{
			in:   []byte("#!/usr/bin/env -i bash"),
			want: "",
		},
		{
			in:   []byte("#!/bin/dash"),
			want: "dash",
		},
		{
			in:   []byte("#!/usr/bin/env dash"),
			want: "dash",
		},
		{
			in:   []byte("#!/bin/zsh"),
			want: "zsh",
		},
		{
			in:   []byte("#! /bin/zsh true"),
			want: "zsh",
		},
		{
			in:   []byte("#!  /bin/zsh"),
			want: "zsh",
		},
		{
			in:   []byte("#!\t/bin/zsh"),
			want: "zsh",
		},
		{
			in:   []byte("#!\f/bin/zsh"),
			want: "",
		},
	}

	for _, test := range tests {
		name := strings.ReplaceAll(strings.ReplaceAll(string(test.in), "\f", "\\f"), "\t", "\\t")
		t.Run(name, func(t *testing.T) {
			qt.Assert(t, qt.Equals(fileutil.Shebang(test.in), test.want))
		})
	}
}
