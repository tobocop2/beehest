package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// later is a timestamp of a transcript line that is after the start of any run of a test.
const later = "2099-01-01T00:00:00.000Z"

// answerLine is a transcript line of one content block of the answer id: 1,000,000 input tokens of which 400,000 are cached, and 100,000 output tokens.
func answerLine(id, stop, at string) string {
	return `{"type":"assistant","isSidechain":false,"timestamp":"` + at + `","message":{"id":"` + id + `","model":"m","stop_reason":` + stop +
		`,"usage":{"input_tokens":500000,"cache_creation_input_tokens":100000,"cache_read_input_tokens":400000,"output_tokens":100000}}}`
}

func messageLine(at string) string {
	return `{"type":"user","isSidechain":false,"timestamp":"` + at + `","message":{"role":"user","content":"go on"}}`
}

// tokenCost runs a stand-in claude that writes the transcript lines of its session and then ends with end, with no result line. The model "m" has
// the price of prices: 2 dollars an input token million, 1 dollar a cached one and 10 dollars an output one, so one answer of answerLine, whose 100,000 written tokens name no lifetime and count twice, costs 2.8 dollars.
func tokenCost(t *testing.T, prices agent.Prices, end string, lines ...string) agent.Result {
	t.Helper()
	exectest.TakeInterrupt()

	config, bin := t.TempDir(), t.TempDir()
	folder := filepath.Join(config, "projects", "folder")
	script := "#!/bin/sh\nmkdir -p '" + folder + "'\n" +
		"cat > '" + folder + "/s.jsonl' <<'EOF'\n" + strings.Join(lines, "\n") + "\nEOF\n" +
		`echo '{"type":"system","subtype":"init","claude_code_version":"2.1.285","session_id":"s"}'` + "\n" +
		end + "\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), script))

	a := agents{run: agent.Runner{}.Run, prices: prices}
	adapter := claude.New(nil)
	tap := a.tapOf(adapter, flow.AgentRequest{}, "", "")

	return a.runCosted(t.Context(), tap, agent.Spec{
		Adapter: adapter, Prompt: "p", Dir: t.TempDir(), ConfigFolder: config, Log: tap, Timeout: 2 * time.Second,
		Env: map[string]string{"PATH": bin + ":/usr/bin:/bin"},
	}, "m")
}

func mPrices() agent.Prices {
	return agent.Prices{Models: map[string]model.Price{"m": {Input: 2, CachedInput: 1, Output: 10}}}
}

const hang = "while :; do sleep 0.1; done"

func TestAgents_AStoppedStepWithNoReportCountsEachAnswerOnceAtThePriceOfItsModel(t *testing.T) {
	t.Parallel()

	result := tokenCost(t, mPrices(), hang,
		answerLine("old", `"tool_use"`, "2000-01-01T00:00:00.000Z"),
		messageLine(later), answerLine("a", `"tool_use"`, later), answerLine("a", `"tool_use"`, later), messageLine(later), answerLine("b", `"tool_use"`, later))

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.InDelta(t, 5.6, result.Cost, 1e-9, "two answers, the repeated line of one once, and the answer of an earlier run not at all")
	assert.True(t, result.Estimated)
	assert.False(t, result.Partial)
	assert.Equal(t, agent.Tokens{Input: 2000000, CachedInput: 800000, Output: 200000}, result.Tokens)
}

func TestAgents_ACLIThatCrashesWithNoReportCountsItsAnswers(t *testing.T) {
	t.Parallel()

	result := tokenCost(t, mPrices(), "exit 3", messageLine(later), answerLine("a", `"end_turn"`, later))

	assert.InDelta(t, 2.8, result.Cost, 1e-9)
	assert.True(t, result.Estimated)
}

func TestAgents_ACountThatIsNotWholeLeavesTheCostCapToCount(t *testing.T) {
	t.Parallel()

	for name, lines := range map[string][]string{
		"an_answer_to_come":      {answerLine("a", `"tool_use"`, later), messageLine(later)},
		"an_answer_with_no_end":  {messageLine(later), answerLine("a", "null", later)},
		"a_line_that_was_cut":    {answerLine("a", `"tool_use"`, later), `{"type":"assist`},
		"a_subagent_answer":      {`{"type":"assistant","isSidechain":true,"timestamp":"` + later + `","message":{"id":"s"}}`, answerLine("a", `"tool_use"`, later)},
		"a_summary_of_a_session": {`{"type":"system","subtype":"compact_boundary","timestamp":"` + later + `"}`, answerLine("a", `"tool_use"`, later)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := tokenCost(t, mPrices(), "exit 3", lines...)

			assert.Zero(t, result.Cost)
			assert.False(t, result.Estimated)
			assert.True(t, result.Partial, "a partial count never counts as the whole cost")
		})
	}
}

