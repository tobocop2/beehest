package flow

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// RunCommand is the beehest run that goes on with id, which is an item or the id of a run. It names the project of that run.
func (c *Client) RunCommand(id string) string {
	row, err := c.row(id)
	found := run{Status: row}

	if err != nil {
		found, err = c.newest(id)
	}

	in, unread := found.input()
	if errors.Join(err, unread) != nil {
		return runCommand(id, "")
	}

	return runCommand(in.Item, in.Project)
}

// The hints that name a command for a run that stopped, failed or is still open take the command from here.

// runCommand is the beehest run of the item. It names the project, which beehest run needs when the config holds more than one.
// The project is empty only when the run cannot say it.
func runCommand(item, project string) string {
	return strings.TrimSpace("beehest run " + item + " " + project)
}

// freeBranch says how the owner frees branch for the runs of the item.
func freeBranch(branch string) string {
	return "first keep that commit on a branch with another name, then run git push <remote> --delete " + branch
}

// wayOn says how the owner frees branch before the next run of the item pushes it.
func wayOn(branch, item, project string) string {
	return fmt.Sprintf("%s, then run %s", freeBranch(branch), runCommand(item, project))
}

// wayOnAfterFailure says how the owner frees branch after the push of the run with the id id failed, and goes on with that run.
func wayOnAfterFailure(id, branch, item, project string) string {
	return fmt.Sprintf("%s. %s", freeBranch(branch), afterFailure(id, item, project))
}

// resumeThenRun is the pair of commands that goes on with a round whose first pass was refused.
func resumeThenRun(item, project string) string {
	return fmt.Sprintf("run `beehest resume %s` and then `%s`", item, runCommand(item, project))
}

// projectOf is the project of r, or empty when the input of r is not read.
func projectOf(r run) string {
	in, err := r.input()
	if err != nil {
		return ""
	}

	return in.Project
}

func isPassRun(r run) bool {
	_, _, isPass := passOfRun(r.Status.ID)

	return isPass
}

// cancelCommand is the command that ends r. beehest cancel with an item reads the runs of the item only, so a pass of a round takes its run id.
func cancelCommand(r run, item string) string {
	if isPassRun(r) {
		return "beehest cancel --run " + r.Status.ID
	}

	return "beehest cancel " + item
}

// endFailedFirst gives the sentence that sends the owner to the cancel of a failed last run of the item, and an empty text for any other run.
func endFailedFirst(last run, item string) string {
	if !last.failed() {
		return ""
	}

	return fmt.Sprintf("End the failed run first: %s. ", cancelCommand(last, item))
}

// settledState is the state of r as status shows it: a run that ended with a stop is stopped.
func settledState(r run) RunState {
	state := stateOf(r.Status.Status)
	if state != runDone {
		return state
	}

	if settled, _, err := settledOf(r.Status); err == nil {
		return settled
	}

	return state
}

// IsRoundRun reports whether id is the id of a run of a round item.
func IsRoundRun(id string) bool {
	item, ok := itemOfRun(id)

	return ok && model.IsRoundItem(item)
}

// meantRun is the run that a command for the item is about: for a round item the run of the round, which can be a pass.
func meantRun(client storeView, item string) (run, error) {
	if base, isRound := model.RoundKey(item); isRound {
		return roundRunOf(client, base)
	}

	return newestOf(client, item)
}

// nextStep is the command that works for meant, the run of the item that a command for the item reaches.
func nextStep(meant run, item string) string {
	pass := isPassRun(meant)

	switch {
	case !meant.terminal() && pass:
		return fmt.Sprintf("Give the item id %s to reach it, or run %s to end it", item, cancelCommand(meant, item))
	case !meant.terminal():
		return fmt.Sprintf("Give the item id %s in place of the run id", item)
	case pass && meant.failed():
		return startOverStep(meant.Status.ID, item, projectOf(meant))
	case !pass && (meant.failed() || stateOf(meant.Status.Status) == runCancelled):
		return fmt.Sprintf("Run beehest resume %s to continue it from its last finished step", item)
	}

	return fmt.Sprintf("Run %s to start again", runCommand(item, projectOf(meant)))
}

