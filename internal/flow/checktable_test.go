package flow

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	starjson "go.starlark.net/lib/json"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	checkTableLib = "../workflow/lib/"
	// The engine cuts a refusal of more than 2,000 characters at its end.
	checkTableReasonLimit = 1500
)

// checkTableValues is each value that a model can put where a check reads a text, as JSON.
func checkTableValues() map[string]string {
	return map[string]string{
		"object": `{}`, "number": `1`, "list": `[]`, "null": `null`, "true": `true`,
		"empty": `""`, "long": `"` + strings.Repeat("x", 3000) + `"`,
	}
}

// checkTableModule runs a Starlark file of the product and returns its globals, private ones too. Each step builtin is a stub.
// Init leaves the globals open, and a loop over an open list writes to it, so parallel subtests need them frozen.
func checkTableModule(t *testing.T, path string) starlark.StringDict {
	t.Helper()

	predeclared := starlark.StringDict{"json": starjson.Module, "struct": starlark.NewBuiltin("struct", starlarkstruct.Make)}
	stub := func(name string) bool {
		if starlark.Universe.Has(name) {
			return false
		}

		if !predeclared.Has(name) {
			predeclared[name] = starlark.NewBuiltin(name, func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
				return starlark.None, nil
			})
		}

		return true
	}

	_, program, err := starlark.SourceProgramOptions(model.StarlarkFileOptions(), path, nil, stub)
	require.NoError(t, err)

	thread := &starlark.Thread{Load: func(_ *starlark.Thread, module string) (starlark.StringDict, error) {
		if local, ok := strings.CutPrefix(module, "//"); ok {
			return checkTableModule(t, filepath.Join(filepath.Dir(path), local)), nil
		}

		return checkTableModule(t, checkTableLib+strings.TrimPrefix(module, "@beehest//")), nil
	}}

	globals, err := program.Init(thread, predeclared)
	require.NoError(t, err)
	globals.Freeze()

	return globals
}

// checkTableRecord is a struct with the fields, as a step result and the state of the loop are.
func checkTableRecord(fields starlark.StringDict) starlark.Value {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields)
}

// checkTableLoop is the state of a review loop whose ledger holds the finding f-1. It is frozen, because parallel subtests share it.
func checkTableLoop(t *testing.T) starlark.Value {
	t.Helper()

	entry, book := starlark.NewDict(1), starlark.NewDict(1)
	require.NoError(t, entry.SetKey(starlark.String("id"), starlark.String("f-1")))
	require.NoError(t, book.SetKey(starlark.String("entries"), starlark.NewList([]starlark.Value{entry})))

	loop := checkTableRecord(starlark.StringDict{"book": book, "lane_asks": starlark.None})
	loop.Freeze()

	return loop
}

// checkTableObject is the JSON object of the fields, with the field replaced by the value.
func checkTableObject(fields map[string]string, field, value string) string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	for i, key := range keys {
		written := fields[key]
		if key == field {
			written = value
		}

		keys[i] = `"` + key + `":` + written
	}

	return "{" + strings.Join(keys, ",") + "}"
}

// checkTableTexts is each output text for a check of a JSON list: the value itself, as an entry, and as each field of a good entry.
func checkTableTexts(good map[string]string) map[string]string {
	texts := map[string]string{"raw empty": "", "raw long": strings.Repeat("x", 3000)}

	for name, value := range checkTableValues() {
		texts["top "+name] = value
		texts["entry "+name] = "[" + value + "]"

		for field := range good {
			texts[field+" "+name] = "[" + checkTableObject(good, field, value) + "]"
		}
	}

	return texts
}

// checkTableCheck is one check that reads an output of a model, the texts to give it and the ones that it takes.
type checkTableCheck struct {
	call  func(text string) (starlark.Value, starlark.Tuple)
	texts map[string]string
	takes []string
}

// checkTableNamed is each name of a case for the field with one of the values.
func checkTableNamed(field string, values ...string) []string {
	names := make([]string, 0, len(values))
	for _, value := range values {
		names = append(names, field+" "+value)
	}

	return names
}

func checkTableOfTheLoop(t *testing.T) map[string]checkTableCheck {
	t.Helper()

	module := checkTableModule(t, loopFile("review_fix.star"))
	loop := checkTableLoop(t)
	fix := func(resolved, wontfix string) (starlark.Value, starlark.Tuple) {
		lists := checkTableRecord(starlark.StringDict{"resolved": starlark.String(resolved), "wontfix": starlark.String(wontfix)})

		return module["_fix_check"], starlark.Tuple{loop, lists}
	}
	one := func(name string, args ...starlark.Value) func(string) (starlark.Value, starlark.Tuple) {
		return func(text string) (starlark.Value, starlark.Tuple) {
			return module[name], append(slices.Clone(args), starlark.String(text))
		}
	}
	finding := map[string]string{"id": `"f-1"`, "severity": `"minor"`, "path": `"a.go"`, "text": `"t"`}

	findingTakes := slices.Concat([]string{"top list", "id empty"}, checkTableNamed("severity", "empty", "long"),
		checkTableNamed("path", "empty", "long"), checkTableNamed("text", "empty", "long"))
	resolved := func(text string) (starlark.Value, starlark.Tuple) { return fix(text, "[]") }
	wontfix := func(text string) (starlark.Value, starlark.Tuple) { return fix("[]", text) }
	entry := map[string]string{"id": `"f-1"`, "reason": `"r"`}

	return map[string]checkTableCheck{
		"findings": {call: one("_findings_problem", loop), texts: checkTableTexts(finding), takes: findingTakes},
		"resolved": {call: resolved, texts: checkTableTexts(nil), takes: []string{"top list"}},
		"wontfix":  {call: wontfix, texts: checkTableTexts(entry), takes: []string{"top list", "reason long"}},
		"decision": {call: one("_decision_problem"), texts: checkTableTexts(nil)},
	}
}

