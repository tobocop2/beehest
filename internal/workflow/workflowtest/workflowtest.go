// Package workflowtest reads the builtin calls of a workflow file for tests that check an example against its tools.
package workflowtest

import (
	"slices"

	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// Call is one call of a builtin or of a library function in a workflow file, with the argument expressions by keyword.
type Call struct {
	Builtin string
	Args    map[string]syntax.Expr
}

// CallsTo lists the calls of the named functions in the text of a workflow file, in the order of the text. The functions are builtins of the step modules or functions of a library file.
// Builtin holds the name of the function. It reads the syntax only and runs nothing.
func CallsTo(name string, text []byte, functions ...string) ([]Call, error) {
	parsed, err := model.StarlarkFileOptions().Parse(name, text, 0)
	if err != nil {
		return nil, err
	}

	var calls []Call

	syntax.Walk(parsed, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok {
			calls = appendCall(calls, call, functions)
		}

		return true
	})

	return calls, nil
}

// Constant returns the string literals of the top-level assignment `name = ...` of a workflow file. A name that the file does not assign has none.
func Constant(file string, text []byte, name string) ([]string, error) {
	parsed, err := model.StarlarkFileOptions().Parse(file, text, 0)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, stmt := range parsed.Stmts {
		if assign, ok := stmt.(*syntax.AssignStmt); ok && assign.Op == syntax.EQ {
			if target, isName := assign.LHS.(*syntax.Ident); isName && target.Name == name {
				out = append(out, Literals(assign.RHS)...)
			}
		}
	}

	return out, nil
}

// CalleeName returns the name that a call calls: an identifier, or the default of a hook in `(hook or name)(...)`. It is the one reader of that form.
func CalleeName(fn syntax.Expr) (string, bool) {
	switch callee := fn.(type) {
	case *syntax.Ident:
		return callee.Name, true
	case *syntax.ParenExpr:
		if either, ok := callee.X.(*syntax.BinaryExpr); ok && either.Op == syntax.OR {
			if fallback, isName := either.Y.(*syntax.Ident); isName {
				return fallback.Name, true
			}
		}
	}

	return "", false
}

// appendCall adds the call when it calls one of the functions by its name.
func appendCall(calls []Call, call *syntax.CallExpr, functions []string) []Call {
	name, ok := CalleeName(call.Fn)
	if !ok || !slices.Contains(functions, name) {
		return calls
	}

	found := Call{Builtin: name, Args: map[string]syntax.Expr{}}

	for _, arg := range call.Args {
		if pair, isPair := arg.(*syntax.BinaryExpr); isPair && pair.Op == syntax.EQ {
			if key, isName := pair.X.(*syntax.Ident); isName {
				found.Args[key.Name] = pair.Y
			}
		}
	}

	return append(calls, found)
}

// Literals returns every string literal inside an expression, in the order of the text. A nil expression has none.
func Literals(expr syntax.Expr) []string {
	var out []string

	if expr == nil {
		return out
	}

	syntax.Walk(expr, func(n syntax.Node) bool {
		if lit, ok := n.(*syntax.Literal); ok {
			if text, isText := lit.Value.(string); isText {
				out = append(out, text)
			}
		}

		return true
	})

	return out
}
