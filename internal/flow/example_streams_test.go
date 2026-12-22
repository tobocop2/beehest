package flow

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the settings function of the example file over vars.round.streams and vars.round.merge_stream.

// streamStep is the step entry of a model and a family.
func streamStep(model, family string) map[string]any {
	return map[string]any{"model": model, "runner": "", "family": family}
}

// streamBlock is a stream block of a label.
func streamBlock(label string) map[string]any {
	return map[string]any{"label": label}
}

// streamsOf is the streams table of a round built by streamsRound.
func streamsOf(t *testing.T, round map[string]any) map[string]any {
	t.Helper()

	streams, ok := round["streams"].(map[string]any)
	require.True(t, ok, "the round has a streams table")

	return streams
}

// streamsRound is a round of two streams: land merges, and build has its own lane cap and implement model.
func streamsRound(change map[string]any) map[string]any {
	round := with(roundSettings(), map[string]any{"label": nil})
	round["streams"] = map[string]any{
		"land": streamBlock("land"),
		"build": map[string]any{
			"label": "build", "lane_cap": json.Number("5"),
			"steps": map[string]any{"implement": streamStep("m-build", "fam-b")},
		},
	}
	round["merge_stream"] = "land"

	return with(round, change)
}

// streamRefusal returns the refusal that settings(facts(), stream) gives over the round.
func streamRefusal(t *testing.T, round map[string]any, stream string) string {
	t.Helper()

	shown, err := settingsOfStream(t, roundVars(round), stream)
	require.Error(t, err, "settings returned %s", shown)

	return err.Error()
}

func TestSettings_StreamsResolveOverridesAndInherit(t *testing.T) {
	t.Parallel()

	build, err := settingsOfStream(t, roundVars(streamsRound(nil)), "build")
	require.NoError(t, err)

	assert.Contains(t, build, `"lane_cap": 5`, "the stream overrides the lane cap")
	assert.Contains(t, build, `"fix_rounds": 5`, "the stream inherits the fix rounds of the round")
	assert.Contains(t, build, `"merge": False`)
	assert.Contains(t, build, `"label": "build"`)
	assert.Contains(t, build, `"model": "m-build"`, "the stream overrides the model of the implement step")
	assert.Contains(t, build, `"model": "opus"`, "the other steps keep the default of the round")

	land, err := settingsOfStream(t, roundVars(streamsRound(nil)), "land")
	require.NoError(t, err)

	assert.Contains(t, land, `"lane_cap": 4`, "a stream with no override reads the lane cap of the round")
	assert.Contains(t, land, `"merge": True`)
	assert.Contains(t, land, `"label": "land"`)
	landOwn, _, _ := strings.Cut(land, `"streams":`)
	assert.NotContains(t, landOwn, "m-build", "the steps of build are not the steps of land")

	fix := streamsRound(nil)
	streamsOf(t, fix)["build"] = map[string]any{"label": "build", "fix_rounds": json.Number("1")}

	vars := roundVars(fix)

	assert.Equal(t, "1", settingOfStream(t, vars, "build", "fix_rounds"), "the stream's own fix rounds, not the round's 5")
	assert.Equal(t, "4", settingOfStream(t, vars, "build", "lane_cap"), "a stream that overrides the fix rounds only keeps the lane cap of the round")
	assert.Equal(t, "False", settingOfStream(t, vars, "build", "merge"))
	assert.Equal(t, "5", settingOfStream(t, vars, "land", "fix_rounds"), "a stream with no override reads the fix rounds of the round")
}

func TestSettings_ABadStepEntryInAStreamNamesThePathOfTheStream(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		entry any
		want  string
	}{
		"an entry that is not a dict": {"sonnet", `vars.round.streams.build.steps.implement is "sonnet", of type string`},
		"an unknown field":            {map[string]any{"hue": "red"}, "vars.round.streams.build.steps.implement.hue is not a step field"},
	} {
		round := streamsRound(nil)
		streamsOf(t, round)["build"] = map[string]any{"label": "build", "steps": map[string]any{"implement": test.entry}}

		assert.Contains(t, streamRefusal(t, round, "build"), test.want, name)
	}
}

func TestSettings_AnItemOfAStreamThatIsNotTextIsRefusedByName(t *testing.T) {
	t.Parallel()

	round := streamsRound(nil)
	streamsOf(t, round)["build"] = map[string]any{"items": []any{json.Number("12")}}

	assert.Contains(t, streamRefusal(t, round, "build"), `vars.round.streams.build.items lists 12. Write an item id`)
}

