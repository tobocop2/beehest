package config

import (
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// movedKey reports whether a key was an argument of project() before the free settings moved into vars.
func movedKey(key string) bool {
	switch key {
	case "people", "epics", "gate_files", "conventions", "brief_rules", "stacked_rules", "limits", "traps", "token_rules", "changelog":
		return true
	}

	return false
}

// refuseMovedKeys refuses a call that still writes a moved key at the top, and names the key and the fix.
func refuseMovedKeys(at syntax.Position, kwargs []starlark.Tuple) error {
	for _, pair := range kwargs {
		key, _ := starlark.AsString(pair[0])

		if movedKey(key) {
			return refuseAt(at, "`%s` is no argument of project(). Move it into `vars`: vars = {%q: ...}.", key, key)
		}
	}

	return nil
}

// refuseRetiredKeys refuses `test_command` and `test_paths`: the step of the project that needs such a value sets it in its own command line.
func refuseRetiredKeys(at syntax.Position, kwargs []starlark.Tuple) error {
	for _, pair := range kwargs {
		switch key, _ := starlark.AsString(pair[0]); key {
		case "test_command", "test_paths":
			return refuseAt(at, "`%s` is no argument of project(). The gate runs the steps of `gate_steps` and reads no test command or test path. Set the value in the command line of the step that needs it, for example `gate_steps = {\"new-tests\": \"NEW_TESTS_COMMAND='make test' NEW_TESTS_REPORT='reports/junit-*.xml' NEW_TESTS_RUNS='reports/json-runs.txt' NEW_TESTS_PATHS='*_test.go' NEW_TESTS_CACHE=/var/cache/new-tests scripts/gate-new-tests.sh\"}`. A runner that writes no go test -json file sets NEW_TESTS_COMPLETE in place of NEW_TESTS_RUNS.", key)
		}
	}

	return nil
}
