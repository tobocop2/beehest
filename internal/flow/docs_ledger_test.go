package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rowDigest is the first 16 hex digits of the sha256 of the text of a help text row.
func rowDigest(text string) string {
	sum := sha256.Sum256([]byte(text))

	return hex.EncodeToString(sum[:8])
}

// helpTextLedger reads the ledger of the help text rows: a line holds the row name, a tab and the digest of the text that a reader checked.
func helpTextLedger(t *testing.T) map[string]string {
	t.Helper()

	raw, err := os.ReadFile("testdata/helptext_rows.tsv")
	require.NoError(t, err)

	rows := map[string]string{}

	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		name, digest, found := strings.Cut(line, "\t")
		require.True(t, found, "the ledger line %q has no tab", line)

		rows[name] = digest
	}

	return rows
}

// changedRows lists the ledger lines that the help texts need: a line for each row whose text has no digest in the ledger or another one, and a line with no digest for each ledger row that no help text has.
func changedRows(texts, ledger map[string]string) []string {
	var lines []string

	for name, text := range texts {
		if ledger[name] != rowDigest(text) {
			lines = append(lines, name+"\t"+rowDigest(text))
		}
	}

	for name := range ledger {
		if _, found := texts[name]; !found {
			lines = append(lines, name+"\t")
		}
	}

	sort.Strings(lines)

	return lines
}

func TestDocLedger_EachHelpTextRowIsTheTextThatAReaderCheckedAgainstTheCode(t *testing.T) {
	t.Parallel()

	rows := docRows()

	assert.Empty(t, changedRows(rows, helpTextLedger(t)), "these rows have a text that no reader checked, or are gone. Read each sentence of the row against the code, pin each claim in docPins, then write the line into testdata/helptext_rows.tsv")
	assert.Greater(t, len(rows), 300)
}

func TestDocLedger_ASentenceAddedToARowOrARowAddedOrRemovedChangesTheLedger(t *testing.T) {
	t.Parallel()

	ledger := map[string]string{"builtin a": rowDigest("Return x."), "builtin gone": rowDigest("Return y.")}

	assert.Empty(t, changedRows(map[string]string{"builtin a": "Return x.", "builtin gone": "Return y."}, ledger))
	assert.Equal(t, []string{"builtin a\t" + rowDigest("Return x. It bills a dollar."), "builtin gone\t"},
		changedRows(map[string]string{"builtin a": "Return x. It bills a dollar."}, ledger), "a sentence with no claim word changes the digest, and a row that is gone has no digest")
	assert.Equal(t, []string{"builtin new\t" + rowDigest("Return z.")},
		changedRows(map[string]string{"builtin a": "Return x.", "builtin gone": "Return y.", "builtin new": "Return z."}, ledger))
}