// changedStep is the sentence that goes on after another process changed the run during a resume. version is this build.
// Only a run that no other run started gets a command that changes it.
func changedStep(now run, version string) string {
	in, err := now.input()
	if err != nil || now.Status.Name != itemName || now.Status.ParentWorkflowID != "" || !now.terminal() {
		return "Run beehest status to see the run"
	}

	if state := stateOf(now.Status.Status); state != runDone && now.Status.ApplicationVersion != version {
		return fmt.Sprintf("Run beehest resume %s --on-this-build to continue it from its last finished step", in.Item)
	}

	return nextStep(now, in.Item)
}

// noticeStep is the command that goes on after the run of the notice. A failed run whose file changed or that another build started needs a flag on its resume.
func noticeStep(n runEnd, version string) string {
	resume := "beehest resume " + n.row.Item
	onFile := strings.Contains(n.cause, resume+" --on-this-file")
	onBuild := n.run.Status.ApplicationVersion != version

	if n.state != runFailed || isPassRun(n.run) || (!onFile && !onBuild) {
		return nextStep(n.run, n.row.Item)
	}

	command := moveCommand(n.row.Item, n.run, version, onFile)
	if onFile {
		return fmt.Sprintf("Look at the workflow file, then run %s to continue it", command)
	}

	return fmt.Sprintf("Run %s to continue it from its last finished step", command)
}

// afterFailure is the sentence that names the commands which work once the run with the id id has failed, for the error that ends that run.
func afterFailure(id, item, project string) string {
	if _, _, isPass := passOfRun(id); isPass {
		return startOverStep(id, item, project)
	}

	return nextStep(run{Status: dbos.WorkflowStatus{ID: id, Status: dbos.WorkflowStatusError}}, item)
}

// failedPassStep is afterFailure of a pass of a round, whose error cannot name beehest resume. isPass is false for any other run.
func failedPassStep(id, item, project string) (next string, isPass bool) {
	if _, _, isPass = passOfRun(id); !isPass {
		return "", false
	}

	return afterFailure(id, item, project), true
}

// startOverStep is the sentence that ends the failed run with the id id and starts the item again. The new run repeats the finished steps.
func startOverStep(id, item, project string) string {
	failed := run{Status: dbos.WorkflowStatus{ID: id}}

	return fmt.Sprintf("Run %s to end it, then run %s to start again from the first step", cancelCommand(failed, item), runCommand(item, project))
}

// resumeStep is the sentence that resumes the run with the id id once it has failed. why ends the sentence, such as "when the limit is gone".
// A pass of a round does not resume, so it starts over.
func resumeStep(id, item, project, why string) string {
	if next, isPass := failedPassStep(id, item, project); isPass {
		return next + " " + why
	}

	return fmt.Sprintf("Run beehest resume %s %s", item, why)
}

// claimStep is the sentence for a run that lost its claim.
func claimStep(id, item, project string) string {
	if next, isPass := failedPassStep(id, item, project); isPass {
		return next
	}

	return fmt.Sprintf("Run beehest resume %s to claim it again", item)
}

// causeStep is the end of the error of a failed step: the owner repairs the cause and goes on.
func causeStep(id, item, project string) string {
	if next, isPass := failedPassStep(id, item, project); isPass {
		return "Fix the cause. " + next
	}

	return "Fix the cause, then run beehest resume " + item
}

// newFileStep is the sentence that goes on with the changed workflow file after the run with the id id failed. A pass of a round takes no new file, so it starts over.
func newFileStep(id, item, project string) string {
	if next, isPass := failedPassStep(id, item, project); isPass {
		return next + " with the changed file"
	}

	return fmt.Sprintf("To keep the finished steps and run the changed file, run beehest resume %s --on-this-file. %s", item, agent.MovedCall)
}

// oldFileStep is the sentence for a run whose changed file does not fit its finished steps.
func oldFileStep(id, item, project string) string {
	if next, isPass := failedPassStep(id, item, project); isPass {
		return next + " with the changed file"
	}

	return fmt.Sprintf("To finish the run, restore the file and run beehest resume %s --on-this-file. "+
		"To start the item again with the changed file, run beehest resume %s, then beehest cancel %s, then %s", item, item, item, runCommand(item, project))
}

