package hostsetup_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

const (
	rootDone    = "HOST-SETUP-ROOT-DONE"
	jobUser     = "beehest-jobs"
	jobUserLog  = "useradd --create-home --home-dir /home/beehest-jobs --shell /bin/sh beehest-jobs\n"
	unsafeClone = "can be written by a user other than root and the admin"
)

// jobUID is the user id that the fake id, chown and useradd give the job user. The fakes in testdata/fakes hold the same number.
// It must differ from the user id of the test: a GitHub runner is user 1001, and a job user with that id owns the folders of the test.
const jobUID = "59001"

// rootGroups are the groups that give root, by the group name that a Debian or Ubuntu host uses.
var rootGroups = []string{"root", "sudo", "admin", "wheel", "google-sudoers", "docker", "lxd", "disk", "shadow", "staff"}

// jobKeyFile is where the root stage puts the key of the controller for the job user.
func (h *fakeHost) jobKeyFile() string {
	return filepath.Join(h.sysroot, "home", jobUser, ".ssh/authorized_keys")
}

func TestHostSetupRoot_MakesTheJobUserWithNoSudoAndNoExtraGroup(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	log := h.read(h.log)
	assert.Contains(t, log, "\nsudo "+jobUserLog, "useradd makes the user: the guest agent puts only the users it makes into google-sudoers")
	assert.NotRegexp(t, `\nsudo useradd [^\n]*( -G| --groups| -g | --gid| -o | -u )`, log, "the job user gets no extra group, no shared gid and no chosen uid")
	assert.NotContains(t, log, "sudoers", "the job user gets no sudoers entry")
	assert.Equal(t, rootDone, lastLine(out))
}

func TestHostSetupRoot_PutsTheControllerKeyInTheAuthorizedKeysOfTheJobUser(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	assert.Equal(t, controllerKey, h.read(h.jobKeyFile()))

	log := h.read(h.log)
	assert.NotContains(t, log, "ssh-keys", "the key goes to the authorized_keys file only, never to the instance metadata, where the guest agent would read it and add the user to google-sudoers")
}

func TestHostSetupRoot_InstallsTheToolsTheGuardAndLingerBeforeItReportsDone(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	log := h.read(h.log)
	assert.Regexp(t, `\napt-get install [^\n]* nftables\n`, log, "the nft command that the unit runs comes from the nftables package")
	assert.Contains(t, log, "\nsudo loginctl enable-linger "+jobUser+"\n", "the job user keeps a user manager of its own")
	assert.Contains(t, log, "\nsudo systemctl restart metadata-guard.service\n")
	assert.Contains(t, out, "metadata root=200\n", "root keeps the token: the idle watchdog runs as root")
	assert.NotContains(t, log, "\nmake ", "the root stage runs no code of the clone")
	assert.NotContains(t, log, "systemd-run", "the root stage starts no job")
}

func TestHostSetupRoot_InstallsTheThreeToolsTheSandboxSmokeNeeds(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	log := h.read(h.log)
	for _, pkg := range []string{"jq", "socat", "bubblewrap"} {
		assert.Regexp(t, `\napt-get install [^\n]* `+pkg+`( [^\n]*)?\n`, log, "the sandbox smoke needs %s, and the root stage installs it with the other apt packages", pkg)
	}
}

// adminGroupWrites makes a folder of the clone writable by its group, and runs the root stage as the admin builder whose primary group
// that is. It returns the gid. The case sets what the fake getent prints.
func (h *fakeHost) adminGroupWrites(t *testing.T) string {
	t.Helper()

	folder := filepath.Join(h.clone, "scripts")
	require.NoError(t, exectest.ChmodFolder(folder, 0o775))

	info, err := os.Stat(folder)
	require.NoError(t, err)

	stat, ok := info.Sys().(*syscall.Stat_t)
	require.True(t, ok, "the test needs the group of a folder")

	gid := strconv.FormatUint(uint64(stat.Gid), 10)
	h.env = append(h.env, "SUDO_GID="+gid, "SUDO_USER=builder")

	return gid
}

// linkToSafeFolder replaces /usr/local/<name> with a link to a new folder that only the test user can write.
func (h *fakeHost) linkToSafeFolder(t *testing.T, name string) {
	t.Helper()

	link := filepath.Join(h.sysroot, "usr/local", name)
	target := filepath.Join(h.sysroot, "srv", name)
	require.NoError(t, h.root.MkdirAll(h.rel(target), 0o750))
	require.NoError(t, h.root.RemoveAll(h.rel(link)))
	require.NoError(t, h.root.Symlink(target, h.rel(link)))
}

// adminPasswd is the passwd line of the admin builder, whose primary group is gid.
func adminPasswd(gid string) string {
	return "builder:x:" + strconv.Itoa(os.Getuid()) + ":" + gid + "::/home/builder:/bin/sh"
}

func TestHostSetupRoot_JudgesNoFolderAboveTheSystemRoot(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	require.NoError(t, exectest.ChmodFolder(h.base, 0o777))

	out, err := h.rootSetup()
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out), "on a host the walk stops at /, so in a test it stops at the folder that stands for /")
}

func TestHostSetupRoot_AcceptsAStickyFolderAboveTheClone(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	require.NoError(t, exectest.ChmodFolder(filepath.Dir(h.clone), 0o777|os.ModeSticky))

	out, err := h.rootSetup()
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out), "in a sticky folder such as /tmp a user cannot rename the folders of others, so the clone stays safe")
}

func TestHostSetupRoot_AcceptsAFolderThatOnlyTheGroupOfTheAdminCanWrite(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	gid := h.adminGroupWrites(t)
	h.env = append(h.env, "FAKE_GETENT_GROUP=builder:x:"+gid+":builder", "FAKE_GETENT_PASSWD=root:x:0:0::/root:/bin/sh\n"+adminPasswd(gid))

	out, err := h.rootSetup()
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out), "a umask of 002 makes the clone of the admin writable by the private group of the admin, which holds no other user")
}

func TestHostSetupRoot_WritesTheKeyAsTheJobUser(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	copied := filepath.Join(h.sysroot, "etc/beehest/job-key.pub")
	log := h.read(h.log)
	assert.Contains(t, log, "\nsudo install -D -m 0644 "+h.jobKey+" "+copied+"\n", "root copies the key to a root folder")
	assert.Contains(t, log, "\nsudo -u beehest-jobs install -d -m 0700 "+filepath.Dir(h.jobKeyFile())+"\n")
	assert.Contains(t, log, "\nsudo -u beehest-jobs install -m 0600 "+copied+" "+h.jobKeyFile()+"\n")
	assert.NotContains(t, log, "-o beehest-jobs", "root writes nothing in the home of the job user, so a link there does not lead root")
	assert.Equal(t, controllerKey, h.read(h.jobKeyFile()))
}

