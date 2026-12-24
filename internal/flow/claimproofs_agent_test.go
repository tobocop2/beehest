package flow

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentStep_AContextLimitThatTheRunComputesOutsideZeroToOneHundredIsRefusedBeforeTheAgentStarts(t *testing.T) {
	t.Parallel()

	for _, percent := range []string{"100 + 1", "0 - 1"} {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow("max_context_percent = "+percent+", "), "x")

		require.ErrorContains(t, err, "max_context_percent must be a whole number from 0 (no limit) to 100", percent)
		assert.Empty(t, rig.h.agents.seen(), percent)
	}

	rig := newAgentRig(t)
	rig.reply("", exited)

	_, err := rig.run(t, agentFlow("max_context_percent = 100, "), "x")

	require.NoError(t, err, "100 is the top of the range")
	assert.Equal(t, 100, rig.h.agents.seen()[0].MaxContextPercent)
}

func TestAgentStep_ALabelChangesNoFieldOfTheRequestOfTheAgent(t *testing.T) {
	t.Parallel()

	request := func(extra string) (AgentRequest, []string) {
		rig := newAgentRig(t)
		rig.reply("", exited)

		_, err := rig.run(t, agentFlow(extra), "x")

		require.NoError(t, err)
		require.Len(t, rig.h.agents.seen(), 1)

		seen := rig.h.agents.seen()[0]
		// Each rig has its own state folder, so the comparison reads the output file from that folder.
		seen.OutputFile = strings.TrimPrefix(seen.OutputFile, rig.h.opts.StateDir)

		return seen, takeFuncs(reflect.ValueOf(&seen).Elem(), "")
	}

	plain, plainFuncs := request("")
	labeled, labeledFuncs := request(`label = "a free text", `)

	assert.Equal(t, plain, labeled)
	assert.Equal(t, plainFuncs, labeledFuncs)
}

// takeFuncs sets each function field of the struct to nil, and of each struct that a field points to, because two functions never compare equal.
// It returns the names of the fields that were set.
func takeFuncs(fields reflect.Value, prefix string) []string {
	var set []string

	for i := range fields.NumField() {
		field, name := fields.Field(i), prefix+fields.Type().Field(i).Name

		switch {
		case field.Kind() == reflect.Func && !field.IsNil():
			set = append(set, name)
			field.SetZero()
		case field.Kind() == reflect.Pointer && !field.IsNil() && field.Elem().Kind() == reflect.Struct:
			set = append(set, takeFuncs(field.Elem(), name+".")...)
		}
	}

	return set
}
