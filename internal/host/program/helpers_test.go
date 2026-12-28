package program

import (
	"context"
	"errors"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

var errFake = errors.New("fake failure")

// scripted is a proc.Runner that records its arguments and returns one result.
type scripted struct {
	result model.CommandResult
	args   *[]string
}

func (s scripted) Run(_ context.Context, args []string) model.CommandResult {
	if s.args != nil {
		*s.args = args
	}

	return s.result
}

// treeAt is the trees of the programs with one folder for every item.
type treeAt string

func (t treeAt) Path(context.Context, string, string) (string, error) { return string(t), nil }

func (t treeAt) Ensure(context.Context, string, string, string, string) (string, error) {
	return string(t), nil
}

// treeFails is the trees of the programs that find nothing and make nothing.
type treeFails struct{}

func (treeFails) Path(context.Context, string, string) (string, error) { return "", errFake }

func (treeFails) Ensure(context.Context, string, string, string, string) (string, error) {
	return "", errFake
}

// goneTree is a worktree that someone removed: Path finds no folder, and Ensure makes the worktree again in dir and keeps the start it was asked for.
type goneTree struct {
	dir    string
	starts *[]string
}

func (goneTree) Path(context.Context, string, string) (string, error) { return "", nil }

func (t goneTree) Ensure(_ context.Context, _, _, start, _ string) (string, error) {
	*t.starts = append(*t.starts, start)

	return t.dir, nil
}

// fakeHost is a host.Host that records the job and ends it in one state.
type fakeHost struct {
	host.Host

	state     model.JobState
	submitErr error
	waitErr   error
	spec      model.JobSpec
	log       string
	// waitPlace is the place that the context of the last Wait carried.
	waitPlace uint
	// canceled holds the jobs that Cancel got under a context that still lives. cancelErr is what Cancel returns.
	canceled  []model.JobID
	cancelErr error
}

func (f *fakeHost) Cancel(ctx context.Context, id model.JobID) error {
	if ctx.Err() == nil {
		f.canceled = append(f.canceled, id)
	}

	return f.cancelErr
}

func (*fakeHost) WorkRoot(context.Context) (string, error) { return "/home/ob", nil }

// Log gives no log: a test that sets log gets it.
func (f *fakeHost) Log(context.Context, model.JobID) (string, error) {
	if f.log == "" {
		return "", errFake
	}

	return f.log, nil
}

func (f *fakeHost) Submit(_ context.Context, spec model.JobSpec) (model.JobID, error) {
	f.spec = spec

	return "job-1", f.submitErr
}

func (f *fakeHost) Wait(ctx context.Context, _ model.JobID) (model.JobState, error) {
	f.waitPlace = host.Place(ctx)

	return f.state, f.waitErr
}

// hostOf returns the hosts function of a Programs whose every cluster is h.
func hostOf(h host.Host) func(string, string) (host.Host, error) {
	return func(string, string) (host.Host, error) { return h, nil }
}

// noHost is the hosts function of a Programs whose hosts cannot be built.
func noHost(string, string) (host.Host, error) { return nil, errFake }

// execAs returns the exec function of a Programs that records the spec of the program and answers with result.
func execAs(spec *proc.ExecRunner, result model.CommandResult) func(proc.ExecRunner) proc.Runner {
	return func(s proc.ExecRunner) proc.Runner {
		*spec = s

		return scripted{result: result, args: new([]string)}
	}
}

// realExec runs the program of a request for real.
func realExec(spec proc.ExecRunner) proc.Runner { return spec }