func TestHostSetupRoot_RefusesBeforeAnyChange(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		env     string
		message string
		prepare func(t *testing.T, h *fakeHost)
		args    []string
	}{
		{name: "a_user_that_is_not_root", env: "FAKE_UID=1000", message: "run the root stage as root"},
		{name: "an_arm_machine", env: "FAKE_ARCH=aarch64", message: "linux amd64 only"},
		{name: "a_clone_without_a_makefile", message: "holds no go.mod and Makefile", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, h.root.Remove(h.rel(filepath.Join(h.clone, "Makefile"))))
		}},
		{name: "a_file_of_the_clone_that_the_group_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, h.root.Chmod(h.rel(filepath.Join(h.clone, "Makefile")), 0o664))
		}},
		{name: "a_file_of_the_clone_that_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, h.root.Chmod(h.rel(filepath.Join(h.clone, "scripts/host-tools.sh")), 0o646))
		}},
		{name: "a_folder_of_the_clone_that_the_group_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(filepath.Join(h.clone, "scripts"), 0o770))
		}},
		{name: "a_folder_of_the_admin_group_that_has_another_member", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			gid := h.adminGroupWrites(t)
			h.env = append(h.env, "FAKE_GETENT_GROUP=builder:x:"+gid+":builder,alice", "FAKE_GETENT_PASSWD="+adminPasswd(gid))
		}},
		{name: "a_folder_of_the_admin_group_that_is_the_primary_group_of_another_user", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			gid := h.adminGroupWrites(t)
			h.env = append(h.env, "FAKE_GETENT_GROUP=builder:x:"+gid+":", "FAKE_GETENT_PASSWD="+adminPasswd(gid)+"\nalice:x:4321:"+gid+"::/home/alice:/bin/sh")
		}},
		{name: "a_folder_of_the_admin_group_that_getent_does_not_know", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			gid := h.adminGroupWrites(t)
			h.env = append(h.env, "FAKE_GETENT_PASSWD="+adminPasswd(gid))
		}},
		{name: "a_folder_of_the_admin_group_whose_users_getent_cannot_list", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			gid := h.adminGroupWrites(t)
			h.env = append(h.env, "FAKE_GETENT_GROUP=builder:x:"+gid+":")
		}},
		{name: "a_go_folder_that_the_group_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(filepath.Join(h.sysroot, "usr/local/go"), 0o775))
		}},
		{name: "a_local_bin_folder_that_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(filepath.Join(h.sysroot, "usr/local/bin"), 0o777))
		}},
		{name: "a_file_of_another_owner", env: "SUDO_UID=" + strconv.Itoa(os.Getuid()+1), message: unsafeClone, prepare: func(t *testing.T, _ *fakeHost) {
			t.Helper()
			if os.Getuid() == 0 {
				t.Skip("the files of the test are root files when the test runs as root")
			}
		}},
		{name: "no_job_key", message: "--job-key is required", args: []string{"--stage", "root", "--watchdog", watchdogUnit}},
		{name: "a_job_key_file_that_is_missing", message: "the job key file <base>/none does not exist", args: []string{"--stage", "root", "--watchdog", watchdogUnit, "--job-key", "<base>/none"}},
		{name: "a_private_key", message: "holds a private key", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			h.write(h.jobKey, "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n")
		}},
		{name: "a_parent_folder_that_the_group_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(filepath.Dir(h.clone), 0o775))
		}},
		{name: "a_parent_folder_of_another_owner", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			parent := filepath.Dir(h.clone)
			require.NoError(t, exectest.ChmodFolder(parent, 0o755))
			h.owns(strconv.Itoa(os.Getuid()+1), parent)
		}},
		{name: "a_parent_folder_whose_owner_stat_cannot_read", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			h.owns("-", filepath.Dir(h.clone))
		}},
		{name: "a_go_link_to_a_missing_folder_in_a_folder_of_another_owner", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			goRoot := filepath.Join(h.sysroot, "usr/local/go")
			srv := filepath.Join(h.sysroot, "srv")
			require.NoError(t, h.root.MkdirAll(h.rel(srv), 0o755))
			h.owns(strconv.Itoa(os.Getuid()+1), srv)
			require.NoError(t, h.root.RemoveAll(h.rel(goRoot)))
			require.NoError(t, h.root.Symlink(filepath.Join(srv, "go"), h.rel(goRoot)))
		}},
		{name: "go_and_bin_links_in_a_local_folder_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			// Both targets are safe. The folder that holds the two links lets every user replace them.
			h.linkToSafeFolder(t, "go")
			h.linkToSafeFolder(t, "bin")
			require.NoError(t, exectest.ChmodFolder(filepath.Join(h.sysroot, "usr/local"), 0o777))
		}},
		{name: "a_go_link_to_a_link_in_a_folder_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			// /usr/local/go -> srv/go -> a safe folder; only srv, the folder of the second link, lets every user replace it.
			goRoot := filepath.Join(h.sysroot, "usr/local/go")
			srv := filepath.Join(h.sysroot, "srv")
			safe := filepath.Join(h.sysroot, "opt/go")
			require.NoError(t, h.root.MkdirAll(h.rel(safe), 0o750))
			require.NoError(t, h.root.MkdirAll(h.rel(srv), 0o750))
			require.NoError(t, h.root.Symlink(safe, h.rel(filepath.Join(srv, "go"))))
			require.NoError(t, exectest.ChmodFolder(srv, 0o777))
			require.NoError(t, h.root.RemoveAll(h.rel(goRoot)))
			require.NoError(t, h.root.Symlink(filepath.Join(srv, "go"), h.rel(goRoot)))
		}},
		{name: "a_local_folder_that_is_a_link_in_a_folder_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			// /usr/local -> opt/local holds plain go and bin folders; only /usr, the folder of the link, lets every user replace it.
			local := filepath.Join(h.sysroot, "usr/local")
			moved := filepath.Join(h.sysroot, "opt/local")
			require.NoError(t, h.root.MkdirAll(h.rel(filepath.Dir(moved)), 0o750))
			require.NoError(t, h.root.Rename(h.rel(local), h.rel(moved)))
			require.NoError(t, h.root.Symlink(moved, h.rel(local)))
			require.NoError(t, exectest.ChmodFolder(filepath.Join(h.sysroot, "usr"), 0o777))
		}},
		{name: "a_go_link_in_a_loop_of_links", message: "a loop of links", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			goRoot := filepath.Join(h.sysroot, "usr/local/go")
			loop := filepath.Join(h.sysroot, "srv/loop")
			require.NoError(t, h.root.MkdirAll(h.rel(filepath.Dir(loop)), 0o750))
			require.NoError(t, h.root.Symlink(goRoot, h.rel(loop)))
			require.NoError(t, h.root.RemoveAll(h.rel(goRoot)))
			require.NoError(t, h.root.Symlink(loop, h.rel(goRoot)))
		}},
		{name: "a_clone_link_in_a_folder_every_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			via := filepath.Join(h.sysroot, "via")
			require.NoError(t, h.root.MkdirAll(h.rel(via), 0o750))
			require.NoError(t, h.root.Symlink(h.clone, h.rel(filepath.Join(via, "clone"))))
			require.NoError(t, exectest.ChmodFolder(via, 0o777))
			h.clone = filepath.Join(via, "clone")
		}},
		{name: "a_clone_reached_through_a_link", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			// The link sits right below the folder that stands for /, and only the folder above the target lets other users write.
			require.NoError(t, h.root.Symlink(h.clone, h.rel(filepath.Join(h.sysroot, "clone"))))
			require.NoError(t, exectest.ChmodFolder(filepath.Dir(h.clone), 0o777))
			h.clone = filepath.Join(h.sysroot, "clone")
		}},
		{name: "a_go_folder_that_links_to_a_folder_the_job_user_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			goRoot := filepath.Join(h.sysroot, "usr/local/go")
			target := filepath.Join(h.sysroot, "srv/go")
			require.NoError(t, h.root.MkdirAll(h.rel(target), 0o750))
			require.NoError(t, exectest.ChmodFolder(target, 0o777))
			require.NoError(t, h.root.RemoveAll(h.rel(goRoot)))
			require.NoError(t, h.root.Symlink(target, h.rel(goRoot)))
		}},
		{name: "a_system_root_that_the_group_can_write", message: unsafeClone, prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(h.sysroot, 0o775))
		}},
		{name: "two_keys", message: "more than one line", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			h.write(h.jobKey, controllerKey+controllerKey)
		}},
		{name: "a_line_that_is_not_a_key", message: "starts with neither", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			h.write(h.jobKey, "command=\"x\" "+controllerKey)
		}},
		{name: "an_empty_key_file", message: "holds no public key", prepare: func(t *testing.T, h *fakeHost) {
			t.Helper()
			h.write(h.jobKey, "")
		}},
		{name: "no_watchdog", message: "--watchdog is required", args: []string{"--stage", "root", "--job-key", "<key>"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			if tc.prepare != nil {
				tc.prepare(t, h)
			}

			var out string
			var err error

			if tc.args != nil {
				args := make([]string, 0, len(tc.args))
				for _, arg := range tc.args {
					args = append(args, strings.ReplaceAll(strings.ReplaceAll(arg, "<base>", h.base), "<key>", h.jobKey))
				}

				out, err = h.sh([]string{"FAKE_UID=0", "SUDO_UID=" + strconv.Itoa(os.Getuid())}, filepath.Join(h.clone, "scripts/host-setup.sh"), args...)
			} else {
				out, err = h.rootSetup(tc.env)
			}

			require.Error(t, err)
			assert.Contains(t, out, strings.ReplaceAll(tc.message, "<base>", h.base))
			assert.NotContains(t, out, rootDone)
			assert.NotContains(t, h.read(h.log), "apt-get", "the refusal comes before any change")
			assert.NotContains(t, h.read(h.log), "useradd", "the refusal comes before any change")
		})
	}
}

