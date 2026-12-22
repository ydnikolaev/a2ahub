package cli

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

// A git argv can carry the credential's `http.extraheader` config, so any
// package that runs git renders its argv into text only through
// host.RedactGitArgv. The gate lives here, beside its sibling source gate,
// because this package imports all three that it reads.
func TestGitArgvReachesErrorTextOnlyThroughTheRenderer(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	rendered := 0
	for _, dir := range []string{"../host", "../space", "../cache"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				t.Fatalf("parse %s/%s: %v", dir, name, err)
			}
			bad, good := rawGitArgvFormats(file)
			rendered += good
			for _, pos := range bad {
				t.Errorf("%s: a git argv reaches formatted text without host.RedactGitArgv; "+
					"it can print the credential", fset.Position(pos))
			}
		}
	}
	if rendered == 0 {
		t.Fatal("the gate saw no renderer call, so it would pass vacuously")
	}
}

func TestGitArgvGateRefusesARawArgv(t *testing.T) {
	t.Parallel()

	const source = `package p
func f(args, full []string, err error) {
	_ = fmt.Errorf("git %v: %w", args, err)
	_ = fmt.Errorf("git %v: %w", full, err)
	_ = errors.New("failed: " + strings.Join(cmd.Args, " "))
	_ = fmt.Sprintf("%s failed", args[1])
	_ = fmt.Errorf("git %v: %w", host.RedactGitArgv(args), err)
	_ = fmt.Errorf("git %s: %d args", firstContractGitArg(args), len(args))
	_ = fmt.Errorf("%w: "+format, append([]any{err}, args...)...)
}
`
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	bad, good := rawGitArgvFormats(file)
	if len(bad) != 4 || good != 1 {
		t.Fatalf("flagged %d calls and saw %d rendered, want 4 and 1", len(bad), good)
	}
}

var (
	argvName     = regexp.MustCompile(`^(args|argv)|(Args|Argv)$`)
	gitVerbFirst = regexp.MustCompile(`git %[a-z]`)
)

// rawGitArgvFormats returns the text-building calls in file that are handed a
// git argv as it is, and counts the ones that render it. A call is bad when it
// mentions an argv-named value outside the renderer, or when its format reads
// `git %…` and no argument is rendered. A call that spreads its arguments is a
// formatting helper passing its own through, not an argv.
func rawGitArgvFormats(file *ast.File) (bad []token.Pos, rendered int) {
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name := calleeName(call); name == "RedactGitArgv" {
			rendered++
			return true
		}
		switch selectorText(call.Fun) {
		case "fmt.Errorf", "fmt.Sprintf", "fmt.Sprint", "fmt.Sprintln", "errors.New":
		default:
			return true
		}
		if call.Ellipsis.IsValid() {
			return true
		}
		raw, safe := false, false
		for _, arg := range call.Args {
			ast.Inspect(arg, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					switch calleeName(node) {
					case "RedactGitArgv", "RedactGitOutput", "firstContractGitArg":
						safe = true
						return false
					case "len":
						return false
					}
				case *ast.Ident:
					raw = raw || argvName.MatchString(node.Name)
				}
				return true
			})
		}
		if len(call.Args) > 1 && !safe {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				format, err := strconv.Unquote(lit.Value)
				raw = raw || (err == nil && gitVerbFirst.MatchString(format))
			}
		}
		if raw {
			bad = append(bad, call.Pos())
		}
		return true
	})
	return bad, rendered
}

func calleeName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

func selectorText(expr ast.Expr) string {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return pkg.Name + "." + sel.Sel.Name
}
