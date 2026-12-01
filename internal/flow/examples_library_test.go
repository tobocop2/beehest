package flow

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// The reference test of the workflow libraries. It reads each file of internal/workflow/lib from disk and the two library tables of docs/design/workflow-api.md.
// A library with no row, a public function with no row, a row that names nothing, a Parameters cell that differs from the signature, a Builtins cell that differs
// from the builtins that the function calls, an empty Returns cell, and a prose link that names no heading all fail the test. The test has no list of exemptions.

// librefDir is the folder of the library, from the root of the repository.
const librefDir = "internal/workflow/lib"

// librefProseDir is the folder of the pages that the prose links name.
const librefProseDir = "docs/design"

// librefLibraries is the marker of the table with one row for each library file.
const librefLibraries = "contract:libraries"

// librefTable is the marker of the table with one row for each public function.
const librefTable = "contract:library"

// librefLink is a Markdown link: the text, and the page without its anchor.
var librefLink = regexp.MustCompile(`\[([^\]]+)\]\(([^)#]+)(?:#[^)]*)?\)`)

// librefFile is the name and the source of one library file.
type librefFile struct{ name, src string }

// librefFunc is a public function of a library: the text of its signature, the text of each parameter by name, and the sorted builtins that it calls.
type librefFunc struct {
	name       string
	params     string
	paramTexts map[string]string
	builtins   []string
}

// librefTables is the rows of the libraries table and of the functions table.
type librefTables struct{ libraries, functions []string }

// librefText is the source text from the start position up to the end position. A column counts runes, as in go.starlark.net.
func librefText(src string, start, end syntax.Position) string {
	lines := strings.Split(src, "\n")
	at := func(p syntax.Position) int {
		n := int(p.Col) - 1
		for _, line := range lines[:p.Line-1] {
			n += utf8.RuneCountInString(line) + 1
		}

		return n
	}

	return string([]rune(src)[at(start):at(end)])
}

// librefParamTexts is the text of each parameter, by its name: `b = 1` for b = 1, and `*rest` for *rest.
func librefParamTexts(src string, params []syntax.Expr) map[string]string {
	texts := map[string]string{}

	for _, param := range params {
		start, end := param.Span()
		text := librefText(src, start, end)
		texts[strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '=' })[0]] = text
	}

	return texts
}

// librefPageParams reads the text of a Parameters cell as the parameters of a function.
func librefPageParams(cell string) (map[string]string, error) {
	src := "def f(" + cell + "):\n    pass\n"

	file, err := model.StarlarkFileOptions().Parse("parameters", src, 0)
	if err != nil {
		return nil, err
	}

	def := file.Stmts[0].(*syntax.DefStmt) //nolint:forcetypeassert,errcheck // the source starts with def

	return librefParamTexts(src, def.Params), nil
}

// librefCalls is the sorted builtins that a function calls, directly or through a function of the same file that it reads. A name that the file loads is not followed.
// A call of a name in the registry counts, and so does a use of json.
func librefCalls(def *syntax.DefStmt, defs map[string]*syntax.DefStmt, code map[contractPair]bool) []string {
	found := map[string]bool{}
	seen := map[string]bool{def.Name.Name: true}
	pending := []*syntax.DefStmt{def}

	for len(pending) > 0 {
		next := pending[0]
		pending = pending[1:]

		syntax.Walk(next, func(n syntax.Node) bool {
			builtin, helper := librefReads(n, defs, code)
			if builtin != "" {
				found[builtin] = true
			}

			if helper != nil && !seen[helper.Name.Name] {
				seen[helper.Name.Name] = true
				pending = append(pending, helper)
			}

			return true
		})
	}

	return slices.Sorted(maps.Keys(found))
}

