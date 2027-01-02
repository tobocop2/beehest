package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// ownerFiles are the git files of a home folder that the test makes, by their names below it. link names the file that ~/.gitconfig points to.
type ownerFiles struct {
	files map[string]string
	link  string
	// named is true when a config file of the home folder names the owner.
	named bool
}

const ownerConfig = "[user]\n\tname = Owner\n\temail = owner@example.test\n"

// gateGit is what a gate asks of git in its checkout: the state and the history, a build with a version stamp, and a setting of its own.
const gateGit = `set -e
export GOCACHE="$CACHE" GOPATH="$TMPDIR/gopath" GOFLAGS=-mod=readonly GOTOOLCHAIN=local GOPROXY=off CGO_ENABLED=0
git status --porcelain
git log -1 --format='head %s'
go build -o "$TMPDIR/app" .
go version -m "$TMPDIR/app" | grep vcs.revision=
git config --global init.defaultBranch trunk
git init -q "$TMPDIR/made"
git -C "$TMPDIR/made" symbolic-ref --short HEAD
`

// gateCommits makes a commit in the repository of a test, first with the identity of the engine and then with the one that the repository sets.
const gateCommits = `git -C "$TMPDIR/made" commit -q --allow-empty -m one
git -C "$TMPDIR/made" log -1 --format='first %an <%ae>'
git -C "$TMPDIR/made" config user.name Repository
git -C "$TMPDIR/made" commit -q --allow-empty -m two
git -C "$TMPDIR/made" log -1 --format='second %an'
`

// TestGateSandbox_GitWorksInTheRealSandboxWhateverConfigFileTheOwnerHas runs git and a build with a version stamp in each kind of run of the sandbox, under the
// enforcer of this machine, with a home folder that the test makes and that the plan closes.
func TestGateSandbox_GitWorksInTheRealSandboxWhateverConfigFileTheOwnerHas(t *testing.T) {
	if _, err := gitreads.ChooseEnforcer(""); err != nil {
		t.Skipf("git is not run under the real enforcer, because this machine has none: %v", err)
	}

	root, err := exec.CommandContext(t.Context(), "go", "env", "GOROOT").Output()
	require.NoError(t, err)

	cache := evaluated(t, t.TempDir())

	// The git of the system, because a git that a person put on PATH can be in a folder that the plan closes.
	t.Setenv("PATH", filepath.Join(strings.TrimSpace(string(root)), "bin")+":/usr/bin:/bin:/usr/sbin:/sbin")

	owners := map[string]ownerFiles{
		"no config file":       {},
		"a config file":        {named: true, files: map[string]string{".gitconfig": ownerConfig, ".config/git/ignore": "*.tmp\n"}},
		"a link to a file":     {named: true, files: map[string]string{"dotfiles/gitconfig": ownerConfig, ".config/git/ignore": "*.tmp\n"}, link: "dotfiles/gitconfig"},
		"the config of XDG":    {named: true, files: map[string]string{".config/git/config": ownerConfig, ".config/git/attributes": "* text\n"}},
		"an ignore file alone": {files: map[string]string{".config/git/ignore": "*.tmp\n"}},
	}

	for name, owner := range owners { //nolint:paralleltest // each case sets HOME
		t.Run(name, func(t *testing.T) {
			repo := repoWithCommit(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/app\n\ngo 1.22\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600))
			runGit(t, repo, "add", "go.mod", "main.go")
			runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "app")

			makeHome(t, owner)

			box := realBox(t, repo, cache)
			found := box.Projects["p"]
			found.SandboxRead = []string{strings.TrimSpace(string(root))}
			box.Projects["p"] = found

			script := gateGit
			if owner.named {
				script += gateCommits
			}

			env := "export CACHE='" + cache + "'\n"
			command := []string{"sh", "-c", env + script}
			job := []string{"sh", "-c", env + "git clone -q '" + repo + "' head\ncd head\n" + script}

			// The folders of a job are in a folder that no other user may write.
			jobs := filepath.Join(t.TempDir(), "jobs")
			require.NoError(t, os.Mkdir(jobs, 0o700))

			folder, err := box.Folders.Make(jobs)
			require.NoError(t, err)

			runs := map[string]func() (string, int){
				"a gate command": func() (string, int) { return box.RunGate(t.Context(), "p", repo, command, nil, 5*time.Minute) },
				"a command call": func() (string, int) {
					return box.Asked("p", &model.Sandbox{}).Run(t.Context(), "p", repo, []string{"sh", "-c", env + script}, nil, 5*time.Minute)
				},
				"a gate program job": func() (string, int) { return box.RunJob(t.Context(), "p", repo, folder, job, nil, 5*time.Minute) },
			}

			for kind, run := range runs {
				out, code := run()
				require.Zero(t, code, "%s: %s", kind, out)
				assert.Contains(t, out, "head app", kind)
				assert.Contains(t, out, "vcs.revision="+gitHead(t, repo, "HEAD"), kind)
				assert.Contains(t, out, "\ntrunk\n", kind)
				assert.NotContains(t, out, "warning:", kind)

				if owner.named {
					assert.Contains(t, out, "first Owner <owner@example.test>", kind)
					assert.Contains(t, out, "second Repository", "%s: the setting of a repository wins over the identity of the engine", kind)
				}
			}
		})
	}
}

// makeHome makes a home folder with the files of owner and gives it to this process in place of the home folder of the machine. The plan of a sandbox closes it.
func makeHome(t *testing.T, owner ownerFiles) {
	t.Helper()

	home := evaluated(t, t.TempDir())

	for name, content := range owner.files {
		path := filepath.Join(home, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	if owner.link != "" {
		require.NoError(t, os.Symlink(filepath.Join(home, owner.link), filepath.Join(home, ".gitconfig")))
	}

	t.Setenv("HOME", home)

	for _, name := range []string{"XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}
