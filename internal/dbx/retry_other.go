//go:build !windows

package dbx

import "syscall"

// platformTransientErrnos adds nothing outside Windows: the syscall.E*
// constants in IsTransientConnError are the errnos a dial returns.
var platformTransientErrnos []syscall.Errno
