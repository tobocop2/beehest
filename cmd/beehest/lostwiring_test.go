package main

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// engineLog is the logger of an engine that is bound to the table, and the text that it holds.
func engineLog() (*runLog, *bytes.Buffer) {
	text, log := &bytes.Buffer{}, &runLog{out: &bytes.Buffer{}}
	log.use(slog.New(slog.NewTextHandler(text, nil)))

	return log, text
}

func TestSlurmBuild_TheHostWritesItsLostWarningsToTheLogOfTheRun(t *testing.T) {
	t.Parallel()

	head := &proctest.Scripted{}
	head.Plan("/home/lane\n", "pwd")
	head.Plan("COMPLETED\n", "squeue")
	log, text := engineLog()
	project := slurmProject()

	h, err := hostEntries(nil, nil, log, hosttest.Vanishing(head, "/home/lane/job"))[slurm.Name].build(project)
	require.NoError(t, err)

	_, err = h.Wait(t.Context(), "5-n")

	require.NoError(t, err)
	assert.Contains(t, text.String(), "repository=/home/lane/job/tree commit="+hosttest.VanishedCommit)
}

// vanishingSSH answers as the ssh of a login node whose one repository holds a commit at the first look only.
const vanishingSSH = `#!/bin/sh
words=$(printf '%s ' "$@" | tr -d "'")
case "$words" in
*"find -H"*) printf '/home/lane/job/tree/.git\\0' ;;
*refs/stash*|*"worktree list"*) ;;
*for-each-ref*) [ -e "$0.listed" ] || { : >"$0.listed"; printf 'commit\\t1111111111111111111111111111111111111111\\t\\t\\trefs/heads/main\\n'; } ;;
*--get-regexp*|*cat-file*|*"test -e"*) exit 1 ;;
*pwd*) echo /home/lane ;;
esac
`

const finishedSky = `#!/bin/sh
case "$1" in
status) echo '[{"name": "lane-host", "status": "UP", "cluster_hash": "h1"}]' ;;
queue) echo '{"lane-host": [{"job_id": 7, "job_name": "gate-n", "status": "SUCCEEDED", "log_path": "~/sky_logs/job"}]}' ;;
esac
`

func TestSkyPilotBuild_TheHostWritesItsLostWarningsToTheLogOfTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "sky"), finishedSky))
	require.NoError(t, exectest.Write(filepath.Join(bin, "ssh"), vanishingSSH))
	t.Setenv("PATH", bin+":"+testPath)

	log, text := engineLog()

	h, err := hostEntries(nil, nil, log, nil)[skypilot.Name].build(setupProject())
	require.NoError(t, err)

	_, err = h.Wait(t.Context(), model.JobID("h1:7-n"))

	require.NoError(t, err)
	assert.Contains(t, text.String(), "repository=/home/lane/job/tree commit="+hosttest.VanishedCommit)
}
