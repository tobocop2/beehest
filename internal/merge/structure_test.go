package merge_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// vouched lists the operands that the lines of a refusal may format, by the text of the expression. Each group says why no member holds text of another account.
// A new operand fails the test until it is listed here with its reason, or its text moves to the detail of the refusal.
func vouched() map[string]bool {
	groups := map[string][]string{
		"an id of a commit or of a tree, or a value of the forge from a closed set": {
			"head", "tip", "tree", "state", "mergeable", "got", "stack", "commit.Oid", "again.Head", "before.Head", "a.tip", "a.facts.Head", "a.facts.State",
			"a.baseTip()", "a.forge.StackID(a.ctx, a.req.PR)", "a.history.Compare(a.ctx, a.req.Gated, a.req.Base)",
		},
		"a value of the request, or a word of the guard": {
			"path", "a.ciPath()", "intent.PR", "intent.Head", "intent.Base", "indent", "key.name", "base", "forgeName", "again",
		},
		"a count that the forge reports": {
			"a.files", "commits", "stale", "reported", "a.forge.PullCounts(a.ctx, a.req.PR)",
		},
		"a name that the owner sets, or that the project holds": {
			"name", "missing.Ability", "model.ErrNoCapability", "model.ErrNoCapability.Error()", "found.owned", "model.RequiredContexts()",
		},
		"the fixed words of the rules that a base lacks": {
			"protection.Missing(false)",
		},
		"the fixed words of the rules that keep a merge commit off a base": {
			"banned(ban, base)",
		},
		"the fixed words that name the setting of the project": {
			"noChecksHint", "maySkipHint", "startHint",
		},
		"a link, a reference or a number that the forge shapes": {
			"thread.Locator()", "alert.String()", "ref", "kid", "number", "blocking",
		},
		"a time that the merge formats": {
			"mergedAt.Format(time.RFC3339)", "intent.Time.Format(time.RFC3339)",
		},
		"the lines of a refusal, which a constructor checked": {
			"lines", "stop.lines",
		},
	}

	out := map[string]bool{}

	for _, names := range groups {
		for _, name := range names {
			out[name] = true
		}
	}

	return out
}

// sealed are the helpers whose result holds fixed words, numbers and ids only. The test does not read their bodies.
func sealed(name string) bool {
	switch name {
	case "len", "min", "notGreen", "hashed", "issueRefs", "issueList", "patternWord", "forbiddenLines", "unlinkedCommits", "strayCommits", "approvedCommits", "owner", "canceledNote":
		return true
	}

	return false
}

func constructor(name string) bool {
	switch name {
	case "refuse", "transient", "stopped", "ownRefusal":
		return true
	}

	return false
}

// walker reads the operands that reach the lines of one function. An operand that the function assigns is read through its assignments.
type walker struct {
	fset     *token.FileSet
	ok       map[string]bool
	assigned map[string][]ast.Expr
	reading  map[string]bool
	bad      []string
	built    int
}

func assignments(fn *ast.FuncDecl) map[string][]ast.Expr {
	out := map[string][]ast.Expr{}

	ast.Inspect(fn, func(node ast.Node) bool {
		set, isSet := node.(*ast.AssignStmt)
		if !isSet {
			return true
		}

		for i, lhs := range set.Lhs {
			key := types.ExprString(lhs)
			out[key] = append(out[key], set.Rhs[min(i, len(set.Rhs)-1)])
		}

		return true
	})

	return out
}

func (w *walker) flag(expr ast.Expr) {
	found := w.fset.Position(expr.Pos()).String() + ": " + types.ExprString(expr)
	if !slices.Contains(w.bad, found) {
		w.bad = append(w.bad, found)
	}
}

func (w *walker) operand(expr ast.Expr) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return
	case *ast.ParenExpr:
		w.operand(e.X)
	case *ast.BinaryExpr:
		w.operand(e.X)
		w.operand(e.Y)
	case *ast.SliceExpr:
		w.operand(e.X)
	case *ast.CompositeLit:
		w.each(e.Elts)
	case *ast.CallExpr:
		w.call(e)
	default:
		w.name(expr)
	}
}

func (w *walker) each(exprs []ast.Expr) {
	for _, expr := range exprs {
		w.operand(expr)
	}
}

func (w *walker) call(e *ast.CallExpr) {
	switch name := types.ExprString(e.Fun); {
	case name == "fmt.Sprintf" || name == "strings.Join" || name == "append":
		w.each(e.Args)
	case sealed(name):
		return
	default:
		w.name(e)
	}
}

