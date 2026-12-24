package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// soleFlow is an agent call whose output "hold" may stand alone beside "title" and "text", and a command that shows what the call returned.
func soleFlow() string {
	return bodyFlow("a = " + agentCallText(`outputs = ["title", "hold", "text"], sole_output = "hold", `) +
		`command(run = ["show", "title=" + a.title, "text=" + a.text, "hold=" + a.hold])` + "\n")
}

func TestAgentStep_TheSoleOutputLetsTheAgentLeaveOutTheOthers(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]string{
		`{"hold":"a question"}`:                                "show title= text= hold=a question",
		`{"hold":"a question","title":"T"}`:                    "show title=T text= hold=a question",
		`{"hold":"a question","title":null,"text":"X"}`:        "show title= text=X hold=a question",
		`{"hold":"a question","title":"T","text":"X"}`:         "show title=T text=X hold=a question",
		`{"hold":"","title":"T","text":"X"}`:                   "show title=T text=X hold=",
		`{"hold":" ","title":"T","text":"X","not declared":1}`: "show title=T text=X hold= ",
	} {
		t.Run(body, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.reply(body, exited)

			_, err := rig.run(t, soleFlow(), "Write to {{ .output_file }}\n")

			require.NoError(t, err)
			assert.Equal(t, []string{want}, rig.h.commands.ran())
		})
	}
}

func TestAgentStep_ABlankSoleOutputLeavesEveryOutputRequired(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]string{
		`{"hold":"","text":"X"}`:           `the agent did not write the output "title"`,
		`{"hold":" \n","title":"T"}`:       `the agent did not write the output "text"`,
		`{"title":"T","text":"X"}`:         `the agent did not write the output "hold"`,
		`{"hold":null}`:                    `the agent did not write the output "hold"`,
		`{"hold":{"question":"q"}}`:        `the output "hold" must be a string`,
		`{"hold":"a question","title":3}`:  `the output "title" must be a string`,
		`{"hold":"a question","text":[1]}`: `the output "text" must be a string`,
	} {
		t.Run(body, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.reply(body, exited)

			_, err := rig.run(t, soleFlow(), "Write to {{ .output_file }}\n")

			require.ErrorContains(t, err, want)
		})
	}
}

func TestAgentStep_ASoleOutputThatTheCallDoesNotDeclareIsRefusedBeforeTheAgent(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	_, err := rig.run(t, bodyFlow("a = "+agentCallText(`outputs = ["title"] + [], sole_output = "hold", `)), "x")

	require.ErrorContains(t, err, `sole_output names "hold", which is not in outputs`)
	assert.Empty(t, rig.h.agents.seen())
}
