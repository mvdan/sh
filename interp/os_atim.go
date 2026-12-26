//go:build unix && !darwin && !freebsd && !netbsd

package interp

import "syscall"

func atimeUnix(stat *syscall.Stat_t) (sec, nsec int64) { return stat.Atim.Unix() }
