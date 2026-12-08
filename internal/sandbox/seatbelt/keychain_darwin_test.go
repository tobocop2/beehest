//go:build darwin

package seatbelt_test

import (
	"bytes"
	"context"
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

const keychainService = "beehest-keychain-probe"

// loginOf makes a login keychain with one item in a new home folder, sets HOME to that folder, and returns the plan of a usage read that has no read path
// for it: the system read, the system write and a login folder, the same plan as the read of Claude on macOS without its network. The keychain sits in no read or
// write path of the plan, so only the Keychain field can open it.
func loginOf(t *testing.T) (keychain string, plan sandbox.Plan) {
	t.Helper()

	home := t.TempDir()
	folder := filepath.Join(home, "Library", "Keychains")
	require.NoError(t, os.MkdirAll(folder, 0o700))

	keychain = filepath.Join(folder, "login.keychain-db")

	for _, args := range [][]string{
		{"create-keychain", "-p", "pw", keychain},
		{"unlock-keychain", "-p", "pw", keychain},
		{"add-generic-password", "-s", keychainService, "-a", "u", "-w", "secret", "-A", keychain},
	} {
		out, err := exec.Command("/usr/bin/security", args...).CombinedOutput()
		if err != nil {
			t.Skipf("this Mac cannot make a keychain for the probe: security %s: %v: %s", args[0], err, out)
		}
	}

	t.Setenv("HOME", home)

	return keychain, sandbox.Plan{Read: sandbox.SystemRead(), Write: append(sandbox.SystemWrite(), t.TempDir())}
}

// inSandbox runs one shell line under Seatbelt with the plan and returns its exit code and output.
func inSandbox(t *testing.T, plan sandbox.Plan, line string) (int, string) {
	t.Helper()

	if err := seatbelt.New().Check(); err != nil {
		t.Skipf("Seatbelt cannot run on this machine: %v", err)
	}

	var out bytes.Buffer

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	code, err := seatbelt.New().Run(ctx, plan, 0, sandbox.Command{
		Argv: []string{"/bin/sh", "-c", line}, Dir: "/", Env: []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}, Stdout: &out, Stderr: &out,
	})
	require.NoError(t, err)

	return code, strings.TrimSpace(out.String())
}

// The login keychain is read through two grants: the lookup of securityd and the read of the file. With the lookup alone the client cannot open the file.
func TestProfile_AKeychainPlanReadsAnItemOfTheLoginKeychainThatNoOtherPathOfThePlanOpens(t *testing.T) {
	keychain, plan := loginOf(t)
	find := "/usr/bin/security find-generic-password -s " + keychainService + " -w '" + keychain + "'"

	code, out := inSandbox(t, plan, find)
	assert.NotEqual(t, 0, code, "a plan with no Keychain cannot read the keychain: %s", out)
	assert.NotContains(t, out, "secret")

	plan.Keychain = true
	code, out = inSandbox(t, plan, find)
	assert.Equal(t, 0, code, out)
	assert.Equal(t, "secret", out)
}

// The grant is a read. A command under a Keychain plan adds no item, deletes none, makes no keychain and writes no other file of the Keychains folder.
func TestProfile_AKeychainPlanWritesNothingOfTheLoginKeychainFolder(t *testing.T) {
	keychain, plan := loginOf(t)
	plan.Keychain = true
	folder := filepath.Dir(keychain)
	found := func(service string) bool {
		return exec.Command("/usr/bin/security", "find-generic-password", "-s", service, keychain).Run() == nil
	}

	code, out := inSandbox(t, plan, "/usr/bin/security add-generic-password -s "+keychainService+"-new -a u -w evil -A '"+keychain+"'")
	assert.NotEqual(t, 0, code, "an add to the login keychain is refused: %s", out)
	assert.False(t, found(keychainService+"-new"), "the refused add left no item")

	code, out = inSandbox(t, plan, "/usr/bin/security delete-generic-password -s "+keychainService+" '"+keychain+"'")
	assert.NotEqual(t, 0, code, "a delete from the login keychain is refused: %s", out)
	assert.True(t, found(keychainService), "the refused delete left the item")

	other := filepath.Join(folder, "other.keychain-db")
	code, out = inSandbox(t, plan, "/usr/bin/security create-keychain -p pw '"+other+"'")
	assert.NotEqual(t, 0, code, "a new keychain in the Keychains folder is refused: %s", out)
	assert.NoFileExists(t, other)

	code, out = inSandbox(t, plan, "echo x > '"+filepath.Join(folder, "note")+"'")
	assert.NotEqual(t, 0, code, "a write in the Keychains folder is refused: %s", out)
	assert.NoFileExists(t, filepath.Join(folder, "note"))
}

// The grant names the login keychain and no other file of its folder.
func TestProfile_AKeychainPlanDoesNotReadAnotherFileOfTheKeychainsFolder(t *testing.T) {
	keychain, plan := loginOf(t)
	plan.Keychain = true
	sibling := filepath.Join(filepath.Dir(keychain), "sibling.keychain-db")
	require.NoError(t, os.WriteFile(sibling, []byte("hunter2"), 0o600))

	code, out := inSandbox(t, plan, "cat '"+sibling+"'")
	assert.NotEqual(t, 0, code, out)
	assert.NotContains(t, out, "hunter2")
}
