package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"

	"github.com/tobocop2/beehest/internal/sandbox"
)

func TestProviderHost_ALoopbackProviderAddsItsPortAndNoDomain(t *testing.T) {
	t.Parallel()

	start := confinement{plan: sandbox.Plan{Domains: []string{"example.invalid"}, Network: true, Loopback: []int{4101}}}

	for base, want := range map[string]int{"http://127.0.0.1:18080/v1": 18080, "http://localhost/v1": 80, "https://[::1]/v1": 443} {
		c, err := withProvider(start, base)
		require.NoError(t, err, base)
		assert.Equal(t, []int{4101, want}, c.plan.Loopback, base)
		assert.Equal(t, []string{"example.invalid"}, c.plan.Domains, "%s: a loopback provider joins no domain list", base)
	}

	assert.Equal(t, []int{4101}, start.plan.Loopback, "the plan of the caller is not changed")
}

func TestProviderHost_ARemoteProviderJoinsTheDomainsOfTheProxy(t *testing.T) {
	t.Parallel()

	c, err := withProvider(confinement{plan: sandbox.Plan{Loopback: []int{4101}}}, "https://provider.test/v1")
	require.NoError(t, err)
	assert.True(t, c.plan.Network, "the proxy carries the provider host")
	assert.Equal(t, []string{"provider.test"}, c.plan.Domains)
	assert.Equal(t, []int{4101}, c.plan.Loopback)
}

func TestWithProvider_ABaseURLThatCannotBeReadStopsTheStepWithOneText(t *testing.T) {
	t.Parallel()

	for _, base := range []string{
		"", "made-up", "made-up:text", "http://127.0.0.1:${PORT}/v1", "http://localhost:${PORT}/v1", "http://127.0.0.1:x/v1", "127.0.0.1:4101/v1", "localhost:4101/v1",
		"http://${HOST}:4101/v1", "http://${NAME}.localhost:4101/v1", "${LOCAL_URL}/v1", "http://user:made-up@127.0.0.1:port/v1", "http://user:made/up@127.0.0.1:4101/v1",
	} {
		_, err := withProvider(confinement{}, base)
		require.EqualError(t, err, "beehest cannot read the host and the port in the base URL of the provider of the model, so the step does not start. "+
			"Write the whole address in the config of the CLI with no variable in it, such as http://127.0.0.1:8080/v1", base)
	}
}

func TestWithProvider_AHostInAnotherFormJoinsTheDomainsAndOpensNoPort(t *testing.T) {
	t.Parallel()

	for base, host := range map[string]string{
		"http://10.1:4101/v1": "10.1", "http://192.168.1:4101/v1": "192.168.1", "http://192.168.1.20.:4101/v1": "192.168.1.20.", "http://167772161:4101/v1": "167772161",
		"http://made-up.localhost:4101/v1": "made-up.localhost", "http://918273645546/made-up@127.0.0.1:4101/v1": "918273645546",
	} {
		c, err := withProvider(confinement{}, base)
		require.NoError(t, err, base)
		assert.Equal(t, []string{host}, c.plan.Domains, base)
		assert.Empty(t, c.plan.Loopback, base)
	}
}

func TestWithProvider_ABaseURLWithAPortOutsideTheRangeStopsTheStepWithANoteThatNamesIt(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"http://127.0.0.1:0/v1", "http://127.0.0.1:65536/v1", "http://localhost:103213/v1", "http://[::1]:99999999999999999999/v1"} {
		_, err := withProvider(confinement{plan: sandbox.Plan{Loopback: []int{4101}}}, base)
		require.ErrorContains(t, err, `"`+strings.TrimSuffix(base, "/v1")+`"`, "the note names the address of the provider")
		require.ErrorContains(t, err, "Correct the provider in the config of the CLI", base)
	}

	_, err := withProvider(confinement{}, "http://127.0.0.1:65535/v1")
	require.NoError(t, err, "the last TCP port is a port")
}

func TestWithProvider_AMessageNamesOnlyTheSchemeTheHostAndThePortOfTheProvider(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ base, want string }{
		"text in the user part":           {"http://user:made-up@127.0.0.1:0/v1", `at "http://127.0.0.1:0",`},
		"text in the query":               {"http://127.0.0.1:70000/v1?name=made-up", `at "http://127.0.0.1:70000",`},
		"text in the path":                {"http://localhost:0/made-up", `at "http://localhost:0",`},
		"a port and text in the fragment": {"http://[::1]:0/v1#made-up", `at "http://[::1]:0",`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := withProvider(confinement{}, tc.base)

			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "made-up")
		})
	}
}

