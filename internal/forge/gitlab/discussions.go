package gitlab

import (
	"context"
	"strconv"

	"github.com/tobocop2/beehest/internal/model"
)

// position is where a note sits in the diff.
type position struct {
	NewPath string `json:"new_path"`
	NewLine *int   `json:"new_line"`
	OldLine *int   `json:"old_line"`
}

// note is one note of a discussion. Position is nil for a note outside the diff.
type note struct {
	ID         int       `json:"id"`
	System     bool      `json:"system"`
	Resolvable bool      `json:"resolvable"`
	Resolved   bool      `json:"resolved"`
	Body       string    `json:"body"`
	CreatedAt  string    `json:"created_at"`
	Author     user      `json:"author"`
	Position   *position `json:"position"`
}

// discussion is a thread of notes.
type discussion struct {
	Notes []note `json:"notes"`
}

// discussions reads every discussion of a merge request. Notes that the system wrote are left out.
func (f *Forge) discussions(ctx context.Context, pr int) ([]discussion, error) {
	rows, err := readAll[discussion](ctx, f, f.mergeRequestPath(pr, "/discussions"))
	if err != nil {
		return nil, err
	}

	for i := range rows {
		rows[i].Notes = written(rows[i].Notes)
	}

	return rows, nil
}

func written(notes []note) []note {
	kept := []note{}

	for _, one := range notes {
		if !one.System {
			kept = append(kept, one)
		}
	}

	return kept
}

func (n note) comment() model.Comment {
	comment := model.Comment{User: model.Account{Login: n.Author.Username}, CreatedAt: n.CreatedAt, Body: n.Body}

	if n.Position != nil {
		comment.Path, comment.Line, comment.OriginalLine = n.Position.NewPath, n.Position.NewLine, n.Position.OldLine
	}

	return comment
}

// Comments returns the conversation notes of a merge request: the notes outside the diff, system notes left out.
func (f *Forge) Comments(ctx context.Context, number int) ([]model.Comment, error) {
	return f.commentsWhere(ctx, number, false)
}

// ReviewComments returns the notes of a merge request that sit on a line of the diff.
func (f *Forge) ReviewComments(ctx context.Context, pr int) ([]model.Comment, error) {
	return f.commentsWhere(ctx, pr, true)
}

// commentsWhere returns the notes that sit in the diff (inline) or outside it.
func (f *Forge) commentsWhere(ctx context.Context, pr int, inline bool) ([]model.Comment, error) {
	threads, err := f.discussions(ctx, pr)
	if err != nil {
		return nil, refuse(err, "could not read the comments of #%d", pr)
	}

	comments := []model.Comment{}

	for _, thread := range threads {
		for _, one := range thread.Notes {
			if (one.Position != nil) == inline {
				comments = append(comments, one.comment())
			}
		}
	}

	return comments, nil
}

// UnresolvedThreads returns the threads of a merge request that can be resolved and are not. A thread is as its first note says.
func (f *Forge) UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error) {
	threads, err := f.discussions(ctx, pr)
	if err != nil {
		return nil, refuse(err, "cannot read the threads of pull request %d", pr)
	}

	open := []model.ReviewThread{}

	for _, thread := range threads {
		if len(thread.Notes) > 0 && thread.Notes[0].Resolvable && !thread.Notes[0].Resolved {
			open = append(open, f.threadOf(pr, thread.Notes[0]))
		}
	}

	return open, nil
}

// threadOf describes a thread by its first note, with the link to it.
func (f *Forge) threadOf(pr int, first note) model.ReviewThread {
	link := "https://" + f.host + "/" + f.repo + "/-/merge_requests/" + strconv.Itoa(pr) + "#note_" + strconv.Itoa(first.ID)
	thread := model.ReviewThread{First: &model.ThreadComment{Author: model.Account{Login: first.Author.Username}, URL: link}}

	if first.Position != nil {
		thread.Path, thread.Line = nonEmpty(first.Position.NewPath), first.Position.NewLine
	}

	return thread
}

// PostComment adds a comment to a merge request as a new discussion.
func (f *Forge) PostComment(ctx context.Context, pr int, body string) error {
	if err := f.send(ctx, methodPost, f.mergeRequestPath(pr, "/discussions"), "body="+body); err != nil {
		return refuse(err, "cannot comment on pull request %d", pr)
	}

	return nil
}