// moveCommand is the beehest resume that moves last to this build, which is version. file is true for a move onto the new workflow file.
// It names each flag, because a text with it can follow beehest resume --failed, which takes no item.
func moveCommand(item string, last run, version string, file bool) string {
	command := "beehest resume " + item
	if last.Status.ApplicationVersion != version {
		command += " --on-this-build"
	}

	if file {
		command += " --on-this-file"
	}

	return command
}

// runningChildStep is the end of the refusal of a move onto the new file while a run below last, the run of the item, still runs.
func runningChildStep(item string, last, child run, version string) string {
	childItem, _ := itemOfRun(child.Status.ID)

	return fmt.Sprintf("%s, or wait until it ends. Then run %s", endOpenStep(child, childItem, version), moveCommand(item, last, version, true))
}

// capStep is the end of the error of a step that a cap with an unknown sum refused: the owner sets the cap, restarts beehest and goes on.
func capStep(id string) string {
	pass := run{Status: dbos.WorkflowStatus{ID: id}}
	if isPassRun(pass) {
		return fmt.Sprintf("restart beehest, run %s and start the item of the round again. The new run starts from the first step", cancelCommand(pass, ""))
	}

	return "restart beehest and run beehest resume for the item"
}

// childStep is the end of the error of a gather call whose child did not finish. A resume of the parent reopens a child that failed, and not one that a person canceled.
// The cancel of a pass leaves a failed child failed, and the next pass refuses that child, so the error of a pass names its cancel too.
func childStep(parent parentRun, child string, canceled bool) string {
	next, isPass := failedPassStep(parent.id, parent.item, parent.project)

	switch {
	case canceled && isPass:
		return "It was canceled by hand. " + next
	case canceled:
		return fmt.Sprintf("It was canceled by hand, and beehest resume %s does not reopen a child canceled by hand", parent.item)
	case isPass:
		return fmt.Sprintf("Run beehest cancel %s, so that item %s starts again too. %s", child, child, next)
	}

	return fmt.Sprintf("Run beehest resume %s to reopen item %s and run the spawn again", parent.item, child)
}

// folderAdvice says how a person continues the run of the item after a gate that refused its folder. It is empty for any other error.
func folderAdvice(err error, id, item, project string) string {
	if !errors.Is(err, gatepkg.ErrTreeChanged) {
		return ""
	}

	next, isPass := failedPassStep(id, item, project)

	switch {
	case droppedNoRed(err) && isPass:
		return ". If you commit by hand, push the commit too. " + next
	case droppedNoRed(err):
		return ". If you commit by hand, push the commit too. To run the gate again, run beehest resume " + item + ", then " + runCommand(item, project)
	case isPass:
		return ". An older build recorded this refusal, and the gate can have been red. " + next
	}

	return ". An older build recorded this refusal, and the gate can have been red. So beehest resume " + item + " gives the same refusal. To run the gate again, fork the run from this gate with beehest fork, then run " + runCommand(item, project)
}

// startStep is the sentence that starts the item again after its last run ended. A failed run is ended first.
func startStep(last run, item string) string {
	return fmt.Sprintf("%sRun %s to start again", endFailedFirst(last, item), runCommand(item, projectOf(last)))
}

// startItemAgain is startStep for a refusal that says why the last run cannot go on. While that run is open, a start meets the same refusal.
func startItemAgain(last run, item string) string {
	if last.Status.ID != "" && !last.terminal() {
		return "Finish the run on the build that started it, or " + startHere(last, item)
	}

	return fmt.Sprintf("%sStart the item again: %s", endFailedFirst(last, item), runCommand(item, projectOf(last)))
}

// startHere is the end of a sentence for a run that only the build which started it can finish. A run that is not over is ended on that build first.
func startHere(last run, item string) string {
	end := ""
	if !last.terminal() || last.failed() {
		end = fmt.Sprintf("end it there with %s and ", cancelCommand(last, item))
	}

	return fmt.Sprintf("%sstart the item again on this one: %s", end, runCommand(item, projectOf(last)))
}

// roundRestart is the command that ends the open run of a round item that another build started. A pass does not move to this build.
func roundRestart(item string) string {
	key, _ := model.RoundKey(item)

	return "beehest round restart " + model.KeyArgs(key)
}

