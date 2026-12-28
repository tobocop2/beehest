package flow

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
)

var (
	againStateDir = flag.String("again-state", "", "the state folder of the helper process that a test kills during a resume")
	againTree     = flag.String("again-tree", "", "the item folder of that helper process")
	againFile     = flag.String("again-flow", "", "the flow file of that helper process")
	againAt       = flag.Int64("again-at", 0, "the store write of the resume before which that helper process dies; 0 ends it after the first failure, and -1 after one resume")
	againArmed    atomic.Bool
	againWrites   atomic.Int64
)

const (
	// againDatabase names the variable that holds the address of the Postgres database of the helper process. It is empty for SQLite.
	againDatabase = "BEEHEST_AGAIN_DATABASE"
	// againLastWrite is over the number of store writes of the resume and of the run after it.
	againLastWrite = 130
	// againStep is the distance between two kills of the suite. It divides againLastWrite, so the suite checks the last write too.
	againStep    = 13
	againJournal = "starts.txt"
)

// errAgainKill is the registration of again_kill, which ends the helper process before the write that the flag names.
var errAgainKill = sqlite.RegisterScalarFunction("again_kill", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
	if !againArmed.Load() || againWrites.Add(1) != *againAt {
		return int64(0), nil
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
		return nil, err
	}

	time.Sleep(time.Hour)

	return int64(0), nil
})

// againStop makes each write of the Postgres store count, and the write that the test names wait until the test has killed the helper process.
const againStop = `
CREATE SEQUENCE public.again_writes;
CREATE FUNCTION public.again_stop() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF nextval('public.again_writes') = %d THEN PERFORM pg_sleep(300); END IF;
  RETURN COALESCE(NEW, OLD);
END $$;
DO $$ DECLARE one record; BEGIN
  FOR one IN SELECT table_schema, table_name FROM information_schema.tables WHERE table_name IN ('workflow_status', 'operation_outputs', 'streams', 'spend') LOOP
    EXECUTE format('CREATE TRIGGER again_stop BEFORE INSERT OR UPDATE OR DELETE ON %%I.%%I FOR EACH ROW EXECUTE FUNCTION public.again_stop()', one.table_schema, one.table_name);
  END LOOP;
END $$;`

// armSQLite adds the triggers that call again_kill.
func armSQLite(t *testing.T, state string) {
	t.Helper()

	db, err := sql.Open("sqlite", filepath.Join(state, databaseFile)+"?_pragma=busy_timeout(30000)")
	require.NoError(t, err)

	defer func() { require.NoError(t, db.Close()) }()

	for i, on := range []string{"INSERT ON workflow_status", "UPDATE ON workflow_status", "INSERT ON operation_outputs", "DELETE ON operation_outputs", "INSERT ON streams"} {
		_, err := db.ExecContext(t.Context(), fmt.Sprintf("CREATE TRIGGER again_%d BEFORE %s BEGIN SELECT again_kill(); END", i, on))
		require.NoError(t, err)
	}
}

// againPostgres runs the statement on the database and returns its one number.
func againPostgres(t *testing.T, address, statement string) int64 {
	t.Helper()

	ctx := context.WithoutCancel(t.Context())
	conn, err := pgx.Connect(ctx, address)
	require.NoError(t, err)

	defer func() { require.NoError(t, conn.Close(ctx)) }()

	if !strings.HasPrefix(statement, "SELECT") {
		_, err = conn.Exec(ctx, statement)
		require.NoError(t, err)

		return 0
	}

	var number int64

	require.NoError(t, conn.QueryRow(ctx, statement).Scan(&number))

	return number
}

// journal makes the rig write each start of an agent to the file, which outlives the process.
func (r *againRig) journal(t *testing.T, file string) {
	t.Helper()

	answer := r.h.agents.result
	r.h.agents.result = func(q AgentRequest) agent.Result {
		out := answer(q)

		line, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // a file of this test
		if assert.NoError(t, err) {
			_, err = fmt.Fprintln(line, q.Item+" "+q.Call)
			assert.NoError(t, errors.Join(err, line.Close()))
		}

		return out
	}
}

// killedFlow has a child that failed and that the workflow handled, a call x for that failure, a call a that finished after it, and a call b whose output is refused.
// A resume skips x, so a gets another number. It walks a again and gives b a new try.
var killedFlow = againFlow(againHandled + "if not ok:\n    " + indented(againCall("x", "")) + againCall("a", "") + againCall("b", "") + againEnd)

