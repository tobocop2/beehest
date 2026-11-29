package gitlab

import "context"

// FailedLog returns the trace of the job that the check link names.
func (f *Forge) FailedLog(ctx context.Context, link string) (string, error) {
	path, err := f.jobPath(link, "/trace")
	if err != nil {
		return "", err
	}

	trace, err := f.do(ctx, call{path: path})
	if err != nil {
		return "", refuse(err, "cannot read the log of the check at %s", link)
	}

	return trace, nil
}
