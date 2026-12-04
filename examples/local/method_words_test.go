package local_test

import (
	"bytes"
	"io/fs"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// methodWords are the words that belong to the method of one owner. The local example is for a project with no method, so no file of it holds one.
// Each word is spelled from fragments, so this file does not match itself.
var methodWords = regexp.MustCompile(`(?i)\b(ro` + `unds?|la` + `nes?|orchestr` + `at\w*|remedia` + `tion|pro` + `files?)\b`)

// methodWordsIn returns one line for each method word that the file holds. A binary file holds none.
func methodWordsIn(rel string, data []byte) []string {
	if bytes.IndexByte(data, 0) >= 0 || !methodWords.Match(data) {
		return nil
	}

	return []string{rel + " matches " + methodWords.String()}
}

func TestMethodWordsIn_RefusesEachMethodWordInAnyCaseAndSkipsBinaryData(t *testing.T) {
	t.Parallel()

	for _, word := range []string{"ro" + "und", "Ro" + "unds", "la" + "ne", "orchestr" + "ator", "remedia" + "tion", "pro" + "file"} {
		require.NotEmpty(t, methodWordsIn("workflow.star", []byte("# a "+word+" here")), word)
	}

	require.Empty(t, methodWordsIn("workflow.star", []byte("# a plain comment, and a pro"+"filer is no word of the method")))
	require.Empty(t, methodWordsIn("blob", []byte("ro"+"und\x00")), "a binary file holds none")
}

func TestLocalExample_HoldsNoMethodWord(t *testing.T) {
	t.Parallel()

	tree := os.DirFS(".")
	scanned := 0

	var hits []string

	require.NoError(t, fs.WalkDir(tree, ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		data, readErr := fs.ReadFile(tree, rel)
		if readErr != nil {
			return readErr
		}

		scanned++
		hits = append(hits, methodWordsIn(rel, data)...)

		return nil
	}))

	require.Greater(t, scanned, 4, "the scan reads the files of the example")
	require.Empty(t, hits, "the local example is for a project with no method:\n%v", hits)
}
