package flow

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// redOnceLink is the link to the fake machine. The first program there ends red and each later one green, so a second start turns the gate green.
type redOnceLink struct {
	proc.Runner

	machine *sshtest.Machine
	// cutStop makes the link drop once at the stop of the unit, which the release of a job sends after reset-failed.
	cutStop atomic.Bool
	starts  atomic.Int32
}

func (l *redOnceLink) Run(ctx context.Context, args []string) model.CommandResult {
	line := strings.ReplaceAll(strings.Join(args, " "), "'", "")
	if strings.Contains(line, "systemctl --user stop") && l.cutStop.CompareAndSwap(true, false) {
		return model.CommandResult{ExitCode: 255, Stderr: "ssh: connection reset"}
	}

	out := l.Runner.Run(ctx, args)
	if strings.Contains(line, "systemd-run --user") && out.ExitCode == 0 {
		l.endNewUnits()
	}

	return out
}

// endNewUnits gives each unit that has no end yet the end of this start.
func (l *redOnceLink) endNewUnits() {
	end := sshtest.Succeeded
	if l.starts.Add(1) == 1 {
		end = sshtest.Failed
	}

	l.machine.Mu.Lock()
	defer l.machine.Mu.Unlock()

	for _, unit := range l.machine.Units {
		if len(unit.Raw) == 0 {
			unit.Raw = []string{sshtest.Running, end}
		}
	}
}

// loseUnits makes the machine hold no unit any more, as after a restart.
func (l *redOnceLink) loseUnits() {
	l.machine.Mu.Lock()
	defer l.machine.Mu.Unlock()

	for _, unit := range l.machine.Units {
		unit.Vanished = true
	}
}

// realPrograms runs the program of a gate through the package that the engine uses. A commit in at stands for the at of the call.
type realPrograms struct {
	programs program.Programs
	at       string
}

func (realPrograms) HostJobs() HostJobRunner { return nil }

func (c realPrograms) Run(ctx context.Context, r CommandRequest) (CommandOutput, error) {
	out, err := c.programs.Run(ctx, program.Request{Project: r.Project, Item: r.Item, Run: r.Run, Host: r.Host, BuildHost: r.BuildHost, Timeout: r.Timeout, Gate: r.Gate, Place: r.Place, At: c.at})

	return CommandOutput{Stdout: out.Stdout, Stderr: out.Stderr, RC: out.RC, Printed: out.Printed}, err
}

func TestGateRedKept_AJobThatEndedRedRunsOnceWhateverTheHostDoesAfterIt(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		cutStop, badBank, restart bool
		want                      string
	}{
		"no fault":                                {want: "RED"},
		"the bank fails and the unit is held":     {badBank: true, want: "the gate failed, and after it: "},
		"the bank fails and the machine restarts": {badBank: true, restart: true, want: "the host holds work that is not banked"},
		"the release loses its link":              {cutStop: true, want: "the slot of the job cannot end"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			machine := sshtest.New(hosttest.Working)
			link := &redOnceLink{Runner: noRepos{machine.SSH()}, machine: machine}
			link.cutStop.Store(test.cutStop)

			var banks atomic.Int32

			builder := pollingHost(t, link, func(context.Context) error {
				if banks.Add(1) == 1 && test.badBank {
					return errFake
				}

				return nil
			})

			h := newHarness(t)
			h.hosts, h.facts = &upHosts{started: true}, lostFacts(time.Hour)
			runs := realPrograms{programs: program.Programs{Hosts: func(string, string) (host.Host, error) { return builder, nil }}}
			engine := h.engineWith(t, func(e *Engine) { e.deps.Commands = runs })
			file := writeFlow(t, bodyFlow("host_up(name = \"start\", host = \"gpu-b\")\ng = gate(name = \"check\", run = [\"make\"], host = \"build\")\nif not g.passed:\n    fail(\"RED \" + g.report)\n"))

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, test.want)
			require.EqualValues(t, 1, link.starts.Load())
			require.False(t, link.cutStop.Load(), "the link dropped")

			if test.restart {
				link.loseUnits()
			}

			_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

			require.ErrorContains(t, err, "RED", "the gate stays red")
			assert.EqualValues(t, 1, link.starts.Load(), "the program does not start again")
		})
	}
}

// redOnceProgram ends red at its first run and green at each later one.
type redOnceProgram struct{ runs atomic.Int32 }

func (p *redOnceProgram) Run(context.Context, []string) model.CommandResult {
	if p.runs.Add(1) == 1 {
		return model.CommandResult{ExitCode: 3}
	}

	return model.CommandResult{}
}

// changedCheckout is the git of a checkout at the commit c0ffee that holds a file that is not committed.
type changedCheckout struct{}

func (changedCheckout) Run(_ context.Context, args []string) model.CommandResult {
	if slices.Contains(args, "status") {
		return model.CommandResult{Stdout: " M a.txt"}
	}

	return model.CommandResult{Stdout: "c0ffee\ntree\n"}
}

// oneTree is the trees of the programs with one folder for each item.
type oneTree struct{}

func (oneTree) Path(context.Context, string, string) (string, error) { return "/w", nil }

func (oneTree) Ensure(context.Context, string, string, string, string) (string, error) {
	return "/w", nil
}

func TestGateRedKept_AProgramThatEndedRedAndChangedItsCheckoutRunsOnce(t *testing.T) {
	t.Parallel()

	red := &redOnceProgram{}
	runs := realPrograms{at: "c0ffee", programs: program.Programs{
		Trees: oneTree{},
		Exec:  func(proc.ExecRunner) proc.Runner { return red },
		Local: func(string, string, string, time.Duration) proc.Runner { return changedCheckout{} },
		Checkout: func(context.Context, string, string, string, string) (string, func(), error) {
			return "/checkout", func() {}, nil
		},
	}}

	h := newHarness(t)
	engine := h.engineWith(t, func(e *Engine) { e.deps.Commands = runs })
	file := writeFlow(t, bodyFlow("g = gate(name = \"check\", run = [\"make\"])\nif not g.passed:\n    fail(\"RED \" + g.report)\n"))

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "the program changed the commit or the files of its checkout")

	_, err = resumeAndJoin(t, engine, h.client(t, testVersion))

	require.ErrorContains(t, err, "RED", "the gate stays red")
	assert.EqualValues(t, 1, red.runs.Load(), "the program does not run again")
}
