//go:build windows

package main

// oNoFollow is 0 on Windows, which has no O_NOFOLLOW, so the tool compiles
// there. The work file is still created with O_EXCL, which fails on anything
// already at the name. Releases ship Linux binaries only.
const oNoFollow = 0
