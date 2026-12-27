//go:build windows

package main

import "testing"

// A drive-letter path must reach SQLite as file:///C:/..., not file://C:/...,
// which SQLite refuses with "invalid uri authority". Paths arrive absolute
// (parseDBRef runs filepath.Abs).
func TestSQLiteReadOnlyDSNWindowsPaths(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\op\data\meshcore.db`: "file:///C:/Users/op/data/meshcore.db?mode=ro&_busy_timeout=5000",
		`C:\my data\a%b#c.db`:          "file:///C:/my%20data/a%25b%23c.db?mode=ro&_busy_timeout=5000",
	} {
		if got := sqliteReadOnlyDSN(in); got != want {
			t.Errorf("sqliteReadOnlyDSN(%q) = %q, want %q", in, got, want)
		}
	}
}
