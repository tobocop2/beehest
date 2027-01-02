package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/review"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
	trackerstore "github.com/tobocop2/beehest/internal/store"
)

// These tests run the beehest commands as separate processes, as testscript does for any command line tool.
// The collaborators of the workflow that later milestones add are files here; the agent is the real runner and starts a shell script named claude from PATH.

const (
	e2eVersion     = "e2e"
	e2eDirVariable = "E2E_DIR"
	// e2eBuildVariable names the version of the build that beehest reports, so a script can run one state folder under two builds.
	e2eBuildVariable = "E2E_BUILD"
	e2eWait          = 120 * time.Second
	e2ePoll          = 100 * time.Millisecond
	e2eFileMode      = 0o600
	e2eFolderMode    = 0o700
)

func TestMain(m *testing.M) {
	// The test binary acts as the upload-pack helper of the push, as beehest does in main.
	std := gitreads.HelperIO{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if code, helper := gitreads.RunUploadPack(context.Background(), os.Args, config.ProcessEnv(), gitreads.MachineTools(), std); helper {
		os.Exit(code)
	}

	// The test binary also acts as the Landlock helper, as beehest does in main, for the test that runs a gate under the real enforcer.
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	// The test binary also acts as the server of a fake OpenCode 2.x, for the test of a confined step that runs through its server.
	if len(os.Args) > 2 && os.Args[1] == fakeServeArg {
		if err := fakeServe(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "harness fault:", err)
			os.Exit(1)
		}

		return
	}

	if len(os.Args) > 2 && os.Args[1] == fakeHoldArg {
		fakeHold()
	}

	testscript.Main(m, map[string]func(){"beehest": e2eBeehest, "beehestmain": main, "beehestreal": e2eReal, "beehestswarm": e2eSwarm, "beehestround": e2eRound, "beehestprompt": e2ePrompt})
}

// e2eBeehest is the beehest command of the scripts. It matches main, with the fake collaborators.
func e2eBeehest() {
	syscall.Umask(privateUmask)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	env := config.ProcessEnv()

	e2eRecordRun(os.Args[1:])

	version := e2eVersion
	if other := env[e2eBuildVariable]; other != "" {
		version = other
	}

	code := cli.Execute(ctx, os.Args[1:], cli.BuildInfo{Version: version, Modules: stepModules(), Registry: newAdapters(nil, nil, nil).registry(), Flow: e2eFlow(env[e2eDirVariable], env["PATH"])}, env, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// e2eFlow keeps the real client and gives the engine the fake collaborators.
func e2eFlow(dir, path string) cli.Flow {
	return cli.Flow{
		Client: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Steering, error) {
			files := e2eFiles{dir: dir}

			client, err := flow.OpenClient(ctx, withModules(opts), flow.ReleaseDeps{Lifecycle: files, Trees: files})
			if err != nil {
				return nil, err
			}

			return hostsClient{Client: client, read: clientAdapters(opts).hostsReader(cfg)}, nil
		},
		Engine: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
			files := e2eFiles{dir: dir}

			deps := flow.Deps{
				Agents: e2eAgents{dir: dir, path: path}, Gate: e2eGate{dir: dir}, GateAt: func(string) flow.Gate { return e2eGate{dir: dir} }, Logins: e2eLogins{}, Commands: e2eCommands{dir: dir}, Slots: slotsOf(cfg.Projects), Facts: factsOf(cfg, newAdapters(nil, nil, nil)), SkillLine: skillLineOf(cfg.Runners, newAdapters(nil, nil, nil)),
				Lifecycle: files, Forge: e2eForge{files}, Trees: files, Beats: files, Items: files, Preflight: files, Reader: files, Hosts: e2eHosts{files}, Writer: e2eWriter{files},
			}
			deps.Clock.CommentsFirst, deps.Clock.CommentsCap = e2eCommentsGap, e2eCommentsGap

			engine, err := flow.NewEngine(ctx, withModules(opts), withBatch(deps, dir, cfg))
			if err != nil {
				return nil, err
			}

			return engine, nil
		},
	}
}

// e2eFiles holds every collaborator that needs no process. It records each lifecycle call in events.log.
type e2eFiles struct{ dir string }

// Fields gives the item the fields that the prompts of the example read.
func (e2eFiles) Fields(_ context.Context, _, item string) (map[string]string, error) {
	return map[string]string{"id": item, "title": "title of " + item, "body": "body of " + item}, nil
}

// Preflight finds nothing changed: the scripts own no pull request before the first agent.
func (e2eFiles) Preflight(context.Context, string, string, preflight.Request, bool) (preflight.Result, error) {
	return preflight.Result{}, nil
}

// ReadPull finds no pull request.
func (e2eFiles) ReadPull(context.Context, string, string, bool) (model.PullFacts, error) {
	return model.PullFacts{}, nil
}

// IssueAssignees finds an issue that nobody holds.
func (e2eFiles) IssueAssignees(context.Context, string, string, int) ([]string, error) {
	return nil, nil
}

// IssueAuthor finds no issue: the items of the scripts are local.
func (e2eFiles) IssueAuthor(context.Context, string, string) (model.Authored, error) {
	return model.Authored{}, nil
}

// PullAuthor finds a pull request of the owner.
func (e2eFiles) PullAuthor(context.Context, string, string, int) (model.Authored, error) {
	return model.Authored{Number: 1, Association: model.AssociationOwner}, nil
}

// SameItem keys items as their text, as the local store does.
func (e2eFiles) SameItem(_, a, b string) (bool, error) { return a == b, nil }

// CheckCredentials refuses every project: the project of the scripts has no build host.
func (e2eFiles) CheckCredentials(context.Context, string) error { return program.ErrNoNoneHost }

