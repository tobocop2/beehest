package agent_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// fakeScript records its arguments, stdin, working folder and environment, then acts on the mode file beside it. The grandchild pid goes to a temporary
// file first and is renamed, so a reader that sees the "grandchild" file sees a complete pid. install puts the loop of the mode
// released in the place of RELEASED_LOOP.
const fakeScript = `#!/bin/bash
here=$(dirname "$0")
if [ "$1" = "--version" ]; then
  echo "$*" > "$here/versionargs"
  pwd > "$here/versioncwd"
  if [ -e "$here/versionwrite" ]; then echo wrote > "$(cat "$here/versionwrite")" 2>/dev/null; fi
  if [ -e "$here/versionconnect" ]; then (exec 3<>/dev/tcp/127.0.0.1/$(cat "$here/versionconnect")) 2>/dev/null; fi
  if [ -e "$here/versionleftover" ]; then sleep 300 >/dev/null 2>&1 & echo $! > "$here/versionpid"; fi
  if [ -e "$here/versionfail" ]; then echo "no login" >&2; exit 3; fi
  cat "$here/version"
  exit 0
fi
echo "$*" > "$here/args"
cat > "$here/stdin"
pwd > "$here/cwd"
env > "$here/env"
mode=$(cat "$here/mode" 2>/dev/null)
case "$mode" in
chatter) for i in 1 2 3 4 5 6; do echo "tick $i"; done ;;
silent) sleep 30 ;;
prints) echo "tick 1"; echo > "$here/printed"; sleep 30 ;;
released) RELEASED_LOOP ;;
tools5) for i in 1 2 3 4 5; do echo "tool $i"; done; sleep 30 ;;
spend5) for i in 1 2 3 4 5; do echo "spent 1"; done; sleep 30 ;;
spend2) echo "spent 1"; echo "spent 1" ;;
spendzero) echo "spent 0" ;;
spendtail)echo "spent 1"; echo "spent 1"; printf 'spent 1' ;;
spendneg) echo "spent -9"; for i in 1 2 3 4 5; do echo "spent 1"; done; sleep 30 ;;
spendnan) echo "spent NaN"; for i in 1 2 3 4 5; do echo "spent 1"; done; sleep 30 ;;
spendid) echo "spent a 1"; echo "spent a 1"; echo "spent b 1" ;;
stream) cat "$here/stream"; sleep 30 ;;
streamend) cat "$here/stream" ;;
tools3) for i in 1 2 3; do echo "tool $i"; done ;;
twice) echo "tool 1"; echo "tool 1" ;;
grand) sleep 120 & echo $! > "$here/grandchild.tmp"; mv "$here/grandchild.tmp" "$here/grandchild"; echo started; exit 0 ;;
holdgrand) sleep 120 & echo $! > "$here/grandchild.tmp"; mv "$here/grandchild.tmp" "$here/grandchild"; sleep 30 ;;
secret) echo "token is $CLAUDE_CODE_OAUTH_TOKEN and sk-ant-abcdef123456 here"; echo "err $CLAUDE_CODE_OAUTH_TOKEN" >&2; exit 3 ;;
planted) echo "aws wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"; echo "forge forge-token-0123456789abcdef" >&2 ;;
fail) echo "boom" >&2; exit 7 ;;
envfile) cat "$CLAUDE_ENV_FILE" > "$here/envfile" ;;
partial) printf 'no newline at the end' ;;
long) head -c 300 /dev/zero | tr '\0' x; echo; echo after ;;
esac
`

// install puts a fake agent first on PATH and returns the folder that holds its records.
func install(t *testing.T, name, mode string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, name), strings.Replace(fakeScript, "RELEASED_LOOP", exectest.LoopUntil(`[ -e "$here/release" ]`), 1)))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mode"), []byte(mode), 0o600))
	t.Setenv("PATH", dir+":/bin:/usr/bin")

	return dir
}

func record(t *testing.T, dir, name string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a path inside the test folder
	require.NoError(t, err)

	return strings.TrimSpace(string(raw))
}
