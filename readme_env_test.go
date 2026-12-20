package vaif

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The README's sentence on environment variables names every variable the
// package reads (os.Getenv and os.LookupEnv in its non-test files).
func TestREADMENamesEveryEnvironmentVariableTheSDKReads(t *testing.T) {
	const sentence = "Apart from the standard proxy variables (`HTTPS_PROXY`, `HTTP_PROXY` and\n`NO_PROXY`), which the default HTTP transport and the realtime dialer honor,\nthe SDK reads one environment variable: `VAIF_SERVER_SIGNIN_KEY`, the\nserver sign-in key (see [Server sign-in key](#server-sign-in-key)). The\nprogram above reads its own."
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), sentence) {
		t.Fatalf("README.md does not contain the environment sentence:\n%s", sentence)
	}

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	consts := map[string]string{}
	var calls []ast.Expr
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, id := range n.Names {
					if i < len(n.Values) {
						if lit, ok := n.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							consts[id.Name], _ = strconv.Unquote(lit.Value)
						}
					}
				}
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv") && len(n.Args) == 1 {
						calls = append(calls, n.Args[0])
					}
				}
			}
			return true
		})
	}
	var read []string
	for _, arg := range calls {
		switch a := arg.(type) {
		case *ast.BasicLit:
			v, _ := strconv.Unquote(a.Value)
			read = append(read, v)
		case *ast.Ident:
			v, ok := consts[a.Name]
			if !ok {
				t.Fatalf("os.Getenv(%s): not a string constant", a.Name)
			}
			read = append(read, v)
		default:
			t.Fatalf("os.Getenv with a computed name at %v", fset.Position(arg.Pos()))
		}
	}
	if strings.Join(read, ",") != "VAIF_SERVER_SIGNIN_KEY" {
		t.Fatalf("the package reads %q; update the README sentence and this test", read)
	}
}
