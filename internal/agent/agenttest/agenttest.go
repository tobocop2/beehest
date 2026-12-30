// Package agenttest holds the conformance suite for agent.Adapter. The test of an adapter runs the suite against the adapter, and the suite starts a fake CLI in place of the real one.
// Every new adapter package must call TestAdapter from its tests.
package agenttest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/mod/semver"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	prompt   = "do the step"
	token    = "tok-suite-value"
	leakName = "BEEHEST_SUITE_LEAK"
	// session is the session whose resume option and transcript the suite checks, and other is a second session.
	session = "suite-session"
	other   = "suite-other"
	// runFolder is the run folder of the launches that the suite compares.
	runFolder = "/run/folder"
	// fakeCLI prints the arguments, the standard input and the environment of the run, one item for each line.
	fakeCLI = "#!/bin/sh\necho \"args=$*\"\necho \"stdin=$(cat)\"\nenv\n"
)

// Reporter is the part of testing.T the suite uses. A test of the suite passes a recorder to see a failure.
type Reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// Factory returns a new adapter.
type Factory func() agent.Adapter

// Option changes what TestAdapter checks.
type Option func(*options)

type options struct {
	costLine string
	launch   []string
	server   ServerSample
	// subagents runs the two arms that read the argument list with subagents on.
	subagents bool
}

// WithSubagents runs the arms that read the argument list with subagents on, for an adapter whose arguments that turn them off name a file of the run.
// CheckSubagents still checks the switch.
func WithSubagents() Option {
	return func(o *options) { o.subagents = true }
}

// subagentsOn is an adapter whose plain launch is the one of a run that may start subagents.
type subagentsOn struct{ agent.Adapter }

func (a subagentsOn) Plain(in agent.LaunchInput) agent.Launch {
	in.Subagents = true

	return a.Adapter.Plain(in)
}

// argsFactory returns the factory of an arm that reads the argument list.
func (o options) argsFactory(factory Factory) Factory {
	if o.subagents {
		return func() agent.Adapter { return subagentsOn{factory()} }
	}

	return factory
}

// ServerSample is what the server of the CLI prints, for CheckServer.
type ServerSample struct {
	// ListenLine is the line that the server prints once it listens, and ListenURL the URL that the line names.
	ListenLine, ListenURL string
	// TakenLine is the line that the server prints on its stderr when its port is in use.
	TakenLine string
	// Models is an answer of the Models call. It names Model, written as provider/model, with the base URL BaseURL.
	Models, Model, BaseURL string
	// Config is an answer of the Config call. It names the model Named, written as provider/model.
	Config, Named string
	// IdleAnswers are the answers of the Work calls when no work is open, one for each call, and BusyAnswers answers that name the open work BusyIDs, sorted.
	IdleAnswers, BusyAnswers, BusyIDs []string
}

// WithLaunchArgs gives the arguments that the launch of the adapter adds after the arguments of the profile in a plain run. The suite checks the whole
// argument list of the CLI against the profile and these arguments. An adapter whose launch adds none passes no option.
func WithLaunchArgs(args ...string) Option {
	return func(o *options) { o.launch = args }
}

// WithCostLine gives a line of the output of the CLI that reports dollars. An adapter whose profile sets StreamsCost must pass one: the suite checks that
// Calls reads dollars from it (Seen.Spent above 0) and returns the same other fields for each reader.
func WithCostLine(line string) Option {
	return func(o *options) { o.costLine = line }
}

// WithServer gives what the server of the CLI prints. An adapter whose profile sets a Server must pass one: the suite checks that Listening, BaseURL and
// Idle read it.
func WithServer(sample ServerSample) Option {
	return func(o *options) { o.server = sample }
}

