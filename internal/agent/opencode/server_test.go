package opencode_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// fakeServeArg makes the test binary act as the server of a fake OpenCode 2.x: "serve --port <P> --hostname <host>".
const fakeServeArg = "--fake-opencode-serve"

// fakeServeTimeout bounds the reads of the fake server.
const fakeServeTimeout = 10 * time.Second

// TestMain lets the test binary act as the Landlock helper, as beehest does in main, and as the server of a fake OpenCode 2.x.
func TestMain(m *testing.M) {
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	if len(os.Args) > 1 && os.Args[1] == fakeServeArg {
		os.Exit(fakeServe(os.Args[2:]))
	}

	os.Exit(m.Run())
}

// fakePasswordArg carries to the fake server the value of OPENCODE_PASSWORD that the fake opencode script was started with.
const fakePasswordArg = "--fake-password"

// testProcessArg carries to the fake server the id of the test process.
const testProcessArg = "--test-process"

// argument is the argument that follows name, or missing when args has none.
func argument(args []string, name, missing string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}

	return missing
}

// fakeServe listens on the host and the port that the arguments name, prints the listen line of OpenCode 2.x, and serves until it is killed or the test process is gone.
// When it cannot listen, it prints the error of OpenCode for a port in use, so the run tries another port. It answers "ok" to a request that carries the password of
// fakePasswordArg, and 401 to any other request or when that password is empty.
func fakeServe(args []string) int {
	password := argument(args, fakePasswordArg, "")

	pid, err := strconv.Atoi(argument(args, testProcessArg, ""))
	if err != nil {
		return 1
	}

	port := argument(args, "--port", "0")

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort(argument(args, "--hostname", "127.0.0.1"), port))
	if err != nil {
		_, _ = io.WriteString(os.Stderr, "Failed to start server. Is port "+port+" in use?\n") //nolint:errcheck // a fake server

		return 1
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, got, ok := r.BasicAuth(); !ok || password == "" || got != password {
			http.Error(w, "Authentication required", http.StatusUnauthorized)

			return
		}

		_, _ = io.WriteString(w, "ok") //nolint:errcheck // a fake server
	})
	server := &http.Server{ReadHeaderTimeout: fakeServeTimeout, Handler: handler}

	_, _ = io.WriteString(os.Stdout, "server listening on http://"+ln.Addr().String()+"\n") //nolint:errcheck // a fake server

	go func() {
		exectest.AwaitGone(pid)

		_ = ln.Close() // the process ends next
	}()

	_ = server.Serve(ln) //nolint:errcheck // the server ends with an error when its listener closes

	return 0
}

// servesWithTheTestBinary is the line of a fake opencode script that hands "serve" to the fake server of the test binary.
func servesWithTheTestBinary() string {
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}

	return "if [ \"$1\" = serve ]; then exec '" + self + "' " + fakeServeArg + " \"$@\" " + fakePasswordArg + " \"$OPENCODE_PASSWORD\" " + testProcessArg + " " + strconv.Itoa(os.Getpid()) + "; fi\n"
}

// stubEntry is the entry of a model of opencode.json in the answer of the models route of OpenCode 2.5.1, as the M3 printed it.
const stubEntry = `{"id":"m","modelID":"m","providerID":"stubprov","name":"m","package":"@opencode/ai/providers/openai-compatible",` +
	`"settings":{"apiKey":"none","baseURL":"http://127.0.0.1:18080/v1","provider":"stubprov"},` +
	`"capabilities":{"tools":true,"input":["text","image"],"output":["text"]},"variants":[{"id":"low","settings":{"reasoningEffort":"low"}}],` +
	`"time":{"released":0},"cost":[],"status":"active","enabled":true,"limit":{"context":200000,"output":32000}}`

