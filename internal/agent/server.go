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

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// ServerModels reads from a server which model a step runs, and the base URL of its provider.
type ServerModels interface {
	// Models returns the arguments that ask the server at url for its models.
	Models(url string) []string
	// BaseURL reads the base URL of model from what the Models call printed. For an answer that does not name the model with a base URL, its error wraps ErrModelNotNamed.
	BaseURL(printed, model string) (string, error)
	// Config returns the arguments that ask the server at url for its config.
	Config(url string) []string
	// Named reads the model of the config, as provider/model, from what the Config call printed: the model of a step that names none. It is "" when the config names none.
	Named(printed string) (string, error)
}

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
	ServerModels
	// Work returns the arguments of each call that asks the server at url for its open work, in the order in which the calls run.
	Work(url string) [][]string
	// Open reads the id of each session that works and of each job in the background that is not over from what the Work calls printed. The id of a shell
	// command is the ID of its Behind. An answer that it cannot read is an error.
	Open(printed []string) ([]string, error)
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
// lc opens the listeners that pick the free ports. onStart gets the pid and the scope of each server as soon as it runs, and onReplaced the pid of each
// server that the run stopped because its port was in use. onServed gets the ask for the open work of the server, before the command starts.
type serving struct {
	server     Server
	words      []string
	port       int
	lc         *net.ListenConfig
	model      string
	confined   bool
	c          confinement
	temp, root string
	onStart    func(pid int, scope string)
	onReplaced func(pid int)
	onServed   func(open func(context.Context) ([]string, error))
}

// started is a process of a run that a goroutine waits for: done closes when it ended, stop is the stop of its starter, and kill kills what is left of it.
type started struct {
	cmd  *exec.Cmd
	done chan struct{}
	stop func() string
	kill func()
}

// waited returns the process that cmd started, with a goroutine that waits for it.
func waited(ctx context.Context, cmd *exec.Cmd, stop func() string) started {
	s := started{cmd: cmd, done: make(chan struct{}), stop: stop, kill: func() { killLeftovers(ctx, cmd) }}

	go func() { _ = cmd.Wait(); close(s.done) }() //nolint:errcheck // the exit code is read from the process state

	return s
}

// end kills what is left of the process, waits for it, stops what its start made and returns the note of that stop.
func (s started) end() string {
	s.kill()
	<-s.done

	return s.stop()
}

// start starts the server and then the command. A server that fails before it listens is returned as the process of the run, so the run ends with its exit code
// and its output. A provider host that cannot be learned, or a server that exits with code 0 or does not listen in time, means the command does not start.
func (s serving) start(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
	c, server, port, ended, err := s.served(ctx, cmd, stdout, stderr)
	if err != nil {
		return cmd, noStop, err
	}

	if ended != nil {
		return ended.cmd, ended.stop, nil
	}

	s.retarget(cmd, port)
	s.onServed(func(ctx context.Context) ([]string, error) { return s.open(ctx, c, cmd, port) })

	child, stop, err := s.startCommand(ctx, c, cmd, stdout, stderr)
	if err != nil {
		return cmd, noStop, withNote(err, server.end())
	}

	return child, func() string { return joinNotes(stop(), server.end()) }, nil
}

// withNote adds the note to the text of the error. An empty note adds nothing.
func withNote(err error, note string) error {
	if note == "" {
		return err
	}

	return fmt.Errorf("%w; %s", err, note)
}

