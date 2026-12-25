package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

const passingReport = `<testsuite tests="1" failures="0"><testcase name="a"/></testsuite>`

// reportGate returns a gate whose command runs under a fake enforcer that calls write in the copy of the work folder, and the project that it judges.
func reportGate(t *testing.T, pattern string, write func(dir string)) (gate.Gate, model.Project, *fakeEnforcer) {
	t.Helper()

	fake := &fakeEnforcer{during: write}
	box := sandboxFor(t, fake, nil)

	found := box.Projects["p"]
	found.TestReport = pattern
	box.Projects["p"] = found

	tree := func(context.Context, string) (gate.State, error) {
		return gate.State{Head: "h", Tree: "t", Clean: true}, nil
	}
	shell := projectGate{projects: box.Projects, sandbox: box, programs: program.Programs{}}.shellFor("p")

	return gate.New(shell, tree, nil), found.Project, fake
}

func writeReport(t *testing.T, dir, name, text string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
}

func TestGateSandbox_ASandboxedGateThatWritesItsTestReportPassesWhenTheTestsPass(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) { writeReport(t, dir, "reports/junit.xml", passingReport) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.True(t, result.Passed, result.Report)
	assert.FileExists(t, filepath.Join(repo, "reports", "junit.xml"), "the report is where the gate reads it")
}

func TestGateSandbox_ASandboxedGateStillFailsWhenItsReportHoldsAFailedTest(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	failing := `<testsuite tests="1" failures="1"><testcase name="a"><failure/></testcase></testsuite>`
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) { writeReport(t, dir, "reports/junit.xml", failing) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "1 failed of 1 tests")
}

func TestGateSandbox_EveryReportThatTheGlobMatchesIsCarriedAndNoOtherFileIs(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/a.xml", passingReport)
		writeReport(t, dir, "reports/b.xml", passingReport)
		writeReport(t, dir, "reports/a.xml.bak", passingReport)
		writeReport(t, dir, "reports/sub/c.xml", passingReport)
		writeReport(t, dir, "build/d.xml", passingReport)
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.True(t, result.Passed, result.Report)
	assert.Equal(t, []string{"a.xml", "b.xml"}, entriesOf(t, filepath.Join(repo, "reports")))
	assert.NoDirExists(t, filepath.Join(repo, "build"))
}

func TestGateSandbox_ATestReportOutsideTheWorkFolderIsRefusedAndRunsNoCommand(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"../reports/*.xml", "/tmp/*.xml", "reports/../../x.xml"} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()

			repo := repoWithCommit(t)
			g, project, fake := reportGate(t, pattern, func(string) {})

			result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

			require.NoError(t, err)
			assert.False(t, result.Passed)
			assert.Nil(t, fake.argv, "the command did not run")
			assert.Contains(t, result.Report, "is not inside the work folder")
		})
	}
}

func TestGateSandbox_ATestReportGlobThatIsNotValidIsRefusedAndRunsNoCommand(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, fake := reportGate(t, "reports/[", func(string) {})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Nil(t, fake.argv)
	assert.Contains(t, result.Report, "read the report globs")
}

func TestGateSandbox_AReportOfAFailedCommandIsNotCarriedToTheRealFolder(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, fake := reportGate(t, "reports/*.xml", func(dir string) { writeReport(t, dir, "reports/junit.xml", passingReport) })
	fake.code = 2

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.NoFileExists(t, filepath.Join(repo, "reports", "junit.xml"))
}

func TestGateSandbox_AReportThatTheCommandLeftUnchangedIsNotCarried(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	writeReport(t, repo, "reports/old.xml", passingReport)
	runGit(t, repo, "add", "reports/old.xml")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "track a report")

	old := filepath.Join(repo, "reports", "old.xml")
	stale := evaluatedTime(t, old)
	g, project, _ := reportGate(t, "reports/*.xml", func(string) {})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed, "a stale report is no result")
	assert.Equal(t, stale, evaluatedTime(t, old), "the real file is not rewritten")
}

func evaluatedTime(t *testing.T, file string) string {
	t.Helper()

	info, err := os.Stat(file)
	require.NoError(t, err)

	return info.ModTime().String()
}

func TestGateSandbox_ALinkInTheCopyThatPointsOutsideIsNotFollowed(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	writeReport(t, outside, "secret.xml", passingReport)

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "reports"), 0o750))
		require.NoError(t, os.Symlink(filepath.Join(outside, "secret.xml"), filepath.Join(dir, "reports", "link.xml")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed, "a link to a file outside the work folder is no report")
	assert.NoFileExists(t, filepath.Join(repo, "reports", "link.xml"))
}