func TestHostSetupRoot_RefusesAJobUserThatHasARootGroup(t *testing.T) {
	t.Parallel()

	for _, group := range rootGroups {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.rootSetup("FAKE_JOB_GROUPS=beehest-jobs " + group)

			require.Error(t, err)
			assert.Contains(t, out, "the job user "+jobUser+" is in the group "+group+", which gives root. Remove it: sudo gpasswd -d "+jobUser+" "+group)
			assert.NotContains(t, out, rootDone)
		})
	}
}

func TestHostSetupRoot_ASecondRunChangesNothing(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	h.write(h.log, "")
	out, err = h.rootSetup()
	require.NoError(t, err, out)

	log := h.read(h.log)
	for _, change := range []string{"useradd", "install -d", "install -m", "enable-linger", "restart metadata-guard"} {
		assert.NotContains(t, log, change, "a second run does not repeat: "+change)
	}

	assert.Equal(t, rootDone, lastLine(out))
}

func TestHostSetupRoot_ReplacesAKeyThatDiffers(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()
	require.NoError(t, err, out)

	h.write(h.jobKeyFile(), "ssh-ed25519 AAAAstale old@host\n")
	out, err = h.rootSetup()
	require.NoError(t, err, out)

	assert.Equal(t, controllerKey, h.read(h.jobKeyFile()), "the key of the controller is the only key of the job user")
}

func TestHostSetupRoot_FailsWhenRootDoesNotGetTheTokenFromTheMetadataServer(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"000", "403", "404"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.rootSetup("FAKE_METADATA_ROOT_CODE=" + code)

			require.Error(t, err)
			assert.Contains(t, out, "root got HTTP "+code+" from "+metadataURL4+", not 200")
			assert.NotContains(t, out, rootDone)
		})
	}
}

func TestHostSetupRoot_FailsWhenTheMetadataGuardIsNotInPlace(t *testing.T) {
	t.Parallel()

	cases := []struct{ env, message string }{
		{env: "FAKE_GUARD_NO_START=1", message: "metadata-guard.service is not active"},
		{env: "FAKE_GUARD_NO_ENABLE=1", message: "is not enabled, so a reboot would drop the rules"},
		{env: "FAKE_NFT_EMPTY=1", message: "the metadata guard rules are not loaded"},
	}

	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.rootSetup(tc.env)

			require.Error(t, err)
			assert.Contains(t, out, tc.message)
			assert.NotContains(t, out, rootDone)
		})
	}
}

func TestHostSetupJob_UsesNoSudo(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup()
	require.NoError(t, err, out)

	assert.Empty(t, rootActions(h.read(h.log)), "a step that runs candidate code holds no root")
	assert.NotContains(t, h.read(h.log), "apt-get", "the root stage installs the packages")
	assert.NotContains(t, h.read(h.log), "sudo curl", "root is not the job stage's probe")
}

func TestHostSetupJob_FailsWithoutTheGoOfTheRootStage(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	require.NoError(t, h.root.Remove(h.rel(filepath.Join(h.sysroot, "usr/local/go/bin/go"))))

	out, err := h.setup()

	require.Error(t, err)
	assert.Contains(t, out, "there is no Go in "+filepath.Join(h.sysroot, "usr/local/go")+". Run the root stage")
	assert.NotContains(t, out, done)
}

func TestHostSetupJob_FailsWhenTheRootStageDidNotTurnLingerOn(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	require.NoError(t, h.root.Remove(h.rel(filepath.Join(h.state, "linger-builder"))))

	out, err := h.setup()

	require.Error(t, err)
	assert.Contains(t, out, "linger is off for builder. Run the root stage first")
	assert.Empty(t, rootActions(h.read(h.log)), "the job stage does not turn linger on: it has no sudo")
}

func TestHostSetupJob_RefusesAUserThatCanUseSudo(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup("FAKE_SUDO_RC=0")

	require.Error(t, err)
	assert.Contains(t, out, "the user "+"builder"+" can run sudo without a password, so a step of a gate can become root and take the token. Run the job stage as the job user "+jobUser)
	assert.NotContains(t, out, done)
	assert.NotContains(t, h.read(h.log), "make ", "the refusal comes before the code of the clone runs")
}

