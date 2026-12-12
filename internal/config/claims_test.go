package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// claimProject returns a project of the tracker. A block name and key give it a block with one text value.
func claimProject(tracker model.TrackerName, block, key, value string) config.Project {
	project := config.Project{Project: model.Project{Tracker: tracker}}
	if block != "" {
		project.Blocks = map[string]*model.Block{block: model.NewBlock("", []model.BlockEntry{model.TextEntry(key, value)})}
	}

	return project
}

func claimTableOf(t *testing.T, trackers map[model.TrackerName]*config.Entry, projects map[string]config.Project) config.ClaimTable {
	t.Helper()

	table, err := config.Adapters{Trackers: trackers}.ClaimTable(projects)
	require.NoError(t, err)

	return table
}

func TestItemID_ATrackerRegistrationClaimsItsOwnIds(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{
			"trello": {Claim: config.PrefixClaim("tr-")},
			"zz":     {Claim: config.PrefixClaim("zz-")},
		},
		map[string]config.Project{"a": claimProject("trello", "", "", ""), "b": claimProject("zz", "", "", "")})

	tracker, err := table.TrackerOf("zz-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("zz"), tracker)

	tracker, err = table.TrackerOf("tr-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("trello"), tracker)
}

func TestItemID_AnIdOfEachTrackerKindResolvesToItsEntry(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{
			"github": {Claim: config.NumbersClaim()},
			"trello": {Claim: config.PrefixClaim("tr-")},
			"beads":  {Claim: config.BlockClaim("beads", "prefix")},
			"jira":   {Claim: config.BlockClaim("jira", "project")},
			"local":  {Claim: config.RestClaim()},
		},
		map[string]config.Project{
			"a": claimProject("github", "", "", ""),
			"b": claimProject("trello", "", "", ""),
			"c": claimProject("beads", "beads", "prefix", "bd"),
			"d": claimProject("jira", "jira", "project", "PROJ"),
			"e": claimProject("local", "", "", ""),
		})

	for id, want := range map[string]model.TrackerName{"12": "github", "tr-ab": "trello", "bd-x7": "beads", "PROJ-9": "jira", "fix-login": "local", "bd": "local"} {
		tracker, err := table.TrackerOf(id)
		require.NoError(t, err, id)
		assert.Equal(t, want, tracker, id)
	}
}

func TestItemID_TwoRegistrationsThatClaimOnePrefixAreRefused(t *testing.T) {
	t.Parallel()

	_, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"trello": {Claim: config.PrefixClaim("tr-")},
		"jira":   {Claim: config.PrefixClaim("tr-")},
	}}.ClaimTable(map[string]config.Project{"a": claimProject("trello", "", "", ""), "b": claimProject("jira", "", "", "")})

	require.EqualError(t, err, `tracker "jira" and tracker "trello" both claim the item ids that start with "tr-". Give one of them another prefix.`)
}

func TestItemID_TwoRegistrationsThatClaimBareNumbersAreRefused(t *testing.T) {
	t.Parallel()

	_, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"github": {Claim: config.NumbersClaim()},
		"x":      {Claim: config.NumbersClaim()},
	}}.ClaimTable(map[string]config.Project{"a": claimProject("github", "", "", ""), "b": claimProject("x", "", "", "")})

	require.EqualError(t, err, `tracker "github" and tracker "x" both claim the item ids that are bare numbers. Give one of them another id form.`)
}

func TestItemID_TwoRegistrationsThatClaimTheRestAreRefused(t *testing.T) {
	t.Parallel()

	_, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"local": {Claim: config.RestClaim()},
		"x":     {Claim: config.RestClaim()},
	}}.ClaimTable(map[string]config.Project{"a": claimProject("local", "", "", ""), "b": claimProject("x", "", "", "")})

	require.EqualError(t, err, `tracker "local" and tracker "x" both claim the item ids that no other tracker claims. Give one of them a prefix.`)
}

