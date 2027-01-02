package agenttest_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
	"github.com/tobocop2/beehest/internal/model"
)

// recorder is a Reporter that keeps the failures instead of failing the test.
type recorder struct {
	failures []string
}

func (*recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// fakeAdapter is a correct adapter. Each field of a flawed one switches on one wrong behavior.
type fakeAdapter struct {
	profile agent.Profile
	// invent makes Calls report a call and a limit on every line.
	invent bool
	// denies makes Calls report a denial, and nothing else, on every line.
	denies bool
	// refuses makes Calls report a refused call, and nothing else, on every line.
	refuses bool
	// resulting makes Calls report a result line, and nothing else, on every line.
	resulting bool
	// reads makes Calls read dollars from a line "spent <n>".
	reads bool
	// files is the Files of the plain launch and of the sandbox.
	files map[string]string
	// extra is the arguments that the plain launch and the sandbox always add.
	extra []string
	// offArgs is the arguments that they add for a run that may start no subagent.
	offArgs []string
	// closed makes the plain launch and the sandbox leave each output file closed to the file tools.
	closed bool
	// denySubagents makes the plain launch and the sandbox tell the CLI in a variable that the run may start no subagent.
	denySubagents bool
	// refusal is the Refusal of the plain launch and of the sandbox.
	refusal string
	// denyEdits makes the plain launch and the sandbox tell the CLI in a variable that the run may not edit.
	denyEdits bool
	// transcript replaces the transcript path, <configDir>/<session>, when it is set.
	transcript func(configDir, session string) string
}

func (a fakeAdapter) Profile() agent.Profile { return a.profile }

func (a fakeAdapter) Plain(in agent.LaunchInput) agent.Launch { return a.launch(in) }

func (a fakeAdapter) Sandbox(_ agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	return a.launch(in)
}

// launch is the plain launch and the sandbox: the files, and a working directory for each file of in.Write unless the adapter leaves them closed.
func (a fakeAdapter) launch(in agent.LaunchInput) agent.Launch {
	launch := agent.Launch{Files: a.files, Args: slices.Clone(a.extra), Env: map[string]string{}, Refusal: a.refusal}

	if a.denySubagents && !in.Subagents {
		launch.Env["FAKE_SUBAGENTS"] = "deny"
		launch.Args = append(launch.Args, a.offArgs...)
	}

	if a.denyEdits && !in.Edits {
		launch.Env["FAKE_PERMISSION"] = "deny"
	}

	if a.closed {
		return launch
	}

	for _, file := range in.Write {
		launch.Args = append(launch.Args, "--add-dir", filepath.Dir(file))
	}

	return launch
}

func (fakeAdapter) Line(string) (string, string) { return "", "" }

func (fakeAdapter) ReadUsage(context.Context, model.Runner) model.Reading {
	return model.Unknown("the fake agent cannot report usage")
}

func (a fakeAdapter) TranscriptPath(configDir, _, session string) string {
	if a.transcript != nil {
		return a.transcript(configDir, session)
	}

	return filepath.Join(configDir, session)
}

func (a fakeAdapter) Calls(line string) agent.Seen {
	if a.reads && strings.HasPrefix(line, "spent ") {
		return agent.Seen{Spent: 1}
	}

	if a.invent {
		return agent.Seen{Shell: []agent.Call{{Text: "ls"}}, Skills: []agent.Call{{Text: "s"}}, Limit: &agent.Limit{Kind: agent.LimitRate}}
	}

	if a.denies {
		return agent.Seen{Denied: "paused"}
	}

	if a.refuses {
		return agent.Seen{Refused: []string{"rm -rf"}}
	}

	if a.resulting {
		return agent.Seen{Result: true}
	}

	return agent.Seen{}
}

func good() fakeAdapter {
	return fakeAdapter{
		profile:   agent.Profile{Binary: "fake-cli", Args: []string{"-p", "--json"}, ConfigVars: []string{"FAKE_CONFIG_DIR"}, TokenVar: "FAKE_TOKEN"},
		denyEdits: true, denySubagents: true,
	}
}

func TestTestAdapter_PassesACorrectAdapter(t *testing.T) {
	t.Parallel()

	agenttest.TestAdapter(t, func() agent.Adapter { return good() })
}

func TestTestAdapter_PassesAnAdapterWithASupportedVersionRange(t *testing.T) {
	t.Parallel()

	// The fake CLI prints no version, so the suite must answer the version check with the first supported version, or no run would start.
	agenttest.TestAdapter(t, func() agent.Adapter {
		a := good()
		a.profile.SupportedFrom, a.profile.SupportedBefore = "3.0.0", "4.0.0"

		return a
	})
}

func TestCheckRun_AnAdapterWhoseRangeTheSuiteVersionMissesDoesNotRun(t *testing.T) {
	t.Parallel()

	a := good()
	a.profile.SupportedFrom, a.profile.SupportedBefore = "3.0.0", "3.0.0"

	var r recorder

	agenttest.CheckRun(&r, a, t.TempDir())

	require.NotEmpty(t, r.failures, "a range that holds no version stops every run")
}

// The listen line of the fake server, the URL that it names, and the models answer of the server with the model and the base URL that it names.
const (
	listenLine   = "listening on http://127.0.0.1:46149"
	listenURL    = "http://127.0.0.1:46149"
	takenLine    = "port 46149 is in use"
	modelsAnswer = "provider/model http://127.0.0.1:18080/v1"
	namedModel   = "provider/model"
	modelBaseURL = "http://127.0.0.1:18080/v1"
	idleAnswer   = "no session"
	busyAnswer   = "session 1"
	configAnswer = "model provider/model"
)

func sample() agenttest.ServerSample {
	return agenttest.ServerSample{
		ListenLine: listenLine, ListenURL: listenURL, TakenLine: takenLine, Models: modelsAnswer, Model: namedModel, BaseURL: modelBaseURL, Config: configAnswer, Named: namedModel,
		IdleAnswers: []string{idleAnswer}, BusyAnswers: []string{busyAnswer}, BusyIDs: []string{"1"},
	}
}

// fakeServer is a correct server. Each field of a flawed one switches on one wrong behavior.
type fakeServer struct {
	from, password                                  string
	portless, detached, unasked, deaf, greedy, lies bool
	blind, plain, calm, jumpy                       bool
	aimless, sleepless, asleep                      bool
	mute, vague, credulous                          bool
	heard                                           *atomic.Int32
}

func goodServer() fakeServer { return fakeServer{from: "2.0.0", password: "FAKE_PASSWORD"} }

func (s fakeServer) From() string { return s.from }

func (s fakeServer) Password() string { return s.password }

func (s fakeServer) Serve(port int) []string {
	if s.portless {
		return []string{"serve"}
	}

	return []string{"serve", fmt.Sprintf("--port=%d", port)}
}

func (s fakeServer) Attach(url string) []string {
	if s.detached {
		return nil
	}

	return []string{"--server", url}
}

func (s fakeServer) PortTaken(line string) bool {
	return s.jumpy || (!s.calm && line == takenLine)
}

func (s fakeServer) Models(url string) []string {
	if s.unasked {
		return []string{"models"}
	}

	return []string{"models", url}
}

func (s fakeServer) Work(url string) [][]string {
	if s.aimless {
		return [][]string{{"work"}}
	}

	return [][]string{{"work", url}}
}

func (s fakeServer) Config(url string) []string {
	if s.mute {
		return []string{"config"}
	}

	return []string{"config", url}
}

// Named reads an answer of the form "model <model>".
func (s fakeServer) Named(printed string) (string, error) {
	name, ok := strings.CutPrefix(printed, "model ")

	switch {
	case s.vague:
		return "", nil
	case ok || s.credulous:
		return name, nil
	}

	return "", errors.New("no answer")
}

// Open reads an answer of the form "session <id>".
func (s fakeServer) Open(printed []string) ([]string, error) {
	id, named := strings.CutPrefix(printed[0], "session ")

	switch {
	case s.asleep:
		return nil, nil
	case s.sleepless || named:
		return []string{id}, nil
	case printed[0] == idleAnswer:
		return nil, nil
	}

	return nil, errors.New("no answer")
}

// BaseURL reads an answer of the form "<model> <base URL>".
func (s fakeServer) BaseURL(printed, model string) (string, error) {
	if s.lies {
		return listenURL, nil
	}

	if name, base, ok := strings.Cut(printed, " "); ok && name == model && !s.blind {
		return base, nil
	}

	if s.plain {
		return "", errors.New("no such model")
	}

	return "", agent.ErrModelNotNamed
}

func (s fakeServer) Listening(line string) (string, bool) {
	if s.heard != nil {
		s.heard.Add(1)
	}

	if s.greedy {
		return listenURL, true
	}

	address, found := strings.CutPrefix(line, "listening on ")

	return address, found && !s.deaf
}

func TestCheckServer(t *testing.T) {
	t.Parallel()

	const (
		address  = "http://127.0.0.1:4101"
		notRead  = `BaseURL does not read the base URL "` + modelBaseURL + `" of provider/model from the models answer: it returns `
		notNamed = "for a model that the models answer does not name, BaseURL must return an error that wraps agent.ErrModelNotNamed: it returns "
		noAnswer = "BaseURL gives no error for a text that is no models answer"
		noWork   = "the profile sets a Server, but the suite has no answer for each Work call: pass WithServer"
	)

	whole := func(*agenttest.ServerSample) {}
	cases := []struct {
		name   string
		change func(*fakeServer)
		cut    func(*agenttest.ServerSample)
		want   []string
	}{
		{"a_correct_server", func(*fakeServer) {}, whole, nil},
		{"serve_without_the_port", func(s *fakeServer) { s.portless = true }, whole, []string{`the arguments ["serve"] of Serve do not name 4101`}},
		{"attach_without_the_url", func(s *fakeServer) { s.detached = true }, whole, []string{"the arguments [] of Attach do not name " + address}},
		{"models_without_the_url", func(s *fakeServer) { s.unasked = true }, whole, []string{`the arguments ["models"] of Models do not name ` + address}},
		{
			"a_listen_line_not_read", func(s *fakeServer) { s.deaf = true }, whole,
			[]string{`Listening does not read the URL "` + listenURL + `" from the listen line "` + listenLine + `": it returns "` + listenURL + `" and false`},
		},
		{"every_line_taken_for_the_listen_line", func(s *fakeServer) { s.greedy = true }, whole, []string{"Listening takes a line with no URL for the listen line"}},
		{"a_port_in_use_not_seen", func(s *fakeServer) { s.calm = true }, whole, []string{`PortTaken does not take the line "` + takenLine + `" of a port in use`}},
		{"every_line_taken_for_a_port_in_use", func(s *fakeServer) { s.jumpy = true }, whole, []string{"PortTaken takes an unrelated line for a port in use"}},
		{
			"no_line_of_a_port_in_use", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.TakenLine = "" },
			[]string{"the profile sets a Server, but the suite has no line of a port in use: pass WithServer"},
		},
		{
			"a_base_url_from_anything", func(s *fakeServer) { s.lies = true }, whole,
			[]string{notRead + `"` + listenURL + `" and <nil>`, notNamed + "<nil>", noAnswer},
		},
		{"an_answer_never_read", func(s *fakeServer) { s.blind = true }, whole, []string{notRead + `"" and ` + agent.ErrModelNotNamed.Error()}},
		{"a_missing_model_with_a_plain_error", func(s *fakeServer) { s.plain = true }, whole, []string{notNamed + "no such model"}},
		{"config_without_the_url", func(s *fakeServer) { s.mute = true }, whole, []string{`the arguments ["config"] of Config do not name ` + address}},
		{
			"the_model_of_the_config_not_read", func(s *fakeServer) { s.vague = true }, whole,
			[]string{`Named does not read the model "provider/model" from the config answer: it returns "" and <nil>`, "Named gives no error for a text that is no config answer"},
		},
		{"a_config_read_from_anything", func(s *fakeServer) { s.credulous = true }, whole, []string{"Named gives no error for a text that is no config answer"}},
		{
			"no_config_answer", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.Config = "" },
			[]string{"the profile sets a Server, but the suite has no answer of the config call: pass WithServer"},
		},
		{"work_without_the_url", func(s *fakeServer) { s.aimless = true }, whole, []string{`the arguments ["work"] of Work do not name ` + address}},
		{
			"work_from_every_answer", func(s *fakeServer) { s.sleepless = true }, whole,
			[]string{
				`Open must read the open work [] from the answers ["no session"]: it returns ["no session"] and <nil>`,
				`Open gives no error for the answer "not a line of the output" of the Work call 1: a step that works would end`,
				`Open gives no error for the answer "" of the Work call 1: a step that works would end`,
			},
		},
		{
			"no_work_from_any_answer", func(s *fakeServer) { s.asleep = true }, whole,
			[]string{
				`Open must read the open work ["1"] from the answers ["session 1"]: it returns [] and <nil>`,
				`Open gives no error for the answer "not a line of the output" of the Work call 1: a step that works would end`,
				`Open gives no error for the answer "" of the Work call 1: a step that works would end`,
			},
		},
		{"no_idle_answer", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.IdleAnswers = nil }, []string{noWork}},
		{"no_busy_answer", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.BusyAnswers = nil }, []string{noWork}},
		{
			"no_listen_line", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.ListenLine = "" },
			[]string{"the profile sets a Server, but the suite has no listen line: pass WithServer"},
		},
		{
			"no_models_answer", func(*fakeServer) {}, func(s *agenttest.ServerSample) { s.Models = "" },
			[]string{"the profile sets a Server, but the suite has no answer of the models call: pass WithServer"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server, given := goodServer(), sample()
			tc.change(&server)
			tc.cut(&given)

			adapter := good()
			adapter.profile.Server = server

			var r recorder

			agenttest.CheckServer(&r, adapter, given)
			assert.Equal(t, tc.want, r.failures)
		})
	}

	var r recorder

	agenttest.CheckServer(&r, good(), agenttest.ServerSample{})
	assert.Empty(t, r.failures, "a profile with no server is not asked")
}