func TestAgents_AnAnswerOfAModelWithNoPriceLeavesTheCostCapToCount(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]string{"a_crash": "exit 3", "a_stop_of_beehest": hang} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := tokenCost(t, agent.Prices{}, end, answerLine("a", `"tool_use"`, later))

			assert.Zero(t, result.Cost)
			assert.True(t, result.Partial)
		})
	}
}

func TestAgents_ARunWithAResultLineKeepsItsCost(t *testing.T) {
	t.Parallel()

	result := tokenCost(t, mPrices(), `echo '{"type":"result","subtype":"success","session_id":"s","total_cost_usd":0,"result":"done"}'`,
		answerLine("a", `"end_turn"`, later))

	assert.Zero(t, result.Cost)
	assert.False(t, result.Estimated)
}

func TestAgents_ARunThatNamedASessionAndHasNoAnswerIsNotWhole(t *testing.T) {
	t.Parallel()

	for name, lines := range map[string][]string{
		"an_answer_to_come":        {messageLine(later)},
		"only_a_cut_line":          {messageLine(later), `{"type":"assist`},
		"only_a_subagent_answer":   {`{"type":"assistant","isSidechain":true,"timestamp":"` + later + `","message":{"id":"s","stop_reason":"end_turn"}}`},
		"a_transcript_of_no_lines": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := tokenCost(t, mPrices(), "exit 3", lines...)

			assert.Zero(t, result.Cost)
			assert.True(t, result.Partial, "the run can have used tokens, so 0 dollars is not its cost")
			assert.False(t, result.Counted, "no answer gives no count of tokens")
		})
	}
}

func TestAgents_ARunThatNamedNoSessionCountsNothing(t *testing.T) {
	t.Parallel()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), "#!/bin/sh\nexit 3\n"))

	a := agents{run: agent.Runner{}.Run, prices: mPrices()}
	adapter := claude.New(nil)
	tap := a.tapOf(adapter, flow.AgentRequest{}, "", "")

	result := a.runCosted(t.Context(), tap, agent.Spec{
		Adapter: adapter, Prompt: "p", Dir: t.TempDir(), ConfigFolder: t.TempDir(), Log: tap, Timeout: 2 * time.Second,
		Env: map[string]string{"PATH": bin + ":/usr/bin:/bin"},
	}, "m")

	assert.Zero(t, result.Spend)
}

func TestAgents_AnAnswerOfAnotherModelLeavesTheCostCapToCount(t *testing.T) {
	t.Parallel()

	other := strings.Replace(answerLine("b", `"tool_use"`, later), `"model":"m"`, `"model":"big"`, 1)
	dated := func(suffix string) string {
		return strings.Replace(answerLine("a", `"tool_use"`, later), `"model":"m"`, `"model":"m`+suffix+`"`, 1)
	}
	named := func(name string) string {
		return `echo '{"type":"system","subtype":"init","session_id":"s","model":"` + name + `"}'` + "\nexit 3"
	}

	for name, c := range map[string]struct {
		end   string
		lines []string
		whole bool
	}{
		"two_models_in_the_answers":                    {"exit 3", []string{answerLine("a", `"tool_use"`, later), other}, false},
		"a_model_that_changed_before_the_first_answer": {named("big"), []string{answerLine("a", `"tool_use"`, later)}, false},
		"the_model_of_the_init_line":                   {named("m"), []string{answerLine("a", `"tool_use"`, later)}, true},
		"the_model_with_its_window_on_the_init_line":   {named("m[1m]"), []string{answerLine("a", `"tool_use"`, later)}, true},
		"the_model_with_a_date_on_the_answers":         {named("m"), []string{dated("-20251001")}, true},
		"a_longer_name_that_is_no_date":                {named("m"), []string{dated("-2")}, false},
		"a_name_with_nine_digits":                      {named("m"), []string{dated("-202510011")}, false},
		"a_date_on_another_model":                      {named("big"), []string{dated("-20251001")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := tokenCost(t, mPrices(), c.end, c.lines...)

			assert.Equal(t, !c.whole, result.Partial)
			assert.Equal(t, c.whole, result.Cost > 0)
		})
	}
}

