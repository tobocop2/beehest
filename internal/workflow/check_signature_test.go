package workflow_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheck_ReportsEachBuiltinCallThatBreaksItsSignature(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, call, want string }{
		{"agent unknown keyword", `agent(prompt = "p", model = "m", stop_on_code = 1)`, "agent takes no argument stop_on_code. Use one of: prompt, model,"},
		{"now with an argument", `now(zone = "utc")`, "now takes no argument, and the call gives zone."},
		{"agent missing prompt", `agent(model = "m")`, "agent needs the `prompt` keyword"},
		{"agent missing model", `agent(prompt = "p")`, "agent needs the `model` keyword"},
		{"agent text for a list", `agent(prompt = "p", model = "m", outputs = "verdict")`, "outputs must be a list, not a text."},
		{"agent text for the allowed paths", `agent(prompt = "p", model = "m", allow_paths = "papers/**")`, "allow_paths must be a list, not a text."},
		{"agent text for the edits switch", `agent(prompt = "p", model = "m", edits = "no")`, "edits must be a bool, not a text."},
		{"agent text for a number", `agent(prompt = "p", model = "m", output_tries = "2")`, "output_tries must be an int, not a text."},
		{"agent skill that is a path", `agent(prompt = "p", model = "m", skill = "a/b")`, `"a/b" is not the name of a skill`},
		{"agent number for the skill", `agent(prompt = "p", model = "m", skill = 3)`, "skill must be a text, not an int."},
		{"merge unknown keyword", `merge(members = item.id, base = "b", repo = "r", name = "n", limit = 2)`, "merge takes no argument limit"},
		{"merge missing base", `merge(members = item.id, repo = "r", name = "n")`, "merge needs the `base` keyword"},
		{"command unknown keyword", `command(run = ["a"], stop_on_code = [1])`, "command takes no argument stop_on_code. Use one of: run, host, stdin, env, timeout, stop_on_rc, max_new_processes, slots, sandbox, at, name, retries, backoff, failure."},
		{"command cap as text", `command(run = ["a"], max_new_processes = "5")`, "max_new_processes must be an int, not a text."},
		{"command cap of zero", `command(run = ["a"], max_new_processes = 0)`, "command: max_new_processes must be a whole number from 1 to 100000."},
		{"command cap below zero", `command(run = ["a"], max_new_processes = -3)`, "command: max_new_processes must be a whole number from 1 to 100000."},
		{"command cap too large", `command(run = ["a"], max_new_processes = 100001)`, "command: max_new_processes must be a whole number from 1 to 100000."},
		{"command missing run", `command(name = "n")`, "command needs the `run` keyword"},
		{"command text for a list", `command(run = "ls")`, "run must be a list, not a text."},
		{"command list for a dict", `command(run = ["a"], env = ["A=b"])`, "env must be a dict, not a list."},
		{"env unknown keyword", `env(name = "A", value = "b")`, "env takes no argument value"},
		{"env missing name", `env()`, "env needs the `name` keyword"},
		{"gate commit as a number", `gate(at = 7)`, "at must be a text, not an int."},
		{"command commit as a number", `command(run = ["a"], at = 7)`, "at must be a text, not an int."},
		{"gate unknown keyword", `gate(runs = ["a"])`, "gate takes no argument runs"},
		{"gate text for a list", `gate(run = "make check")`, "run must be a list, not a text."},
		{"item_list unknown keyword", `item_list(name = "n", limit = 2)`, "item_list takes no argument limit. Use one of: label, name."},
		{"item_list number for label", `item_list(label = 3)`, "label must be a text, not an int."},
		{"pr_list unknown keyword", `pr_list(name = "n", label = "x")`, "pr_list takes no argument label. Use one of: base, name."},
		{"run_read missing items", `run_read(name = "n")`, "run_read needs the `items` keyword"},
		{"run_read text for items", `run_read(items = "1")`, "items must be a list, not a text."},
		{"next_pass text for posted", `next_pass(posted = "row")`, "posted must be a list, not a text."},
		{"round_pass unknown keyword", `round_pass(round = 1)`, "round_pass takes no argument round"},
		{"gather unknown keyword", `gather([], wait = True, failure = "return")`, "gather takes no argument wait"},
		{"gather missing runs", `gather(failure = "raise")`, "gather needs the `runs` keyword"},
		{"gather bad failure", `gather([], failure = "ignore")`, `failure is "ignore". Use one of: raise, return.`},
		{"gather has no until", `gather([], until = "any", failure = "return")`, "gather takes no argument until"},
		{"first_of bad topics", `first_of(topics = "a")`, "topics must be a list"},
		{"first_of bad topic name", `first_of(topics = ["Bad Topic"])`, "topic"},
		{"first_of reserved topic", `first_of(topics = ["beehest.child"])`, "reserved"},
		{"first_of bad timeout", `first_of(timeout = "soon")`, "timeout"},
		{"first_of with no source", `first_of()`, "first_of needs"},
		{"gather number for failure", `gather([], failure = 3)`, "failure is 3. Use one of: raise, return."},
		{"gather negative number for failure", `gather([], failure = -3)`, "failure is -3. Use one of: raise, return."},
		{"gather list for failure", `gather([], failure = ["raise"])`, "failure is list. Use one of: raise, return."},
		{"item_comment unknown keyword", `item_comment(id = "1", text = "t", key = "k", body = "b")`, "item_comment takes no argument body"},
		{"item_comment missing key", `item_comment(id = "1", text = "t")`, "item_comment needs the `key` keyword"},
		{"item_create unknown keyword", `item_create(title = "t", key = "k", label = "x")`, "item_create takes no argument label"},
		{"item_create missing key", `item_create(title = "t")`, "item_create needs the `key` keyword"},
		{"item_create text for shared", `item_create(title = "t", key = "k", shared = "yes")`, "shared must be a bool, not a text."},
		{"pr_state missing pr", `pr_state(name = "s")`, "pr_state needs the `pr` keyword"},
		{"pr_state text for pr", `pr_state(pr = "41")`, "pr must be an int, not a text."},
		{"pr_closing unknown keyword", `pr_closing(number = 41)`, "pr_closing takes no argument number"},
		{"pr_closing text for pr", `pr_closing(pr = "41")`, "pr must be an int, not a text."},
		{"base_tip missing base", `base_tip(members = [], name = "t")`, "base_tip needs the `base` keyword"},
		{"base_tip empty base", `base_tip(base = "", members = [])`, "base_tip"},
		{"base_tip missing members", `base_tip(base = "main")`, "base_tip needs the `members` keyword. Add members = ... to the call. The members are the item ids of the pull requests that the run folds onto the tip, such as [m.item for m in members], so that the call can refuse the code of another account. Give members = [] when the run folds none."},
		{"base_tip members None", `base_tip(base = "main", members = None)`, "members must be a list of item ids, not None. Give members = [] when the run folds no pull request"},
		{"base_tip members of numbers", `base_tip(base = "main", members = [1])`, "members"},
		{"base_tip unknown keyword", `base_tip(base = "main", members = [], repo = "o/r")`, "base_tip takes no argument repo"},
		{"landing_proof missing landed", `landing_proof(base = "main", start = None, end = None)`, "landing_proof needs the `landed` keyword"},
		{"landing_proof text for landed", `landing_proof(base = "main", start = None, end = None, landed = "1")`, "landed must be a list, not a text."},
		{"issue_state missing number", `issue_state(name = "s")`, "issue_state needs the `number` keyword"},
		{"issue_state text for number", `issue_state(number = "7")`, "number must be an int, not a text."},
		{"pr_closing int for item", `pr_closing(item = 9)`, "item must be a text, not an int."},
		{"earlier_reads missing kind", `earlier_reads(name = "n")`, "earlier_reads needs the `kind` keyword"},
		{"earlier_reads missing name", `earlier_reads(kind = "wait")`, "earlier_reads needs the `name` keyword"},
		{"earlier_reads text for own_run", `earlier_reads(kind = "wait", name = "n", own_run = "yes")`, "own_run must be a bool, not a text."},
		{"item_status unknown keyword", `item_status(id = "1", status = "open", state = "x")`, "item_status takes no argument state"},
		{"item_status missing status", `item_status(id = "1")`, "item_status needs the `status` keyword"},
		{"item_status bad status", `item_status(id = "1", status = "done")`, `status is "done". Use one of: open, closed, hold.`},
		{"item_status number for status", `item_status(id = "1", status = 3)`, "status is 3. Use one of: open, closed, hold."},
		{"preflight unknown keyword", `preflight(state = "open")`, "preflight takes no argument state"},
		{"preflight number for head", `preflight(head = 3)`, "head must be a text, not an int."},
		{"preflight list for head", `preflight(head = ["h"])`, "head must be a text, not a list."},
		{"preflight hold", `preflight(hold = "hold")`, "preflight takes no argument hold. The claim stops moved to the library function claim_stop: load(\"@beehest//claims.star\", \"claim_stop\") and pass hold to it."},
		{"preflight own", `preflight(own = {})`, "preflight takes no argument own. The claim stops moved to the library function claim_stop: load(\"@beehest//claims.star\", \"claim_stop\") and pass own to it."},
		{"preflight own_draft", `preflight(own_draft = 7)`, "preflight takes no argument own_draft. The draft stop moved to the library function claim_stop: load(\"@beehest//claims.star\", \"claim_stop\") and pass own_draft to it."},
		{"spawn unknown keyword", `spawn([], limit = 2)`, "spawn takes no argument limit"},
		{"spawn missing items", `spawn(name = "n")`, "spawn needs the `items` keyword"},
		{"spawn text for a list", `spawn("1")`, "items must be a list, not a text."},
		{"wait unknown keyword", `wait(ask = "q")`, "wait takes no argument ask"},
		{"wait number for text", `wait(question = 3)`, "question must be a text, not an int."},
		{"sleep missing duration", `sleep(name = "nap")`, "sleep needs the `duration` keyword"},
		{"sleep zero duration", `sleep("0s")`, "duration is \"0s\", which must be above zero"},
		{"sleep negative duration", `sleep("-5s")`, "duration is \"-5s\", which must be above zero"},
		{"sleep text that is no duration", `sleep("soon")`, "duration is \"soon\", which is not a duration"},
		{"sleep number for text", `sleep(5)`, "duration must be a text, not an int."},
		{"sleep unknown keyword", `sleep("1s", until = "x")`, "sleep takes no argument until"},
		{"host_teardown name of the engine", `host_teardown(name = "chain-ended")`, `name "chain-ended" belongs to the engine. Use another name.`},
		{"patched missing name", `patched()`, "patched needs the `name` keyword"},
		{"patched empty name", `patched("")`, "name must not be empty"},
		{"patched name with a colon", `patched("a:b")`, `name "a:b" holds a character other than a letter, a digit, a dot, a dash or an underscore`},
		{"patched number for name", `patched(3)`, "name must be a text, not an int."},
		{"patched unknown keyword", `patched("a", version = 2)`, "patched takes no argument version"},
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

func TestCheck_AcceptsACallThatKeepsItsSignature(t *testing.T) {
	t.Parallel()

	calls := []string{
		`agent(prompt = "p", model = "m", label = "fix 1/3", outputs = ["verdict"], output_tries = 2, inputs = {"a": 1}, allow_paths = ["papers/**"])`,
		`agent(prompt = "p", model = "m", skill = "lint-pass")`,
		`agent(prompt = "p", model = "m", skill = "")`,
		`merge(members = item.id, base = "b", repo = "r", name = "n", hold = "hold")`,
		`command(run = ["a"], env = {"A": "b"}, stop_on_rc = [1], name = "n")`,
		`command(run = ["a"], max_new_processes = 50)`,
		`command(run = ["a"], max_new_processes = len(item))`,
		`command(run = ["a"], max_new_processes = +3)`,
		`env("HOME")`,
		`gate(run = ["a"], head = "h")`,
		`gather([], failure = "raise")`,
		`item_comment(id = "1", text = "t", key = "k")`,
		`item_create(title = "t", key = "k", body = "b")`,
		`item_status(id = "1", status = "hold")`,
		`preflight(head = "h", base = "b", name = "intake")`,
		`preflight(id = "7", name = "before-fix-1")`,
		`item_list(label = "beehest-round", name = "n")`,
		`pr_list(base = "main", name = "n")`,
		`pr_merged(base = "main", name = "n")`,
		`run_read(items = ["1"], name = "n")`,
		`round_pass(name = "n")`,
		`next_pass(held = "h", seen = 1, acked = 0, posted = ["r"], name = "n")`,
		`pr_closing(item = "9", name = "n")`,
		`pr_closing(pr = 41, name = "n")`,
		`base_tip(base = "main", members = [], name = "n")`,
		`base_tip(base = "main", members = ["1", "2"], name = "n")`,
		`landing_proof(base = "main", start = struct(commit = "c", tree = "t"), end = struct(commit = "c", tree = "t"), landed = [], name = "n")`,
		`issue_state(number = 7, name = "n")`,
		`earlier_reads(kind = "pr_closing", name = "n", item = "9", own_run = True)`,
		`sleep("90s", name = "n")`,
		`spawn(["1"], name = "n")`,
		`wait()`,
	}

	for _, call := range calls {
		assert.Empty(t, checkText(t, "def main(item):\n    "+call+"\n"), call)
	}
}

func TestCheck_LeavesAValueThatIsNotALiteralToTheRun(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    run = [\"a\"]\n    status = \"open\"\n    command(run = run, env = struct(a = 1))\n    item_status(id = \"1\", status = status)\n    item_status(id = \"1\", status = status + \"x\")\n    command(*run)\n    gate(**{\"run\": run})\n    command(**{})\n")

	assert.Empty(t, got)
}

func TestCheck_LeavesACallOfAShadowingFunctionAlone(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def merge(a, b, c):\n    pass\n\ndef main(item):\n    merge(members = 1, base = 2, repo = 3)\n    merge(a = 1)\n")

	assert.Empty(t, got)
}

func TestSignature_ListsEveryBuiltinThatTakesKeywords(t *testing.T) {
	t.Parallel()

	for _, name := range workflow.FixtureBuiltins() {
		_, signed := workflow.Signature(name)
		assert.Equal(t, name != "struct" && name != "json", signed, name)
	}

	assert.Len(t, workflow.Signed(), len(workflow.FixtureBuiltins())-2)

	_, signed := workflow.Signature("nope")
	assert.False(t, signed)
}

func TestUnpack_ReadsTheKeywordsOfTheSignature(t *testing.T) {
	t.Parallel()

	var (
		run, env, codes, processes  starlark.Value
		timeout, host, stdin, label string
		slots, sandbox              starlark.Value
		retries                     int
		backoff, failure, at        string
	)

	into := map[string]any{
		"run": &run, "host": &host, "stdin": &stdin, "env": &env, "timeout": &timeout, "stop_on_rc": &codes, "max_new_processes": &processes, "slots": &slots, "sandbox": &sandbox, "at": &at, "name": &label,
		"retries": &retries, "backoff": &backoff, "failure": &failure,
	}

	kwargs := []starlark.Tuple{{starlark.String("name"), starlark.String("n")}}
	err := unpackOf("command", nil, append(kwargs, starlark.Tuple{starlark.String("run"), starlark.NewList(nil)}), into)

	require.NoError(t, err)
	assert.Equal(t, "n", label)

	kwargs = []starlark.Tuple{{starlark.String("stop_on_code"), starlark.MakeInt(1)}}
	err = unpackOf("command", nil, append(kwargs, starlark.Tuple{starlark.String("run"), starlark.NewList(nil)}), into)

	assert.ErrorContains(t, err, `unexpected keyword argument "stop_on_code"`)
}

func TestUnpack_BindsEachDestinationByItsKeywordNotByItsPlace(t *testing.T) {
	t.Parallel()

	var (
		run                                       starlark.Value
		host, timeout, head, base, pinBase, at, n string
	)

	kwargs := []starlark.Tuple{
		{starlark.String("timeout"), starlark.String("5m")},
		{starlark.String("head"), starlark.String("abc")},
		{starlark.String("base"), starlark.String("main")},
		{starlark.String("pin_base"), starlark.String("integration")},
		{starlark.String("at"), starlark.String("def")},
	}
	err := unpackOf("gate", nil, kwargs, map[string]any{"head": &head, "base": &base, "pin_base": &pinBase, "at": &at, "name": &n, "timeout": &timeout, "host": &host, "run": &run})

	require.NoError(t, err)
	assert.Equal(t, "5m", timeout)
	assert.Equal(t, "abc", head)
	assert.Equal(t, "main", base)
	assert.Equal(t, "integration", pinBase, "the pin base binds by its keyword and not into the base next to it")
	assert.Equal(t, "def", at)
}

func TestUnpack_RefusesDestinationsThatDifferFromTheSignature(t *testing.T) {
	t.Parallel()

	var one, two starlark.Value

	const want = "destinations that differ from the keywords of its signature"

	require.ErrorContains(t, unpackOf("command", nil, nil, map[string]any{"run": &one}), want)
	require.ErrorContains(t, unpackOf("wait", nil, nil, map[string]any{"question": &one, "timeout": &two, "other": &two}), want)
}

func TestUnpack_RefusesADestinationOfAnotherTypeThanTheKindOfItsKeyword(t *testing.T) {
	t.Parallel()

	var (
		value starlark.Value
		text  string
		tries int
		edits bool
	)

	const want = "destinations that differ from the keywords of its signature"

	params, ok := workflow.Signature("agent")
	require.True(t, ok)

	// The destination of each keyword comes from the signature by the rule of Param: a Go text, number or flag for a typed keyword, else a Starlark value.
	typed := map[workflow.Kind]any{workflow.KindText: &text, workflow.KindInt: &tries, workflow.KindBool: &edits}

	agent := func(overrides map[string]any) error {
		into := map[string]any{}

		for _, param := range params {
			dest, found := typed[param.Kind]
			if !found || param.AsValue {
				dest = &value
			}

			into[param.Name] = dest
		}

		for name, dest := range overrides {
			into[name] = dest
		}

		return unpackOf("agent", nil, nil, into)
	}

	assert.NotContains(t, agent(nil).Error(), want) // the right types reach the unpack, which then misses the required prompt
	require.ErrorContains(t, agent(map[string]any{"output_tries": &text}), want)
	require.ErrorContains(t, agent(map[string]any{"edits": &tries}), want)
	require.ErrorContains(t, agent(map[string]any{"prompt": &value}), want)
	require.ErrorContains(t, agent(map[string]any{"inputs": &text}), want)
}

func TestCheck_RoundLandRefusesTheApprovedKeywordWithTheSentenceThatNamesTheWait(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    g = gate(name = \"g\")\n    round_land(pr = 7, head = \"h\", base_tip = \"t\", gate = g, approved = True)\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "round_land takes no argument approved. The landing posts the review status when a person answered wait(name = \"approve-sync-<pr>\")")
}

func TestCheck_MergeTakesNoKeywordOfTheOldSingleMerge(t *testing.T) {
	t.Parallel()

	for _, keyword := range []string{`head = "abc"`, `tree = "t"`, `steps = []`, `approved = True`, `children = "refuse"`, `merge = False`, `by = "owner"`} {
		name, _, _ := strings.Cut(keyword, " ")

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    merge(name = \"land\", members = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\", "+keyword+")\n")

			require.NotEmpty(t, got)
			assert.Contains(t, got[0], "merge takes no argument "+name+". Use one of: members, base, repo, gate, hold, own, forbid_text, name.")
		})
	}
}

