package storetest

import (
	"context"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	commentKey  = "run-1:note"
	otherKey    = "run-1:other"
	markedKey   = "run-1:marked"
	firstNote   = "first"
	secondNote  = "second"
	oneComment  = 1
	twoComments = 2
)

// CommentSeed adds one comment with the given text to the item of the fake that a reader under test reads, with no key and no marker of its own.
type CommentSeed func(text string)

// CheckComments checks the rules of store.Reader on the item id, which has no comment yet: each comment comes back oldest first, no comment holds a marker line, and only the one that ended in a marker line is of the engine.
// seed adds a plain comment and a comment that ends in a marker line.
func CheckComments(r Reporter, reader store.Reader, id string, seed CommentSeed) {
	r.Helper()

	seed(firstNote)
	seed(store.WithMarker(secondNote, markedKey))

	got, err := reader.Comments(context.Background(), id)
	if err != nil {
		r.Errorf("Comments: unexpected error: %v", err)

		return
	}

	if len(got) != twoComments {
		r.Errorf("Comments: want %d comments, got %d", twoComments, len(got))

		return
	}

	checkRows(r, got)
}

// checkRows checks that the comments are the two seeded ones, oldest first, with no marker line.
func checkRows(r Reporter, got []model.ItemComment) {
	r.Helper()

	for i, want := range []string{firstNote, secondNote} {
		if got[i].Text != want {
			r.Errorf("Comments: comment %d is %q, want %q (oldest first, no marker line)", i, got[i].Text, want)
		}

		if marked := want == secondNote; got[i].Engine != marked {
			r.Errorf("Comments: comment %d has the engine mark %t, want %t", i, got[i].Engine, marked)
		}

		if strings.Contains(got[i].Text, store.KeyPrefix) {
			r.Errorf("Comments: comment %d still holds a marker line: %q", i, got[i].Text)
		}
	}
}

// CommentProbe reads back what a writer under test did to an item: its status and the count of its comments.
type CommentProbe interface {
	Status(id string) store.Status
	Comments(id string) int
}

// CheckCommentAndClose checks the writes that a tracker without Create supports on the item id: one comment key gives one comment, another key gives another,
// and closing twice leaves the item closed.
func CheckCommentAndClose(r Reporter, writer store.Writer, id string, probe CommentProbe) {
	r.Helper()

	c := check{r: r}
	ctx := context.Background()
	before := probe.Comments(id)

	c.noError(writer.Comment(ctx, id, commentKey, firstNote), "Comment")
	c.noError(writer.Comment(ctx, id, commentKey, firstNote), "Comment again")
	c.equal(probe.Comments(id), before+oneComment, "Comment twice with one key: comments")

	c.noError(writer.Comment(ctx, id, otherKey, secondNote), "Comment with another key")
	c.equal(probe.Comments(id), before+twoComments, "Comment with another key: comments")

	c.noError(writer.SetStatus(ctx, id, store.StatusClosed), "SetStatus closed")
	c.noError(writer.SetStatus(ctx, id, store.StatusClosed), "SetStatus closed again")
	c.equal(probe.Status(id), store.StatusClosed, "SetStatus closed twice: status read back")
}