func TestSettings_AStreamWithAnEmptyNameIsRefused(t *testing.T) {
	t.Parallel()

	round := streamsRound(nil)
	streamsOf(t, round)[""] = streamBlock("blank")

	got := streamRefusal(t, round, "land")

	assert.Contains(t, got, "vars.round.streams. is not a stream name. Write letters, digits")
}

func TestSettings_TheMergersDefaultWaiverReadsTheFamilyThatTheBuildingStreamStates(t *testing.T) {
	t.Parallel()

	// land states nothing and reviews on the default family. build states that its implement step is on that same family, so the pair has no default waiver.
	round := streamsRound(nil)
	streamsOf(t, round)["build"] = map[string]any{"label": "build", "steps": map[string]any{
		"implement": streamStep("m-i", "claude"), "review": streamStep("m-r2", "fam-x"),
	}}

	got := streamRefusal(t, round, "land")

	assert.Contains(t, got, `vars.round.streams.land.steps.review.family is "claude", the family of the implement step of the stream build`)
}

func TestSettings_AStreamOfItemsReadsItsItemsAndNoLabel(t *testing.T) {
	t.Parallel()

	round := streamsRound(nil)
	streamsOf(t, round)["build"] = map[string]any{"items": []any{"12", "bd-3"}}

	got, err := settingsOfStream(t, roundVars(round), "build")
	require.NoError(t, err)

	assert.Contains(t, got, `"items": ["12", "bd-3"]`)
	assert.Contains(t, got, `"label": ""`)
}

func TestSettings_ARoundWithStreamsRefusesAMissingOrDoubledMerger(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change map[string]any
		want   string
	}{
		"no merge_stream":         {map[string]any{"merge_stream": nil}, "vars.round.merge_stream is missing"},
		"a blank merge_stream":    {map[string]any{"merge_stream": "  "}, "vars.round.merge_stream is missing"},
		"a merge_stream no key":   {map[string]any{"merge_stream": "nope"}, `vars.round.merge_stream is "nope", which is not a stream. The streams are: build, land.`},
		"two names":               {map[string]any{"merge_stream": []any{"land", "build"}}, "of type list"},
		"merge at the top":        {map[string]any{"merge": true}, "vars.round.merge is not allowed with streams"},
		"merge false at the top":  {map[string]any{"merge": false}, "vars.round.merge is not allowed with streams"},
		"a label at the top":      {map[string]any{"label": "x"}, "vars.round.label is not allowed with streams"},
		"items at the top":        {map[string]any{"items": []any{"1"}}, "vars.round.items is not allowed with streams"},
		"a merge in a stream":     {map[string]any{"streams": map[string]any{"land": streamBlock("land"), "build": map[string]any{"label": "build", "merge": true}}}, "vars.round.streams.build.merge is not a stream setting"},
		"an unknown stream key":   {map[string]any{"streams": map[string]any{"land": map[string]any{"label": "land", "base": "x"}}}, "vars.round.streams.land.base is not a stream setting"},
		"a stream that is a list": {map[string]any{"streams": map[string]any{"land": []any{}}}, "vars.round.streams.land is [], of type list"},
	} {
		got := streamRefusal(t, streamsRound(test.change), "land")

		assert.Contains(t, got, test.want, name)
	}

	got := streamRefusal(t, with(roundSettings(), map[string]any{"merge_stream": "land"}), "")
	assert.Contains(t, got, "vars.round.merge_stream is set and vars.round.streams is not")

	got = streamRefusal(t, with(roundSettings(), map[string]any{"merge_stream": "land", "streams": map[string]any{}}), "")
	assert.Contains(t, got, "vars.round.merge_stream is set and vars.round.streams is not", "an empty streams dict is no streams")
}