// librefReads is what a node reads: the builtin that a call or a use of json names, and the function of the same file that a name reads. Each is empty or nil when the node reads none.
func librefReads(n syntax.Node, defs map[string]*syntax.DefStmt, code map[contractPair]bool) (builtin string, helper *syntax.DefStmt) {
	switch x := n.(type) {
	case *syntax.CallExpr:
		if fn, ok := x.Fn.(*syntax.Ident); ok && code[contractPair{fn.Name, noKeyword}] {
			return fn.Name, nil
		}
	case *syntax.DotExpr:
		if base, ok := x.X.(*syntax.Ident); ok && base.Name == "json" {
			return "json", nil
		}
	case *syntax.Ident:
		return "", defs[x.Name]
	}

	return "", nil
}

// librefFuncs is the public functions of a library file, in the order of the file. A name that starts with an underscore is private, and a constant is no function.
func librefFuncs(f librefFile, code map[contractPair]bool) ([]librefFunc, error) {
	file, err := contractResolved(f.name, f.src)
	if err != nil {
		return nil, err
	}

	defs := map[string]*syntax.DefStmt{}

	var order []*syntax.DefStmt

	for _, stmt := range file.Stmts {
		if def, ok := stmt.(*syntax.DefStmt); ok {
			defs[def.Name.Name] = def
			order = append(order, def)
		}
	}

	var funcs []librefFunc

	for _, def := range order {
		if strings.HasPrefix(def.Name.Name, "_") {
			continue
		}

		open := def.Lparen
		open.Col++

		funcs = append(funcs, librefFunc{
			name:       def.Name.Name,
			params:     strings.TrimSpace(librefText(f.src, open, def.Rparen)),
			paramTexts: librefParamTexts(f.src, def.Params),
			builtins:   librefCalls(def, defs, code),
		})
	}

	return funcs, nil
}

// librefCode is the text of a cell without its code span.
func librefCode(cell string) string {
	return strings.Trim(cell, "` ")
}

// librefCells splits a table row into the trimmed text of its cells. A row with another count of cells is a problem.
func librefCells(line string, want int, table string) (cells []string, problem string) {
	cells = strings.Split(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|"), "|")

	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}

	if len(cells) != want {
		return nil, fmt.Sprintf("the row %q of table %s in %s has %d cells and the table has %d. Write one cell for each column.", line, table, contractDoc, len(cells), want)
	}

	return cells, ""
}

// librefLinks checks the prose cell of a library: each link text must be a heading of the page that the link names. The cell `-` has no link.
func librefLinks(lib, cell string, headings map[string][]string) []string {
	if cell == "-" {
		return nil
	}

	links := librefLink.FindAllStringSubmatch(cell, -1)
	if len(links) == 0 {
		return []string{fmt.Sprintf("%s: the prose cell %q in %s (table %s) holds no link. Link a heading of a page of %s, or write `-`.", lib, cell, contractDoc, librefLibraries, librefProseDir)}
	}

	var problems []string

	for _, link := range links {
		if !slices.Contains(headings[link[2]], link[1]) {
			problems = append(problems, fmt.Sprintf("%s: the link text %q in %s (table %s) is no heading of %s/%s. Make the text equal a heading of that page.", lib, link[1], contractDoc, librefLibraries, librefProseDir, link[2]))
		}
	}

	return problems
}

// librefProse checks the libraries table against the files: one row for each file, no row for another name, and a prose cell with links that name headings.
func librefProse(funcs map[string][]librefFunc, rows []string, headings map[string][]string) []string {
	var problems []string

	listed := map[string]bool{}

	for _, line := range rows {
		cells, problem := librefCells(line, 2, librefLibraries)
		if problem != "" {
			problems = append(problems, problem)

			continue
		}

		lib := librefCode(cells[0])
		listed[lib] = true

		if _, ok := funcs[lib]; !ok {
			problems = append(problems, fmt.Sprintf("%s: the row of table %s in %s names no library file. Remove the row, or fix the file name.", lib, librefLibraries, contractDoc))
		}

		problems = append(problems, librefLinks(lib, cells[1], headings)...)
	}

	for _, lib := range slices.Sorted(maps.Keys(funcs)) {
		if !listed[lib] {
			problems = append(problems, fmt.Sprintf("%s: the library has no row in %s (table %s). Add a row with its prose, or `-` when it has none.", lib, contractDoc, librefLibraries))
		}
	}

	return problems
}

