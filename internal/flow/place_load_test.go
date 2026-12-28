package flow

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// These tests rank hosts whose readings differ in more than their free gate slots.

// atLoad is a ready host with a known load per core.
func atLoad(load float64) host.Candidate {
	return host.Candidate{Ready: true, Load: load, LoadKnown: true}
}

// ranked is the host that a gate gets among declared, in that order. Each host has slots gate slots and the reading in shown, and jobs lists the gates of this engine.
func ranked(t *testing.T, declared []string, slots map[string]int, shown map[string]host.Candidate, jobs lister) string {
	t.Helper()

	h, hosts := placeHarness(t, declared)
	hosts.shown = shown
	h.slots = func(_, name, _ string) (SlotGrant, error) { return SlotGrant{Host: name, Count: slots[name]}, nil }

	in := ExclusiveInput{Kind: kindGate, Project: "demo", Hosts: declared, HostKey: hostKeyPrefix + declared[0], SlotCount: slots[declared[0]]}

	chosen, err := h.opened(t).rankHosts(t.Context(), in, jobs)
	require.NoError(t, err)
	assert.Equal(t, slots[chosen.Host], chosen.Count, "the gate queues with the count of its host")

	return chosen.Host
}

func TestPlaceOnHost_EqualSlotsGoToTheHostWithTheLowerLoadPerCore(t *testing.T) {
	t.Parallel()

	// Both hosts have a load average of 8: A on 8 cores and B on 32.
	shown := map[string]host.Candidate{"A": atLoad(1), "B": atLoad(0.25)}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, map[string]int{"A": 2, "B": 2}, shown, jobsOn()))
}

func TestPlaceOnHost_MoreFreeSlotsWinOverALowerLoad(t *testing.T) {
	t.Parallel()

	shown := map[string]host.Candidate{"A": atLoad(0.1), "B": atLoad(0.9)}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, map[string]int{"A": 1, "B": 2}, shown, jobsOn()))
}

func TestPlaceOnHost_MoreFreeSlotsWinOverAKnownLoad(t *testing.T) {
	t.Parallel()

	shown := map[string]host.Candidate{"A": atLoad(0.1), "B": {Ready: true}}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, map[string]int{"A": 1, "B": 2}, shown, jobsOn()))
}

func TestPlaceOnHost_AHostOverItsOwnLimitIsSkippedWhileAnotherIsReady(t *testing.T) {
	t.Parallel()

	over := atLoad(3)
	over.Over = true

	shown := map[string]host.Candidate{"A": over, "B": atLoad(0.5)}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, map[string]int{"A": 4, "B": 1}, shown, jobsOn()), "one free slot under the limit wins over four on a host over it")
}

func TestPlaceOnHost_WhenEachHostIsOverItsLimitTheFreeSlotsDecide(t *testing.T) {
	t.Parallel()

	low, high := atLoad(2), atLoad(3)
	low.Over, high.Over = true, true

	shown := map[string]host.Candidate{"A": low, "B": high}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, map[string]int{"A": 1, "B": 4}, shown, jobsOn()))
}

func TestPlaceOnHost_AHostWithNoLoadReadingComesAfterOneWithAReading(t *testing.T) {
	t.Parallel()

	shown := map[string]host.Candidate{"unread": {Ready: true}, "read": atLoad(5)}
	slots := map[string]int{"unread": 2, "read": 2}

	for _, declared := range [][]string{{"unread", "read"}, {"read", "unread"}} {
		assert.Equal(t, "read", ranked(t, declared, slots, shown, jobsOn()), "the order %v", declared)
	}

	none := map[string]host.Candidate{"unread": {Ready: true}, "read": {Ready: true}}
	assert.Equal(t, "unread", ranked(t, []string{"unread", "read"}, slots, none, jobsOn()), "two hosts with no reading are equal, so the first of the list wins")
}

func TestPlaceOnHost_AReservedHostIsChosenOnlyWhenNoOtherIsReady(t *testing.T) {
	t.Parallel()

	reserved := atLoad(0)
	reserved.Reserved = true

	slots := map[string]int{"A": 1, "B": 1}
	shown := map[string]host.Candidate{"A": reserved, "B": atLoad(0.9)}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, slots, shown, jobsOn("B", "B")), "a full host opens before a host that one job has whole")

	shown["B"] = host.Candidate{}
	assert.Equal(t, "A", ranked(t, []string{"A", "B"}, slots, shown, jobsOn()), "B is down, so the gate waits on the reserved host")
}

func TestPlaceOnHost_ASlotThatAnotherEngineHoldsIsNotFree(t *testing.T) {
	t.Parallel()

	held := atLoad(0)
	held.Gates = 2

	slots := map[string]int{"A": 2, "B": 2}
	shown := map[string]host.Candidate{"A": held, "B": atLoad(0.9)}

	assert.Equal(t, "B", ranked(t, []string{"A", "B"}, slots, shown, jobsOn()), "this engine has no job on A, and both slots of A are held")
	assert.Equal(t, "A", ranked(t, []string{"A", "B"}, slots, shown, jobsOn("A", "A", "B", "B", "B")), "the slots that the jobs of this engine hold are counted once")
}

func TestWarnUnread_SaysWhetherTheHostIsSkippedOrOnlyItsLoadIsNotKnown(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		read host.Candidate
		want string
	}{
		"the host cannot be read":     {read: host.Candidate{Name: "A", Err: errReadHost}, want: "the build host is skipped for this gate"},
		"only the load has no answer": {read: host.Candidate{Name: "A", Ready: true, Err: errReadHost}, want: "the load of the build host is not known for this gate"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			engine := &Engine{logger: slog.New(slog.NewTextHandler(&out, nil))}
			engine.warnUnread(t.Context(), "demo", row.read)

			assert.Contains(t, out.String(), row.want)
			assert.Contains(t, out.String(), "host=A")
		})
	}
}