// Comments gives the list in item-comments.json, with the field names of model.ItemComment, or none while the file is not there.
func (f e2eFiles) Comments(context.Context, string, string) ([]model.ItemComment, error) {
	text, err := os.ReadFile(filepath.Join(f.dir, "item-comments.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var rows []model.ItemComment

	return rows, json.Unmarshal(text, &rows)
}

// Parent gives an item no parent.
func (e2eFiles) Parent(context.Context, string, string) (string, error) { return "", nil }

// Sized and Defer say the project of the scripts has no size table and leaves no host for a gate.
func (e2eFiles) Sized(string, string) (bool, error) { return false, nil }

func (e2eFiles) Absent(context.Context, string, string) (bool, error) { return false, nil }

func (e2eFiles) Defer(context.Context, string, string) (bool, string, error) {
	return false, "", nil
}

// Up starts no host: the project of the scripts has none. The finish function of the example stops the host that the round started.
func (e2eFiles) Up(context.Context, string, string, func(string) (int, error)) (bool, string, error) {
	return false, "", nil
}

// Teardown stops no host.
func (e2eFiles) Teardown(context.Context, string, string) error { return nil }

// e2eRunner is the login that the forge of the scripts posts as.
const e2eRunner = "beehest-runner"

// e2eCommentsGap is the time between two reads of the comments of a wait in the scripts.
const e2eCommentsGap = 200 * time.Millisecond

// e2eForge is the forge of the scripts. The comments of every item are the list in comments.json of the folder of the scripts, as the forge prints them. It posts as e2eRunner.
// Its Comments reads a forge item, so it takes the place of the Comments of e2eFiles, which reads the comments of a tracker item.
type e2eForge struct{ e2eFiles }

// Comments gives the comments of comments.json, or none while the file is not there.
func (f e2eForge) Comments(_ context.Context, _ string, _ int) ([]model.Comment, error) {
	text, err := os.ReadFile(filepath.Join(f.dir, "comments.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var rows []model.Comment

	return rows, json.Unmarshal(text, &rows)
}

// Login gives the login that the scripts post as.
func (e2eForge) Login(context.Context, string) (string, error) { return e2eRunner, nil }

// e2eHosts is the host keeper of the scripts.
type e2eHosts struct{ e2eFiles }

// Candidates gives no host: the project of the scripts has none.
func (e2eHosts) Candidates(context.Context, string, []string) []host.Candidate { return nil }

// StartCleanup starts nothing: the project of the scripts has no host.
func (e2eHosts) StartCleanup(context.Context, string, string) error { return nil }

// LostProof gives no proof: the project of the scripts has no host, so it has no host job.
func (e2eFiles) LostProof(context.Context, string, string, string) (model.LostProof, error) {
	return model.LostProof{}, nil
}

// e2eWriter accepts each write to the tracker and records it in events.log as "<write> <item>": a status write is "status-<status>", a comment is "comment-<key>".
type e2eWriter struct{ files e2eFiles }

func (e2eWriter) Create(_ context.Context, _, key string, _ trackerstore.NewItem) (string, bool, error) {
	return key, true, nil
}

func (w e2eWriter) SetStatus(_ context.Context, _, id string, status trackerstore.Status) error {
	return w.files.event("status-"+string(status), id)
}

func (w e2eWriter) Comment(_ context.Context, _, id, key, _ string) error {
	return w.files.event("comment-"+key, id)
}

func (f e2eFiles) event(name, item string) error {
	log, err := os.OpenFile(filepath.Join(f.dir, "events.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, e2eFileMode)
	if err != nil {
		return err
	}

	_, err = log.WriteString(name + " " + item + "\n")

	return errJoin(err, log.Close())
}

func (e2eFiles) Owner(string) string { return "owner" }

func (f e2eFiles) Claim(_ context.Context, _, item, key string) (string, error) {
	return f.Owner(key), f.event("claim", item)
}

func (f e2eFiles) Ready(_ context.Context, _, item string) error { return f.event("ready", item) }

func (e2eFiles) ClosingIssues(context.Context, string, string) ([]model.IssueRef, bool, error) {
	return nil, true, nil
}

func (e2eFiles) Comment(context.Context, string, string, int, string, string) (int, error) {
	return 0, nil
}

func (e2eFiles) Review(context.Context, string, string, int, flow.ReviewRequest) (int, error) {
	return 0, nil
}

// e2eGH is the fake gh of a script that keeps its draft on GitHub: Open and Edit then go through the GitHub adapter and the edit of beehest.
const e2eGH = "fake/gh"

// onGitHub returns the pull requests of the fake gh of the script, and false when the script has none.
func (f e2eFiles) onGitHub(project string) (pulls, bool) {
	gh := filepath.Join(f.dir, e2eGH)
	if _, err := os.Stat(gh); err != nil {
		return pulls{}, false
	}

	return pulls{projects: map[string]config.Project{project: {}}, forge: func(model.Project) (forge.Forge, error) {
		return forgegithub.New("example/shop", proc.NewExecRunner(gh, f.dir))
	}}, true
}

// Open writes the title and the text of the draft to opened.log.
func (f e2eFiles) Open(ctx context.Context, project, item string, request flow.OpenRequest) (flow.OpenResult, error) {
	if on, ok := f.onGitHub(project); ok {
		return on.Open(ctx, project, item, request)
	}

	if err := os.WriteFile(filepath.Join(f.dir, "opened.log"), []byte(request.Title+"\n"+request.Body+"\n"), e2eFileMode); err != nil {
		return flow.OpenResult{}, err
	}

	// The real forge opens a pull request with a number of 1 or more, and the workflow passes it as own_draft. Standing reads the same pull request.
	return flow.OpenResult{Number: 1, Created: true}, nil
}

func (e2eFiles) Push(context.Context, string, string, string, string, string) error { return nil }

func (e2eFiles) FetchPull(context.Context, string, string, int) (string, error) { return "", nil }

func (e2eFiles) PushTag(context.Context, string, string, string, string) error { return nil }

func (e2eFiles) History(context.Context, string, string) ([]model.PriorPull, error) { return nil, nil }

func (f e2eFiles) Release(_ context.Context, _, item, _ string) error {
	return f.event("release", item)
}

func (f e2eFiles) Pull(ctx context.Context, _, _ string) (review.Standing, error) {
	head, err := e2eHeadOf(ctx, f.dir)

	return review.Standing{Number: 1, Head: head}, err
}

func (e2eFiles) WithTree(_ context.Context, _, _ string, fn func(string)) error {
	fn("")

	return nil
}

// Git runs git in the folder that e2eSetup makes, as the clone of a repos folder.
func (e2eFiles) Git(dir string) proc.Runner {
	return gitexec.NewRepositories(filepath.Dir(dir), gitexectest.Guard()).Runner(dir, 0)
}

// Identity reads the git identity of the folder, as the engine does.
func (e2eFiles) Identity(ctx context.Context, dir string) agent.GitIdentity {
	return worktree.GitIdentity(ctx, gitexec.NewRepositories(filepath.Dir(dir), gitexectest.Guard()).Runner(dir, 0))
}

// IdentityFile names the config file of the folder, as the engine does.
func (e2eFiles) IdentityFile(dir string) string {
	return gitexec.NewRepositories(filepath.Dir(dir), gitexectest.Guard()).Runner(dir, 0).ConfigFile()
}

// Heads is never read: WithTree gives no worktree.
func (e2eFiles) Heads(context.Context, string) (string, error) { return "", nil }

func (e2eFiles) RemoteHeads(context.Context, string) (string, error) { return "", nil }

func (f e2eFiles) Holds(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

// Refresh fetches nothing: the folder of the scripts has no remote.
func (e2eFiles) Refresh(context.Context, string, string, string) error { return nil }

// Committed names no path: the folder of the scripts has no lane to copy from.
func (e2eFiles) Committed(context.Context, string, string, []string, string, string) ([]string, error) {
	return nil, nil
}

// Ensure gives the git folder that e2eSetup makes. The gate reads the commit of that folder.
func (f e2eFiles) Ensure(context.Context, string, string, string, string) (string, error) {
	return filepath.Join(f.dir, "tree"), nil
}

func (e2eFiles) Beat(context.Context, string, string) (string, error) { return "", nil }

func (e2eFiles) Renewed(context.Context, string, string, string) (time.Time, error) {
	return time.Time{}, nil
}

func errJoin(first, second error) error {
	if first != nil {
		return first
	}

	return second
}

// e2eHeadOf reads the commit of the git folder that e2eSetup makes. The gate and the pull request show it.
func e2eHeadOf(ctx context.Context, dir string) (string, error) {
	return e2eRevParse(ctx, dir, "HEAD")
}

// e2eTreeOf reads the tree of the commit of the git folder that e2eSetup makes, as a real gate reports it.
func e2eTreeOf(ctx context.Context, dir string) (string, error) {
	return e2eRevParse(ctx, dir, "HEAD^{tree}")
}

// e2eRevParse reads the object that the revision names in the git folder that e2eSetup makes.
func e2eRevParse(ctx context.Context, dir, revision string) (string, error) {
	result := proc.NewExecRunner("git", filepath.Join(dir, "tree")).Run(ctx, []string{"rev-parse", revision})
	if result.ExitCode != 0 {
		return "", fmt.Errorf("git rev-parse: %s", result.Stderr)
	}

	return strings.TrimSpace(result.Stdout), nil
}

// e2eGate passes every item, but for the runs that the file red-gates counts: the first gates of the script fail their step lint, one for each line of the file.
// Each run of the gate adds a line to gates.log.
type e2eGate struct{ dir string }

// e2eGated reads the commit and the tree of the git folder that e2eSetup makes: the code that the gate ran on.
func e2eGated(ctx context.Context, dir string) (string, string, error) {
	head, err := e2eHeadOf(ctx, dir)
	if err != nil {
		return "", "", err
	}

	tree, err := e2eTreeOf(ctx, dir)

	return head, tree, err
}

// State reads the commit of the git folder that e2eSetup makes, with its tree, as a clean worktree.
func (g e2eGate) State(ctx context.Context, _, _ string) (string, gate.State, error) {
	head, tree, err := e2eGated(ctx, g.dir)

	return filepath.Join(g.dir, "tree"), gate.State{Head: head, Tree: tree, Clean: true}, err
}

func (e2eGate) Submit(_ context.Context, _, _, _, base, _, _ string, _ model.Slot) (flow.GateJob, error) {
	return flow.GateJob{Plan: gate.Plan{Base: base}}, nil
}

func (g e2eGate) Run(ctx context.Context, _, _, _ string, _ flow.GateJob) (flow.GateResult, error) {
	if _, err := os.Stat(filepath.Join(g.dir, "hang-gate")); err == nil {
		<-ctx.Done()

		return flow.GateResult{}, ctx.Err()
	}

	head, tree, err := e2eGated(ctx, g.dir)
	if err != nil {
		return flow.GateResult{}, err
	}

	runs, err := e2eAppend(filepath.Join(g.dir, "gates.log"), head)
	if err != nil {
		return flow.GateResult{}, err
	}

	reds, err := os.ReadFile(filepath.Join(g.dir, "red-gates"))
	if errors.Is(err, os.ErrNotExist) || err == nil && runs > strings.Count(string(reds), "\n") {
		return flow.GateResult{Passed: true, Head: head, Tree: tree}, nil
	}

	return flow.GateResult{
		Head: head, Tree: tree, Report: "== lint (exit code 2) ==\nTHE-CAUSE\n",
		Steps: []flow.GateStep{{Name: "lint", Status: string(gate.StatusFail), RC: 2, Output: "THE-CAUSE"}},
	}, err
}

// e2eAppend adds a line to the file and returns the count of its lines.
func e2eAppend(file, line string) (int, error) {
	before, err := os.ReadFile(file) //nolint:gosec // a file of the script
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}

	text := string(before) + line + "\n"

	return strings.Count(text, "\n"), os.WriteFile(file, []byte(text), e2eFileMode) //nolint:gosec // a file of the script
}

func (g e2eGate) Key(context.Context, string, string, string, string, string) (flow.GateKey, error) {
	return flow.GateKey{}, nil
}

// e2eCommands answers the command calls of the example: the git steps of the checks before review and the mutation job on the host of the project.
// Each call adds its command line to mutation.log. A line of the file mutations is "<command> => <answer>", where the command is the words of the step.
// The Nth call of a command, on any host and slot class, takes the Nth line that names it: "lived" is a failed job that printed one finding, "silent" is a failed job that printed nothing, "no-verdict" is a job that passed its time limit, "crash" is a failed job that printed no finding, "clean" is a clean run.
// A call with no line for its command is a clean run, so a new step in the workflow moves no answer. A line with no " => " or an unknown answer fails the call.
type e2eCommands struct{ dir string }

// HostJobs gives no runner: the script answers a call with a host from its file, in one call of Run.
func (e2eCommands) HostJobs() flow.HostJobRunner { return nil }

// remedyProgram is the tool of the example. A command step that runs one of its ledger subcommands starts the built program. Every other command of the example, the report check of a lane too, is answered from the files of the script.
const remedyProgram = "remedy"

// remedyLedgerCommands are the subcommands of the tool that the scripts of testdata/e2e-ledger run for real: the admission check and the ledger.
var remedyLedgerCommands = []string{"admit", "ledger"}

func (c e2eCommands) Run(ctx context.Context, request flow.CommandRequest) (flow.CommandOutput, error) {
	if len(request.Run) > 1 && request.Run[0] == remedyProgram && slices.Contains(remedyLedgerCommands, request.Run[1]) {
		result := proc.NewExecRunner(remedyProgram, c.dir).Run(ctx, request.Run[1:])

		return flow.CommandOutput{Stdout: result.Stdout, Stderr: result.Stderr, RC: result.ExitCode}, nil
	}

	log, err := os.OpenFile(filepath.Join(c.dir, "mutation.log"), os.O_APPEND|os.O_CREATE|os.O_RDWR, e2eFileMode)
	if err != nil {
		return flow.CommandOutput{}, err
	}

	words := strings.Join(request.Run, " ")

	if _, err := log.WriteString(request.Host + " " + request.SlotClass + " " + words + "\n"); err != nil {
		return flow.CommandOutput{}, errJoin(err, log.Close())
	}

	text, err := os.ReadFile(log.Name())
	if err := errJoin(err, log.Close()); err != nil {
		return flow.CommandOutput{}, err
	}

	answers, err := os.ReadFile(filepath.Join(c.dir, "mutations"))
	if err != nil && !os.IsNotExist(err) {
		return flow.CommandOutput{}, err
	}

	answer, err := keyedAnswer(string(answers), words, callsOf(string(text), words))
	if err != nil {
		return flow.CommandOutput{}, err
	}

	return c.answered(ctx, request, answer)
}

// answered gives the output for an answer. A command on a host runs through the real wrapper of the programs, over a host that ends the job in a state with a log,
// so the log of a job that succeeded reaches the step as the wrapper gives it. A command with no host gets the output that the job would print.
func (c e2eCommands) answered(ctx context.Context, request flow.CommandRequest, answer string) (flow.CommandOutput, error) {
	const (
		clean     = "mutation-pr: applied=1 killed=1 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n"
		lived     = "      KILLED CONDITIONALS_NEGATION at internal/a.go:30:4\nfinding: internal/a.go:12: a mutant lived: CONDITIONALS_NEGATION\n"
		noVerdict = "Gathering coverage\nmutation-pr: no verdict: the time limit of 60s ended in the coverage run of internal/a\n"
		crash     = "Starting the tool\npanic: the tool stopped\ngoroutine 1\n"
	)

	hosted := &fakeHost{state: model.JobSucceeded}

	switch {
	case answer == "lived":
		hosted = &fakeHost{state: model.JobFailed, log: lived}
	case answer == "silent":
		hosted = &fakeHost{state: model.JobFailed}
	case answer == "no-verdict":
		hosted = &fakeHost{state: model.JobFailed, log: noVerdict}
	case answer == "crash":
		hosted = &fakeHost{state: model.JobFailed, log: crash}
	case answer == "clean" || request.SlotClass == "mutation":
		hosted.log = clean
	}

	if request.Host != "" {
		// The fake host runs nothing, so a command at a commit needs no clone here.
		clone := func(_ context.Context, _ host.Host, _, _, at, line string) (string, string, error) {
			return "/work/" + at, line, nil
		}
		runs := engineCommands{run: program.Programs{Hosts: func(string, string) (host.Host, error) { return hosted, nil }, Clone: clone}}

		return runs.Run(ctx, request)
	}

	out := flow.CommandOutput{Stdout: hosted.log}
	if hosted.state == model.JobFailed {
		out.RC = 1
	}

	return out, nil
}

// callsOf is the number of lines of the log whose command words equal words, on any host and slot class. A log line is "<host> <slot class> <words>".
func callsOf(log, words string) int {
	n := 0

	for _, line := range strings.Split(log, "\n") {
		if fields := strings.SplitN(line, " ", 3); len(fields) == 3 && fields[2] == words {
			n++
		}
	}

	return n
}

// e2eAnswers are the answers that a line of the file mutations may give.
var e2eAnswers = []string{"clean", "lived", "silent", "no-verdict", "crash"}

// keyedAnswer returns the answer of the nth call of a command: the nth line of the answers whose key is exactly the words. It is empty when no such line exists.
// A non-blank line with no " => ", or with an answer that is not in e2eAnswers, is an error that names the line.
func keyedAnswer(answers, words string, nth int) (string, error) {
	var keyed []string

	for number, line := range strings.Split(answers, "\n") {
		if line == "" {
			continue
		}

		key, answer, found := strings.Cut(line, " => ")
		if !found {
			return "", fmt.Errorf("mutations line %d %q has no \" => \"", number+1, line)
		}

		if !slices.Contains(e2eAnswers, answer) {
			return "", fmt.Errorf("mutations line %d %q gives the unknown answer %q, want one of %v", number+1, line, answer, e2eAnswers)
		}

		if key == words {
			keyed = append(keyed, answer)
		}
	}

	if nth < 1 || nth > len(keyed) {
		return "", nil
	}

	return keyed[nth-1], nil
}

// e2eAgents starts the claude program of the script PATH through the real agent runner.
type e2eAgents struct{ dir, path string }

// It describes the run as the real agents do: the session from the output of the program, the skill calls from the tool_use lines that it printed.
// A start after a lost run resumes its session or adds the note, as the real agents decide it.
func (a e2eAgents) Run(ctx context.Context, request flow.AgentRequest) (agent.Result, error) {
	adapter := newAdapters(nil, nil, nil).agent(claude.Name)
	runner := model.Runner{Name: request.Login, Agent: claude.Name, ConfigDir: a.dir}
	request, resumed := replayOf(ctx, map[string]string{"PATH": a.path}, request, runner.ConfigDir, a.dir, adapter, agent.PlainAsker)
	prompt := "login=" + request.Login + "\n" + request.Prompt
	env := map[string]string{"PATH": a.path}
	tap := newSessionTap(adapter, agent.DefaultPrices(), request.Named)

	result := agent.Runner{}.Run(ctx, agent.Spec{
		Adapter: adapter, Runner: runner, ConfigFolder: a.dir,
		Dir: a.dir, Prompt: prompt, Env: env, Log: tap, OnStart: request.Started, OnReplaced: request.Replaced, NoEdits: request.NoEdits, Subagents: request.Subagents, Resume: request.Resume,
	})

	result, err := endOf(adapter, runner.ConfigDir, a.dir, tap, result)
	result.Resumed = resumed

	return result, err
}

// The agent runs in the work folder of the script and sees no other variable than PATH.
// The file hang names the step that blocks on its first call; the file started marks that the block began.
const e2eClaude = `#!/bin/sh
# The fake claude: one line in calls.log for each call. Fields: step round login ruling.
# A prompt that carries a seen value adds it as a line of seen.log.
# A prompt that carries a found value adds its first line to found.log, with the step in front.
# The domain audit holds no item.
# A review writes the next line of the file verdicts to the output file that its prompt names, with no open finding, and the same line of the file mechanisms (empty when the file has none) as its mechanism.
# The plan writes the output new_behavior when the file new-behavior exists, with its first line as the answer. The design step writes the first line of the file decision.
# The implement step also makes one Bash call for each line of the file cmds, when it exists.
# When the file edit-file exists, the implement step writes edited.txt with the Write tool. As with the documented mode acceptEdits of the real claude
# in a run with no sandbox, the write is refused unless the start arguments hold --permission-mode acceptEdits: the fake adds a line to refused.log and prints the tool_result of the refusal.
# When the file hang-session exists, the call that blocks first names the session of that file in an init line and writes the transcript of the session:
# the prompt, under the transcript folder of the login. A call with --resume <id> adds its prompt to resumed.log.
# A resumed call whose prompt names no step (the continue prompt) reads the prompt of the session from its transcript, as the real claude continues a session that holds its brief.
# Each resumed call then adds "<step> --resume <id>" to resumes.log, with the flag and the id as it got them.
# When the file points exists, each of its lines is a point that the item can ask for, and each call adds its prompt and its data file to told.log.
# The implement step does the first point only: it adds the line to done.log. A review looks for each point in its prompt and its data file, and adds each one that it finds to checked.log.
# It gives the verdict changes, with a finding, when done.log lacks a point that it found. A fix does each point that a finding of its data file names.
mode=
resume=
resumed=
while [ $# -gt 0 ]; do
  if [ "$1" = --permission-mode ]; then mode=$2; fi
  if [ "$1" = --resume ]; then resume=$2; resumed="$1 $2"; fi
  shift
done
write_call() {
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"'"$1"'","name":"Write","input":{"file_path":"'"$2"'"}}]}}'
  if [ "$mode" = acceptEdits ]; then
    echo edited > "$2"
  else
    echo "refused $2" >> refused.log
    echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"'"$1"'","is_error":true,"content":"Claude requested permissions to write to '"$2"', but you haven'"'"'t granted it yet."}]}}'
  fi
}
bash_call() {
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"'"$1"'","name":"Bash","input":{"command":"'"$2"'"}}]}}'
}
prompt=$(cat)
field() { printf '%s\n' "$prompt" | sed -n "s/^$1=//p"; }
if [ -n "$resume" ]; then
  printf '%s\n' "$prompt" >> resumed.log
  if [ -z "$(field step)" ]; then prompt=$(cat "%TRANSCRIPTS%/$resume.jsonl"); fi
  echo "$(field step) $resumed" >> resumes.log
fi
step=$(field step)
echo "$step $(field round) $(field login) $(field ruling)" >> calls.log
seen=$(field seen)
if [ -n "$seen" ]; then echo "$seen" >> seen.log; fi
found=$(field found)
if [ -n "$found" ]; then echo "$step: $found" >> found.log; fi
# A prompt that carries a found value also adds all its lines, from that value to the end, to findings.log.
if [ -n "$found" ]; then printf '%s\n' "$prompt" | sed -n '/^found=/,$p' >> findings.log; fi
if [ -e points ]; then
  data=$(field data)
  told=$(printf '%s\n' "$prompt"; if [ -n "$data" ]; then cat "$data"; fi)
  printf '%s: %s\n' "$step" "$told" >> told.log
  if [ "$step" = implement ]; then sed -n 1p points >> done.log; fi
  if [ "$step" = fix ]; then
    while IFS= read -r point; do
      case "$told" in *"left out: $point"*) echo "$point" >> done.log ;; esac
    done < points
  fi
fi
if [ -e hang ] && [ "$step" = "$(cat hang)" ] && [ ! -e started ]; then
  if [ -e hang-session ]; then
    session=$(cat hang-session)
    echo '{"type":"system","subtype":"init","session_id":"'"$session"'"}'
    mkdir -p "%TRANSCRIPTS%"
    printf '%s\n' "$prompt" > "%TRANSCRIPTS%/$session.jsonl"
  fi
  : > started
  exec sleep 300
fi
if [ "$step" = review ] && [ -e points ]; then
  verdict=approve
  lost=
  findings='[]'
  while IFS= read -r point; do
    case "$told" in *"$point"*) ;; *) continue ;; esac
    echo "$point" >> checked.log
    if ! grep -qxF "$point" done.log; then
      verdict=changes
      lost="left out: $point"
      findings='[{\"id\":\"\",\"severity\":\"blocking\",\"path\":\"a.go\",\"text\":\"'"$lost"'\"}]'
    fi
  done < points
  printf '{"verdict":"%s","mechanism":"","dependency":"","regressions":"0","open":"%s","findings":"%s","fixes":"full"}\n' "$verdict" "$lost" "$findings" > "$(field write)"
elif [ "$step" = review ]; then
  n=$(grep -c '^review ' calls.log)
  printf '{"verdict":"%s","mechanism":"%s","dependency":"","regressions":"0","open":"","findings":"[]","fixes":"full"}\n' "$(sed -n "${n}p" verdicts)" "$(sed -n "${n}p" mechanisms 2>/dev/null)" > "$(field write)"
fi
if [ "$step" = domain ]; then
  printf '{"hold":""}\n' > "$(field write)"
fi
if [ "$step" = plan ]; then
  if [ -e new-behavior ]; then
    printf '{"regressions":"0","new_behavior":"%s","hold":"","acceptance_script":""}\n' "$(sed -n 1p new-behavior)" > "$(field write)"
  else
    printf '{"regressions":"0","hold":"","acceptance_script":""}\n' > "$(field write)"
  fi
fi
if [ "$step" = design ]; then
  printf '{"decision":"%s","reason":"the retry is the smallest part"}\n' "$(sed -n 1p decision)" > "$(field write)"
fi
if [ "$step" = settle ]; then
  printf '{"parked":"[]","pr_title":"The change","pr_text":"It does the change."}\n' > "$(field write)"
fi
# A lane answers the outputs the example declares for it: its report, the reds it did not cause, its note for the owner (empty: it asks nothing) and the title and the text of the draft. The report check of the scripts is answered by e2eCommands.
# A fix also answers the two outputs of the review ledger: it resolved no id and declares no finding wontfix.
if [ "$step" = implement ]; then
  printf '{"report":"# Report\\n","uncaused":"[]","hold":"","pr_title":"The change","pr_text":"It does the change."}\n' > "$(field write)"
fi
# When the file only-hold.json exists, the implement step writes that file as its whole output file. The step that the answer resumes writes every output, with a title of its own.
if [ "$step" = implement ] && [ -e only-hold.json ]; then
  cat only-hold.json > "$(field write)"
fi
if [ "$step" = answer ]; then
  printf '{"report":"# Report\\n","uncaused":"[]","hold":"","pr_title":"The change after the answer","pr_text":"It does what the owner chose."}\n' > "$(field write)"
fi
# When the file fix-commits exists, each fix adds a commit to the folder of the item. When the file fix-hold.json exists, the first fix writes that file as its whole output file,
# and the step that the answer resumes makes the commit and writes the outputs of a fix.
work=$step
if [ "$step" = answer ] && [ -e fix-hold.json ]; then work=fix; fi
if [ "$step" = fix ] && [ -e fix-hold.json ]; then work=ask; fi
if [ "$work" = fix ] && [ -e fix-commits ]; then git -C tree -c user.name=e2e -c user.email=e2e@example.com commit -q --allow-empty -m fix; fi
# When the file fix-text exists, each fix writes its first line as the text of the draft.
if [ "$work" = fix ]; then
  words="It does the change."
  if [ -e fix-text ]; then words=$(sed -n 1p fix-text); fi
  printf '{"report":"# Report\\n","uncaused":"[]","hold":"","resolved":"[]","wontfix":"[]","pr_title":"The change","pr_text":"%s"}\n' "$words" > "$(field write)"
fi
if [ "$work" = ask ]; then cat fix-hold.json > "$(field write)"; fi
# The sweep step answers its report output and records the first line of the prompt of the example, the line that loads the skill. The line before it is the login line of this harness.
if [ "$step" = sweep ]; then
  printf '{"report":"# Report\\n"}\n' > "$(field write)"
  printf '%s\n' "$prompt" | sed -n 2p >> sweepline.log
fi
# The tool calls arrive as assistant lines of the stream, as with the real claude.
# The fake claude calls the skill that the example requires, so the session reports it.
# When the file no-skill exists, the fake reports no skill call, as a CLI that does not report them.
# The result of the call follows on a user line: with the file unknown-skill, the error that the CLI gives for a skill it did not load.
skill=%SKILL%
if [ ! -e no-skill ]; then
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_skill","name":"Skill","input":{"skill":"'"$skill"'"}}]}}'
  if [ -e unknown-skill ]; then
    echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_skill","is_error":true,"content":"<tool_use_error>Unknown skill: '"$skill"'</tool_use_error>"}]}}'
  else
    echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_skill","content":"Launching skill: '"$skill"'"}]}}'
  fi
fi
if [ "$step" = implement ]; then
  if [ -e edit-file ]; then write_call toolu_edit edited.txt; fi
  if [ -e cmds ]; then
    i=0
    while IFS= read -r c; do
      i=$((i + 1))
      bash_call "toolu_cmd$i" "$c"
    done < cmds
  fi
fi
echo '{"type":"result","session_id":"'"${resume:-s1}"'","result":"done"}'
`

// e2eLogins picks the runner "a" of the config, so no script reads the usage of a login.
type e2eLogins struct{}

func (e2eLogins) Pick(context.Context, string, string, []string, bool) (string, error) {
	return "a", nil
}

func (e2eLogins) Reset(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (e2eLogins) Headroom(context.Context) bool { return false }

func (e2eLogins) Standing(context.Context, string, string) (flow.Standing, error) {
	return flow.Standing{State: flow.StandingRoom}, nil
}

// e2ePrompts are the stubs that say more than their step. examplePrompts gives the stub of each other prompt.
var e2ePrompts = map[string]string{
	"plan":      "step=plan\nwrite={{ .output_file }}\ndata={{ .data_file }}\nbody={{ .item.body }}\n",
	"implement": "step=implement\nwrite={{ .output_file }}\ndata={{ .data_file }}\n{{ with index . \"item\" }}body={{ .body }}\n{{ end }}",
	"sweep":     "step=sweep\nwrite={{ .output_file }}\n",
	"review":    "step=review\nwrite={{ .output_file }}\ndata={{ .data_file }}\nbody={{ .item.body }}\nseen={{ .violations }}\n",
	"fix":       "step=fix\nround={{ .round }}\nwrite={{ .output_file }}\ndata={{ .data_file }}\nbody={{ .item.body }}\nfound={{ .findings }}\n",
	"settle":    "step=settle\nwrite={{ .output_file }}\nruling={{ .ruling }}\n",
	"design":    "step=design\nwrite={{ .output_file }}\n",
	"audit":     "step=audit\nseen={{ .seen }}\n",
}

// examplePrompts gives a stub for each prompt of the example, so a new prompt of the example stops no script.
func examplePrompts() (map[string]string, error) {
	files, err := filepath.Glob(filepath.Join("..", "..", "examples", "remediation", "prompts", "*.md"))
	if err != nil {
		return nil, err
	}

	prompts := map[string]string{}

	for _, file := range files {
		step := strings.TrimSuffix(filepath.Base(file), ".md")
		prompts[step] = "step=" + step + "\nwrite={{ .output_file }}\n"
	}

	maps.Copy(prompts, e2ePrompts)

	return prompts, nil
}

const e2eRunners = `agents(max_concurrent = 2)

runner(name = "a", agent = "claude", config_dir = "%DIR%")

runner(name = "b", agent = "claude", config_dir = "%DIR%")
`

// e2eProject sets sandbox = "off" because the fake claude of the scripts does not model the sandbox. The sandboxed scripts set their own project.
const e2eProject = `project(
    repo = "example/shop",
    tracker = "github",
    forge = "github",
    claims = "beads",
    beads = beads(prefix = "shop"),
    base_branch = "main",
    gate = "true",
    test_report = "r.xml",
    sandbox = "off",
    build_host = "build",
    host = host(provider = "ssh", disk_floor_gb = 50, slots = {"mutation": 1}, ssh = ssh(address = "10.0.0.5")),
    vars = {
        "round": {"base": "integration", "owner": "owner", "lane_cap": 1, "fix_rounds": 5, "label": "round"},
        "mutation_command": ["sh", "mutation.sh"],
        "review_skill": "` + e2eSkill + `",
    },
)
`

// e2eSkill is the skill that the project of the scripts names in vars.review_skill and that the fake claude calls.
const e2eSkill = "the-review-skill"

// exampleMain is the one entry of the example that the scripts replace.
const exampleMain = "def main(item):"

// oneItemCopy returns the text of the example for the scripts that run one item: its main is renamed round_main and a new main runs pipeline.
// The scripts prove the engine in a real process over the pipeline. A full round needs the queue, remedy, a base branch and a host.
func oneItemCopy(example string) (string, error) {
	if found := strings.Count(example, exampleMain); found != 1 {
		return "", fmt.Errorf("the example holds %d lines %q, want 1", found, exampleMain)
	}

	return strings.Replace(example, exampleMain, "def round_main(item):", 1) + "\n" + exampleMain + "\n    return pipeline(item)\n", nil
}

// e2eFile is a file of the work folder of a script; a program is a file that the script starts.
type e2eFile struct {
	text    string
	program bool
}

// writeE2EFiles writes each file below work, with the folders it needs.
func writeE2EFiles(work string, files map[string]e2eFile) error {
	for name, file := range files {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), e2eFolderMode); err != nil {
			return err
		}

		if err := writeE2EFile(path, file); err != nil {
			return err
		}
	}

	return nil
}

func writeE2EFile(path string, file e2eFile) error {
	if file.program {
		return exectest.Write(path, file.text)
	}

	return os.WriteFile(path, []byte(file.text), e2eFileMode)
}

// takeStopSignals gives the beehest of a script the default SIGINT and SIGHUP, also when the test process was started with one of them ignored.
func takeStopSignals() {
	exectest.TakeInterrupt()

	if signal.Ignored(syscall.SIGHUP) {
		signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	}
}

// e2eSetup is the setup of the scripts of this test binary.
var e2eSetup = e2eSetupSince(e2eStart)

// e2eSetupSince is the setup of the scripts of a run that started no sooner than start. The waits of a script that starts late end by that time.
func e2eSetupSince(start time.Time) func(*testscript.Env) error {
	return func(env *testscript.Env) error {
		takeStopSignals()
		e2eSetEnd(env, start)

		return e2eWriteWork(env)
	}
}

// addWorkflowFiles adds the one-item copy of the remediation workflow and the files that it loads from its own folder.
func addWorkflowFiles(files map[string]e2eFile) error {
	example := os.DirFS(filepath.Join("..", "..", "examples", "remediation"))
	texts := map[string]string{}

	for _, name := range []string{"workflow.star", "review_fix.star", "scope.star"} {
		data, err := fs.ReadFile(example, name)
		if err != nil {
			return err
		}

		texts[name] = string(data)
	}

	copied, err := oneItemCopy(texts["workflow.star"])
	if err != nil {
		return err
	}

	texts["workflow.star"] = copied

	for name, data := range texts {
		files["flow/"+name] = e2eFile{data, false}
	}

	return nil
}

// e2eWriteWork writes the config folder and the fake claude into the work folder of a script.
func e2eWriteWork(env *testscript.Env) error {
	env.Values[e2eInboxKey{}] = &e2eInbox{}

	work := env.WorkDir

	// The fake claude keeps a transcript where the adapter looks for it: the agent of the scripts runs in the work folder with the work folder as its login folder.
	transcripts := filepath.Dir(newAdapters(nil, nil, nil).agent(claude.Name).TranscriptPath(work, work, "session"))
	fake := strings.NewReplacer("%SKILL%", e2eSkill, "%TRANSCRIPTS%", transcripts).Replace(e2eClaude)

	files := map[string]e2eFile{
		"bin/claude":                {fake, true},
		"config/runners.star":       {strings.ReplaceAll(e2eRunners, "%DIR%", work), false},
		"config/projects/shop.star": {e2eProject, false},
	}

	if err := addWorkflowFiles(files); err != nil {
		return err
	}

	prompts, err := examplePrompts()
	if err != nil {
		return err
	}

	for name, text := range prompts {
		files["flow/prompts/"+name+".md"] = e2eFile{text, false}
	}

	if err := writeE2EFiles(work, files); err != nil {
		return err
	}

	tree := filepath.Join(work, "tree")
	if err := os.MkdirAll(tree, e2eFolderMode); err != nil {
		return err
	}

	// The remote branch of the round base points at the first commit, as in a clone, so the checks before review find a head that descends from the base.
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "commit", "-q", "--allow-empty", "-m", "start"},
		{"update-ref", "refs/remotes/origin/integration", "HEAD"},
	} {
		if result := proc.NewExecRunner("git", tree).Run(context.Background(), args); result.ExitCode != 0 {
			return fmt.Errorf("git %s: %s", args[0], result.Stderr)
		}
	}

	// A project with a forge starts no agent in a clone with no identity, so the scripts have one whatever the host has.
	identity := filepath.Join(work, "gitconfig")
	if err := os.WriteFile(identity, []byte("[user]\n\tname = e2e\n\temail = e2e@example.com\n"), 0o600); err != nil {
		return err
	}

	env.Setenv("GIT_CONFIG_GLOBAL", identity)
	env.Setenv("PATH", filepath.Join(work, "bin")+string(os.PathListSeparator)+env.Getenv("PATH"))
	env.Setenv("BEEHEST_CONFIG", filepath.Join(work, "config"))
	env.Setenv("BEEHEST_STATE_DIR", filepath.Join(work, "state"))
	env.Setenv(e2eDirVariable, work)
	// The harness has no systemd user manager on its isolated PATH, so the engine would warn in every script that no scope starts. A script that tests the scope turns the setting on and uses HOST_XDG_RUNTIME_DIR.
	env.Setenv("BEEHEST_AGENTS_REAP_LEFTOVERS", "false")
	// The scripts run rounds with a fake agent and no cap. A script that tests the refusal of a round unsets this.
	env.Setenv("BEEHEST_AGENTS_ALLOW_UNCAPPED_ROUNDS", "true")
	env.Setenv(e2eHostRuntimeVariable, hostRuntimeDir())
	env.Setenv(e2eHostSystemdRunDir, systemdRunDir())

	return nil
}

// cmdWaitFile is "waitfile <path>": it waits until the file exists.
func cmdWaitFile(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: waitfile <path>")
	}

	path := ts.MkAbs(args[0])
	e2eRunWait(ts, neg, e2eWaitingFor(ts, path, func() bool {
		_, err := os.Stat(path)

		return err == nil
	}))
}

// cmdWaitSession is "waitsession <id>": it waits until the log of the engine, flow.log in the state folder, says that the engine saved the session id.
// The engine saves the id on a goroutine of its own after the agent names it, so a kill that only waits for the agent could come before the save.
func cmdWaitSession(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: waitsession <id>")
	}

	e2eRunWait(ts, neg, e2eWaitingFor(ts, "the engine to save the session "+args[0], func() bool {
		text, err := os.ReadFile(filepath.Join(ts.Getenv("BEEHEST_STATE_DIR"), "flow.log"))

		return err == nil && slices.ContainsFunc(strings.Split(string(text), "\n"), func(line string) bool {
			return strings.Contains(line, `msg="saved the session of the agent"`) && strings.HasSuffix(line, " session="+args[0])
		})
	}))
}

// cmdWaitLine is "waitline <path> <text>": it waits until a line of the file holds the text. A run that a script starts with its stderr in a file
// writes the start of each step there, so a kill can wait for a step of one run when the file of an agent of another run comes first.
func cmdWaitLine(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: waitline <path> <text>")
	}

	e2eRunWait(ts, neg, e2eLineWait(ts, ts.MkAbs(args[0]), args[1]))
}

