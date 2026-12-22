package codex_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapter_PassesTheConformanceSuite(t *testing.T) {
	t.Parallel()

	agenttest.TestAdapter(t, func() agent.Adapter { return codex.New() }, agenttest.WithLaunchArgs("-c", "agents.enabled=false", "-c", "features.multi_agent_v2=false"))
}

func TestProfile_RunsExecJSONWithTheNativeSandboxAndResumesWithASubcommand(t *testing.T) {
	t.Parallel()

	p := codex.New().Profile()

	assert.Equal(t, "codex", p.Binary)
	assert.Equal(t, []string{"exec", "--json"}, p.Args)
	assert.Equal(t, []string{"--sandbox", "workspace-write"}, p.EditArgs)
	assert.Equal(t, []string{"--sandbox", "read-only"}, p.NoEditArgs)
	assert.Equal(t, []string{"resume", "sid"}, p.Resume("sid"))
	assert.True(t, p.ResumeLast)
	assert.Equal(t, []string{"CODEX_HOME"}, p.ConfigVars)
	assert.Equal(t, ".codex", p.ConfigHome)
	assert.Equal(t, "--model", p.ModelFlag)
}

func TestProfile_HasNoSandboxPlanNoCostCapNoSkillLineAndTheRangeOfTheFirstReleaseWithOnFailure(t *testing.T) {
	t.Parallel()

	p := codex.New().Profile()

	assert.False(t, p.Sandbox)
	assert.False(t, p.Confine)
	assert.Empty(t, p.BudgetFlag)
	assert.False(t, p.StreamsCost)
	assert.Nil(t, p.SkillLine)
	assert.Equal(t, "0.173.0", p.SupportedFrom)
	assert.Equal(t, "0.174.0", p.SupportedBefore)
	assert.Positive(t, p.DefaultTimeout)
}

func TestProfile_DeclaresNoUsageWindowBecauseTheUsageIsUnknown(t *testing.T) {
	t.Parallel()

	assert.Empty(t, codex.New().Profile().Windows)

	_, known := codex.New().ReadUsage(t.Context(), model.Runner{Name: "c", Agent: codex.Name}).Usage()
	assert.False(t, known)
}

// writeRollout makes the file that Codex 0.173.0 writes for a thread: sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl.
func writeRollout(t *testing.T, home, day, id string) string {
	t.Helper()

	path := filepath.Join(home, "sessions", day, "rollout-2026-12-02T21-54-15-"+id+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))

	return path
}

func TestTranscriptPath_IsTheRolloutFileInTheDatedFolderOfTheSession(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	id := "0197b6a2-1c3d-7e4f-8a9b-0c1d2e3f4a5b"
	older := writeRollout(t, home, "2026/11/30", "0197b6a2-aaaa-7e4f-8a9b-0c1d2e3f4a5b")
	want := writeRollout(t, home, "2026/12/02", id)

	assert.Equal(t, want, codex.New().TranscriptPath(home, "/work", id))
	assert.NotEqual(t, older, codex.New().TranscriptPath(home, "/work", id))
}

func TestTranscriptPath_NamesAPlaceholderInsideTheLoginFolderWhenNoFileHoldsTheSession(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "no-sessions-folder")
	assert.Equal(t, filepath.Join(missing, "sessions", "s1"), codex.New().TranscriptPath(missing, "/work", "s1"))

	home := t.TempDir()
	writeRollout(t, home, "2026/12/02", "other")
	assert.Equal(t, filepath.Join(home, "sessions", "s1"), codex.New().TranscriptPath(home, "/work", "s1"))
}

func TestTranscriptPath_AnIdThatSharesAPrefixOrASuffixWithAnotherFindsOnlyItsOwnFile(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	longer := writeRollout(t, home, "2026/12/01", "abcd")
	dashed := writeRollout(t, home, "2026/12/02", "x-abc")

	assert.Equal(t, filepath.Join(home, "sessions", "abc"), codex.New().TranscriptPath(home, "/work", "abc"))

	own := writeRollout(t, home, "2026/12/03", "abc")
	assert.Equal(t, own, codex.New().TranscriptPath(home, "/work", "abc"))
	assert.Equal(t, longer, codex.New().TranscriptPath(home, "/work", "abcd"))
	assert.Equal(t, dashed, codex.New().TranscriptPath(home, "/work", "x-abc"))
}

func TestTranscriptPath_AnIdThatIsNotAUUIDIsMatchedLiterally(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	writeRollout(t, home, "2026/12/02", "abc")
	assert.Equal(t, filepath.Join(home, "sessions", "a.c"), codex.New().TranscriptPath(home, "/work", "a.c"))
	assert.Equal(t, filepath.Join(home, "sessions", ".*"), codex.New().TranscriptPath(home, "/work", ".*"))

	own := writeRollout(t, home, "2026/12/02", "my thread.v1 (draft)")
	assert.Equal(t, own, codex.New().TranscriptPath(home, "/work", "my thread.v1 (draft)"))
}

func TestTranscriptPath_EntersASessionsFolderThatIsASymlink(t *testing.T) {
	t.Parallel()

	target, home := t.TempDir(), t.TempDir()
	writeRollout(t, target, "2026/12/02", "sid")
	require.NoError(t, os.Symlink(filepath.Join(target, "sessions"), filepath.Join(home, "sessions")))

	want := filepath.Join(home, "sessions", "2026", "12", "02", "rollout-2026-12-02T21-54-15-sid.jsonl")
	assert.Equal(t, want, codex.New().TranscriptPath(home, "/work", "sid"))
}

func TestTranscriptPath_SkipsAFolderThatCannotBeReadAndFindsTheFileAfterIt(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("a root user reads every folder")
	}

	home := t.TempDir()
	locked := filepath.Join(home, "sessions", "2025")
	require.NoError(t, os.MkdirAll(locked, 0o700))
	require.NoError(t, os.Chmod(locked, 0o000))

	want := writeRollout(t, home, "2026/12/02", "sid")
	assert.Equal(t, want, codex.New().TranscriptPath(home, "/work", "sid"))
}

func TestTranscriptPath_IgnoresANameOrAPlaceThatCodexDoesNotUseForTheSession(t *testing.T) {
	t.Parallel()

	const stamp = "2026-12-02T21-54-15"

	cases := map[string]string{
		"a_prefix_before_rollout":       "sessions/2026/12/02/x.rollout-" + stamp + "-sid.jsonl",
		"a_suffix_after_jsonl":          "sessions/2026/12/02/rollout-" + stamp + "-sid.jsonl.bak",
		"any_character_for_the_dot":     "sessions/2026/12/02/rollout-" + stamp + "-sidXjsonl",
		"the_archived_sessions_folder":  "archived_sessions/2026/12/02/rollout-" + stamp + "-sid.jsonl",
		"a_folder_named_like_a_rollout": "sessions/2026/12/02/rollout-" + stamp + "-sid.jsonl/inner.txt",
	}

	for name, rel := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			home := t.TempDir()
			path := filepath.Join(home, filepath.FromSlash(rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
			require.NoError(t, os.WriteFile(path, []byte("{}\n"), 0o600))

			assert.Equal(t, filepath.Join(home, "sessions", "sid"), codex.New().TranscriptPath(home, "/work", "sid"))
		})
	}
}