func TestTestAdapter_PassesAnAdapterWithAServer(t *testing.T) {
	t.Parallel()

	heard := &atomic.Int32{}

	t.Cleanup(func() { assert.Positive(t, heard.Load(), "the suite asks the server of the profile") })

	agenttest.TestAdapter(t, func() agent.Adapter {
		server := goodServer()
		server.heard = heard

		a := good()
		a.profile.SupportedFrom, a.profile.SupportedBefore, a.profile.Server = "1.0.0", "3.0.0", server

		return a
	}, agenttest.WithServer(sample()))
}

const rangeFailure = "the profile sets one bound of the supported versions: set both SupportedFrom and SupportedBefore, or neither"

func TestCheckProfile(t *testing.T) {
	t.Parallel()

	flawed := func(change func(*agent.Profile)) fakeAdapter {
		a := good()
		change(&a.profile)

		return a
	}

	served := func(change func(*fakeServer)) fakeAdapter {
		return flawed(func(p *agent.Profile) {
			server := goodServer()
			change(&server)
			p.SupportedFrom, p.SupportedBefore, p.Server = "1.0.0", "3.0.0", server
		})
	}

	cases := []struct {
		name    string
		adapter fakeAdapter
		want    string
	}{
		{"a_correct_profile", good(), ""},
		{"no_binary", flawed(func(p *agent.Profile) { p.Binary = "" }), "the profile has no binary"},
		{"a_binary_that_is_a_path", flawed(func(p *agent.Profile) { p.Binary = "/usr/bin/fake" }), `the binary "/usr/bin/fake" is a path: the runner looks the name up on PATH`},
		{"both_bounds_of_a_range", flawed(func(p *agent.Profile) { p.SupportedFrom, p.SupportedBefore = "1.0.0", "2.0.0" }), ""},
		{"only_the_first_supported_version", flawed(func(p *agent.Profile) { p.SupportedFrom = "1.0.0" }), rangeFailure},
		{"only_the_first_unsupported_version", flawed(func(p *agent.Profile) { p.SupportedBefore = "2.0.0" }), rangeFailure},
		{"a_server_with_a_range", served(func(*fakeServer) {}), ""},
		{
			"a_server_with_no_range", flawed(func(p *agent.Profile) { p.Server = goodServer() }),
			"the profile sets a Server but no supported versions: the runner reads the version only for a profile with a range",
		},
		{
			"a_server_with_no_first_version", served(func(s *fakeServer) { s.from = "" }),
			"the profile sets a Server with no first version: no run would know whether to start it",
		},
		{
			"a_server_with_a_v_before_its_first_version", served(func(s *fakeServer) { s.from = "v2.0.0" }),
			`the first version "v2.0.0" of the Server is not a version: write it as 2.0.0`,
		},
		{
			"a_server_with_a_word_as_its_first_version", served(func(s *fakeServer) { s.from = "two" }),
			`the first version "two" of the Server is not a version: write it as 2.0.0`,
		},
		{
			"a_server_with_no_password", served(func(s *fakeServer) { s.password = "" }),
			"the profile sets a Server with no password variable: any process on the loopback address could use the server of the run",
		},
		{"no_login_variable", flawed(func(p *agent.Profile) { p.ConfigVars = nil }), "the profile has no login variable: the CLI would use the login of the caller"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var r recorder

			agenttest.CheckProfile(&r, tc.adapter)

			if tc.want == "" {
				assert.Empty(t, r.failures)

				return
			}

			assert.Contains(t, r.failures, tc.want)
		})
	}
}