// endOpenStep is the sentence that ends open, the open run of the item. beehest cancel refuses an open run of another build, so version, this build, decides.
func endOpenStep(open run, item, version string) string {
	switch {
	case open.Status.ApplicationVersion == version:
		return fmt.Sprintf("Run %s to end it", cancelCommand(open, item))
	case isPassRun(open):
		return fmt.Sprintf("Run %s to end it", roundRestart(item))
	}

	return fmt.Sprintf("End it with %s on the build that started it", cancelCommand(open, item))
}

// openRunRefusal is the refusal to spawn the item while its run open is open.
func openRunRefusal(open run, item, version string) error {
	if open.Status.ApplicationVersion == version {
		return fmt.Errorf("item %s has an open run, %s. Run beehest status to see it, or %s to end it, then start this item again", item, open.Status.ID, cancelCommand(open, item))
	}

	return fmt.Errorf("item %s has an open run, %s, of another build. Run beehest resume %s --on-this-build to move it to this build, or end it with %s on the build that started it. Then start this item again",
		item, open.Status.ID, item, cancelCommand(open, item))
}

// adviseMissingCommit gives the error of a commit that a step of the workflow id cannot read the commands which work after a failed pass.
// The workflow is the pass, or a phase, a gate or a job under it.
func (e *Engine) adviseMissingCommit(err error, id string) {
	var missing *worktree.MissingCommitError
	if !errors.As(err, &missing) {
		return
	}

	owner, in, readErr := e.itemRunOver(id)
	if readErr != nil {
		e.logger.Warn("cannot read the run of a step that misses a commit; the error names the commands of an item", "workflow", id, "error", readErr)

		return
	}

	missing.Project = in.Project
	if next, isPass := failedPassStep(owner, in.Item, in.Project); isPass {
		missing.Next = next
	}
}

// itemRunOver climbs from a workflow to the item run that it belongs to, and returns the id and the input of that run. Both are empty for a workflow under no item run.
func (e *Engine) itemRunOver(id string) (owner string, in ItemInput, err error) {
	for id != "" {
		row, err := e.workflowRow(id)
		if err != nil {
			return "", ItemInput{}, err
		}

		if row.Name == itemName {
			in, err := run{Status: row}.input()

			return id, in, err
		}

		id = row.ParentWorkflowID
	}

	return "", ItemInput{}, nil
}

// workflowRow reads the row of a workflow of any kind with its input. It is an empty row for an id that the store does not hold.
func (e *Engine) workflowRow(id string) (dbos.WorkflowStatus, error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true))
	if err != nil || len(rows) == 0 {
		return dbos.WorkflowStatus{}, failed("read the workflow "+id, err)
	}

	return rows[0], nil
}

// stuckJobStep is the sentence after the refusal of a job because a program did not stop. A resume runs a refused gate, merge or command job again (refusedRun).
// It is empty for a job under no item run.
func (e *Engine) stuckJobStep(job string) (string, error) {
	id, in, err := e.itemRunOver(job)
	if err != nil || id == "" {
		return "", err
	}

	return afterFailure(id, in.Item, in.Project), nil
}

// replacedFailure is the refusal of a start after a failed attempt of a round that a pass replaced: beehest resume refuses that attempt, so the text does not name it.
// Any other refusal is returned as it is.
func (c *Client) replacedFailure(refused error, last run, item string) error {
	if !errors.Is(refused, errRunFailed) {
		return refused
	}

	meant, err := meantRun(c.store(), item)
	if err != nil || !isPassRun(meant) {
		return cmp.Or(err, refused)
	}

	return fmt.Errorf("%w: %s %s. Pass %s came after it, so that attempt does not resume. %s",
		errRunFailed, last.Status.ID, howItFailed(last), meant.Status.ID, replacedStep(last, meant, item, c.version))
}

// failedError tells the owner why a new attempt does not start after a failed one.
// The error text of the run names the step that failed. beehest resume takes a run of another build only with --on-this-build.
func failedError(failed run, item, version string) error {
	resume := "beehest resume " + item
	if failed.Status.ApplicationVersion != version {
		resume += " --on-this-build"
	}

	return fmt.Errorf("%w: %s %s. Run %s to continue it from the last finished step. To start a new attempt instead, run beehest cancel %s",
		errRunFailed, failed.Status.ID, howItFailed(failed), resume, item)
}

