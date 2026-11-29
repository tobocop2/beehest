package jira_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// down makes the fake answer every call with a server fault.
func down(fake *jiratest.Server) {
	fake.Fault = &jiratest.Fault{Status: http.StatusInternalServerError, Body: "boom"}
}

func TestStore_ConformsToTracker(t *testing.T) {
	t.Parallel()

	storetest.TestTrackerFor(t, item, func(t *testing.T, broken bool) store.Tracker {
		t.Helper()

		fake, built := open(t)
		fake.Add(finding())
		fake.Add(jiratest.Issue{Key: "PROJ-6", Summary: "Another", Labels: []string{"P2"}, Creator: jiratest.Caller})

		if broken {
			down(fake)
		}

		return built
	})
}

func TestStore_ConformsToReader(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	_, err := built.Comments(t.Context(), item)
	require.NoError(t, err)

	_, err = built.Parent(t.Context(), item)
	require.NoError(t, err)

	failing, failed := open(t)
	down(failing)
	storetest.CheckReaderFails(t, failed)
}

func TestStore_ConformsToWriter(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	storetest.CheckWriter(t, built, probe{fake})

	failing, failed := open(t)
	down(failing)
	storetest.CheckWriterFails(t, failed)
}
