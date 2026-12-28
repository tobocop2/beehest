package main

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
)

// openNine is the answer of gh to the list of a branch with one pull request: number 9, open, with its head in this repository.
const openNine = `[{"data":{"repository":{"list":{"totalCount":1,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"number":9,"state":"OPEN","isCrossRepository":false}]}}}}]`

// ghPull is a fake gh with one open pull request of the active account. It prints a text as gh 2.101.0 does: --jq adds one line break after it, also after an empty text.
type ghPull struct {
	title, body string
	writes      []string
}

func (g *ghPull) Run(_ context.Context, args []string) model.CommandResult {
	call := strings.Join(args, " ")

	switch {
	case strings.HasPrefix(call, "api graphql ") && strings.Contains(call, "headRefName:$h"):
		return model.CommandResult{Stdout: openNine}
	case strings.HasSuffix(call, "--json body --jq .body"):
		return model.CommandResult{Stdout: g.body + "\n"}
	case strings.HasSuffix(call, "--json title --jq .title"):
		return model.CommandResult{Stdout: g.title + "\n"}
	case strings.HasSuffix(call, "--json author"):
		return model.CommandResult{Stdout: `{"author":{"login":"me"}}` + "\n"}
	case call == "api user --jq .login":
		return model.CommandResult{Stdout: "me\n"}
	case strings.HasPrefix(call, "api graphql "):
		return model.CommandResult{Stdout: `{"data":{"repository":{"issueOrPullRequest":{"authorAssociation":"OWNER"}}}}`}
	case strings.HasPrefix(call, "pr edit 9 "):
		return g.edit(args[len(args)-2], args[len(args)-1])
	}

	return model.CommandResult{ExitCode: 1, Stderr: "the fake gh does not know the call: " + call}
}

// edit stores the text of the flag as it is.
func (g *ghPull) edit(flag, text string) model.CommandResult {
	g.writes = append(g.writes, flag+" "+text)

	if flag == "--body" {
		g.body = text
	} else {
		g.title = text
	}

	return model.CommandResult{}
}

// editOnGitHub runs the edit of the engine over the GitHub adapter and the fake gh.
func editOnGitHub(t *testing.T, gh *ghPull, req flow.EditRequest) (flow.EditResult, error) {
	t.Helper()

	built, err := github.New("o/r", gh)
	require.NoError(t, err)

	return openOver(built).Edit(t.Context(), "p", "bb-1", req)
}

func TestPullsEdit_OnGitHubABodyThatNobodyChangedIsReplaced(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ stands, expect string }{
		"a plain text": {"old\n\nAddresses #12", "old\n\nAddresses #12"},
		"a text that ends with its own line breaks":  {"old\n\n", "old\n\n"},
		"an empty text that the call does not name":  {"", ""},
		"a text with CRLF":                           {"old\r\nmore\r\n", "old\nmore\n"},
		"a text of only line breaks":                 {"\n\n", "\n\n"},
		"a text that alpha.11 recorded":              {"old", "old\n"},
		"line breaks at the end, as alpha.11 did it": {"old\n\n", "old\n\n\n"},
		"an empty text that alpha.11 recorded":       {"", "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gh := &ghPull{title: "The change", body: tc.stands}

			got, err := editOnGitHub(t, gh, flow.EditRequest{Title: "The change", ExpectTitle: "The change", Body: "new", ExpectBody: tc.expect})

			require.NoError(t, err)
			assert.Equal(t, flow.EditResult{Number: 9, Changed: true, Title: "The change", Body: "new", OldBody: tc.stands}, got, "the old body is the text on GitHub, with no line break of gh")
			assert.Equal(t, []string{"--body new"}, gh.writes)
		})
	}
}

func TestPullsEdit_OnGitHubABodyThatIsThereAlreadyIsNotWritten(t *testing.T) {
	t.Parallel()

	gh := &ghPull{title: "The change", body: "new"}

	got, err := editOnGitHub(t, gh, flow.EditRequest{Body: "new", ExpectBody: "old"})

	require.NoError(t, err)
	assert.Equal(t, flow.EditResult{Number: 9, Body: "new"}, got)
	assert.Empty(t, gh.writes)
}

// alpha.11 read a title with no extra line break, so an expected title with one is another title.
func TestPullsEdit_OnGitHubAnExpectedTitleWithOneMoreLineBreakIsRefused(t *testing.T) {
	t.Parallel()

	gh := &ghPull{title: "The change", body: "old"}

	_, err := editOnGitHub(t, gh, flow.EditRequest{Title: "Other", ExpectTitle: "The change\n"})

	require.ErrorIs(t, err, errTextMoved)
	assert.Empty(t, gh.writes)
}

func TestPullsEdit_OnGitHubTheWordsOfAPersonStay(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ stands, expect string }{
		"other words":                           {"words of a person", "old"},
		"words after the text of the run":       {"old\nand a person", "old"},
		"a line break that a person added":      {"old\n", "old"},
		"other words, and alpha.11 recorded it": {"words of a person", "old\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gh := &ghPull{title: "The change", body: tc.stands}

			got, err := editOnGitHub(t, gh, flow.EditRequest{Title: "Other", Body: "new", ExpectBody: tc.expect})

			require.ErrorIs(t, err, errTextMoved)
			assert.Equal(t, flow.EditResult{Number: 9, Title: "The change", Body: tc.stands}, got, "the result shows the text on GitHub, with no line break of gh")
			assert.Empty(t, gh.writes)
			assert.Equal(t, tc.stands, gh.body)
		})
	}
}
