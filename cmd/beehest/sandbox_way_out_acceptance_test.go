package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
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

// wayOutCheck says why the text does not match the kind for the agent, or returns "" when it matches. with lists the agents that have a sandbox.
func wayOutCheck(kind, name, text string, with, without []string) string {
	switch kind {
	case "":
		if text != "" {
			return "want no refusal, got " + text
		}
	case "windows":
		if text != name+wayOutWindows {
			return "want the Windows refusal unchanged, got " + text
		}
	case "no-enforcer":
		if text != name+wayOutNoEnf {
			return "want the no-enforcer refusal unchanged, got " + text
		}
	case "no-sandbox":
		prefix := name + " has no sandbox, so a step with the sandbox on does not start. " + wayOutStem
		if !strings.HasPrefix(text, prefix) {
			return "want the prefix " + prefix + ", got " + text
		}

		if strings.Contains(text, "Claude runner") {
			return "still names only a Claude runner: " + text
		}

		rest := text[len(prefix):]
		for _, a := range with {
			if !regexp.MustCompile(`\b` + regexp.QuoteMeta(a) + `\b`).MatchString(rest) {
				return "does not name " + a + ": " + text
			}
		}

		for _, a := range without {
			if regexp.MustCompile(`\b` + regexp.QuoteMeta(a) + `\b`).MatchString(rest) {
				return "names " + a + ", which has no sandbox: " + text
			}
		}
	}

	return ""
}

func TestAcceptance_SandboxRefusalNamesEveryAgentWithASandbox(t *testing.T) {
	t.Parallel()

	entries := agentEntries(nil)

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

	// Positive control of the generator: the registry at the tip has three agents with a sandbox and one without, so the no-sandbox rows are not empty.
	require.Equal(t, []string{"claude", "gemini", "opencode"}, with)
	require.Equal(t, []string{"codex"}, without)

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

	red := 0

	for _, c := range cells {
		adapter := entries[c.agent].build()
		p := adapter.Profile()
		kind := wayOutOracle(c, p)
		got, skip := wayOutRoute(t, c, adapter)

		if skip {
			continue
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
			red++
		}

		t.Logf("ROW agent=%s goos=%s boxed=%t enforcer=%t route=%s expect=%s %s", c.agent, c.goos, c.boxed, c.enforcer, c.route, cmpOr(kind, "none"), state)

		if verdict != "" {
			t.Errorf("ROW %v: %s", c, verdict)
		}
	}

	t.Logf("cells=%d red=%d", len(cells), red)
}

func cmpOr(a, b string) string {
	if a == "" {
		return b
	}

	return a
}

// wayOutRoute returns the refusal text that the route of the cell prints, without the dry-run frame, and whether the route does not apply to the cell.
func wayOutRoute(t *testing.T, c wayOutCell, adapter agent.Adapter) (string, bool) {
	t.Helper()

	var plan *agent.SandboxPlan
	if c.boxed {
		plan = &agent.SandboxPlan{Work: t.TempDir()}
	}

	var enforcer sandbox.Enforcer
	if c.enforcer {
		enforcer = &fakeEnforcer{}
	}

	spec := agent.Spec{Adapter: adapter, Sandbox: plan, Enforcer: enforcer}

	switch c.route {
	case "refusal":
		return agent.SandboxRefusal(spec, adapter.Profile(), c.goos), false
	case "runner":
		// A runner that passes the sandbox check goes on to start the CLI, so the route applies only to a cell where the check refuses.
		if agent.SandboxRefusal(spec, adapter.Profile(), c.goos) == "" {
			return "", true
		}

		got := agent.Runner{OS: c.goos}.Run(context.Background(), spec)
		if got.Outcome != agent.OutcomeNotStarted {
			t.Errorf("ROW %v: want not started, got %v", c, got.Outcome)
		}

		return got.Note, false
	}

	// The dry run: dry-plain is a call with no keyword under the project mode, dry-keyword a call with the sandbox keyword under sandbox off.
	runner := model.Runner{Name: "main", Agent: c.agent, ConfigDir: t.TempDir()}
	home := t.TempDir()
	a := agents{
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
	check := func(_ string, boxed bool) string { return a.sandboxRefusalOf(config.Project{}, runner, boxed) }

	mode, more := model.SandboxOff, ""

	switch {
	case c.route == "dry-keyword" && !c.boxed:
		return "", true
	case c.route == "dry-keyword":
		more = ", sandbox = sandbox(network = [])"
	case c.boxed:
		mode = model.SandboxOn
	}

	out := dryOutput(t, more, mode, check)

	const frame = "the runner main cannot run this step: "

	i := strings.Index(out, frame)
	if i < 0 {
		return "", false
	}

	line := out[i+len(frame):]
	if j := strings.IndexByte(line, '\n'); j >= 0 {
		line = line[:j]
	}

	assert.NotEmpty(t, line)

	return line, false
}
