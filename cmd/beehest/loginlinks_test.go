package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// plantedLogin is the text of the login file that the tests make. It is no login of any account.
const plantedLogin = "planted-login-text"

// loginAgents are the agents with a login folder: the config folder of the runner and the login file, both below the home folder.
func loginAgents() map[string]struct {
	adapter      agent.Adapter
	config, file string
} {
	return map[string]struct {
		adapter      agent.Adapter
		config, file string
	}{
		"claude":   {claude.New(nil), "claude-work", "claude-work/.credentials.json"},
		"codex":    {codex.New(), ".codex", ".codex/auth.json"},
		"gemini":   {gemini.New(""), "", ".gemini/oauth_creds.json"},
		"opencode": {opencode.New(), ".local/share", ".local/share/opencode/auth.json"},
	}
}

// linkTo makes a link at name to target, and the folder of name.
func linkTo(t *testing.T, target, name string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.Symlink(target, name))
}

// put writes text to the file at path, and makes its folder.
func put(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// readingAgent is a program that stands in for an agent CLI and prints on stderr what it reads at each path of the list.
const readingAgent = `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = --version ]; then echo "$VERSION_TEXT"; exit 0; fi
done
while IFS= read -r path; do echo "read:$(cat "$path" 2>/dev/null)" >&2; done
echo '{"type":"init","session_id":"s1","model":"m"}'
echo '{"type":"result","status":"success","stats":{"total_tokens":3,"input_tokens":2,"output_tokens":1}}'
`

// confinedAgents are the agents that run whole under the enforcer of beehest, with the version that their stand-in prints.
func confinedAgents() map[string]string {
	return map[string]string{string(gemini.Name): "0.72.0", string(opencode.Name): "1.19.5"}
}

// readStep runs a sandboxed step of the agent name with the sandbox_read path open, below the home folder. The stand-in reads each path of paths, below the home folder.
func readStep(t *testing.T, r *sandboxRig, name, open string, paths ...string) agent.Result {
	t.Helper()

	bin, version, tc := t.TempDir(), confinedAgents()[name], loginAgents()[name]
	program := "#!/bin/sh\nVERSION_TEXT=" + version + readingAgent[len("#!/bin/sh"):]
	require.NoError(t, exectest.Write(filepath.Join(bin, name), program))

	agents := &r.f.agents
	agents.adapter = func(model.Agent) agent.Adapter { return tc.adapter }
	agents.runners = []model.Runner{{Name: "main", Agent: model.Agent(name), ConfigDir: filepath.Join(r.home, tc.config)}}
	agents.env = map[string]string{"PATH": bin + ":/usr/bin:/bin", "HOME": r.home, "SHELL": "/bin/bash"}
	agents.run = agent.Runner{}.Run
	agents.enforcer = gitreads.ChooseEnforcer

	project := agents.projects["p"]
	project.SandboxRead = []string{filepath.Join(r.home, open)}
	agents.projects["p"] = project

	req := request()
	req.Prompt, req.Model, req.Resume, req.Sandbox = "", "m", "", &model.Sandbox{}
	req.Timeout, req.IdleTimeout = time.Minute, time.Minute

	for _, path := range paths {
		req.Prompt += filepath.Join(r.home, path) + "\n"
	}

	got, err := agents.Run(t.Context(), req)
	if !errors.Is(err, errNoSession) {
		require.NoError(t, err)
	}

	return got
}

// The enforcer of the machine confines the stand-in, and the login file is a link to a planted file. No sandbox_read path opens the planted file.
func TestAgentRun_AStepNeverReadsALoginAtThePlaceThatItsLinkNames(t *testing.T) {
	t.Parallel()

	if _, err := gitreads.ChooseEnforcer(""); err != nil {
		t.Skip("no enforcer runs on this machine: " + err.Error())
	}

	for name := range confinedAgents() {
		for _, open := range []string{"dots", "dots/deep", "dots/deep/login.json"} {
			t.Run(name+"/"+filepath.Base(open), func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				put(t, filepath.Join(r.home, "dots", "deep", "login.json"), plantedLogin)
				linkTo(t, filepath.Join(r.home, "dots", "deep", "login.json"), filepath.Join(r.home, loginAgents()[name].file))

				got := readStep(t, r, name, open, "dots/deep/login.json", loginAgents()[name].file)

				assert.NotContains(t, got.Stderr, plantedLogin)
				assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
				assert.Contains(t, got.Note, "overlaps the credential path")
			})
		}
	}
}

func TestAgentRun_AStepWithALinkedLoginReadsItsOpenFolderAndNotTheLogin(t *testing.T) {
	t.Parallel()

	if _, err := gitreads.ChooseEnforcer(""); err != nil {
		t.Skip("no enforcer runs on this machine: " + err.Error())
	}

	for name := range confinedAgents() {
		// A confined run copies the login file, and a loop has no text to copy. So the link has a name that no run copies.
		other := loginAgents()[name].file + ".other"

		for row, target := range map[string]string{"linked": "dots/login.json", "no_target": "dots/gone.json", "loop": other} {
			t.Run(name+"/"+row, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				put(t, filepath.Join(r.home, "dots", "login.json"), plantedLogin)
				put(t, filepath.Join(r.home, "open", "notes.txt"), "open-text")
				linkTo(t, filepath.Join(r.home, target), filepath.Join(r.home, other))

				got := readStep(t, r, name, "open", "open/notes.txt", "dots/login.json", other)

				require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, got.Note)
				assert.Contains(t, got.Stderr, "read:open-text\nread:\nread:\n")
				assert.NotContains(t, got.Stderr, plantedLogin)
			})
		}
	}
}
