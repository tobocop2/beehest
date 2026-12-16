package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/cli"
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

func TestRunnerSkills_ARunnerWhoseAgentLoadsNoSkillsIsSkipped(t *testing.T) {
	t.Parallel()

	read := skillReader(t, t.TempDir())

	assert.Empty(t, read(model.Runner{Name: "o", Agent: opencode.Name, ConfigDir: t.TempDir()}, []string{"s1"}), "an agent with no skill line is refused by the step itself")
	assert.Empty(t, read(model.Runner{Name: "x", Agent: "no-such-agent"}, []string{"s1"}), "an agent with no adapter has no skill folder")
	assert.Empty(t, read(model.Runner{Name: "a", Agent: claude.Name, ConfigDir: t.TempDir()}, nil), "no declared skill needs no folder")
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
