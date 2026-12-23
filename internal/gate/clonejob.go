package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// CloneJob returns the folder and the command line of a host job that runs line at the commit head, in a clone that the job makes from cloneURL, as a host gate does.
// The job gets what a host gate gets and no more. The clone holds the branches of the repository as origin/<branch>, and the job deletes it when it ends.
// key names the call that submits the job, so two calls on one commit have two folders and a repeated submit has the same one. An empty key gives a new folder each time.
// The log holds the output of line alone: the clone writes only its errors.
func CloneJob(ctx context.Context, host Remote, project model.Project, cloneURL, head, key, line string) (folder, command string, err error) {
	if cloneURL == "" {
		return "", "", fmt.Errorf("%w: project %s has no repository URL to clone on %s", ErrNoCloneURL, project.Name, project.BuildHost)
	}

	folder, err = cloneOn(ctx, host, project, head, key)
	if err != nil {
		return "", "", err
	}

	words := cloneWords(jobSource{from: cloneURL, cloneURL: cloneURL, fetched: true, quiet: true}, head, folder, false)

	return folder, strings.Join(append(words, line), " && "), nil
}
