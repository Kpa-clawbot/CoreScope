package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// serverNonPortableSQL are SQLite-only forms that Postgres rejects or reads
// differently, with no place in the server's runtime SQL on either backend:
// IS NOT with a literal (IS DISTINCT FROM is portable, and SQLite has it
// since 3.39), and numbered placeholders, which dbx.Rebind would turn into
// $1 followed by the digits. Both arrived from master more than once (#2486,
// #2492, #2497) and only a Postgres run caught them.
var serverNonPortableSQL = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bIS\s+NOT\s+'`),
	// Case-sensitive: API prose says "is not 6 hours"; SQL here is upper case.
	regexp.MustCompile(`\bIS\s+NOT\s+[0-9]`),
	regexp.MustCompile(`\?[0-9]`),
}

func scanServerNonPortable(t *testing.T, fset *token.FileSet, file *ast.File) []string {
	t.Helper()
	var hits []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		v, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("%s: unquote: %v", fset.Position(lit.Pos()), err)
		}
		for _, re := range serverNonPortableSQL {
			if m := re.FindString(v); m != "" {
				hits = append(hits, fset.Position(lit.Pos()).String()+": "+m)
			}
		}
		return true
	})
	return hits
}

func TestServerPortableSQLGuard(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		for _, h := range scanServerNonPortable(t, fset, file) {
			t.Errorf("%s: SQLite-only form in runtime SQL; use IS DISTINCT FROM or a plain ?", h)
		}
	}
	if scanned == 0 {
		t.Fatal("no sources scanned")
	}
}

// The scanner catches both forms in string literals and ignores comments and
// the portable spellings.
func TestServerPortableSQLGuardScanner(t *testing.T) {
	src := "package p\n" +
		"// o.direction IS NOT 'tx' in a comment is fine\n" +
		"func a() { db.Query(`SELECT 1 WHERE o.direction IS NOT 'tx'`) }\n" +
		"func b() { db.Query(\"UPDATE t SET f = 1 WHERE f IS NOT 1 AND k = ?1\") }\n" +
		"func d() { _ = \"the window is not 6 hours\" }\n" +
		"func c() { db.Query(`SELECT 1 WHERE d IS DISTINCT FROM 'tx' AND x IS NOT NULL AND k = ?`) }\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	got := scanServerNonPortable(t, fset, file)
	want := []string{"p.go:3:21: IS NOT '", "p.go:4:21: IS NOT 1", "p.go:4:21: ?1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("scanner hits\n got %v\nwant %v", got, want)
	}
}