func TestCheck_MergeRefusesEachKeywordOfTheBatchAndNamesBatchMerge(t *testing.T) {
	t.Parallel()

	for _, keyword := range workflow.BatchKeywords() {
		t.Run(keyword, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    merge(name = \"land\", members = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\", "+keyword+" = [])\n")

			require.Len(t, got, 1)
			assert.Contains(t, got[0], workflow.MergeBatchRefusal(keyword))
			assert.Contains(t, got[0], `load("@beehest//batch.star", "batch_merge")`)
		})
	}
}

func TestCheck_MergeNeedsTheNameKeywordAndAcceptsAMergeOfOnePullRequest(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    merge(members = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\")\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "merge needs the `name` keyword")

	one := "def main(item):\n    out = merge(name = \"land\", members = [struct(item = item.id, head = \"h\", closes = [])], base = \"main\", repo = \"o/r\")\n    print(out.merged)\n"
	assert.Empty(t, checkText(t, one), "a merge of one pull request is a merge")
}

func TestCheck_AFileThatCallsBatchMergeIsRefusedAsAnUndefinedName(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    batch_merge(name = \"land\", prs = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\")\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "batch_merge")
	assert.Contains(t, got[0], "undefined")
}

func TestCheck_TheResultOfMergeHasNoStateField(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    out = merge(name = \"land\", members = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\")\n    print(out.state)\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "state is not a field of the result of merge")
}

func TestCheck_MergeTakesNoHandOffKeyword(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    merge(name = \"land\", members = [struct(item = \"1\", head = \"h\", closes = [])], base = \"main\", repo = \"o/r\", hand_off = True)\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "merge takes no argument hand_off")
}

// unpackOf unpacks the arguments of a call of the builtin with the params that the package holds for its name.
func unpackOf(name string, args starlark.Tuple, kwargs []starlark.Tuple, into map[string]any) error {
	params, _ := workflow.Signature(name)

	return workflow.Unpack(params, name, args, kwargs, into)
}

func TestCheck_PRFeedbackAndPRThreadResolveRefuseAnUnknownKeywordAndAStateThatIsNoWord(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`pr_feedback(limit = 2)`, "pr_feedback takes no argument limit. Use one of: pr, authors, bots, state, name."},
		{`pr_feedback(state = "pending")`, `state is "pending". Use one of: unresolved, resolved, all.`},
		{`pr_feedback(authors = "alice")`, "authors must be a list, not a text."},
		{`pr_feedback(bots = "no")`, "bots must be a bool, not a text."},
		{`pr_thread_resolve(pr = 3)`, "pr_thread_resolve needs the `thread` keyword"},
		{`pr_thread_resolve(thread = "t", resolve = True)`, "pr_thread_resolve takes no argument resolve. Use one of: thread, pr, failure, name."},
		{`pr_thread_resolve(thread = "t", failure = "ignore")`, `failure is "ignore". Use one of: raise, return.`},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    r = pr_feedback(pr = 3, authors = [\"a\"], bots = False, state = \"all\", name = \"n\")\n    pr_thread_resolve(thread = r.threads[0][\"id\"], pr = r.number, failure = \"return\", name = \"m\")\n"))
}

func TestCheck_PREditListsTheFailureModesInTheOrderOfTheOtherBuiltins(t *testing.T) {
	t.Parallel()

	edit := checkText(t, "def main(item):\n    pr_edit(body = \"b\", failure = \"ignore\")\n")
	comment := checkText(t, "def main(item):\n    pr_comment(text = \"t\", key = \"k\", failure = \"ignore\")\n")

	require.NotEmpty(t, edit)
	require.NotEmpty(t, comment)

	_, editModes, _ := strings.Cut(edit[0], "Use one of:")
	_, commentModes, _ := strings.Cut(comment[0], "Use one of:")

	assert.NotEmpty(t, commentModes, "the other builtin lists its modes")
	assert.Equal(t, commentModes, editModes, "pr_edit lists the modes of failure in the order of pr_comment")
}

func TestCheck_IssueEditRefusesACallThatChangesNothingAndAWrongKeyword(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`issue_edit()`, "issue_edit: give add, remove, milestone or copy_from."},
		{`issue_edit(name = "n")`, "issue_edit: give add, remove, milestone or copy_from."},
		{`issue_edit(number = 4)`, "issue_edit: give add, remove, milestone or copy_from."},
		{`issue_edit(add = ["a"], base = "x")`, "issue_edit takes no argument base. Use one of: number, add, remove, milestone, copy_from, failure, forbid_text, name."},
		{`issue_edit(add = ["a"], failure = "ignore")`, `failure is "ignore". Use one of: raise, return.`},
		{`issue_edit(milestone = 3)`, "milestone must be a text, not an int."},
		{`issue_edit(add = "bug")`, "add must be a list, not a text."},
		{`issue_edit(copy_from = "5")`, "copy_from must be an int, not a text."},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    issue_edit(number = 9, add = [\"a\"], remove = [\"b\"], milestone = \"v1\", copy_from = 5, failure = \"return\", forbid_text = [\"x\"], name = \"n\")\n"))
}

func TestCheck_PRChecksRefusesAnUnknownKeywordAWaitKeywordAndAWrongType(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`pr_checks(item = "7")`, "pr_checks takes no argument item. Use one of: pr, require, name."},
		{`pr_checks(timeout = "1h")`, "pr_checks takes no argument timeout. Use one of: pr, require, name."},
		{`pr_checks(pr = "3")`, "pr must be an int, not a text."},
		{`pr_checks(require = "build")`, "require must be a list, not a text."},
		{`pr_checks(require = [1])`, "require must hold strings only"},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    r = pr_checks(pr = 3, require = [\"build\"], name = \"n\")\n    if r.checks and r.state == \"failure\":\n        pass\n"))
}

func TestCheck_PREditRefusesACallWithNoTextAnExpectedTextWithNoNewTextAndAWrongKeyword(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`pr_edit()`, "pr_edit: give title, body or both."},
		{`pr_edit(name = "n")`, "pr_edit: give title, body or both."},
		{`pr_edit(title = "t", expect_body = "b")`, "pr_edit: expect_body needs body."},
		{`pr_edit(body = "b", expect_title = "t")`, "pr_edit: expect_title needs title."},
		{`pr_edit(body = "b", pr = 3)`, "pr_edit takes no argument pr. Use one of: title, body, expect_title, expect_body, failure, forbid_text, name."},
		{`pr_edit(body = "b", failure = "ignore")`, `failure is "ignore". Use one of: raise, return.`},
		{`pr_edit(title = 3)`, "title must be a text, not an int."},
		{`pr_edit(body = "b", expect_body = ["a"])`, "expect_body must be a text, not a list."},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    pr_edit(title = \"t\", body = \"b\", expect_title = \"o\", expect_body = \"p\", failure = \"return\", forbid_text = [\"x\"], name = \"n\")\n"))
}

