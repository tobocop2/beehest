package skypilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/model"
)

// The refusals of the readers of the sky job queue. Each wraps the text that was not recognized.
var (
	errQueueAnswer = errors.New("sky queue gave an answer that is not a list of jobs with a number, a name and a status")
	errQueueState  = errors.New("sky queue gave a job status that beehest does not know")
	errBadJobID    = errors.New("the job id is not one that Submit returned")
)

const jobStatusPrefix = "JobStatus."

// jobCancelStatus is the status that the sky queue gives a job that was canceled. It is the spelling of SkyPilot.
const jobCancelStatus = "CANCELLED" //nolint:misspell // SkyPilot's spelling

// queueRecord is one job of the answer of `sky queue -o json`.
type queueRecord struct {
	JobID   *int64  `json:"job_id"`
	Name    *string `json:"job_name"`
	Status  *string `json:"status"`
	LogPath string  `json:"log_path"`
}

// decodeQueue reads the answer of `sky queue -o json`: an object with one list of jobs for each cluster.
func decodeQueue(out string) (map[string][]queueRecord, error) {
	var answer map[string][]queueRecord

	_, body, found := valueOf(out, "{")
	if !found || json.Unmarshal([]byte(body), &answer) != nil || !complete(answer) {
		return nil, fmt.Errorf("%w: %q", errQueueAnswer, model.FirstLine(out))
	}

	return answer, nil
}

// valueOf cuts the answer in two: the lead is the text that SkyPilot prints before the answer, and the value starts at the first line that opens with open. When no line opens the value, the lead is empty and the value is the whole text.
func valueOf(out, open string) (lead, value string, found bool) {
	body := strings.TrimSpace(out)
	if strings.HasPrefix(body, open) {
		return "", body, true
	}

	at := strings.Index(body, "\n"+open)
	if at < 0 {
		return "", body, false
	}

	return body[:at], body[at+1:], true
}

// complete reports whether every job of the answer has a number, a name and a status.
func complete(answer map[string][]queueRecord) bool {
	for _, records := range answer {
		for _, record := range records {
			if record.JobID == nil || record.Name == nil || record.Status == nil {
				return false
			}
		}
	}

	return true
}

// queueState maps a status of the sky job queue to a job state. The names are the JobStatus names of SkyPilot.
func queueState(status string) (model.JobState, error) {
	switch strings.TrimPrefix(status, jobStatusPrefix) {
	case "INIT", "PENDING", "SETTING_UP":
		return model.JobPending, nil
	case "RUNNING":
		return model.JobRunning, nil
	case "SUCCEEDED":
		return model.JobSucceeded, nil
	case "FAILED", "FAILED_SETUP", "FAILED_DRIVER":
		return model.JobFailed, nil
	case jobCancelStatus:
		return model.JobCanceled, nil
	}

	return model.JobUnknown, fmt.Errorf("%w: %q", errQueueState, status)
}

// ended reports whether the state is one that the queue names for a job that no longer runs. The empty record (died) is not.
func ended(state model.JobState) bool {
	return state == model.JobSucceeded || state == model.JobFailed || state == model.JobCanceled
}

// handlePattern is the job id that Submit returns, without the folder: the launch hash of the cluster, the job number and the nonce.
var handlePattern = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*):([0-9]+)-([A-Za-z0-9]+)$`)

// parseJobID reads a job id that Submit returned. It refuses any other text, so none reaches the sky command line.
// The id of the jobwait job holds the launch hash and the job number, split by a colon.
func parseJobID(id model.JobID) (jobwait.Job, error) {
	handle, folder, err := jobwait.SplitFolder(string(id))
	if err != nil {
		return jobwait.Job{}, err
	}

	match := handlePattern.FindStringSubmatch(handle)
	if match == nil {
		return jobwait.Job{}, fmt.Errorf("%w: got %q", errBadJobID, string(id))
	}

	return jobwait.Job{ID: match[1] + ":" + match[2], Nonce: match[3], Folder: folder}, nil
}

// launchAndNumber cuts the id of a job that parseJobID made into the launch hash of the cluster and the job number.
func launchAndNumber(job jobwait.Job) (hash, number string) {
	hash, number, _ = strings.Cut(job.ID, ":")

	return hash, number
}
