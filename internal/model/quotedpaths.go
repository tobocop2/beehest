package model

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// quotedPathsLimit is the most paths that QuotedPaths names.
	quotedPathsLimit = 20
	// quotedPathLimit is the most bytes of one path in quotes, with its escapes.
	quotedPathLimit = 200
)

// QuotedPaths lists paths for a prompt or a question: one path on each line, in quotes with escapes, so no name can add a line of its own.
// It cuts a long path and marks the cut. After quotedPathsLimit paths, one line gives the number left out. No path gives an empty text.
func QuotedPaths(paths []string) string {
	lines := make([]string, 0, quotedPathsLimit+1)

	for _, path := range paths[:min(len(paths), quotedPathsLimit)] {
		lines = append(lines, quotedPath(path))
	}

	if more := len(paths) - quotedPathsLimit; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}

	return strings.Join(lines, "\n")
}

// quotedPath quotes the path and cuts it between two characters, never inside an escape.
func quotedPath(path string) string {
	if quoted := strconv.Quote(path); len(quoted) <= quotedPathLimit {
		return quoted
	}

	var kept strings.Builder

	for rest := path; ; {
		_, size := utf8.DecodeRuneInString(rest)
		one := strings.TrimSuffix(strings.TrimPrefix(strconv.Quote(rest[:size]), `"`), `"`)

		if kept.Len()+len(one)+len(`""`) > quotedPathLimit {
			return `"` + kept.String() + `" (cut)`
		}

		kept.WriteString(one)

		rest = rest[size:]
	}
}