func TestCheck_PushTagNeedsATagAndAHeadAndTakesNoBranch(t *testing.T) {
	t.Parallel()

	const head = "0123456789012345678901234567890123456789"

	cases := []struct{ call, want string }{
		{`push_tag(head = "` + head + `")`, "push_tag needs the `tag` keyword"},
		{`push_tag(tag = "v1")`, "push_tag needs the `head` keyword"},
		{`push_tag(tag = "", head = "` + head + `")`, "push_tag: tag must not be empty."},
		{`push_tag(tag = "v1", head = "")`, "push_tag: head must be a full 40-character commit id"},
		{`push_tag(tag = "v1", head = "refs/heads/side")`, "push_tag: head must be a full 40-character commit id"},
		{`push_tag(tag = "v1", head = "0123abc")`, "push_tag: head must be a full 40-character commit id"},
		{`push_tag(tag = "v1", head = "` + head + `", branch = "b")`, "push_tag takes no argument branch. Use one of: tag, head, name."},
		{`push_tag(tag = "v1", head = "` + head + `", expect = "e")`, "push_tag takes no argument expect. Use one of: tag, head, name."},
		{`push_tag(tag = 3, head = "` + head + `")`, "tag must be a text, not an int."},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    r = push_tag(tag = \"v1\", head = \""+head+"\", name = \"n\")\n    x = r.tag + r.head\n"))
}

