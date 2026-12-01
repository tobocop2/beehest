package model

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// AdmissionText lists the admission keys that the host sets, as the project file writes them. A key that is off is left out. It is empty when the host sets none.
func (h HostConfig) AdmissionText() string {
	var keys []string

	if h.MaxMemoryPressure > 0 {
		keys = append(keys, fmt.Sprintf("max_memory_pressure = %d", h.MaxMemoryPressure))
	}

	if h.TargetLoad > 0 {
		keys = append(keys, "target_load = "+strconv.FormatFloat(h.TargetLoad, 'g', -1, 64))
	}

	if len(h.SlotMemory) > 0 {
		sizes := make([]string, 0, len(h.SlotMemory))
		for _, class := range slices.Sorted(maps.Keys(h.SlotMemory)) {
			sizes = append(sizes, fmt.Sprintf("%q: %q", class, h.SlotMemory[class]))
		}

		keys = append(keys, "slot_memory = {"+strings.Join(sizes, ", ")+"}")
	}

	return strings.Join(keys, ", ")
}
