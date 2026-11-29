package workflow

import (
	_ "embed" // the fixture file is part of the test binary
	"strings"
)

// fixtureText is the text of the fixture file. It lists the builtins of the flow module and the Starlark modules json and struct, one for each line: the name, then "repository" for a builtin that
// needs a repository, then the keyword that exempts a call of it. The tests in package workflow cannot import the flow module, so they check against this file,
// with the signatures and result fields that this package holds for the names. TestFixture_AgreesWithTheFlowModule in package flow fails when the file differs
// from the flow module.
//
//go:embed testdata/fixture-builtins.txt
var fixtureText string

// fixtureRows reads the lines of the fixture file as words.
func fixtureRows() [][]string {
	var rows [][]string

	for line := range strings.SplitSeq(fixtureText, "\n") {
		if words := strings.Fields(line); len(words) > 0 {
			rows = append(rows, words)
		}
	}

	return rows
}

// FixtureBuiltins lists the names of the fixture file.
func FixtureBuiltins() []string {
	rows := fixtureRows()
	names := make([]string, len(rows))

	for i, words := range rows {
		names[i] = words[0]
	}

	return names
}

// FixtureRepository maps each builtin of the fixture file that needs a repository to its exempt keyword, "" for none.
func FixtureRepository() map[string]string {
	repository := map[string]string{}

	for _, words := range fixtureRows() {
		if len(words) > 1 {
			repository[words[0]] = strings.Join(words[2:], "")
		}
	}

	return repository
}

// FixtureTable is the table of FixtureBuiltins.
func FixtureTable() Table {
	names := FixtureBuiltins()
	repository := FixtureRepository()
	decls := make([]Decl, len(names))

	for i, name := range names {
		params, _ := Signature(name)
		results, _ := ResultFields(name)
		exempt, needs := repository[name]
		decls[i] = Decl{Name: name, Params: params, Results: results, NeedsRepository: needs, ExemptKeyword: exempt}
	}

	return NewTable(decls)
}

// FixtureChecker is the checker over FixtureTable.
func FixtureChecker() Checker { return NewChecker(FixtureTable()) }
