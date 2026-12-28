package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

var drainedAt = time.Date(2026, time.December, 27, 9, 10, 0, 0, time.UTC)

// drainRoots are the drain notes of the work roots of one fake host, and the roots that fail.
type drainRoots struct {
	notes map[string]model.DrainNote
	fails map[string]error
	// noteErr fails each read of a note.
	noteErr error
}

// rootHost is the fake host in one work root.
type rootHost struct {
	host.Host

	root  string
	roots *drainRoots
}

func (r rootHost) WorkRoot(context.Context) (string, error) {
	if r.root == "" {
		return "", errFake
	}

	return r.root, nil
}

func (r rootHost) Drain(_ context.Context, note model.DrainNote) error {
	if err := r.roots.fails[r.root]; err != nil {
		return err
	}

	if _, drained := r.roots.notes[r.root]; !drained {
		r.roots.notes[r.root] = note
	}

	return nil
}

func (r rootHost) Resume(context.Context) error {
	delete(r.roots.notes, r.root)

	return r.roots.fails[r.root]
}

func (r rootHost) DrainNote(context.Context) (model.DrainNote, bool, error) {
	note, drained := r.roots.notes[r.root]

	if r.roots.noteErr != nil {
		return model.DrainNote{}, false, r.roots.noteErr
	}

	return note, drained, nil
}

// drainsOver returns the drains of ana over fake hosts, and a config with one project for each work root of the host box.
func drainsOver(roots *drainRoots, workRoots ...string) (hostDrains, config.Config) {
	table := adapters{hosts: map[model.HostProvider]hostAdapter{ssh.Name: {build: func(project model.Project) (host.Host, error) {
		return rootHost{root: project.Repo, roots: roots}, nil
	}}}}
	cfg := config.Config{Projects: map[string]config.Project{}}

	for i, root := range workRoots {
		name := string(rune('a' + i))
		project := statusProject(name, ssh.Name, "box")
		project.Repo = root
		cfg.Projects[name] = project
	}

	return hostDrains{table: table, by: func() string { return "ana@desk" }, now: func() time.Time { return drainedAt }}, cfg
}

func newRoots() *drainRoots {
	return &drainRoots{notes: map[string]model.DrainNote{}, fails: map[string]error{}}
}

func TestHostDrain_TheCommandWritesEachWorkRootOfTheHost(t *testing.T) {
	t.Parallel()

	roots := newRoots()
	drains, cfg := drainsOver(roots, "/one", "/two", "/one")
	want := model.DrainNote{Since: drainedAt, By: "ana@desk", Reason: "kernel update"}

	got, err := drains.Drain(t.Context(), cfg, "box", "kernel update")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one", Note: want}, {Root: "/two", Note: want}}, got, "two projects with one work root give one result")
	assert.Equal(t, map[string]model.DrainNote{"/one": want, "/two": want}, roots.notes)

	got, err = drains.Resume(t.Context(), cfg, "box")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one", Drained: true, Note: want}, {Root: "/two", Drained: true, Note: want}}, got)
	assert.Empty(t, roots.notes)

	got, err = drains.Resume(t.Context(), cfg, "box")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one"}, {Root: "/two"}}, got)
}

func TestHostDrain_ARootThatFailsIsNamedAndTheOthersAreDrained(t *testing.T) {
	t.Parallel()

	roots := newRoots()
	roots.fails["/one"] = errFake
	drains, cfg := drainsOver(roots, "/one", "/two", "")

	got, err := drains.Drain(t.Context(), cfg, "box", "")
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, "/one", got[0].Root)
	require.ErrorIs(t, got[0].Err, errFake)
	assert.Equal(t, "/two", got[1].Root)
	require.NoError(t, got[1].Err)
	assert.Equal(t, "not known", got[2].Root)
	require.ErrorIs(t, got[2].Err, errFake)
	assert.Contains(t, roots.notes, "/two")
}

