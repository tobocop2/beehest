package gomod_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// zipLine and modLine are the two go.sum lines of the one module that the go.mod below requires.
	zipLine = "example.com/dep v1.0.0 h1:x=\n"
	modLine = "example.com/dep v1.0.0/go.mod h1:y=\n"
	// extraLine is a line that go mod download all adds and no build reads.
	extraLine = "example.com/extra v1.0.0 h1:e=\n"
	// addExtra and addZip make the fake go add that line to the go.sum of the folder it runs in.
	addExtra = `echo 'example.com/extra v1.0.0 h1:e=' >> go.sum`
	addZip   = `echo 'example.com/dep v1.0.0 h1:x=' >> go.sum`
	// requireDep is the arguments of the explicit download of the requirement list: the modules come after --, so none reads as a flag.
	requireDep = "mod download -- example.com/dep@v1.0.0"
)

// detectRig is a rig over a module with one requirement, the go line and the go.sum text it gets, and a fake go that runs the case script for each call
// that is not an edit. A go.sum text of "" is no go.sum file.
func detectRig(t *testing.T, goLine, sum, script string) rig {
	t.Helper()

	r := newRig(t, script)
	write(t, filepath.Join(r.work, "go.mod"), "module example.com/p\n\n"+goLine+"\n\nrequire example.com/dep v1.0.0\n")

	if sum != "" {
		write(t, filepath.Join(r.work, "go.sum"), sum)
	}

	return r
}

// sumOf returns the text of the go.sum of the worktree after the fill.
func sumOf(t *testing.T, r rig) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(r.work, "go.sum"))
	require.NoError(t, err)

	return string(data)
}

func TestFill_ATidyGoSumIsLeftByteIdentical(t *testing.T) {
	t.Parallel()

	// Only the download of all adds a line; neither detection call changes its copy, so the build needs no line that the file lacks.
	script := `case "$*" in "mod download all") ` + addExtra + ` ;; esac`

	for _, directive := range []string{"go 1.17", "go 1.21", "go 1.22.3"} {
		t.Run(directive, func(t *testing.T) {
			t.Parallel()

			r := detectRig(t, directive, zipLine+modLine, script)
			before, err := os.Stat(filepath.Join(r.work, "go.sum"))
			require.NoError(t, err)

			cache, note := r.filler.Fill(t.Context(), "proj", r.work)

			assert.Empty(t, note)
			assert.NotEmpty(t, cache)
			assert.Equal(t, zipLine+modLine, sumOf(t, r))
			after, err := os.Stat(filepath.Join(r.work, "go.sum"))
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, after), "the go.sum file is the same file")
			assert.NoFileExists(t, filepath.Join(r.work, "go.sum.beehest"))
			assert.Len(t, r.detections(t), 2, "the build was asked")
		})
	}
}

func TestFill_ATidyGoSumOfAModuleBefore117GainsTheLinesOfAllAsAtTheBase(t *testing.T) {
	t.Parallel()

	// Before Go 1.17 the build list is the whole graph, so no detection runs: the folder gets what all wrote, as before. A go.mod with no go line reads as 1.16.
	for name, directive := range map[string]string{"go 1.16": "go 1.16", "no go line": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := detectRig(t, directive, zipLine+modLine, `case "$*" in "mod download all") `+addExtra+` ;; esac`)

			_, note := r.filler.Fill(t.Context(), "proj", r.work)

			assert.Empty(t, note)
			assert.Equal(t, zipLine+modLine+extraLine, sumOf(t, r))
			assert.Empty(t, r.detections(t), "no detection ran")
		})
	}
}

func TestFill_AMissingGoModLineIsWrittenBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	// The plain download adds the go.mod line to its copy. The explicit download adds nothing. The folder gets the go.sum of the copy of all, extra line included.
	script := `case "$*" in "mod download all") echo 'example.com/dep v1.0.0/go.mod h1:y=' >> go.sum; ` + addExtra + ` ;; "mod download") echo 'example.com/dep v1.0.0/go.mod h1:y=' >> go.sum ;; esac`
	r := detectRig(t, "go 1.21", zipLine, script)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.Equal(t, zipLine+modLine+extraLine, sumOf(t, r))
}

func TestFill_AMissingZipLineIsWrittenBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	// The explicit download names the requirement and adds the zip line to its copy. The plain download adds nothing, as Go does for a zip line.
	script := `case "$*" in "mod download all") ` + addZip + `; ` + addExtra + ` ;; "` + requireDep + `") ` + addZip + ` ;; esac`
	r := detectRig(t, "go 1.21", modLine, script)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.Equal(t, modLine+zipLine+extraLine, sumOf(t, r))
}

func TestFill_AMissingZipLineOfATransitiveModuleOfAGo116ModuleIsWrittenBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	// Neither detection call could see this line: only all adds it. Before Go 1.17 the rule is the one of the base.
	r := detectRig(t, "go 1.16", modLine, `case "$*" in "mod download all") `+addZip+` ;; esac`)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.Equal(t, modLine+zipLine, sumOf(t, r))
}

func TestFill_ANewGoSumIsWrittenBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	// There is no go.sum. The plain download makes one in its copy, so the folder gets the go.sum of the copy of all.
	script := `case "$*" in "mod download all") ` + addZip + `; ` + addExtra + ` ;; "mod download") ` + addZip + ` ;; esac`
	r := detectRig(t, "go 1.21", "", script)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.Equal(t, zipLine+extraLine, sumOf(t, r))
}