// TestAdapter runs the conformance suite against the adapter that make returns, as testing/fstest.TestFS does for a file system.
func TestAdapter(t *testing.T, make Factory, opts ...Option) {
	t.Helper()

	var o options
	for _, opt := range opts {
		opt(&o)
	}

	t.Run("the_profile_names_a_binary_and_a_login", func(t *testing.T) {
		CheckProfile(t, make())
	})
	t.Run("a_run_follows_the_profile", func(t *testing.T) {
		CheckRun(t, o.argsFactory(make)(), t.TempDir(), o.launch...)
	})
	t.Run("a_launch_keeps_its_files_inside_the_run_folder", func(t *testing.T) {
		CheckLaunch(t, make())
	})
	testServer(t, make, o)
	testSessions(t, make)
	testLimits(t, make, o)
}

// testServer runs the arm for the server of the profile.
func testServer(t *testing.T, make Factory, o options) {
	t.Helper()
	t.Run("a_server_of_the_profile_answers_every_call", func(t *testing.T) {
		CheckServer(t, make(), o.server)
	})
}

// testSessions runs the arms for the output lines and the transcript of a session, and for the way that the prompt reaches the CLI.
func testSessions(t *testing.T, make Factory) {
	t.Helper()
	t.Run("a_launch_sends_the_prompt_the_way_it_says", func(t *testing.T) {
		CheckPrompt(t, make(), t.TempDir())
	})
	t.Run("a_line_with_no_call_holds_no_call", func(t *testing.T) {
		CheckCalls(t, make())
	})
	t.Run("a_resumed_session_has_its_transcript_in_the_login_folder", func(t *testing.T) {
		CheckTranscript(t, make(), t.TempDir())
	})
}

// CheckTranscript checks, for a profile with a resume option, the resume option and the transcript path that the agents check before a resume: a start
// after a lost run resumes the session only when that file exists. The option must name the session, as a token of its own or as the whole value of one
// --opt=<id> token, and the path must be a file of that session inside the login folder. A profile with no resume option is not asked.
func CheckTranscript(r Reporter, adapter agent.Adapter, dir string) {
	r.Helper()

	profile := adapter.Profile()
	if profile.Resume == nil {
		return
	}

	option := profile.Resume(session)
	expect(r, slices.ContainsFunc(option, namesSession), "the resume option %q does not name the session %q", option, session)
	checkTranscriptPath(r, adapter, dir)
}

// namesSession reports whether the argument is the session id, or a --opt=<id> token whose value after the first "=" is the session id. A token with
// only dashes before the "=" has no option name and does not count.
func namesSession(arg string) bool {
	name, value, _ := strings.Cut(arg, "=")

	return arg == session || (strings.TrimLeft(name, "-") != "" && value == session)
}

// checkTranscriptPath checks that the transcript of the session of the suite is a file inside the login folder dir, and that another session has another file.
func checkTranscriptPath(r Reporter, adapter agent.Adapter, dir string) {
	r.Helper()

	work := filepath.Join(dir, "work")
	path := adapter.TranscriptPath(dir, work, session)
	rel, err := filepath.Rel(dir, path)
	expect(r, err == nil && filepath.IsLocal(rel), "the transcript %q of a session is outside the login folder %q, where the resumed CLI reads it", path, dir)
	expect(r, path != adapter.TranscriptPath(dir, work, other), "the transcript path %q names one file for the sessions %q and %q", path, session, other)
}

// testLimits runs the arms for the no-edit settings and the cost cap of the profile.
func testLimits(t *testing.T, make Factory, o options) {
	t.Helper()
	t.Run("a_step_with_no_edits_follows_the_no_edit_profile", func(t *testing.T) {
		CheckNoEdits(t, o.argsFactory(make)(), t.TempDir(), o.launch...)
	})
	t.Run("a_step_starts_no_subagent_unless_it_may", func(t *testing.T) {
		CheckSubagents(t, make())
	})
	t.Run("a_cost_cap_follows_the_profile", func(t *testing.T) {
		CheckBudget(t, make(), t.TempDir(), o.costLine)
	})
}

func expect(r Reporter, ok bool, format string, args ...any) {
	r.Helper()

	if !ok {
		r.Errorf(format, args...)
	}
}

