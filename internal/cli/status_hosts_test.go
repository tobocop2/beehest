package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

var hostsReadAt = time.Date(2026, time.December, 8, 9, 30, 0, 0, time.UTC)

// answeredHost is a host that answered: four cores, two of three default slots held and one of the two holders named.
func answeredHost(name string, verdict host.VerdictWord) host.Reading {
	return host.Reading{
		Name: name, Provider: "ssh", State: "up", Verdict: verdict, ReadAt: hostsReadAt,
		Figures: &host.Figures{
			Load: host.LoadAverages{One: 0.42, Five: 0.3, Fifteen: 0.25}, Cores: 4, Waiting: 1, DiskFreeBytes: 41 << 30,
			Slots: []host.SlotUse{
				{Class: "default", Cap: 3, Taken: 2, Jobs: []string{"beehest-job-a"}},
				{Class: "gate", Cap: 1, Taken: 0, Jobs: []string{}},
			},
		},
	}
}

func TestStatus_HostsShowEachHostWithItsFiguresAndItsJobs(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{answeredHost("acc1209", host.VerdictBusy)}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)

	assert.Contains(t, stdout, "\nhosts\nacc1209  ssh  busy  load 0.42 0.30 0.25 on 4 cores  default 2/3  gate 0/1  waiting 1  disk 41G free\n  default  beehest-job-a\n")
}

func TestStatus_ARefusedClassShowsOff(t *testing.T) {
	t.Parallel()

	reading := answeredHost("small", host.VerdictIdle)
	reading.Slots = []host.SlotUse{{Class: "gate", Cap: 1, Jobs: []string{}}, {Class: "mutation", Jobs: []string{}}}

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{reading}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "  gate 0/1  mutation off  waiting 1")

	code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, `{"class":"mutation","cap":0,"taken":0,"jobs":[]}`)
}

func TestStatus_HostsPrintTheWordOfEveryVerdict(t *testing.T) {
	t.Parallel()

	for verdict, want := range map[host.VerdictWord]string{
		host.VerdictDraining:   "h  ssh  draining  load",
		host.VerdictReserved:   "h  ssh  reserved  load",
		host.VerdictOverloaded: "h  ssh  overloaded  load",
		host.VerdictUnderused:  "h  ssh  underused: jobs wait and the load is low; raise slots  load",
		host.VerdictBusy:       "h  ssh  busy  load",
		host.VerdictIdle:       "h  ssh  idle  load",
	} {
		rig := newRig(t)
		rig.steering.hosts = []host.Reading{answeredHost("h", verdict)}

		code, stdout, stderr := rig.execute(t.Context(), "status")
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, want, string(verdict))
	}
}

func TestStatus_HostsShowWhyAHostThatGaveNoAnswerIsUnreadable(t *testing.T) {
	t.Parallel()

	dead := host.Reading{Name: "dead", Provider: "ssh", State: host.StateUnreadable, Verdict: host.VerdictUnreadable, ReadAt: hostsReadAt, Error: "no answer in 10s"}
	gone := host.Reading{Name: "gone", Provider: "ssh", State: "absent", Verdict: host.VerdictUnreadable, ReadAt: hostsReadAt}
	cluster := host.Reading{Name: "cluster", Provider: model.HostProvider("slurm"), Verdict: host.VerdictNotApplicable, ReadAt: hostsReadAt}

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{dead, gone, cluster}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)

	assert.Contains(t, stdout, "\ndead  ssh  unreadable  no answer in 10s\n")
	assert.Contains(t, stdout, "\ngone  ssh  unreadable  the host is absent\n")
	assert.Contains(t, stdout, "\ncluster  slurm  n/a\n")
}

