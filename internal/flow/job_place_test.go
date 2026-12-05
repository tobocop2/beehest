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

// queuedPlaceGate sends the place that the host job of a gate carries to places, and holds the gate until the test lets it end.
type queuedPlaceGate struct {
	supersedeGate

	places chan uint
}

func (g queuedPlaceGate) Submit(ctx context.Context, _, _, _, _, _, _ string, _ model.Slot) (GateJob, error) {
	g.places <- host.Place(ctx)

	return GateJob{ID: "job-place", Head: gatedHead}, nil
}

func TestJobPlace_TheHostJobOfAGateCarriesItsPlaceInTheQueue(t *testing.T) {
	t.Parallel()

	gated := queuedPlaceGate{supersedeGate: newSupersedeGate(""), places: make(chan uint, 1)}

	h := newHarness(t)
	h.forge.state = review.Standing{Number: testPull, Head: "A"}
	h.slots = func(_, cluster, _ string) (SlotGrant, error) { return SlotGrant{Host: cluster, Count: 1}, nil }

	engine := launchHostEngine(t, h, gated)
	ended := queueHostGate(engine, testProject, testItem, "A", "box")

	assert.Equal(t, priorityNormal, receive(t, gated.places), "a gate of an item with no severity carries the normal place")

	close(gated.release)
	require.NoError(t, receive(t, ended).err)
}

func TestJobPlace_TheHostJobOfACommandCarriesThePlaceOfItsItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.items.severities = map[string]string{"21": string(model.SeverityP0)}
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	text := "def worker(item):\n    command(name = \"w\", run = [\"w\"], host = \"build\")\n\ndef main(item):\n    gather(spawn(items = [\"21\"], entry = \"worker\"))\n"
	_, err := walkText(t, h, text)

	require.NoError(t, err)

	var places []uint

	for _, request := range h.commands.requests {
		if request.Item == "21" {
			places = append(places, request.Place)
		}
	}

	assert.Equal(t, []uint{priorityP0}, places, "the command of a P0 item carries place 1")
}

func TestExclusiveInput_PlacedCarriesThePriorityAndKeepsTheRequest(t *testing.T) {
	t.Parallel()

	in := ExclusiveInput{Priority: 3, Request: CommandRequest{Item: "7", SlotClass: "mutation"}}

	assert.Equal(t, CommandRequest{Item: "7", SlotClass: "mutation", Place: 3}, in.placed())
	assert.Zero(t, in.Request.Place, "the input keeps the request that it holds")
}