func TestHostDrain_ANoteThatCannotBeReadIsAnErrorBesideTheChange(t *testing.T) {
	t.Parallel()

	roots := newRoots()
	roots.noteErr = errFake
	drains, cfg := drainsOver(roots, "/one")

	got, err := drains.Drain(t.Context(), cfg, "box", "kernel update")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one", NoteErr: errFake}}, got, "the host is drained, and the failed read is no note of another person")
	assert.Contains(t, roots.notes, "/one")

	got, err = drains.Resume(t.Context(), cfg, "box")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one", NoteErr: errFake}}, got, "the failed read is never a host that is not drained")
	assert.Empty(t, roots.notes, "a note that cannot be read does not keep the host closed")

	errResume := errors.New("the marker stays")
	roots.fails["/one"] = errResume

	got, err = drains.Resume(t.Context(), cfg, "box")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.ErrorIs(t, got[0].Err, errFake)
	require.ErrorIs(t, got[0].Err, errResume)
}

func TestHostDrain_ASecondDrainGivesTheNoteOfTheFirstPerson(t *testing.T) {
	t.Parallel()

	roots := newRoots()
	first := model.DrainNote{Since: drainedAt.Add(-time.Hour), By: "ben@lab", Reason: "disk"}
	roots.notes["/one"] = first
	drains, cfg := drainsOver(roots, "/one")

	got, err := drains.Drain(t.Context(), cfg, "box", "kernel update")
	require.NoError(t, err)
	assert.Equal(t, []cli.DrainResult{{Root: "/one", Drained: true, Note: first}}, got)
}

func TestHostDrain_AProviderWithNoReadingIsRefused(t *testing.T) {
	t.Parallel()

	drains := hostDrains{table: newAdapters(beadstest.NewBd(t), nil, nil), by: person, now: time.Now}

	for _, provider := range []model.HostProvider{slurm.Name, skypilot.Name} {
		cfg := config.Config{Projects: map[string]config.Project{"p": {Project: hostProject(provider, "big")}}}

		_, err := drains.Drain(t.Context(), cfg, "big", "")
		require.ErrorIs(t, err, errNoDrain)
		require.EqualError(t, err, "the host big has the provider "+string(provider)+", and beehest status cannot show a drain of it. Drain it with the tool of the provider")

		_, err = drains.Resume(t.Context(), cfg, "big")
		require.ErrorIs(t, err, errNoDrain)
	}
}

func TestHostDrain_AHostThatNoProjectDeclaresIsRefusedWithTheNamesOfTheHosts(t *testing.T) {
	t.Parallel()

	drains, cfg := drainsOver(newRoots(), "/one", "/two")

	_, err := drains.Drain(t.Context(), cfg, "bxo", "")
	require.EqualError(t, err, "no project declares the host bxo. The hosts are: box")

	_, err = drains.Drain(t.Context(), config.Config{}, "bxo", "")
	require.EqualError(t, err, "no project declares the host bxo, and no project declares a build host")

	_, err = drains.Drain(t.Context(), cfg, config.LocalHost, "")
	require.ErrorIs(t, err, errNoDrain)
	require.ErrorContains(t, err, "the host local is this machine")
}

func TestHostDrain_AHostThatCannotBeBuiltIsAnError(t *testing.T) {
	t.Parallel()

	drains := hostDrains{table: statusTable(model.HostLoad{}), by: person, now: time.Now}
	cfg := config.Config{Projects: map[string]config.Project{"a": statusProject("a", ssh.Name, "missing")}}

	_, err := drains.Drain(t.Context(), cfg, "missing", "")
	require.ErrorIs(t, err, errNoSuchHost)
}

func TestHostDrain_TheProgramHasTheHostCommands(t *testing.T) {
	t.Parallel()

	assert.Contains(t, helpOf(t, []string{"host"}), "Take jobs again on a build host that a person drained")
	assert.Contains(t, helpOf(t, []string{"host", "drain"}), "--reason")
}

func TestPerson_NamesTheLoginAndTheMachine(t *testing.T) {
	t.Parallel()

	assert.Regexp(t, `^.+@.+$`, person())
}
