package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

// skillReader returns the reader of the build for a home folder, over the real adapter table.
func skillReader(t *testing.T, home string) cli.RunnerSkills {
	t.Helper()

	table := newAdapters(beadstest.NewBd(t), nil, map[string]string{"HOME": home})

	return runnerSkills(table, func() (string, error) { return home, nil })
}

// holdSkill makes the skill folder of a config folder, with its SKILL.md.
func holdSkill(t *testing.T, configDir, name string) {
	t.Helper()

	folder := filepath.Join(configDir, "skills", name)
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o600))
}

func TestRunnerSkills_ARunnerWithItsOwnConfigFolderIsCheckedThere(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	own := filepath.Join(t.TempDir(), "claude-s2b")

	// The default folder of the CLI holds both skills, and the folder of the runner holds one: only the folder of the runner counts.
	holdSkill(t, filepath.Join(home, ".claude"), "s1")
	holdSkill(t, filepath.Join(home, ".claude"), "s2")
	holdSkill(t, own, "s1")

	got := skillReader(t, home)(model.Runner{Name: "b", Agent: claude.Name, ConfigDir: own}, []string{"s1", "s2"})

	assert.Equal(t, "runner b: the step names the skill s2, and "+filepath.Join(own, "skills", "s2")+" holds no SKILL.md. The step did not start. Install the skill there, or remove it from the prompt.", got)
}

func TestBuildInfo_TheBinaryWiresTheRunnerSkillReader(t *testing.T) {
	t.Parallel()

	info := buildInfo(map[string]string{"HOME": t.TempDir()}, "dev", cli.Flow{})
	require.NotNil(t, info.RunnerSkills, "the binary gives the dry run no skill reader")

	own := t.TempDir()
	got := info.RunnerSkills(model.Runner{Name: "b", Agent: claude.Name, ConfigDir: own}, []string{"s2"})

	assert.Contains(t, got, "runner b: the step names the skill s2")
	assert.Contains(t, got, filepath.Join(own, "skills", "s2"))
}

func TestRunnerSkills_ARunnerWithNoConfigDirReadsTheDefaultFolderOfItsCLI(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	holdSkill(t, filepath.Join(home, ".claude"), "s1")

	read := skillReader(t, home)
	runner := model.Runner{Name: "a", Agent: claude.Name}

	assert.Empty(t, read(runner, []string{"s1"}))
	assert.Contains(t, read(runner, []string{"s1", "s9"}), filepath.Join(home, ".claude", "skills", "s9")+" holds no SKILL.md")
}

func TestRunnerSkills_ARunnerWithNoAdapterAndAWalkWithNoDeclaredSkillAreSkipped(t *testing.T) {
	t.Parallel()

	read := skillReader(t, t.TempDir())

	assert.Empty(t, read(model.Runner{Name: "x", Agent: "no-such-agent"}, []string{"s1"}), "an agent with no adapter has no skill folder")
	assert.Empty(t, read(model.Runner{Name: "a", Agent: claude.Name, ConfigDir: t.TempDir()}, nil), "no declared skill needs no folder")
}

// stepOf starts a step of the runner that declares the skill. It returns the note of a step that did not start, and whether the CLI started.
func stepOf(t *testing.T, home string, runner model.Runner, name string) (string, bool) {
	t.Helper()

	cfg := config.Config{Runners: []model.Runner{runner}}
	table := newAdapters(beadstest.NewBd(t), nil, map[string]string{"HOME": home})
	step := newAgents(cfg, flow.Options{StateDir: t.TempDir(), Env: map[string]string{"PATH": "/bin"}}, outerSystem, treeAt(t.TempDir()), table, nil)
	step.home = func() (string, error) { return home, nil }

	started := false
	step.run = func(context.Context, agent.Spec) agent.Result {
		started = true

		return agent.Result{Outcome: agent.OutcomeExited}
	}

	// The fake CLI prints nothing, so a step that starts can end with an error of its output. Only the start counts here.
	result, err := step.Run(t.Context(), flow.AgentRequest{Item: "1", Project: "p", Login: runner.Name, Prompt: "go", Skills: []string{name}})
	if started {
		return "", true
	}

	require.NoError(t, err)
	require.Equal(t, agent.OutcomeNotStarted, result.Outcome)

	return result.Note, false
}