func TestSettings_ARefusedStreamBlock(t *testing.T) {
	t.Parallel()

	blocks := func(build map[string]any) map[string]any {
		return map[string]any{"streams": map[string]any{"land": streamBlock("land"), "build": build}}
	}

	for name, test := range map[string]struct {
		change map[string]any
		want   string
	}{
		"a shared label":      {blocks(streamBlock("land")), `vars.round.streams.build.label is "land", the label of the stream land`},
		"a label in caps":     {blocks(streamBlock("Land")), `vars.round.streams.build.label is "land", the label of the stream land`},
		"a spaced label":      {blocks(streamBlock(" land ")), `vars.round.streams.build.label is "land", the label of the stream land`},
		"a long requeue":      {blocks(map[string]any{"label": "build", "requeue_minutes": json.Number("1441")}), "vars.round.streams.build.requeue_minutes is 1441"},
		"a high handoff":      {blocks(map[string]any{"label": "build", "handoff_percent": json.Number("90")}), "vars.round.streams.build.handoff_percent is 90"},
		"no selector":         {blocks(map[string]any{"lane_cap": json.Number("5")}), "vars.round.streams.build.label is missing"},
		"a label and items":   {blocks(map[string]any{"label": "b", "items": []any{"1"}}), "vars.round.streams.build.items is set with a label"},
		"a blank label":       {blocks(streamBlock(" ")), "vars.round.streams.build.label is blank"},
		"a label of a number": {blocks(map[string]any{"label": json.Number("3")}), "vars.round.streams.build.label is 3, of type int"},
		"a bad item":          {blocks(map[string]any{"items": []any{"a b"}}), `vars.round.streams.build.items lists "a b"`},
		"a shared item":       {map[string]any{"streams": map[string]any{"land": map[string]any{"items": []any{"7"}}, "build": map[string]any{"items": []any{"7"}}}}, `vars.round.streams.build.items lists "7", an item of the stream land`},
		"a bad name":          {map[string]any{"streams": map[string]any{"a/b": streamBlock("x")}, "merge_stream": "a/b"}, "vars.round.streams.a/b is not a stream name"},
		"a name too long":     {map[string]any{"streams": map[string]any{"a23456789012345678901234567890123": streamBlock("x")}, "merge_stream": "a23456789012345678901234567890123"}, "is not a stream name"},
		"a name of _":         {map[string]any{"streams": map[string]any{"_a": streamBlock("x")}, "merge_stream": "_a"}, "vars.round.streams._a is not a stream name"},
		"a lane cap of 0":     {blocks(map[string]any{"label": "build", "lane_cap": json.Number("0")}), "vars.round.streams.build.lane_cap is 0"},
		"a bad step":          {blocks(map[string]any{"label": "build", "steps": map[string]any{"nope": map[string]any{}}}), "vars.round.streams.build.steps.nope is not a step"},
	} {
		got := streamRefusal(t, streamsRound(test.change), "land")

		assert.Contains(t, got, test.want, name)
	}
}

func TestSettings_TheReviewFamilyOfTheMergerDiffersFromTheBuildersOrIsWaived(t *testing.T) {
	t.Parallel()

	land := map[string]any{"label": "land", "steps": map[string]any{"review": streamStep("m-r", "fam-b")}}
	change := map[string]any{"streams": map[string]any{"land": land, "build": streamsOf(t, streamsRound(nil))["build"]}}

	got := streamRefusal(t, streamsRound(change), "land")
	assert.Contains(t, got, "vars.round.streams.land.steps.review.family is \"fam-b\", the family of the implement step of the stream build")
	assert.Contains(t, got, "vars.round.streams.build.steps.implement.family")

	change["review_family_waiver"] = "one account"

	shown, err := settingsOfStream(t, roundVars(streamsRound(change)), "land")
	require.NoError(t, err)
	assert.Contains(t, shown, `"merge": True`)
	assert.Equal(t, "True|one account", publishedWaiverOf(t, roundVars(streamsRound(change)), `settings(facts(), "land")`), "a waiver that lets the review of the merger pass is published")

	// A stream whose own review and implement steps share a family is refused with the path of the stream.
	own := streamsRound(map[string]any{"streams": map[string]any{
		"land": streamBlock("land"), "build": map[string]any{"label": "build", "steps": map[string]any{"review": streamStep("m", "f"), "fix": streamStep("m2", "f")}},
	}})
	got = streamRefusal(t, own, "land")
	assert.Contains(t, got, "vars.round.streams.build.steps.review.family is \"f\", the family of the fix step. ")
}