func TestHostSetupJob_RefusesRoot(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup("FAKE_UID=0", "FAKE_SUDO_RC=0")

	require.Error(t, err)
	assert.Contains(t, out, "run the job stage as the job user "+jobUser+", not as root")
	assert.NotContains(t, out, done)
	assert.NotContains(t, h.read(h.log), "sudo ", "the refusal comes before any other check")
	assert.NotContains(t, h.read(h.log), "make ", "the refusal comes before the code of the clone runs")
}

func TestHostSetupJob_RefusesAUserThatCanUseSudoForSomeCommandsOnly(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup("FAKE_SUDO_PARTIAL=1")

	require.Error(t, err)
	assert.Contains(t, out, "the user builder can run sudo without a password")
	assert.NotContains(t, out, done)
	assert.NotContains(t, h.read(h.log), "make ", "the refusal comes before the code of the clone runs")
}

func TestHostSetupJob_ChecksAgainAtTheEndThatTheUserHasNoSudo(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup("FAKE_GRANT_SUDO=1")

	require.Error(t, err)
	assert.Contains(t, out, "the user builder can run sudo without a password")
	assert.Contains(t, h.read(h.log), "make setup", "the first check passed: the grant came during the run")
	assert.NotContains(t, out, done)
	assert.NoFileExists(t, filepath.Join(h.workRoot, ".beehest/host-setup.record"), "a record that says sudo=none is never written for a user that has sudo")
}

func TestHostSetupJob_RefusesAUserInARootGroup(t *testing.T) {
	t.Parallel()

	for _, group := range rootGroups {
		t.Run(group, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.setup("FAKE_GROUPS=builder " + group)

			require.Error(t, err)
			assert.Contains(t, out, "the user builder is in the group "+group+", which gives root")
			assert.NotContains(t, out, done)
			assert.NotContains(t, h.read(h.log), "make ", "the refusal comes before the code of the clone runs")
		})
	}
}

func TestHostSetupJob_FailsWhenTheJobUserGetsAnAnswerOnAnyMetadataPort(t *testing.T) {
	t.Parallel()

	const (
		tls4 = "https://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token"
		tls6 = "https://[fd20:ce::254]/computeMetadata/v1/instance/service-accounts/default/token"
	)

	cases := []struct{ env, message string }{
		{env: "FAKE_METADATA_USER_CODE=200 FAKE_METADATA_USER_RC=0", message: "the job user got HTTP 200 from " + metadataURL4},
		{env: "FAKE_METADATA_USER6_CODE=403 FAKE_METADATA_USER6_RC=0", message: "the job user got HTTP 403 from " + metadataURL6},
		{env: "FAKE_METADATA_TLS_CODE=200 FAKE_METADATA_TLS_RC=0", message: "the job user got HTTP 200 from " + tls4},
		{env: "FAKE_METADATA_TLS6_CODE=000 FAKE_METADATA_TLS6_RC=35", message: "the check of " + tls6 + " ended with curl exit code 35, which proves nothing"},
		{env: "FAKE_METADATA_USER_RC=6", message: "ended with curl exit code 6, which proves nothing"},
	}

	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.setup(strings.Fields(tc.env)...)

			require.Error(t, err)
			assert.Contains(t, out, tc.message)
			assert.NotContains(t, out, done)
		})
	}
}

func TestHostSetupJob_RecordsTheRefusalAndTheMissingSudo(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.setup("FAKE_METADATA_USER_RC=28")

	require.NoError(t, err, out)
	assert.Contains(t, h.record(), "metadata user=refused sudo=none\n", "a timeout is no answer")
}

func TestHostSetup_RefusesAStageThatIsNotNamed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		args    []string
		message string
	}{
		{name: "no_stage", args: []string{"--watchdog", watchdogUnit}, message: "--stage is required"},
		{name: "an_unknown_stage", args: []string{"--stage", "both"}, message: "the stage both is not root or job"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.sh(nil, filepath.Join(h.clone, "scripts/host-setup.sh"), tc.args...)

			require.Error(t, err)
			assert.Contains(t, out, tc.message)
			assert.Empty(t, strings.TrimSpace(h.read(h.log)), "the refusal comes before any call")
		})
	}
}

func TestHostTools_RefusesAStageThatIsNotNamed(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{nil, {"both"}} {
		h := newFakeHost(t)
		out, err := h.sh(nil, filepath.Join(h.clone, "scripts/host-tools.sh"), args...)

		require.Error(t, err)
		assert.Contains(t, out, "name the stage: sh scripts/host-tools.sh system")
		assert.NotContains(t, h.read(h.log), "apt-get", "the refusal comes before any change")
	}
}

// jobsFolder makes the folder that holds the work roots, inside the folder that stands for /, and returns it with the work root.
func (h *fakeHost) jobsFolder() (parent, workRoot string) {
	h.t.Helper()

	parent = filepath.Join(h.sysroot, "home/jobs")
	require.NoError(h.t, h.root.MkdirAll(h.rel(parent), 0o755))

	return parent, filepath.Join(parent, "dogfood")
}

// userFolder makes the folder /run/user/<uid> in the folder that stands for /.
func (h *fakeHost) userFolder(uid string) {
	h.t.Helper()
	require.NoError(h.t, h.root.MkdirAll(h.rel(filepath.Join(h.sysroot, "run/user", uid)), 0o750))
}

// withoutUserFolder removes the folder /run/user/<uid> of the test user, which exists once linger is on.
func (h *fakeHost) withoutUserFolder() {
	h.t.Helper()
	require.NoError(h.t, h.root.Remove(h.rel(filepath.Join(h.sysroot, "run/user", strconv.Itoa(os.Getuid())))))
}

// rootSetupAt runs the root stage with a work root.
func (h *fakeHost) rootSetupAt(workRoot string, extra ...string) (string, error) {
	h.t.Helper()

	env := append([]string{"FAKE_UID=0", "SUDO_UID=" + strconv.Itoa(os.Getuid())}, extra...)

	return h.sh(env, filepath.Join(h.clone, "scripts/host-setup.sh"),
		"--stage", "root", "--watchdog", watchdogUnit, "--job-key", h.jobKey, "--work-root", workRoot)
}

// logLine returns the line of the log that equals want, or an empty string.
func logLine(log, want string) string {
	for line := range strings.SplitSeq(log, "\n") {
		if line == want {
			return line
		}
	}

	return ""
}

// workRootMkdir returns the sudo mkdir call that makes the work root, or an empty string.
func workRootMkdir(log, workRoot string) string {
	return logLine(log, "sudo mkdir -m 0755 -- "+workRoot)
}

// workRootChown returns the sudo chown call that gives the work root to the job user, or an empty string.
func workRootChown(log, workRoot string) string {
	return logLine(log, "sudo chown -h -- "+jobUser+" "+workRoot)
}