// librefParamDiff names each parameter that the code and the page list differently.
func librefParamDiff(code, page map[string]string) []string {
	var notes []string

	for _, name := range slices.Sorted(maps.Keys(code)) {
		switch listed, ok := page[name]; {
		case !ok:
			notes = append(notes, fmt.Sprintf("Parameter %s has no entry.", name))
		case listed != code[name]:
			notes = append(notes, fmt.Sprintf("Parameter %s is `%s` in the code and `%s` on the page.", name, code[name], listed))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(page)) {
		if _, ok := code[name]; !ok {
			notes = append(notes, fmt.Sprintf("Parameter %s is not in the signature.", name))
		}
	}

	return notes
}

// librefParams checks the Parameters cell of a row against the signature. The cell `-` stands for no parameter.
func librefParams(lib string, f librefFunc, cell string) []string {
	page := librefCode(cell)
	if page == "-" {
		page = ""
	}

	if page == f.params {
		return nil
	}

	notes := []string{"The parameters are the same, but their order or spacing differs."}

	if listed, err := librefPageParams(page); err != nil {
		notes = []string{"The Parameters cell is not a parameter list."}
	} else if diffs := librefParamDiff(f.paramTexts, listed); len(diffs) > 0 {
		notes = diffs
	}

	return []string{fmt.Sprintf("%s: %s has the parameters (%s) and %s lists (%s). %s Make the Parameters cell equal the signature.", lib, f.name, f.params, contractDoc, page, strings.Join(notes, " "))}
}

// librefBuiltinCell checks the Builtins cell of a row against the builtins that the function calls. The cell `-` stands for none.
func librefBuiltinCell(lib string, f librefFunc, cell string) []string {
	var page []string

	for _, name := range strings.Split(cell, ",") {
		if name = librefCode(name); name != "-" && name != "" {
			page = append(page, name)
		}
	}

	slices.Sort(page)
	page = slices.Compact(page)

	if slices.Equal(page, f.builtins) {
		return nil
	}

	var notes []string

	for _, name := range f.builtins {
		if !slices.Contains(page, name) {
			notes = append(notes, "Add `"+name+"`.")
		}
	}

	for _, name := range page {
		if !slices.Contains(f.builtins, name) {
			notes = append(notes, "Remove `"+name+"`.")
		}
	}

	return []string{fmt.Sprintf("%s: %s calls the builtins [%s] and %s lists [%s]. %s Make the Builtins cell equal the calls.",
		lib, f.name, strings.Join(f.builtins, ", "), contractDoc, strings.Join(page, ", "), strings.Join(notes, " "))}
}

// librefCheckRow checks the row of one public function. A function with no row has the cells nil.
func librefCheckRow(lib string, f librefFunc, cells []string) []string {
	if cells == nil {
		return []string{fmt.Sprintf("%s: the public function %s has no row in %s (table %s). Add a row with its parameters, its return and its builtins, or start its name with an underscore.", lib, f.name, contractDoc, librefTable)}
	}

	problems := librefParams(lib, f, cells[2])
	problems = append(problems, librefBuiltinCell(lib, f, cells[4])...)

	if cells[3] == "" {
		problems = append(problems, fmt.Sprintf("%s: the Returns cell of %s in %s (table %s) is empty. Write what the function returns.", lib, f.name, contractDoc, librefTable))
	}

	return problems
}

// librefFunctionRows checks the functions table against the public functions: one row for each, and no row for another name.
func librefFunctionRows(funcs map[string][]librefFunc, lines []string) []string {
	var problems []string

	rows := map[[2]string][]string{}

	for _, line := range lines {
		cells, problem := librefCells(line, 5, librefTable)
		if problem != "" {
			problems = append(problems, problem)

			continue
		}

		lib, name := librefCode(cells[0]), librefCode(cells[1])
		rows[[2]string{lib, name}] = cells

		if !slices.ContainsFunc(funcs[lib], func(f librefFunc) bool { return f.name == name }) {
			problems = append(problems, fmt.Sprintf("%s: the row for %s in %s (table %s) names no public function of that library. Remove the row, or fix the name.", lib, name, contractDoc, librefTable))
		}
	}

	for _, lib := range slices.Sorted(maps.Keys(funcs)) {
		for _, f := range funcs[lib] {
			problems = append(problems, librefCheckRow(lib, f, rows[[2]string{lib, f.name}])...)
		}
	}

	return problems
}

// librefProblems is every difference between the library files and the two tables of the page. The headings are the heading texts of each page, by file name.
func librefProblems(files []librefFile, code map[contractPair]bool, tables librefTables, headings map[string][]string) []string {
	var problems []string

	funcs := map[string][]librefFunc{}

	for _, f := range files {
		found, err := librefFuncs(f, code)
		funcs[f.name] = found

		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: the file does not parse: %v", f.name, err))
		}
	}

	problems = append(problems, librefProse(funcs, tables.libraries, headings)...)

	return append(problems, librefFunctionRows(funcs, tables.functions)...)
}

