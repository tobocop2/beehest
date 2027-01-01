package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/exectest"
)

// secretToken is the token of every credential file of these tests. No command prints it.
const secretToken = "tok-secret-2262"

const (
	checkedWriter  = `credentials = {"writer": credential(file = "~/.config/beehest/credentials/w.token")}`
	checkedTracker = `credentials = {"tracker": credential(file = "~/.config/beehest/credentials/w.token")}`
	checkedLocked  = `credentials = {"writer": credential(file = "~/.config/beehest/credentials/w.token", ci_locked = True)}`
	checkedKeys    = `base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "off"`
	checkedGitHub  = `project(repo = "o/r", forge = "github", ` + checkedKeys + `, `
	checkedForgejo = `project(repo = "o/r", forge = "forgejo", forgejo = forgejo(url = "https://git.example"), ` + checkedKeys + `, `
	checkedOnHost  = `build_host = "box", host = host(provider = "ssh", disk_floor_gb = 20, ssh = ssh(address = "127.0.0.1", user = "jobs", work_root = "/srv/work")), `
	checkedJira    = `project(source = "~/work/repo", tracker = "jira", jira = jira(site = "https://acme.atlassian.net", project = "PROJ", email = "ci@acme.example", closed_transition = "Done"), ` + checkedKeys + `, `
)

// checkFolder is a config folder with one project, and a home folder with the folder of the credential files.
type checkFolder struct {
	config, home, state, folder, token string
}

// newCheckFolder writes the project file and a token file that the engine accepts.
func newCheckFolder(t *testing.T, project string) checkFolder {
	t.Helper()

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	made := checkFolder{config: t.TempDir(), home: home, state: filepath.Join(t.TempDir(), "state")}
	made.folder = filepath.Join(home, ".config", "beehest", "credentials")
	made.token = filepath.Join(made.folder, "w.token")

	putFile(t, made.config, config.RunnersFileName, `runner(name = "c", agent = "claude")`+"\n")
	putFile(t, made.config, "projects/hello.star", project+"\n")
	made.writeToken(t, secretToken+"\n")

	return made
}

func (c checkFolder) writeToken(t *testing.T, text string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(c.folder, 0o700))
	require.NoError(t, exectest.ChmodFolder(c.folder, 0o700))
	require.NoError(t, os.WriteFile(c.token, []byte(text), 0o600))
	require.NoError(t, os.Chmod(c.token, 0o600))
}

// check runs beehest check config on the folder and returns its exit code and all that it printed.
func (c checkFolder) check(t *testing.T) (int, string) {
	t.Helper()

	env := map[string]string{"HOME": c.home, "BEEHEST_STATE_DIR": c.state}

	var out, errOut bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "config", "--config", c.config}, buildInfo(env, "dev", flowFactory()), env, &out, &errOut)
	printed := out.String() + errOut.String()

	assert.NotContains(t, printed, secretToken)

	return code, printed
}

func TestCheckConfig_AcceptsAProjectWhoseCredentialFilesTheEngineAccepts(t *testing.T) {
	t.Parallel()

	for name, project := range map[string]string{
		"the github forge":                  checkedGitHub + checkedWriter + `)`,
		"the forgejo forge":                 checkedForgejo + checkedWriter + `)`,
		"the github tracker":                `project(repo = "o/r", tracker = "github", ` + checkedKeys + `, ` + checkedLocked + `)`,
		"no forge":                          `project(source = "https://git.example/o/r", ` + checkedKeys + `, ` + checkedLocked + `)`,
		"the jira tracker":                  checkedJira + checkedTracker + `)`,
		"an https source":                   checkedGitHub + `source = "https://github.com/o/r", ` + checkedWriter + `)`,
		"an ssh source with no credentials": checkedGitHub + `source = "git@github.com:o/r.git")`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := newCheckFolder(t, project)

			code, printed := folder.check(t)

			assert.Zero(t, code, printed)
			assert.Empty(t, printed)
			assert.NoDirExists(t, folder.state, "the check makes no folder for a writer")
		})
	}

	t.Run("a build host that shares its connections", func(t *testing.T) {
		t.Parallel()

		folder := newCheckFolder(t, checkedGitHub+checkedOnHost+checkedWriter+`)`)
		folder.state, _ = shortState(t)

		code, printed := folder.check(t)

		assert.Zero(t, code, printed)
		assert.Empty(t, printed)

		shared := filepath.Join(folder.state, "ssh-control")
		assert.DirExists(t, shared, "the check reads the state folder that the environment names")
		require.NoError(t, exectest.ChmodFolder(shared, 0o755))

		code, printed = folder.check(t)

		assert.Equal(t, 2, code, printed)
		assert.Contains(t, printed, "the folder "+shared+" for the shared ssh connections has mode 0755, and beehest needs 0700 (run: chmod 700 "+shared+")")
	})
}