// assertRefusedBeforeAnyChange checks a root stage refusal that comes before the first change.
func assertRefusedBeforeAnyChange(t *testing.T, h *fakeHost, out string, err error, message string) {
	t.Helper()

	require.Error(t, err, out)
	assert.Contains(t, out, message)
	assert.NotContains(t, out, rootDone)
	assert.NotContains(t, h.read(h.log), "apt-get", "the refusal comes before any change")
	assert.NotContains(t, h.read(h.log), "useradd", "the refusal comes before any change")
}

// assertMadeNoWorkRoot checks a root stage refusal that made no work root.
func assertMadeNoWorkRoot(t *testing.T, h *fakeHost, out string, err error, message, workRoot string) {
	t.Helper()

	require.Error(t, err, out)
	assert.Contains(t, out, message)
	assert.NotContains(t, out, rootDone)
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot), "the refusal makes no folder")
	assert.Empty(t, workRootChown(h.read(h.log), workRoot), "the refusal gives no folder away")
}

func TestHostSetupRoot_MakesNoWorkRootWithoutTheArgument(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	out, err := h.rootSetup()

	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.NotContains(t, h.read(h.log), " -o "+jobUser)
}

func TestHostSetupRoot_MakesAMissingWorkRootForTheJobUser(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	parent, workRoot := h.jobsFolder()
	h.owns("0", parent)

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.NotEmpty(t, workRootMkdir(h.read(h.log), workRoot), h.read(h.log))
	assert.NotEmpty(t, workRootChown(h.read(h.log), workRoot), h.read(h.log))
	assert.NotContains(t, h.read(h.log), "install -d -m 0755 -o", "install -d accepts a folder that a user plants at the name and gives it to the job user")

	info, err := h.root.Stat(h.rel(workRoot))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Contains(t, h.read(filepath.Join(h.state, "owners")), jobUID+" "+workRoot+"\n", "the job user owns the folder")
}

func TestHostSetupRoot_MakesTheWorkRootAfterTheJobUser(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	parent, workRoot := h.jobsFolder()
	h.owns("0", parent)

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)

	log := h.read(h.log)
	line := workRootMkdir(log, workRoot)
	require.NotEmpty(t, line, log)
	chown := workRootChown(log, workRoot)
	require.NotEmpty(t, chown, log)
	assert.Positive(t, strings.Index(log, "\nuseradd "))
	assert.Greater(t, strings.Index(log, "\n"+line), strings.Index(log, "\nuseradd "), "the owner must exist before the folder is made")
	assert.Greater(t, strings.Index(log, "\n"+chown), strings.Index(log, "\n"+line), "the folder is made before it is given away")
}

func TestHostSetupRoot_ASecondRunMakesNoWorkRoot(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	parent, workRoot := h.jobsFolder()
	h.owns("0", parent)

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)

	h.write(h.log, "")
	out, err = h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot), "a work root that the job user owns is left as it is")
	assert.Empty(t, workRootChown(h.read(h.log), workRoot), "a work root that the job user owns is left as it is")
}

func TestHostSetupRoot_LeavesAnExistingWorkRootAsItIs(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	parent, workRoot := h.jobsFolder()
	h.owns("0", parent)

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	require.NoError(t, exectest.ChmodFolder(workRoot, 0o700))

	h.write(h.log, "")
	out, err = h.rootSetupAt(workRoot)
	require.NoError(t, err, out)

	info, err := h.root.Stat(h.rel(workRoot))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	assert.NotContains(t, h.read(h.log), "chown ")
	assert.NotContains(t, h.read(h.log), "chmod ")
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot))
}

func TestHostSetupRoot_RefusesAWorkRootThatIsNotTheJobUsers(t *testing.T) {
	t.Parallel()

	t.Run("another_owner", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		require.NoError(t, h.root.MkdirAll(h.rel(workRoot), 0o755))
		h.owns("0", parent)
		h.owns("4242", workRoot)

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, "is not owned by the job user "+jobUser, workRoot)
		assert.NotContains(t, h.read(h.log), "chown ")
	})

	t.Run("a_file", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		h.owns("0", parent)
		h.write(workRoot, "")

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, "is not a folder", workRoot)
	})

	t.Run("a_link", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		h.owns("0", parent)
		require.NoError(t, h.root.MkdirAll(h.rel(filepath.Join(h.sysroot, "srv/elsewhere")), 0o755))
		require.NoError(t, h.root.Symlink(filepath.Join(h.sysroot, "srv/elsewhere"), h.rel(workRoot)))

		out, err := h.rootSetupAt(workRoot)
		assertRefusedBeforeAnyChange(t, h, out, err, "is not a canonical path")
	})

	for _, workRoot := range []string{"/", "/usr", "/home"} {
		t.Run("system_folder"+strings.ReplaceAll(workRoot, "/", "_"), func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.rootSetupAt(workRoot)
			assertRefusedBeforeAnyChange(t, h, out, err, "is a system folder")
		})
	}
}

func TestHostSetupRoot_MakesTheJobUserBeforeItJudgesTheOwnerOfAnExistingWorkRoot(t *testing.T) {
	t.Parallel()

	t.Run("an_owner_that_is_the_job_user", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		require.NoError(t, h.root.MkdirAll(h.rel(workRoot), 0o755))
		h.owns("0", parent)
		h.owns(jobUID, workRoot)

		out, err := h.rootSetupAt(workRoot)
		require.NoError(t, err, out)
		assert.Equal(t, rootDone, lastLine(out))
		assert.Contains(t, h.read(h.log), jobUserLog, "useradd makes the job user, so the owner of the folder can be judged")
	})

	t.Run("another_owner", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		require.NoError(t, h.root.MkdirAll(h.rel(workRoot), 0o755))
		h.owns("0", parent)
		h.owns("4242", workRoot)

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, "is not owned by the job user "+jobUser, workRoot)
		assert.Contains(t, h.read(h.log), jobUserLog, "the refusal comes after useradd made the job user")
	})
}

func TestHostSetupRoot_RefusesAParentThatOtherUsersCanWrite(t *testing.T) {
	t.Parallel()

	t.Run("a_parent_that_every_user_can_write", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		require.NoError(t, exectest.ChmodFolder(parent, 0o777))

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, unsafeClone, workRoot)
		assertRefusedBeforeAnyChange(t, h, out, err, unsafeClone)
	})

	t.Run("a_sticky_folder_above_the_parent", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		h.owns("0", parent)
		require.NoError(t, exectest.ChmodFolder(filepath.Dir(parent), 0o777|os.ModeSticky))

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, unsafeClone, workRoot)
		assertRefusedBeforeAnyChange(t, h, out, err, unsafeClone)
	})

	t.Run("a_parent_of_another_user", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		h.owns("4242", parent)

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, unsafeClone, workRoot)
	})

	t.Run("a_folder_above_the_parent_of_another_user", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		parent, workRoot := h.jobsFolder()
		h.owns("0", parent)
		h.owns("4242", filepath.Dir(parent))

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, unsafeClone, workRoot)
	})

	t.Run("a_missing_parent", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		workRoot := filepath.Join(h.sysroot, "home/nojobs/dogfood")

		out, err := h.rootSetupAt(workRoot)
		assertMadeNoWorkRoot(t, h, out, err, "Make the parent folder first", workRoot)
	})
}

