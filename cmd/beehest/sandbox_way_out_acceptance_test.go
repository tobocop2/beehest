package main

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Acceptance: the refusal of a sandboxed step on an agent with no sandbox names every agent that has one as the way out, and no other refusal changes.
// The generator walks every registered agent, every system, the sandbox on and off, an enforcer or none, and the three routes that print the refusal:
// the runner, the plain check of the dry run, and the dry run of a call with the sandbox keyword. The oracle is a decision table written here from the
// profile flags of the registry, not the code under test.

const (
	wayOutStem    = `Set sandbox = "off" in the project, or use a runner whose agent has a sandbox`
	wayOutAdvice  = " The call sets sandbox itself, so to run it with no sandbox, also remove the sandbox keyword of the call."
	wayOutWindows = ` runs commands with no sandbox on Windows, so a step with the sandbox on does not start. Set sandbox = "off" in the project to run it with no sandbox.`
	wayOutNoEnf   = ` has no sandbox of its own, and the step names no enforcer to run it under, so the step does not start. Set sandbox = "off" in the project to run it with no sandbox.`
)

// wayOutCell is one cell of the expected-behavior table: an agent, a system, a sandbox mode, an enforcer mode and a route.
type wayOutCell struct {
	agent    model.Agent
	goos     string
	boxed    bool
	enforcer bool
	route    string
}

// wayOutOracle returns the kind of refusal the cell expects: "" for none, "no-sandbox", "windows" or "no-enforcer".
func wayOutOracle(c wayOutCell, p agent.Profile) string {
	switch {
	case !c.boxed:
		return ""
	case !p.Sandbox:
		return "no-sandbox"
	case c.goos == "windows":
		return "windows"
	case p.Confine && !c.enforcer:
		return "no-enforcer"
	}

	return ""
}

// wayOutNames says whether the text names the agent as a whole word.
func wayOutNames(text, name string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(text)
}

// wayOutSame says why the text is not the wanted text, or returns "" when it is.
func wayOutSame(text, want, what string) string {
	if text != want {
		return "want the " + what + " refusal unchanged, got " + text
	}

	return ""
}

// wayOutCheckNoSandbox says why the text does not match the refusal of an agent with no sandbox. with lists the agents that have a sandbox.
func wayOutCheckNoSandbox(name, text string, with, without []string) string {
	prefix := name + " has no sandbox, so a step with the sandbox on does not start. " + wayOutStem
	if !strings.HasPrefix(text, prefix) {
		return "want the prefix " + prefix + ", got " + text
	}

	if strings.Contains(text, "Claude runner") {
		return "still names only a Claude runner: " + text
	}

	rest := text[len(prefix):]

	for _, a := range with {
		if !wayOutNames(rest, a) {
			return "does not name " + a + ": " + text
		}
	}

	for _, a := range without {
		if wayOutNames(rest, a) {
			return "names " + a + ", which has no sandbox: " + text
		}
	}

	return ""
}

// wayOutCheck says why the text does not match the kind for the agent, or returns "" when it matches. with lists the agents that have a sandbox.
func wayOutCheck(kind, name, text string, with, without []string) string {
	switch kind {
	case "windows":
		return wayOutSame(text, name+wayOutWindows, "Windows")
	case "no-enforcer":
		return wayOutSame(text, name+wayOutNoEnf, "no-enforcer")
	case "no-sandbox":
		return wayOutCheckNoSandbox(name, text, with, without)
	}

	if text != "" {
		return "want no refusal, got " + text
	}

	return ""
}

// wayOutRegistry splits the agents of the registry into those with a sandbox and those without, each list sorted.
func wayOutRegistry(entries map[model.Agent]agentAdapter) ([]string, []string) {
	var with, without []string

	for name, entry := range entries {
		if entry.build().Profile().Sandbox {
			with = append(with, string(name))
		} else {
			without = append(without, string(name))
		}
	}

	slices.Sort(with)
	slices.Sort(without)

	return with, without
}

// wayOutCells lists every cell of the table for the agents of the registry, in a fixed order.
func wayOutCells(entries map[model.Agent]agentAdapter) []wayOutCell {
	var cells []wayOutCell

	for name := range entries {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			for _, boxed := range []bool{false, true} {
				for _, enforcer := range []bool{false, true} {
					for _, route := range []string{"runner", "refusal", "dry-plain", "dry-keyword"} {
						cells = append(cells, wayOutCell{name, goos, boxed, enforcer, route})
					}
				}
			}
		}
	}

	slices.SortFunc(cells, func(a, b wayOutCell) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })

	return cells
}

// wayOutRow runs one cell through its route and judges the text. It returns whether the cell is red, and skips the subtest when the route does not apply to the cell.
func wayOutRow(t *testing.T, entries map[model.Agent]agentAdapter, c wayOutCell, with, without []string) bool {
	t.Helper()

	adapter := entries[c.agent].build()
	kind := wayOutOracle(c, adapter.Profile())

	got, skip := wayOutRoute(t, c, adapter)
	if skip {
		t.Skip("the route does not apply to this cell")
	}

	if c.route == "dry-keyword" && kind != "" && got != "" {
		if !strings.HasSuffix(got, wayOutAdvice) {
			t.Errorf("ROW %v kind=%s: want the keyword advice, got %s", c, kind, got)
		}

		got = strings.TrimSuffix(got, wayOutAdvice)
	}

	verdict := wayOutCheck(kind, string(c.agent), got, with, without)
	state := "green"

	if verdict != "" {
		state = "RED"
	}

	t.Logf("ROW agent=%s goos=%s boxed=%t enforcer=%t route=%s expect=%s %s", c.agent, c.goos, c.boxed, c.enforcer, c.route, cmp.Or(kind, "none"), state)

	if verdict != "" {
		t.Errorf("ROW %v: %s", c, verdict)
	}

	return verdict != ""
}

