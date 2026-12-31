package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// guardFile is this file. It names the examples folder to test for it, so the scan skips it.
const guardFile = "cmd/beehest/core_tests_test.go"

// coreTestRoots are the folders whose test files make up the core tests.
func coreTestRoots() []string { return []string{"internal", "cmd/beehest"} }

// allowedExampleReaders lists the core test files that read the examples folder. Each pull request that moves a test removes its entry.
func allowedExampleReaders() []string {
	return []string{
		"cmd/beehest/e2e_desk_test.go",
		"cmd/beehest/e2e_incident_test.go",
		"cmd/beehest/e2e_local_test.go",
		"cmd/beehest/e2e_maint_test.go",
		"cmd/beehest/e2e_pipeline_test.go",
		"cmd/beehest/e2e_researchdesk_test.go",
		"cmd/beehest/e2e_swarm_test.go",
		"cmd/beehest/e2e_test.go",
		"cmd/beehest/merge_test.go",
		"internal/cli/check_workflow_dryrun_test.go",
		"internal/flow/capguards_test.go",
		"internal/flow/dryrun_test.go",
		"internal/flow/dryrun_void_test.go",
		"internal/flow/example_batch_test.go",
		"internal/flow/example_maintenance_test.go",
		"internal/flow/example_mutation_logs_test.go",
		"internal/flow/example_pipeline_test.go",
		"internal/flow/example_planner_test.go",
		"internal/flow/example_round_test.go",
		"internal/flow/example_settings_test.go",
		"internal/flow/example_supervisor_test.go",
		"internal/flow/example_take_test.go",
		"internal/flow/example_test.go",
		"internal/flow/patched_test.go",
		"internal/flow/queueloop_test.go",
		"internal/flow/round_rig_test.go",
	}
}

// allowedExampleConstants names, for a core test file, the one constant that holds a path of the examples folder without reading it.
// The path only skips the folder in a scan of the whole tree.
// The guard reads string literals only. A carved-out constant used as a path, a constant from another file, and a built string such as "exam" + "ples" all pass.
func allowedExampleConstants() map[string]string {
	return map[string]string{"cmd/beehest/tree_names_test.go": "methodExample"}
}

// namesExamplesFolder is true when a string literal holds a path element equal to examples.
func namesExamplesFolder(literal string) bool {
	return slices.Contains(strings.Split(literal, "/"), "examples")
}

// isNamedStringConst is true when vs declares only the name, with one string literal as its value.
func isNamedStringConst(vs *ast.ValueSpec, name string) bool {
	if len(vs.Names) != 1 || vs.Names[0].Name != name || len(vs.Values) != 1 {
		return false
	}
	lit, ok := vs.Values[0].(*ast.BasicLit)
	return ok && lit.Kind == token.STRING
}

// allowedConstantSpecs returns the declarations of file that the guard does not read: the package-level const of the given name with one string literal as its value.
// A var, a declaration inside a function and a const with any other value are reads.
func allowedConstantSpecs(file *ast.File, name string) map[*ast.ValueSpec]bool {
	skipped := map[*ast.ValueSpec]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok && isNamedStringConst(vs, name) {
				skipped[vs] = true
			}
		}
	}
	return skipped
}

// fileReadsExamples is true when the Go file p of tree holds a string literal that names the examples folder.
func fileReadsExamples(tree fs.FS, p string) (bool, error) {
	src, err := fs.ReadFile(tree, p)
	if err != nil {
		return false, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	skipped := allowedConstantSpecs(file, allowedExampleConstants()[p])
	reads := false
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			return !skipped[x]
		case *ast.BasicLit:
			reads = reads || (x.Kind == token.STRING && namesExamplesFolder(strings.Trim(x.Value, "\"`")))
		}
		return true
	})
	return reads, nil
}

// examplesReaders returns the sorted paths of the core test files in tree that hold a string literal naming the examples folder.
// Comments and identifiers are not literals, so a file that names the folder only there is not a reader.
func examplesReaders(tree fs.FS) ([]string, error) {
	files, err := coreTestFiles(tree)
	if err != nil {
		return nil, err
	}
	var readers []string
	for _, p := range files {
		reads, err := fileReadsExamples(tree, p)
		if err != nil {
			return nil, err
		}
		if reads {
			readers = append(readers, p)
		}
	}
	slices.Sort(readers)
	return readers, nil
}