func (w *walker) name(expr ast.Expr) {
	key := types.ExprString(expr)
	if strings.HasPrefix(key, "a.req.") || w.reading[key] {
		return
	}

	rhs, set := w.assigned[key]
	if !set {
		if !w.ok[key] {
			w.flag(expr)
		}

		return
	}

	w.reading[key] = true
	w.each(rhs)
	delete(w.reading, key)
}

func (w *walker) visit(node ast.Node) bool {
	switch n := node.(type) {
	case *ast.CallExpr:
		if constructor(types.ExprString(n.Fun)) {
			w.built++
			w.each(n.Args)
		}
	case *ast.CompositeLit:
		w.literal(n)
	case *ast.AssignStmt:
		w.grown(n)
	}

	return true
}

// grown reads the lines that a function adds to a refusal after it built it.
func (w *walker) grown(set *ast.AssignStmt) {
	for i, lhs := range set.Lhs {
		if strings.HasSuffix(types.ExprString(lhs), ".lines") {
			w.operand(set.Rhs[min(i, len(set.Rhs)-1)])
		}
	}
}

// literal reads the lines field of a refusal that a function builds by hand.
func (w *walker) literal(lit *ast.CompositeLit) {
	if types.ExprString(lit.Type) != "refusal" {
		return
	}

	for _, elt := range lit.Elts {
		if pair, isPair := elt.(*ast.KeyValueExpr); isPair && types.ExprString(pair.Key) == "lines" {
			w.built++
			w.operand(pair.Value)
		}
	}
}

// foreignOperands returns each operand of a refusal in the file that is not vouched for, and how many refusals the file builds.
func foreignOperands(fset *token.FileSet, file *ast.File) (bad []string, built int) {
	for _, decl := range file.Decls {
		fn, isFunc := decl.(*ast.FuncDecl)
		if !isFunc || fn.Body == nil {
			continue
		}

		w := &walker{fset: fset, ok: vouched(), assigned: assignments(fn), reading: map[string]bool{}}
		ast.Inspect(fn.Body, w.visit)

		bad, built = append(bad, w.bad...), built+w.built
	}

	return bad, built
}

func parsed(t *testing.T, name string, source any) (*token.FileSet, *ast.File) {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, source, 0)
	require.NoError(t, err)

	return fset, file
}

func TestRefusal_EveryOperandOfEveryRefusalOfThePackageIsFixedWordsOrAValueThatNoOtherAccountWrites(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	var bad []string

	built := 0

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		fset, file := parsed(t, name, nil)
		found, count := foreignOperands(fset, file)
		bad, built = append(bad, found...), built+count
	}

	assert.Greater(t, built, 60, "the walk reaches the refusals of the package")
	assert.Empty(t, bad, "text of another account reaches the lines of a refusal: move it to the detail of the refusal")
}

func TestRefusal_TheWalkFlagsAnErrorAFieldOfAForgeRecordAListAndALineAddedLater(t *testing.T) {
	t.Parallel()

	source := `package merge

func (a *attempt) error() *refusal {
	return refuse("REFUSE: " + err.Error())
}

func (a *attempt) field() *refusal {
	return refuse(fmt.Sprintf("REFUSE: %s", thread.Path))
}

func (a *attempt) list() *refusal {
	lines := []string{"REFUSE"}
	for _, thread := range open {
		lines = append(lines, thread.Path)
	}

	return refuse(lines...)
}

func (a *attempt) literal() *refusal {
	return &refusal{stop: Refused, lines: []string{login}}
}

func (a *attempt) grown() *refusal {
	stop := refuse("REFUSE")
	stop.lines = append(stop.lines, thread.Path)

	return stop
}

func (a *attempt) fixed() *refusal {
	return refuse(fmt.Sprintf("REFUSE: #%d is %s on %s", a.req.PR, state, a.req.Base)).detailed(err.Error())
}
`
	fset, file := parsed(t, "walk.go", source)
	bad, built := foreignOperands(fset, file)

	assert.Equal(t, 6, built)
	require.Len(t, bad, 5)
	assert.Contains(t, bad[0], "err.Error()")
	assert.Contains(t, bad[1], "thread.Path")
	assert.Contains(t, bad[2], "thread.Path")
	assert.Contains(t, bad[3], "login")
	assert.Contains(t, bad[4], "thread.Path")
}
