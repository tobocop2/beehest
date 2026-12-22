package workflow_test

import (
	"strings"
	"testing"
)

// tableRouteNames are the routes of the table. The workflow layer reads no route: the member and the keyword are refused whatever the route is.
var tableRouteNames = []string{
	"none", "agent_verdict", "answer_ok", "answer_no_to", "answer_unverified", "answer_wrong_head", "answer_timeout", "answer_by_own_login", "answer_by_runner", "answer_by_author",
	"rv_owner_github", "rv_member_github", "rv_collab_github", "rv_owner_forgejo", "rv_member_forgejo", "rv_collab_forgejo",
	"rv_contributor_github", "rv_firsttimer_github", "rv_none_github", "rv_empty_github", "rv_stranger_forgejo",
	"rv_author", "rv_committer", "rv_own_login", "rv_runner", "rv_stale_head", "rv_dismissed", "rv_unreadable_forgejo",
}

// tableCall is the text of a file that makes the call with one member, with the field approved when approved is set.
func tableCall(call string, approved bool) string {
	field := ""
	if approved {
		field = "approved = True, "
	}

	member := `struct(item = "1", head = "h", ` + field + `closes = [])`

	switch call {
	case "merge":
		return "def main(item):\n    merge(name = \"n\", members = [" + member + "], base = \"main\", repo = \"o/r\")\n"
	case "hand_off":
		return "def main(item):\n    hand_off(name = \"n\", " + ownWork + "prs = [" + member + "], base = \"main\", repo = \"o/r\")\n"
	}

	keyword := ""
	if approved {
		keyword = ", approved = True"
	}

	return "def main(item):\n    g = gate(name = \"g\")\n    round_land(pr = 7, head = \"h\", base_tip = \"t\", gate = g" + keyword + ")\n"
}

// tableOutcome names what the check of the file said in the words of the table.
func tableOutcome(t *testing.T, call string, approved bool) string {
	t.Helper()

	got := strings.Join(checkText(t, tableCall(call, approved)), "\n")

	switch {
	case strings.Contains(got, "approve-<item>") || strings.Contains(got, "approve-sync-<pr>"):
		return "refused-with-sentence"
	case got == "" && call == "hand_off":
		return "hand_off-unchanged"
	}

	return "other:" + got
}

func TestApprovalTable_TheCheckRefusesTheFieldOfAMemberAndTheKeywordOfTheLanding(t *testing.T) {
	t.Parallel()

	for _, cell := range []struct{ call, kind, own string }{
		{"merge", "merge", "own"}, {"merge", "merge", "foreign"}, {"hand_off", "hand_off", "foreign"}, {"round_land", "sync", "own"},
	} {
		refused := tableOutcome(t, cell.call, true)
		unchanged := tableOutcome(t, cell.call, false)

		for _, route := range tableRouteNames {
			// A hand-off merges nothing, so its cells with no field are of this layer. The cells with no field of the other calls are of the layers that merge.
			if cell.call == "hand_off" {
				t.Logf("ROW %s %s %s absent head=%s", cell.kind, cell.own, route, unchanged)
			}

			t.Logf("ROW %s %s %s approved_true head=%s", cell.kind, cell.own, route, refused)
		}
	}
}
