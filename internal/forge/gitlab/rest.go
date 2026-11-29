package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	argAPI      = "api"
	argHost     = "--hostname"
	argMethod   = "--method"
	argField    = "--raw-field"
	argPaginate = "--paginate"
	cmdAPI      = "glab api"
	pageSize    = "per_page=100"
	methodPost  = "POST"
	methodPut   = "PUT"
)

// statusWord finds the HTTP status that glab prints for a failed call.
var statusWord = regexp.MustCompile(`\b([45]\d\d)\b`)

// commitID is a full 40-character commit id.
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// apiError is a call that glab could not make or that GitLab refused. Status is the HTTP status, or 0 when glab printed none.
type apiError struct {
	Status int
	Detail string
}

func (e *apiError) Error() string {
	return cmdAPI + " failed: " + e.Detail
}

// call is one request of glab api: the method (empty for GET), the path under the API root, the form fields as key=value, and whether to read every page.
type call struct {
	method   string
	path     string
	fields   []string
	paginate bool
}

func (f *Forge) args(c call) []string {
	args := []string{argAPI, c.path, argHost, f.host}

	if c.method != "" {
		args = append(args, argMethod, c.method)
	}

	if c.paginate {
		args = append(args, argPaginate)
	}

	for _, field := range c.fields {
		args = append(args, argField, field)
	}

	return args
}

// do runs one request and returns what glab printed. A failed request is an *apiError.
func (f *Forge) do(ctx context.Context, c call) (string, error) {
	done := f.run.Run(ctx, f.args(c))
	if done.ExitCode == 0 {
		return done.Stdout, nil
	}

	detail := firstLine(done.Stderr)
	status, err := strconv.Atoi(statusWord.FindString(detail))
	if err != nil {
		status = 0 // glab prints no status for some failures
	}

	return "", &apiError{Status: status, Detail: detail}
}

// firstLine returns the first non-blank line of the text, trimmed.
func firstLine(text string) string {
	for line := range strings.Lines(text) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

// isStatus reports whether the error is a GitLab answer with the HTTP status.
func isStatus(err error, status int) bool {
	var failed *apiError

	return errors.As(err, &failed) && failed.Status == status
}

// read decodes the answer of a GET into a new T. A failed call or an answer that does not decode gives a nil pointer and an error.
func read[T any](ctx context.Context, f *Forge, path string) (*T, error) {
	out, err := f.do(ctx, call{path: path})
	if err != nil {
		return nil, err
	}

	value, err := model.Decode[T](cmdAPI+" "+path, out)
	if err != nil {
		return nil, err
	}

	return &value, nil
}

// readAll decodes every page of a list into one list. The text of glab holds one array for each page, or one array in all.
func readAll[T any](ctx context.Context, f *Forge, path string) ([]T, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}

	out, err := f.do(ctx, call{path: path + sep + pageSize, paginate: true})
	if err != nil {
		return nil, err
	}

	return decodePages[T](cmdAPI+" "+path, out)
}

// decodePages reads the arrays that glab prints for a paginated list, one after the other, as one list.
func decodePages[T any](command, text string) ([]T, error) {
	items := []T{}
	dec := json.NewDecoder(strings.NewReader(text))

	for dec.More() {
		var page []T
		if err := dec.Decode(&page); err != nil {
			return nil, &model.DecodeError{Command: command, Cause: err}
		}

		items = append(items, page...)
	}

	return items, nil
}

// send runs a write. The answer is not read.
func (f *Forge) send(ctx context.Context, method, path string, fields ...string) error {
	_, err := f.do(ctx, call{method: method, path: path, fields: fields})

	return err
}

// refuse turns a failed call into the refusal of the caller. The refusal keeps the first line that glab printed.
func refuse(err error, format string, args ...any) *forge.Error {
	refusal := forge.Refuse(format, args...)
	refusal.Err = err

	var failed *apiError

	var bad *model.DecodeError

	switch {
	case errors.As(err, &failed):
		refusal.Detail = failed.Detail
	case errors.As(err, &bad):
		refusal.Detail = bad.Error()
	}

	return refusal
}

// The HTTP statuses that the adapter tells apart. The adapter makes no HTTP call itself: glab prints the status of a failed call.
const (
	httpGone      = 404
	httpForbidden = 403
)

// projectPath is the path of the project under the API root.
func (f *Forge) projectPath(rest string) string {
	return "projects/" + f.project + rest
}

// mergeRequestPath is the path of one merge request, with an optional tail such as "/merge".
func (f *Forge) mergeRequestPath(pr int, tail string) string {
	return f.projectPath("/merge_requests/" + strconv.Itoa(pr) + tail)
}