// stickyJobsFolder makes the parent of the work root a sticky folder with the mode and the owner.
func (h *fakeHost) stickyJobsFolder(owner string, mode os.FileMode) (parent, workRoot string) {
	h.t.Helper()

	parent, workRoot = h.jobsFolder()
	h.owns(owner, parent)
	require.NoError(h.t, exectest.ChmodFolder(parent, mode|os.ModeSticky))

	return parent, workRoot
}

func TestHostSetupRoot_MakesAMissingWorkRootUnderAStickyParent(t *testing.T) {
	t.Parallel()

	for name, mode := range map[string]os.FileMode{"every_user_can_write": 0o777, "one_group_can_write": 0o775} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			_, workRoot := h.stickyJobsFolder("0", mode)

			out, err := h.rootSetupAt(workRoot)
			require.NoError(t, err, out)
			assert.Equal(t, rootDone, lastLine(out))

			log := h.read(h.log)
			mkdir := workRootMkdir(log, workRoot)
			chown := workRootChown(log, workRoot)
			require.NotEmpty(t, mkdir, log)
			require.NotEmpty(t, chown, log)
			assert.Greater(t, strings.Index(log, "\n"+mkdir), strings.Index(log, "\nuseradd "), "the owner must exist before the folder is made")
			assert.Greater(t, strings.Index(log, "\n"+chown), strings.Index(log, "\n"+mkdir), "the folder is made before it is given away")
			assert.NotContains(t, log, "install -d -m 0755 -o", "install -d accepts a folder that a user plants at the name and gives it to the job user")
			assert.Contains(t, h.read(filepath.Join(h.state, "owners")), jobUID+" "+workRoot+"\n", "the job user owns the folder")
		})
	}
}

func TestHostSetupRoot_MakesTheStickyParentWorkRootOnceAndMakesNothingOnASecondRun(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	require.NoError(t, exectest.ChmodFolder(workRoot, 0o700))

	h.write(h.log, "")
	out, err = h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot), "a work root that the job user owns is left as it is")
	assert.NotContains(t, h.read(h.log), "chown ")
	assert.NotContains(t, h.read(h.log), "chmod ")

	info, err := h.root.Stat(h.rel(workRoot))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestHostSetupRoot_FailsWhenALinkAppearsAtTheNameBeforeTheMake(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)
	victim := filepath.Join(h.sysroot, "srv/victim")
	require.NoError(t, h.root.MkdirAll(h.rel(victim), 0o700))

	out, err := h.rootSetupAt(workRoot, "FAKE_MKDIR_PLANT="+victim)
	require.Error(t, err, out)
	assert.NotContains(t, out, rootDone)
	assert.NotEmpty(t, workRootMkdir(h.read(h.log), workRoot), "the stage reaches the name, so the plant is a real race")
	assert.Empty(t, workRootChown(h.read(h.log), workRoot), "no chown follows the planted link")
	assert.NotContains(t, h.read(filepath.Join(h.state, "owners")), victim)

	target, err := h.root.Readlink(h.rel(workRoot))
	require.NoError(t, err)
	assert.Equal(t, victim, target, "the planted link stays")

	info, err := h.root.Stat(h.rel(victim))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the target of the link is untouched")
}

// chownFailedMessage is the start of both messages of a failed chown of the work root.
func chownFailedMessage(workRoot string) string {
	return "the chown of the work root " + workRoot + " to " + jobUser + " failed, "
}

// removedMessage is the message when the stage removed the empty folder that it made.
func removedMessage(workRoot string) string {
	return chownFailedMessage(workRoot) + "so the stage removed the empty folder that it made"
}

// keptMessage is the message when the stage left the folder where it is, with the reason that it saw.
func keptMessage(workRoot, why string) string {
	return chownFailedMessage(workRoot) + "and the stage did not remove it, because " + why + "."
}

// assertNoRemoveCall checks that the log holds no rm and no rmdir call.
func assertNoRemoveCall(t *testing.T, log string, removeDir bool) {
	t.Helper()

	for line := range strings.SplitSeq(log, "\n") {
		assert.False(t, strings.HasPrefix(line, "rm ") || strings.HasPrefix(line, "sudo rm "), "a recursive remove takes what a user planted: %q", line)

		if removeDir {
			assert.False(t, strings.HasPrefix(line, "rmdir ") || strings.HasPrefix(line, "sudo rmdir "), "no remove of a folder is wanted here: %q", line)
		}
	}
}

func TestHostSetupRoot_RemovesTheWorkRootItMadeWhenTheChownFails(t *testing.T) {
	t.Parallel()

	for name, sticky := range map[string]bool{"sticky_parent": true, "ordinary_parent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)

			var workRoot string

			if sticky {
				_, workRoot = h.stickyJobsFolder("0", 0o777)
			} else {
				var parent string
				parent, workRoot = h.jobsFolder()
				h.owns("0", parent)
			}

			out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=fail")
			require.Error(t, err, out)
			assert.Contains(t, out, removedMessage(workRoot))
			assert.NotContains(t, out, rootDone)

			_, err = h.root.Lstat(h.rel(workRoot))
			require.ErrorIs(t, err, os.ErrNotExist, "the folder that the stage made is gone")

			log := h.read(h.log)
			chown := strings.Index(log, "\n"+workRootChown(log, workRoot))
			rmdir := strings.Index(log, "\nsudo rmdir -- "+workRoot+"\n")
			require.GreaterOrEqual(t, chown, 0, log)
			assert.Greater(t, rmdir, chown, "the folder is removed after the chown fails")
			assertNoRemoveCall(t, log, false)

			out, err = h.rootSetupAt(workRoot)
			require.NoError(t, err, out)
			assert.Equal(t, rootDone, lastLine(out))
			assert.Contains(t, h.read(filepath.Join(h.state, "owners")), jobUID+" "+workRoot+"\n", "the next run makes the folder for the job user")
		})
	}
}

func TestHostSetupRoot_KeepsAWorkRootThatHoldsAFileWhenTheChownFails(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)

	out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=fill")
	require.Error(t, err, out)
	assert.Contains(t, out, keptMessage(workRoot, "it is not an empty folder"))
	assert.NotContains(t, out, "removed the empty folder")

	_, err = h.root.Stat(h.rel(filepath.Join(workRoot, "planted")))
	require.NoError(t, err, "the folder and the file stay")
	assertNoRemoveCall(t, h.read(h.log), false)
}

