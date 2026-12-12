//go:build darwin

package seatbelt_test

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

const (
	keychainService = "beehest-keychain-probe"
	securityTool    = "/usr/bin/security"
)

// keychainRequired is the switch that a job sets (go test ... -args -keychain-required). With it, a probe that cannot run fails, because a skip proves nothing.
// A plain run of a developer leaves it off, and the probe then skips.
var keychainRequired = flag.Bool("keychain-required", false, "fail, and do not skip, when a keychain probe cannot run")

// unavailable ends a probe that cannot run here.
func unavailable(t *testing.T, format string, args ...any) {
	t.Helper()

	if *keychainRequired {
		t.Fatalf(format, args...)
	}

	t.Skipf(format, args...)
}

// loginOf makes a login keychain with one item in the home folder, and returns the plan of a usage read that has no read path for it: the system read, the system
// write and a folder of its own, the plan of the read of Claude on macOS without its network. The keychain sits in no read or write path of the plan, so only the
// Keychain field can open it. The caller has set HOME to home, because the profile takes the login keychain from the home folder of the process.
func loginOf(t *testing.T, home string) (keychain string, plan sandbox.Plan) {
	t.Helper()

	folder := filepath.Join(home, "Library", "Keychains")
	require.NoError(t, os.MkdirAll(folder, 0o700))

	keychain = filepath.Join(folder, "login.keychain-db")

	// A new keychain is unlocked at once, so the unlock call is not needed, and it fails in a session with no GUI (exit 51). Its failure is only logged: the add that
	// follows shows whether the keychain is usable.
	for _, args := range [][]string{
		{"create-keychain", "-p", "pw", keychain},
		{"unlock-keychain", "-p", "pw", keychain},
		{"add-generic-password", "-s", keychainService, "-a", "u", "-w", "secret", "-A", keychain},
	} {
		out, err := exec.CommandContext(t.Context(), securityTool, args...).CombinedOutput() //nolint:gosec // the program is the fixed system one, the words are the test's own
		if err == nil {
			continue
		}

		if args[0] == "unlock-keychain" {
			t.Logf("security unlock-keychain: %v: %s", err, out)

			continue
		}

		unavailable(t, "this Mac cannot make a keychain for the probe: security %s: %v: %s", args[0], err, out)
	}

	return keychain, sandbox.Plan{Read: sandbox.SystemRead(), Write: append(sandbox.SystemWrite(), t.TempDir())}
}

// inSandbox runs one shell line under Seatbelt with the plan and returns its exit code and output.
func inSandbox(t *testing.T, plan sandbox.Plan, home, line string) (int, string) {
	t.Helper()

	if err := seatbelt.New().Check(); err != nil {
		unavailable(t, "Seatbelt cannot run on this machine: %v", err)
	}

	var out bytes.Buffer

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	code, err := seatbelt.New().Run(ctx, plan, 0, sandbox.Command{
		Argv: []string{"/bin/sh", "-c", line}, Dir: "/", Env: []string{"PATH=/usr/bin:/bin", "HOME=" + home}, Stdout: &out, Stderr: &out,
	})
	require.NoError(t, err)

	return code, strings.TrimSpace(out.String())
}

// The login keychain is read through two grants: the lookup of securityd and the read of the file. With the lookup alone the client cannot open the file.
// The tests below set HOME, so they do not run in parallel.
func TestProfile_AKeychainPlanReadsAnItemOfTheLoginKeychainThatNoOtherPathOfThePlanOpens(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	keychain, plan := loginOf(t, home)
	find := securityTool + " find-generic-password -s " + keychainService + " -w '" + keychain + "'"

	code, out := inSandbox(t, plan, home, find)
	assert.NotEqual(t, 0, code, "a plan with no Keychain cannot read the keychain: %s", out)
	assert.NotContains(t, out, "secret")

	plan.Keychain = true
	code, out = inSandbox(t, plan, home, find)
	assert.Equal(t, 0, code, out)
	assert.Equal(t, "secret", out)
}

// The grant is a read. A command under a Keychain plan adds no item, deletes none, makes no keychain and writes no other file of the Keychains folder.
func TestProfile_AKeychainPlanWritesNothingOfTheLoginKeychainFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	keychain, plan := loginOf(t, home)
	plan.Keychain = true
	folder := filepath.Dir(keychain)
	found := func(service string) bool {
		return exec.CommandContext(t.Context(), securityTool, "find-generic-password", "-s", service, keychain).Run() == nil //nolint:gosec // the fixed system program and the words of the test
	}

	code, out := inSandbox(t, plan, home, securityTool+" add-generic-password -s "+keychainService+"-new -a u -w evil -A '"+keychain+"'")
	assert.NotEqual(t, 0, code, "an add to the login keychain is refused: %s", out)
	assert.False(t, found(keychainService+"-new"), "the refused add left no item")

	code, out = inSandbox(t, plan, home, securityTool+" delete-generic-password -s "+keychainService+" '"+keychain+"'")
	assert.NotEqual(t, 0, code, "a delete from the login keychain is refused: %s", out)
	assert.True(t, found(keychainService), "the refused delete left the item")

	other := filepath.Join(folder, "other.keychain-db")
	code, out = inSandbox(t, plan, home, securityTool+" create-keychain -p pw '"+other+"'")
	assert.NotEqual(t, 0, code, "a new keychain in the Keychains folder is refused: %s", out)
	assert.NoFileExists(t, other)

	code, out = inSandbox(t, plan, home, "echo x > '"+filepath.Join(folder, "note")+"'")
	assert.NotEqual(t, 0, code, "a write in the Keychains folder is refused: %s", out)
	assert.NoFileExists(t, filepath.Join(folder, "note"))
}

// The grant names the login keychain and no other file of its folder.
func TestProfile_AKeychainPlanDoesNotReadAnotherFileOfTheKeychainsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	keychain, plan := loginOf(t, home)
	plan.Keychain = true
	sibling := filepath.Join(filepath.Dir(keychain), "sibling.keychain-db")
	require.NoError(t, os.WriteFile(sibling, []byte("hunter2"), 0o600))

	code, out := inSandbox(t, plan, home, "cat '"+sibling+"'")
	assert.NotEqual(t, 0, code, out)
	assert.NotContains(t, out, "hunter2")
}