func TestCheck_PRFetchNeedsANumberAndTakesNoOtherKeyword(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`pr_fetch(name = "n")`, "pr_fetch needs the `pr` keyword"},
		{`pr_fetch(pr = "3")`, "pr must be an int, not a text."},
		{`pr_fetch(pr = 3, item = "7")`, "pr_fetch takes no argument item. Use one of: pr, name."},
		{`pr_fetch(pr = 3, head = "h")`, "pr_fetch takes no argument head. Use one of: pr, name."},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Empty(t, checkText(t, "def main(item):\n    r = pr_fetch(pr = 3, name = \"n\")\n    x = r.head\n"))
}

func TestCheck_CISweepNeedsABranchAndAKindThatTheEngineKnows(t *testing.T) {
	t.Parallel()

	cases := []struct{ call, want string }{
		{`ci_sweep(kind = "lane")`, "ci_sweep needs the `branch` keyword"},
		{`ci_sweep(branch = "b")`, "ci_sweep needs the `kind` keyword"},
		{`ci_sweep(branch = "", kind = "lane")`, "ci_sweep: branch must not be empty"},
		{`ci_sweep(branch = "b", kind = "side")`, "side"},
		{`ci_sweep(branch = "b", kind = "lane", gate_green = "yes")`, "gate_green must be a bool, not a text."},
		{`ci_sweep(branch = "b", kind = "lane", head = "h")`, "ci_sweep takes no argument head. Use one of: branch, kind, tip, gate_green, name."},
	}

	for _, tc := range cases {
		got := checkText(t, "def main(item):\n    "+tc.call+"\n")

		require.NotEmpty(t, got, tc.call)
		assert.Contains(t, got[0], tc.want, tc.call)
	}

	assert.Equal(t, []string{"lane", "integration", "trunk"}, workflow.CISweepKinds())
	assert.Empty(t, checkText(t, "def main(item):\n    r = ci_sweep(branch = \"b\", kind = \"integration\", tip = \"t\", gate_green = True, name = \"n\")\n    x = r.cancelled + r.rerun\n"))
}