// skillRow is one runner that holds or lacks a skill.
type skillRow struct {
	name  string
	agent model.Agent
	// own gives the runner its own config_dir. skills is the folder under that config_dir, or under the home folder, that holds the skill.
	own    bool
	skills string
	// noFolder is a runner that has no folder to find a skill in, so it is refused also when the skill is present elsewhere.
	noFolder bool
}

func TestRunnerSkills_TheCheckAndTheStepAgreeForEachRunner(t *testing.T) {
	t.Parallel()

	rows := []skillRow{
		{name: "claude with config_dir", agent: claude.Name, own: true, skills: "."},
		{name: "claude with no config_dir", agent: claude.Name, skills: ".claude"},
		{name: "opencode with config_dir", agent: opencode.Name, own: true, skills: "."},
		{name: "opencode with no config_dir", agent: opencode.Name, skills: ".claude", noFolder: true},
		{name: "codex", agent: codex.Name, skills: ".codex"},
		{name: "gemini with config_dir", agent: gemini.Name, own: true, skills: ".gemini"},
		{name: "gemini with no config_dir", agent: gemini.Name, skills: ".gemini"},
	}

	for _, row := range rows {
		for _, present := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, skill present %t", row.name, present), func(t *testing.T) {
				t.Parallel()

				assertCheckAndStepAgree(t, row, present)
			})
		}
	}
}

// assertCheckAndStepAgree runs the check and a step of the runner of the row, and compares their verdicts and their texts.
func assertCheckAndStepAgree(t *testing.T, row skillRow, present bool) {
	t.Helper()

	home := t.TempDir()
	runner := model.Runner{Name: "r", Agent: row.agent}
	base := home

	if row.own {
		runner.ConfigDir = t.TempDir()
		base = runner.ConfigDir
	}

	if present {
		holdSkill(t, filepath.Join(base, row.skills), "s1")
	}

	line := skillReader(t, home)(runner, []string{"s1"})
	note, started := stepOf(t, home, runner, "s1")

	if present && !row.noFolder {
		assert.Empty(t, line, "the check")
		assert.True(t, started, "the step did not start: %s", note)

		return
	}

	assert.False(t, started, "the step started")
	assert.Contains(t, note, "the step names the skill s1")
	assert.Equal(t, "runner r: "+note, line)
}

func TestRunnerSkills_TheRefusalIsTheStepRefusalWithTheRunnerName(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	own := t.TempDir()
	holdSkill(t, own, "linked")
	require.NoError(t, os.Symlink(filepath.Join(home, "elsewhere"), filepath.Join(own, "skills", "linked", "ref")))

	runner := model.Runner{Name: "b", Agent: claude.Name, ConfigDir: own}
	got := skillReader(t, home)(runner, []string{"linked", "one", "two"})
	lines := strings.Split(got, "\n")

	require.Len(t, lines, 3, "one line for each skill that fails")
	assert.Equal(t, "runner b: the step names the skill linked, and its folder holds the link "+filepath.Join(own, "skills", "linked", "ref")+". A copy of the skill would keep the link, and its target can be outside the skill. The step did not start. Replace the link with the file it points to.", lines[0])
	assert.Contains(t, lines[1], "runner b: the step names the skill one,")
	assert.Contains(t, lines[2], "runner b: the step names the skill two,")

	// The step refuses with the text of the line, less the prefix: the check reads the code that the step runs.
	table := newAdapters(beadstest.NewBd(t), nil, map[string]string{"HOME": home})
	_, note := agents{adapter: table.agent, home: func() (string, error) { return home, nil }}.skillsOf(flow.AgentRequest{Skills: []string{"one"}}, own)
	assert.Equal(t, "runner b: "+note, lines[1])
}

func TestRunnerSkills_ARunnerThatCannotFindItsDefaultFolderGetsOneLine(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, map[string]string{})
	read := runnerSkills(table, func() (string, error) { return "", errors.New("no home") })

	got := read(model.Runner{Name: "a", Agent: claude.Name}, []string{"s1", "s2"})

	assert.Equal(t, "runner a: the runner a has no config_dir, and beehest cannot find the home folder for the default config folder of its CLI. The step did not start. Set config_dir on the runner.", got)
}
