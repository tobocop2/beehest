package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Server is the server of its own that a CLI runs each step through. A nil Server in a Profile means the CLI has none.
type Server interface {
	// From is the version of the CLI from which each step runs through the server.
	From() string
	// Password names the variable that gives the server and its clients the password of the run.
	Password() string
	// Serve returns the arguments that start the server on the loopback port.
	Serve(port int) []string
	// Attach returns the arguments that run the step through the server at url.
	Attach(url string) []string
	// Models returns the arguments that ask the server at url for its models.
	Models(url string) []string
	// BaseURL reads the base URL of model from what the Models call printed. For an answer that does not name the model with a base URL, its error wraps ErrModelNotNamed.
	BaseURL(printed, model string) (string, error)
	// Listening reads the URL from the line that the server prints on its stdout once it listens, and reports false for any other line.
	Listening(line string) (string, bool)
	// PortTaken reports whether the line is the error that the server prints on its stderr when it cannot listen because its port is in use.
	PortTaken(line string) bool
}

// serverWait bounds the time that a server of a run takes to listen on its port.
const serverWait = time.Minute

// serverTries is the number of ports that a server of a run gets, while each one is in use when the server wants it.
const serverTries = 3

// serverPoll is the pause between two connects to a server that does not listen yet.
const serverPoll = 50 * time.Millisecond

// errServerSilent is the error of a server that neither listened on its port nor exited within serverWait.
var errServerSilent = errors.New("the server of the CLI did not listen on its port in time")

// ErrModelNotNamed ends the error of Server.BaseURL for an answer that does not name the model with a base URL: the runner asks again until serverWait.
var ErrModelNotNamed = errors.New("so the step does not start. Add the host of its provider to sandbox(network = [...]) of the step")

// servedBy reports whether the run goes through the server of the profile: the profile has one, and the version that the CLI printed reaches it.
func servedBy(p Profile, printed string) bool {
	if p.Server == nil {
		return false
	}

	reaches, _ := VersionReaches(printed, p.Server.From())

	return reaches
}

// freePort returns a TCP port on the loopback address that no listener holds now, from a listener that lc opens.
func freePort(ctx context.Context, lc *net.ListenConfig) (int, error) {
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("pick a loopback port for the server of the run: %w", err)
	}

	addr, _ := ln.Addr().(*net.TCPAddr) //nolint:errcheck // a TCP listener has a TCP address

	return addr.Port, ln.Close()
}

// withPassword returns env with the password variable of the server set to a new random password for the run, and env itself for a run with no server.
func withPassword(env []string, s serving) []string {
	if s.port == 0 {
		return env
	}

	return append(slices.Clone(env), s.server.Password()+"="+rand.Text())
}

