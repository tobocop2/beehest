package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/beads"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/trello"
)

// trelloHome makes a home folder with a credential folder, a key file and a token file, and returns the home and an environment that names it.
func trelloHome(t *testing.T) map[string]string {
	t.Helper()

	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	folder := filepath.Join(home, ".config", "beehest", "credentials")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, exectest.ChmodFolder(folder, 0o700))

	for name, text := range map[string]string{"trello-key": "the-key\n", "trello-token": "the-token\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600))
	}

	return map[string]string{"HOME": home, "PATH": "/usr/bin:/bin", "USER": "u"}
}

func trelloProject(keyFile, tokenFile string) model.Project {
	block := model.NewBlock("p.star:1", []model.BlockEntry{
		model.TextEntry(trello.KeyBoard, "b1"), model.TextEntry(trello.KeyClosedList, "Done"),
		model.TextEntry(trello.KeyKeyFile, keyFile), model.TextEntry(trello.KeyTokenFile, tokenFile),
	})

	return model.Project{Name: "p", Source: "/srv/repo", Tracker: trello.Tracker, Claims: local.Claims, Blocks: map[string]*model.Block{trello.BlockName: block}}
}

func TestTrelloTracker_BuildsFromTheBlockAndRefusesAMissingCredential(t *testing.T) {
	t.Parallel()

	env := trelloHome(t)
	table := newAdapters(nil, nil, env)
	files := "~/.config/beehest/credentials/"

	built, err := table.tracker(t.Context(), trelloProject(files+"trello-key", files+"trello-token"))
	require.NoError(t, err)
	assert.Implements(t, (*store.Reader)(nil), built)
	assert.Implements(t, (*store.Writer)(nil), built)
	assert.NotImplements(t, (*store.ParentReader)(nil), built)
	require.NoError(t, table.checkTrackerAndForge(t.Context(), trelloProject(files+"trello-key", files+"trello-token")))

	missing, err := table.tracker(t.Context(), trelloProject(files+"trello-key", files+"no-such-token"))
	require.ErrorContains(t, err, "the trello block cannot use token_file")
	assert.Nil(t, missing)
	require.Error(t, table.checkTrackerAndForge(t.Context(), trelloProject(files+"no-such-key", files+"trello-token")), "a check reads the files")

	_, err = newAdapters(nil, nil, nil).tracker(t.Context(), trelloProject(files+"trello-key", files+"trello-token"))
	require.ErrorContains(t, err, "the trello block cannot use key_file", "an environment with no home reads no file")
}

func TestTrelloTracker_RefusesAProjectWithABlockOfAnotherTracker(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "projects"), 0o700))

	source := `project(source = "/srv/repo", tracker = "local", base_branch = "main", gate = "make check", test_report = "r.xml", ` +
		`trello = trello(board = "b1", closed_list = "Done", key_file = "~/k", token_file = "~/t"))` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "projects", "p.star"), []byte(source), 0o600))

	registry := newAdapters(nil, nil, nil).registry()
	_, problems := config.LoadFolder(dir, map[string]string{}, registry)

	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], "the project holds the `trello` block, and the adapters it names")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "projects", "p.star"), []byte(`project(source = "/srv/repo", tracker = "trello", base_branch = "main", gate = "make check", test_report = "r.xml", `+
		`trello = trello(board = "b1", closed_list = "Done", key_file = "~/k", token_file = "~/t"))`+"\n"), 0o600))

	cfg, problems := config.LoadFolder(dir, map[string]string{}, registry)

	require.Empty(t, problems)
	assert.Equal(t, trello.Tracker, cfg.Projects["p"].Tracker)
}

func TestAdapters_NoParentsAndNoReaderMatchTheReadersOfEveryTracker(t *testing.T) {
	t.Parallel()

	env := trelloHome(t)
	table := newAdapters(beadstest.NewBd(t), stateAt(t.TempDir()), env)
	files := "~/.config/beehest/credentials/"

	projects := map[model.TrackerName]model.Project{
		local.Tracker:       localProjectNamed("p"),
		beads.Tracker:       {Name: "p", Tracker: beads.Tracker, Claims: beads.Claims, Blocks: beadstest.Blocks("p")},
		storegithub.Tracker: {Name: "p", Repo: "o/n", Tracker: storegithub.Tracker},
		trello.Tracker:      trelloProject(files+"trello-key", files+"trello-token"),
		jira.Tracker:        jiraProject(nil),
	}
	table.writers.trackers = map[string]string{"p": "tok-0123456789abcdef"}
	registered := table.registry()

	require.Len(t, projects, len(table.trackers), "a new tracker needs a project in this table")

	for name, project := range projects {
		built, err := table.tracker(t.Context(), project)
		require.NoError(t, err, name)

		_, hasParents := built.(store.ParentReader)
		assert.Equal(t, !hasParents, registered.TrackerHasNoParents(name), "the NoParents flag of %s must say whether the tracker lacks a parent read", name)

		_, hasReader := built.(store.Reader)
		assert.Equal(t, !hasReader, registered.Trackers[name].NoReader, "the NoReader flag of %s must say whether the tracker lacks a reader", name)
	}
}