func TestCheckRun(t *testing.T) {
	t.Parallel()

	t.Run("a_correct_adapter_passes", func(t *testing.T) {
		t.Parallel()

		var r recorder

		agenttest.CheckRun(&r, good(), t.TempDir())

		assert.Empty(t, r.failures)
	})

	t.Run("a_profile_without_a_token_variable_passes", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.profile.TokenVar = ""

		var r recorder

		agenttest.CheckRun(&r, a, t.TempDir())

		assert.Empty(t, r.failures)
	})

	t.Run("a_login_variable_of_the_caller_is_a_failure", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.profile.ConfigVars = []string{"BEEHEST_SUITE_LEAK"}

		var r recorder

		agenttest.CheckRun(&r, a, t.TempDir())

		assert.Contains(t, r.failures, "the CLI saw BEEHEST_SUITE_LEAK, a variable of the caller")
	})

	t.Run("a_stray_launch_argument_that_nobody_declared_is_a_failure", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.extra = []string{"--stray"}

		var r recorder

		agenttest.CheckRun(&r, a, t.TempDir())

		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "the CLI did not get the arguments")
	})

	t.Run("a_declared_launch_argument_passes", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.extra = []string{"--settings", "{}"}

		var r recorder

		agenttest.CheckRun(&r, a, t.TempDir(), "--settings", "{}")

		assert.Empty(t, r.failures)
	})

	t.Run("a_declared_launch_argument_that_the_adapter_never_adds_is_a_failure", func(t *testing.T) {
		t.Parallel()

		var r recorder

		agenttest.CheckRun(&r, good(), t.TempDir(), "--settings", "{}")

		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "the CLI did not get the arguments")
	})

	t.Run("a_folder_that_does_not_exist_is_a_failure", func(t *testing.T) {
		t.Parallel()

		var r recorder

		agenttest.CheckRun(&r, good(), filepath.Join(t.TempDir(), "none"))

		assert.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "cannot write the fake CLI")
	})
}