func TestItemID_APrefixInsideAnotherClaimedPrefixIsRefused(t *testing.T) {
	t.Parallel()

	_, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"a": {Claim: config.PrefixClaim("a-")},
		"b": {Claim: config.PrefixClaim("a-b-")},
	}}.ClaimTable(map[string]config.Project{"p": claimProject("a", "", "", ""), "q": claimProject("b", "", "", "")})

	require.EqualError(t, err, `tracker "a" and tracker "b" both claim the item ids that start with "a-b-". Give one of them another prefix.`)

	table, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"a": {Claim: config.PrefixClaim("a-")},
		"b": {Claim: config.PrefixClaim("b-")},
	}}.ClaimTable(map[string]config.Project{"p": claimProject("a", "", "", ""), "q": claimProject("b", "", "", "")})
	require.NoError(t, err, "two prefixes that share no start do not collide")

	tracker, err := table.TrackerOf("b-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("b"), tracker)
}

func TestItemID_ATrackerThatClaimsNothingClaimsNoId(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{"plain": {}, "other": {}},
		map[string]config.Project{"a": claimProject("plain", "", "", ""), "b": claimProject("other", "", "", "")})

	_, err := table.TrackerOf("plain-1")
	require.Error(t, err)
}

func TestItemID_AnIdNoRegistrationClaimsIsRefused(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{"trello": {Claim: config.PrefixClaim("tr-")}, "github": {Claim: config.NumbersClaim()}},
		map[string]config.Project{"a": claimProject("trello", "", "", "")})

	for _, id := range []string{"zz-1", "12", ""} {
		_, err := table.TrackerOf(id)
		require.EqualError(t, err, `no tracker of your projects claims the item id "`+id+`". Use an id of a tracker that a project names.`)
	}
}

func TestItemID_ATrackerNoProjectNamesClaimsNothing(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{"trello": {Claim: config.PrefixClaim("tr-")}, "local": {Claim: config.RestClaim()}},
		map[string]config.Project{"a": claimProject("local", "", "", "")})

	tracker, err := table.TrackerOf("tr-fix")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("local"), tracker, "no Trello project is loaded, so the slug is a local id")
}

func TestItemID_TwoProjectsOfOneTrackerAndABlockWithNoValueDoNotCollide(t *testing.T) {
	t.Parallel()

	_, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"beads": {Claim: config.BlockClaim("beads", "prefix")},
		"jira":  {Claim: config.BlockClaim("jira", "project")},
	}}.ClaimTable(map[string]config.Project{
		"a": claimProject("beads", "beads", "prefix", "bd"),
		"b": claimProject("beads", "beads", "prefix", "bd"),
		"c": claimProject("jira", "jira", "project", ""),
		"d": claimProject("jira", "", "", ""),
	})

	require.NoError(t, err)
}

func TestItemID_ABlockWithAnEmptyValueClaimsNoId(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{"jira": {Claim: config.BlockClaim("jira", "project")}},
		map[string]config.Project{"a": claimProject("jira", "jira", "project", "")})

	_, err := table.TrackerOf("-1")
	require.Error(t, err, "an empty project key must not claim the prefix of a lone dash")
	assert.Contains(t, err.Error(), `"-1"`)
}

func claimRegistry() config.Adapters {
	registered := registry()
	registered.Trackers["board"] = &config.Entry{Block: &config.Block{Name: "board", Args: []config.Arg{{Key: "id"}}}, Claim: config.PrefixClaim("tr-")}

	return registered
}

func TestItemID_AProjectBlockThatFixesAPrefixCollidesAtConfigLoad(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, dir+"/projects/a.star", call(`source = "/srv/repo", claims = "beads", tracker = "beads", beads = beads(prefix = "tr"), `+blockTail))
	writeFile(t, dir+"/projects/b.star", call(`source = "/srv/repo", tracker = "board", board = board(id = "1"), `+blockTail))

	_, problems := config.LoadFolder(dir, nil, claimRegistry())

	require.Len(t, problems, 1)
	assert.Contains(t, problems[0].Error(), `tracker "beads" and tracker "board" both claim the item ids that start with "tr-". Give one of them another prefix.`)

	writeFile(t, dir+"/projects/a.star", call(`source = "/srv/repo", claims = "beads", tracker = "beads", beads = beads(prefix = "TR"), `+blockTail))

	_, problems = config.LoadFolder(dir, nil, claimRegistry())
	require.Empty(t, problems, "the match is case sensitive")
}

