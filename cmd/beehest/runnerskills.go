package main

import (
	"strings"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// runnerSkills returns the reader that the dry run of a workflow uses to check the skill folder of each runner. It asks the same code that a step asks when it starts.
func runnerSkills(table adapters, home func() (string, error)) cli.RunnerSkills {
	return agents{adapter: table.agent, home: home}.skillLines
}

// skillLines returns one line for each declared skill that the config folder of the runner lacks, each line with the text that a step of the runner prints and the name of the runner before it.
// It returns "" for a runner whose agent has no skill line, and for a runner that holds every skill.
func (a agents) skillLines(runner model.Runner, names []string) string {
	adapter := a.adapter(runner.Agent)
	if adapter == nil || adapter.Profile().SkillLine == nil || len(names) == 0 {
		return ""
	}

	folder, unknown := a.configFolder(runner, adapter)
	if unknown != "" {
		return "runner " + runner.Name + ": " + unknown
	}

	var lines []string

	for _, name := range names {
		if _, missing := a.skillsOf(flow.AgentRequest{Skills: []string{name}}, folder); missing != "" {
			lines = append(lines, "runner "+runner.Name+": "+missing)
		}
	}

	return strings.Join(lines, "\n")
}