// CheckProfile checks that the profile names a binary to find on PATH and the variables that point the CLI at its own login, and that it sets both bounds
// of the supported versions or neither.
func CheckProfile(r Reporter, adapter agent.Adapter) {
	r.Helper()

	profile := adapter.Profile()

	expect(r, profile.Binary != "", "the profile has no binary")
	expect(r, !strings.ContainsRune(profile.Binary, filepath.Separator), "the binary %q is a path: the runner looks the name up on PATH", profile.Binary)
	expect(r, len(profile.ConfigVars) > 0, "the profile has no login variable: the CLI would use the login of the caller")
	expect(r, (profile.SupportedFrom == "") == (profile.SupportedBefore == ""),
		"the profile sets one bound of the supported versions: set both SupportedFrom and SupportedBefore, or neither")
	checkServerProfile(r, profile)
}

// checkServerProfile checks the version and the password variable of the server of a profile that has one.
func checkServerProfile(r Reporter, profile agent.Profile) {
	r.Helper()

	if profile.Server == nil {
		return
	}

	checkServerFrom(r, profile.Server.From())
	expect(r, profile.SupportedFrom != "",
		"the profile sets a Server but no supported versions: the runner reads the version only for a profile with a range")
	expect(r, profile.Server.Password() != "",
		"the profile sets a Server with no password variable: any process on the loopback address could use the server of the run")
}

// checkServerFrom checks that the first version of a server is a version. A run compares the version of the CLI with it, and a text that is no version is
// below every version, so each CLI would go through the server.
func checkServerFrom(r Reporter, from string) {
	r.Helper()

	if from == "" {
		r.Errorf("the profile sets a Server with no first version: no run would know whether to start it")

		return
	}

	expect(r, semver.IsValid("v"+from), "the first version %q of the Server is not a version: write it as 2.0.0", from)
}

// The port, the URL, the model that no answer names and the unrelated line that CheckServer gives to a server.
const (
	serverPort   = 4101
	serverURL    = "http://127.0.0.1:4101"
	unnamedModel = "provider/a-model-that-no-answer-names"
	otherLine    = "not a line of the output"
)

// CheckServer checks the server of a profile that has one: the arguments of each call name the port or the URL they got, Listening reads the URL from the
// listen line and nothing from an unrelated line, PortTaken takes only the line of a port in use, BaseURL reads the model of the sample from its models answer, and Open reads
// the open work of the sample from the answers of the Work calls, and gives an error when one of them is no answer.
func CheckServer(r Reporter, adapter agent.Adapter, sample ServerSample) {
	r.Helper()

	server := adapter.Profile().Server
	if server == nil {
		return
	}

	checkServerArgs(r, server)
	checkListening(r, server, sample.ListenLine, sample.ListenURL)
	checkPortTaken(r, server, sample.TakenLine)
	checkBaseURL(r, server, sample)
	checkNamed(r, server, sample)
	checkOpen(r, server, sample)
}

// checkServerArgs checks that the arguments of each call name the port or the URL they got.
func checkServerArgs(r Reporter, server agent.Server) {
	r.Helper()

	checkArgsName(r, "Serve", server.Serve(serverPort), strconv.Itoa(serverPort))
	checkArgsName(r, "Attach", server.Attach(serverURL), serverURL)
	checkArgsName(r, "Models", server.Models(serverURL), serverURL)
	checkArgsName(r, "Config", server.Config(serverURL), serverURL)

	for _, args := range server.Work(serverURL) {
		checkArgsName(r, "Work", args, serverURL)
	}
}