func TestCheckLaunch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no_file", nil, ""},
		{"a_file_in_a_folder_of_the_run_folder", map[string]string{"conf/hooks.json": "x"}, ""},
		{"a_path_with_dot_dot", map[string]string{"../hooks.json": "x"}, `the launch file "../hooks.json" is outside the run folder`},
		{"a_path_that_climbs_inside", map[string]string{"a/../../b": "x"}, `the launch file "a/../../b" is outside the run folder`},
		{"an_absolute_path", map[string]string{"/etc/hooks.json": "x"}, `the launch file "/etc/hooks.json" is outside the run folder`},
		{"an_empty_path", map[string]string{"": "x"}, `the launch file "" is outside the run folder`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a := good()
			a.files = tc.files
			a.profile.Sandbox = true

			var r recorder

			agenttest.CheckLaunch(&r, a)

			if tc.want == "" {
				assert.Empty(t, r.failures)

				return
			}

			assert.Contains(t, r.failures, tc.want+" (plain launch)")
			assert.Contains(t, r.failures, tc.want+" (sandbox)")
		})
	}
}

func TestCheckLaunch_AnAdapterThatLeavesTheOutputFileClosedFailsInEveryLaunchMode(t *testing.T) {
	t.Parallel()

	a := good()
	a.closed = true
	a.profile.Sandbox = true

	var r recorder

	agenttest.CheckLaunch(&r, a)

	const text = "never names the folder of the output file /state/outputs/1.step/output.json, so the file tools cannot read it"

	assert.Equal(t, []string{"the launch (plain launch) " + text, "the launch (sandbox) " + text}, r.failures)
}

