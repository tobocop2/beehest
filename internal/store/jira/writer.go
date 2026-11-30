package jira

import (
	"context"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

var _ store.Writer = (*Store)(nil)

// doneCategory is the status category of a closed issue. Whatever a project names its statuses, a closed issue is in this category.
const doneCategory = "done"

// maxReconcile is the most issue ids that one search reconciles. The API accepts 50.
const maxReconcile = 50

// Create files an issue for the key. It writes the line `beehest-key: <key>` at the end of the description. Before it writes, it searches the project for that line, so a repeated key returns the first issue.
// The text index of Jira lags behind a write. The search reconciles the ids of the last 50 issues that this store filed, so a repeat in the same process finds its issue inside the lag.
// A repeat after a restart has no ids to reconcile and no lookup that skips the index. A restart between the write and the record of the step, followed by a retry inside the lag, files two issues.
func (s *Store) Create(ctx context.Context, key string, item store.NewItem) (string, bool, error) {
	found, err := s.keyed(ctx, key)
	if err != nil || found != "" {
		return found, false, err
	}

	id, err := s.file(ctx, key, item)

	return id, err == nil, err
}

// keyed returns the key of the first issue whose description holds the marker line of key, or an empty text. The search matches words, so each row is read for the whole line.
func (s *Store) keyed(ctx context.Context, key string) (string, error) {
	jql, err := keyJQL(s.set, key)
	if err != nil {
		return "", err
	}

	rows, err := s.search(ctx, jql, []string{"description"}, s.recent())
	if err != nil {
		return "", err
	}

	for _, row := range rows {
		if store.HasMarker(model.Deref(row.Fields.Description), key) {
			return row.Key, s.checkKey(row.Key)
		}
	}

	return "", nil
}

// recent returns a copy of the ids of the issues that this store filed.
func (s *Store) recent() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.filed)
}

// file creates the issue and returns its key. It keeps the id of the new issue, which a later search reconciles. An answer with no id is a refusal.
func (s *Store) file(ctx context.Context, key string, item store.NewItem) (string, error) {
	created, err := fetch[createdIssue](ctx, s, post("/issue", s.newIssue(key, item)))
	if err != nil {
		return "", err
	}

	if created.ID == 0 {
		return "", store.Refuse("jira: the answer of POST %s/issue has no issue id; refusing", apiRoot)
	}

	s.mu.Lock()
	s.filed = append(s.filed, created.ID)
	s.filed = s.filed[max(0, len(s.filed)-maxReconcile):]
	s.mu.Unlock()

	return created.Key, s.checkKey(created.Key)
}

// newIssue is the body that files the item. A parent is the key of the issue, and an assignee is an account id.
func (s *Store) newIssue(key string, item store.NewItem) newIssue {
	fields := newFields{
		Project: keyRef{Key: s.set.Project}, Summary: item.Title, Description: store.WithMarker(item.Body, key), IssueType: nameRef{Name: s.set.IssueType},
		Labels: labelsOf(item),
	}

	if item.Parent != "" {
		fields.Parent = &keyRef{Key: item.Parent}
	}

	if item.Assignee != "" {
		fields.Assignee = &account{ID: item.Assignee}
	}

	return newIssue{Fields: fields}
}

// labelsOf returns the labels of a new item. The severity and the operator mark are labels, as on GitHub.
func labelsOf(item store.NewItem) []string {
	var labels []string

	if item.Severity != "" {
		labels = append(labels, item.Severity)
	}

	if item.Operator {
		labels = append(labels, store.OperatorLabel)
	}

	return labels
}

// Comment adds a comment to the issue once for each key. It reads the comments first and writes none when one holds the marker line of the key.
func (s *Store) Comment(ctx context.Context, id, key, text string) error {
	rows, err := s.commentRows(ctx, id)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(rows, func(row commentRow) bool { return store.HasMarker(row.Body, key) }) {
		return nil
	}

	_, err = s.do(ctx, post("/issue/"+id+"/comment", commentBody{Body: store.WithMarker(text, key)}))

	return err
}

