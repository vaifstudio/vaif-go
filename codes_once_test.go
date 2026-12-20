package vaif

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// One copy per SDK: each error code the magic-link helpers make is one string
// literal in the package's non-test files. Read from the parsed code, so
// comments do not count.
func TestMagicLinkErrorCodesAreWrittenOnce(t *testing.T) {
	codes := []string{
		"PROJECT_ID_REQUIRED",
		"SERVER_SIGNIN_KEY_REQUIRED",
		"END_USER_IP_REQUIRED",
		"INVALID_REDIRECT_URL",
		"MAGIC_LINK_INVALID",
		"CROSS_SITE_REQUEST",
	}
	found := map[string][]string{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if value, err := strconv.Unquote(lit.Value); err == nil {
					found[value] = append(found[value], name)
				}
			}
			return true
		})
	}
	want := map[string][]string{
		"PROJECT_ID_REQUIRED":        {"errors.go"},
		"SERVER_SIGNIN_KEY_REQUIRED": {"server_signin.go"},
		"END_USER_IP_REQUIRED":       {"server_signin.go"},
		"INVALID_REDIRECT_URL":       {"magic_link.go"},
		"MAGIC_LINK_INVALID":         {"magic_link.go"},
		"CROSS_SITE_REQUEST":         {"magic_link_http.go"},
	}
	got := map[string][]string{}
	for _, code := range codes {
		got[code] = found[code]
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("error code literals by file: %v, want %v", got, want)
	}
}
