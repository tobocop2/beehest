package jira_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

// project is the key of the project that the fake site holds. item is an issue that tests add.
const (
	project = "PROJ"
	item    = "PROJ-5"
)

// settingsFor returns the settings of a project on the fake site.
func settingsFor(site string) jira.Settings {
	return jira.Settings{
		Site: site, Project: project, Email: jiratest.Email,
		ClosedTransition: "Done", ReopenTransition: "Reopen", IssueType: "Task",
	}
}

// open starts a fake site and builds the store over it. A change function edits the settings before the store is built.
func open(t *testing.T, change ...func(*jira.Settings)) (*jiratest.Server, *jira.Store) {
	t.Helper()

	fake := jiratest.NewServer(t, project)
	set := settingsFor(fake.URL)

	for _, one := range change {
		one(&set)
	}

	built, err := jira.New(set, jiratest.Token)
	require.NoError(t, err)

	return fake, built
}

// finding is an open issue of the caller with the key item.
func finding() jiratest.Issue {
	return jiratest.Issue{Key: item, Summary: "A finding", Description: "The body.", Labels: []string{"bug", "P1"}, Creator: jiratest.Caller}
}

// probe reads back what a writer did on the fake. It satisfies the probe of the shared writer suite.
type probe struct{ fake *jiratest.Server }

func (p probe) Items() int { return p.fake.Count() }

func (p probe) Comments(id string) int {
	found, _ := p.fake.Issue(id)

	return len(found.Comments)
}

func (p probe) Status(id string) store.Status {
	found, _ := p.fake.Issue(id)

	switch {
	case found.Done:
		return store.StatusClosed
	case slices.Contains(found.Labels, "hold"):
		return store.StatusHold
	}

	return store.StatusOpen
}