// cmdWaitStep is "waitstep <path> <text>": it waits as waitline does, for a file that gets the step lines of an engine. The guard counts those lines, so a run that works slowly on a busy machine is not a hang.
func cmdWaitStep(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: waitstep <path> <text>")
	}

	e2eRunWait(ts, neg, e2eStepWait(ts, ts.MkAbs(args[0]), args[1]))
}

// e2eStepWait is the wait of waitstep: its guard is a window of e2eWait with no new step, and it gives up near the end of the test as each other wait does.
// testscript stops the processes of a script shortly before the test ends, so a later guard would report their end in place of the wait that is too long.
func e2eStepWait(ts *testscript.TestScript, path, text string) e2eWaiting {
	w := e2eLineWait(ts, path, text)
	w.bound = e2eWait
	w.steps = func() int { return len(linesWith(path, " step ")) }
	if end, ok := ts.Value(e2eEndKey{}).(time.Time); ok {
		w.end = end
	}

	return w
}

// e2eLineWait is the wait for a line of the file that holds the text. Its failure gives the status of the run and the end of the file.
func e2eLineWait(ts *testscript.TestScript, path, text string) e2eWaiting {
	w := e2eWaitingFor(ts, "a line of "+path+" to hold "+text, func() bool { return len(linesWith(path, text)) > 0 })
	w.state = withFileEnd(w.state, path)

	return w
}

