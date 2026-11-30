package workflow_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reviewCallHead = "0123456789abcdef0123456789abcdef01234567"

func TestCheck_PRReviewTakesAFullHeadAndAKnownEvent(t *testing.T) {
	t.Parallel()

	good := `pr_review(head = "` + reviewCallHead + `", event = "request_changes", text = "t", key = "k", pr = 3, failure = "return", name = "r")`
	require.Empty(t, checkText(t, "def main(item):\n    "+good+"\n"), "control: the whole call passes")

	cases := []struct{ name, call, want string }{
		{"a short head", `pr_review(head = "0123456", event = "comment", text = "t", key = "k")`, "head must be a full 40-character commit id"},
		{"an empty head", `pr_review(head = "", event = "comment", text = "t", key = "k")`, "head must be a full 40-character commit id"},
		{"a head that is not hex", `pr_review(head = "` + strings.Repeat("g", 40) + `", event = "comment", text = "t", key = "k")`, "head must be a full 40-character commit id"},
		{"no head", `pr_review(event = "comment", text = "t", key = "k")`, "pr_review needs the `head` keyword"},
		{"no event", `pr_review(head = "` + reviewCallHead + `", text = "t", key = "k")`, "pr_review needs the `event` keyword"},
		{"an unknown event", `pr_review(head = "` + reviewCallHead + `", event = "dismiss", text = "t", key = "k")`, `event is "dismiss". Use one of: approve, request_changes, comment`},
		{"an empty text", `pr_review(head = "` + reviewCallHead + `", event = "comment", text = "", key = "k")`, "text must not be empty"},
		{"an unknown failure mode", `pr_review(head = "` + reviewCallHead + `", event = "comment", text = "t", key = "k", failure = "ignore")`, "failure"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    "+tc.call+"\n")

			require.NotEmpty(t, got)
			assert.Contains(t, got[0], tc.want)
		})
	}
}