func checkTableOfTheHold(t *testing.T) checkTableCheck {
	t.Helper()

	check := checkTableModule(t, checkTableLib+"hold.star")["hold_check"]
	note := map[string]string{"question": `"q"`, "options": `["a","b"]`, "recommendation": `"a"`}
	texts := map[string]string{"raw empty": "", "raw long": strings.Repeat("x", 3000)}

	for name, value := range checkTableValues() {
		texts["top "+name] = value
		texts["option "+name] = checkTableObject(note, "options", `["a",`+value+`]`)

		for field := range note {
			texts[field+" "+name] = checkTableObject(note, field, value)
		}
	}

	call := func(text string) (starlark.Value, starlark.Tuple) {
		return check, starlark.Tuple{checkTableRecord(starlark.StringDict{"hold": starlark.String(text)})}
	}

	return checkTableCheck{call: call, texts: texts, takes: []string{"raw empty", "question long", "recommendation long", "option long"}}
}

func checkTableOfTheExample(t *testing.T) map[string]checkTableCheck {
	t.Helper()

	_, file := exampleRig(t, approveAfter(1))
	module := checkTableModule(t, file)
	headings := starlark.NewList([]starlark.Value{starlark.String("## Problem")})
	headings.Freeze()

	lane, err := starlark.Call(&starlark.Thread{}, module["_lane_check"], starlark.Tuple{headings, starlark.String("the fix lane")}, nil)
	require.NoError(t, err)
	lane.Freeze()

	good := map[string]string{"id": `"a-b"`, "title": `"t"`, "body": `"## Problem\nx"`, "found": `"f"`, "severity": `"P2"`, "operator": `true`}
	texts := checkTableTexts(good)
	longID := `"` + strings.Repeat("x", 3000) + `"`
	withID := map[string]string{"id": longID, "title": `"t"`, "body": `"## Problem\nx"`, "found": `"f"`, "severity": `"P2"`, "operator": `true`}
	texts["long id, empty title"] = "[" + checkTableObject(withID, "title", `""`) + "]"
	texts["long id, wrong severity"] = "[" + checkTableObject(withID, "severity", `"P9"`) + "]"
	texts["long id, no heading"] = "[" + checkTableObject(withID, "body", `"x"`) + "]"

	values := []string{"object", "number", "list", "null", "true", "empty", "long"}
	takes := slices.Concat([]string{"top list", "id long", "title long", "found long"}, checkTableNamed("operator", values...))

	parked := func(text string) (starlark.Value, starlark.Tuple) {
		return module["_parked_problem"], starlark.Tuple{starlark.String(text), starlark.String("parked"), headings}
	}
	uncaused := func(text string) (starlark.Value, starlark.Tuple) {
		return lane, starlark.Tuple{checkTableRecord(starlark.StringDict{"hold": starlark.String(""), "uncaused": starlark.String(text)})}
	}

	return map[string]checkTableCheck{
		"parked":   {call: parked, texts: texts, takes: takes},
		"uncaused": {call: uncaused, texts: texts, takes: takes},
	}
}

// No check of an output of a model raises an error, whatever the model wrote: an error there fails the step with no second try.
func TestCheckTable_EachCheckOfAnOutputTakesOrRefusesEachValue(t *testing.T) {
	t.Parallel()

	checks := checkTableOfTheLoop(t)
	checks["hold"] = checkTableOfTheHold(t)

	for name, check := range checkTableOfTheExample(t) {
		checks[name] = check
	}

	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertCheckTable(t, check)
		})
	}
}

func assertCheckTable(t *testing.T, check checkTableCheck) {
	t.Helper()

	for _, name := range check.takes {
		assert.Contains(t, check.texts, name)
	}

	for name, text := range check.texts {
		function, args := check.call(text)
		said, err := starlark.Call(&starlark.Thread{}, function, args, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		reason, _ := starlark.AsString(said)
		if slices.Contains(check.takes, name) {
			assert.Empty(t, reason, name)

			continue
		}

		assert.True(t, strings.HasPrefix(reason, "REFUSE: "), "%s: %.200s", name, reason)
		assert.Less(t, len(reason), checkTableReasonLimit, name)
	}
}
