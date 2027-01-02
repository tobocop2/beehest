package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheck_ReportsAFieldThatTheResultOfABuiltinDoesNotHave(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, call, want string }{
		{"agent", `agent(prompt = "p", model = "m")`, "3:11 haed is not a field of the result of agent. It has: text, session, transcript, head_sha, violations, stop, cost_usd, cost_estimated, cost_unknown, input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, rewrote, committed, skills, commit_subject, commit_body, uncommitted."},
		{"merge", `merge(name = "n", members = [struct(item = "1", head = "h", closes = [])], base = "b", repo = "r")`, "3:11 haed is not a field of the result of merge. It has: merged, rejected, deferred, rest, moved, reason, tip."},
		{"hand_off", `hand_off(name = "n", ` + ownWork + `prs = [struct(item = "1", head = "h", closes = [])], base = "b", repo = "r")`, "3:11 haed is not a field of the result of hand_off. It has: merged, rejected, deferred, tip, tree, gates, findings, note, unproven, moved, host_loss, host_losses."},
		{"command", `command(run = ["a"])`, "3:11 haed is not a field of the result of command. It has: stdout, stderr, rc, attempts, error."},
		{"gate", `gate()`, "3:11 haed is not a field of the result of gate. It has: passed, head, tree, report, steps, required, host_loss, host_losses, step, failure."},
		{"gather", `gather([], failure = "return")`, "3:11 haed is not a field of the result of gather. It has: results."},
		{"item_comment", `item_comment(id = "1", text = "t", key = "k")`, "3:11 haed is not a field of the result of item_comment. It has: id."},
		{"item_create", `item_create(title = "t", key = "k")`, "3:11 haed is not a field of the result of item_create. It has: id, created, error."},
		{"item_status", `item_status(id = "1", status = "open")`, "3:11 haed is not a field of the result of item_status. It has: id, status."},
		{"pr_open", `pr_open(title = "t", base = "b")`, "3:11 haed is not a field of the result of pr_open. It has: number, created, stack."},
		{"preflight", `preflight()`, "3:11 haed is not a field of the result of preflight. It has: ok, stop, code, reason."},
		{"item_list", `item_list()`, "3:11 haed is not a field of the result of item_list. It has: items."},
		{"pr_list", `pr_list()`, "3:11 haed is not a field of the result of pr_list. It has: pulls."},
		{"run_read", `run_read(items = ["1"])`, "3:11 haed is not a field of the result of run_read. It has: runs, free."},
		{"pr_closing", `pr_closing()`, "3:11 haed is not a field of the result of pr_closing. It has: found, issues, forge, error."},
		{"base_tip", `base_tip(base = "main", members = [])`, "3:11 haed is not a field of the result of base_tip. It has: commit, refused, tree."},
		{"landing_proof", `landing_proof(base = "main", start = struct(commit = "c", tree = "t"), end = struct(commit = "c", tree = "t"), landed = [])`, "3:11 haed is not a field of the result of landing_proof. It has: unproven."},
		{"issue_state", `issue_state(number = 7)`, "3:11 haed is not a field of the result of issue_state. It has: state, found, error."},
		{"earlier_reads", `earlier_reads(kind = "wait", name = "n")`, "3:11 haed is not a field of the result of earlier_reads. It has: reads."},
		{"pr_edit", `pr_edit(body = "b")`, "3:11 haed is not a field of the result of pr_edit. It has: number, changed, title, body, old_title, old_body, error."},
		{"pr_checks", `pr_checks()`, "3:11 haed is not a field of the result of pr_checks. It has: number, head, state, moved, total, passed, failed, pending, skipped, missing, checks."},
		{"pr_feedback", `pr_feedback()`, "3:11 haed is not a field of the result of pr_feedback. It has: found, number, threads, reviews, omitted, unresolved."},
		{"pr_thread_resolve", `pr_thread_resolve(thread = "t")`, "3:11 haed is not a field of the result of pr_thread_resolve. It has: number, resolved, changed, error."},
		{"issue_edit", `issue_edit(add = ["bug"])`, "3:11 haed is not a field of the result of issue_edit. It has: number, changed, labels, milestone, added, removed, old_milestone, error."},
		{"pr_history", `pr_history()`, "3:11 haed is not a field of the result of pr_history. It has: pulls."},
		{"push_tag", `push_tag(tag = "v1", head = "0123456789012345678901234567890123456789")`, "3:11 haed is not a field of the result of push_tag. It has: tag, head."},
		{"spawn", `spawn(["1"])`, "3:11 haed is not a field of the result of spawn. It has: runs."},
		{"wait", `wait()`, "3:11 haed is not a field of the result of wait. It has: answer, answers, timed_out, verified."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    x = "+tc.call+"\n    y = x.haed\n    z = x.haed\n")

			require.NotEmpty(t, got)
			assert.Contains(t, got[0], tc.want)
		})
	}
}

