package host

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// slotWords is the count of words that say a job waits for a slot: the word itself, the class and the count.
const slotWords = 3

// WaitText says what the job unit waits for, which jobs have that place, and for a canceled one the command that frees it.
// The load shows who has the place now. It is empty for words that beehest does not read.
func WaitText(unit string, waitsFor []string, load model.HostLoad) string {
	if len(waitsFor) == 0 {
		return ""
	}

	switch waitsFor[0] {
	case WaitsForDrain:
		return "waits for the end of the drain of this host"
	case WaitsForWhole:
		return heldText("waits for the job that takes the whole host", unit, wholeHolders(load.Whole))
	case WaitsForJobs:
		return heldText("waits for the running jobs, because it takes the whole host", unit, load.Shared)
	case WaitsForSlot:
		if len(waitsFor) == slotWords {
			return slotText(unit, waitsFor[1], waitsFor[2], load.Held)
		}
	}

	return ""
}

// wholeHolders is the job that has the whole host or its turn, and none when the host names no unit.
func wholeHolders(whole model.WholeHostUse) []model.HostUnit {
	if whole.Unit == "" {
		return nil
	}

	return []model.HostUnit{{Unit: whole.Unit, Canceled: whole.Canceled}}
}

// slotText says what a job with a slot of the class waits for. A job waits with a free slot while the load or memory limit of the host keeps it out,
// so the text then names no holder: none of them keeps the job out. A count that is no number gives no holder too.
func slotText(unit, class, count string, held []model.SlotHolder) string {
	wait := "waits for a slot of the class " + class

	last, err := strconv.Atoi(count)
	if err != nil {
		return wait
	}

	taken := slices.DeleteFunc(slices.Clone(held), func(holder model.SlotHolder) bool { return holder.Class != class || holder.Lock > last })
	if len(taken) < last {
		return "waits to start; a slot of the class " + class + " is free"
	}

	return heldText(wait, unit, slotHolders(taken))
}

// slotHolders are the jobs that hold the taken slots. A slot whose holder has no unit names no job.
func slotHolders(taken []model.SlotHolder) []model.HostUnit {
	var units []model.HostUnit

	for _, holder := range taken {
		if holder.Unit != "" {
			units = append(units, model.HostUnit{Unit: strings.TrimSuffix(holder.Unit, ".service"), Canceled: holder.Canceled})
		}
	}

	return units
}

// heldText adds to what a job waits for the jobs that have the place, without the job itself, and the command that stops the canceled ones.
func heldText(wait, unit string, holders []model.HostUnit) string {
	holders = slices.DeleteFunc(slices.Clone(holders), func(holder model.HostUnit) bool { return holder.Unit == unit })
	if len(holders) == 0 {
		return wait
	}

	names, canceled := holderNames(holders)

	has := " has the place"
	if len(holders) > 1 {
		has = " have the places"
	}

	text := wait + "; " + strings.Join(names, " and ") + has
	if len(canceled) > 0 {
		text += "; free it with `systemctl --user stop " + strings.Join(canceled, " ") + "` on the host; if the place stays held after that, end the program of the job by hand"
	}

	return text
}

// holderNames names each holder, and lists the units of the canceled ones.
func holderNames(holders []model.HostUnit) (names, canceled []string) {
	for _, holder := range holders {
		name := "job " + holder.Unit

		if holder.Canceled {
			name += " (canceled)"
			canceled = append(canceled, holder.Unit)
		}

		names = append(names, name)
	}

	return names, canceled
}