func TestGateSandbox_AHardLinkInTheCopyToAFileOutsideIsNotCarried(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	writeReport(t, outside, "secret.xml", "SECRET")

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "reports"), 0o750))
		require.NoError(t, os.Link(filepath.Join(outside, "secret.xml"), filepath.Join(dir, "reports", "a.xml")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "not a plain file with one name")
	assert.NoFileExists(t, filepath.Join(repo, "reports", "a.xml"))
}

func TestGateSandbox_AReportBelowALinkToAFolderInTheCopyIsNotCarried(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "real/a.xml", passingReport)
		require.NoError(t, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "reports")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.NoDirExists(t, filepath.Join(repo, "reports"))
	assert.NoDirExists(t, filepath.Join(repo, "real"))
}

func TestGateSandbox_AReportThatIsALinkInsideTheCopyOrAFolderIsNotCarried(t *testing.T) {
	t.Parallel()

	cases := map[string]func(t *testing.T, dir string){
		"a link to a file in the copy": func(t *testing.T, dir string) {
			t.Helper()
			writeReport(t, dir, "real/x.xml", passingReport)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "reports"), 0o750))
			require.NoError(t, os.Symlink(filepath.Join(dir, "real", "x.xml"), filepath.Join(dir, "reports", "a.xml")))
		},
		"a folder that the glob matches": func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "reports", "a.xml"), 0o750))
		},
	}

	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo := repoWithCommit(t)
			g, project, _ := reportGate(t, "reports/*.xml", func(dir string) { plant(t, dir) })

			result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

			require.NoError(t, err)
			assert.False(t, result.Passed)
			assert.Contains(t, result.Report, "not a plain file with one name")
			assert.NoFileExists(t, filepath.Join(repo, "reports", "a.xml"))
		})
	}
}