func TestAgents_ACacheWriteCostsByItsLifetime(t *testing.T) {
	t.Parallel()

	// A million written tokens at 2 dollars an input million: 1.25 times for 5 minutes, 2 times for 1 hour and for a write with no lifetime.
	for name, c := range map[string]struct {
		split   string
		dollars float64
	}{
		"of_5_minutes":      {`,"cache_creation":{"ephemeral_5m_input_tokens":1000000,"ephemeral_1h_input_tokens":0}`, 2.5},
		"of_1_hour":         {`,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":1000000}`, 4},
		"of_both":           {`,"cache_creation":{"ephemeral_5m_input_tokens":400000,"ephemeral_1h_input_tokens":600000}`, 3.4},
		"with_no_lifetime":  {"", 4},
		"with_a_part_named": {`,"cache_creation":{"ephemeral_5m_input_tokens":400000}`, 3.4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result := tokenCost(t, mPrices(), "exit 3", `{"type":"assistant","timestamp":"`+later+`","message":{"id":"a","model":"m","stop_reason":"end_turn",`+
				`"usage":{"input_tokens":0,"cache_creation_input_tokens":1000000,"cache_read_input_tokens":0,"output_tokens":0`+c.split+`}}}`)

			assert.InDelta(t, c.dollars, result.Cost, 1e-9)
			assert.Equal(t, agent.Tokens{Input: 1000000}, result.Tokens, "the token outputs count each written token once")
		})
	}
}

func TestAgents_CountLost(t *testing.T) {
	t.Parallel()

	config := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(config, "projects", "folder"), 0o700))
	require.NoError(t, exectest.Write(filepath.Join(config, "projects", "folder", "s.jsonl"), answerLine("a", `"tool_use"`, later)+"\n"))

	require.NoError(t, exectest.Write(filepath.Join(config, "projects", "folder", "w.jsonl"), answerLine("a", "null", later)+"\n"))

	clis := map[model.Agent]agent.Adapter{"claude": claude.New(nil), "codex": codex.New()}
	a := agents{
		runners: []model.Runner{
			{Name: "main", Agent: "claude", ConfigDir: config},
			{Name: "counts_none", Agent: "codex", ConfigDir: config},
			{Name: "no_adapter", Agent: "none", ConfigDir: config},
			{Name: "no_folder", Agent: "claude"},
		},
		adapter: func(name model.Agent) agent.Adapter { return clis[name] },
		home:    func() (string, error) { return "", errors.New("no home folder") },
		prices:  mPrices(),
	}

	// The engine prices a lost start only with agents that have this method.
	var _ flow.LostCounter = checkedAgents(a, adapters{}, gaterun.Sandbox{})

	dollars, ok := a.CountLost(t.Context(), "main", "m", "s", time.Now())
	assert.True(t, ok)
	assert.InDelta(t, 2.8, dollars, 1e-9)

	for name, c := range map[string][3]string{
		"an_unknown_login":    {"other", "m", "s"},
		"a_model_of_no_price": {"main", "n", "s"},
		"a_missing_session":   {"main", "m", "t"},
		"a_path_as_session":   {"main", "m", "../folder/s"},
		"a_count_not_whole":   {"main", "m", "w"},
		"a_cli_with_no_count": {"counts_none", "m", "s"},
		"an_unknown_cli":      {"no_adapter", "m", "s"},
		"an_unknown_folder":   {"no_folder", "m", "s"},
	} {
		_, ok := a.CountLost(t.Context(), c[0], c[1], c[2], time.Now())
		assert.False(t, ok, name)
	}
}

func TestAgents_ALaterTurnWithNoResultLineLeavesTheCostPartial(t *testing.T) {
	t.Parallel()

	result := func(cost string) string {
		return `echo '{"type":"result","subtype":"success","session_id":"s","total_cost_usd":` + cost + `,"result":"done"}'` + "\n"
	}
	turn := `echo '{"type":"system","subtype":"init","session_id":"s","model":"m"}'` + "\n"
	other := `echo '{"type":"system","subtype":"task_updated","session_id":"s"}'` + "\n"

	for name, c := range map[string]struct {
		end     string
		dollars float64
		partial bool
	}{
		"a_crash":                  {result("1") + turn + "exit 3", 1, true},
		"an_exit_with_no_result":   {result("1") + turn + "exit 0", 1, true},
		"a_turn_with_its_result":   {result("1") + turn + result("2") + "exit 3", 2, false},
		"a_later_line_of_no_turn":  {result("1") + other + "exit 3", 1, false},
		"a_turn_before_any_result": {turn + result("1") + "exit 3", 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tokenCost(t, mPrices(), c.end)

			assert.InDelta(t, c.dollars, got.Cost, 1e-12)
			assert.Equal(t, c.partial, got.Partial)
		})
	}
}