func TestStatus_HostsInJSONAreTheValueThatTheTextPrints(t *testing.T) {
	t.Parallel()

	dead := host.Reading{Name: "dead", Provider: "ssh", State: host.StateUnreadable, Verdict: host.VerdictUnreadable, ReadAt: hostsReadAt, Error: "no answer in 10s"}
	want := []host.Reading{answeredHost("acc1209", host.VerdictBusy), dead}

	rig := newRig(t)
	rig.steering.hosts = want

	code, stdout, stderr := rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)

	var got struct {
		Hosts []host.Reading `json:"hosts"`
	}

	require.NoError(t, json.NewDecoder(strings.NewReader(stdout)).Decode(&got))
	assert.Equal(t, want, got.Hosts)
	assert.Contains(t, stdout, `"verdict":"busy"`)
	assert.Contains(t, stdout, `"verdict":"unreadable"`)
}

func TestStatus_HostsInJSONHaveTheFieldNamesOfTheRuling(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{answeredHost("acc1209", host.VerdictBusy)}

	code, stdout, stderr := rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)

	for _, field := range []string{
		`"name":"acc1209"`, `"provider":"ssh"`, `"state":"up"`, `"verdict":"busy"`, `"read_at":"2026-12-08T09:30:00Z"`,
		`"load":{"one":0.42,"five":0.3,"fifteen":0.25}`, `"cores":4`, `"disk_free_bytes":44023414784`, `"waiting":1`,
		`"slots":[{"class":"default","cap":3,"taken":2,"jobs":["beehest-job-a"]},{"class":"gate","cap":1,"taken":0,"jobs":[]}]`,
	} {
		assert.Contains(t, stdout, field)
	}
}

func TestStatus_NoDeclaredHostShowsNoHostsSection(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)
	assert.NotContains(t, stdout, "hosts")

	code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)
	assert.JSONEq(t, `{"runs":[]}`, stdout)
}

func TestStatus_HostsThatCannotBeBuiltFailTheList(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.hostsErr = errFake

	code, _, stderr := rig.execute(t.Context(), "status")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "fake failure")
}

