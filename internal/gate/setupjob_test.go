package gate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// runJob runs a job text in a real shell and returns its log and its exit code.
func runJob(t *testing.T, command string) (string, int) {
	t.Helper()

	job := exec.CommandContext(t.Context(), "sh", "-c", command) //nolint:gosec // the job text under test
	job.Env = []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin", "HOME=" + t.TempDir()}

	out, err := job.CombinedOutput()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode()
	}

	require.NoError(t, err, string(out))

	return string(out), 0
}

func TestSetup_AJobThatCannotCheckOutTheHeadRunsNoStepAndFails(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	missing := strings.Repeat("0123456789", 4)
	projects := map[string]func(ran string) model.Project{
		"one_report_step":  func(ran string) model.Project { return stepList(reportStep(ran)) },
		"report_then_lint": func(ran string) model.Project { return stepList(reportStep(ran), lintStep(ran)) },
		"lint_then_report": func(ran string) model.Project { return stepList(lintStep(ran), reportStep(ran)) },
		"gate_with_report": func(ran string) model.Project {
			return model.Project{Name: "demo", Gate: reportStep(ran).Command, TestReport: "r/*.xml"}
		},
		"one_step_no_report": func(ran string) model.Project { return stepList(lintStep(ran)) },
	}

	sources := map[string]struct{ url, head string }{
		"the head is not on the clone source": {url: repo, head: missing},
		"the clone fails":                     {url: filepath.Join(repo, "nowhere"), head: head},
	}

	for failure, source := range sources {
		for name, project := range projects {
			t.Run(failure+"/"+name, func(t *testing.T) {
				t.Parallel()

				ran := filepath.Join(t.TempDir(), "ran")
				clone := t.TempDir() + "/beehest-gate-demo-" + source.head
				log, code := runJob(t, hostCommand(project(ran), nil, jobSource{from: source.url, cloneURL: source.url}, source.head, clone, "main", tip))

				assert.NotZero(t, code, log)
				assert.NoFileExists(t, ran, log)
			})
		}
	}
}

// reportStep is a step that leaves the file ran and writes a report of one test case.
func reportStep(ran string) model.GateSpec {
	return model.GateSpec{Name: "unit", Command: "touch " + ran + ` && mkdir -p r && echo '<testsuite><testcase name="a"/></testsuite>' > r/u.xml`, Report: "r/*.xml"}
}

// lintStep is a step with no report that leaves the file ran.
func lintStep(ran string) model.GateSpec {
	return model.GateSpec{Name: "lint", Command: "touch " + ran}
}

// weakenedProgram commits a gate program that fails on main, and a head whose program leaves a file, puts the program of main back and passes.
// It returns the repository, the base, the head and the file that the program of the head leaves.
func weakenedProgram(t *testing.T) (repo, base, head, ran string) {
	t.Helper()

	repo, _, _ = stepsRepo(t)
	ran = filepath.Join(t.TempDir(), "head-program-ran")
	git := func(args ...string) string {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}
	commit := func(text string) string {
		require.NoError(t, os.WriteFile(filepath.Join(repo, "gate.sh"), []byte(text), 0o600))
		git("add", "gate.sh")
		git("commit", "-q", "-m", "gate")

		return git("rev-parse", "HEAD")
	}

	git("checkout", "-q", "main")
	base = commit("exit 1\n")
	git("checkout", "-q", "-b", "weaken")
	head = commit("touch " + ran + "; git show HEAD~1:gate.sh > gate.sh; exit 0\n")

	return repo, base, head, ran
}

func TestSetup_TheGateProgramOfAHeadThatChangedItNeverRuns(t *testing.T) {
	t.Parallel()

	repo, base, head, ran := weakenedProgram(t)
	project := stepList(model.GateSpec{Name: "unit", Command: `sh gate.sh && mkdir -p r && echo '<testsuite><testcase name="a"/></testsuite>' > r/u.xml`, Report: "r/*.xml"})
	project.GateProgram = []string{"gate.sh"}
	src := jobSource{from: repo, cloneURL: repo}

	for name, text := range map[string]func(clone string) string{
		"a build host": func(clone string) string { return hostCommand(project, nil, src, head, clone, "main", base) },
		"this machine": func(clone string) string { return jobCommand(project, nil, src, head, clone, "", base) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			log, code := runJob(t, text(t.TempDir()+"/beehest-gate-demo-"+head))

			assert.NotZero(t, code, log)
			assert.NoFileExists(t, ran, log)
		})
	}
}

func TestCounts_AGreenLocalGateWithAGateProgramShowsItsCounts(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	item := filepath.Join(t.TempDir(), "item")
	shIn(t, repo, "git worktree add -q --detach "+item+" feature")

	project := stepList(model.GateSpec{Name: "unit", Command: `mkdir -p r && echo '<testsuite><testcase name="a"/></testsuite>' > r/u.xml`, Report: "r/*.xml"})
	project.BuildHost = config.LocalHost
	project.GateProgram = []string{"a.txt.gate"}

	result, err := localProgramGate(t, item).Run(t.Context(), Request{Project: project, Dir: item, CloneURL: repo, BaseSHA: tip})

	require.NoError(t, err)
	require.True(t, result.Passed, result.Report)
	require.Len(t, result.Steps, 1)
	assert.Equal(t, &TestCount{Ran: 1}, result.Steps[0].Tests)
}