// coreTestFiles returns the paths of the test files under the core roots of tree, without testdata folders and without the guard file.
func coreTestFiles(tree fs.FS) ([]string, error) {
	var files []string
	for _, root := range coreTestRoots() {
		err := fs.WalkDir(tree, root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == "testdata":
				return fs.SkipDir
			case !d.IsDir() && strings.HasSuffix(p, "_test.go") && p != guardFile:
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// readerDrift returns the files that read the examples folder but are not allowed, and the allowed files that no longer read it.
func readerDrift(found, allowed []string) (unlisted, stale []string) {
	for _, f := range found {
		if !slices.Contains(allowed, f) {
			unlisted = append(unlisted, f)
		}
	}
	for _, a := range allowed {
		if !slices.Contains(found, a) {
			stale = append(stale, a)
		}
	}
	return unlisted, stale
}

func TestCore_NoCoreTestReadsTheExamplesFolder(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	found, err := examplesReaders(os.DirFS(root))
	require.NoError(t, err)
	unlisted, stale := readerDrift(found, allowedExampleReaders())
	require.Empty(t, unlisted, "a core test reads the examples folder: put the test under exampletest/ or use a fixture in testdata")
	require.Empty(t, stale, "the file no longer reads the examples folder: remove its entry from allowedExampleReaders")
}

func TestExamplesReaders_FindsAFileWithAnExamplesElementInAStringLiteral(t *testing.T) {
	t.Parallel()
	tree := fstest.MapFS{
		"internal/a/joined_test.go":  {Data: []byte("package a\nvar _ = filepath.Join(\"..\", \"examples\", \"x\")\n")},
		"internal/a/slashed_test.go": {Data: []byte("package a\nvar _ = \"../../examples/local/project.star\"\n")},
		"internal/b/raw_test.go":     {Data: []byte("package b\nvar _ = `examples/desk`\n")},
		"cmd/beehest/c_test.go":      {Data: []byte("package main\nvar _ = \"examples\"\n")},
	}
	got, err := examplesReaders(tree)
	require.NoError(t, err)
	require.Equal(t, []string{"cmd/beehest/c_test.go", "internal/a/joined_test.go", "internal/a/slashed_test.go", "internal/b/raw_test.go"}, got)
}

func TestExamplesReaders_SkipsCommentsIdentifiersNeighbourWordsTestdataAndTheGuard(t *testing.T) {
	t.Parallel()
	tree := fstest.MapFS{
		"internal/a/comment_test.go":         {Data: []byte("package a\n// reads examples/local\nvar examples = 1\n")},
		"internal/a/word_test.go":            {Data: []byte("package a\nvar _ = \"counterexamples\"\nvar _ = \"see examples here\"\nvar _ = 7\n")},
		"internal/a/testdata/x_test.go":      {Data: []byte("package a\nvar _ = \"examples\"\n")},
		"internal/a/notest.go":               {Data: []byte("package a\nvar _ = \"examples\"\n")},
		"cmd/beehest/core_tests_test.go":     {Data: []byte("package main\nvar _ = \"examples\"\n")},
		"cmd/beehest/testdata/e2e/x_test.go": {Data: []byte("package e2e\nvar _ = \"examples\"\n")},
	}
	got, err := examplesReaders(tree)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestExamplesReaders_ReturnsTheParseErrorOfATestFile(t *testing.T) {
	t.Parallel()
	tree := fstest.MapFS{
		"internal/a/broken_test.go": {Data: []byte("package a\nvar = \n")},
		"cmd/beehest/ok_test.go":    {Data: []byte("package main\n")},
	}
	_, err := examplesReaders(tree)
	require.ErrorContains(t, err, path.Join("internal", "a", "broken_test.go"))
}

func TestExamplesReaders_ReturnsTheErrorOfAMissingRoot(t *testing.T) {
	t.Parallel()
	_, err := examplesReaders(fstest.MapFS{"internal/a/ok_test.go": {Data: []byte("package a\n")}})
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestExamplesReaders_AllowsTheNamedConstantOfTheNamedFileAndNothingElse(t *testing.T) {
	t.Parallel()
	const decl = "package main\nconst methodExample = \"examples/remediation\"\n"
	tree := fstest.MapFS{
		"internal/a/ok_test.go":          {Data: []byte("package a\n")},
		"cmd/beehest/tree_names_test.go": {Data: []byte(decl)},
		"cmd/beehest/other_test.go":      {Data: []byte(decl)},
	}
	got, err := examplesReaders(tree)
	require.NoError(t, err)
	require.Equal(t, []string{"cmd/beehest/other_test.go"}, got, "the same constant in another file is a read")

	tree["cmd/beehest/tree_names_test.go"] = &fstest.MapFile{Data: []byte(decl + "const other = \"examples/local\"\n")}
	got, err = examplesReaders(tree)
	require.NoError(t, err)
	require.Equal(t, []string{"cmd/beehest/other_test.go", "cmd/beehest/tree_names_test.go"}, got, "another constant of the named file is a read")
}

func TestExamplesReaders_AVarALocalOrAComputedConstOfTheNamedConstantIsARead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src string }{
		{"a package var", "package main\nvar methodExample = \"examples/remediation\"\n"},
		{"a local var", "package main\nfunc f() { var methodExample = \"examples/local\"; _ = methodExample }\n"},
		{"a local const", "package main\nfunc f() { const methodExample = \"examples/local\" }\n"},
		{"a const with a computed value", "package main\nconst methodExample = prefix + \"examples/remediation\"\n"},
		{"a const of two names", "package main\nconst methodExample, other = \"examples/remediation\", \"x\"\n"},
	} {
		tree := fstest.MapFS{
			"internal/a/ok_test.go":          {Data: []byte("package a\n")},
			"cmd/beehest/tree_names_test.go": {Data: []byte(c.src)},
		}
		got, err := examplesReaders(tree)
		require.NoError(t, err, c.name)
		require.Equal(t, []string{"cmd/beehest/tree_names_test.go"}, got, c.name)
	}
}

func TestExamplesReaders_AConstWithoutAValueInTheNamedFileIsNoReadAndNoPanic(t *testing.T) {
	t.Parallel()
	tree := fstest.MapFS{
		"internal/a/ok_test.go":          {Data: []byte("package a\n")},
		"cmd/beehest/tree_names_test.go": {Data: []byte("package main\nconst (\n\ta = \"x\"\n\tmethodExample\n)\n")},
	}
	got, err := examplesReaders(tree)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestAllowedExampleConstants_EachIsDeclaredWithAnExamplesPathInItsFile(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	tree := os.DirFS(root)
	for file, name := range allowedExampleConstants() {
		src, readErr := fs.ReadFile(tree, file)
		require.NoError(t, readErr, file)
		parsed, parseErr := parser.ParseFile(token.NewFileSet(), file, src, parser.SkipObjectResolution)
		require.NoError(t, parseErr, file)
		found := false
		ast.Inspect(parsed, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if ok && len(spec.Names) == 1 && spec.Names[0].Name == name && len(spec.Values) == 1 {
				lit, isLit := spec.Values[0].(*ast.BasicLit)
				found = found || (isLit && namesExamplesFolder(strings.Trim(lit.Value, "\"`")))
			}
			return true
		})
		require.True(t, found, "%s declares no constant %s with a path of the examples folder: remove the entry from allowedExampleConstants", file, name)
	}
}

func TestReaderDrift_NamesAReadOutsideTheListAndAStaleEntry(t *testing.T) {
	t.Parallel()
	unlisted, stale := readerDrift([]string{"a_test.go", "new_test.go"}, []string{"a_test.go", "gone_test.go"})
	require.Equal(t, []string{"new_test.go"}, unlisted)
	require.Equal(t, []string{"gone_test.go"}, stale)

	unlisted, stale = readerDrift([]string{"a_test.go"}, []string{"a_test.go"})
	require.Empty(t, unlisted)
	require.Empty(t, stale)
}

func TestAllowedExampleReaders_ListsEachFileOnceInOrder(t *testing.T) {
	t.Parallel()
	list := allowedExampleReaders()
	require.True(t, slices.IsSorted(list), "keep the list sorted")
	require.Len(t, slices.Compact(slices.Clone(list)), len(list), "a file is listed twice")
}
