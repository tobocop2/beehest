package gitbin

import (
	"context"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// outputOpenText says how a call ended whose output stayed open.
const outputOpenText = Name + ": git ended with no error, but another process kept its output open, so the output can be incomplete"

// Run runs git, the runner of one git call. When git ended with exit code 0 and its output stayed open, a call that proc.WithReadOnly marked runs once more, and the output of the first try is dropped.
// Any other call runs once: it can have written. The time limit of the runner holds for both tries together.
func Run(ctx context.Context, git proc.ExecRunner, args []string) model.CommandResult {
	if git.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, git.Timeout)
		defer cancel()
	}

	done := git.Run(ctx, args)
	if done.OutputOpen && proc.ReadOnly(ctx) {
		done = git.Run(ctx, args)
	}

	if done.OutputOpen {
		return model.CommandResult{ExitCode: model.ExitOutputOpen, Stderr: outputOpenText, OutputOpen: true}
	}

	return done
}