// refusingFacts is a project with one list of hosts, where each host in slots has that number of gate slots.
func refusingFacts(declared []string, slots map[string]int) func(string) model.Project {
	return func(name string) model.Project {
		project := declaredFacts(declared)(name)
		project.LikeHosts, project.ClusterHosts = true, map[string]*model.HostConfig{}

		for _, cluster := range declared {
			project.ClusterHosts[cluster] = &model.HostConfig{GateSlots: slots[cluster]}
		}

		project.Host = project.ClusterHosts[declared[0]]

		return project
	}
}

func TestPlaceOnHost_AHostWithNoGateSlotsGetsNoGateWhenNoHostIsReady(t *testing.T) {
	t.Parallel()

	h, hosts := placeHarness(t, []string{"none", "A", "B"})
	h.facts = refusingFacts([]string{"none", "A", "B"}, map[string]int{"A": 1, "B": 1})
	hosts.down = map[string]bool{"none": true, "A": true, "B": true}
	engine := h.opened(t)

	queued, err := engine.placeOnHost(ExclusiveInput{Kind: kindGate, Project: "demo", Item: "1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"A", "B"}, queued.Hosts, "a host that takes no gate is no candidate")

	chosen, err := engine.rankHosts(t.Context(), queued, jobsOn())
	require.NoError(t, err)
	assert.Equal(t, "A", chosen.Host, "the first host of the list that takes gates")
}

func TestPlaceOnHost_ACandidateWhoseGateSlotsAreNowZeroIsSkippedWithAWarning(t *testing.T) {
	t.Parallel()

	for name, row := range map[string]struct {
		slots map[string]int
		down  map[string]bool
		want  placement
		err   error
	}{
		"another host is ready":  {slots: map[string]int{"B": 2}, want: placement{Host: "B", Count: 2}},
		"no other host is ready": {slots: map[string]int{"B": 2}, down: map[string]bool{"B": true}, want: placement{Host: "B", Count: 2}},
		"no host takes gates":    {err: errSlotsOff},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			h, hosts := placeHarness(t, []string{"A", "B"})
			h.facts, hosts.down = refusingFacts([]string{"A", "B"}, row.slots), row.down
			h.slots = func(_, name, _ string) (SlotGrant, error) {
				if row.slots[name] == 0 {
					return SlotGrant{}, errSlotsOff
				}

				return SlotGrant{Host: name, Count: row.slots[name]}, nil
			}
			engine := h.opened(t)
			engine.logger = slog.New(slog.NewTextHandler(&out, nil))
			in := ExclusiveInput{Kind: kindGate, Project: "demo", Hosts: []string{"A", "B"}, HostKey: hostKeyPrefix + "A", SlotCount: 1}

			chosen, err := engine.rankHosts(t.Context(), in, jobsOn())
			require.ErrorIs(t, err, row.err)
			assert.Equal(t, row.want.Count, chosen.Count)
			assert.Contains(t, out.String(), "its gate_slots is 0")
			assert.Contains(t, out.String(), "host=A")

			if row.err == nil {
				assert.Equal(t, row.want, chosen)
			}
		})
	}
}

func TestPlaceOnHost_AProgramGateOfAProjectWhoseFirstHostTakesNoGateRunsOnTheHostWhoseSlotItTakes(t *testing.T) {
	t.Parallel()

	h, _ := placeHarness(t, []string{"none", "A", "B"})
	h.facts = refusingFacts([]string{"none", "A", "B"}, map[string]int{"A": 1, "B": 1})

	queued, err := h.opened(t).placeOnHost(ExclusiveInput{Kind: kindGate, Project: "demo", Item: "1", Request: CommandRequest{Run: []string{"make"}, Host: "build"}})
	require.NoError(t, err)
	assert.Empty(t, queued.Hosts, "a program gate is not placed")
	assert.Equal(t, hostKeyPrefix+"A", queued.HostKey)
	assert.Equal(t, "A", queued.Request.BuildHost)
}

func TestGatesWaiting_AHostThatTakesNoGateHasNoneAndIsNotRefused(t *testing.T) {
	t.Parallel()

	h, _ := placeHarness(t, []string{"none", "A"})
	h.facts = refusingFacts([]string{"none", "A"}, map[string]int{"A": 1})
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{}, errReadHost }

	waiting, err := h.opened(t).gatesWaiting("demo", jobsOn("none"))("none")
	require.NoError(t, err, "host_up can start a host that runs only commands")
	assert.Zero(t, waiting)
}

func TestPlaceOnHost_TheOnlyHostThatTakesGatesGetsTheGateAndIsNotRead(t *testing.T) {
	t.Parallel()

	h, hosts := placeHarness(t, []string{"none", "A"})
	h.facts = refusingFacts([]string{"none", "A"}, map[string]int{"A": 1})

	queued, err := h.opened(t).placeOnHost(ExclusiveInput{Kind: kindGate, Project: "demo", Item: "1"})
	require.NoError(t, err)
	assert.Empty(t, queued.Hosts, "one host is no choice")
	assert.Equal(t, hostKeyPrefix+"A", queued.HostKey)
	assert.Equal(t, "A", queued.Request.BuildHost, "the gate runs on the host whose slot it takes")
	assert.Zero(t, hosts.readCount())
}