func TestCheckLaunch_DoesNotAskAProfileWithoutASandboxForOne(t *testing.T) {
	t.Parallel()

	a := good()
	a.files = map[string]string{"../x": "x"}

	var r recorder

	agenttest.CheckLaunch(&r, a)

	assert.Equal(t, []string{`the launch file "../x" is outside the run folder (plain launch)`}, r.failures)
}

// climbingLogin is an adapter whose sandboxed launch copies a folder to a path outside the login folder of the run.
type climbingLogin struct{ agent.Adapter }

func (a climbingLogin) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	launch := a.Adapter.Sandbox(plan, in)
	launch.LoginCopies = map[string]string{"../skills": "/home/o/login/skills/review"}

	return launch
}

func TestCheckLaunch_ACopyOutsideTheLoginFolderIsAFailure(t *testing.T) {
	t.Parallel()

	a := good()
	a.profile.Sandbox = true

	var r recorder

	agenttest.CheckLaunch(&r, climbingLogin{a})

	assert.Equal(t, []string{`the launch file "../skills" is outside the run folder (sandbox)`}, r.failures)
}

func TestTestAdapter_PassesAnAdapterWhoseLaunchAddsTheArgumentsItDeclares(t *testing.T) {
	t.Parallel()

	a := good()
	a.extra = []string{"--settings", "{}"}

	agenttest.TestAdapter(t, func() agent.Adapter { return a }, agenttest.WithLaunchArgs("--settings", "{}"))
}

