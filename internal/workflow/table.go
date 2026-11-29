package workflow

import "slices"

// jsonName is the Starlark module of the JSON library, which the engine predeclares beside the builtins of the modules.
const jsonName = "json"

// Decl is one builtin that a module offers to a workflow file: its name, the keywords of its signature and the fields of its result.
// Params is nil for a builtin that takes no fixed keywords, and Results is nil for a builtin whose result has no fixed fields.
type Decl struct {
	Name    string
	Params  []Param
	Results []string
	// NeedsRepository is true for a builtin that reads git or a forge. A project with no repository cannot call it.
	NeedsRepository bool
	// ExemptKeyword is the keyword that exempts a call of such a builtin when it holds a program. It is "" when no keyword exempts the call.
	ExemptKeyword string
}

// Table is the set of builtins that a workflow file may call, with their signatures and result fields. It holds data only.
type Table struct {
	names   map[string]struct{}
	params  map[string][]Param
	results map[string][]string
	// repository maps the name of each builtin that needs a repository to its exempt keyword.
	repository map[string]string
}

// NewTable builds the table of the builtins. It adds the Starlark module names json and struct itself.
func NewTable(builtins []Decl) Table {
	t := Table{names: map[string]struct{}{jsonName: {}, structName: {}}, params: map[string][]Param{}, results: map[string][]string{}, repository: map[string]string{}}

	for _, b := range builtins {
		t.names[b.Name] = struct{}{}

		if b.NeedsRepository {
			t.repository[b.Name] = b.ExemptKeyword
		}

		if b.Params != nil {
			t.params[b.Name] = b.Params
		}

		if b.Results != nil {
			t.results[b.Name] = b.Results
		}
	}

	return t
}

// Has reports whether a workflow file may call the name.
func (t Table) Has(name string) bool {
	_, ok := t.names[name]

	return ok
}

// Signature returns the keywords of a builtin, and false for a name that takes no fixed keywords.
func (t Table) Signature(name string) ([]Param, bool) {
	params, ok := t.params[name]

	return params, ok
}

// ResultFields returns the fields that a builtin always returns, and false for a builtin whose result has no fixed fields.
func (t Table) ResultFields(name string) ([]string, bool) {
	fields, ok := t.results[name]

	return slices.Clone(fields), ok
}

// Checker checks, pins and reads a workflow file against a table. It runs no workflow code.
type Checker struct{ table Table }

// NewChecker returns the checker of the table.
func NewChecker(t Table) Checker { return Checker{table: t} }