// checkOpen checks that Open reads no work from the idle answers and the ids of the sample from the busy ones, and that it gives an error when any one of
// the answers is no answer.
func checkOpen(r Reporter, server agent.Server, sample ServerSample) {
	r.Helper()

	calls := len(server.Work(serverURL))
	if calls == 0 || len(sample.IdleAnswers) != calls || len(sample.BusyAnswers) != calls {
		r.Errorf("the profile sets a Server, but the suite has no answer for each Work call: pass WithServer")

		return
	}

	checkIDs(r, server, sample.IdleAnswers, nil)
	checkIDs(r, server, sample.BusyAnswers, sample.BusyIDs)

	for i := range calls {
		checkNoAnswer(r, server, sample.IdleAnswers, i)
	}
}

// checkNoAnswer checks that Open gives an error when the Work call i has no answer.
func checkNoAnswer(r Reporter, server agent.Server, idle []string, i int) {
	r.Helper()

	for _, printed := range []string{otherLine, ""} {
		answers := slices.Clone(idle)
		answers[i] = printed

		_, err := server.Open(answers)
		expect(r, err != nil, "Open gives no error for the answer %q of the Work call %d: a step that works would end", printed, i+1)
	}
}

// checkIDs checks that Open reads the ids want from the answers.
func checkIDs(r Reporter, server agent.Server, answers, want []string) {
	r.Helper()

	ids, err := server.Open(answers)
	slices.Sort(ids)
	expect(r, err == nil && slices.Equal(ids, want), "Open must read the open work %q from the answers %q: it returns %q and %v", want, answers, ids, err)
}

// checkArgsName checks that one of the arguments of the call holds the value that the call got.
func checkArgsName(r Reporter, call string, args []string, value string) {
	r.Helper()

	named := slices.ContainsFunc(args, func(arg string) bool { return strings.Contains(arg, value) })
	expect(r, named, "the arguments %q of %s do not name %s", args, call, value)
}

// checkListening checks that Listening reads url from the listen line, and no URL from an unrelated line.
func checkListening(r Reporter, server agent.Server, line, url string) {
	r.Helper()

	if line == "" {
		r.Errorf("the profile sets a Server, but the suite has no listen line: pass WithServer")

		return
	}

	got, ok := server.Listening(line)
	expect(r, ok && got == url, "Listening does not read the URL %q from the listen line %q: it returns %q and %t", url, line, got, ok)

	_, ok = server.Listening(otherLine)
	expect(r, !ok, "Listening takes a line with no URL for the listen line")
}

// checkPortTaken checks that PortTaken takes the line of a port that is in use, and no unrelated line.
func checkPortTaken(r Reporter, server agent.Server, line string) {
	r.Helper()

	if line == "" {
		r.Errorf("the profile sets a Server, but the suite has no line of a port in use: pass WithServer")

		return
	}

	expect(r, server.PortTaken(line), "PortTaken does not take the line %q of a port in use", line)
	expect(r, !server.PortTaken(otherLine), "PortTaken takes an unrelated line for a port in use")
}

// checkNamed checks that Named reads the model of the sample from its config answer, and that a text which is no answer is an error.
func checkNamed(r Reporter, server agent.Server, sample ServerSample) {
	r.Helper()

	if sample.Config == "" {
		r.Errorf("the profile sets a Server, but the suite has no answer of the config call: pass WithServer")

		return
	}

	got, err := server.Named(sample.Config)
	expect(r, err == nil && got == sample.Named, "Named does not read the model %q from the config answer: it returns %q and %v", sample.Named, got, err)

	_, err = server.Named(otherLine)
	expect(r, err != nil, "Named gives no error for a text that is no config answer")
}

// checkBaseURL checks that BaseURL reads the model of the sample from its models answer, that a model which the answer does not name is the error that makes
// the runner ask again, and that a text which is no answer is an error.
func checkBaseURL(r Reporter, server agent.Server, sample ServerSample) {
	r.Helper()

	if sample.Models == "" {
		r.Errorf("the profile sets a Server, but the suite has no answer of the models call: pass WithServer")

		return
	}

	got, err := server.BaseURL(sample.Models, sample.Model)
	expect(r, err == nil && got == sample.BaseURL, "BaseURL does not read the base URL %q of %s from the models answer: it returns %q and %v",
		sample.BaseURL, sample.Model, got, err)

	_, err = server.BaseURL(sample.Models, unnamedModel)
	expect(r, errors.Is(err, agent.ErrModelNotNamed),
		"for a model that the models answer does not name, BaseURL must return an error that wraps agent.ErrModelNotNamed: it returns %v", err)

	_, err = server.BaseURL(otherLine, sample.Model)
	expect(r, err != nil, "BaseURL gives no error for a text that is no models answer")
}

