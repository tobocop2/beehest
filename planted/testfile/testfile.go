// Package testfile decides whether a file holds tests.
package testfile

import "strings"

// IsTest reports whether the file of the name holds tests.
func IsTest(name string) bool {
	return strings.HasSuffix(name, "_test.go")
}

// Count returns how many of the names hold tests.
func Count(names []string) int {
	count := 0

	for _, name := range names {
		if IsTest(name) {
			count++
		}
	}

	return count
}
