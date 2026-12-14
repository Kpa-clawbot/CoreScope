//go:build race

package main

// raceEnabled is true when the tests run with -race. The race detector makes
// sync.Pool drop items at random, so allocation counts vary from run to run.
const raceEnabled = true