// builtInEntry is the entry of a model that OpenCode 2.5.1 ships, as the M3 printed it, with its variants cut to one.
const builtInEntry = `{"id":"muse-ember-1.1-free","modelID":"muse-ember-1.1-free","providerID":"opencode","type":"chat","family":"muse-ember-free",` +
	`"name":"Muse Ember 1.1 Free","package":"@opencode/ai/providers/openai/responses","settings":{"apiKey":"public","baseURL":"https://opencode.ai/inference/openai/v1"},` +
	`"capabilities":{"tools":true,"input":["text"],"output":["text"],"temperature":true},"variants":[{"id":"low","settings":{"reasoningEffort":"low"}}],` +
	`"time":{"released":1796688000000},"cost":[{"input":0,"output":0,"cache":{"read":0,"write":0}}],"status":"active","enabled":true,"limit":{"context":1048576,"output":270000}}`

// modelsAnswer is an answer of the models route of OpenCode 2.5.1 with the entries.
func modelsAnswer(entries ...string) string {
	return `{"location":{"directory":"/w"},"data":[` + strings.Join(entries, ",") + "]}\n"
}

func TestBaseURL_ReadsTheBaseURLAtSettings(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	base, err := server.BaseURL(modelsAnswer(builtInEntry, stubEntry), "stubprov/m")
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:18080/v1", base)

	base, err = server.BaseURL(modelsAnswer(builtInEntry, stubEntry), "opencode/muse-ember-1.1-free")
	require.NoError(t, err)
	assert.Equal(t, "https://opencode.ai/inference/openai/v1", base, "a built-in model has its base URL at the same place")
}

func TestBaseURL_DoesNotReadATopLevelBaseURL(t *testing.T) {
	t.Parallel()

	_, err := opencode.New().Profile().Server.BaseURL(`{"data":[{"id":"m","providerID":"stubprov","baseURL":"https://provider.test/v1"}]}`, "stubprov/m")
	require.ErrorIs(t, err, agent.ErrModelNotNamed, "no measured OpenCode answer has a base URL outside settings")
}

func TestBaseURL_AnAnswerThatLacksTheModelIsTheNotNamedYetError(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server
	noBase := `{"id":"m","providerID":"stubprov","settings":{"baseURL":""}}`

	for answer, why := range map[string]string{
		modelsAnswer():             "the first answer of a server is empty",
		modelsAnswer(builtInEntry): "the list fills in parts and does not name the model yet",
		modelsAnswer(noBase):       "an entry with no base URL names no host",
	} {
		_, err := server.BaseURL(answer, "stubprov/m")
		require.ErrorIs(t, err, agent.ErrModelNotNamed, why)
		require.EqualError(t, err, "OpenCode names no provider host for the model stubprov/m, so the step does not start. "+
			"Add the host of its provider to sandbox(network = [...]) of the step. Also check the config of OpenCode: OpenCode skips, with no error, a part of its config that it does not accept", why)
	}

	_, err := server.BaseURL("not json", "stubprov/m")
	require.ErrorContains(t, err, "opencode api GET /api/model", "an answer that is not JSON names the call")
	require.NotErrorIs(t, err, agent.ErrModelNotNamed, "an answer that does not decode is not asked again")
}

func TestProviderHost_TheAnswerOfTheCLINamesTheHostOfTheModel(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server
	answer := modelsAnswer(`{"id":"other","providerID":"local","settings":{"baseURL":"http://127.0.0.1:18080/v1"}}`,
		`{"id":"m","providerID":"stubprov","settings":{"baseURL":"https://provider.test/v1"}}`)

	base, err := server.BaseURL(answer, "stubprov/m")
	require.NoError(t, err)
	assert.Equal(t, "https://provider.test/v1", base)

	base, err = server.BaseURL(answer, "local/other")
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:18080/v1", base, "a loopback provider is named the same way")
}

func TestProviderHost_AModelThatTheAnswerLacksStopsTheStep(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	_, err := server.BaseURL(modelsAnswer(stubEntry), "stubprov/n")
	require.ErrorContains(t, err, "OpenCode names no provider host for the model stubprov/n")
	require.ErrorContains(t, err, "sandbox(network = [...])")
}

