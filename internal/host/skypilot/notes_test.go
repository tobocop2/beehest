package skypilot

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/model"
)

// The notes that `sky status -r` of SkyPilot 0.12.3.post1 and 0.14.3 prints before the list when a refresh finds a cluster gone. The escape codes are the ones of colorama.
const (
	autodownNote   = "Autodowned cluster: \x1b[1mlane-host\x1b[0m"
	autodownsNote  = "Autodowned clusters: \x1b[1mlane-host, old-host\x1b[0m"
	terminatedNote = "\x1b[33mCluster terminated on the cloud: \x1b[0m\x1b[1mlane-host\x1b[0m"
	gonePluralNote = "\x1b[33mClusters terminated on the cloud: \x1b[0m\x1b[1mlane-host, old-host\x1b[0m"
	notFoundNote   = "Cluster(s) not found: \x1b[1mold-host\x1b[0m."
	refreshNote    = "\x1b[33mFailed to refresh status for 1 cluster:\x1b[0m\n  \x1b[1mlane-host\x1b[0m: boom"
)

// ownCluster is the list of the cluster of the host as sky prints it, on more than one line.
const ownCluster = "[\n  {\n    \"name\": \"lane-host\",\n    \"status\": \"UP\"\n  }\n]"

func TestStatus_AnEmptyListAfterANoteOfARemovedClusterMeansAbsent(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"autodowned":           autodownNote + "\n[]\n",
		"autodowned_plural":    autodownsNote + "\n[]\n",
		"terminated":           terminatedNote + "\n[]\n",
		"terminated_plural":    gonePluralNote + "\n[]\n",
		"blank_line_and_notes": "\n" + notFoundNote + "\n\n" + autodownNote + "\r\n[]\n",
	}

	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newHost(t, hostConfig(nil))
			sky.Plan(answer, "status")

			got, err := h.Status(context.Background())

			require.NoError(t, err)
			assert.Equal(t, model.HostAbsent, got.State)
			assert.Empty(t, ssh.Calls)
		})
	}
}

func TestStatus_ReadsAListOfTheClusterAfterNotes(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"a_note_then_a_one_line_list":       autodownNote + "\n" + upCluster,
		"a_note_then_a_list_of_some_lines":  autodownNote + "\n" + ownCluster,
		"notes_of_some_lines":               "\n" + mallocLine + "\n" + mallocLine + "\n" + ownCluster,
		"a_bracketed_note":                  "[W 1215] warning\n" + ownCluster,
		"an_open_bracket":                   "[\n" + ownCluster,
		"a_list_of_numbers":                 "[1]\n" + ownCluster,
		"a_bracketed_note_of_some_lines":    "[1/2] refresh\n[2/2] refresh\n" + ownCluster,
		"a_note_that_ends_in_a_return_code": mallocLine + "\r\n" + ownCluster,
	}

	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newHost(t, hostConfig(nil))
			sky.Plan(answer, "status")
			ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
			ssh.PlanContaining(hosttest.DFBoth, "df -P")

			got, err := h.Status(context.Background())

			require.NoError(t, err)
			assert.Equal(t, model.HostUp, got.State)
		})
	}
}

func TestStatus_RefusesNotesThatLeaveTheStateOpen(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"a_failed_refresh_then_an_empty_list":    refreshNote + "\n[]",
		"a_failed_refresh_then_the_cached_state": refreshNote + "\n" + ownCluster,
		"an_error_beside_the_note":               autodownNote + "\nError: boom\n[]",
		"a_bracketed_note_then_an_empty_list":    "[W 1215] warning\n[]",
		"an_empty_list_then_the_list":            autodownNote + "\n[]\n" + ownCluster,
		"a_note_then_an_empty_list_then_a_note":  autodownNote + "\n[]\n" + mallocLine,
		"a_note_after_a_list_of_some_lines":      autodownNote + "\n" + ownCluster + "\n" + mallocLine,
		"a_note_and_a_cut_off_list":              autodownNote + "\n[\n  {\"name\": \"lane-host\",",
	}

	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(nil))
			sky.Plan(answer, "status")

			_, err := h.Status(context.Background())

			require.ErrorIs(t, err, errClusterList)
		})
	}
}