// CheckRun starts a fake CLI named by the profile, in dir, and checks what it saw: the arguments of the profile, the prompt on stdin,
// the login folder in each login variable, the token in its variable and none of the other variables of the caller. The argument list is exact: the arguments
// of the profile, then launch, the arguments that the launch of the adapter adds.
func CheckRun(r Reporter, adapter agent.Adapter, dir string, launch ...string) {
	r.Helper()

	profile := adapter.Profile()

	if err := exectest.Write(filepath.Join(dir, profile.Binary), fakeCLI); err != nil {
		r.Errorf("cannot write the fake CLI: %v", err)

		return
	}

	var out bytes.Buffer

	result := runFake(adapter, dir, &out)

	expect(r, result.Outcome == agent.OutcomeExited && result.ExitCode == 0, "the run did not exit with code 0: %+v", result)
	checkSeen(r, profile, dir, strings.Split(out.String(), "\n"), launch)
}

// runFake starts the adapter in dir with the prompt, the token and one variable of the caller that must not reach the CLI.
func runFake(adapter agent.Adapter, dir string, out io.Writer, change ...func(*agent.Spec)) agent.Result {
	spec := agent.Spec{
		Adapter:      adapter,
		Runner:       model.Runner{Name: "suite", Agent: model.Agent("suite"), ConfigDir: dir},
		Dir:          dir,
		ConfigFolder: dir,
		Prompt:       prompt,
		Env:          map[string]string{"PATH": dir + ":/bin:/usr/bin", leakName: "leak"},
		Token:        token,
		Log:          out,
	}

	for _, set := range change {
		set(&spec)
	}

	version := func(context.Context, []string, []string) (string, error) { return adapter.Profile().SupportedFrom, nil }

	return agent.Runner{Version: version}.Run(context.Background(), spec)
}

// CheckNoEdits starts the fake CLI with NoEdits set, and checks that it got the arguments of the profile followed by NoEditArgs, with no EditArgs.
// The argument list is exact, and launch is what the launch of the adapter adds after it. It also checks that the adapter tells the CLI in some way that the
// run may not edit: with an argument of the profile, or with a launch that differs from the one of a run that may edit.
func CheckNoEdits(r Reporter, adapter agent.Adapter, dir string, launch ...string) {
	r.Helper()

	profile := adapter.Profile()

	if !writeFake(r, profile, dir) {
		return
	}

	var out bytes.Buffer

	runFake(adapter, dir, &out, func(s *agent.Spec) { s.NoEdits = true })

	args := slices.Concat(profile.Args, profile.NoEditArgs, launch)
	expect(r, slices.Contains(strings.Split(out.String(), "\n"), "args="+strings.Join(args, " ")), "the CLI of a step with no edits did not get the arguments %q", args)

	may, none := adapter.Plain(agent.LaunchInput{RunDir: runFolder, Edits: true}), adapter.Plain(agent.LaunchInput{RunDir: runFolder})
	expect(r, len(profile.EditArgs)+len(profile.NoEditArgs) > 0 || !sameLaunch(may, none),
		"nothing tells the CLI that a step may not edit: set EditArgs or NoEditArgs in the profile, or read Edits in the launch")
}