// configAnswer is the answer of the config route of OpenCode 2.6.7 with the documents, as a Linux host printed its shape.
func configAnswer(documents ...string) string {
	return `{"location":{"directory":"/w","project":{"id":"global","directory":"/","canonical":"/"}},"data":[` + strings.Join(documents, ",") + `]}` + "\n"
}

// document is the entry of a config file in the config answer, with its info.
func document(info string) string {
	return `{"type":"document","path":"/login/opencode/opencode.json","info":` + info + `}`
}

func TestServer_NamedReadsTheModelThatAStepWithNoModelRuns(t *testing.T) {
	t.Parallel()

	const (
		top    = `{"model":{"providerID":"fake","model":"fake-model"}}`
		build  = `{"agents":{"build":{"model":{"providerID":"other","model":"aaa"}}}}`
		mine   = `{"default_agent":"mine","agents":{"mine":{"model":{"providerID":"own","model":"m"}},"build":{"model":{"providerID":"other","model":"aaa"}}}}`
		slash  = `{"model":{"providerID":"openrouter","model":"vendor/m"}}`
		folder = `{"type":"directory","path":"/login/opencode"}`
	)

	server := opencode.New().Profile().Server

	for name, row := range map[string]struct {
		answer, want string
	}{
		"no config file":                         {configAnswer(folder), ""},
		"a config that names no model":           {configAnswer(document(`{}`)), ""},
		"the model of the config":                {configAnswer(document(top), folder), "fake/fake-model"},
		"a later document wins":                  {configAnswer(document(slash), document(top)), "fake/fake-model"},
		"a later document with no model":         {configAnswer(document(top), document(`{}`)), "fake/fake-model"},
		"a model name with a slash":              {configAnswer(document(slash)), "openrouter/vendor/m"},
		"the model of the agent build wins":      {configAnswer(document(build), document(top)), "other/aaa"},
		"the model of the default agent wins":    {configAnswer(document(mine), document(top)), "own/m"},
		"a default agent of an inline document":  {configAnswer(document(mine), `{"type":"document","info":{"default_agent":"build"}}`), "other/aaa"},
		"a default agent that names no model":    {configAnswer(document(top), document(`{"default_agent":"mine"}`)), "fake/fake-model"},
	} {
		got, err := server.Named(row.answer)

		require.NoError(t, err, name)
		assert.Equal(t, row.want, got, name)
	}

	_, err := server.Named("not json")
	require.ErrorContains(t, err, "opencode api GET /api/config", "an answer that is not JSON names the call")
}

func TestServer_StartsServeOnThePortAndRunsTheStepAndTheModelsCallThroughIt(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	assert.Equal(t, "2.0.0", server.From())
	assert.Equal(t, "OPENCODE_PASSWORD", server.Password(), "serve and its clients read the password of the server from this variable")
	assert.Equal(t, []string{"serve", "--port", "4101", "--hostname", "127.0.0.1"}, server.Serve(4101))
	assert.Equal(t, []string{"--server", "http://127.0.0.1:4101"}, server.Attach("http://127.0.0.1:4101"))
	assert.Equal(t, []string{"api", "GET", "/api/model", "--server", "http://127.0.0.1:4101"}, server.Models("http://127.0.0.1:4101"))
	assert.Equal(t, []string{"api", "GET", "/api/config", "--server", "http://127.0.0.1:4101"}, server.Config("http://127.0.0.1:4101"))
	assert.Equal(t, [][]string{
		{"api", "GET", "/api/experimental/job", "--server", "http://127.0.0.1:4101"}, {"api", "GET", "/api/session/active", "--server", "http://127.0.0.1:4101"},
	}, server.Work("http://127.0.0.1:4101"), "a job that ends wakes its session, so the jobs come first")
}

// The answers of a server with no open work.
const (
	noJobs     = `{"data":[]}`
	noSessions = `{"data":{}}`
)

