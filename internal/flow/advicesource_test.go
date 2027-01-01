package flow

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// builtCommand is a text of the source that builds a run, resume or cancel command for an item or a run.
var builtCommand = regexp.MustCompile(`beehest (run|resume|cancel)( --run)? (%[sqv]|<|["` + "`" + `]$)`)

// commandBuilders are the functions outside advice.go that may build such a command, each with its reason.
// All but one answer a command that a person typed, so no error of a run holds the text.
var commandBuilders = map[string]string{
	"refusedAfterStop":     "the engine stops before a run starts, so there is no run whose state decides",
	"ofFetch":              "names a run of another item, which the reader chooses",
	"settle":               "beehest queue run reads a result that it cannot parse",
	"cancelAndReopenHeld":  "beehest resume --on-this-file repeats itself after a write that the store refused",
	"canceledNotMoved":     "beehest resume --on-this-build repeats itself after a write that the store refused",
	"requirePinned":        "beehest resume --on-this-build adds the flag that the changed file needs",
	"nothingToCancel":      "beehest cancel answers for a run that ended with a stop",
	"noRunError":           "the id has no run, so there is no state",
	"noOpenRunError.Error": "beehest answer, send and say answer for an item with no open run",
}

// builtCommands returns the functions of the source files in tree that build a command, except in advice.go. A text outside a function has an empty name.
func builtCommands(tree fs.FS) (map[string]bool, error) {
	names, err := fs.Glob(tree, "*.go")
	found := map[string]bool{}

	for _, name := range names {
		if name == "advice.go" || strings.HasSuffix(name, "_test.go") {
			continue
		}

		text, readErr := fs.ReadFile(tree, name)
		if readErr != nil {
			return nil, readErr
		}

		file, parseErr := parser.ParseFile(token.NewFileSet(), name, text, parser.SkipObjectResolution)
		if parseErr != nil {
			return nil, parseErr
		}

		for _, decl := range file.Decls {
			if buildsCommand(decl) {
				found[declName(decl)] = true
			}
		}
	}

	return found, err
}

func buildsCommand(decl ast.Decl) bool {
	built := false

	ast.Inspect(decl, func(node ast.Node) bool {
		text, isText := node.(*ast.BasicLit)
		built = built || isText && text.Kind == token.STRING && builtCommand.MatchString(text.Value) || callsRunCommand(node)

		return true
	})

	return built
}

// callsRunCommand is true for a call of the function of advice.go that writes beehest run for an item.
func callsRunCommand(node ast.Node) bool {
	call, isCall := node.(*ast.CallExpr)
	if !isCall {
		return false
	}

	name, isName := call.Fun.(*ast.Ident)

	return isName && name.Name == "runCommand"
}

// declName is the name of a function, with its type for the method Error, which many types have.
func declName(decl ast.Decl) string {
	function, isFunction := decl.(*ast.FuncDecl)
	if !isFunction {
		return ""
	}

	if function.Name.Name != "Error" {
		return function.Name.Name
	}

	owner := function.Recv.List[0].Type
	if star, isStar := owner.(*ast.StarExpr); isStar {
		owner = star.X
	}

	return owner.(*ast.Ident).Name + ".Error" //nolint:errcheck,forcetypeassert // no error type of the package has type parameters
}

// The state of the run decides which command works, and advice.go is the one place that knows it.
func TestAdvice_NoOtherFileBuildsACommandForARun(t *testing.T) {
	t.Parallel()

	found, err := builtCommands(os.DirFS("."))
	require.NoError(t, err)

	for name := range found {
		assert.Contains(t, commandBuilders, name, "%q builds a beehest run, resume or cancel command: take the sentence from advice.go", name)
	}

	for name, reason := range commandBuilders {
		assert.NotEmpty(t, reason, name)
		assert.True(t, found[name], "%s builds no command now: remove its exception", name)
	}
}

func TestBuiltCommands_FindsEachFormOfACommandOutsideTheAdviceFile(t *testing.T) {
	t.Parallel()

	tree := fstest.MapFS{
		"a.go": {Data: []byte("package flow\n\nvar errA = errors.New(`run beehest cancel <item>`)\n\n" +
			"func formatted() string { return fmt.Sprintf(\"Run beehest resume %s\", item) }\n\n" +
			"func joined() string { return \"run beehest run \" + item }\n\n" +
			"func ofPass() string { return \"beehest cancel --run \" + id }\n\n" +
			"func (e *badError) Error() string { return \"beehest run \" + e.item }\n\n" +
			"func plain() string { return \"beehest status lists the runs, and a plain beehest resume replays the stop\" }\n")},
		"b.go":      {Data: []byte("package flow\n\nfunc shared() string { return runCommand(item, project) }\n")},
		"advice.go": {Data: []byte("package flow\n\nfunc advice() string { return \"beehest run \" + item }\n")},
		"a_test.go": {Data: []byte("package flow\n\nfunc inTest() string { return \"beehest run \" + item }\n")},
	}

	found, err := builtCommands(tree)

	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"": true, "formatted": true, "joined": true, "ofPass": true, "badError.Error": true, "shared": true}, found)
}
