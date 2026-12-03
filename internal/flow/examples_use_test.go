package flow

import (
	"bufio"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// The contract of the workflow API is docs/design/workflow-api.md. The scan of the calls in examples/ is in examples/. This file holds the builtin set of the engine
// and the readers of the contract that the reference test of the libraries and the facts table test share.

// contractRepo is the folder of the repository, seen from the folder of this package.
const contractRepo = "../.."

// contractDoc is the contract of the workflow API.
const contractDoc = "docs/design/workflow-api.md"

// noKeyword is the keyword cell of the row of a builtin itself.
const noKeyword = "-"

// contractPair is one builtin, or one keyword of a builtin when keyword is not noKeyword.
type contractPair struct{ builtin, keyword string }

func (p contractPair) String() string {
	if p.keyword == noKeyword {
		return p.builtin
	}

	return p.builtin + "." + p.keyword
}

// contractCode is the builtin set of the engine: json, and each builtin of the module with each keyword of its signature.
// The order of the keywords of a builtin is the order of their positions.
func contractCode() (pairs map[contractPair]bool, order map[string][]string) {
	pairs = map[contractPair]bool{{"json", noKeyword}: true}
	order = map[string][]string{}

	for _, b := range StepModule().Builtins {
		pairs[contractPair{b.Name, noKeyword}] = true

		for _, p := range b.Params {
			pairs[contractPair{b.Name, p.Name}] = true
			order[b.Name] = append(order[b.Name], p.Name)
		}
	}

	return pairs, order
}

// contractResolved parses a Starlark file and binds its names with the resolver, as the check of workflow files does. The files are workflow files and project files,
// which see different builtins, so every name that a file does not bind counts as predeclared: such a name reads no function of a file.
func contractResolved(name string, src any) (*syntax.File, error) {
	file, _, err := starlark.SourceProgramOptions(model.StarlarkFileOptions(), name, src, func(string) bool { return true })

	return file, err
}

// contractLines is the table rows of the file between the first line for which start is true and the next line for which stop is true.
func contractLines(t *testing.T, file string, start, stop func(string) bool) []string {
	t.Helper()

	f, err := os.Open(file) //nolint:gosec // the path is the contract of this repository
	require.NoError(t, err)

	defer func() { require.NoError(t, f.Close()) }()

	var lines []string

	inside := false
	scanner := bufio.NewScanner(f)

	for scanner.Scan() {
		line := scanner.Text()

		switch {
		case !inside && start(line):
			inside = true
		case inside && stop(line):
			inside = false
		case inside && strings.HasPrefix(line, "| `"):
			lines = append(lines, line)
		}
	}

	require.NoError(t, scanner.Err())

	return lines
}

func TestExamples_TheFactsTableOfTheContractHoldsTheFieldsOfTheFactsStruct(t *testing.T) {
	t.Parallel()

	var table []string

	rows := contractLines(t, filepath.Join(contractRepo, contractDoc),
		func(line string) bool { return strings.HasPrefix(line, "## The fields of `facts()`") },
		func(line string) bool { return strings.HasPrefix(line, "## ") })

	for _, line := range rows {
		table = append(table, strings.Trim(strings.TrimSpace(strings.Split(line, "|")[1]), "`"))
	}

	checked, ok := workflow.ResultFields("facts")
	require.True(t, ok, "the check of workflow files knows the fields of facts")
	assert.Len(t, table, 10, "the contract lists the ten fields of facts")

	built := slices.Sorted(maps.Keys(factsOutputs(model.Project{})))

	assert.Equal(t, slices.Sorted(slices.Values(checked)), slices.Sorted(slices.Values(table)), "the facts table and the fields that the check of workflow files knows")
	assert.Equal(t, built, slices.Sorted(slices.Values(table)), "the facts table and the fields that facts returns")
}

func TestExamples_TheCheckSeesTheBuiltinsThatTheRunPredeclares(t *testing.T) {
	t.Parallel()

	registry := moduleRegistry(t)
	table := registry.Table()

	for name := range (&script{e: &Engine{registry: registry}}).predeclared() {
		assert.True(t, table.Has(name), "the run predeclares %s and the check does not know it", name)
	}

	for _, name := range registry.Names() {
		assert.True(t, table.Has(name), name)
	}
}