func TestServer_TheOpenWorkIsEachSessionThatWorksAndEachJobThatIsNotOver(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	for name, row := range map[string]struct {
		jobs, sessions string
		want           []string
	}{
		"nothing":                      {jobs: noJobs, sessions: noSessions},
		"nothing, with an end of line": {jobs: noJobs + "\n", sessions: noSessions + "\n"},
		"a session":                    {jobs: noJobs, sessions: `{"data":{"ses_1":{"type":"running"}}}`, want: []string{"ses_1"}},
		"two sessions":                 {jobs: noJobs, sessions: `{"data":{"ses_1":{"type":"running"},"ses_child":{"type":"running"}}}`, want: []string{"ses_1", "ses_child"}},
		"a session in a new state":     {jobs: noJobs, sessions: `{"data":{"ses_1":{"type":"a state that beehest does not know"}}}`, want: []string{"ses_1"}},
		"two jobs":                     {jobs: `{"data":[{"kind":"shell","id":"sh_1","status":"running"},{"kind":"subagent","id":"ses_2","status":"running"}]}`, sessions: noSessions, want: []string{"sh_1", "ses_2"}},
		"a job in a new state":         {jobs: `{"data":[{"id":"sh_1","status":"paused"}]}`, sessions: noSessions, want: []string{"sh_1"}},
		"a job with no state or id":    {jobs: `{"data":[{}]}`, sessions: noSessions, want: []string{""}},
		"jobs that are over":           {jobs: `{"data":[{"id":"a","status":"completed"},{"id":"b","status":"error"},{"id":"c","status":"cancelled"}]}`, sessions: noSessions}, //nolint:misspell // the state word of OpenCode
	} {
		got, err := server.Open([]string{row.jobs, row.sessions})

		require.NoError(t, err, name)
		assert.ElementsMatch(t, row.want, got, name)
	}
}

func TestServer_AnAnswerOfAnotherFormIsAnErrorThatNamesItsRoute(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server
	both := []string{`{"data":null}`, `{"error":"no"}`, `{}`, `null`, `<!doctype html>`, ""}

	for _, printed := range append([]string{noSessions, `{"data":[],"cursor":{"next":"abc"}}`}, both...) {
		_, err := server.Open([]string{printed, noSessions})
		require.ErrorContains(t, err, "/api/experimental/job", "%q", printed)
	}

	for _, printed := range append([]string{noJobs, `{"data":{},"cursor":{"next":"abc"}}`}, both...) {
		_, err := server.Open([]string{noJobs, printed})
		require.ErrorContains(t, err, "/api/session/active", "%q", printed)
	}
}

// Tests that run at the same time can take the port of a fake server before it listens. A server that ends without this line ends its run.
func TestServer_TheFakeServerNamesAPortInUseAsOpenCodeDoes(t *testing.T) {
	t.Parallel()

	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	defer taken.Close()

	_, port, err := net.SplitHostPort(taken.Addr().String())
	require.NoError(t, err)

	var stderr strings.Builder

	cmd := exec.CommandContext(t.Context(), os.Args[0], fakeServeArg, "--port", port, testProcessArg, strconv.Itoa(os.Getpid())) //nolint:gosec // the test starts itself as the fake server
	cmd.Stderr = &stderr

	require.Error(t, cmd.Run())
	assert.True(t, opencode.New().Profile().Server.PortTaken(stderr.String()), stderr.String())
}

func TestServer_ReadsTheURLFromTheListenLine(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	for line, want := range map[string]string{
		"server listening on http://127.0.0.1:46149":            "http://127.0.0.1:46149",
		"opencode server listening on http://127.0.0.1:46149\r": "http://127.0.0.1:46149",
	} {
		got, ok := server.Listening(line)
		require.True(t, ok, "the listen line of OpenCode 2.x and of 1.19.5: %q", line)
		assert.Equal(t, want, got, line)
	}
}

func TestServer_ALineThatNamesNoURLIsNotTheListenLine(t *testing.T) {
	t.Parallel()

	server := opencode.New().Profile().Server

	for _, line := range []string{"server listening on ", "server listening on  \r", "Warning: OPENCODE_SERVER_PASSWORD is not set; server is unsecured.", ""} {
		_, ok := server.Listening(line)
		assert.False(t, ok, "%q is not the listen line", line)
	}
}