// e2eEndLines is the most lines of the end of a watched file that the failure of a wait gives.
const e2eEndLines = 20

// withFileEnd adds the last lines of the file to a state text, so a failed wait shows what the process wrote there.
// A dump of a process is longer than that end, so the line that says why the dump was written comes before it.
func withFileEnd(state func() string, path string) func() string {
	return func() string {
		content, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return state() + "; the file cannot be read: " + err.Error()
		}

		lines := strings.Split(strings.TrimRight(string(content), "\n"), "\n")

		from := max(0, len(lines)-e2eEndLines)
		text := state()

		if at := slices.IndexFunc(lines[:from], startsDump); at >= 0 {
			text += "; the start of a dump in the file:\n" + strings.Join(lines[at:min(from, at+e2eDumpLines)], "\n")
		}

		return text + "; the end of the file:\n" + strings.Join(lines[from:], "\n")
	}
}

// e2eDumpLines is the most lines of the start of a dump that the failure of a wait gives.
const e2eDumpLines = 5

// startsDump says that the line is the first line of a dump of a Go process.
func startsDump(line string) bool {
	return strings.HasPrefix(line, "panic: ") || strings.HasPrefix(line, "fatal error: ") || strings.HasPrefix(line, "SIG")
}

// linesWith lists the lines of the file that hold the text. A file that cannot be read has none.
func linesWith(path, text string) []string {
	content, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil
	}

	return slices.DeleteFunc(strings.Split(string(content), "\n"), func(line string) bool { return !strings.Contains(line, text) })
}

