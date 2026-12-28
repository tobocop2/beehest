package host_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

var verdictCaps = map[string]int{model.DefaultClass: 3, model.GateClass: 1}

// reading is a host reading of four cores with the load of one minute, the waiting jobs and one held slot for each class name.
func reading(one float64, waiting int, held ...string) model.HostLoad {
	load := model.HostLoad{One: one, Cores: 4, Waiting: waiting}

	for i, class := range held {
		load.Held = append(load.Held, model.SlotHolder{Class: class, Lock: i + 1})
	}

	return load
}

func readingWithPressure(one, pressure float64) model.HostLoad {
	load := reading(one, 0)
	load.Pressure = pressure
	load.PressureKnown = true

	return load
}

// overloadedByPressureWithAWaitingJob is a low load with a held slot and a waiting job under a memory pressure of 50 percent.
func overloadedByPressureWithAWaitingJob() model.HostLoad {
	load := readingWithPressure(0.1, 50)
	load.Waiting = 1
	load.Held = []model.SlotHolder{{Class: model.DefaultClass, Lock: 1}}

	return load
}

// reservedReading is a reading with a job that has the whole host, a held slot and a waiting job.
func reservedReading(one float64) model.HostLoad {
	load := reading(one, 1, model.DefaultClass)
	load.Whole = model.WholeHostUse{Held: true, Unit: "beehest-a"}

	return load
}

// lowReading is a reading with 10 GB of free space. A unit that is not empty has the whole host.
func lowReading(one float64, unit string, cleanup model.CleanupState) model.HostLoad {
	load := reading(one, 0)
	load.Disk = model.DiskReading{FreeBytes: 10 * gb, Readable: true}
	load.Whole = model.WholeHostUse{Held: unit != "", Unit: unit}
	load.Cleanup.State = cleanup

	return load
}

