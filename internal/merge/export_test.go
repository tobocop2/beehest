package merge

// GuardNames lists the names of the guard table, in the order the guards run. A true value is a guard that runs for a hand-over too.
func GuardNames() (names []string, handsOver map[string]bool) {
	handsOver = map[string]bool{}

	for _, row := range guards() {
		names = append(names, row.name)
		handsOver[row.name] = row.runsFor(ownerLands)
	}

	return names, handsOver
}

// UnstatedGuards lists the guards of the table that state no scope.
func UnstatedGuards() []string {
	var names []string

	for _, row := range guards() {
		if row.scope == unstated {
			names = append(names, row.name)
		}
	}

	return names
}