// cmdWaitStatus is "waitstatus <text>": it runs beehest status until the output holds the text.
func cmdWaitStatus(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: waitstatus <text>")
	}

	e2eRunWait(ts, neg, e2eWaitingFor(ts, "beehest status to show "+args[0], func() bool {
		out, err := e2eStatus(ts)

		return err == nil && strings.Contains(out, args[0])
	}))
}

func TestE2E_TheOneItemCopyHasOneMain(t *testing.T) {
	t.Parallel()

	example, err := os.ReadFile(filepath.Join("..", "..", "examples", "remediation", "workflow.star"))
	require.NoError(t, err)

	copied, err := oneItemCopy(string(example))
	require.NoError(t, err)

	assert.Equal(t, 1, strings.Count(copied, exampleMain))
	assert.Contains(t, copied, "def round_main(item):")
	assert.True(t, strings.HasSuffix(copied, exampleMain+"\n    return pipeline(item)\n"))
}

// e2eCommandCall runs the command words once on the host and slot class, with the mutations file text, and returns the exit code.
func e2eCommandCall(t *testing.T, dir, host, slots string, run ...string) (int, error) {
	t.Helper()

	out, err := e2eCommands{dir: dir}.Run(t.Context(), flow.CommandRequest{Run: run, Host: host, SlotClass: slots})

	return out.RC, err
}