func TestGateSandbox_ATrackedFileThatTheGlobMatchesIsNeverRewrittenInTheRealFolder(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	writeReport(t, repo, "package.json", `{"name":"x"}`)
	runGit(t, repo, "add", "package.json")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "track package.json")

	g, project, _ := reportGate(t, "*.json", func(dir string) { writeReport(t, dir, "package.json", `{"name":"planted"}`) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed, "a tracked file is no report")

	data, err := os.ReadFile(filepath.Join(repo, "package.json")) //nolint:gosec // the path is in the folder of the test
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"x"}`, string(data))
}

func TestGateSandbox_ACommandCallInAGitFolderIsNeitherRefusedNorCarried(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"../x/*.xml", "reports/*.xml"} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()

			repo := repoWithCommit(t)
			fake := &fakeEnforcer{during: func(dir string) { writeReport(t, dir, "reports/junit.xml", passingReport) }}
			box := sandboxFor(t, fake, nil)

			found := box.Projects["p"]
			found.TestReport = pattern
			box.Projects["p"] = found

			out, code := box.Run(t.Context(), "p", repo, []string{"true"}, nil, 0)

			assert.Zero(t, code, out)
			assert.Equal(t, []string{"true"}, fake.argv, "the command ran")
			assert.NoDirExists(t, filepath.Join(repo, "reports"), "nothing is carried for a command call")
		})
	}
}

func TestGateSandbox_AFolderLinkInTheCopyThatPointsOutsideIsNotFollowed(t *testing.T) {
	t.Parallel()

	outside := t.TempDir()
	writeReport(t, outside, "secret.xml", passingReport)

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "reports")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.NoDirExists(t, filepath.Join(repo, "reports"))
}

func TestGateSandbox_AReportThatCannotBeWrittenToTheRealFolderFailsTheGateAndSaysWhy(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	// The real folder holds a file where the report folder must go.
	writeReport(t, repo, "reports", "not a folder")
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/junit.xml", passingReport)
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "carry the test report reports/junit.xml to the work folder")
}

func TestGateSandbox_ACopyThatTheCommandRemovedFailsTheGateAndSaysWhy(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) { require.NoError(t, os.RemoveAll(dir)) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "open the work folder for the test report")
}

func TestGateSandbox_ARealFolderThatIsGoneFailsTheGateAndSaysWhy(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/junit.xml", passingReport)
		require.NoError(t, os.Rename(repo, repo+"-moved"))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "open the work folder for the test report")
}

func TestGateSandbox_AReportThatCannotBeReadInTheCopyFailsTheGateAndSaysWhy(t *testing.T) {
	t.Parallel()
	notRoot(t)

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/junit.xml", passingReport)
		require.NoError(t, os.Chmod(filepath.Join(dir, "reports", "junit.xml"), 0o000))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "carry the test report reports/junit.xml to the work folder")
}

func TestGateSandbox_AGateInAFolderWithNoGitWritesItsReportInPlaceAndCarriesNothing(t *testing.T) {
	t.Parallel()

	plain := t.TempDir()
	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) { writeReport(t, dir, "reports/junit.xml", passingReport) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: plain})

	require.NoError(t, err)
	assert.True(t, result.Passed, result.Report)
}

func TestGateSandbox_ASandboxedGateThatWritesNoReportStillFailsForTheMissingReport(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	g, project, _ := reportGate(t, "reports/*.xml", func(string) {})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "no file matches the test_report glob")
}

func TestReportCarry_ACommandThatExitedZeroWithAReportThatCannotBeCarriedGivesTheSandboxFailureCode(t *testing.T) {
	t.Parallel()

	copied := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(copied, "reports"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(copied, "reports", "a.xml"), []byte(passingReport), 0o600))

	carry := reportCarry{patterns: []string{"reports/*.xml"}, from: copied, to: filepath.Join(t.TempDir(), "gone")}

	out, code := carry.settle("ran\n", 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "beehest sandbox: open the work folder for the test report")
}

func TestReportCarry_EveryReportGlobOfTheProjectCarriesItsNewFilesAndAFileOfNoGlobStaysBehind(t *testing.T) {
	t.Parallel()

	copied, target := t.TempDir(), t.TempDir()
	carry, err := startCarry([]string{"reports/*.xml", "out/*.xml"}, copied, target)
	require.NoError(t, err)

	for _, name := range []string{"reports/a.xml", "out/b.xml", "other/c.xml"} {
		require.NoError(t, os.MkdirAll(filepath.Join(copied, filepath.Dir(name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(copied, name), []byte(passingReport), 0o600))
	}

	out, code := carry.settle("ran\n", 0)

	assert.Equal(t, "ran\n", out)
	assert.Equal(t, 0, code)
	assert.FileExists(t, filepath.Join(target, "reports", "a.xml"))
	assert.FileExists(t, filepath.Join(target, "out", "b.xml"))
	assert.NoFileExists(t, filepath.Join(target, "other", "c.xml"))
}

func TestReportCarry_AReportGlobAfterTheFirstThatIsOutsideTheWorkFolderIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	for _, outside := range []string{"../x/*.xml", "/tmp/*.xml", "out/../../y.xml"} {
		t.Run(outside, func(t *testing.T) {
			t.Parallel()

			_, err := startCarry([]string{"reports/*.xml", outside}, t.TempDir(), t.TempDir())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not inside the work folder")
			assert.Contains(t, err.Error(), `"`+outside+`"`)
		})
	}
}

func TestGateSandbox_ALinkInTheWorkFolderAtTheNameOfAReportIsReplacedAndItsTargetStays(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	writeReport(t, repo, "kept.txt", "kept")

	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/a.xml", passingReport)
		require.NoError(t, os.MkdirAll(filepath.Join(repo, "reports"), 0o750))
		require.NoError(t, os.Symlink(filepath.Join("..", "kept.txt"), filepath.Join(repo, "reports", "a.xml")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.True(t, result.Passed, result.Report)
	assertText(t, "kept", filepath.Join(repo, "kept.txt"))
	assertText(t, passingReport, filepath.Join(repo, "reports", "a.xml"))
}

func TestGateSandbox_AReportBelowALinkInTheWorkFolderIsNotCarried(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	writeReport(t, repo, "real/kept.txt", "kept")

	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/a.xml", passingReport)
		require.NoError(t, os.Symlink("real", filepath.Join(repo, "reports")))
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "not a plain file with one name")
	assert.NoFileExists(t, filepath.Join(repo, "real", "a.xml"))
}

func TestGateSandbox_AReportThatTheWorkFolderDoesNotTakeFailsTheGateAndSaysWhy(t *testing.T) {
	t.Parallel()
	notRoot(t)

	repo := repoWithCommit(t)
	reports := filepath.Join(repo, "reports")

	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/a.xml", passingReport)
		require.NoError(t, os.Mkdir(reports, 0o700))
		require.NoError(t, exectest.ChmodFolder(reports, 0o500))
	})

	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(reports, 0o700)) })

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assert.Contains(t, result.Report, "carry the test report reports/a.xml to the work folder")
	assert.NoFileExists(t, filepath.Join(reports, "a.xml"))
}

func TestGateSandbox_AFolderInTheWorkFolderAtTheNameOfAReportFailsTheGate(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)

	g, project, _ := reportGate(t, "reports/*.xml", func(dir string) {
		writeReport(t, dir, "reports/a.xml", passingReport)
		writeReport(t, repo, "reports/a.xml/inside", "kept")
	})

	result, err := g.Run(t.Context(), gate.Request{Project: project, Dir: repo})

	require.NoError(t, err)
	assert.False(t, result.Passed)
	assertText(t, "kept", filepath.Join(repo, "reports", "a.xml", "inside"))
}

func assertText(t *testing.T, want, path string) {
	t.Helper()

	text, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	assert.Equal(t, want, string(text))
}