// CheckSubagents checks that the plain launch and the sandbox of a run that may start no subagent differ from the ones of a run that may, with everything
// else the same. The difference is the switch of the CLI, whose effect only a run of the real CLI shows. Neither launch may refuse to start.
func CheckSubagents(r Reporter, adapter agent.Adapter) {
	r.Helper()

	launches := map[string]func(agent.LaunchInput) agent.Launch{"plain launch": adapter.Plain}
	if adapter.Profile().Sandbox {
		launches["sandbox"] = func(in agent.LaunchInput) agent.Launch {
			return adapter.Sandbox(agent.SandboxPlan{Work: "/work"}, in)
		}
	}

	for name, launch := range launches {
		none := launch(agent.LaunchInput{RunDir: runFolder, Edits: true})
		may := launch(agent.LaunchInput{RunDir: runFolder, Edits: true, Subagents: true})

		expect(r, !sameLaunch(none, may), "the %s does not tell the CLI that a step may start no subagent: read Subagents in the launch", name)
		expect(r, none.Refusal == "" && may.Refusal == "", "the %s refuses to start: %s%s", name, none.Refusal, may.Refusal)
	}
}

// sameLaunch reports whether two launches start the CLI in the same way. The text form of a launch lists its maps in the order of their keys.
func sameLaunch(a, b agent.Launch) bool {
	return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b)
}

// CheckBudget starts the fake CLI with a cost cap of one dollar and checks that the profile keeps its word. A profile with BudgetFlag must pass the flag and the
// cap. A profile with StreamsCost and no flag must start, and the fake CLI reports no cost, so the run ends as OutcomeBudgetCap. A profile with neither must
// refuse the run. A profile with StreamsCost also needs costLine, a line that reports dollars, which Calls must read as Seen.Spent above 0.
func CheckBudget(r Reporter, adapter agent.Adapter, dir, costLine string) {
	r.Helper()

	profile := adapter.Profile()

	if !writeFake(r, profile, dir) {
		return
	}

	var out bytes.Buffer

	result := runFake(adapter, dir, &out, func(s *agent.Spec) { s.MaxBudget = 1 })
	checkCapped(r, profile, result, out.String())

	if profile.StreamsCost {
		checkCostLine(r, adapter, costLine)
	}
}

// checkCapped checks the outcome of a run with a cost cap of one dollar against the way that the profile caps cost.
func checkCapped(r Reporter, profile agent.Profile, result agent.Result, out string) {
	r.Helper()

	switch {
	case profile.BudgetFlag != "":
		args := strings.Join(slices.Concat(profile.Args, profile.EditArgs, []string{profile.BudgetFlag, "1"}), " ")
		expect(r, strings.Contains(out, "args="+args), "the CLI did not get the cost cap %q %q", profile.BudgetFlag, "1")
	case profile.StreamsCost:
		expect(r, result.Outcome == agent.OutcomeBudgetCap, "a capped run that reported no cost ended as %q, not as a budget cap", result.Outcome)
	default:
		expect(r, result.Outcome == agent.OutcomeNotStarted, "the profile has no way to cap the cost, but a capped run ended as %q", result.Outcome)
	}
}

// writeFake writes the fake CLI that the profile names into dir. It reports false, after a failure, when it cannot.
func writeFake(r Reporter, profile agent.Profile, dir string) bool {
	r.Helper()

	if err := exectest.Write(filepath.Join(dir, profile.Binary), fakeCLI); err != nil {
		r.Errorf("cannot write the fake CLI: %v", err)

		return false
	}

	return true
}

// checkCostLine checks that Calls reads dollars from the cost line, and that its other fields are the same for a second reader of the same line.
func checkCostLine(r Reporter, adapter agent.Adapter, line string) {
	r.Helper()

	if line == "" {
		r.Errorf("the profile sets StreamsCost, but the suite has no line that reports dollars: pass WithCostLine")

		return
	}

	first, second := adapter.Calls(line), adapter.Calls(line)

	expect(r, first.Spent > 0, "the line %q reports dollars, but Calls returns Spent %v", line, first.Spent)

	first.Spent, second.Spent = 0, 0
	expect(r, fmt.Sprintf("%+v", first) == fmt.Sprintf("%+v", second), "Calls returns different fields (besides Spent) for a second reader of the line %q", line)
}

