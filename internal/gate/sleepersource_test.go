package gate_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guardTestName is the one test that calls the unique-argument helper with a variable of the list, not with the base of a site.
const guardTestName = "TestHostCommand_EverySleeperSiteHasAnOutsideSleeperAlive"

// constString reads one constant spec that names one string literal. The third result is false for any other spec.
func constString(spec ast.Spec) (name, text string, ok bool) {
	value, isValue := spec.(*ast.ValueSpec)
	if !isValue || len(value.Names) != 1 || len(value.Values) != 1 {
		return "", "", false
	}

	lit, isLit := value.Values[0].(*ast.BasicLit)
	if !isLit || lit.Kind != token.STRING {
		return "", "", false
	}

	text, err := strconv.Unquote(lit.Value)

	return value.Names[0].Name, text, err == nil
}

// addConsts adds each string constant of one declaration to consts.
func addConsts(consts map[string]string, decl ast.Decl) {
	gen, ok := decl.(*ast.GenDecl)
	if !ok || gen.Tok != token.CONST {
		return
	}

	for _, spec := range gen.Specs {
		if name, text, ok := constString(spec); ok {
			consts[name] = text
		}
	}
}

// stringConsts maps the name of each package-level string constant in the files to its value.
func stringConsts(files []*ast.File) map[string]string {
	consts := map[string]string{}

	for _, file := range files {
		for _, decl := range file.Decls {
			addConsts(consts, decl)
		}
	}

	return consts
}

// baseOf reads the value of the base argument of one call: a string literal, or the name of a package-level string constant. The second result is false for any other argument.
func baseOf(arg ast.Expr, consts map[string]string) (string, bool) {
	switch node := arg.(type) {
	case *ast.BasicLit:
		text, err := strconv.Unquote(node.Value)
		return text, node.Kind == token.STRING && err == nil
	case *ast.Ident:
		text, ok := consts[node.Name]
		return text, ok
	default:
		return "", false
	}
}

// uniqueArgCall returns the base argument of a call of the unique-argument helper. The second result is false for any other node.
func uniqueArgCall(node ast.Node) (ast.Expr, bool) {
	call, ok := node.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return nil, false
	}

	name, ok := call.Fun.(*ast.Ident)
	if !ok || name.Name != "uniqueArg" {
		return nil, false
	}

	return call.Args[1], true
}

// declBases lists the base argument of each helper call in one declaration, and the count of calls whose base is not a literal or a constant.
func declBases(decl ast.Decl, consts map[string]string) (bases []string, unresolved int) {
	ast.Inspect(decl, func(node ast.Node) bool {
		arg, ok := uniqueArgCall(node)
		if !ok {
			return true
		}

		if base, ok := baseOf(arg, consts); ok {
			bases = append(bases, base)
		} else {
			unresolved++
		}

		return true
	})

	return bases, unresolved
}

// uniqueArgBases lists the base argument of each call of the unique-argument helper in the files, outside the guard test. The second result counts the calls whose base is not a literal or a constant.
func uniqueArgBases(files []*ast.File) (bases []string, unresolved int) {
	consts := stringConsts(files)

	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == guardTestName {
				continue
			}

			found, missing := declBases(decl, consts)
			bases = append(bases, found...)
			unresolved += missing
		}
	}

	return bases, unresolved
}

// parseTestSource parses the text of each test file of the package, which is the working directory of a test run.
func parseTestSource(t *testing.T) []*ast.File {
	t.Helper()

	paths, err := filepath.Glob("*_test.go")
	require.NoError(t, err)
	require.NotEmpty(t, paths, "the package has test files")

	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(paths))

	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		require.NoError(t, err)

		files = append(files, file)
	}

	return files
}

func TestHostCommand_EveryBaseGivenToUniqueArgIsInTheOutsideSleeperList(t *testing.T) {
	t.Parallel()

	listed := map[string]bool{}
	for _, sleeper := range outsideSleepers(t.Context()) {
		listed[sleeper.Args[1]] = true
	}

	bases, unresolved := uniqueArgBases(parseTestSource(t))

	assert.NotEmpty(t, bases, "the test source calls the unique-argument helper")
	assert.Zero(t, unresolved, "each call gives a literal or a constant as its base")

	for _, base := range bases {
		assert.True(t, listed[base], "the base %s is not in the list of outside sleepers", base)
	}
}

func TestHostCommand_AUniqueArgBaseMissingFromTheListIsFoundInTheSource(t *testing.T) {
	t.Parallel()

	const src = `package p

const siteNew = "9999.01"

func TestA(t *testing.T) {
	_ = uniqueArg(t, siteNew)
	_ = uniqueArg(t, "8888.01")
	_ = uniqueArg(t, variable)
}

func TestHostCommand_EverySleeperSiteHasAnOutsideSleeperAlive(t *testing.T) {
	_ = uniqueArg(t, base)
}
`

	file, err := parser.ParseFile(token.NewFileSet(), "synthetic_test.go", src, parser.SkipObjectResolution)
	require.NoError(t, err)

	bases, unresolved := uniqueArgBases([]*ast.File{file})

	assert.Equal(t, []string{"9999.01", "8888.01"}, bases)
	assert.Equal(t, 1, unresolved, "a variable base cannot be checked against the list")
}