func TestCheck_AcceptsTheCommitMessageFieldsOfAnAgentResult(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    a = agent(prompt = \"p\", model = \"m\")\n    command(run = [\"x\", a.commit_subject, a.commit_body])\n")

	assert.Empty(t, got)
}

func TestCheck_AcceptsEachFieldThatABuiltinReturns(t *testing.T) {
	t.Parallel()

	got := checkText(t, `def main(item):
    a = agent(prompt = "p", model = "m", outputs = ["verdict", "findings"])
    b = merge(name = "n", members = [struct(item = "1", head = "h", closes = [])], base = "b", repo = "r")
    c = command(run = ["a"])
    g = gate()
    h = gather([], failure = "return")
    i = item_create(title = "t", key = "k")
    s = spawn(["1"])
    w = wait()
    command(run = ["x", a.text, a.verdict, a.findings, a.session, a.transcript, a.head_sha, a.violations, a.stop, a.cost_usd, a.rewrote, b.merged, b.tip, b.rest, b.moved, b.reason, c.stdout, c.rc])
    command(run = ["x", g.passed, g.head, g.tree, g.report, h.results, i.id, i.created, s.runs, w.answer, b.rejected, b.deferred])
`)

	assert.Empty(t, got)
}

func TestCheck_AnAgentWithLiteralOutputsHasThemAsFields(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    out = agent(prompt = \"p\", model = \"m\", outputs = [\"verdict\"])\n    command(run = [out.verdikt])\n    command(run = [out.verdict])\n")

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "3:24 verdikt is not a field of the result of agent. It has: text, session, transcript, head_sha, violations, stop, cost_usd, cost_estimated, cost_unknown, input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, rewrote, committed, skills, commit_subject, commit_body, uncommitted, verdict.")
}

func TestCheck_AnAgentWhoseOutputsAreNotLiteralHasItsOwnFieldsLeftToTheRun(t *testing.T) {
	t.Parallel()

	got := checkText(t, `def main(item):
    names = ["verdict"]
    a = agent(prompt = "p", model = "m", outputs = names)
    b = agent(prompt = "p", model = "m", outputs = ["verdict", names[0]])
    c = agent(prompt = "p", model = "m", **{"outputs": names})
    d = agent(prompt = "p", model = "m", outputs = names + ["x"])
    command(run = [a.verdikt, b.verdikt, c.verdikt, d.verdikt])
`)

	assert.Empty(t, got)
}

func TestCheck_AnAgentWithATupleOfOutputsIsRead(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    a = agent(prompt = \"p\", model = \"m\", outputs = (\"verdict\",))\n    command(run = [a.verdict, a.nope])\n")

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "nope is not a field of the result of agent")
}

func TestCheck_ANameThatTheCheckCannotKnowIsLeftToTheRun(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"reassigned":            "def main(item):\n    x = command(run = [\"a\"])\n    x = struct(haed = 1)\n    command(run = [x.haed])\n",
		"reassigned by loop":    "def main(item):\n    x = command(run = [\"a\"])\n    for x in [struct(haed = 1)]:\n        command(run = [x.haed])\n",
		"reassigned by augment": "def main(item):\n    x = command(run = [\"a\"])\n    x += struct(haed = 1)\n    command(run = [x.haed])\n",
		"parameter":             "def helper(x):\n    return x.haed\n\ndef main(item):\n    helper(command(run = [\"a\"]))\n",
		"parameter bound":       "def helper(x):\n    x = command(run = [\"a\"])\n    return x.haed\n\ndef main(item):\n    helper(1)\n",
		"comprehension":         "def main(item):\n    x = command(run = [\"a\"])\n    command(run = [x.haed for x in [struct(haed = 1)]])\n",
		"nested function":       "def main(item):\n    x = command(run = [\"a\"])\n    def inner(x):\n        return x.haed\n    inner(1)\n",
		"lambda parameter":      "def main(item):\n    x = command(run = [\"a\"])\n    f = lambda x: x.haed\n    f(1)\n",
		"not a builtin":         "def main(item):\n    x = struct(a = 1)\n    command(run = [x.haed])\n",
		"env is text":           "def main(item):\n    x = env(\"HOME\")\n    command(run = [x.haed])\n",
		"from a function":       "def make():\n    return command(run = [\"a\"])\n\ndef main(item):\n    x = make()\n    command(run = [x.haed])\n",
		"a method result":       "def main(item):\n    x = \"a\".upper()\n    command(run = [x.haed])\n",
		"tuple target":          "def main(item):\n    x, y = command(run = [\"a\"]), 1\n    command(run = [x.haed])\n",
		"shadowed builtin":      "def command(a):\n    return struct(haed = 1)\n\ndef main(item):\n    x = command(run = [\"a\"])\n    gate(run = [x.haed])\n",
		"local shadow":          "def main(item):\n    gate = lambda run: struct(haed = 1)\n    x = gate(run = [\"a\"])\n    command(run = [x.haed])\n",
	}

	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkText(t, text))
		})
	}
}

