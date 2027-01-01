package examples_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sqlText matches the SQL that a script gives to sqlite3: a quoted text that starts a statement, or a here-document with the tag SQL. A pair of single quotes is one quote, as testscript reads it.
var sqlText = regexp.MustCompile(`'\s*(?:SELECT|INSERT|UPDATE|DELETE|DROP|WITH|CREATE)\b(?:''|[^'])*'` +
	`|"\s*(?:SELECT|INSERT|UPDATE|DELETE|DROP|WITH|CREATE)\b(?:\\.|[^"\\])*"` +
	`|<<-?SQL\b(?s:.*?)\nSQL\b`)

// quotedValue matches a text in double quotes where SQL expects a value: after a comparison, LIKE or a concatenation, or first in the list of IN or VALUES.
var quotedValue = regexp.MustCompile(`(?:=|<|>|\bLIKE|\|\||\b(?:IN|VALUES)\s*\()\s*\\?"`)

// doubleQuotedValues returns each SQL text that writes a value in double quotes. SQL reads double quotes as the name of a column, and only some builds of sqlite3 accept a text there.
func doubleQuotedValues(text string) []string {
	return slices.DeleteFunc(sqlText.FindAllString(text, -1), func(statement string) bool {
		return !quotedValue.MatchString(statement)
	})
}

func TestDoubleQuotedValues_FindsATextValueAndNoColumnName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, text string
		found      int
	}{
		{"compares_a_value", `exec sqlite3 a.db 'SELECT v FROM t WHERE id = "a"'`, 1},
		{"matches_a_pattern", `exec sqlite3 a.db 'SELECT v FROM t WHERE day LIKE "2%"'`, 1},
		{"joins_a_value_in_a_shell_string", `sqlite3 a.db "SELECT seq || \":\" || h FROM t"`, 1},
		{"spans_two_lines", "exec sqlite3 a.db 'SELECT COUNT(*) FROM t\n WHERE a<>\"b\"'", 1},
		{"lists_a_value", `sqlite3 a.db 'DELETE FROM t WHERE id IN ("a")'`, 1},
		{"reads_a_here_document", "sqlite3 a.db <<SQL\nDELETE FROM t WHERE day = \"$day\";\nSQL\n", 1},
		{"takes_single_quotes_in_a_test_script", `exec sqlite3 a.db 'SELECT v FROM t WHERE id = ''a'''`, 0},
		{"takes_single_quotes_in_a_shell_string", `sqlite3 a.db "SELECT v FROM t WHERE id='$1';" || die "no"`, 0},
		{"takes_a_column_name", `sqlite3 a.db 'SELECT "order" FROM t'`, 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Len(t, doubleQuotedValues(test.text), test.found)
		})
	}
}

func TestScripts_NoSQLValueIsInDoubleQuotes(t *testing.T) {
	t.Parallel()

	var read int

	for _, root := range []string{".", "../cmd/beehest/testdata", "../scripts", "../docs"} {
		files := os.DirFS(root)

		require.NoError(t, fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !slices.Contains([]string{".sh", ".txt", ".md", ".sql"}, filepath.Ext(path)) {
				return err
			}

			text, err := fs.ReadFile(files, path)
			if err != nil {
				return err
			}

			if strings.Contains(string(text), "sqlite3") {
				read++
			}

			name := filepath.Join(root, path)
			assert.Empty(t, doubleQuotedValues(string(text)), "%s: write the value in single quotes", name)

			if filepath.Ext(path) == ".sql" {
				assert.NotRegexp(t, quotedValue, string(text), "%s: write the value in single quotes", name)
			}

			return nil
		}))
	}

	assert.NotZero(t, read, "the walk read no script that runs sqlite3")
}