// TestResumeAgainHelper is the helper process. It does nothing without the flag that names its state folder.
func TestResumeAgainHelper(t *testing.T) {
	t.Parallel()

	if *againStateDir == "" {
		t.Skip("helper of TestResumeAgainKill_AKillBeforeEachStoreWriteStartsNoFinishedAgentAgain")
	}

	require.NoError(t, errAgainKill)

	base := newAgentRig(t)
	base.h.opts.StateDir = *againStateDir
	address := os.Getenv(againDatabase) //nolint:forbidigo // the test names the database of its helper in this variable

	if address != "" {
		database, err := config.ParseDatabase(address)
		require.NoError(t, err)

		base.h.opts.Database = database
	}

	base.dir = *againTree
	base.h.trees = &fakeTrees{dir: base.dir}
	rig := newAgainRig(t, base, map[string][]string{"12 b": {endNone}})
	rig.childFails["21"] = 1
	rig.journal(t, filepath.Join(*againStateDir, againJournal))

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, *againFile, modeOff())
	require.ErrorContains(t, err, noFile)
	require.Zero(t, rig.childFails["21"], "the child failed before the kill")

	client := rig.h.client(t, testVersion)

	if *againAt <= 0 {
		if *againAt < 0 {
			_, err = resumeAndJoin(t, engine, client)
			t.Logf("the resume of this build ended with: %v", err)
		}

		return
	}

	if address != "" {
		againPostgres(t, address, fmt.Sprintf(againStop, *againAt))
	} else {
		armSQLite(t, *againStateDir)
		againArmed.Store(true)
	}

	_, err = resumeAndJoin(t, engine, client)
	againArmed.Store(false)
	require.NoError(t, err)
}

// killedAt runs the helper process until it dies before the write at, and reports whether it did. A helper that ends its run first made fewer writes.
func killedAt(t *testing.T, rig *agentRig, file string, at int) bool {
	t.Helper()

	scratch := filepath.Join(t.TempDir(), "tmp")
	require.NoError(t, os.MkdirAll(scratch, 0o700))

	var out strings.Builder

	address := rig.h.opts.Database.URL()
	helper := exec.Command(os.Args[0], "-test.run=^TestResumeAgainHelper$", "-test.v", "-test.timeout=100s", //nolint:gosec,noctx // the test starts its own binary and waits for its end
		"-again-state="+rig.h.opts.StateDir, "-again-tree="+rig.dir, "-again-flow="+file, "-again-at="+strconv.Itoa(at))
	helper.Env = append(os.Environ(), "TMPDIR="+scratch, againDatabase+"="+address) //nolint:forbidigo // the helper keeps the environment of the test and gets a folder of its own for temporary files
	helper.Stdout, helper.Stderr = &out, &out
	require.NoError(t, helper.Start())

	ended := make(chan error, 1)
	go func() { ended <- helper.Wait() }()

	err := awaitKill(t, helper, address, ended)
	if err == nil {
		return false
	}

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit)
	status, isWait := exit.Sys().(syscall.WaitStatus) // the wait status of the systems that the tests run on
	require.True(t, isWait && status.Signaled(), out.String())

	return true
}

// awaitKill returns the end of the helper. On Postgres it kills the helper when its write waits, and ends the sessions that it leaves.
func awaitKill(t *testing.T, helper *exec.Cmd, address string, ended <-chan error) error {
	t.Helper()

	if address == "" {
		return <-ended
	}

	for {
		select {
		case err := <-ended:
			return err
		case <-time.After(50 * time.Millisecond):
		}

		if againPostgres(t, address, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'") == 0 {
			continue
		}

		require.NoError(t, helper.Process.Kill())
		err := <-ended
		againPostgres(t, address, "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()")
		againPostgres(t, address, "DROP FUNCTION public.again_stop() CASCADE")

		return err
	}
}

func TestResumeAgainKill_AKillBeforeEachStoreWriteStartsNoFinishedAgentAgain(t *testing.T) {
	t.Parallel()
	require.NoError(t, errAgainKill)

	step := againStep
	if *againAll {
		step = 1
	}

	for at := step; at <= againLastWrite; at += step {
		t.Run("write "+strconv.Itoa(at), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				file := flowFile(t, killedFlow, againPrompt)
				if !killedAt(t, base, file, at) {
					return
				}

				require.Less(t, at, againLastWrite, "the test reaches the last write")
				resumeAfterKill(t, base)
			})
		})
	}
}

