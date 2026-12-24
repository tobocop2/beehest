package flow

import (
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/step"
)

// blockGroups gives the group of each builtin of the module, in the order that the generated documents show them: the ones to learn first are at the top of their group.
// A builtin that is in no line has no group, and the generator of the documents refuses it.
const blockGroups = `
Do work: agent command gate write sandbox host_up host_teardown
Wait and talk: wait sleep send recv publish progress stream
Run many: spawn gather first_of cancel run_read lease_take lease_release
Deliver: push pr_open pr_review merge pr_checks pr_feedback pr_thread_resolve pr_comment pr_edit pr_read pr_state pr_fetch pr_list pr_merged pr_history pr_closing pr_take preflight ci_sweep push_tag hand_off landing_proof base_tip
Items and issues: item_read item_list item_create item_comment item_status item_stop issue_state issue_edit issue_assignees keep_issues closing_references
Rounds: round_pass next_pass round_cut round_sync round_land integration_pull
Read the run and match text: facts env now earlier_calls earlier_reads patched struct paths_outside forbidden_patterns
`

// grouped sets the group of each builtin and puts the builtins in the order of blockGroups. A builtin with no group stays at the end.
func grouped(builtins []step.Builtin) []step.Builtin {
	groups, ranks := map[string]string{}, map[string]int{}

	for line := range strings.SplitSeq(blockGroups, "\n") {
		title, names, _ := strings.Cut(line, ": ")
		for _, name := range strings.Fields(names) {
			groups[name], ranks[name] = title, len(ranks)
		}
	}

	rank := func(name string) int {
		if at, listed := ranks[name]; listed {
			return at
		}

		return len(ranks)
	}

	for i := range builtins {
		builtins[i].Group = groups[builtins[i].Name]
	}

	slices.SortStableFunc(builtins, func(a, b step.Builtin) int { return rank(a.Name) - rank(b.Name) })

	return builtins
}