func TestHostSetupRoot_KeepsALinkThatReplacesTheWorkRootWhenTheChownFails(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)
	victim := filepath.Join(h.sysroot, "srv/victim")
	require.NoError(t, h.root.MkdirAll(h.rel(victim), 0o700))
	h.write(filepath.Join(victim, "keep"), "")
	require.NoError(t, exectest.ChmodFolder(victim, 0o700))

	out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=link", "FAKE_CHOWN_VICTIM="+victim)
	require.Error(t, err, out)
	assert.Contains(t, out, keptMessage(workRoot, "it is not an empty folder"))
	assert.Contains(t, h.read(h.log), "\nsudo rmdir -- "+workRoot+"\n", "rmdir was tried and refused the link")

	target, err := h.root.Readlink(h.rel(workRoot))
	require.NoError(t, err, "the link stays")
	assert.Equal(t, victim, target)

	info, err := h.root.Stat(h.rel(victim))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the target of the link is untouched")

	_, err = h.root.Stat(h.rel(filepath.Join(victim, "keep")))
	require.NoError(t, err, "the file in the target stays")
	assertNoRemoveCall(t, h.read(h.log), false)
}

func TestHostSetupRoot_KeepsAWorkRootThatAnotherUserOwnsWhenTheChownFails(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)

	out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=owner")
	require.Error(t, err, out)
	assert.Contains(t, out, keptMessage(workRoot, "root does not own it"))

	_, err = h.root.Stat(h.rel(workRoot))
	require.NoError(t, err, "an empty folder of another user stays")
	assertNoRemoveCall(t, h.read(h.log), true)
}

func TestHostSetupRoot_SaysThatTheWorkRootIsGoneWhenTheChownFailsAndTheFolderVanished(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)

	out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=gone")
	require.Error(t, err, out)
	assert.Contains(t, out, keptMessage(workRoot, "the folder is gone"))
	assert.NotContains(t, out, "removed the empty folder")
	assertNoRemoveCall(t, h.read(h.log), true)
}

func TestHostSetupRoot_NeverRemovesAWorkRootThatExistedBeforeTheRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, owner, message string
		ok                   bool
	}{
		{name: "owned_by_root", owner: "0", message: "is not owned by the job user " + jobUser},
		{name: "owned_by_the_job_user", owner: jobUID, ok: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			parent, workRoot := h.jobsFolder()
			require.NoError(t, h.root.MkdirAll(h.rel(workRoot), 0o755))
			h.owns("0", parent)
			h.owns(tc.owner, workRoot)

			out, err := h.rootSetupAt(workRoot, "FAKE_CHOWN_FAIL=fail")
			if tc.ok {
				require.NoError(t, err, out)
			} else {
				require.Error(t, err, out)
				assert.Contains(t, out, tc.message)
			}

			assert.Empty(t, workRootActions(h.read(h.log), workRoot), "no mkdir, chown or rmdir names a folder that existed before the run")
			_, err = h.root.Stat(h.rel(workRoot))
			require.NoError(t, err)
		})
	}
}

func TestHostSetupRoot_RemovesNothingWhenTheMkdirFails(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)
	victim := filepath.Join(h.sysroot, "srv/victim")
	require.NoError(t, h.root.MkdirAll(h.rel(victim), 0o700))

	out, err := h.rootSetupAt(workRoot, "FAKE_MKDIR_PLANT="+victim, "FAKE_CHOWN_FAIL=fail")
	require.Error(t, err, out)
	assert.NotEmpty(t, workRootMkdir(h.read(h.log), workRoot), "the stage reaches the name, so the plant is a real race")
	assert.Empty(t, workRootChown(h.read(h.log), workRoot))
	assertNoRemoveCall(t, h.read(h.log), true)

	target, err := h.root.Readlink(h.rel(workRoot))
	require.NoError(t, err, "the planted link stays")
	assert.Equal(t, victim, target)
}

func TestHostSetupRoot_KeepsTheWorkRootWhenALaterStepFails(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("0", 0o777)

	out, err := h.rootSetupAt(workRoot, "FAKE_NFT_EMPTY=1")
	require.Error(t, err, out)
	assert.Contains(t, out, "the metadata guard rules are not loaded")
	assert.NotContains(t, out, "removed the empty folder")

	_, err = h.root.Stat(h.rel(workRoot))
	require.NoError(t, err, "the folder of the job user stays when a later step fails")
	assert.Contains(t, h.read(filepath.Join(h.state, "owners")), jobUID+" "+workRoot+"\n")
	assertNoRemoveCall(t, h.read(h.log), true)
}

func TestHostSetupRoot_MakesAWorkRootDirectlyBelowTheTop(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	workRoot := filepath.Join(h.sysroot, "dogfood")

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.NotEmpty(t, workRootMkdir(h.read(h.log), workRoot), "the walk stops at the top, so no folder above it is judged")
	assert.NotEmpty(t, workRootChown(h.read(h.log), workRoot))
}

func TestHostSetupRoot_RefusesAStickyParentThatAnotherUserOwns(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	_, workRoot := h.stickyJobsFolder("4242", 0o777)

	out, err := h.rootSetupAt(workRoot)
	assertMadeNoWorkRoot(t, h, out, err, unsafeClone, workRoot)
}

func TestHostSetupRoot_RefusesALinkAtTheNameUnderAStickyParent(t *testing.T) {
	t.Parallel()

	for name, target := range map[string]string{"a_link": "srv/elsewhere", "a_dangling_link": "srv/not-there"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			_, workRoot := h.stickyJobsFolder("0", 0o777)
			require.NoError(t, h.root.MkdirAll(h.rel(filepath.Join(h.sysroot, "srv/elsewhere")), 0o755))
			require.NoError(t, h.root.Symlink(filepath.Join(h.sysroot, target), h.rel(workRoot)))

			out, err := h.rootSetupAt(workRoot)
			assertRefusedBeforeAnyChange(t, h, out, err, "is not a canonical path")
			assertMadeNoWorkRoot(t, h, out, err, "is not a canonical path", workRoot)
		})
	}
}

func TestHostSetupJob_KeepsItsRefusalOfAStickyParentOfAnotherUser(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	parent, workRoot := h.jobsFolder()
	h.owns("0", parent)
	require.NoError(t, exectest.ChmodFolder(parent, 0o777|os.ModeSticky))

	out, err := h.run(nil, "--work-root", workRoot, "--watchdog", watchdogUnit)

	require.Error(t, err)
	assert.Contains(t, out, "makes it by hand", "the job stage tells the owner of the parent to make the folder")
	assert.Empty(t, rootActions(h.read(h.log)))
}

func TestHostSetupRoot_LeavesAWorkRootUnderTheJobHomeToTheJobStage(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	home := filepath.Join(h.sysroot, "home/jobhome")
	require.NoError(t, h.root.MkdirAll(h.rel(home), 0o755))
	h.owns(jobUID, home)
	workRoot := filepath.Join(home, "work")

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot), "the job user owns the parent, so the job stage makes the folder")

	_, err = h.root.Stat(h.rel(workRoot))
	assert.Error(t, err)
}

