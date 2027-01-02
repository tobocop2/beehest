package program

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestKeptRed_AHostJobThatEndedRedKeepsItsResultWhenTheHostRefusesItsEnd(t *testing.T) {
	t.Parallel()

	const wait = "wait for the command of item 1 on the host: wait for job job-1: fake failure"

	for name, test := range map[string]struct {
		hosted  *fakeHost
		command bool
		stopped bool
		want    Output
		wantErr string
	}{
		"a red gate":                  {hosted: &fakeHost{state: model.JobFailed, log: "boom\n"}, want: Output{RC: 1, Stdout: "boom\nbeehest: the gate failed, and after it: " + wait + "\n", Printed: "boom\n"}},
		"a red gate with no log":      {hosted: &fakeHost{state: model.JobFailed}, want: Output{RC: 1, Stdout: "beehest: the gate failed, and after it: " + wait + "\n", Stderr: "beehest: the log of the host job could not be read: fake failure"}},
		"a red gate of a stopped run": {hosted: &fakeHost{state: model.JobFailed, log: "boom\n"}, stopped: true, want: Output{Printed: "boom\n"}, wantErr: wait},
		"a green gate":                {hosted: &fakeHost{state: model.JobSucceeded, log: "ok\n"}, wantErr: "the command ended as succeeded. The end of its log:\nok\n" + wait},
		"a gate that did not end":     {hosted: &fakeHost{state: model.JobLost}, wantErr: wait},
		"a red command":               {hosted: &fakeHost{state: model.JobFailed, log: "boom\n"}, command: true, wantErr: "the command ended as failed. The end of its log:\nboom\n" + wait},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			if test.stopped {
				stop()
			}

			test.hosted.waitErr = errFake

			got, err := Programs{Hosts: hostOf(test.hosted)}.Run(ctx, Request{Item: "1", Host: "h", Run: []string{"make"}, Gate: !test.command})

			assert.Equal(t, test.want, got)
			requireErrorText(t, err, test.wantErr)
		})
	}
}

// requireErrorText requires the whole text of err, or no error for an empty want.
func requireErrorText(t *testing.T, err error, want string) {
	t.Helper()

	if want == "" {
		require.NoError(t, err)

		return
	}

	require.EqualError(t, err, want)
}

func TestKeptRed_AGateAtACommitThatEndedRedKeepsItsResultWhateverItsCheckoutIs(t *testing.T) {
	t.Parallel()

	const changed = "the program changed the commit or the files of its checkout: item 1, commit c0ffee. A gate must leave its checkout as it is"

	for name, test := range map[string]struct {
		git  gitAnswers
		code int
		note string
	}{
		"red and a changed file":     {gitAnswers{head: "c0ffee", status: " M a.txt"}, 3, changed},
		"red and another commit":     {gitAnswers{head: "beef"}, 3, changed},
		"red and a git that fails":   {gitAnswers{head: "c0ffee", code: 1}, 3, "/checkout"},
		"red and the same checkout":  {gitAnswers{head: "c0ffee"}, 3, ""},
		"green and a changed file":   {gitAnswers{head: "c0ffee", status: " M a.txt"}, 0, changed},
		"green and a git that fails": {gitAnswers{head: "c0ffee", code: 1}, 0, "/checkout"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := gateAtCommit(t, test.git, test.code)

			if test.code == 0 {
				require.ErrorContains(t, err, test.note)
				assert.Zero(t, got.RC)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.code, got.RC)
			assert.Equal(t, "boom\n", got.Printed, "the line of beehest is not what the program printed")

			if test.note == "" {
				assert.Equal(t, "boom\n", got.Stdout)

				return
			}

			assert.Contains(t, got.Stdout, "boom\nbeehest: the gate failed, and after it: ")
			assert.Contains(t, got.Stdout, test.note)
		})
	}
}

// gateAtCommit runs a gate at the commit c0ffee whose program prints boom and ends with code. git answers the reads of the checkout.
func gateAtCommit(t *testing.T, git gitAnswers, code int) (Output, error) {
	t.Helper()

	var spec proc.ExecRunner

	runs := Programs{
		Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{Stdout: "boom\n", ExitCode: code}),
		Checkout: func(context.Context, string, string, string, string) (string, func(), error) {
			return "/checkout", func() {}, nil
		},
		Local: func(string, string, string, time.Duration) proc.Runner { return git },
	}

	return runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, Gate: true, At: "c0ffee"})
}

func TestKeptRed_AGateWhoseScopeCannotBeStoppedKeepsOnlyARedResult(t *testing.T) {
	t.Parallel()

	alive := fmt.Errorf("%w beehest-1: fake failure", proc.ErrScopeNotStopped)

	for name, test := range map[string]struct {
		setup   error
		code    int
		command bool
		want    Output
		wantErr string
	}{
		"a red gate":                {setup: alive, code: 3, want: Output{RC: 3, Stdout: "boom\nbeehest: the gate failed, and after it: " + alive.Error() + "\n", Printed: "boom\n"}},
		"a green gate":              {setup: alive, want: Output{Printed: "boom\n"}, wantErr: alive.Error()},
		"a red command":             {setup: alive, code: 3, command: true, wantErr: alive.Error()},
		"a gate that did not start": {setup: errFake, code: proc.ExitCapFailed, wantErr: errFake.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{Stdout: "boom\n", ExitCode: test.code, SetupErr: test.setup})}

			got, err := runs.Run(t.Context(), Request{Item: "1", Run: []string{"make"}, Gate: !test.command})

			assert.Equal(t, test.want, got)
			requireErrorText(t, err, test.wantErr)
		})
	}
}
