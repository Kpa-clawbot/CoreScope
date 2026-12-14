//go:build race

package main

// raceEnabled is true when the tests run with -race. Since Go 1.27,
// json.Unmarshal (json v2) takes its decoder from a sync.Pool, and -race makes
// sync.Pool drop items at random, so allocation counts vary from run to run.
const raceEnabled = true
