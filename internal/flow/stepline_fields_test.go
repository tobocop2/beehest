package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/step"
)

// hitsLine is a line that reads the stdout of a step as a count and gives the fields hits (int), note (text) and clean (bool). A stdout of "none" has no fields and "bad" is unreadable.
func hitsLine() *step.Line {
	return &step.Line{
		Fields: []step.FieldSpec{{Name: "hits", Kind: step.KindInt}, {Name: "note", Kind: step.KindText}, {Name: "clean", Kind: step.KindBool}},
		Read: func(record step.CommandRecord) ([]step.Field, error) {
			switch record.Stdout {
			case "none":
				return nil, nil
			case "bad":
				return nil, errors.New("not a count")
			}

			hits, err := strconv.Atoi(strings.TrimSpace(record.Stdout))
			if err != nil {
				return nil, err
			}

			return []step.Field{{Name: "hits", Value: step.Int(hits)}, {Name: "note", Value: step.Text("ok")}, {Name: "clean", Value: step.Bool(hits == 0)}}, nil
		},
	}
}

func classRegistry(t *testing.T) step.Registry {
	t.Helper()

	registry, err := step.NewRegistry([]step.Module{StepModule(), {Name: "fakes", Commands: []step.CommandClass{{Class: "counted", Line: hitsLine()}, {Class: "plain"}}}})
	require.NoError(t, err)

	return registry
}

func classRecord(t *testing.T, name, class, stdout string) dbos.StepInfo {
	t.Helper()

	data, err := json.Marshal(stepResult{Outputs: commandOutputs(CommandOutput{Stdout: stdout}, 1), Class: class})
	require.NoError(t, err)

	return dbos.StepInfo{StepName: name, Output: string(data)}
}

func oneLine(t *testing.T, class, stdout string) StepLine {
	t.Helper()

	lines := stepLines(classRegistry(t), []dbos.StepInfo{classRecord(t, "command:work#1", class, stdout)}, runDone, false, time.Now())
	require.Len(t, lines, 1)

	return lines[0]
}

func TestStatus_FieldsKeepTheirOrderAndAZeroCount(t *testing.T) {
	t.Parallel()

	line := oneLine(t, "counted", "0")

	fields, err := json.Marshal(line.Fields)
	require.NoError(t, err)
	assert.JSONEq(t, `{"hits":0,"note":"ok","clean":true}`, string(fields))
	assert.Equal(t, []string{"hits", "note", "clean"}, keyOrder(t, fields), "the keys keep the declared order, not the sorted order")

	whole, err := json.Marshal(line)
	require.NoError(t, err)
	assert.Contains(t, string(whole), `"fields":{"hits":0,`)
	assert.False(t, line.OutputUnreadable)
}

func TestStatus_AnOldRecordWithNoClassHasNoFields(t *testing.T) {
	t.Parallel()

	line := oneLine(t, "", "3")

	assert.Empty(t, line.Fields)

	whole, err := json.Marshal(line)
	require.NoError(t, err)
	assert.NotContains(t, string(whole), `"fields"`, "a call in no class has no fields key")
}

func TestStatus_AClassThatNoModuleOwnsOrThatHasNoLineHasNoFields(t *testing.T) {
	t.Parallel()

	for _, class := range []string{"plain", "nobody"} {
		line := oneLine(t, class, "3")

		assert.Empty(t, line.Fields, class)
		assert.False(t, line.OutputUnreadable, class)
	}
}

func TestStatus_AnOutputThatTheLineCannotReadMarksTheLineUnreadable(t *testing.T) {
	t.Parallel()

	line := oneLine(t, "counted", "bad")

	assert.True(t, line.OutputUnreadable)
	assert.Empty(t, line.Fields)

	assert.Empty(t, oneLine(t, "counted", "none").Fields, "an output with no fields is not an error")
	assert.False(t, oneLine(t, "counted", "none").OutputUnreadable)
}

func TestSteps_AStepOfASecondModuleEndsItsOwnLine(t *testing.T) {
	t.Parallel()

	records := []dbos.StepInfo{{StepName: "extra_step#1"}, {StepName: "extra_step#2"}}

	registry, err := step.NewRegistry([]step.Module{StepModule(), secondModule()})
	require.NoError(t, err)

	assert.Len(t, stepLines(registry, records, runDone, false, time.Now()), 2, "each call of the second module is its own line")
	assert.Len(t, stepLines(moduleRegistry(t), records, runDone, false, time.Now()), 1, "a name that the list lacks folds into the open call")
}

func TestDryRun_TheRecordOfACommandInAClassNamesTheClass(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), append(flowModules(), fakeClassModule()), dryFile(t, fakeClassFlow("fake")), "12", nil, &out), out.String())
	assert.Contains(t, out.String(), `"class":"fake"`, "the record of the step names its slot class, so the step view finds the module")
}

// keyOrder lists the keys of a JSON object in the order of its text.
func keyOrder(t *testing.T, object []byte) []string {
	t.Helper()

	decoder := json.NewDecoder(bytes.NewReader(object))
	_, err := decoder.Token()
	require.NoError(t, err)

	var keys []string

	for decoder.More() {
		key, err := decoder.Token()
		require.NoError(t, err)

		name, isText := key.(string)
		require.True(t, isText)

		keys = append(keys, name)

		var value json.RawMessage
		require.NoError(t, decoder.Decode(&value))
	}

	return keys
}

// recordedClass is the slot class that the record of the command step named label holds.
func recordedClass(t *testing.T, engine *Engine, label string) string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun, dbos.WithStepsLoadOutput(true))
	require.NoError(t, err)

	for _, record := range steps {
		if !strings.HasPrefix(record.StepName, "command:"+label+"#") {
			continue
		}

		text, isText := record.Output.(string)
		require.True(t, isText, record.StepName)

		var read struct {
			Class string `json:"class"`
		}

		require.NoError(t, json.Unmarshal([]byte(text), &read))

		return read.Class
	}

	require.FailNow(t, "no record of the command step", label)

	return ""
}

func TestCommand_TheRecordOfASlotJobThatCannotRunNamesItsClass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.commands.reply = func(CommandRequest) (CommandOutput, error) {
		return CommandOutput{}, fmt.Errorf("the box is gone: %w", host.ErrLost)
	}
	h.slots = func(_, _, _ string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`command(name = "mutate", run = ["x"], host = "build", slots = "fake", failure = "return")`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, "fake", recordedClass(t, engine, "mutate"), "the record of the call that could not run names the class, like the record of a finished call")
}
