package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/local"
)

// plantedValue is a value that the environment of the engine marks for removal. The test puts it in the id of the job, so the error of the kill holds it.
const plantedValue = "plantedvalue0123456789abcdefgh"

// sshProject is a project whose ssh host runs on the fake machine.
func sshProject() model.Project {
	cfg := sshAt()

	return model.Project{Name: "p", BuildHost: "gates", Host: &cfg}
}

// killMachine is a machine whose kill fails.
func killMachine() *sshtest.Machine {
	machine := sshtest.New(hosttest.Working)
	machine.Fail = map[string]int{"systemctl --user kill": 1}

	return machine
}

// killOptions are the options that make the host quick and give the job an id that holds the planted value.
func killOptions() []ssh.Option {
	now := time.Unix(1_000_000, 0)
	clock := jobwait.Clock{
		Poll:  10 * time.Second,
		Now:   func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
	}

	return []ssh.Option{ssh.WithClock(clock), ssh.WithBank(func(context.Context) error { return nil }), ssh.WithNonce(func() string { return plantedValue })}
}

// waitForAnEndedJob submits a job that ends well on the host and waits for it, so the failed kill of the job is logged.
func waitForAnEndedJob(t *testing.T, built host.Host) {
	t.Helper()

	id, err := built.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.PassingCommand})
	require.NoError(t, err)

	state, err := built.Wait(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, model.JobSucceeded, state)
}

func TestSSHHostOn_AFailedKillIsWrittenToTheLoggerThatTheCallerGives(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	built, err := sshHostOn(sshProject(), nil, killMachine().SSH(), slog.New(slog.NewTextHandler(&out, nil)), killOptions()...)
	require.NoError(t, err)

	waitForAnEndedJob(t, built)

	assert.Contains(t, out.String(), "level=WARN")
	assert.Contains(t, out.String(), "could not be killed")
}

func TestHostEntries_TheSSHHostWritesAFailedKillToTheLoggerBoundToTheTable(t *testing.T) {
	t.Parallel()

	var unbound, bound bytes.Buffer

	log := &runLog{out: &unbound}
	log.use(slog.New(slog.NewTextHandler(&bound, nil)))

	built, err := hostEntries(nil, nil, log, killMachine().SSH(), killOptions()...)[ssh.Name].build(sshProject())
	require.NoError(t, err)

	waitForAnEndedJob(t, built)

	assert.Contains(t, bound.String(), "could not be killed", "the record goes to the logger that the engine bound")
	assert.Empty(t, unbound.String(), "the record does not go to the logger of an unbound table")
}

func TestRunLog_WritesToItsOutputBeforeAnyLoggerIsBoundAndToTheBoundLoggerAfter(t *testing.T) {
	t.Parallel()

	var out, bound bytes.Buffer

	log := &runLog{out: &out}
	log.logger().Warn("before the bind")

	assert.Contains(t, out.String(), "level=WARN")
	assert.Contains(t, out.String(), "before the bind")

	own := slog.New(slog.NewTextHandler(&bound, nil))
	log.use(own)
	log.logger().Warn("after the bind")

	assert.Same(t, own, log.logger())
	assert.Contains(t, bound.String(), "after the bind")
	assert.NotContains(t, out.String(), "after the bind")
}

func TestNewAdapters_TheLoggerOfAnUnboundTableWritesToStderr(t *testing.T) {
	t.Parallel()

	assert.Same(t, os.Stderr, newAdapters(nil, nil, nil).runLog.out)
}

func TestEngineBuilders_TheFailedKillOfTheSSHHostIsInTheRunLogWithTheValueRemoved(t *testing.T) {
	t.Parallel()

	idle := func(context.Context, model.Runner) model.Reading { return model.Known(model.Usage{}) }
	builders := map[string]func(context.Context, config.Config, flow.Options, adapters) (*flow.Engine, error){
		"newEngineWith": newEngineWith,
		"newEngineOn": func(ctx context.Context, cfg config.Config, opts flow.Options, table adapters) (*flow.Engine, error) {
			return newEngineOn(ctx, cfg, opts, idle, table)
		},
	}

	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg, opts := usageFixture(t)
			cfg.Projects = map[string]config.Project{"p": {Project: model.Project{Name: "p", Claims: local.Claims, Tracker: local.Tracker}}}
			opts.Env["BEEHEST_TEST_TOKEN"] = plantedValue
			opts.StateDir = t.TempDir() + "/state"
			opts.Version = "v1"
			opts.MaxConcurrent = 1
			opts.MaxReviewConcurrent = 1

			require.NoError(t, os.Mkdir(opts.StateDir, 0o700))

			table := engineAdapters(opts)

			engine, err := build(t.Context(), cfg, opts, table)
			require.NoError(t, err)
			require.NoError(t, engine.Launch())
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

			require.Same(t, engine.Logger(), table.runLog.logger(), "the engine start binds its logger to the table")

			built, err := hostEntries(nil, nil, table.runLog, killMachine().SSH(), killOptions()...)[ssh.Name].build(sshProject())
			require.NoError(t, err)

			waitForAnEndedJob(t, built)

			text, err := os.ReadFile(filepath.Join(opts.StateDir, "flow.log"))
			require.NoError(t, err)
			assert.Contains(t, string(text), "could not be killed")
			assert.NotContains(t, string(text), plantedValue, "the redactor of the engine removes the value from the record")
			assert.Equal(t, 2, strings.Count(string(text), "[redacted]"), "the value is in the job id and in the error of the kill")
		})
	}
}
