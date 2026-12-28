package cli_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

var anaNote = model.DrainNote{Since: time.Date(2026, time.December, 27, 9, 10, 0, 0, time.UTC), By: "ana@desk", Reason: "kernel update"}

// fakeDrains answers the host commands with its results and records the calls.
type fakeDrains struct {
	results []cli.DrainResult
	err     error
	calls   []string
}

func (f *fakeDrains) Drain(_ context.Context, cfg config.Config, host, reason string) ([]cli.DrainResult, error) {
	f.calls = append(f.calls, "drain "+host+" "+reason+" "+cfg.Projects["p"].Name)

	return f.results, f.err
}

func (f *fakeDrains) Resume(_ context.Context, _ config.Config, host string) ([]cli.DrainResult, error) {
	f.calls = append(f.calls, "resume "+host)

	return f.results, f.err
}

// runHost runs a host command in a build that has no engine and no store.
func runHost(t *testing.T, drains cli.HostDrains, dir string, args ...string) (code int, stdout, stderr string) {
	t.Helper()

	var out, problem bytes.Buffer

	info := cli.BuildInfo{Version: "v9", Modules: modules(), Registry: registry(), Hosts: drains}
	code = cli.Execute(t.Context(), append([]string{"host"}, append(args, "--config", dir)...), info, map[string]string{stateDirVariable: "/dev/null/state"}, &out, &problem)

	return code, out.String(), problem.String()
}

func TestHostDrain_TheCommandNeedsNoStoreAndNoEngine(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{results: []cli.DrainResult{{Root: "/one", Note: anaNote}}}

	code, stdout, stderr := runHost(t, drains, newRig(t).dir, "drain", "box", "--reason", "kernel update")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box is drained. Its running jobs end, and no new job starts. To take jobs again, run `beehest host resume box`.\n", stdout)
	assert.Equal(t, []string{"drain box kernel update p"}, drains.calls)
}

func TestHostDrain_ASecondDrainSaysWhoDrainedTheHost(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{results: []cli.DrainResult{{Root: "/one", Drained: true, Note: anaNote}}}

	code, stdout, stderr := runHost(t, drains, newRig(t).dir, "drain", "box")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box is already drained by ana@desk since 2026-12-27 09:10 UTC: \"kernel update\".\n", stdout)
}

func TestHostDrain_ResumeSaysWhoseDrainItEnded(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{results: []cli.DrainResult{{Root: "/one", Drained: true, Note: anaNote}}}
	dir := newRig(t).dir

	code, stdout, stderr := runHost(t, drains, dir, "resume", "box")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box takes jobs again. It was drained by ana@desk since 2026-12-27 09:10 UTC: \"kernel update\".\n", stdout)

	drains.results = []cli.DrainResult{{Root: "/one"}}

	code, stdout, stderr = runHost(t, drains, dir, "resume", "box")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box is not drained.\n", stdout)
}

func TestHostDrain_ANoteThatCannotBeReadIsSaidAndTheChangeCounts(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{results: []cli.DrainResult{{Root: "/one", NoteErr: errFake}}}
	dir := newRig(t).dir

	code, stdout, stderr := runHost(t, drains, dir, "drain", "box")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box is drained, but its note cannot be read: fake failure\n", stdout)

	code, stdout, stderr = runHost(t, drains, dir, "resume", "box")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "The host box takes jobs again. The note of its drain cannot be read: fake failure\n", stdout)
}

func TestHostDrain_AFailureInOneWorkRootNamesEachRootAndGivesExit1(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{results: []cli.DrainResult{{Root: "/one", Err: errFake}, {Root: "/two", Note: anaNote}}}

	code, stdout, stderr := runHost(t, drains, newRig(t).dir, "drain", "box")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "The host box (work root /two) is drained.")
	assert.Contains(t, stderr, "The host box (work root /one) did not change: fake failure")
}

func TestHostDrain_ARefusalIsAnError(t *testing.T) {
	t.Parallel()

	code, stdout, stderr := runHost(t, &fakeDrains{err: errFake}, newRig(t).dir, "drain", "box")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "fake failure")
}

func TestHostDrain_AReasonThatIsNotOneShortLineIsRefused(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"two\nlines", "a\rb", strings.Repeat("a", 201)} {
		drains := &fakeDrains{}

		code, _, stderr := runHost(t, drains, newRig(t).dir, "drain", "box", "--reason", reason)

		assert.Equal(t, 1, code)
		assert.Contains(t, stderr, "--reason takes one line of at most 200 bytes")
		assert.Empty(t, drains.calls)
	}

	code, _, stderr := runHost(t, &fakeDrains{}, newRig(t).dir, "drain", "box", "--reason", strings.Repeat("a", 200))
	assert.Equal(t, 0, code, stderr)
}

func TestHostDrain_AConfigWithAProblemDrainsNothing(t *testing.T) {
	t.Parallel()

	drains := &fakeDrains{}
	dir := newRig(t).dir
	writeConfig(t, dir, "projects/q.star", "project(nothing = 1)\n")

	code, _, stderr := runHost(t, drains, dir, "resume", "box")

	assert.NotZero(t, code)
	assert.Contains(t, stderr, "nothing")
	assert.Empty(t, drains.calls)
}

func TestHostDrain_AConfigFolderThatCannotBeNamedDrainsNothing(t *testing.T) {
	t.Setenv("HOME", "")

	drains := &fakeDrains{}

	code, _, stderr := runHost(t, drains, "~/config", "drain", "box")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "Set HOME")
	assert.Empty(t, drains.calls)
}

func TestHostDrain_ABuildWithNoDrainsHasNoHostCommand(t *testing.T) {
	t.Parallel()

	code, _, stderr := runHost(t, nil, newRig(t).dir, "drain", "box")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "unknown")
}