// loopbackURL is the URL of a server on the loopback port.
func loopbackURL(port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

// serving starts the server of a run before the command of the run, and stops it after. words start the CLI, port is the port that the arguments of the
// command name for the server, and model is the model of the step. A confined run learns the provider host of the model from the server first (provided).
// lc opens the listeners that pick the free ports.
type serving struct {
	server     Server
	words      []string
	port       int
	lc         *net.ListenConfig
	model      string
	confined   bool
	c          confinement
	temp, root string
}

// started is a process of a run that a goroutine waits for: done closes when it ended, and stop stops what its start made.
type started struct {
	cmd  *exec.Cmd
	done chan struct{}
	stop func()
}

// end kills what is left of the process, waits for it and stops what its start made.
func (s started) end() {
	killLeftovers(s.cmd)
	<-s.done
	s.stop()
}

// start starts the server and then the command. A server that fails before it listens is returned as the process of the run, so the run ends with its exit code
// and its output. A provider host that cannot be learned, or a server that exits with code 0 or does not listen in time, means the command does not start.
func (s serving) start(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
	c, server, port, ended, err := s.served(ctx, cmd, stdout, stderr)
	if err != nil || ended != nil {
		return cmdOr(ended, cmd), func() {}, err
	}

	s.retarget(cmd, port)

	child, stop, err := s.startCommand(ctx, c, cmd, stdout, stderr)
	if err != nil {
		server.end()

		return cmd, func() {}, err
	}

	return child, func() { stop(); server.end() }, nil
}

// served learns the provider host of the model, then starts the server of the run and waits until it listens. It returns the confinement of the command with
// the port of that server and with no login left to fill, the server that runs and its port, or the server that exited before it listened.
func (s serving) served(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (confinement, started, int, *exec.Cmd, error) {
	c, ended, err := s.provided(ctx, cmd, stdout, stderr)
	if err != nil || ended != nil {
		return c, started{}, 0, ended, err
	}

	server, port, ended, err := s.listenFree(ctx, c, cmd, s.port, stdout, stderr)
	c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)
	c.login = loginFill{}

	return c, server, port, ended, err
}

// retarget changes the arguments of cmd that attach it to the server on the port of the run, so they attach it to the server on port.
func (s serving) retarget(cmd *exec.Cmd, port int) {
	old, now := s.server.Attach(loopbackURL(s.port)), s.server.Attach(loopbackURL(port))

	for i, arg := range cmd.Args {
		if at := slices.Index(old, arg); at >= 0 {
			cmd.Args[i] = now[at]
		}
	}
}

// cmdOr returns ended when it is set, else cmd.
func cmdOr(ended, cmd *exec.Cmd) *exec.Cmd {
	if ended != nil {
		return ended
	}

	return cmd
}

// startCommand starts the command of the run under c when the run is confined, else as it is.
func (s serving) startCommand(ctx context.Context, c confinement, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
	if s.confined {
		return c.start(ctx, cmd, stdout, stderr)
	}

	return startPlain(c.scope)(ctx, cmd, stdout, stderr)
}

// listenFree starts the server on port as listen does, and on a new port while the port is in use, on serverTries ports in all. It returns what listen
// returns for the last one, with its port.
func (s serving) listenFree(ctx context.Context, c confinement, cmd *exec.Cmd, port int, stdout, stderr io.Writer) (started, int, *exec.Cmd, error) {
	for try := 1; ; try++ {
		server, ended, taken, err := s.listen(ctx, c, cmd, port, stdout, stderr)
		if !taken || try == serverTries {
			return server, port, ended, err
		}

		if port, err = freePort(ctx, s.lc); err != nil {
			return started{}, 0, nil, err
		}
	}
}

// listen starts the server on port, the one port that its plan lets it bind, and waits until it listens. It returns the server that runs, or the server that
// exited before it listened, or an error. It reports whether the server did not run because its port was in use: the enforcer says so, or the server does
// before it exits.
func (s serving) listen(ctx context.Context, c confinement, cmd *exec.Cmd, port int, stdout, stderr io.Writer) (started, *exec.Cmd, bool, error) {
	serverCmd := sibling(ctx, slices.Concat(s.words, s.server.Serve(port)), cmd)
	c.scope, c.plan.Listen = "", port
	announced := make(chan string, 1)
	errs, refused := s.tapPortTaken(stderr)

	child, stop, err := s.startCommand(ctx, c, serverCmd, tapLine(stdout, s.server.Listening, announced), errs)
	if err != nil {
		return started{}, nil, errors.Is(err, sandbox.ErrPortTaken), err
	}

	server := started{cmd: child, done: make(chan struct{}), stop: stop}

	go func() { _ = child.Wait(); close(server.done) }() //nolint:errcheck // the exit code is read from the process state

	if err := awaitListen(ctx, server.done, announced, port); err != nil {
		ended, err := server.failed(err)

		// failed waited for the server, so every line of its output is read.
		return started{}, ended, ended != nil && len(refused) > 0, err
	}

	return server, nil, false, nil
}

// tapPortTaken returns a writer in front of out for the stderr of a server, and the channel that gets the line of a port in use.
func (s serving) tapPortTaken(out io.Writer) (io.Writer, <-chan string) {
	found := make(chan string, 1)

	return tapLine(out, func(line string) (string, bool) { return line, s.server.PortTaken(line) }, found), found
}

// failed ends a server that did not listen. A server that exited with a failure is returned with no error, so the run ends with its exit code; any other
// failure is the error.
func (s started) failed(err error) (*exec.Cmd, error) {
	s.end()

	if errors.Is(err, errServerExited) {
		if s.cmd.ProcessState.ExitCode() == 0 {
			return nil, errServerExitedClean
		}

		return s.cmd, nil
	}

	return nil, err
}

// errServerExited is the error of a server that exited before it listened.
var errServerExited = errors.New("the server of the CLI exited before it listened")

// errServerExitedClean is the error of a server that exited with code 0 before it listened. That code would read as a step that ran and succeeded.
var errServerExitedClean = errors.New("the server of the CLI stopped with exit code 0 before it listened, so the step did not start. " +
	"The output of the step holds what the server printed")

// tapLine returns a writer that passes every byte of an output of a server to out, and each line to an announcer until the line that read takes. It sends
// what read returns for that line on found. A line past maxLineBytes does not reach the announcer.
func tapLine(out io.Writer, read func(line string) (string, bool), found chan<- string) io.Writer {
	first := &announcer{read: read, to: found}

	return &lineTap{out: out, found: first, lines: &redactWriter{out: first, redactor: newRedactor(), limit: maxLineBytes}}
}

// lineTap splits the output into lines only while its announcer waits for its line.
type lineTap struct {
	out   io.Writer
	found *announcer
	lines *redactWriter
}

// Write passes data to out first, so the listen line is in the output before the step starts.
func (t *lineTap) Write(data []byte) (int, error) {
	n, err := t.out.Write(data)
	if err != nil || t.found.to == nil {
		return n, err
	}

	return t.lines.Write(data)
}

// announcer takes one line in each write, and sends on to what read returns for the first line that it takes.
type announcer struct {
	read func(line string) (string, bool)
	to   chan<- string
}

func (a *announcer) Write(line []byte) (int, error) {
	if a.to == nil {
		return len(line), nil
	}

	if value, ok := a.read(strings.TrimSuffix(string(line), "\n")); ok {
		a.to <- value
		a.to = nil
	}

	return len(line), nil
}

// awaitListen waits until the server announces on its stdout that it listens on the port, and then until a connect to the port succeeds. A server that
// announces another URL is an error that names it. It returns errServerExited when done closes first, errServerSilent after serverWait, and the cause of
// ctx when ctx ends.
func awaitListen(ctx context.Context, done <-chan struct{}, announced <-chan string, port int) error {
	limit := time.NewTimer(serverWait)
	defer limit.Stop()

	if err := awaitLine(ctx, done, announced, limit.C, port); err != nil {
		return err
	}

	return awaitConnect(ctx, done, limit.C, port)
}

// awaitLine waits for the URL that the server announces, and returns an error when it is not the URL of the port.
func awaitLine(ctx context.Context, done <-chan struct{}, announced <-chan string, limit <-chan time.Time, port int) error {
	select {
	case address := <-announced:
		if address != loopbackURL(port) {
			return fmt.Errorf("the server of the CLI says that it listens on %s, not on its port %d, so the step does not start", address, port)
		}

		return nil
	case <-done:
		return errServerExited
	case <-limit:
		return errServerSilent
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// awaitConnect waits until a connect to the port succeeds.
func awaitConnect(ctx context.Context, done <-chan struct{}, limit <-chan time.Time, port int) error {
	tick := time.NewTicker(serverPoll)
	defer tick.Stop()

	for !listens(ctx, port) {
		select {
		case <-done:
			return errServerExited
		case <-limit:
			return errServerSilent
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-tick.C:
		}
	}

	return nil
}

// listens reports whether a connect to the loopback port succeeds. The connection closes at once.
func listens(ctx context.Context, port int) bool {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}

	_ = conn.Close()

	return true
}

// sibling returns a command of argv with the folder and the environment of cmd.
func sibling(ctx context.Context, argv []string, cmd *exec.Cmd) *exec.Cmd {
	out := proc.GroupCommand(ctx, argv[0], argv[1:], cmd.Dir)
	out.Env = cmd.Env

	return out
}

// provided returns the confinement of the run with the provider host of the model added: a loopback host as a loopback port, any other host as a domain
// of the proxy. A run that is not confined, or that names no model, keeps its confinement. It also returns a server that exited before it listened.
func (s serving) provided(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (confinement, *exec.Cmd, error) {
	if !s.confined || s.model == "" {
		return s.c, nil, nil
	}

	base, ended, err := s.baseURL(ctx, cmd, stdout, stderr)
	if err != nil || ended != nil {
		return s.c, ended, err
	}

	c, err := withProvider(s.c, base)

	return c, nil, err
}

// baseURL starts the server on a port of its own, asks it for the base URL of the model under the closed plan with that port, and stops it.
func (s serving) baseURL(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (string, *exec.Cmd, error) {
	port, err := freePort(ctx, s.lc)
	if err != nil {
		return "", nil, err
	}

	server, port, ended, err := s.listenFree(ctx, s.c, cmd, port, stdout, stderr)
	if err != nil || ended != nil {
		return "", ended, err
	}
	defer server.end()

	c := s.c
	c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)

	base, err := s.ask(ctx, c, cmd, port)

	return base, nil, err
}

// ask asks the server on port for its models under the closed plan of c, with no login to fill and no scope, and returns the base URL of the model of the run.
// It asks again while the answer does not name the model (see untilNamed).
func (s serving) ask(ctx context.Context, c confinement, cmd *exec.Cmd, port int) (string, error) {
	c.plan, c.login, c.scope = closedPlan(c.plan, s.temp, s.root), loginFill{}, ""
	argv := slices.Concat(s.words, s.server.Models(loopbackURL(port)))

	return untilNamed(ctx, func() (string, error) {
		printed, errs, err := runConfined(ctx, c, cmd.Dir, argv, cmd.Env)
		if err != nil {
			return "", fmt.Errorf("ask the server of the CLI for the models: %w: %s", err, strings.TrimSpace(errs))
		}

		return s.server.BaseURL(printed, s.model)
	})
}

// untilNamed calls once every serverPoll while its error is ErrModelNotNamed, and returns its first other answer. After serverWait from the first call it
// returns the last error, and when ctx ends, the cause of ctx.
func untilNamed(ctx context.Context, once func() (string, error)) (string, error) {
	limit := time.NewTimer(serverWait)
	defer limit.Stop()

	tick := time.NewTicker(serverPoll)
	defer tick.Stop()

	for {
		base, err := once()
		if !errors.Is(err, ErrModelNotNamed) {
			return base, err
		}

		select {
		case <-limit.C:
			return "", err
		case <-ctx.Done():
			return "", context.Cause(ctx)
		case <-tick.C:
		}
	}
}

// withProvider adds the host of the base URL to the confinement: its port when the host is a loopback address, which the CLI calls directly, else the host
// as a domain of the proxy. A loopback port that the plan refuses is an error that names the base URL.
func withProvider(c confinement, base string) (confinement, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return c, fmt.Errorf("the CLI names the provider of the model with the base URL %q, which has no host. Add the host of the provider to sandbox(network = [...]) of the step", base)
	}

	if !loopbackHost(u.Hostname()) {
		c.plan.Network, c.plan.Domains = true, append(slices.Clone(c.plan.Domains), u.Hostname())

		return c, nil
	}

	port, err := portOf(u)
	c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)

	if refused := errors.Join(err, c.plan.Check()); refused != nil {
		return c, fmt.Errorf("the CLI names the provider of the model with the base URL %q, and the step cannot get its port (%w), so the step does not start. Correct the provider in the config of the CLI", base, refused)
	}

	return c, nil
}

// loopbackHost reports whether the host is localhost or a loopback address.
func loopbackHost(host string) bool {
	ip := net.ParseIP(host)

	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// portOf returns the port of the URL, or the port of its scheme when it names none.
func portOf(u *url.URL) (int, error) {
	if u.Port() == "" && u.Scheme == "https" {
		return httpsPort, nil
	}

	if u.Port() == "" {
		return httpPort, nil
	}

	return strconv.Atoi(u.Port())
}

// The ports of a URL that names none.
const (
	httpPort  = 80
	httpsPort = 443
)