func TestSettings_AnUnknownStreamIsRefused(t *testing.T) {
	t.Parallel()

	got := streamRefusal(t, streamsRound(nil), "nope")
	assert.Contains(t, got, `REFUSE: stream "nope" is not in vars.round.streams. The streams are: build, land.`)

	got = streamRefusal(t, streamsRound(nil), "")
	assert.Contains(t, got, "REFUSE: vars.round.streams is set and no stream is named. Put the label of one stream on the item")
	assert.Contains(t, got, "The streams are: build, land.")

	got = streamRefusal(t, roundSettings(), "build")
	assert.Contains(t, got, `REFUSE: stream "build" is not in vars.round.streams. The streams are: none.`)
}

func TestSettings_ARoundWithNoStreamsKeepsItsValuesAndGainsTheTwoStreamKeys(t *testing.T) {
	t.Parallel()

	round := with(roundSettings(), map[string]any{"merge": true, "lane_cap": json.Number("2"), "fix_rounds": json.Number("3")})
	shown, err := settingsOf(t, roundVars(round))
	require.NoError(t, err)

	empty, err := settingsOf(t, roundVars(with(round, map[string]any{"streams": map[string]any{}})))
	require.NoError(t, err)

	assert.Equal(t, shown, empty, "an empty streams dict is no streams")

	assert.Contains(t, shown, `"lane_cap": 2`)
	assert.Contains(t, shown, `"fix_rounds": 3`)
	assert.Contains(t, shown, `"merge": True`)
	assert.Contains(t, shown, `"streams": {}`)
	assert.Contains(t, shown, `"merge_stream": ""`)
}

// oneStream is a round of the one stream of the name, which merges.
func oneStream(name string, block map[string]any) map[string]any {
	round := with(roundSettings(), map[string]any{"label": nil})
	round["streams"] = map[string]any{name: block}
	round["merge_stream"] = name

	return round
}

// ownOf returns the part of the shown settings before the table of streams, which is the resolved stream.
func ownOf(shown string) string {
	own, _, _ := strings.Cut(shown, `"streams":`)

	return own
}

func TestSettings_AStreamNameOfLettersDigitsDashAndUnderscoreIsAccepted(t *testing.T) {
	t.Parallel()

	longest := "a" + strings.Repeat("b", 31)
	require.Len(t, longest, 32, "the long name has the most characters")

	for _, stream := range []string{longest, "a-b_c", "9lives", "x-1"} {
		shown, err := settingsOfStream(t, roundVars(oneStream(stream, streamBlock("only"))), stream)
		require.NoError(t, err, stream)

		assert.Contains(t, shown, `"merge": True`, stream)
	}
}

func TestSettings_AStreamOverridesTheRequeueMinutesAndTheHandoffPercent(t *testing.T) {
	t.Parallel()

	round := streamsRound(map[string]any{"requeue_minutes": json.Number("20"), "handoff_percent": json.Number("70")})
	streamsOf(t, round)["build"] = map[string]any{"label": "build", "requeue_minutes": json.Number("30"), "handoff_percent": json.Number("60")}

	build, err := settingsOfStream(t, roundVars(round), "build")
	require.NoError(t, err)

	assert.Contains(t, ownOf(build), `"requeue_minutes": 30`, "the stream overrides the requeue minutes")
	assert.Contains(t, ownOf(build), `"handoff_percent": 60`, "the stream overrides the handoff percent")

	land, err := settingsOfStream(t, roundVars(round), "land")
	require.NoError(t, err)

	assert.Contains(t, ownOf(land), `"requeue_minutes": 20`, "a stream with no override reads the requeue minutes of the round")
	assert.Contains(t, ownOf(land), `"handoff_percent": 70`, "a stream with no override reads the handoff percent of the round")
}

func TestSettings_AStreamInheritsTheStepsThatTheRoundOverrides(t *testing.T) {
	t.Parallel()

	round := streamsRound(map[string]any{"steps": map[string]any{"fix": streamStep("m-fix", "fam-f")}})

	build, err := settingsOfStream(t, roundVars(round), "build")
	require.NoError(t, err)

	assert.Contains(t, ownOf(build), `"model": "m-fix"`, "a stream that overrides the implement step keeps the fix step of the round")
	assert.Contains(t, ownOf(build), `"model": "m-build"`, "the stream keeps its own implement step")

	land, err := settingsOfStream(t, roundVars(round), "land")
	require.NoError(t, err)

	assert.Contains(t, ownOf(land), `"model": "m-fix"`, "a stream that sets no steps reads the steps of the round")
	assert.NotContains(t, ownOf(land), "m-build", "the steps of build are not the steps of land")
}

