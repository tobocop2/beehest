package jira

import (
	"strings"
	"unicode"

	"github.com/tobocop2/beehest/internal/store"
)

// quote returns text as a JQL string. A control character cannot be written in one, so it is refused.
func quote(text string) (string, error) {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return "", store.Refuse("jira: %q holds a control character, which a JQL text cannot carry", text)
	}

	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`, nil
}

// listJQL is the query of the open list: the open issues of the project that are not epics, narrowed by the filter of the project file and by the label.
// The query is bounded by the project, as the search of Jira requires, and ordered by key, so the list has one order.
func listJQL(set Settings, label string) (string, error) {
	parts := []string{"project = " + set.Project, "statusCategory != Done", "issuetype != Epic"}

	if set.JQL != "" {
		parts = append(parts, "("+set.JQL+")")
	}

	if label != "" {
		quoted, err := quote(label)
		if err != nil {
			return "", err
		}

		parts = append(parts, "labels = "+quoted)
	}

	return strings.Join(parts, " AND ") + " ORDER BY key ASC", nil
}

// keyJQL is the query that finds the issues whose description holds the marker line of the key.
func keyJQL(set Settings, key string) (string, error) {
	quoted, err := quote(`"` + store.Marker(key) + `"`)
	if err != nil {
		return "", err
	}

	return "project = " + set.Project + " AND description ~ " + quoted, nil
}