func TestTestAdapter_ReadsTheArgumentsOfARunWithSubagentsWhenAsked(t *testing.T) {
	t.Parallel()

	a := good()
	a.offArgs = []string{"--policy", "/a/file/of/the/run"}

	agenttest.TestAdapter(t, func() agent.Adapter { return a }, agenttest.WithSubagents())
}

func TestTestAdapter_PassesAnAdapterThatStreamsItsCostWhenGivenACostLine(t *testing.T) {
	t.Parallel()

	a := good()
	a.profile.StreamsCost, a.reads = true, true

	agenttest.TestAdapter(t, func() agent.Adapter { return a }, agenttest.WithCostLine("spent 1"))
}

func TestCheckNoEdits(t *testing.T) {
	t.Parallel()

	t.Run("a_profile_with_no_edit_arguments_passes", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.denyEdits = false
		a.profile.EditArgs = []string{"--edit"}
		a.profile.NoEditArgs = []string{"--read-only"}

		var r recorder

		agenttest.CheckNoEdits(&r, a, t.TempDir())

		assert.Empty(t, r.failures)
	})

	t.Run("a_stray_launch_argument_of_a_step_with_no_edits_is_a_failure", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.extra = []string{"--stray"}

		var r recorder

		agenttest.CheckNoEdits(&r, a, t.TempDir())

		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "the CLI of a step with no edits did not get the arguments")
	})

	t.Run("a_declared_launch_argument_of_a_step_with_no_edits_passes", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.extra = []string{"--settings", "{}"}

		var r recorder

		agenttest.CheckNoEdits(&r, a, t.TempDir(), "--settings", "{}")

		assert.Empty(t, r.failures)
	})

	t.Run("a_launch_that_denies_the_edits_passes", func(t *testing.T) {
		t.Parallel()

		a := good()

		var r recorder

		agenttest.CheckNoEdits(&r, a, t.TempDir())

		assert.Empty(t, r.failures)
	})

	t.Run("an_adapter_that_starts_every_step_the_same_way_fails", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.denyEdits = false

		var r recorder

		agenttest.CheckNoEdits(&r, a, t.TempDir())

		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "nothing tells the CLI that a step may not edit")
	})
}