func TestVerdict_ReturnsTheWordForEachRowOfTheRuling(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   host.VerdictInput
		want host.VerdictWord
	}{
		{"unreadable_when_the_read_failed", host.VerdictInput{Unreadable: true, State: model.HostDraining, Load: reading(9, 2, model.DefaultClass)}, host.VerdictUnreadable},
		{"unreadable_when_the_reading_has_no_cores", host.VerdictInput{Load: model.HostLoad{One: 1}}, host.VerdictUnreadable},
		{"unreadable_when_the_host_is_absent_though_a_reading_says_idle", host.VerdictInput{State: model.HostAbsent, Load: reading(0.1, 0)}, host.VerdictUnreadable},
		{"unreadable_when_the_host_is_absent_though_a_reading_says_busy", host.VerdictInput{State: model.HostAbsent, Caps: verdictCaps, Load: reading(2.04, 1, model.DefaultClass)}, host.VerdictUnreadable},
		{"unreadable_when_the_host_is_absent_though_a_reading_says_overloaded", host.VerdictInput{State: model.HostAbsent, Load: reading(9, 0)}, host.VerdictUnreadable},
		{"unreadable_when_the_host_is_absent_and_the_read_failed", host.VerdictInput{State: model.HostAbsent, Unreadable: true}, host.VerdictUnreadable},
		{"draining_beats_overloaded", host.VerdictInput{State: model.HostDraining, Load: reading(9, 2, model.DefaultClass)}, host.VerdictDraining},
		{"draining_beats_reserved", host.VerdictInput{State: model.HostDraining, Load: reservedReading(9)}, host.VerdictDraining},
		{"reserved_beats_overloaded", host.VerdictInput{State: model.HostUp, Load: reservedReading(9)}, host.VerdictReserved},
		{"reserved_beats_busy_and_underused", host.VerdictInput{Caps: verdictCaps, Load: reservedReading(0.1)}, host.VerdictReserved},
		{"a_wait_for_the_whole_host_is_not_reserved", host.VerdictInput{State: model.HostUp, Caps: verdictCaps, Load: model.HostLoad{One: 3, Cores: 4, Waiting: 1, Whole: model.WholeHostUse{Waiting: true}}}, host.VerdictBusy},
		{"reserved_beats_disk_low", host.VerdictInput{State: model.HostUp, FloorGB: 50, Load: lowReading(9, "beehest-a", model.CleanupEnded)}, host.VerdictReserved},
		{"the_cleanup_of_a_host_under_its_floor_is_disk_low", host.VerdictInput{State: model.HostUp, FloorGB: 50, Load: lowReading(9, "beehest-cleanup", model.CleanupRunning)}, host.VerdictDiskLow},
		{"the_cleanup_of_a_host_over_its_floor_is_reserved", host.VerdictInput{State: model.HostUp, FloorGB: 5, Load: lowReading(9, "beehest-cleanup", model.CleanupRunning)}, host.VerdictReserved},
		{"draining_beats_disk_low", host.VerdictInput{State: model.HostDraining, FloorGB: 50, Load: lowReading(9, "", "")}, host.VerdictDraining},
		{"disk_low_beats_overloaded", host.VerdictInput{State: model.HostUp, FloorGB: 50, Load: lowReading(9, "", "")}, host.VerdictDiskLow},
		{"a_host_with_no_floor_is_never_disk_low", host.VerdictInput{State: model.HostUp, Load: lowReading(0.1, "", "")}, host.VerdictIdle},
		{"overloaded_over_the_default_limit", host.VerdictInput{State: model.HostUp, Load: reading(4.04, 0)}, host.VerdictOverloaded},
		{"not_overloaded_exactly_at_the_default_limit", host.VerdictInput{State: model.HostUp, Load: reading(4, 0)}, host.VerdictIdle},
		{"overloaded_beats_busy_by_a_held_slot", host.VerdictInput{Caps: verdictCaps, Load: reading(6, 0, model.DefaultClass)}, host.VerdictOverloaded},
		{"overloaded_beats_busy_by_a_waiting_job", host.VerdictInput{Caps: verdictCaps, Load: reading(6, 2)}, host.VerdictOverloaded},
		{"overloaded_beats_underused", host.VerdictInput{Caps: verdictCaps, Load: reading(1.6, 1), Limits: host.Admission{TargetLoad: 0.3}}, host.VerdictOverloaded},
		{"overloaded_beats_underused_busy_and_idle_together", host.VerdictInput{Caps: verdictCaps, Load: overloadedByPressureWithAWaitingJob(), Limits: host.Admission{MaxPressure: 20}}, host.VerdictOverloaded},
		{"cap_of_zero_is_not_a_taken_slot", host.VerdictInput{Caps: map[string]int{model.DefaultClass: 0}, Load: reading(0.1, 0, model.DefaultClass)}, host.VerdictIdle},
		{"overloaded_over_the_target_load", host.VerdictInput{Load: reading(2.2, 0), Limits: host.Admission{TargetLoad: 0.5}}, host.VerdictOverloaded},
		{"not_overloaded_exactly_at_the_target_load", host.VerdictInput{Load: reading(2, 0), Limits: host.Admission{TargetLoad: 0.5}}, host.VerdictIdle},
		{"target_load_above_the_default_keeps_a_loaded_host_usable", host.VerdictInput{Load: reading(6, 0), Limits: host.Admission{TargetLoad: 2}}, host.VerdictIdle},
		{"overloaded_over_the_memory_pressure", host.VerdictInput{Load: readingWithPressure(0, 20.5), Limits: host.Admission{MaxPressure: 20}}, host.VerdictOverloaded},
		{"not_overloaded_exactly_at_the_memory_pressure", host.VerdictInput{Load: readingWithPressure(0, 20), Limits: host.Admission{MaxPressure: 20}}, host.VerdictIdle},
		{"pressure_is_ignored_when_the_key_is_not_set", host.VerdictInput{Load: readingWithPressure(0, 99)}, host.VerdictIdle},
		{"pressure_is_ignored_when_the_host_has_no_pressure_file", host.VerdictInput{Load: model.HostLoad{Cores: 4, Pressure: 99}, Limits: host.Admission{MaxPressure: 20}}, host.VerdictIdle},
		{"underused_when_jobs_wait_and_the_load_is_low", host.VerdictInput{Caps: verdictCaps, Load: reading(1, 2, model.DefaultClass, model.DefaultClass, model.DefaultClass)}, host.VerdictUnderused},
		{"underused_exactly_at_half_a_load_for_each_core", host.VerdictInput{Caps: verdictCaps, Load: reading(2, 1, model.DefaultClass)}, host.VerdictUnderused},
		{"busy_when_jobs_wait_over_half_a_load_for_each_core", host.VerdictInput{Caps: verdictCaps, Load: reading(2.04, 1, model.DefaultClass)}, host.VerdictBusy},
		{"underused_when_jobs_wait_and_no_slot_is_taken", host.VerdictInput{Caps: verdictCaps, Load: reading(0, 1)}, host.VerdictUnderused},
		{"busy_when_jobs_wait_with_no_slot_taken_and_the_load_is_over_half", host.VerdictInput{Caps: verdictCaps, Load: reading(3, 1)}, host.VerdictBusy},
		{"busy_when_a_slot_is_taken", host.VerdictInput{Caps: verdictCaps, Load: reading(0.1, 0, model.GateClass)}, host.VerdictBusy},
		{"idle_when_a_held_slot_is_of_a_class_with_no_cap", host.VerdictInput{Caps: verdictCaps, Load: reading(0.1, 0, "retired")}, host.VerdictIdle},
		{"idle_when_no_slot_is_taken_and_no_job_waits", host.VerdictInput{State: model.HostUp, Caps: verdictCaps, Load: reading(0.1, 0)}, host.VerdictIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, host.Verdict(tc.in))
		})
	}
}

func TestVerdict_NamesEachVerdictWithTheWordOfTheStatusLine(t *testing.T) {
	t.Parallel()

	words := map[host.VerdictWord]string{
		host.VerdictUnreadable: "unreadable",
		host.VerdictDraining:   "draining",
		host.VerdictOverloaded: "overloaded",
		host.VerdictUnderused:  "underused",
		host.VerdictBusy:       "busy",
		host.VerdictIdle:       "idle",
	}

	for verdict, word := range words {
		assert.Equal(t, word, string(verdict))
	}
}