// served learns the provider host of the model, then starts the server of the run and waits until it listens. It returns the confinement of the command with
// the port of that server and with no login left to fill, the server that runs and its port, or the server that exited before it listened.
func (s serving) served(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (confinement, started, int, *started, error) {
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

// startCommand starts the command of the run under c when the run is confined, else as it is.
func (s serving) startCommand(ctx context.Context, c confinement, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
	if s.confined {
		return c.start(ctx, cmd, stdout, stderr)
	}

	return startPlain(c.scope)(ctx, cmd, stdout, stderr)
}

// listenFree starts the server on port as listen does, and on a new port while the port is in use, on serverTries ports in all. A server that lost its port
// is ended and reported to onReplaced before the next start. It returns what listen returns for the last one, with its port, and the notes of the stops.
func (s serving) listenFree(ctx context.Context, c confinement, cmd *exec.Cmd, port int, stdout, stderr io.Writer) (started, int, *started, error) {
	notes := ""

	for try := 1; ; try++ {
		server, ended, taken, err := s.listen(ctx, c, cmd, port, stdout, stderr)
		if !taken || try == serverTries {
			server, ended, err = carry(notes, server, ended, err)

			return server, port, ended, err
		}

		notes = joinNotes(notes, s.replace(ended))

		if port, err = freePort(ctx, s.lc); err != nil {
			return started{}, 0, nil, withNote(err, notes)
		}
	}
}

// replace ends a server whose port was in use and returns the note of its stop. It reports the server to onReplaced when the stop worked, so the record of
// a server that may still run stays. A server that the enforcer did not start is nil.
func (s serving) replace(server *started) string {
	if server == nil {
		return ""
	}

	note := server.end()

	if note == "" && s.onReplaced != nil {
		s.onReplaced(server.cmd.Process.Pid)
	}

	return note
}

// carry adds the notes of the replaced servers to what the last start returned: to the stop of its server, or to the text of its error.
func carry(notes string, server started, ended *started, err error) (started, *started, error) {
	if ended != nil {
		last := ended.after(notes)
		ended = &last
	}

	if err != nil {
		err = withNote(err, notes)
	}

	return server.after(notes), ended, err
}

// after returns s with a stop that gives note before its own.
func (s started) after(note string) started {
	stop := s.stop
	s.stop = func() string { return joinNotes(note, stop()) }

	return s
}

// serve starts the server on port, the one port that its plan lets it bind, and reports it to onStart. The server runs the tools of the step, so it gets a
// scope when the step has one. The scope is a new one, because systemd refuses a second scope with the same name.
func (s serving) serve(ctx context.Context, c confinement, cmd *exec.Cmd, port int, stdout, stderr io.Writer) (started, error) {
	c.plan.Listen = port

	if c.scope != "" {
		c.scope = proc.NewUnit()
	}

	child, stop, err := s.startCommand(ctx, c, sibling(ctx, slices.Concat(s.words, s.server.Serve(port)), cmd), stdout, stderr)
	if err != nil {
		return started{}, err
	}

	report(s.onStart, child, c.scope)

	return waited(ctx, child, stop), nil
}

// listen starts the server on port and waits until it listens. It returns the server that runs, or the server that exited before it listened, or an error. It
// reports whether the server did not run because its port was in use: the enforcer says so, or the server does before it exits.
func (s serving) listen(ctx context.Context, c confinement, cmd *exec.Cmd, port int, stdout, stderr io.Writer) (started, *started, bool, error) {
	announced := make(chan string, 1)
	errs, refused := s.tapPortTaken(stderr)

	server, err := s.serve(ctx, c, cmd, port, tapLine(stdout, s.server.Listening, announced), errs)
	if err != nil {
		return started{}, nil, errors.Is(err, sandbox.ErrPortTaken), err
	}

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

// failed returns a server that exited with a failure before it listened with no error: the run ends with its exit code, and stops what is left of it. For any
// other failure it ends the server and returns the error.
func (s started) failed(err error) (*started, error) {
	if errors.Is(err, errServerExited) {
		if s.cmd.ProcessState.ExitCode() != 0 {
			return &s, nil
		}

		err = errServerExitedClean
	}

	return nil, withNote(err, s.end())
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
// of the proxy. A run that is not confined, or that names no model where the config names none, keeps its confinement. It also returns a server that exited before it listened.
func (s serving) provided(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (confinement, *started, error) {
	if !s.confined {
		return s.c, nil, nil
	}

	base, ended, err := s.baseURL(ctx, cmd, stdout, stderr)
	if err != nil || ended != nil || base == "" {
		return s.c, ended, err
	}

	c, err := withProvider(s.c, base)

	return c, nil, err
}

// baseURL starts the server on a port of its own, asks it for the base URL of the model under the closed plan with that port, and stops it. A server whose
// scope does not stop is an error, because it would run beside the step.
func (s serving) baseURL(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (string, *started, error) {
	port, err := freePort(ctx, s.lc)
	if err != nil {
		return "", nil, err
	}

	server, port, ended, err := s.listenFree(ctx, s.c, cmd, port, stdout, stderr)
	if err != nil || ended != nil {
		return "", ended, err
	}

	c := s.c
	c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)

	base, err := s.ask(ctx, c, cmd, port)
	if note := server.end(); note != "" {
		err = errors.Join(err, errors.New(note))
	}

	return base, nil, err
}

// open asks the server on port for the ids of its open work.
func (s serving) open(ctx context.Context, c confinement, cmd *exec.Cmd, port int) ([]string, error) {
	var answers []string

	for _, args := range s.server.Work(loopbackURL(port)) {
		printed, err := s.printed(ctx, c, cmd, args)
		if err != nil {
			return nil, fmt.Errorf("ask the server of the CLI for its open work: %w", err)
		}

		answers = append(answers, printed)
	}

	return s.server.Open(answers)
}

// printed runs the CLI with args beside the step and returns what it printed. A confined run starts it under the closed plan of c, with no login to fill and no scope.
func (s serving) printed(ctx context.Context, c confinement, cmd *exec.Cmd, args []string) (string, error) {
	c.plan, c.login, c.scope = closedPlan(c.plan, s.temp, s.root), loginFill{}, ""

	start := startPlain("")
	if s.confined {
		start = c.start
	}

	printed, _, err := runStarted(ctx, start, cmd.Dir, slices.Concat(s.words, args), cmd.Env)

	return printed, err
}

// ask asks the server on port for its models (see printed) and returns the base URL of the model of the run.
// It asks again while the answer does not name the model (see untilNamed). It returns "" for a run with no model (see named).
func (s serving) ask(ctx context.Context, c confinement, cmd *exec.Cmd, port int) (string, error) {
	name, err := s.named(ctx, c, cmd, port)
	if err != nil || name == "" {
		return "", err
	}

	return untilNamed(ctx, func() (string, error) {
		// The note names the failure alone. The text of the CLI is for a run by hand.
		printed, err := s.printed(ctx, c, cmd, s.server.Models(loopbackURL(port)))
		if err != nil {
			return "", fmt.Errorf("ask the server of the CLI for the models: %w", err)
		}

		return s.server.BaseURL(printed, name)
	})
}

// named returns the model of the run: the one that the step names, else the one that the server on port reads from the config of the CLI.
func (s serving) named(ctx context.Context, c confinement, cmd *exec.Cmd, port int) (string, error) {
	if s.model != "" {
		return s.model, nil
	}

	printed, err := s.printed(ctx, c, cmd, s.server.Config(loopbackURL(port)))
	if err != nil {
		return "", fmt.Errorf("ask the server of the CLI for its config: %w", err)
	}

	return s.server.Named(printed)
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
// as a domain of the proxy. A loopback port that the plan refuses is an error that names the address of the base URL.
func withProvider(c confinement, base string) (confinement, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return c, errors.New("beehest cannot read the host and the port in the base URL of the provider of the model, so the step does not start. Write the whole address in the config of the CLI with no variable in it, such as http://127.0.0.1:8080/v1")
	}

	if !model.LoopbackHost(u.Hostname()) {
		c.plan.Network, c.plan.Domains = true, append(slices.Clone(c.plan.Domains), u.Hostname())

		return c, nil
	}

	port, err := portOf(u)
	c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)

	if refused := errors.Join(err, c.plan.Check()); refused != nil {
		return c, fmt.Errorf("the CLI names the provider of the model at %q, and the step cannot get its port (%w), so the step does not start. Correct the provider in the config of the CLI", addressOf(u), refused)
	}

	return c, nil
}

// addressOf returns the scheme, the host and the port of a base URL, the only parts of it that a message names.
func addressOf(u *url.URL) string {
	return u.Scheme + "://" + u.Host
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
