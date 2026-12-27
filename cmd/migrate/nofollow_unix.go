//go:build !windows

package main

import "syscall"

// oNoFollow is syscall.O_NOFOLLOW on platforms that define it (all
// non-Windows targets). Windows has no such flag: nofollow_windows.go.
const oNoFollow = syscall.O_NOFOLLOW