// SetStatus sets the status of the issue and does nothing when the issue has it. Jira has transitions and no states, so closed and open run the transition that the project file names.
// Hold is the label hold, as on GitHub. Open and hold on a closed issue reopen it first.
func (s *Store) SetStatus(ctx context.Context, id string, status store.Status) error {
	done, held, err := s.state(ctx, id)
	if err != nil {
		return err
	}

	switch status {
	case store.StatusClosed:
		return s.close(ctx, id, done)
	case store.StatusOpen:
		return s.reopen(ctx, id, done, held)
	case store.StatusHold:
		return s.hold(ctx, id, done, held)
	}

	return store.Refuse("jira: the status %q is not one of open, closed and hold", status)
}

// state reads whether the issue is done and whether it carries the label hold.
func (s *Store) state(ctx context.Context, id string) (bool, bool, error) {
	if err := s.checkKey(id); err != nil {
		return false, false, err
	}

	now, err := fetch[issue](ctx, s, get("/issue/"+id, fieldsOf("status,labels")))
	if err != nil {
		return false, false, err
	}

	done := now.Fields.Status != nil && now.Fields.Status.Category.Key == doneCategory

	return done, slices.Contains(now.Fields.Labels, holdLabel), nil
}

// close runs the closing transition, unless the issue is done.
func (s *Store) close(ctx context.Context, id string, done bool) error {
	if done {
		return nil
	}

	return s.move(ctx, id, s.set.ClosedTransition)
}

// reopen makes the issue open: the reopening transition when it is done, and then no hold label.
func (s *Store) reopen(ctx context.Context, id string, done, held bool) error {
	if err := s.wake(ctx, id, done); err != nil {
		return err
	}

	if !held {
		return nil
	}

	return s.relabel(ctx, id, labelChange{Remove: holdLabel})
}

// hold puts the label hold on the issue, after it reopens a done issue.
func (s *Store) hold(ctx context.Context, id string, done, held bool) error {
	if err := s.wake(ctx, id, done); err != nil {
		return err
	}

	if held {
		return nil
	}

	return s.relabel(ctx, id, labelChange{Add: holdLabel})
}

// wake runs the reopening transition of a done issue. It needs the key reopen_transition in the project file.
func (s *Store) wake(ctx context.Context, id string, done bool) error {
	if !done {
		return nil
	}

	if s.set.ReopenTransition == "" {
		return store.Refuse("jira: %s is done, and the project file has no `%s` to reopen it", id, BlockReopen)
	}

	return s.move(ctx, id, s.set.ReopenTransition)
}

// move runs the transition of the given name. The names that the issue offers depend on its status, so the call reads them first.
// No match and two matches are refusals: the adapter never guesses a transition. It sends the id of the transition, which differs between copies of a workflow.
func (s *Store) move(ctx context.Context, id, name string) error {
	offered, err := fetch[transitionList](ctx, s, get("/issue/"+id+"/transitions", nil))
	if err != nil {
		return err
	}

	chosen, err := pick(id, name, offered.Transitions)
	if err != nil {
		return err
	}

	var body transitionBody

	body.Transition.ID = chosen.ID
	_, err = s.do(ctx, post("/issue/"+id+"/transitions", body))

	return err
}

// pick returns the one transition of the list that has the name. The match ignores case and the space around the name.
func pick(id, name string, offered []transition) (transition, error) {
	var matches []transition

	names := make([]string, len(offered))

	for i, one := range offered {
		names[i] = one.Name

		if strings.EqualFold(strings.TrimSpace(one.Name), strings.TrimSpace(name)) {
			matches = append(matches, one)
		}
	}

	if len(matches) != 1 {
		return transition{}, store.Refuse("jira: %s offers %d transitions named %q, and the adapter needs one. It offers: %s", id, len(matches), name, strings.Join(names, ", "))
	}

	return matches[0], nil
}

// relabel adds or removes one label.
func (s *Store) relabel(ctx context.Context, id string, change labelChange) error {
	var body labelUpdate

	body.Update.Labels = []labelChange{change}
	_, err := s.do(ctx, put("/issue/"+id, body))

	return err
}