// resumeAfterKill does what a user does after the kill: resume the run when it is still failed, start beehest, and resume again when the run fails.
func resumeAfterKill(t *testing.T, base *agentRig) {
	t.Helper()

	journal := filepath.Join(base.h.opts.StateDir, againJournal)
	rig := newAgainRig(t, base, nil)
	rig.journal(t, journal)

	client := rig.h.client(t, testVersion)
	last, found, err := latestRun(client.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)

	before := last.Status.Status
	if before == dbos.WorkflowStatusError {
		require.NoError(t, client.Resume(testItem))
	}

	engine := rig.h.engine(t)
	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, last.Status.ID)
	require.NoError(t, err)

	// A kill between the write that puts the child back to work and the write of the run leaves the run with the failure that it recorded of the child, as every build before this one does.
	_, err = resultOfHandle(t, handle)

	// The walk reaches x only when it reads the failure of the child again.
	skipped := 1.0
	if err != nil {
		skipped = 0

		require.ErrorContains(t, err, againFails, "the run was %s after the kill", before)
		require.Equal(t, dbos.WorkflowStatusError, before)
	}

	text, err := os.ReadFile(journal) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(text), "12 agent:a#"), "the finished call started its agent once:\n%s", text)

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	starts, tries, spent := strings.Count(string(text), "\n"), strings.Count(string(text), "12 agent:b#"), capSum(t, engine)
	t.Logf("KILLED b=%d starts=%d status=%.0f cap=%.0f", tries, starts, view.Spent.Cost, spent)

	// A kill that ends the agent of the new try starts that try again. The cost of the dead agent counts when it was written before the kill.
	require.Contains(t, []int{2, 3}, tries, "the refused call gets one new try:\n%s", text)
	require.Equal(t, 2+tries, starts, "x, a and the tries of b start, and nothing else:\n%s", text)
	require.GreaterOrEqual(t, spent, 4.0, "the cap counts x, a, the refused try and the new one")
	require.LessOrEqual(t, spent, float64(starts), "the cap counts no start twice")
	require.InDelta(t, spent-skipped, view.Spent.Cost, 0.001, "the status leaves out x when the last walk does not reach it")
}

// capSum is the cost of the run that its cap counts.
func capSum(t *testing.T, engine *Engine) float64 {
	t.Helper()

	held, lost, err := engine.readSpend(testRun)
	require.NoError(t, err)

	_, spent := engine.spentOf(held, lost)

	return spent.Cost
}

// TestResumeAgainKill_AResumeThatDiesBeforeItsRewindChangesNothing writes what a resume keeps and makes no rewind, as a kill between the two does. Two resumes then each give b one try.
func TestResumeAgainKill_AResumeThatDiesBeforeItsRewindChangesNothing(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"12 b": {endNone, endNone}})
		rig.childFails["21"] = 1
		loop := "for it in [1, 2]:\n" + placeCall(`"r" + str(it)`, "c", "m", 1, "    ")
		engine, client, _ := rig.fails(t, againFlow(againHandled+"if not ok:\n    "+indented(againCall("x", ""))+againCall("a", "")+loop+againCall("b", "")+againEnd), noFile)
		first := rig.state()
		kept := map[string]string{"a": rig.shownAt("a"), "r1": rig.shownAt("r1"), "r2": rig.shownAt("r2")}

		for resume := 1; resume <= 2; resume++ {
			steps, err := dbos.GetWorkflowSteps(client.flow, testRun, dbos.WithStepsLoadOutput(true))
			require.NoError(t, err)

			_, err = client.keepAgents(testRun, steps, 0)
			require.NoError(t, err)

			_, err = resumeAndJoin(t, engine, client)
			if resume == 1 {
				require.ErrorContains(t, err, noFile)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, first.total+resume, rig.state().total, "the resume starts b and nothing else")
			require.InDelta(t, float64(first.total+resume), capSum(t, engine), 0.001, "the cap counts each start once")
		}

		for key, was := range kept {
			assert.Equal(t, was, rig.shownAt(key), "%s keeps its result", key)
		}

		rig.mixesNoStarts(t)
	})
}