func TestAwaitListen_AServerThatExitsFirstIsReportedAndAListenerIsReached(t *testing.T) {
	t.Parallel()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")
	require.NoError(t, awaitListen(t.Context(), make(chan struct{}), announcing(loopbackURL(addr.Port)), addr.Port))
	require.NoError(t, ln.Close())

	// Another program can take the closed port at once. No program listens on port 0, so the cases below never reach a listener.
	const unheard = 0

	done := make(chan struct{})
	close(done)
	require.ErrorIs(t, awaitLine(t.Context(), done, make(chan string), nil, unheard), errServerExited, "a server that exits before its line")
	require.ErrorIs(t, awaitConnect(t.Context(), done, nil, unheard), errServerExited, "a server that exits after its line, before a connect")

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.DeadlineExceeded)
	require.ErrorIs(t, awaitLine(ctx, make(chan struct{}), make(chan string), nil, unheard), context.DeadlineExceeded)
	require.ErrorIs(t, awaitConnect(ctx, make(chan struct{}), nil, unheard), context.DeadlineExceeded)
}

// announcing returns a channel that holds the URL that a server announced.
func announcing(address string) chan string {
	announced := make(chan string, 1)
	announced <- address

	return announced
}

func TestAwaitListen_AListenerOnThePortIsNotTheServerUntilTheServerAnnouncesIt(t *testing.T) {
	t.Parallel()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = ln.Close() })

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	done := make(chan struct{})
	close(done)
	require.ErrorIs(t, awaitListen(t.Context(), done, make(chan string), addr.Port), errServerExited, "a connect succeeds, but the server exited with no line")
}

func TestAwaitListen_AServerThatAnnouncesAnotherPortDidNotStart(t *testing.T) {
	t.Parallel()

	err := awaitListen(t.Context(), make(chan struct{}), announcing("http://127.0.0.1:4102"), 4101)
	require.ErrorContains(t, err, "http://127.0.0.1:4102", "the note names the URL of the line")
	require.ErrorContains(t, err, "not on its port 4101", "and the port of the server")
	require.NotErrorIs(t, err, errServerExited, "the server did not exit, so the run does not end with its exit code")
}

func TestAwaitListen_AServerThatNeitherListensNorExitsEndsAfterTheWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()

		require.ErrorIs(t, awaitListen(t.Context(), make(chan struct{}), make(chan string), 4101), errServerSilent, "no line")
		assert.Equal(t, serverWait, time.Since(start), "the wait for the line ends at serverWait")

		start = time.Now()

		// No server can listen on port 0, so each connect fails and the wait polls until serverWait.
		require.ErrorIs(t, awaitListen(t.Context(), make(chan struct{}), announcing(loopbackURL(0)), 0), errServerSilent, "a line and no connect")
		assert.Equal(t, serverWait, time.Since(start), "the line and the connect share one serverWait")
	})
}

func TestAnnouncer_PassesEveryByteAndSendsTheURLOfTheFirstListenLineOnce(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	announced := make(chan string, 1)
	a := tapLine(&out, func(line string) (string, bool) { return strings.CutPrefix(line, "at ") }, announced)
	printed := []string{"warn", "ing\nat http://127.0.0.1:", "4101\nat http://127.0.0.1:4102\n", "after"}

	for _, part := range printed {
		n, err := a.Write([]byte(part))
		require.NoError(t, err)
		assert.Equal(t, len(part), n)
	}

	assert.Equal(t, strings.Join(printed, ""), out.String(), "every byte reaches the output of the run, the listen line included")
	require.Len(t, announced, 1, "one URL is sent")
	assert.Equal(t, "http://127.0.0.1:4101", <-announced, "the URL of the first whole listen line, written in parts")
}

func TestFailed_TheNoteOfAScopeThatDidNotStopJoinsTheError(t *testing.T) {
	t.Parallel()

	done := make(chan struct{})
	close(done)

	server := started{cmd: &exec.Cmd{}, done: done, stop: func() string { return "the scope did not stop" }, kill: func() {}}

	_, err := server.failed(errServerSilent)

	require.ErrorIs(t, err, errServerSilent)
	assert.ErrorContains(t, err, "; the scope did not stop")
}