// checkSeen checks the lines the fake CLI printed against the profile.
func checkSeen(r Reporter, profile agent.Profile, dir string, seen, launch []string) {
	r.Helper()

	args := slices.Concat(profile.Args, profile.EditArgs, launch)
	expect(r, slices.Contains(seen, "args="+strings.Join(args, " ")), "the CLI did not get the arguments of the profile %q", args)
	expect(r, slices.Contains(seen, "stdin="+prompt), "the CLI did not get the prompt on stdin")

	for _, name := range profile.ConfigVars {
		expect(r, slices.Contains(seen, name+"="+dir), "the login variable %s does not hold the login folder", name)
	}

	expect(r, profile.TokenVar == "" || hasPrefix(seen, profile.TokenVar+"="), "the token variable %s is not set", profile.TokenVar)
	expect(r, !hasPrefix(seen, leakName+"="), "the CLI saw %s, a variable of the caller", leakName)
}

// CheckLaunch checks that every file of the plain launch and of the sandbox stays inside the run folder, and every login file inside the login folder: a local path, with no absolute path and no "..".
// The runner refuses a run whose launch breaks this, so an adapter that breaks it never starts.
func CheckLaunch(r Reporter, adapter agent.Adapter) {
	r.Helper()

	in := agent.LaunchInput{RunDir: runFolder, Write: []string{outputFile}, Skills: []string{skillFolder}, Edits: true}
	plain := adapter.Plain(in)

	checkLaunchFiles(r, "plain launch", plain)
	checkOpens(r, "plain launch", plain, in.Write)

	if adapter.Profile().Sandbox {
		box := adapter.Sandbox(agent.SandboxPlan{Work: "/work"}, in)

		checkLaunchFiles(r, "sandbox", box)
		checkOpens(r, "sandbox", box, in.Write)
	}
}

// checkLaunchFiles checks the files and the copies of a launch.
func checkLaunchFiles(r Reporter, source string, launch agent.Launch) {
	r.Helper()

	checkFiles(r, source, launch.Files)
	checkFiles(r, source, launch.Copies)
	checkFiles(r, source, launch.LoginCopies)
}

// outputFile is the output file and skillFolder the skill folder that CheckLaunch gives to each launch.
const (
	outputFile  = "/state/outputs/1.step/output.json"
	skillFolder = "/home/o/login/skills/review"
)

// checkOpens checks that the arguments or the environment of a launch name the folder of each file of write. A launch that never names the folder leaves the
// file closed to the file tools: the agent then asks for a permission that a run in print mode cannot grant.
func checkOpens(r Reporter, source string, launch agent.Launch, write []string) {
	r.Helper()

	seen := strings.Join(slices.Concat(launch.Args, model.EnvPairs(launch.Env)), "\n")

	for _, file := range write {
		expect(r, strings.Contains(seen, filepath.Dir(file)), "the launch (%s) never names the folder of the output file %s, so the file tools cannot read it", source, file)
	}
}

func checkFiles(r Reporter, source string, files map[string]string) {
	r.Helper()

	for name := range files {
		expect(r, filepath.IsLocal(name), "the launch file %q is outside the run folder (%s)", name, source)
	}
}

// CheckCalls checks that a line which is not a tool call holds no call.
func CheckCalls(r Reporter, adapter agent.Adapter) {
	r.Helper()

	seen := adapter.Calls("not a line of the output")

	expect(r, len(seen.Shell) == 0, "a line with no call holds the shell calls %v", seen.Shell)
	expect(r, len(seen.Skills) == 0, "a line with no call holds the skill calls %q", seen.Skills)
	expect(r, len(seen.Refused) == 0 && len(seen.Denials) == 0 && !seen.Result && seen.Limit == nil && seen.Denied == "", "a line with no call holds a refusal, a result, a limit or a denial: %+v", seen)
}

func hasPrefix(lines []string, prefix string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, prefix) })
}