func TestSettings_AWaiverThatLetsAStreamsOwnReviewPassIsPublished(t *testing.T) {
	t.Parallel()

	round := oneStream("land", map[string]any{"label": "land", "steps": map[string]any{"review": streamStep("m-r", "fam-x"), "implement": streamStep("m-i", "fam-x")}})
	round["review_family_waiver"] = "one account"

	vars := roundVars(round)
	_, err := settingsOfStream(t, vars, "land")
	require.NoError(t, err)

	assert.Equal(t, "True|one account", publishedWaiverOf(t, vars, `settings(facts(), "land")`))
}

func TestSettings_AWaiverThatLetsTheMergersReviewPassOnAnotherStreamIsPublished(t *testing.T) {
	t.Parallel()

	// Each stream's own review differs from its own implementer steps, so only the pair across the two streams needs the waiver.
	round := streamsRound(map[string]any{"review_family_waiver": "one account"})
	streams := streamsOf(t, round)
	streams["land"] = map[string]any{"label": "land", "steps": map[string]any{"review": streamStep("m-r", "fam-b")}}
	streams["build"] = map[string]any{"label": "build", "steps": map[string]any{"implement": streamStep("m-i", "fam-b"), "review": streamStep("m-r2", "fam-x")}}

	vars := roundVars(round)
	_, err := settingsOfStream(t, vars, "land")
	require.NoError(t, err)

	assert.Equal(t, "True|one account", publishedWaiverOf(t, vars, `settings(facts(), "land")`))
}

func TestStreams_AStreamItemIsRefusedWithoutStreamsAndARoundItemWithThem(t *testing.T) {
	t.Parallel()

	const call = "settings(facts(), _round_stream(item, facts()))"

	for _, test := range []struct {
		name  string
		round map[string]any
		item  string
		want  string
	}{
		{"a round item in a project with streams", streamsRound(nil), "round/integration/s1", "REFUSE: vars.round.streams is set, so start each stream as stream/<name>/integration/s1: run beehest round continue integration/s1 --stream <name>."},
		{"a stream item in a project with no streams", roundSettings(), "stream/land/integration/s1", "REFUSE: vars.round.streams is not set, so start the round as round/integration/s1, not stream/land/integration/s1."},
		{"a stream that the project does not have", streamsRound(nil), "stream/nope/integration/s1", `REFUSE: stream "nope" is not in vars.round.streams. The streams are: build, land.`},
	} {
		shown, err := shownOfItem(t, roundVars(test.round), call, test.item)
		require.Error(t, err, "%s: settings returned %s", test.name, shown)
		assert.Contains(t, err.Error(), test.want, test.name)
	}
}

func TestStreams_TheRoundEntryRefusesAnItemOfTheOtherKindBeforeItAsksForAPass(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name  string
		round map[string]any
		item  string
		want  string
	}{
		{"a round item in a project with streams", streamsRound(nil), "round/integration/s1", "so start each stream as stream/<name>/integration/s1"},
		{"a stream item in a project with no streams", roundSettings(), "stream/land/integration/s1", "so start the round as round/integration/s1, not stream/land/integration/s1"},
	} {
		shown, err := shownOfItem(t, roundVars(test.round), "round(item)", test.item)
		require.Error(t, err, "%s: round returned %s", test.name, shown)
		assert.Contains(t, err.Error(), test.want, test.name)
	}
}

func TestStreams_AStreamItemTakesTheSettingsOfItsStreamAndARoundItemTheOnesOfTheRound(t *testing.T) {
	t.Parallel()

	shown, err := shownOfItem(t, roundVars(streamsRound(nil)), `str(settings(facts(), _round_stream(item, facts()))["lane_cap"]) + "|"`, "stream/build/integration/s1")
	require.NoError(t, err)
	assert.Equal(t, "5", laneCapOf(shown), "the lane cap of the stream build, not the 4 of the round")

	shown, err = shownOfItem(t, roundVars(roundSettings()), `str(settings(facts(), _round_stream(item, facts()))["lane_cap"]) + "|"`, "round/integration/s1")
	require.NoError(t, err)
	assert.Equal(t, "4", laneCapOf(shown))
}

// laneCapOf is the lane cap that the call of the test prints before a bar, without the quotes of its repr: the run adds a line of its own after the shown value.
func laneCapOf(shown string) string {
	before, _, _ := strings.Cut(shown, "|")

	return strings.Trim(before, `"`)
}
