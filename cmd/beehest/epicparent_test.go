package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/require"
)

// parentScript builds a script of one item run of the example under a parent item: the setup of the full round script, then the given lines, then its files.
func parentScript(t *testing.T, lines, extra string) string {
	t.Helper()

	text, err := os.ReadFile(filepath.Join("testdata", "e2e", "round-full-landing.txt"))
	require.NoError(t, err)

	setup, _, found := strings.Cut(string(text), "exec sh serve.sh serve &serve&")
	require.True(t, found, "the round script starts an engine")

	_, files, found := strings.Cut(string(text), "\n-- base --\n")
	require.True(t, found, "the round script has its files")

	path := filepath.Join(t.TempDir(), "parent.txt")
	script := setup + "exec beehestround item add round 500 --title 'The parent' --body-file round.txt\nparentlink round 432 500\n" + lines + "\n" + extra + "-- base --\n" + files
	require.NoError(t, os.WriteFile(path, []byte(script), 0o600)) //nolint:gosec // G703: the path is in the temp folder of this test

	return path
}

// cmdParentLink is "parentlink <project> <child> <parent>": it records the parent of an item of the local tracker, which has no command for it.
func cmdParentLink(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 3 {
		ts.Fatalf("usage: parentlink <project> <child> <parent>")
	}

	db, err := sql.Open("sqlite", filepath.Join(ts.Getenv("BEEHEST_STATE_DIR"), "local.db"))
	ts.Check(err)

	_, err = db.ExecContext(context.Background(), `INSERT INTO item_links (project, id, parent) VALUES ($1, $2, $3)`, args[0], args[1], args[2])
	ts.Check(err)
	ts.Check(db.Close())
}

// itemRun starts the engine and runs the child item.
const itemRun = `exec sh serve.sh serve &serve&
waitstatus 'engine: serve, pid'
exec beehestround run 432 round --workflow flow/workflow.star
`

const itemDone = itemRun + `waitstatus 'item-432-r1	done'
kill -INT serve
wait serve
`

// parentFiles are the files of the stand-in forge that a script copies in: the branch of the parent as pull request 1, the time of its merge, and the branch that no read returns.
const parentFiles = `-- parent-prs --
500
-- two-prs --
500
500
-- merged-at --
2026-11-01T00:00:00Z
`

// Each script runs the example in the real engine through the real pr_open, with a parent item in one state of its pull request.
func TestScripts_TheDraftOfAChildFollowsThePullRequestOfItsParent(t *testing.T) {
	t.Parallel()

	tools := writeTools(t)
	parentPull := "exec git --git-dir=remote.git branch 500 integration/s1\ncp parent-prs forge/prs\n"

	for name, lines := range map[string]string{
		"a parent with no pull request":      itemDone + "grep -count=1 '^integration/s1$' forge/opened-1\n",
		"a parent with an open pull request": parentPull + itemDone + "grep -count=1 '^500$' forge/opened-2\ngrep -count=1 '^1>2$' forge/links\ngrep -count=2 '^review$' calls.log\n",
		"a parent with a merged pull request": parentPull + "cp merged-at forge/merged-1\n" + itemDone +
			"grep -count=1 '^integration/s1$' forge/opened-2\n! exists forge/links\n",
		"a pull request of a fork on the branch of the parent": "cp parent-prs forge/prs\ncp parent-prs forge/fork-1\n" + itemDone +
			"grep -count=1 '^integration/s1$' forge/opened-2\n! exists forge/links\n",
		"a pull request of a fork beside the one of the parent": "exec git --git-dir=remote.git branch 500 integration/s1\ncp two-prs forge/prs\ncp parent-prs forge/fork-1\n" + itemDone +
			"grep -count=1 '^500$' forge/opened-3\ngrep -count=1 '^2>3$' forge/links\n",
		"a parent whose pull request cannot be read": "cp parent-prs forge/unreadable\n" + strings.Replace(itemRun, "exec beehestround run", "! exec beehestround run", 1) +
			"stderr 'read the pull requests of item 500'\nwaitstatus 'item-432-r1	failed'\nkill -INT serve\nwait serve\n! exists forge/opened-1\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			testscript.Run(t, testscript.Params{
				Files: []string{parentScript(t, lines, parentFiles)},
				Setup: e2eSetup,
				Cmds: map[string]func(*testscript.TestScript, bool, []string){
					"waitstatus": cmdWaitStatus, "waitline": cmdWaitLine, "example": cmdExample, "subst": cmdSubst, "isolate": isolateFunc(tools), "parentlink": cmdParentLink,
				},
			})
		})
	}
}
