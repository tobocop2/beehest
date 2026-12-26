package model_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sources parses every Go file of the engine that is no test and calls visit for each node, with the path of the file from the root of the repository.
func sources(t *testing.T, visit func(path string, node ast.Node)) {
	t.Helper()

	root := filepath.Join("..", "..")
	parsed := 0

	for _, dir := range []string{"cmd", "internal"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}

			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}

			path, err := filepath.Rel(root, name)
			if err != nil {
				return err
			}

			parsed++

			ast.Inspect(file, func(node ast.Node) bool {
				visit(filepath.ToSlash(path), node)

				return true
			})

			return nil
		}))
	}

	require.Greater(t, parsed, 100, "the scan read the engine")
}

// names reports whether the expression holds the identifier.
func names(expr ast.Node, identifier string) bool {
	found := false

	ast.Inspect(expr, func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok && ident.Name == identifier {
			found = true
		}

		return true
	})

	return found
}

// TestForeign_NoOtherCodeDecidesWhoIsTheOwner fails when a new read compares an association itself in place of asking the row.
func TestForeign_NoOtherCodeDecidesWhoIsTheOwner(t *testing.T) {
	t.Parallel()

	const rule = "internal/model/origin.go"

	inRule := 0

	sources(t, func(path string, node ast.Node) {
		var compared []ast.Expr

		switch node := node.(type) {
		case *ast.BinaryExpr:
			if node.Op == token.EQL || node.Op == token.NEQ {
				compared = []ast.Expr{node.X, node.Y}
			}
		case *ast.CaseClause:
			compared = node.List
		}

		for _, side := range compared {
			if !names(side, "AssociationOwner") {
				continue
			}

			if path == rule {
				inRule++

				continue
			}

			t.Errorf("%s compares an association with the owner. Ask Foreign of the row: the accounts that a project lists count there too", path)
		}
	})

	assert.Positive(t, inRule, "control: the scan sees the rule itself")
}

// TestListed_IsSetOnlyFromTheListOfTheProject fails when code sets the mark from anything but the list or the mark of the same author on another row.
func TestListed_IsSetOnlyFromTheListOfTheProject(t *testing.T) {
	t.Parallel()

	set := 0

	sources(t, func(path string, node ast.Node) {
		for _, value := range marks(node) {
			set++

			if !names(value, "Lists") && !names(value, "Listed") && !names(value, "listed") {
				t.Errorf("%s marks an author as listed and does not ask the list of the project", path)
			}
		}
	})

	assert.Greater(t, set, 10, "control: the scan sees the adapters")
}

// marks returns each value that the node stores in a field named Listed.
func marks(node ast.Node) []ast.Expr {
	switch node := node.(type) {
	case *ast.KeyValueExpr:
		if key, ok := node.Key.(*ast.Ident); ok && key.Name == "Listed" {
			return []ast.Expr{node.Value}
		}
	case *ast.AssignStmt:
		var values []ast.Expr

		for i, target := range node.Lhs {
			if field, ok := target.(*ast.SelectorExpr); ok && field.Sel.Name == "Listed" {
				values = append(values, node.Rhs[min(i, len(node.Rhs)-1)])
			}
		}

		return values
	}

	return nil
}
