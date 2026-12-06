package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// commentForge is a forge that gives the comments of item 7 and tells its login. The other methods panic, so a test shows every call the code makes.
type commentForge struct {
	forge.Forge

	rows  []model.Comment
	login string
	err   error
}

func (f commentForge) Comments(_ context.Context, number int) ([]model.Comment, error) {
	if number != 7 {
		return nil, errFake
	}

	return f.rows, f.err
}

func (f commentForge) Login(context.Context) (string, error) { return f.login, f.err }

func commentPulls(f forge.Forge) pulls {
	projects := map[string]config.Project{"alpha": {}}

	return pulls{projects: projects, forge: func(model.Project) (forge.Forge, error) { return f, nil }}
}

func TestPulls_CommentsReadsTheConversationOfTheItemWithTheLoginOfEachAuthor(t *testing.T) {
	t.Parallel()

	rows := []model.Comment{{ID: 3, User: model.Account{Login: "ana"}, Body: "yes"}}

	got, err := commentPulls(commentForge{rows: rows}).Comments(t.Context(), "alpha", 7)

	require.NoError(t, err)
	assert.Equal(t, rows, got)
}

func TestPulls_CommentsReportsAnUnknownProjectAndAForgeThatFails(t *testing.T) {
	t.Parallel()

	_, err := commentPulls(commentForge{}).Comments(t.Context(), "nobody", 7)
	require.ErrorIs(t, err, errUnknownProject)

	_, err = commentPulls(commentForge{err: errFake}).Comments(t.Context(), "alpha", 7)
	require.ErrorIs(t, err, errFake)
}

func TestPulls_LoginReadsTheAccountThatTheForgePostsAs(t *testing.T) {
	t.Parallel()

	got, err := commentPulls(commentForge{login: "beehest-bot"}).Login(t.Context(), "alpha")

	require.NoError(t, err)
	assert.Equal(t, "beehest-bot", got)
}

func TestPulls_LoginRefusesAForgeThatCannotTellItAndAnUnknownProject(t *testing.T) {
	t.Parallel()

	_, err := commentPulls(&pullForge{}).Login(t.Context(), "alpha")
	require.ErrorIs(t, err, errNoLogin)

	_, err = commentPulls(commentForge{}).Login(t.Context(), "nobody")
	require.ErrorIs(t, err, errUnknownProject)
}
