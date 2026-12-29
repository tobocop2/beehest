package host_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestWaitText_NamesTheJobsThatHaveThePlaceNow(t *testing.T) {
	t.Parallel()

	load := model.HostLoad{
		Held: []model.SlotHolder{
			{Class: "gate", Lock: 1, Unit: "beehest-a.service", Canceled: true},
			{Class: "gate", Lock: 2, Unit: "beehest-b.service", Canceled: true},
			{Class: "gate", Lock: 3, Unit: "beehest-c.service"},
			{Class: "full", Lock: 1},
			{Class: "bench", Lock: 1, Unit: "beehest-d.service"},
		},
		Shared: []model.HostUnit{{Unit: "beehest-me"}},
	}

	for name, c := range map[string]struct {
		waitsFor []string
		want     string
	}{
		"a_holder_with_no_unit": {[]string{"slot", "full", "1"}, "waits for a slot of the class full"},
		"a_free_slot":           {[]string{"slot", "gate", "4"}, "waits to start; a slot of the class gate is free"},
		"two_canceled_holders": {[]string{"slot", "gate", "2"}, "waits for a slot of the class gate; job beehest-a (canceled) and job beehest-b (canceled) have the places; " +
			"free it with `systemctl --user stop beehest-a beehest-b` on the host; if the place stays held after that, end the program of the job by hand"},
		"no_holder":            {[]string{"slot", "other", "1"}, "waits to start; a slot of the class other is free"},
		"no_whole_host_holder": {[]string{"whole"}, "waits for the job that takes the whole host"},
		"only_the_job_itself":  {[]string{"jobs"}, "waits for the running jobs, because it takes the whole host"},
		"a_drain":              {[]string{"drain"}, "waits for the end of the drain of this host"},
		"a_bad_count":          {[]string{"slot", "gate", "x"}, "waits for a slot of the class gate"},
		"no_count":             {[]string{"slot", "gate"}, ""},
		"an_unknown_word":      {[]string{"other"}, ""},
		"no_word":              {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, host.WaitText("beehest-me", c.waitsFor, load))
		})
	}
}

func TestReadHosts_TheReadingSaysWhatEachWaitingJobWaitsFor(t *testing.T) {
	t.Parallel()

	load := model.HostLoad{
		Whole: model.WholeHostUse{Held: true, Unit: "beehest-a"},
		Waits: []model.HostWait{
			{Unit: "beehest-b", Key: "item-7-r1-2:4", For: []string{"whole"}},
			{Unit: "beehest-c", Key: "-", For: []string{"drain"}},
			{Unit: "beehest-d", Key: "-", For: []string{"other"}},
		},
	}
	one := host.Declared{Name: "box", Provider: "ssh", Reader: &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load}}

	got := host.ReadHosts(t.Context(), []host.Declared{one}, func() time.Time { return readAt }, time.Minute)

	assert.Equal(t, []host.JobWait{
		{Job: "beehest-b", Run: "item-7-r1-2", Text: "waits for the job that takes the whole host; job beehest-a has the place"},
		{Job: "beehest-c", Text: "waits for the end of the drain of this host"},
	}, got[0].Waits)
}