func TestCheckSubagents(t *testing.T) {
	t.Parallel()

	check := func(change func(*fakeAdapter)) []string {
		a := good()
		a.profile.Sandbox = true
		change(&a)

		var r recorder

		agenttest.CheckSubagents(&r, a)

		return r.failures
	}

	assert.Empty(t, check(func(*fakeAdapter) {}))

	same := check(func(a *fakeAdapter) { a.denySubagents = false })
	assert.ElementsMatch(t, []string{
		"the plain launch does not tell the CLI that a step may start no subagent: read Subagents in the launch",
		"the sandbox does not tell the CLI that a step may start no subagent: read Subagents in the launch",
	}, same)

	refused := check(func(a *fakeAdapter) { a.refusal = "no" })
	require.Len(t, refused, 2)
	assert.Contains(t, refused[0], "refuses to start")

	assert.Len(t, check(func(a *fakeAdapter) { a.profile.Sandbox, a.denySubagents = false, false }), 1, "an adapter with no sandbox is asked for the plain launch only")
}

func TestCheckBudget(t *testing.T) {
	t.Parallel()

	streams := func() fakeAdapter {
		a := good()
		a.profile.StreamsCost, a.reads = true, true

		return a
	}

	cases := []struct {
		name    string
		adapter fakeAdapter
		line    string
		want    string
	}{
		{"a_profile_with_no_cap_refuses_the_run", good(), "", ""},
		{"a_profile_that_streams_its_cost", streams(), "spent 1", ""},
		{"a_profile_that_streams_its_cost_with_no_cost_line", streams(), "", "the profile sets StreamsCost, but the suite has no line that reports dollars: pass WithCostLine"},
		{"a_cost_line_that_calls_does_not_read", func() fakeAdapter { a := streams(); a.reads = false; return a }(), "spent 1", `the line "spent 1" reports dollars, but Calls returns Spent 0`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var r recorder

			agenttest.CheckBudget(&r, tc.adapter, t.TempDir(), tc.line)

			if tc.want == "" {
				assert.Empty(t, r.failures)

				return
			}

			assert.Contains(t, r.failures, tc.want)
		})
	}

	t.Run("a_profile_with_a_cost_flag_gets_the_cap", func(t *testing.T) {
		t.Parallel()

		a := good()
		a.profile.BudgetFlag = "--max-budget"

		var r recorder

		agenttest.CheckBudget(&r, a, t.TempDir(), "")

		assert.Empty(t, r.failures)
	})
}

func TestCheckCalls(t *testing.T) {
	t.Parallel()

	var r recorder

	agenttest.CheckCalls(&r, good())

	assert.Empty(t, r.failures)

	a := good()
	a.invent = true

	agenttest.CheckCalls(&r, a)

	require.Len(t, r.failures, 3)
	assert.Contains(t, r.failures[0], "shell calls")
	assert.Contains(t, r.failures[1], "skill calls")
	assert.Contains(t, r.failures[2], "a limit")
}

func TestTestAdapter_PassesAnAdapterThatResumesASession(t *testing.T) {
	t.Parallel()

	a := good()
	a.profile.Resume = func(id string) []string { return []string{"--resume", id} }

	agenttest.TestAdapter(t, func() agent.Adapter { return a })
}