// librefHeadings is the heading texts of each page of the folder, by file name.
func librefHeadings(t *testing.T, dir string) map[string][]string {
	t.Helper()

	pages, err := filepath.Glob(filepath.Join(dir, "*.md"))
	require.NoError(t, err)
	require.NotEmpty(t, pages, "no page in "+dir)

	headings := map[string][]string{}

	for _, page := range pages {
		body, err := os.ReadFile(page) //nolint:gosec // the path is a page of this repository
		require.NoError(t, err)

		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(line, "#") {
				headings[filepath.Base(page)] = append(headings[filepath.Base(page)], strings.TrimSpace(strings.TrimLeft(line, "#")))
			}
		}
	}

	return headings
}

// librefRows is the rows of the table between its markers.
func librefRows(t *testing.T, marker string) []string {
	t.Helper()

	return contractLines(t, filepath.Join(contractRepo, contractDoc),
		func(line string) bool { return strings.Contains(line, "<!-- "+marker+" -->") },
		func(line string) bool { return strings.Contains(line, "<!-- /"+marker+" -->") })
}

func TestExamples_EveryPublicLibraryFunctionHasARow(t *testing.T) {
	t.Parallel()

	code, _ := contractCode()

	var files []librefFile

	for _, path := range contractFiles(t, contractRepo) {
		if filepath.Dir(path) != filepath.Join(contractRepo, librefDir) {
			continue
		}

		src, err := os.ReadFile(path) //nolint:gosec // the path is a file of the library of this repository
		require.NoError(t, err)

		files = append(files, librefFile{filepath.Base(path), string(src)})
	}

	require.NotEmpty(t, files, "no library file in "+librefDir)

	tables := librefTables{libraries: librefRows(t, librefLibraries), functions: librefRows(t, librefTable)}

	for _, problem := range librefProblems(files, code, tables, librefHeadings(t, filepath.Join(contractRepo, librefProseDir))) {
		assert.Fail(t, problem)
	}
}

const (
	librefSrc = "def alpha(a, b = 1):\n    return struct(a = a, b = json.encode(b))\n\ndef beta():\n    return _helper()\n\ndef _helper():\n    return wait(name = \"w\")\n\nCONST = 1\n"

	librefLibRow   = "| `a.star` | [The A library](a.md#the-a-library) |"
	librefAlphaRow = "| `a.star` | `alpha` | `a, b = 1` | The struct. | `json`, `struct` |"
	librefBetaRow  = "| `a.star` | `beta` | `-` | The wait result. | `wait` |"
)

// librefRun checks the library a.star of the source against the rows. The page a.md has one heading.
func librefRun(t *testing.T, src string, libs, funcs []string) string {
	t.Helper()

	code, _ := contractCode()
	problems := librefProblems([]librefFile{{"a.star", src}}, code, librefTables{libraries: libs, functions: funcs}, map[string][]string{"a.md": {"The A library"}})

	return strings.Join(problems, "\n")
}

