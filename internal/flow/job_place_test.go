package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

// queuedPlaceGate sends the place that the wait for the host job of a gate carries to places, and holds the gate until the test lets it end.
type queuedPlaceGate struct {
	supersedeGate

	places chan uint
}

func (g queuedPlaceGate) Run(ctx context.Context, project, item, cluster string, job GateJob) (GateResult, error) {
	g.places <- host.Place(ctx)

	return g.supersedeGate.Run(ctx, project, item, cluster, job)
}

func TestJobPlace_TheWaitForTheHostJobOfAGateCarriesThePlaceOfItsItem(t *testing.T) {
	t.Parallel()

	gated := queuedPlaceGate{supersedeGate: newSupersedeGate(""), places: make(chan uint, 1)}

	h := newHarness(t)
	h.forge.state = review.Standing{Number: testPull, Head: "A"}
	h.slots = func(_, cluster, _ string) (SlotGrant, error) { return SlotGrant{Host: cluster, Count: 1}, nil }

	engine := launchHostEngine(t, h, gated)
	ended := queueHostGateAt(engine, "A", CommandRequest{Project: testProject, Item: testItem, BuildHost: "box"}, model.SeverityP0)

	assert.Equal(t, priorityP0, receive(t, gated.places), "the wait for the gate of a P0 item carries place 1, which a constant of the normal place would not")

	close(gated.release)
	require.NoError(t, receive(t, ended).err)
}

func TestJobPlace_TheProgramRunOfACommandCarriesThePlaceOfItsItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.items.severities = map[string]string{"21": string(model.SeverityP0)}
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	text := "def worker(item):\n    command(name = \"w\", run = [\"w\"], host = \"build\")\n\ndef main(item):\n    gather(spawn(items = [\"21\"], entry = \"worker\"), failure = \"return\")\n"
	_, err := walkText(t, h, text)

	require.NoError(t, err)
	assert.Equal(t, []uint{priorityP0}, placesOf(h, "w"), "the command of a P0 item carries place 1")
}

func TestJobPlace_TheWaitForAHostJobOfACommandCarriesThePlaceOfItsItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.items.severities = map[string]string{"21": string(model.SeverityP0)}
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs

	text := "def worker(item):\n    command(name = \"w\", run = [\"w\"], host = \"build\", slots = \"mutation\")\n\ndef main(item):\n    gather(spawn(items = [\"21\"], entry = \"worker\"), failure = \"return\")\n"
	_, err := walkText(t, h, text)

	require.NoError(t, err)
	require.Equal(t, []string{"w"}, jobs.submits, "the command runs as a host job with a submit and a wait")

	places := make([]uint, 0, len(jobs.awaitRequests))
	for _, request := range jobs.awaitRequests {
		places = append(places, request.Place)
	}

	assert.Equal(t, []uint{priorityP0}, places, "the wait of a P0 item carries place 1: the disk guard reads it when the wait begins, also after a restart")
}

func TestJobPlace_TheProgramGateOfAnItemCarriesItsPlace(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.items.severities = map[string]string{"21": string(model.SeverityP0)}

	text := "def worker(item):\n    gate(run = [\"check\"])\n\ndef main(item):\n    gather(spawn(items = [\"21\"], entry = \"worker\"), failure = \"return\")\n"
	_, err := walkText(t, h, text)

	require.NoError(t, err)
	assert.Equal(t, []uint{priorityP0}, placesOf(h, "check"), "the program gate of a P0 item carries place 1")
}

// placesOf returns the place of each program request of the item 21 whose command line starts with the word.
func placesOf(h *harness, word string) []uint {
	var places []uint

	for _, request := range h.commands.requests {
		if request.Item == "21" && len(request.Run) > 0 && request.Run[0] == word {
			places = append(places, request.Place)
		}
	}

	return places
}

func TestExclusiveInput_PlacedCarriesThePriorityAndKeepsTheRequest(t *testing.T) {
	t.Parallel()

	in := ExclusiveInput{Priority: 3, Request: CommandRequest{Item: "7", SlotClass: "mutation"}}

	assert.Equal(t, CommandRequest{Item: "7", SlotClass: "mutation", Place: 3}, in.placed())
	assert.Zero(t, in.Request.Place, "the input keeps the request that it holds")
}