func TestCheckTranscript(t *testing.T) {
	t.Parallel()

	resumes := func(transcript func(configDir, session string) string) fakeAdapter {
		a := good()
		a.profile.Resume = func(id string) []string { return []string{"--resume", id} }
		a.transcript = transcript

		return a
	}
	option := func(resume func(id string) []string) fakeAdapter {
		a := resumes(nil)
		a.profile.Resume = resume

		return a
	}

	const unnamed = "does not name the session"

	cases := []struct {
		name    string
		adapter fakeAdapter
		want    string
	}{
		{"a_resumable_session_with_its_transcript_in_the_login_folder", resumes(nil), ""},
		{"a_resume_option_of_one_token_names_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(id string) []string { return []string{"--resume=" + id} }

			return a
		}(), ""},
		{"a_profile_with_no_resume_option_is_not_asked", func() fakeAdapter {
			a := good()
			a.transcript = func(string, string) string { return "/elsewhere" }

			return a
		}(), ""},
		{"a_transcript_outside_the_login_folder", resumes(func(_, session string) string { return filepath.Join("/elsewhere", session) }), "is outside the login folder"},
		{"one_transcript_for_every_session", resumes(func(configDir, _ string) string { return filepath.Join(configDir, "transcript") }), "names one file for the sessions"},
		{"a_resume_option_that_does_not_name_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(string) []string { return []string{"--continue"} }

			return a
		}(), unnamed},
		{"a_resume_option_with_the_file_name_of_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(id string) []string { return []string{"--resume", id + ".jsonl"} }

			return a
		}(), unnamed},
		{"a_resume_option_with_a_prefix_on_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(id string) []string { return []string{"--resume", "ses_" + id} }

			return a
		}(), unnamed},
		{"a_resume_option_of_one_token_with_the_file_name_of_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(id string) []string { return []string{"--resume=" + id + ".jsonl"} }

			return a
		}(), unnamed},
		{"an_option_whose_value_after_the_first_equals_sign_is_not_the_session", func() fakeAdapter {
			a := resumes(nil)
			a.profile.Resume = func(id string) []string { return []string{"--a=b=" + id} }

			return a
		}(), unnamed},
		{"a_resume_option_with_an_argument_after_the_session", option(func(id string) []string { return []string{"--resume", id, "--fork-session"} }), ""},
		{"a_resume_option_with_the_session_in_another_case", option(func(id string) []string { return []string{"--resume", strings.ToUpper(id)} }), unnamed},
		{"a_resume_option_of_one_token_with_the_session_in_another_case", option(func(id string) []string { return []string{"--resume=" + strings.ToUpper(id)} }), unnamed},
		{"a_resume_option_with_a_space_before_the_session", option(func(id string) []string { return []string{"--resume", " " + id} }), unnamed},
		{"a_resume_option_with_a_space_after_the_session", option(func(id string) []string { return []string{"--resume", id + " "} }), unnamed},
		{"a_resume_option_of_one_token_with_a_space_before_the_session", option(func(id string) []string { return []string{"--resume= " + id} }), unnamed},
		{"a_resume_option_of_one_token_with_a_space_after_the_session", option(func(id string) []string { return []string{"--resume=" + id + " "} }), unnamed},
		{"a_resume_option_and_the_session_in_one_token_with_a_space", option(func(id string) []string { return []string{"--resume " + id} }), unnamed},
		{"a_resume_option_of_one_token_with_quotation_marks_on_the_session", option(func(id string) []string { return []string{`--resume="` + id + `"`} }), unnamed},
		{"a_resume_option_with_a_part_of_the_session", option(func(id string) []string { return []string{"--resume", id[:len(id)-1]} }), unnamed},
		{"a_resume_option_of_one_token_with_a_part_of_the_session", option(func(id string) []string { return []string{"--resume=" + id[:len(id)-1]} }), unnamed},
		{"the_session_with_the_dashes_of_an_option", option(func(id string) []string { return []string{"--" + id} }), unnamed},
		{"an_option_with_no_name_before_the_equals_sign", option(func(id string) []string { return []string{"=" + id} }), unnamed},
		{"an_option_with_dashes_and_no_name_before_the_equals_sign", option(func(id string) []string { return []string{"--=" + id} }), unnamed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var r recorder

			agenttest.CheckTranscript(&r, tc.adapter, t.TempDir())

			if tc.want == "" {
				assert.Empty(t, r.failures)

				return
			}

			require.Len(t, r.failures, 1)
			assert.Contains(t, r.failures[0], tc.want)
		})
	}
}

func TestCheckCalls_ADenialAloneIsAFailure(t *testing.T) {
	t.Parallel()

	a := good()
	a.denies = true

	var r recorder

	agenttest.CheckCalls(&r, a)

	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "Denied:paused")
}

func TestCheckCalls_ARefusedCallAloneIsAFailure(t *testing.T) {
	t.Parallel()

	a := good()
	a.refuses = true

	var r recorder

	agenttest.CheckCalls(&r, a)

	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "Refused:[rm -rf]")
}

func TestCheckCalls_AResultLineAloneIsAFailure(t *testing.T) {
	t.Parallel()

	a := good()
	a.resulting = true

	var r recorder

	agenttest.CheckCalls(&r, a)

	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "Result:true")
}

func TestTheSuiteReportsAFakeCLIThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")

	for name, check := range map[string]func(*recorder){
		"CheckNoEdits": func(r *recorder) { agenttest.CheckNoEdits(r, good(), missing) },
		"CheckBudget":  func(r *recorder) { agenttest.CheckBudget(r, good(), missing, "") },
	} {
		var r recorder

		check(&r)

		require.Len(t, r.failures, 1, name)
		assert.Contains(t, r.failures[0], "cannot write the fake CLI", name)
	}
}