func TestStatus_AReservedHostShowsTheJobInTextAndJSON(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		whole      host.WholeHost
		text, json string
	}{
		"has it":            {host.WholeHost{Job: "beehest-a"}, "\n  beehest-a has the whole host\n", `"whole_host":{"job":"beehest-a","waiting":false}`},
		"waits for it":      {host.WholeHost{Job: "beehest-a", Waiting: true}, "\n  beehest-a waits for the whole host, so no other job starts\n", `"whole_host":{"job":"beehest-a","waiting":true}`},
		"no name on record": {host.WholeHost{}, "\n  a job with no name on record has the whole host\n", `"whole_host":{"waiting":false}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reading := answeredHost("box", host.VerdictReserved)
			reading.WholeHost = &tc.whole

			rig := newRig(t)
			rig.steering.hosts = []host.Reading{reading}

			code, stdout, stderr := rig.execute(t.Context(), "status")
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, "box  ssh  reserved  load")
			assert.Contains(t, stdout, tc.text)

			code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, tc.json)
		})
	}
}

func TestHostDrain_AHostileNoteIsOneQuotedLine(t *testing.T) {
	t.Parallel()

	note := model.ParseDrainNote("2026-12-27T09:10:00Z ana@desk \x1b[31mred\nnext " + strings.Repeat("a", 10000))
	reading := answeredHost("box", host.VerdictDraining)
	reading.Drain = &host.Drain{By: note.By, Since: &note.Since, Reason: note.Reason, Text: note.String()}

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{reading}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)

	reason := "[31mred next " + strings.Repeat("a", 200-len("[31mred next "))
	assert.Contains(t, stdout, "\n  drained by ana@desk since 2026-12-27 09:10 UTC: \""+reason+"\"\n")
	assert.NotContains(t, stdout, "\x1b")

	code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, `"drain":{"by":"ana@desk","since":"2026-12-27T09:10:00Z","reason":"`+reason+`"}`)
}

func TestStatus_AHostUnderItsFloorSaysSoAndNamesTheCleanup(t *testing.T) {
	t.Parallel()

	at, exit := time.Date(2026, time.December, 8, 9, 12, 0, 0, time.UTC), 0

	for name, tc := range map[string]struct {
		low        host.DiskLow
		text, json string
	}{
		"no inode":     {host.DiskLow{FloorGB: 50, NoInodes: true}, "the work folder has no free inode. Delete files there. The project sets no cleanup_command", `"no_inodes":true`},
		"temp inodes":  {host.DiskLow{FloorGB: 50, TempFolder: "/tmp", TempFreeBytes: new(uint64(3 << 30)), TempNoInodes: true}, "under the floor of 50G. The temporary folder is on /tmp, which has no free inode. Delete files there. The project sets no cleanup_command", `"temp_no_inodes":true`},
		"full temp":    {host.DiskLow{FloorGB: 50, TempFolder: "/tmp", TempFreeBytes: new(uint64(3 << 30))}, "under the floor of 50G. The temporary folder is on /tmp with 3G free. Free space there, or lower `host.disk_floor_gb`. The project sets no cleanup_command", `"temp_folder":"/tmp","temp_free_bytes":3221225472`},
		"no command":   {host.DiskLow{FloorGB: 50}, "under the floor of 50G. The project sets no cleanup_command", `"disk_low":{"floor_gb":50,"cleanup_command":false}`},
		"runs":         {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupRunning, Started: &at}, "under the floor of 50G. The cleanup runs since 09:12 UTC", `"cleanup":"running","started":"2026-12-08T09:12:00Z"`},
		"waits":        {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupBusy}, "under the floor of 50G. The cleanup waits until the jobs end", `"cleanup":"waiting"`},
		"record lost":  {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupUnreadable}, "under the floor of 50G. The record of the last cleanup cannot be read. The next job starts the cleanup", `"cleanup":"unreadable"`},
		"did not help": {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupEnded, Recent: true, Started: &at, Ended: &at, Exit: &exit}, "under the floor of 50G. The cleanup ended at 09:12 UTC with exit 0 and did not free enough", `"cleanup":"ended","recent":true,"started":"2026-12-08T09:12:00Z","ended":"2026-12-08T09:12:00Z","exit":0`},
		"stopped":      {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupStopped, Recent: true, Started: &at}, "under the floor of 50G. The cleanup that started at 09:12 UTC was stopped and did not free enough", `"cleanup":"stopped"`},
		"no run yet":   {host.DiskLow{FloorGB: 50, Command: true}, "under the floor of 50G. No run of the cleanup is on record. The next job starts it", `"cleanup_command":true}`},
		"clock back":   {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupEnded, ClockBack: true, Started: &at, Ended: &at, Exit: &exit}, "under the floor of 50G. The last cleanup ended at 2026-12-08 09:12 UTC with exit 0. The clock of the host went back since then. It starts again with the next job", `"clock_went_back":true`},
		"no start":     {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupRunning}, "under the floor of 50G. The cleanup runs since an unknown time", `"cleanup":"running"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reading := answeredHost("box", host.VerdictDiskLow)
			reading.DiskLow = &tc.low

			if tc.low.Cleanup == model.CleanupRunning {
				reading.WholeHost = &host.WholeHost{Job: "beehest-cleanup"}
			}

			rig := newRig(t)
			rig.steering.hosts = []host.Reading{reading}

			code, stdout, stderr := rig.execute(t.Context(), "status")
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, "box  ssh  disk_low  load")
			assert.Contains(t, stdout, "\n  "+tc.text+"\n")
			assert.NotContains(t, stdout, "has the whole host", "the cleanup is no job of a user")

			code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, tc.json)
		})
	}
}

func TestStatus_AWaitingJobOfAHostShowsItsRunAndWhatItWaitsFor(t *testing.T) {
	t.Parallel()

	reading := answeredHost("box", host.VerdictReserved)
	reading.Waits = []host.JobWait{{Job: "beehest-b", Run: "item-7-r1", Text: "waits for a slot"}, {Job: "beehest-c", Text: "waits for the end of the drain of this host"}}

	rig := newRig(t)
	rig.steering.hosts = []host.Reading{reading}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "\n  job beehest-b of run item-7-r1 waits for a slot\n  job beehest-c waits for the end of the drain of this host\n")

	code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, `"waits":[{"job":"beehest-b","run":"item-7-r1","text":"waits for a slot"}`)
}