func TestLibref_TheLibraryOfTheRowsHasNoProblem(t *testing.T) {
	t.Parallel()

	assert.Empty(t, librefRun(t, librefSrc, []string{librefLibRow}, []string{librefAlphaRow, librefBetaRow}),
		"alpha and beta have a row, _helper and CONST need none, and beta calls wait through _helper")
}

func TestLibref_EachDifferenceNamesTheLibraryTheFunctionAndThePage(t *testing.T) {
	t.Parallel()

	both := []string{librefAlphaRow, librefBetaRow}
	row := func(params, returns, builtins string) []string {
		return []string{"| `a.star` | `alpha` | " + params + " | " + returns + " | " + builtins + " |", librefBetaRow}
	}

	cases := []struct {
		name    string
		libs    []string
		funcs   []string
		count   int
		needles []string
	}{
		{"a_library_with_no_row", nil, both, 1, []string{"a.star: the library has no row in docs/design/workflow-api.md (table contract:libraries)"}},
		{"a_row_that_names_no_file", []string{librefLibRow, "| `b.star` | - |"}, both, 1, []string{"b.star: the row of table contract:libraries in docs/design/workflow-api.md names no library file"}},
		{"a_function_with_no_row", []string{librefLibRow}, []string{librefBetaRow}, 1, []string{"a.star: the public function alpha has no row in docs/design/workflow-api.md (table contract:library)"}},
		{"a_row_that_names_no_function", []string{librefLibRow}, append([]string{"| `a.star` | `alphx` | `-` | x | `-` |"}, both...), 1, []string{"a.star: the row for alphx in docs/design/workflow-api.md (table contract:library) names no public function"}},
		{"a_function_of_another_library", []string{librefLibRow}, append([]string{"| `c.star` | `alpha` | `-` | x | `-` |"}, both...), 1, []string{"c.star: the row for alpha"}},
		{"a_changed_default", []string{librefLibRow}, row("`a, b = 2`", "x", "`json`, `struct`"), 1,
			[]string{"a.star: alpha has the parameters (a, b = 1) and docs/design/workflow-api.md lists (a, b = 2)", "Parameter b is `b = 1` in the code and `b = 2` on the page."}},
		{"a_parameter_the_page_lacks", []string{librefLibRow}, row("`a`", "x", "`json`, `struct`"), 1, []string{"Parameter b has no entry."}},
		{"a_parameter_the_code_lacks", []string{librefLibRow}, row("`a, b = 1, c = 0`", "x", "`json`, `struct`"), 1, []string{"Parameter c is not in the signature."}},
		{"no_parameters_for_a_function_with_two", []string{librefLibRow}, row("`-`", "x", "`json`, `struct`"), 1, []string{"Parameter a has no entry.", "Parameter b has no entry."}},
		{"the_order_of_the_parameters", []string{librefLibRow}, row("`b = 1, a`", "x", "`json`, `struct`"), 1, []string{"The parameters are the same, but their order or spacing differs."}},
		{"a_cell_that_is_no_parameter_list", []string{librefLibRow}, row("`a b`", "x", "`json`, `struct`"), 1, []string{"The Parameters cell is not a parameter list."}},
		{"a_builtin_the_cell_lacks", []string{librefLibRow}, row("`a, b = 1`", "x", "`struct`"), 1,
			[]string{"a.star: alpha calls the builtins [json, struct] and docs/design/workflow-api.md lists [struct]", "Add `json`."}},
		{"a_builtin_the_code_does_not_call", []string{librefLibRow}, row("`a, b = 1`", "x", "`json`, `struct`, `wait`"), 1, []string{"Remove `wait`."}},
		{"no_builtins_for_a_function_with_two", []string{librefLibRow}, row("`a, b = 1`", "x", "`-`"), 1, []string{"Add `json`. Add `struct`."}},
		{"an_empty_returns_cell", []string{librefLibRow}, row("`a, b = 1`", "", "`json`, `struct`"), 1, []string{"a.star: the Returns cell of alpha in docs/design/workflow-api.md (table contract:library) is empty"}},
		{"a_link_text_that_is_no_heading", []string{"| `a.star` | [Other](a.md#x) |"}, both, 1, []string{"a.star: the link text \"Other\" in docs/design/workflow-api.md (table contract:libraries) is no heading of docs/design/a.md"}},
		{"a_link_to_a_page_that_is_not_there", []string{"| `a.star` | [The A library](b.md#x) |"}, both, 1, []string{"is no heading of docs/design/b.md"}},
		{"a_prose_cell_with_no_link", []string{"| `a.star` | text only |"}, both, 1, []string{"a.star: the prose cell \"text only\" in docs/design/workflow-api.md (table contract:libraries) holds no link"}},
		{"a_libraries_row_with_one_cell", []string{"| `a.star` |"}, both, 2, []string{"has 1 cells and the table has 2", "a.star: the library has no row"}},
		{"a_functions_row_with_three_cells", []string{librefLibRow}, []string{"| `a.star` | `alpha` | `-` |", librefBetaRow}, 2, []string{"has 3 cells and the table has 5", "a.star: the public function alpha has no row"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got := librefRun(t, librefSrc, c.libs, c.funcs)

			assert.Equal(t, c.count, strings.Count(got, "\n")+1, got)

			for _, needle := range c.needles {
				assert.Contains(t, got, needle)
			}
		})
	}
}