func TestFailed_AServerThatDidNotListenInTimeIsTheErrorAndAServerThatExitedIsTheProcessOfTheRun(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		cause   error
		wantCmd bool
		wantErr error
	}{
		{name: "silent", cause: errServerSilent, wantErr: errServerSilent},
		{name: "exited", cause: errServerExited, wantCmd: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stopped := false
			done := make(chan struct{})
			close(done)
			server := started{cmd: &exec.Cmd{}, done: done, stop: func() string { stopped = true; return "" }, kill: func() {}}

			ended, err := server.failed(tc.cause)

			assert.Equal(t, tc.wantCmd, !stopped, "the run stops a server that is its process, and failed stops any other")
			assert.Equal(t, tc.wantCmd, ended != nil && ended.cmd == server.cmd, "only a server that exited is the process of the run")
			if tc.wantErr == nil {
				require.NoError(t, err, "a server that exited ends the run with its exit code, not an error")
			} else {
				require.ErrorIs(t, err, tc.wantErr, "a server that did not listen in time is the error of the run")
				assert.Nil(t, ended, "a server that did not listen in time is not the process of the run")
			}
		})
	}
}

// errNoPort is the error of a listener that refusing does not open.
var errNoPort = errors.New("no loopback port is free")

// fromServer is a server from the version from. A call of a method that it does not have goes to the nil Server that it embeds, and panics.
type fromServer struct {
	Server
	from string
}

func (s fromServer) From() string { return s.from }

func (fromServer) Password() string { return "CLI_PASSWORD" }

func (fromServer) Attach(string) []string { return nil }

func (fromServer) Serve(int) []string { return []string{"serve"} }

func (fromServer) Listening(line string) (string, bool) { return listenedURL(line) }

func (fromServer) PortTaken(line string) bool { return line == "port in use" }

// listenedURL reads the URL that follows "listening on " in the line.
func listenedURL(line string) (string, bool) {
	_, address, found := strings.Cut(line, "listening on ")

	return address, found
}

func TestTapLine_ALinePastTheLimitIsNotTheListenLine(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	url := make(chan string, 1)
	writer := tapLine(&out, listenedURL, url)
	parts := []string{strings.Repeat("x", maxLineBytes+1), " listening on http://127.0.0.1:1\n", "listening on http://127.0.0.1:2\n", "listening on http://127.0.0.1:3\n"}

	for _, part := range parts {
		_, err := io.WriteString(writer, part)
		require.NoError(t, err)
	}

	require.Len(t, url, 1)
	assert.Equal(t, "http://127.0.0.1:2", <-url, "the announcer keeps no line past the limit, reads the next one and stops at it")
	assert.Equal(t, len(strings.Join(parts, "")), out.Len(), "every byte still reaches the output of the run")
}

func TestTapLine_KeepsNoLineAfterTheListenLine(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	writer := tapLine(&out, listenedURL, make(chan string, 1))

	for _, part := range []string{"listening on http://127.0.0.1:2\n", "a later line with no end"} {
		_, err := io.WriteString(writer, part)
		require.NoError(t, err)
	}

	tap, ok := writer.(*lineTap)
	require.True(t, ok)
	assert.Empty(t, tap.lines.pending, "no line is split or kept once the URL is read")
	assert.Contains(t, out.String(), "a later line with no end", "and every byte still reaches the output of the run")
}

// refusing is a listen config that opens the first opened listeners and refuses every later one with errNoPort.
func refusing(opened int) *net.ListenConfig {
	var calls atomic.Int32

	return &net.ListenConfig{Control: func(string, string, syscall.RawConn) error {
		if int(calls.Add(1)) > opened {
			return errNoPort
		}

		return nil
	}}
}

func TestCommandAndServer_ARunWhoseServerGetsNoPortDoesNotStart(t *testing.T) {
	t.Parallel()

	p := Profile{Binary: "cli", SupportedFrom: "2.0.0", SupportedBefore: "3.0.0", Server: fromServer{from: "2.0.0"}}
	version := func(context.Context, []string, []string) (string, error) { return "2.1.0", nil }
	words := []string{"/bin/cli"}

	_, s, problem := commandAndServer(t.Context(), Spec{}, p, Launch{}, t.TempDir(), words, version, refusing(1))
	require.Empty(t, problem, "control: a run whose port is picked starts")
	assert.Positive(t, s.port)

	_, _, problem = commandAndServer(t.Context(), Spec{}, p, Launch{}, t.TempDir(), words, version, refusing(0))
	assert.Contains(t, problem, "pick a loopback port for the server of the run")
	assert.Contains(t, problem, errNoPort.Error())
}