func TestFill_AModuleWithNoGoSumThatNoDetectionCreatesGetsNoGoSum(t *testing.T) {
	t.Parallel()

	r := detectRig(t, "go 1.21", "", `case "$*" in "mod download all") `+addExtra+` ;; esac`)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.NoFileExists(t, filepath.Join(r.work, "go.sum"))
	assert.NoFileExists(t, filepath.Join(r.work, "go.sum.beehest"))
}

func TestFill_AWorkspaceIsWrittenBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	r := newRig(t, `case "$*" in "mod download all") `+addExtra+` ;; esac`)
	write(t, filepath.Join(r.work, "go.work"), "go 1.22\n\nuse ./a\n")
	write(t, filepath.Join(r.work, "a", "go.mod"), "module example.com/a\n\ngo 1.22\n")

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	assert.Empty(t, note)
	assert.Equal(t, extraLine, sumOf(t, r))
	assert.Empty(t, r.detections(t), "no detection ran")
}

func TestFill_TheDetectionRunsOnACopyAfterTheDownloadOfAll(t *testing.T) {
	t.Parallel()

	r := detectRig(t, "go 1.21", zipLine+modLine, `true`)

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	require.Empty(t, note)

	var downloads []invocation

	for _, call := range r.invocations(t) {
		if strings.HasPrefix(call.args, "mod download") {
			downloads = append(downloads, call)
		}
	}

	require.Len(t, downloads, 3)
	assert.Equal(t, "mod download all", downloads[0].args, "the cache is filled first")
	assert.Equal(t, requireDep, downloads[1].args, "the explicit download names each requirement")
	assert.Equal(t, "mod download", downloads[2].args)
	assert.Equal(t, "-mod=readonly", downloads[1].env["GOFLAGS"])
	assert.Equal(t, "-mod=mod", downloads[2].env["GOFLAGS"], "the plain download adds a missing go.mod line only in this mode")

	folders := map[string]bool{}

	for _, call := range downloads {
		assert.NotEqual(t, r.work, call.env["DIR"], "go never runs in the files the agent wrote")
		assert.Equal(t, filepath.Dir(downloads[0].env["DIR"]), filepath.Dir(call.env["DIR"]), "each copy is in the folder of the download")
		folders[call.env["DIR"]] = true
	}

	assert.Len(t, folders, 3, "the download of all and each detection call run in their own copy")
}

func TestFill_ADetectionThatFailsWritesBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	for name, failing := range map[string]string{"explicit": requireDep, "plain": "mod download"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			script := `case "$*" in "mod download all") ` + addExtra + ` ;; "` + failing + `") echo "go: boom" >&2; exit 1 ;; esac`
			r := detectRig(t, "go 1.21", zipLine+modLine, script)

			_, note := r.filler.Fill(t.Context(), "proj", r.work)

			assert.Empty(t, note, "the detection adds no note")
			assert.Equal(t, zipLine+modLine+extraLine, sumOf(t, r))
		})
	}
}

func TestFill_ASpareCopyThatCannotBeMadeStillDownloadsAllAndWritesBackAsAtTheBase(t *testing.T) {
	t.Parallel()

	// A file at the name of a spare copy stops that copy. The download of all still runs, and no detection runs.
	for _, folder := range []string{"detect-explicit", "detect-plain"} {
		t.Run(folder, func(t *testing.T) {
			t.Parallel()

			r := detectRig(t, "go 1.21", zipLine+modLine, addExtra)
			write(t, filepath.Join(filepath.Dir(r.calls), "hook"), `case "$1 $2" in "mod edit") : > "$(dirname "$(pwd -P)")/`+folder+`" ;; esac`)

			cache, note := r.filler.Fill(t.Context(), "proj", r.work)

			assert.NotEmpty(t, cache)
			assert.Empty(t, note, "the failed copy adds no note")
			assert.Len(t, r.downloads(t), 1, "the download of all ran")
			assert.Empty(t, r.detections(t), "no detection ran")
			assert.Equal(t, zipLine+modLine+extraLine, sumOf(t, r))
		})
	}
}

func TestFill_ASpareCopyHoldsTheModuleFilesOfTheEngineCopyAndNothingOfTheWorktree(t *testing.T) {
	t.Parallel()

	// Each detection call lists the folder it runs in. The worktree also holds a source file and a note that the agent wrote.
	script := `case "$*" in "mod download all") ` + addExtra + ` ;; *) { ls -A; echo --; } >> "$(dirname "$0")/listing" ;; esac`
	r := detectRig(t, "go 1.21", zipLine+modLine, script)
	write(t, filepath.Join(r.work, "main.go"), "package p\n")
	write(t, filepath.Join(r.work, "notes.txt"), "agent notes\n")

	_, note := r.filler.Fill(t.Context(), "proj", r.work)

	require.Empty(t, note)

	listing, err := os.ReadFile(filepath.Join(filepath.Dir(r.calls), "listing"))
	require.NoError(t, err)
	assert.Equal(t, "go.mod\ngo.sum\n--\ngo.mod\ngo.sum\n--\n", string(listing), "each spare copy holds go.mod and go.sum only")
}