// howItFailed is what a refusal says of the end of a failed run.
func howItFailed(failed run) string {
	if failed.givenUp() {
		// The library stores no error for a run that it gave up.
		return givenUpHappened
	}

	return "failed: " + fmt.Sprint(failed.Status.Error)
}

// conflictError names both projects when run asks for a project the open run of the item does not use.
func conflictError(open run, item, held, asked, version string) error {
	return fmt.Errorf("%w: item %s has an open run under project %s and you asked for %s. %s, then run %s",
		errProjectConflict, item, held, asked, endOpenStep(open, item, version), runCommand(item, asked))
}

// otherBuildsStep is the sentence of the log line that counts the open runs of other builds at the launch. It names no item, because the line is about all of them.
const otherBuildsStep = "Run beehest status to see them, and beehest resume <item> --on-this-build to move one to this build or to read why it cannot move"

// wayToThisBuild says how the item of a run of another build goes on under this one: the move of the run, or a new run when this build does not hold the messages of the run.
// A pass does not move, so its round starts again.
func wayToThisBuild(stranded run, item, version string) string {
	if isPassRun(stranded) {
		return fmt.Sprintf(", or run %s to end it, then run %s to start again on this build", roundRestart(item), runCommand(item, projectOf(stranded)))
	}

	was, listed := parseVersions(stepListOf(stranded.Status.ApplicationVersion))
	now, _ := parseVersions(stepListOf(version))

	if _, changed := changedModule([]string{moduleInbox}, was, now); listed && changed {
		return fmt.Sprintf(", or %s. The run cannot move to this build, which does not hold its messages", startHere(stranded, item))
	}

	return fmt.Sprintf(", or run beehest resume %s --on-this-build to move the run to this build from its last finished step. Add --on-this-file when the workflow file or a library file has changed since the run started", item)
}

// movedStep is the command that works for last, a run of another build that ended before it could move. beehest resume moves a failed or canceled run only with --on-this-build.
func movedStep(last run, item string) string {
	canceled := stateOf(last.Status.Status) == runCancelled
	if isPassRun(last) || !canceled && !last.failed() {
		return nextStep(last, item)
	}

	move := fmt.Sprintf("Run beehest resume %s --on-this-build to move it, from its last finished step", item)
	if canceled {
		return fmt.Sprintf("%s, or %s to start again from the first step", move, runCommand(item, projectOf(last)))
	}

	return move
}

// refusedResumeStep is the command that works for reached, the run that beehest resume refused because it is not canceled or failed.
func refusedResumeStep(reached run, item string) string {
	if !reached.terminal() {
		return fmt.Sprintf("Run %s to wait for it", runCommand(item, projectOf(reached)))
	}

	return startStep(reached, item)
}

// replacedStep is the command that goes on after last, an attempt that pass replaced. A failed attempt is ended first, as a start refuses it.
// An open pass of another build does not move to this one, so its round restarts.
func replacedStep(last, pass run, item, version string) string {
	if pass.terminal() {
		return startStep(last, item)
	}

	if pass.Status.ApplicationVersion != version {
		return fmt.Sprintf("%sRun %s to end the pass, then run %s to start again on this build", endFailedFirst(last, item), roundRestart(item), runCommand(item, projectOf(last)))
	}

	return fmt.Sprintf("%sRun %s to wait for the pass", endFailedFirst(last, item), runCommand(item, projectOf(last)))
}

// laterPassStep names the pass of a round that a command for the item does not reach, when that pass is open or failed. reached is the run of the item that the command read.
// It is empty when there is no such pass.
func laterPassStep(client storeView, reached run, item, version string) (string, error) {
	meant, err := meantRun(client, item)
	if err != nil {
		return "", err
	}

	if !isPassRun(meant) || (meant.terminal() && !meant.failed()) {
		return "", nil
	}

	next := nextStep(meant, item)
	if !meant.terminal() {
		next = endOpenStep(meant, item, version) // the caller gave the item id already
	}

	return fmt.Sprintf("Pass %s is %s. %s", meant.Status.ID, settledState(meant), next), nil
}

// badItemError is the error of an id that is not an item id. A run id in the store gets the state of that run and its item.
func badItemError(client storeView, id string, bad error) error {
	var byRunID *runAsItemError

	err := noRunError(client, id)
	if errors.Is(err, errNoRun) && !errors.As(err, &byRunID) {
		return bad
	}

	return err
}