func TestLibref_APrivateFunctionAndAConstantNeedNoRow(t *testing.T) {
	t.Parallel()

	src := librefSrc + "\ndef _more(a):\n    return a\n\nMORE = 2\n"

	assert.Empty(t, librefRun(t, src, []string{librefLibRow}, []string{librefAlphaRow, librefBetaRow}))
}

func TestLibref_ANewPublicFunctionNeedsARow(t *testing.T) {
	t.Parallel()

	got := librefRun(t, librefSrc+"\ndef gamma(a):\n    return a\n", []string{librefLibRow}, []string{librefAlphaRow, librefBetaRow})

	assert.Contains(t, got, "a.star: the public function gamma has no row in docs/design/workflow-api.md")
}

func TestLibref_ADuplicateEntryOfTheBuiltinsCellIsOneEntry(t *testing.T) {
	t.Parallel()

	row := "| `a.star` | `alpha` | `a, b = 1` | The struct. | `struct`, `json`, `struct` |"

	assert.Empty(t, librefRun(t, librefSrc, []string{librefLibRow}, []string{row, librefBetaRow}))
}

func TestLibref_TheProseCellDashNeedsNoLink(t *testing.T) {
	t.Parallel()

	assert.Empty(t, librefRun(t, librefSrc, []string{"| `a.star` | - |"}, []string{librefAlphaRow, librefBetaRow}))
}

func TestLibref_AFileThatDoesNotParseIsAProblem(t *testing.T) {
	t.Parallel()

	got := librefRun(t, "def (", []string{librefLibRow}, []string{librefAlphaRow, librefBetaRow})

	assert.Contains(t, got, "a.star: the file does not parse")
}

func TestLibref_TheWalkFollowsAHelperOnceAndStopsAtItsOwnCycle(t *testing.T) {
	t.Parallel()

	code, _ := contractCode()
	funcs, err := librefFuncs(librefFile{"a.star", "def one():\n    return _two()\n\ndef _two():\n    return one() + wait(name = \"w\")\n"}, code)

	require.NoError(t, err)
	require.Len(t, funcs, 1)
	assert.Equal(t, []string{"wait"}, funcs[0].builtins)
}

func TestLibref_TheSignatureTextHoldsTheSourceOfAMultiLineSignatureWithARune(t *testing.T) {
	t.Parallel()

	code, _ := contractCode()
	funcs, err := librefFuncs(librefFile{"m.star", "def f(a,\n  b = \"é\", *rest):\n    return 1\n"}, code)

	require.NoError(t, err)
	require.Len(t, funcs, 1)
	assert.Equal(t, "a,\n  b = \"é\", *rest", funcs[0].params)
	assert.Equal(t, map[string]string{"a": "a", "b": "b = \"é\"", "*rest": "*rest"}, funcs[0].paramTexts)
}