func TestCheckConfig_RefusesACredentialFileUntilItsAdviceIsFollowed(t *testing.T) {
	t.Parallel()

	for role, project := range map[string]string{
		"writer":  checkedGitHub + checkedWriter + `)`,
		"tracker": checkedJira + checkedTracker + `)`,
	} {
		for name, c := range map[string]struct {
			spoil  func(t *testing.T, folder checkFolder)
			want   []string
			follow func(t *testing.T, folder checkFolder)
		}{
			"a missing file": {
				spoil: func(t *testing.T, folder checkFolder) {
					t.Helper()
					require.NoError(t, os.Remove(folder.token))
				},
				want:   []string{"w.token: file does not exist. Write the token to a file in ", " that the credential names, then run chmod 700 on its folder and chmod 600 on the file"},
				follow: func(t *testing.T, folder checkFolder) { t.Helper(); folder.writeToken(t, secretToken) },
			},
			"a missing file outside the credential folder": {
				spoil: func(t *testing.T, folder checkFolder) {
					t.Helper()
					putFile(t, folder.config, "projects/hello.star", strings.Replace(project, ".config/beehest/credentials/", "", 1)+"\n")
				},
				want: []string{"w.token: file does not exist. Write the token to a file in ", " that the credential names"},
				follow: func(t *testing.T, folder checkFolder) {
					t.Helper()
					putFile(t, folder.config, "projects/hello.star", project+"\n")
				},
			},
			"a file that others can read": {
				spoil: func(t *testing.T, folder checkFolder) {
					t.Helper()
					require.NoError(t, os.Chmod(folder.token, 0o644)) //nolint:gosec // the test makes a loose file, which the check refuses
				},
				want: []string{"has mode 644, want 600. Run chmod 600 on it"},
				follow: func(t *testing.T, folder checkFolder) {
					t.Helper()
					require.NoError(t, os.Chmod(folder.token, 0o600))
				},
			},
			"a folder that others can read": {
				spoil: func(t *testing.T, folder checkFolder) {
					t.Helper()
					require.NoError(t, exectest.ChmodFolder(folder.folder, 0o755))
				},
				want: []string{"has mode 755, want 700. Run chmod 700 on it"},
				follow: func(t *testing.T, folder checkFolder) {
					t.Helper()
					require.NoError(t, exectest.ChmodFolder(folder.folder, 0o700))
				},
			},
			"an empty file": {
				spoil:  func(t *testing.T, folder checkFolder) { t.Helper(); folder.writeToken(t, " \n") },
				want:   []string{"w.token: the credential gave an empty token. Write only the token in the file, on one line"},
				follow: func(t *testing.T, folder checkFolder) { t.Helper(); folder.writeToken(t, secretToken) },
			},
			"two lines": {
				spoil:  func(t *testing.T, folder checkFolder) { t.Helper(); folder.writeToken(t, secretToken+"\nnote\n") },
				want:   []string{"w.token: the credential gave a token of more than one line. Write only the token in the file, on one line"},
				follow: func(t *testing.T, folder checkFolder) { t.Helper(); folder.writeToken(t, secretToken) },
			},
		} {
			t.Run(role+", "+name, func(t *testing.T) {
				t.Parallel()

				folder := newCheckFolder(t, project)
				c.spoil(t, folder)

				code, printed := folder.check(t)

				assert.Equal(t, 2, code, printed)
				assert.Contains(t, printed, "project hello: the "+role+" credential: ")

				for _, want := range c.want {
					assert.Contains(t, printed, want)
				}

				c.follow(t, folder)

				code, printed = folder.check(t)

				assert.Zero(t, code, printed)
			})
		}
	}
}

func TestCheckConfig_RunsNoCredentialCommand(t *testing.T) {
	t.Parallel()

	ran := filepath.Join(t.TempDir(), "ran")
	folder := newCheckFolder(t, checkedGitHub+`credentials = {"writer": credential(command = ["touch", "`+ran+`"])})`)

	code, printed := folder.check(t)

	assert.Zero(t, code, printed)
	assert.NoFileExists(t, ran)
}

func TestCheckConfig_RefusesASourceThatAWriterTokenCannotServe(t *testing.T) {
	t.Parallel()

	folder := newCheckFolder(t, checkedGitHub+`source = "git@github.com:o/r.git", `+checkedWriter+`)`)

	code, printed := folder.check(t)

	assert.Equal(t, 2, code, printed)
	assert.Contains(t, printed, "project hello: ")
	assert.Contains(t, printed, "https")
}

func TestCheckConfig_RefusesAWriterWithNoForgeUntilCILockedIsStated(t *testing.T) {
	t.Parallel()

	for name, start := range map[string]string{
		"the beads tracker":  `project(source = "https://git.example/o/r", ` + checkedKeys + `, `,
		"the github tracker": `project(repo = "o/r", tracker = "github", ` + checkedKeys + `, `,
		"a writer command":   `project(source = "https://git.example/o/r", ` + checkedKeys + `, `,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			unlocked, locked := checkedWriter, checkedLocked
			if name == "a writer command" {
				unlocked = `credentials = {"writer": credential(command = ["false"])}`
				locked = `credentials = {"writer": credential(command = ["false"], ci_locked = True)}`
			}

			folder := newCheckFolder(t, start+unlocked+`)`)

			code, printed := folder.check(t)

			assert.Equal(t, 2, code, printed)
			assert.Contains(t, printed, "project hello: "+credential.ErrCIUnstated.Error())
			assert.Contains(t, printed, "set ci_locked = True in its credential(...) block")

			putFile(t, folder.config, "projects/hello.star", start+locked+")\n")

			code, printed = folder.check(t)

			assert.Zero(t, code, printed)
		})
	}
}

func TestCheckConfig_RefusesAForgejoProjectWithNoWriter(t *testing.T) {
	t.Parallel()

	folder := newCheckFolder(t, checkedForgejo+`)`)

	code, printed := folder.check(t)

	assert.Equal(t, 2, code, printed)
	assert.Contains(t, printed, "the forgejo forge needs a writer credential")
}