func TestHostSetupRoot_LeavesAWorkRootUnderAJobHomeThatDoesNotExistYet(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	workRoot := filepath.Join(h.sysroot, "home", jobUser, "work")

	out, err := h.rootSetupAt(workRoot)
	require.NoError(t, err, out)
	assert.Equal(t, rootDone, lastLine(out))
	assert.Contains(t, h.read(h.log), jobUserLog, "useradd makes the home of the job user")
	assert.Empty(t, workRootMkdir(h.read(h.log), workRoot), "the job stage makes the folder in the home of the job user")
}

func TestHostSetupRoot_RefusesAWorkRootTextTheAdapterRefuses(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, suffix, message string }{
		{"percent", "a%b", "must not hold a percent or dollar sign"},
		{"dollar", "a$b", "must not hold a percent or dollar sign"},
		{"control", "a\tb", "no control character"},
		{"quote", "a'b", "single quote"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			parent, _ := h.jobsFolder()

			out, err := h.rootSetupAt(filepath.Join(parent, tc.suffix))
			assertRefusedBeforeAnyChange(t, h, out, err, tc.message)
		})
	}

	t.Run("relative", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		out, err := h.rootSetupAt("home/jobs")
		assertRefusedBeforeAnyChange(t, h, out, err, "must be an absolute path")
	})
}

func TestHostSetup_TheRootStageThenTheJobStageNeedNoManualStep(t *testing.T) {
	t.Parallel()

	t.Run("a_parent_that_root_owns", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		h.userFolder(jobUID)
		parent, workRoot := h.jobsFolder()
		h.owns("0", parent)

		out, err := h.rootSetupAt(workRoot)
		require.NoError(t, err, out)

		h.write(h.log, "")
		out, err = h.run([]string{"FAKE_LOGIN_UID=" + jobUID}, "--work-root", workRoot, "--watchdog", watchdogUnit)
		require.NoError(t, err, out)
		assert.Equal(t, done, lastLine(out))
		assert.Empty(t, rootActions(h.read(h.log)), "the job stage still uses no sudo")
	})

	t.Run("a_parent_of_the_job_user", func(t *testing.T) {
		t.Parallel()

		h := newFakeHost(t)
		h.userFolder(jobUID)
		home := filepath.Join(h.sysroot, "home/jobhome")
		require.NoError(t, h.root.MkdirAll(h.rel(home), 0o755))
		h.owns(jobUID, home)
		workRoot := filepath.Join(home, "work")

		out, err := h.rootSetupAt(workRoot)
		require.NoError(t, err, out)

		h.write(h.log, "")
		out, err = h.run([]string{"FAKE_LOGIN_UID=" + jobUID}, "--work-root", workRoot, "--watchdog", watchdogUnit)
		require.NoError(t, err, out)
		assert.Equal(t, done, lastLine(out))
		assert.Contains(t, h.read(h.log), "mkdir -m 0755 -- "+workRoot+"\n", "the job stage makes the folder")
	})
}

func (h *fakeHost) assertSeenEnvironment(xdg, dbus string) {
	h.t.Helper()

	var seen []string

	for line := range strings.SplitSeq(h.read(h.log), "\n") {
		if strings.HasPrefix(line, "env-seen ") {
			seen = append(seen, line)
		}
	}

	require.NotEmpty(h.t, seen, "the stage made no --user call")

	for _, line := range seen {
		assert.True(h.t, strings.HasSuffix(line, " XDG="+xdg+" DBUS="+dbus), line)
	}
}

func TestHostSetupJob_SetsTheSessionVariablesWhenTheyAreEmpty(t *testing.T) {
	t.Parallel()

	xdg := "/run/user/" + strconv.Itoa(os.Getuid())
	bus := "unix:path=" + xdg + "/bus"

	cases := []struct {
		name, xdg, dbus string
		env             []string
	}{
		{name: "both_empty", xdg: xdg, dbus: bus},
		{name: "only_the_bus_address_empty", env: []string{"XDG_RUNTIME_DIR=" + xdg}, xdg: xdg, dbus: bus},
		{name: "only_the_runtime_folder_empty", env: []string{"DBUS_SESSION_BUS_ADDRESS=" + bus}, xdg: xdg, dbus: bus},
		{name: "a_bus_address_of_the_caller_stays", env: []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/custom/bus"}, xdg: xdg, dbus: "unix:path=/custom/bus"},
		{name: "a_runtime_folder_of_the_caller_gives_the_bus_address", env: []string{"XDG_RUNTIME_DIR=/custom/run"}, xdg: "/custom/run", dbus: "unix:path=/custom/run/bus"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			out, err := h.setup(tc.env...)

			require.NoError(t, err, out)
			assert.Equal(t, done, lastLine(out))
			h.assertSeenEnvironment(tc.xdg, tc.dbus)
		})
	}
}

func TestHostSetupJob_ARunWithNoVariablesEqualsARunWithBoth(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	xdg := "/run/user/" + strconv.Itoa(os.Getuid())

	out, err := h.setup("XDG_RUNTIME_DIR="+xdg, "DBUS_SESSION_BUS_ADDRESS=unix:path="+xdg+"/bus")
	require.NoError(t, err, out)
	set := withoutTime(h.record())

	out, err = h.setup()
	require.NoError(t, err, out)
	assert.Equal(t, set, withoutTime(h.record()))
}

func TestHostSetupJob_FailsAtOnceWithoutTheUserFolder(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	h.withoutUserFolder()

	out, err := h.setup()

	require.Error(t, err)
	assert.Contains(t, out, "linger is not active for the user builder")
	assert.NotContains(t, out, "60 seconds")
	assert.NotContains(t, h.read(h.log), "systemctl --user", "the stage skips the wait")
	assert.NotContains(t, h.read(h.log), "sleep ", "the stage skips the wait")
}

func TestHostSetupJob_KeepsTheVariablesOfTheCaller(t *testing.T) {
	t.Parallel()

	h := newFakeHost(t)
	h.withoutUserFolder()

	out, err := h.setup("XDG_RUNTIME_DIR=/custom/run", "DBUS_SESSION_BUS_ADDRESS=unix:path=/custom/bus")

	require.NoError(t, err, out)
	h.assertSeenEnvironment("/custom/run", "unix:path=/custom/bus")
}

func TestHostSetupJob_RefusesBeforeItReadsTheUserFolder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, message string
		env           []string
	}{
		{name: "root", message: "not as root", env: []string{"FAKE_UID=0", "FAKE_SUDO_RC=0"}},
		{name: "a_user_with_sudo", message: "can run sudo without a password", env: []string{"FAKE_SUDO_RC=0"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newFakeHost(t)
			h.withoutUserFolder()

			out, err := h.setup(tc.env...)

			require.Error(t, err)
			assert.Contains(t, out, tc.message)
			assert.NotContains(t, out, "does not exist")
		})
	}
}
