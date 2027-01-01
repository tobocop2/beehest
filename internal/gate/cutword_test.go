package gate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

// A cut can leave the second half of a secret, which no redactor knows. So the word that the cut goes through goes too.
func TestStepOutput_ACutOutputStartsAtAWholeWord(t *testing.T) {
	t.Parallel()

	assert.Equal(t, cutNote+"last line", stepOutputOf("token=ghp_0123456789abcdefghijklmnopqrstuvwxyz\nlast line", 20, false))
}

func TestStepOutput_AVeryLongLineKeepsWhatFollowsTheFirstMark(t *testing.T) {
	t.Parallel()

	line := `{"token":"ghp_0123456789abcdefghij","error":"the disk is full"}`

	assert.Equal(t, cutNote+`,"error":"the disk is full"}`, stepOutputOf(line, 40, false))
}

// The job on a build host cuts the output of a step at a count of bytes, and says so in the marker line of the step.
func TestStepOutput_TheOutputThatAHostJobCutStartsAtAWholeWord(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "one", Command: "false"})
	half := "lmnopqrstuvwxyz\nTHE-CAUSE is here"

	for name, c := range map[string]struct{ marker, want string }{
		"cut":   {marker: " rc=1 cut", want: cutNote + "THE-CAUSE is here"},
		"whole": {marker: " rc=1", want: half},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			log := strings.Join([]string{outputsMarker, "", half, stepMarker + " one" + c.marker, ""}, "\n")

			assert.Equal(t, c.want, stepMarkerResults(log, project)[0].Output)
		})
	}
}

func TestStepOutput_ACutAtALineEndKeepsTheFirstWordOfTheNextLine(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "one", Command: "false"})
	log := strings.Join([]string{outputsMarker, "", "", "FAIL: TestPlanted", stepMarker + " one rc=1 cut", ""}, "\n")

	assert.Equal(t, cutNote+"FAIL: TestPlanted", stepMarkerResults(log, project)[0].Output)
}

// A read of the log that lost the closing line starts the output of the first step. The read took the part of a word, so no second word goes.
func TestStepOutput_AStepAtTheStartOfACutLogLosesNoSecondWord(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "one", Command: "false"})

	for name, marker := range map[string]string{"cut": " rc=1 cut", "whole": " rc=1"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			log := model.LogEnd(strings.Join([]string{"cdefghij THE-CAUSE is here", stepMarker + " one" + marker, ""}, "\n"), 1)

			assert.Equal(t, cutNote+"THE-CAUSE is here", stepMarkerResults(log, project)[0].Output)
		})
	}
}
