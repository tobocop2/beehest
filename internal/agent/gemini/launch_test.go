package gemini_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

func TestPlain_WithNoOutputFileAddsNothing(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, gemini.New(noFile).Plain(agent.LaunchInput{RunDir: t.TempDir(), Subagents: true}))
}

func TestPlain_OpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	write := []string{"/out/b/one.json", "/out/a/two.json", "/out/b/three.json"}
	want := []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}

	assert.Equal(t, want, gemini.New(noFile).Plain(agent.LaunchInput{RunDir: t.TempDir(), Write: write}).Args)
}

func TestLaunch_TheAnswerCarriesTheOutputsOnlyWhenTheRunMayNotEdit(t *testing.T) {
	t.Parallel()

	reads := agent.LaunchInput{RunDir: t.TempDir(), Write: []string{"/out/a/y.json"}}
	edits := agent.LaunchInput{RunDir: t.TempDir(), Write: []string{"/out/a/y.json"}, Edits: true}

	for name, launch := range map[string]func(agent.LaunchInput) agent.Launch{
		"plain": gemini.New(noFile).Plain,
		"sandbox": func(in agent.LaunchInput) agent.Launch {
			return gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in)
		},
	} {
		assert.Equal(t, "/out/a/y.json", launch(reads).AnswerFile, name)
		assert.Contains(t, launch(reads).PromptEnd, "alone on the last line", name)
		assert.Empty(t, launch(edits).AnswerFile, name)
		assert.Empty(t, launch(edits).PromptEnd, name)
	}
}

func TestSandbox_TurnsTheNativeSandboxOffAndKeepsTheTemporaryFilesInTheTemporaryFolderOfThePlan(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	plan := agent.SandboxPlan{Work: "/work", Temp: "/state/temp"}

	got := gemini.New(noFile).Sandbox(plan, agent.LaunchInput{RunDir: runDir, Subagents: true})

	assert.Equal(t, map[string]string{"GEMINI_SANDBOX": "false", "TMPDIR": "/state/temp", "TMPPREFIX": "/state/temp/zsh"}, got.Env)
	assert.Empty(t, got.Args)
}

func TestSandbox_OpensTheFolderOfEachOutputFileLikeThePlainLaunch(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	adapter := gemini.New(noFile)
	write := []string{"/out/b/one.json", "/out/a/two.json"}

	assert.Equal(t, []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}, adapter.Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, agent.LaunchInput{RunDir: runDir, Write: write}).Args)
	assert.Empty(t, adapter.Plain(agent.LaunchInput{RunDir: runDir, Write: write, Subagents: true}).Env, "a run with no sandbox sets no variable")
}
