package proctest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// StandingScopes returns shell text for a fake systemd-run that keeps its log in dir. It makes an empty control group for the unit of the call, so that
// a stop of the scope that fails stays a failure: a scope with no group counts as stopped. The groups go at the end of the test. On a host with no user
// manager the text makes none, and a failed stop is a failure there anyway.
func StandingScopes(tb testing.TB, dir string) string {
	tb.Helper()

	log := filepath.Join(dir, "groups")
	tb.Cleanup(func() {
		made, _ := os.ReadFile(log) //nolint:errcheck,gosec // no log means no group; a path inside the test folder
		for _, group := range strings.Fields(string(made)) {
			_ = os.Remove(group) //nolint:gosec // a group that the log of the test names; the text could not make it
		}
	})

	return fmt.Sprintf(standingScopes, os.Getuid(), log)
}

// standingScopes is the text of StandingScopes: the user ID, then the log of the groups.
const standingScopes = `for word in "$@"; do
case $word in
--unit=*)
	group=/sys/fs/cgroup/user.slice/user-%[1]d.slice/user@%[1]d.service/${word#--unit=}.scope
	mkdir "$group" 2>/dev/null
	echo "$group" >> '%[2]s' ;;
--) break ;;
esac
done
`
