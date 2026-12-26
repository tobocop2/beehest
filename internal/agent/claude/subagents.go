package claude

import (
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/tobocop2/beehest/internal/agent"
)

// skillFile is the file of a skill folder that holds its frontmatter and its text.
const skillFile = "SKILL.md"

// contextKey is the frontmatter key of a skill that names where the skill runs, and forkContext its value for a skill that runs in a subagent.
const (
	contextKey  = "context"
	forkContext = "fork"
)

// subagentTools returns the tools that start a subagent, for a run that may start none. Task is the name of Agent before Claude Code 2.1.63.
func subagentTools(in agent.LaunchInput) []string {
	if in.Subagents {
		return nil
	}

	return []string{"Agent", "Task", "Workflow"}
}

// bundledSkillsOff is the variable that turns off the skills that ship with the CLI. One of them, code-review, runs in a subagent of its own even when the
// tools of subagentTools are denied (testdata/subagents-code-review.jsonl). The skills of the plugin folder still load.
const bundledSkillsOff = "CLAUDE_CODE_DISABLE_BUNDLED_SKILLS"

// subagentEnv returns the variables of a run that may start no subagent, or none for a run that may.
func subagentEnv(in agent.LaunchInput) map[string]string {
	if in.Subagents {
		return nil
	}

	return map[string]string{bundledSkillsOff: "1"}
}

// denyTools returns the one --disallowedTools flag of a launch, or no argument for no tool.
func denyTools(tools []string) []string {
	if len(tools) == 0 {
		return nil
	}

	return append([]string{"--disallowedTools"}, tools...)
}

// forkRefusal returns why a run that may start no subagent cannot load its skills: one of them runs in a subagent by its frontmatter. It returns "" when none does.
func forkRefusal(in agent.LaunchInput) string {
	if in.Subagents {
		return ""
	}

	for _, folder := range in.Skills {
		raw, err := os.ReadFile(filepath.Join(folder, skillFile)) //nolint:gosec // the folder of a skill that the workflow names
		if err == nil && forks(string(raw)) {
			return "the skill " + filepath.Base(folder) + " runs in a subagent (context: fork in its " + skillFile +
				"), and this step may start no subagent. The step did not start. Set subagents = True on the step, or remove the skill from the prompt."
		}
	}

	return ""
}

// forks reports whether the frontmatter of a skill file asks for a subagent. When the frontmatter is no valid YAML, which Claude Code can still load, the line
// of the key decides alone.
func forks(text string) bool {
	head := frontmatter(text)

	var fields map[string]yaml.Node
	if yaml.Unmarshal([]byte(head), &fields) == nil {
		return isFork(fields)
	}

	for line := range strings.Lines(head) {
		if strings.HasPrefix(line, contextKey) && yaml.Unmarshal([]byte(line), &fields) == nil && isFork(fields) {
			return true
		}
	}

	return false
}

// isFork reports whether the fields name the fork context.
func isFork(fields map[string]yaml.Node) bool { return fields[contextKey].Value == forkContext }

// frontmatter returns the text between the first line of a skill file, when that is --- with or without spaces after it, and the next --- line, or "" for a file with none.
func frontmatter(text string) string {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")

	first, rest, _ := strings.Cut(text, "\n")
	if strings.TrimRight(first, " \t") != "---" {
		return ""
	}

	head, _, _ := strings.Cut(rest, "\n---")

	return head
}