func TestItemID_TwoRegisteredTrackersThatClaimOnePrefixRefuseTheConfigBeforeAnyFileIsRead(t *testing.T) {
	t.Parallel()

	registered := claimRegistry()
	registered.Trackers["shelf"] = &config.Entry{Claim: config.PrefixClaim("tr-")}

	_, problems := config.LoadFolder(t.TempDir(), nil, registered)

	require.Len(t, problems, 1)
	assert.Contains(t, problems[0].Error(), `tracker "board" and tracker "shelf" both claim the item ids that start with "tr-"`)
}

func TestItemID_AProjectOfAnotherTrackerThatCarriesABlockClaimsNothing(t *testing.T) {
	t.Parallel()

	table, err := config.Adapters{Trackers: map[model.TrackerName]*config.Entry{
		"beads":  {Claim: config.BlockClaim("beads", "prefix")},
		"trello": {Claim: config.PrefixClaim("tr-")},
		"local":  {Claim: config.RestClaim()},
	}}.ClaimTable(map[string]config.Project{
		"a": claimProject("beads", "beads", "prefix", "bd"),
		"b": claimProject("trello", "", "", ""),
		"c": claimProject("local", "beads", "prefix", "tr"),
	})
	require.NoError(t, err, "a beads block on a local project is not a beads claim")

	tracker, err := table.TrackerOf("tr-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("trello"), tracker)

	tracker, err = table.TrackerOf("bd-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("beads"), tracker)
}

func TestItemID_OnlyAsciiDigitsReadAsABareNumber(t *testing.T) {
	t.Parallel()

	table := claimTableOf(t,
		map[model.TrackerName]*config.Entry{"github": {Claim: config.NumbersClaim()}, "local": {Claim: config.RestClaim()}},
		map[string]config.Project{"a": claimProject("github", "", "", ""), "b": claimProject("local", "", "", "")})

	for name, tc := range map[string]struct {
		id   string
		want model.TrackerName
	}{
		"ascii digits":          {"12", "github"},
		"an empty id":           {"", "local"},
		"a minus sign":          {"-1", "local"},
		"a plus sign":           {"+1", "local"},
		"arabic-indic digits":   {"١٢", "local"},
		"fullwidth digits":      {"１２", "local"},
		"a digit then a letter": {"1a", "local"},
	} {
		tracker, err := table.TrackerOf(tc.id)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, tracker, name)
	}
}

func TestClaims_TheConfigHoldsTheClaimTableOfItsProjects(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, dir+"/projects/b.star", call(`source = "/srv/repo", tracker = "board", board = board(id = "1"), `+blockTail))

	cfg, problems := config.LoadFolder(dir, nil, claimRegistry())
	require.Empty(t, problems)

	tracker, err := cfg.Claims.TrackerOf("tr-1")
	require.NoError(t, err)
	assert.Equal(t, model.TrackerName("board"), tracker)

	_, err = cfg.Claims.TrackerOf("zz-1")
	require.Error(t, err, "a tracker that no project names claims nothing")
}

func TestClaimTable_NumbersTrackerNamesTheTrackerOfTheNumbersClaim(t *testing.T) {
	t.Parallel()

	trackers := map[model.TrackerName]*config.Entry{
		"github": {Claim: config.NumbersClaim()},
		"trello": {Claim: config.PrefixClaim("tr-")},
	}

	table := claimTableOf(t, trackers, map[string]config.Project{"a": claimProject("github", "", "", ""), "b": claimProject("trello", "", "", "")})
	tracker, found := table.NumbersTracker()
	assert.True(t, found)
	assert.Equal(t, model.TrackerName("github"), tracker)

	table = claimTableOf(t, trackers, map[string]config.Project{"b": claimProject("trello", "", "", "")})
	tracker, found = table.NumbersTracker()
	assert.False(t, found, "a table whose projects name no tracker with the numbers claim has none")
	assert.Empty(t, tracker)
}