func TestCheck_ALoadedNameIsLeftToTheRun(t *testing.T) {
	t.Parallel()

	found, _ := workflow.FixtureChecker().Check(folder(t, map[string]string{
		"workflow.star": "load(\"//lib.star\", \"x\")\n\ndef main(item):\n    command(run = [x.haed])\n",
		"lib.star":      "x = struct(haed = 1)\n",
	}, "workflow.star"))

	assert.Empty(t, problems(found))
}

func TestCheck_ATopLevelStatementThatIsNotAFunctionIsSkipped(t *testing.T) {
	t.Parallel()

	got := checkText(t, "LIMIT = 3\n\ndef main(item):\n    x = command(run = [\"a\"])\n    command(run = [x.haed])\n")

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "haed is not a field of the result of command")
}

func TestCheck_AFieldThatFactsDoesNotReturnIsRefused(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    f = facts()\n    command(run = [f.vars[\"limits\"][0], f.limit])\n")

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "limit is not a field of the result of facts")
}

func TestCheck_AMethodSettingIsNoFieldOfFactsAndTheVarsHoldIt(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    f = facts()\n    command(run = [f.traps[0], f.board_number, f.vars[\"traps\"][0]])\n")

	require.Len(t, got, 2)
	assert.Contains(t, got[0], "traps is not a field of the result of facts")
	assert.Contains(t, got[1], "board_number is not a field of the result of facts")
}

func TestCheck_AFieldOfTheCallOfABuiltinIsRefusedWithoutAName(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    command(run = [facts().traps, facts().repo])\n")

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "traps is not a field of the result of facts")
}

func TestCheck_AFieldOfACallThatIsNotTheBuiltinIsLeftToTheRun(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"a function of the file":  "def facts():\n    return struct(a = 1)\n\ndef main(item):\n    command(run = [facts().traps])\n",
		"a name of the function":  "def main(item):\n    facts = lambda: struct(a = 1)\n    command(run = [facts().traps])\n",
		"a call of a function":    "def main(item):\n    command(run = [len(\"a\").traps])\n",
		"a call of an expression": "def main(item):\n    command(run = [(facts)().traps])\n",
	} {
		assert.Empty(t, checkText(t, text), name)
	}
}

func TestResults_ListsTheBuiltinsWithFixedFields(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"agent", "base_tip", "cancel", "ci_sweep", "command", "earlier_calls", "earlier_reads", "facts", "first_of", "gate", "gather", "hand_off", "host_teardown", "host_up", "integration_pull", "issue_assignees", "issue_edit", "issue_state", "item_comment", "item_create", "item_list", "item_read", "item_status", "item_stop", "landing_proof", "lease_release", "lease_take", "merge", "next_pass", "pr_checks", "pr_closing", "pr_comment", "pr_edit", "pr_feedback", "pr_fetch", "pr_history", "pr_list", "pr_merged", "pr_open", "pr_read", "pr_review", "pr_state", "pr_take", "pr_thread_resolve", "preflight", "push", "push_tag", "recv", "remote_branch", "round_cut", "round_land", "round_pass", "round_sync", "run_read", "send", "sleep", "spawn", "stream", "wait", "write"}, workflow.Results())
}

func TestResultFields_ReturnACopyAndNoFieldsForAnotherName(t *testing.T) {
	t.Parallel()

	_, ok := workflow.ResultFields("nope")
	assert.False(t, ok)

	fields, ok := workflow.ResultFields("command")
	assert.True(t, ok)

	fields[0] = "changed"

	again, _ := workflow.ResultFields("command")
	assert.Equal(t, []string{"stdout", "stderr", "rc", "attempts", "error"}, again)
}
