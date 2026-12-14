package main

import (
	"log"
	"runtime/debug"
)

// logRecoveredPanic must be deferred directly (defer logRecoveredPanic("[x]")),
// or recover returns nil. It logs the panic value and stack under prefix.
func logRecoveredPanic(prefix string) {
	if r := recover(); r != nil {
		log.Printf("%s panic recovered, keeping previous snapshot: %v\n%s", prefix, r, debug.Stack())
	}
}
