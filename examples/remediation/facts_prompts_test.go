package remediation_test

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// factRule is one rule of the facts block of a prompt. The row is the conformance row that the rule closes.
type factRule struct {
	row    string
	phrase string
}

func factRules() []factRule {
	return []factRule{
		{"S1-O-02", "The run read these facts from the project file at its start"},
		{"S1-PS-01", "Repository identity and fork topology: repo"},
		{"S1-PS-04", "The gate list comes from these workflow files:"},
		{"S1-PS-05", "Brief rules of the project:"},
		{"S1-PS-06", "Base branch:"},
		{"S1-PS-07", "Rules for a pull request that stacks on another:"},
		{"S1-PS-08", "People and the idle threshold for a third-party pull request:"},
		{"S1-PS-09", "Queue to epic:"},
		{"S1-PS-11", "Review against these convention files:"},
		{"S1-PS-13", "Token rules, cross-repository steps and release steps:"},
		{"S1-PS-14", "Hard limits, commands never run and real user data:"},
		{"S1-PS-15", "Measured traps and ownership rules:"},
		{"S1-PS-15", "A fact that is empty holds no fact: ask the owner, and do not guess it"},
	}
}

// factsLanes lists every prompt of the example: every agent the example starts gets the facts.
func factsLanes() []string {
	return []string{plan, implement, fix, review, "design", "take_review", "settle", "queue", "sync", "sync_review"}
}

// promptData holds every input a prompt of the example reads, with the given facts.
func promptData(facts map[string]any) map[string]any {
	return map[string]any{
		"item": map[string]any{"id": "1", "title": "t", "body": "b"}, "plan": "p", "round": 1, "findings": "f", "violations": "", "facts": facts,
		"output_file": "/out.json", "data_file": "/in.json", "mechanism": "m", "fixes": 1, "pr": "9", "ruling": "r",
		"note": "n", "answer": "a",
		"base": "integration", "acceptance": "", "base_result": "", "ledger_dir": "", "pass": 1, "scope": "the diff of the last fix",
		"branch": "sync/integration/abcd1234", "source": "main", "head": "abc", "since": "origin/integration",
	}
}

func TestPrompts_HoldTheFactsBlock(t *testing.T) {
	t.Parallel()

	folder := os.DirFS("prompts")

	for _, name := range factsLanes() {
		raw, err := fs.ReadFile(folder, name+".md")
		require.NoError(t, err)

		text := squash(string(raw))

		for _, rule := range factRules() {
			if !strings.Contains(text, rule.phrase) {
				t.Errorf("prompts/%s.md lost the phrase %q of the row %s", name, rule.phrase, rule.row)
			}
		}
	}
}

func facts() map[string]any {
	return map[string]any{
		"repo": "owner/name", "source": "/srv/clone", "forge": "github", "tracker": "beads", "base_branch": "integration", "gate": "make check", "build_host": "rig",
		"gate_steps": []any{},
		"vars": map[string]any{
			"people": map[string]any{"owner": "ann", "third_party_idle_hours": "24"}, "epics": map[string]any{"bugs": "E-1"},
			"gate_files": []any{".github/workflows/ci.yml"}, "conventions": []any{"AGENTS.md"}, "brief_rules": []any{"name the tempting wrong fix"},
			"stacked_rules": []any{"merge the base first"}, "limits": []any{"never run rm on a glob"}, "traps": []any{"the cache hides a stale build"},
			"token_rules": []any{"read a log by its summary lines"}, "changelog": "CHANGELOG.md",
			"review_skill": "your-review-skill",
		},
	}
}

// TestPrompts_TheFactsOfTheProjectReachTheText renders each prompt with facts and checks that every fact is in the text the agent reads.
func TestPrompts_TheFactsOfTheProjectReachTheText(t *testing.T) {
	t.Parallel()

	want := []string{
		"owner/name", "/srv/clone", "github", "beads", "integration", "make check", "`owner` is `ann`", "`third_party_idle_hours` is `24`", "`bugs` is `E-1`",
		".github/workflows/ci.yml", "AGENTS.md", "name the tempting wrong fix", "merge the base first", "never run rm on a glob", "the cache hides a stale build", "read a log by its summary lines",
	}

	for _, name := range factsLanes() {
		raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
		require.NoError(t, err)

		tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
		require.NoError(t, err)

		var out bytes.Buffer

		require.NoError(t, tmpl.Execute(&out, promptData(facts())), name)

		for _, fact := range want {
			require.Contains(t, out.String(), fact, "prompts/%s.md does not put the fact %q in the text", name, fact)
		}
	}
}

