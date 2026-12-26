//go:build windows

package dbx

import "syscall"

// platformTransientErrnos are the Winsock errors a Windows dial returns for
// what IsTransientConnError matches elsewhere. Go's syscall.ECONNREFUSED and
// friends are invented constants on Windows, and errors.Is does not map the
// WSA codes to them.
var platformTransientErrnos = []syscall.Errno{
	10061,                 // WSAECONNREFUSED
	syscall.WSAECONNRESET, // 10054
	10065,                 // WSAEHOSTUNREACH
	10051,                 // WSAENETUNREACH
}