func TestE2ECommands_CountsTheCallsOfTheSameWordsAcrossHosts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mutations"), []byte("sh m.sh => silent\nsh m.sh => clean\n"), e2eFileMode))

	first, err := e2eCommandCall(t, dir, "build", "mutation", "sh", "m.sh")
	require.NoError(t, err)
	second, err := e2eCommandCall(t, dir, "other", "", "sh", "m.sh")
	require.NoError(t, err)

	require.Equal(t, 1, first, "the first call takes the first line")
	require.Equal(t, 0, second, "the same words on another host take the second line")
}

func TestE2ECommands_AKeyThatIsAPrefixMatchesNothing(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mutations"), []byte("sh m.sh => silent\ngit => silent\n"), e2eFileMode))

	longer, err := e2eCommandCall(t, dir, "", "", "sh", "m.sh", "origin/integration")
	require.NoError(t, err)
	git, err := e2eCommandCall(t, dir, "", "", "git", "status")
	require.NoError(t, err)

	require.Equal(t, 0, longer, "a key that is a prefix of the words gives no answer")
	require.Equal(t, 0, git, "a key that is a prefix of one word gives no answer")
}

func TestE2ECommands_RefusesAMutationsLineThatIsNotAnAnswer(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ text, want string }{
		"line_without_the_arrow": {"clean\n", `mutations line 1 "clean" has no " => "`},
		"arrow_without_spaces":   {"sh m.sh => clean\nsh m.sh=>lived\n", `mutations line 2 "sh m.sh=>lived" has no " => "`},
		"unknown_answer":         {"sh m.sh => lvied\n", `mutations line 1 "sh m.sh => lvied" gives the unknown answer "lvied"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "mutations"), []byte(test.text), e2eFileMode))

			_, err := e2eCommandCall(t, dir, "", "", "git", "status")

			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestE2E_TheOneItemCopyRefusesAnExampleWithTwoMains(t *testing.T) {
	t.Parallel()

	_, err := oneItemCopy("def main(item):\n    pass\ndef main(item):\n    pass\n")

	require.ErrorContains(t, err, "holds 2 lines")
}

// remedyPackage is the package of the remedy tool in the module. The test builds the tool from it, and no file of the engine imports it.
const remedyPackage = "./examples/remediation/tools/cmd/remedy"

// e2eLedgerLimit is the longest that the scripts of testdata/e2e-ledger may run. A run of the example that waits for a person would otherwise hold the test until the limit of the test binary.
const e2eLedgerLimit = 3 * time.Minute

// remedyBuildLimit is the longest that the build of the remedy tool may take on a cold cache.
const remedyBuildLimit = 5 * time.Minute

// buildRemedy builds the remedy program of the example into a new folder and returns the folder.
func buildRemedy(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	build := proc.ExecRunner{Binary: "go", Dir: filepath.Join("..", ".."), Timeout: remedyBuildLimit}
	result := build.Run(t.Context(), []string{"build", "-o", filepath.Join(bin, "remedy"), remedyPackage})
	require.Zero(t, result.ExitCode, result.Stderr)

	return bin
}

// The scripts of testdata/e2e-ledger run the example with ledger_dir set. The command steps admit-implement and ledger-design start the built remedy tool, and the script reads the ledger folder with it afterwards.
func TestE2E_TheAdmitAndLedgerStepsOfTheExampleReachTheLedgerFolderThroughTheRealRemedyTool(t *testing.T) {
	t.Parallel()

	bin := buildRemedy(t)

	setup := func(env *testscript.Env) error {
		env.Setenv("PATH", bin+string(os.PathListSeparator)+env.Getenv("PATH"))

		return e2eSetup(env)
	}

	runWithinLimit(e2eT{t}, testscript.Params{
		Dir:   "testdata/e2e-ledger",
		Setup: setup,
		Cmds:  map[string]func(*testscript.TestScript, bool, []string){"replace": cmdReplace, "subst": cmdSubst, "exitcode": cmdExitCode},
	}, e2eLedgerLimit)
}

// e2eT adapts a test to the interface that testscript runs on.
type e2eT struct{ *testing.T }

func (t e2eT) Run(name string, f func(testscript.T)) {
	t.T.Run(name, func(t *testing.T) { f(e2eT{t}) })
}

func (e2eT) Verbose() bool { return testing.Verbose() }

// serialT runs each script in the test that holds it, so a script never waits for a free slot of the test binary.
type serialT struct{ testscript.T }

func (serialT) Parallel() {}

func (t serialT) Run(name string, f func(testscript.T)) {
	t.T.Run(name, func(inner testscript.T) { f(serialT{inner}) })
}

// runWithinLimit runs the scripts of p and fails a script that runs longer than limit, counted from the start of the script.
func runWithinLimit(t testscript.T, p testscript.Params, limit time.Duration) {
	p.Deadline = time.Now().Add(limit)
	testscript.RunT(serialT{t}, p)
}

func TestScripts(t *testing.T) {
	t.Parallel()

	tools := writeTools(t)

	testscript.Run(t, testscript.Params{
		Dir:   "testdata/e2e",
		Setup: e2eSetup,
		Cmds: map[string]func(*testscript.TestScript, bool, []string){
			"waitfile": cmdWaitFile, "waitstatus": cmdWaitStatus, "waitsession": cmdWaitSession, "waitline": cmdWaitLine, "waitstep": cmdWaitStep,
			"example": cmdExample, "fixture": cmdFixture, "script": cmdScript, "subst": cmdSubst, "isolate": isolateFunc(tools), "exitcode": cmdExitCode, "noclaims": cmdNoClaims, "mode": cmdMode,
			"swarmfakes": cmdSwarmFakes, "batchsetup": cmdBatchSetup, "replace": cmdReplace, "serve": cmdServe, "fakeclaude": cmdFakeClaude, "deskfakes": cmdDeskFakes, "deskinit": cmdDeskInit,
			"incidentfakes": cmdIncidentFakes, "incidentinit": cmdIncidentInit, "maintfakes": cmdMaintFakes, "maintinit": cmdMaintInit,
			"rdinit": cmdResearchDeskInit, "rdfakes": cmdResearchDeskFakes,
			"pipeinit": cmdPipelineInit, "pipefakes": cmdPipelineFakes,
			"approvalsfakes": cmdApprovalsFakes, "forgefake": cmdForgeFake, "approvalsinit": cmdApprovalsInit, "approvalskeys": cmdApprovalsKeys,
			"reviewfakes": cmdReviewLoopFakes, "claudemodel": cmdClaudeModel, "pgdatabase": cmdPgDatabase, "dbquery": cmdDBQuery,
			"oldrun": cmdOldRun, "silentdb": cmdSilentDB, "repeatadvice": cmdRepeatAdvice,
			"advised":   cmdAdvised,
			"inboxhold": cmdInboxHold, "inboxwait": cmdInboxWait, "inboxrelease": cmdInboxRelease,
		},
		Condition: e2eCondition,
	})
}

func (e2eFiles) Feedback(context.Context, string, string, int) (flow.PullFeedback, error) {
	return flow.PullFeedback{}, nil
}

func (f e2eFiles) Edit(ctx context.Context, project, item string, request flow.EditRequest) (flow.EditResult, error) {
	if on, ok := f.onGitHub(project); ok {
		return on.Edit(ctx, project, item, request)
	}

	return flow.EditResult{}, nil
}

func (e2eFiles) Tag(context.Context, string, string, flow.TagRequest) (flow.TagResult, error) {
	return flow.TagResult{}, nil
}

func (e2eFiles) Checks(context.Context, string, string, int) (flow.PullChecks, error) {
	return flow.PullChecks{}, nil
}

func (e2eFiles) ResolveThread(context.Context, string, string, int, string) (int, bool, error) {
	return 0, false, nil
}

func (e2eFiles) Runs(context.Context, string) (ciruns.Runs, error) {
	return nil, forge.NoCapability(forge.AbilityRuns, "the end-to-end forge has no runs")
}
