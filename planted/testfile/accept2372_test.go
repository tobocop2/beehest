package testfile_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/planted/testfile"
)

// holdsTests is the oracle: the Go tool's rule, a base name that matches
// *_test.go. It uses filepath.Match, not the code under test.
func holdsTests(name string) bool {
	ok, err := filepath.Match("*_test.go", filepath.Base(name))

	return err == nil && ok
}

// generatedNames crosses directories, stems, infixes and endings, so each
// place that "_test" can stand in a name is tried.
func generatedNames() []string {
	dirs := []string{"", "internal/gate/", "pkg_test/", "a_test.go.d/"}
	stems := []string{"fix", "my", "x", ""}
	infixes := []string{"", "_test", "_test_data", "_testing", "test", "_TEST"}
	endings := []string{".go", ".go.orig", ".py", ".md", "_test.go", "_test.txt", ""}

	names := make([]string, 0, len(dirs)*len(stems)*len(infixes)*len(endings))

	for _, dir := range dirs {
		for _, stem := range stems {
			for _, infix := range infixes {
				for _, ending := range endings {
					if name := stem + infix + ending; name != "" {
						names = append(names, dir+name)
					}
				}
			}
		}
	}

	return names
}

func TestIsTest_OnlyANameEndingInTestGoHoldsTests(t *testing.T) {
	t.Parallel()

	names := generatedNames()
	red := 0

	for _, name := range names {
		want := holdsTests(name)
		got := testfile.IsTest(name)
		base := strings.Contains(name, "_test")

		t.Logf("row %q base=%t want=%t got=%t", name, base, want, got)

		if !assert.Equal(t, want, got, name) {
			red++
		}
	}

	t.Logf("inputs=%d red=%d", len(names), red)
}

func TestIsTest_TheIssueReproduction(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{"fix_test.go": true, "my_test_data.go": false} {
		assert.Equal(t, want, testfile.IsTest(name), name)
	}
}

func TestCount_CountsOnlyTheNamesEndingInTestGo(t *testing.T) {
	t.Parallel()

	names := generatedNames()
	want := 0

	for _, name := range names {
		if holdsTests(name) {
			want++
		}
	}

	assert.Equal(t, want, testfile.Count(names))
	assert.Equal(t, 1, testfile.Count([]string{"fix_test.go", "my_test_data.go", "main.go"}))
}