func TestProvided_AModelsAskThatGetsNoPortIsTheError(t *testing.T) {
	t.Parallel()

	s := serving{confined: true, model: "p/m", lc: refusing(0)}

	_, ended, err := s.provided(t.Context(), exec.CommandContext(t.Context(), "true"), io.Discard, io.Discard)
	require.ErrorIs(t, err, errNoPort)
	assert.Nil(t, ended, "no server started")
}

// answers returns a models ask that gives each of the answers in turn, the last one again after the end, and counts its calls.
func answers(calls *int, steps ...func() (string, error)) func() (string, error) {
	return func() (string, error) {
		step := steps[min(*calls, len(steps)-1)]
		*calls++

		return step()
	}
}

// notNamed is an answer of the models route that does not name the model yet.
func notNamed() (string, error) {
	return "", fmt.Errorf("the CLI names no provider host for the model p/m, %w", ErrModelNotNamed)
}

func TestAsk_AsksAgainUntilTheAnswerNamesTheModel(t *testing.T) {
	t.Parallel()

	calls := 0
	named := func() (string, error) { return "http://127.0.0.1:18080/v1", nil }

	base, err := untilNamed(t.Context(), answers(&calls, notNamed, notNamed, named))
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:18080/v1", base)
	assert.Equal(t, 3, calls, "an empty answer and a list without the model are asked again, and the first answer that names it ends the wait")
}

func TestAsk_AModelThatNoAnswerNamesEndsWithTheNoteAfterTheWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		calls, start := 0, time.Now()

		_, err := untilNamed(t.Context(), answers(&calls, notNamed))
		require.ErrorIs(t, err, ErrModelNotNamed)
		require.ErrorContains(t, err, "names no provider host for the model p/m", "the note of the last answer ends the wait")
		assert.Equal(t, serverWait, time.Since(start), "the wait ends at serverWait after the first ask")
		assert.GreaterOrEqual(t, calls, int(serverWait/serverPoll), "one ask at the start and one each serverPoll")
	})
}

func TestAsk_AnAskThatFailsIsNotAskedAgain(t *testing.T) {
	t.Parallel()

	failed := errors.New("ask the server of the CLI for the models: exit status 1")
	calls := 0

	_, err := untilNamed(t.Context(), answers(&calls, func() (string, error) { return "", failed }))
	require.ErrorIs(t, err, failed)
	assert.Equal(t, 1, calls, "a call that fails, or an answer that does not decode, ends at once")
}

func TestAsk_TheEndOfTheContextEndsTheWait(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	calls := 0
	cancelFirst := func() (string, error) {
		cancel(context.DeadlineExceeded)

		return notNamed()
	}

	_, err := untilNamed(ctx, answers(&calls, cancelFirst))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, calls)
}

func TestConfinePlan_ThePlanOfAStepOpensNoLoopbackPortBeforeTheRunnerPicksOne(t *testing.T) {
	t.Parallel()

	spec := Spec{Sandbox: &SandboxPlan{Work: "/w", Network: []string{"d.example"}}}
	plan := closedPlan(confinePlan(spec, "/bin/cli", "/r"), "/r")

	assert.Empty(t, plan.Loopback, "the plan of a question, made from the plan of the step, opens no loopback port")
	assert.Zero(t, plan.Listen, "and lets the command listen on none")
	assert.False(t, plan.Network)

	kept := closedPlan(sandbox.Plan{Loopback: []int{4101}}, "/r")
	assert.Equal(t, []int{4101}, kept.Loopback, "the closed plan keeps a loopback port that the runner added, which the models ask needs")
}

func TestListenFree_AServerWhosePortIsInUseAndThatGetsNoNewPortIsTheError(t *testing.T) {
	t.Parallel()

	script := filepath.Join(t.TempDir(), "cli")
	require.NoError(t, exectest.Write(script, "#!/bin/sh\necho 'port in use' >&2\nexit 1\n"))

	s := serving{server: fromServer{from: "2.0.0"}, words: []string{script}, lc: refusing(0)}

	_, _, ended, err := s.listenFree(t.Context(), confinement{}, exec.CommandContext(t.Context(), script), 4101, io.Discard, io.Discard) //nolint:gosec // G204: a test runs the script that it wrote
	require.ErrorIs(t, err, errNoPort)
	assert.Nil(t, ended)
}
