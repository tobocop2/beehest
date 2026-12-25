package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// sendLimit is the longest that a command waits for the store to take one message. It is as long as the driver waits for a server that does not answer a connection. An answer over a connection that delays each reply by a second takes about a minute, so a store that is only slow is not given up.
const sendLimit = 2 * time.Minute

// silentDatabaseError is the end of a wait for a store that did not take a message within the limit.
type silentDatabaseError struct{ limit time.Duration }

func (s *silentDatabaseError) Error() string {
	return fmt.Sprintf("the database did not answer within %s", s.limit)
}

// errNotKnown is returned when the store can have the answer to a run of beehest answer --all, and nobody knows.
var errNotKnown = errors.New("it is not known if some runs took the answer")

// sender is the client of a command that sends a message. The limit runs from the start of the command.
type sender struct {
	Steering

	ctx   context.Context //nolint:containedctx // the client holds the context of its command too
	most  time.Duration
	limit *time.Timer
}

// limited returns a child of a context that ends after the given time, the timer that ends it, and the function that frees both.
func limited(parent context.Context, most time.Duration) (context.Context, *time.Timer, func()) {
	ctx, giveUp := context.WithCancelCause(parent)
	timer := time.AfterFunc(most, func() { giveUp(&silentDatabaseError{limit: most}) })

	return ctx, timer, func() {
		timer.Stop()
		giveUp(nil)
	}
}

// withSender is withClient for a command that sends a message: it gives up when the store does not take the message within the limit.
func (f flowCommands) withSender(cmd *cobra.Command, flag string, fn func(sender) error) error {
	most := cmp.Or(f.factory.SendLimit, sendLimit)

	ctx, limit, end := limited(f.ctx, most)
	defer end()

	f.ctx = ctx
	opened := false

	err := f.withClient(cmd, flag, func(client Steering) error {
		opened = true

		return gaveUp(ctx, fn(sender{Steering: client, ctx: ctx, most: most, limit: limit}))
	})
	if opened {
		return err // a close that fails after the message went out must not ask for a second one
	}

	return gaveUp(ctx, err)
}

// gaveUp says what to do when the limit ended the command. A command whose write began is not safe to run again as it is, and its error already gives the repeat that is.
func gaveUp(ctx context.Context, err error) error {
	var silent *silentDatabaseError
	if err == nil || !errors.As(context.Cause(ctx), &silent) {
		return err
	}

	advice := fmt.Sprintf("gave up after %s, because the database did not answer. Check that the database server runs and answers", silent.limit)

	var unsure *flow.UnsureSendError
	if !errors.As(err, &unsure) && !errors.Is(err, errNotKnown) {
		advice += ", then run the command again"
	}

	return fmt.Errorf("%s: %w", advice, err)
}

// unknownAnswer is the outcome of a run that has the answer or not, and nobody knows.
type unknownAnswer struct{ why error }

func (u *unknownAnswer) Error() string { return u.why.Error() }

// answerRun answers one run of many with a limit of its own, so a run that the store does not answer for leaves the other runs their time.
func (s sender) answerRun(item string, reply flow.Reply) (string, error) {
	ctx, _, end := limited(s.ctx, s.most)
	defer end()

	choice, err := s.AnswerWithin(ctx, item, reply)

	var unsure *flow.UnsureSendError

	switch {
	case err == nil:
		return choice, nil
	case ctx.Err() != nil:
		return "", &unknownAnswer{why: context.Cause(ctx)}
	case errors.As(err, &unsure):
		return "", &unknownAnswer{why: unsure.Cause}
	}

	return "", err //nolint:wrapcheck // the command prints the refusal as it is
}

// replyAll answers each item in turn and prints its line. It returns how many runs refused, and the items of the runs that nobody knows about.
func (s sender) replyAll(out io.Writer, items []string, reply flow.Reply) (refused int, unknown []string) {
	for _, item := range items {
		choice, err := s.answerRun(item, reply)

		var unsure *unknownAnswer

		switch {
		case err == nil:
			printAnswered(out, item, choice)
		case errors.As(err, &unsure):
			unknown = append(unknown, item)
			_, _ = fmt.Fprintf(out, "%s\tnot known: %s\n", item, model.OneLine(err.Error()))
		default:
			refused++
			_, _ = fmt.Fprintf(out, "%s\trefused: %s\n", item, model.OneLine(err.Error()))
		}
	}

	return refused, unknown
}

// notAllAnswered is the error of beehest answer --all over a number of runs. It is nil when every run took the answer.
// The repeat that it gives names only the runs that nobody knows about: a run that began to wait later asks a question that the person did not see.
func notAllAnswered(refused int, unknown []string, runs int, key string) error {
	var problems []error

	if refused > 0 {
		problems = append(problems, fmt.Errorf("%w: %d of %d runs did not take the answer", errNotTaken, refused, runs))
	}

	if len(unknown) > 0 {
		problems = append(problems, fmt.Errorf("%w: %d of %d runs. If the database did not answer, check its server. To repeat the command, put --items %s --key %s directly after beehest answer, so no run gets the answer twice", errNotKnown, len(unknown), runs, strings.Join(unknown, ","), key))
	}

	return errors.Join(problems...)
}
