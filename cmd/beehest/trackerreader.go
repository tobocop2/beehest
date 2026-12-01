package main

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/workflow"
)

// trackerReader reads the comments and the parents of the items of the tracker of a project. It opens the tracker for each call and closes it after, as trackerWriter does.
type trackerReader struct {
	projects map[string]config.Project
	tracker  trackerBuilder
	// withReaders names the trackers that can read comments and parents. The refusal of a tracker with no reader offers them.
	withReaders []string
	// withParents names the trackers that have a parent link. The refusal of a parent read offers them.
	withParents []string
}

// open builds the tracker of the project and returns its reader. A tracker with no reader is an error that names it; the tracker is closed first.
func (t trackerReader) open(ctx context.Context, project string) (store.Reader, error) { //nolint:ireturn // the tracker table builds whichever adapter the project names
	found, ok := t.projects[project]
	if !ok {
		return nil, fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	tracker, err := t.tracker(ctx, found.Project)
	if err != nil {
		return nil, err
	}

	reader, ok := tracker.(store.Reader)
	if !ok {
		return nil, closeAfter(fmt.Errorf("project %s: the tracker %q cannot read comments or parents. Use the %s tracker for a workflow that calls item_read", project, found.Tracker, workflow.QuotedNames(t.withReaders)), tracker)
	}

	return reader, nil
}

// Comments returns the comments of an item of the tracker of the project.
func (t trackerReader) Comments(ctx context.Context, project, id string) ([]model.ItemComment, error) {
	reader, err := t.open(ctx, project)
	if err != nil {
		return nil, err
	}

	comments, err := reader.Comments(ctx, id)

	return comments, closeAfter(err, reader)
}

// Parent returns the parent of an item of the tracker of the project, or an empty text when the item has none.
func (t trackerReader) Parent(ctx context.Context, project, id string) (string, error) {
	reader, err := t.open(ctx, project)
	if err != nil {
		return "", err
	}

	parents, ok := reader.(store.ParentReader)
	if !ok {
		return "", closeAfter(fmt.Errorf("%w: project %s uses the tracker %q, so item_read cannot read a parent. Remove the call, or use the %s tracker", model.ErrNoParentRead, project, t.projects[project].Tracker, workflow.QuotedNames(t.withParents)), reader)
	}

	parent, err := parents.Parent(ctx, id)

	return parent, closeAfter(err, reader)
}