func TestAcceptance_SandboxRefusalNamesEveryAgentWithASandbox(t *testing.T) {
	t.Parallel()

	entries := agentEntries(nil)
	with, without := wayOutRegistry(entries)

	// Positive control of the generator: the registry at the tip has three agents with a sandbox and one without, so the no-sandbox rows are not empty.
	require.Equal(t, []string{"claude", "gemini", "opencode"}, with)
	require.Equal(t, []string{"codex"}, without)

	cells := wayOutCells(entries)
	var red atomic.Int32

	// The cleanup of the test runs after every parallel subtest has ended.
	t.Cleanup(func() { t.Logf("cells=%d red=%d", len(cells), red.Load()) })

	for _, c := range cells {
		name := fmt.Sprintf("%s/%s/boxed=%t/enforcer=%t/%s", c.agent, c.goos, c.boxed, c.enforcer, c.route)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if isRed := wayOutRow(t, entries, c, with, without); isRed {
				red.Add(1)
			}
		})
	}
}

// wayOutSpec builds the spec of a cell: a sandbox plan when the sandbox is on, and a fake enforcer when the cell has one.
func wayOutSpec(t *testing.T, c wayOutCell, adapter agent.Adapter) agent.Spec {
	t.Helper()

	var plan *agent.SandboxPlan
	if c.boxed {
		plan = &agent.SandboxPlan{Work: t.TempDir()}
	}

	var enforcer sandbox.Enforcer
	if c.enforcer {
		enforcer = &fakeEnforcer{}
	}

	return agent.Spec{Adapter: adapter, Sandbox: plan, Enforcer: enforcer}
}

// wayOutRoute returns the refusal text that the route of the cell prints, without the dry-run frame, and whether the route does not apply to the cell.
func wayOutRoute(t *testing.T, c wayOutCell, adapter agent.Adapter) (string, bool) {
	t.Helper()

	spec := wayOutSpec(t, c, adapter)

	switch c.route {
	case "refusal":
		return agent.SandboxRefusal(spec, adapter.Profile(), c.goos), false
	case "runner":
		return wayOutRunner(t, c, spec)
	}

	return wayOutDry(t, c)
}

// wayOutRunner runs the runner on the spec. A runner that passes the sandbox check goes on to start the CLI, so the route applies only to a cell where the check refuses.
func wayOutRunner(t *testing.T, c wayOutCell, spec agent.Spec) (string, bool) {
	t.Helper()

	if agent.SandboxRefusal(spec, spec.Adapter.Profile(), c.goos) == "" {
		return "", true
	}

	got := agent.Runner{OS: c.goos}.Run(context.Background(), spec)
	if got.Outcome != agent.OutcomeNotStarted {
		t.Errorf("ROW %v: want not started, got %v", c, got.Outcome)
	}

	return got.Note, false
}

// wayOutAgents builds the agents of the host that a dry run of the cell asks: a fake enforcer for the outer sandbox, and the build of the cell for the enforcer of the step.
func wayOutAgents(t *testing.T, c wayOutCell) agents {
	t.Helper()

	home := t.TempDir()

	return agents{
		adapter: func(name model.Agent) agent.Adapter { return agentEntries(nil)[name].build() },
		goos:    c.goos,
		outer:   &fakeEnforcer{},
		home:    func() (string, error) { return home, nil },
		enforcer: func(string) (sandbox.Enforcer, error) {
			if !c.enforcer {
				return nil, nil //nolint:nilnil // a build that names no enforcer
			}

			return &fakeEnforcer{}, nil
		},
	}
}

// wayOutDryShape says how the dry run of the cell is set up: dry-plain is a call with no keyword under the project mode, dry-keyword a call with the sandbox keyword under sandbox off.
// It returns the mode, the extra text of the call and whether the route does not apply to the cell.
func wayOutDryShape(c wayOutCell) (model.SandboxMode, string, bool) {
	switch {
	case c.route == "dry-keyword" && !c.boxed:
		return model.SandboxOff, "", true
	case c.route == "dry-keyword":
		return model.SandboxOff, ", sandbox = sandbox(network = [])", false
	case c.boxed:
		return model.SandboxOn, "", false
	}

	return model.SandboxOff, "", false
}

// wayOutFrame is the text that the dry run prints before the refusal line.
const wayOutFrame = "the runner main cannot run this step: "

// wayOutFrameLine returns the refusal line that follows the frame of the dry run, or "" when the output holds no frame.
func wayOutFrameLine(out string) string {
	i := strings.Index(out, wayOutFrame)
	if i < 0 {
		return ""
	}

	line := out[i+len(wayOutFrame):]
	if j := strings.IndexByte(line, '\n'); j >= 0 {
		line = line[:j]
	}

	return line
}

// wayOutDry runs the dry run of the cell and returns the refusal line of it, and whether the route does not apply to the cell.
func wayOutDry(t *testing.T, c wayOutCell) (string, bool) {
	t.Helper()

	mode, more, skip := wayOutDryShape(c)
	if skip {
		return "", true
	}

	runner := model.Runner{Name: "main", Agent: c.agent, ConfigDir: t.TempDir()}
	a := wayOutAgents(t, c)
	check := func(_ string, boxed bool) string { return a.sandboxRefusalOf(config.Project{}, runner, boxed) }

	out := dryOutput(t, more, mode, check)

	line := wayOutFrameLine(out)
	if strings.Contains(out, wayOutFrame) {
		assert.NotEmpty(t, line)
	}

	return line, false
}
