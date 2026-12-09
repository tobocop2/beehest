package forge

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/tobocop2/beehest/internal/model"
)

// mentionRun is one run of the characters an item id or a #N reference is made of. The text of a pull request is cut into such runs.
var mentionRun = regexp.MustCompile(`[\w#.-]+`)

// Mention is the text a pull request holds when it names the item: #N for a bare number, the id for any other.
func Mention(item string) string {
	if model.IsDigits(item) {
		return "#" + item
	}

	return item
}

// NamedIn reports whether the text holds the term as a whole run. One full stop that ends a sentence after the term does not count as part of it.
func NamedIn(text, term string) bool {
	for _, run := range mentionRun.FindAllString(text, -1) {
		if run == term || run == term+"." {
			return true
		}
	}

	return false
}

// NamingPulls lists the pull requests whose title or body names the item as a whole run, in every state. An item that is no bare number has none.
// The search of the forge also matches a longer number, so the rows are filtered again.
func NamingPulls(ctx context.Context, reads HistoryReads, item string) ([]model.PullRequest, error) {
	if !model.IsDigits(item) {
		return nil, nil
	}

	term := Mention(item)

	found, err := reads.SearchPulls(ctx, term+" in:title,body")
	if err != nil {
		return nil, fmt.Errorf("search the pull requests that name item %s: %w", item, err)
	}

	return slices.DeleteFunc(found, func(row model.PullRequest) bool { return !NamedIn(row.Title, term) && !NamedIn(row.Body, term) }), nil
}