// TestPrompts_EveryPromptShowsTheGateThatRunsForAStringAndForAList renders each prompt with the gate text of a gate string and of a gate list
// (the text that the facts of the project hold, see gateText in internal/flow) and requires the gate line to hold it. An empty gate line fails.
func TestPrompts_EveryPromptShowsTheGateThatRunsForAStringAndForAList(t *testing.T) {
	t.Parallel()

	for gate, line := range map[string]string{
		"make check":                     "The gate is `make check`.",
		"fmt: make fmt; lint: make lint": "The gate is `fmt: make fmt; lint: make lint`.",
	} {
		for _, name := range factsLanes() {
			raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
			require.NoError(t, err)

			tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
			require.NoError(t, err)

			data := facts()
			data["gate"] = gate

			var out bytes.Buffer

			require.NoError(t, tmpl.Execute(&out, promptData(data)), name)
			require.Contains(t, out.String(), line, "prompts/%s.md does not show the gate %q", name, gate)
			require.NotContains(t, out.String(), "The gate is ``", "prompts/%s.md shows an empty gate", name)
		}
	}
}

func TestPrompts_AnEmptyFactRendersAsEmptyNotMissing(t *testing.T) {
	t.Parallel()

	empty := map[string]any{
		"repo": "", "source": "", "forge": "", "tracker": "", "base_branch": "", "gate": "", "build_host": "", "gate_steps": []any{}, "vars": map[string]any{"review_skill": ""},
	}

	for _, name := range factsLanes() {
		raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
		require.NoError(t, err)

		tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
		require.NoError(t, err)

		require.NoError(t, tmpl.Execute(&bytes.Buffer{}, promptData(empty)), name)
	}
}

func TestPrompts_TheLanesReadTheBaseRedsFromTheDataFileAndRefuseWithoutIt(t *testing.T) {
	t.Parallel()

	for _, name := range []string{implement, fix, review} {
		raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
		require.NoError(t, err)

		tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
		require.NoError(t, err)

		var out bytes.Buffer

		require.NoError(t, tmpl.Execute(&out, promptData(facts())), name)

		text := out.String()
		require.Contains(t, text, "the list `base_reds` in the data file /in.json", "prompts/%s.md names the data file of the step", name)
		require.Contains(t, text, "If the data file is missing or cannot be read, stop and refuse", "prompts/%s.md refuses without the file", name)
		require.NotContains(t, text, "The run names the file", "prompts/%s.md names no file that the run never passes", name)
	}
}

// TestPrompts_TheRenderedPromptsCarryTheBuildVersusBuyRows renders the prompts and requires the rows rule in the text that the agent reads. The implement prompt must also print the plan text, which is where the rows reach the implement lane.
func TestPrompts_TheRenderedPromptsCarryTheBuildVersusBuyRows(t *testing.T) {
	t.Parallel()

	rows := "ROW-SENTINEL: component x, feature y, citation z, verdict replace"

	for name, want := range map[string][]string{
		plan:      {"Build-versus-buy rows. For each component the plan adds, write one row", "put the rows in that text, one line for each component"},
		implement: {"Do not hand-roll a component that its row marks `replace` or `delete`", "The plan: " + rows},
		review:    {"Build-versus-buy rows. Read the diff and list each component that it adds", "so judge from the diff alone"},
		"design":  {"These three words judge a whole mechanism"},
	} {
		raw, err := fs.ReadFile(os.DirFS("prompts"), name+".md")
		require.NoError(t, err)

		tmpl, err := template.New(name).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
		require.NoError(t, err)

		data := promptData(facts())
		data["plan"] = rows

		var out bytes.Buffer

		require.NoError(t, tmpl.Execute(&out, data), name)

		text := squash(out.String())

		for _, phrase := range want {
			require.Contains(t, text, phrase, "the rendered prompt %s lost %q", name, phrase)
		}
	}
}

func TestPrompts_ThePlanIsAskedForNewBehaviorOnlyWhenTheRoundKeepsALedger(t *testing.T) {
	t.Parallel()

	raw, err := fs.ReadFile(os.DirFS("prompts"), plan+".md")
	require.NoError(t, err)

	tmpl, err := template.New(plan).Funcs(skillFuncs).Option("missingkey=error").Parse(string(raw))
	require.NoError(t, err)

	for ledger, asked := range map[string]bool{"": false, "/var/ledger": true} {
		data := promptData(facts())
		data["ledger_dir"] = ledger

		var out bytes.Buffer

		require.NoError(t, tmpl.Execute(&out, data))
		assert.Equal(t, asked, strings.Contains(out.String(), "Write the output `new_behavior` as `yes` or `no`"), "ledger_dir %q", ledger)
	}
}
