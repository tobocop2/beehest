package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
)

// exitSecondSignal is the exit code of beehest serve and beehest run when a second signal ends a slow shutdown: 128 plus SIGINT.
const exitSecondSignal = 130

// errServeBusy is the refusal of beehest serve when another engine holds the state folder.
var errServeBusy = errors.New("another beehest engine owns this state folder; see beehest status")

const serveLong = "Keep an engine up on the state folder, in the foreground.\n\n" +
	"beehest serve resumes the open runs of this build, applies the review poll and waits. " +
	"A beehest run on the same state folder gives its item to this engine and prints the result. The agents.max_concurrent limit applies to all of them. " +
	"The review poll is off while agents.review_poll_minutes is 0: under beehest serve, set 60.\n\n" +
	"While a run is active, beehest serve keeps an idle machine from sleeping, with caffeinate on macOS and systemd-inhibit on Linux. " +
	"A run that waits for a person is not active. A closed lid or a sleep that you ask for still puts the machine to sleep.\n\n" +
	"SIGINT, SIGHUP and SIGTERM stop the engine. The open runs stay open, and the next engine resumes them. A second SIGINT or SIGTERM during the stop exits at once with code 130. " +
	"A SIGINT or SIGHUP that was ignored when beehest started, as under nohup or with & in a script, stays ignored: send SIGTERM to stop the engine. " +
	"A second engine on the same state folder is refused. On Postgres, an engine that loses its database for a short time goes on when the database is back. It stops with code 1 after 75 seconds without an answer, or when another engine took the database. beehest serve starts no daemon and writes no pid file: run it from launchd or systemd, as docs/serve.md shows."

func (f flowCommands) serveCommand() *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "serve",
		Short: "Keep an engine up on the state folder",
		Long:  serveLong,
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return f.serve(cmd, flag) },
	}
	addConfigFlag(command, &flag)

	return command
}

// serve opens the engine, launches it and waits for a signal or for the loss of the database, then shuts the engine down.
// The command takes the signals itself: the first one stops the engine, and a second one ends a stop that takes too long.
func (f flowCommands) serve(cmd *cobra.Command, flag string) error {
	signals, hangups := f.stopSignals(), f.hangups()
	defer signal.Stop(signals)
	defer signal.Stop(hangups)

	engine, release, err := f.launchServing(cmd, flag)
	// A stop of the start is a stop as any other: the start has closed what it opened.
	if flow.OnlyStartStopped(err) {
		return nil
	}

	if err != nil {
		return err
	}

	defer release()

	f.sayServing(cmd.ErrOrStderr())

	f.awaitStop(cmd.ErrOrStderr(), engine, signals, hangups)

	return stopEngine(f.ctx, engine, signals)
}

// awaitStop waits for a signal or for the loss of the database, and keeps the machine awake while a run is active.
func (f flowCommands) awaitStop(stderr io.Writer, engine Runner, signals, hangups <-chan os.Signal) {
	defer f.keepAwake(stderr, engine)()

	select {
	case <-signals:
	case <-hangups:
	case <-engine.Lost():
	}
}

// sayServing says that the engine runs and how to stop it.
func (f flowCommands) sayServing(stderr io.Writer) {
	how := "SIGTERM or Ctrl-C"
	if f.interruptIgnored {
		how = "SIGTERM"
	}

	// A failed write to stderr has no recovery.
	_, _ = fmt.Fprintln(stderr, "beehest serve: the engine runs; stop it with "+how)
}

// stopSignals returns a channel that gets each signal that stops run or serve.
func (f flowCommands) stopSignals() chan os.Signal {
	signals := make(chan os.Signal, 2) //nolint:mnd // one for the stop and one for the second signal that ends it
	signal.Notify(signals, syscall.SIGTERM)

	if !f.interruptIgnored {
		signal.Notify(signals, os.Interrupt)
	}

	return signals
}

// stopContext is a context of the command that the first signal that stops serve ends.
func (f flowCommands) stopContext() (context.Context, context.CancelFunc) {
	stops := []os.Signal{syscall.SIGTERM}
	if !f.interruptIgnored {
		stops = append(stops, os.Interrupt)
	}

	if f.hangupStops {
		stops = append(stops, syscall.SIGHUP)
	}

	return signal.NotifyContext(f.ctx, stops...)
}

// hangups returns a channel that gets each hangup that stops serve. A hangup is no second signal: a terminal that closes can send it twice.
func (f flowCommands) hangups() chan os.Signal {
	hangups := make(chan os.Signal, 1)
	if f.hangupStops {
		signal.Notify(hangups, syscall.SIGHUP)
	}

	return hangups
}

// launchServing opens the engine in serve mode and launches it. A failed launch shuts the engine down.
// The release function closes the pool of the database, and the command calls it when it ends. A failed launch has released it already.
func (f flowCommands) launchServing(cmd *cobra.Command, flag string) (Runner, func(), error) { //nolint:ireturn // the engine factory returns the Runner interface
	// Taken before the start, so that a stop during the start also ends the usage reads below.
	stopped, done := f.stopContext()
	defer done()

	cfg, opts, release, err := f.ownedOptions(cmd.ErrOrStderr(), flag)
	if err != nil {
		return nil, nil, err
	}

	opts.Mode, opts.Progress = flow.ModeServe, cmd.ErrOrStderr()

	engine, err := f.startEngine(cmd.ErrOrStderr(), cfg, opts)
	if err != nil {
		release()

		return nil, nil, err
	}

	// The engine goes on with each open round.
	f.sayStartLimits(stopped, cmd.ErrOrStderr(), cfg, opts)

	return engine, release, nil
}

// startEngine opens the engine and launches it. A lock held by another engine gets the text for serve.
func (f flowCommands) startEngine(stderr io.Writer, cfg config.Config, opts flow.Options) (Runner, error) { //nolint:ireturn // the engine factory returns the Runner interface
	engine, err := f.factory.Engine(f.ctx, cfg, opts)
	if errors.Is(err, flow.ErrStateBusy) {
		return nil, errServeBusy
	}

	if err != nil {
		return nil, err
	}

	refreshStubs(stderr, f.modules, cfg.Dir)

	if err := f.launchToServe(engine); err != nil {
		return nil, err
	}

	return engine, nil
}

// launchToServe launches the engine, and stops it when the launch ends with an error. The first signal has stopped a stopped launch, so the next one ends that stop.
func (f flowCommands) launchToServe(engine Runner) error {
	err := engine.Launch()
	if flow.OnlyStartStopped(err) {
		return errors.Join(err, f.stopListening(engine))
	}

	if err != nil {
		return errors.Join(err, engine.Shutdown(f.ctx))
	}

	return nil
}

// stopEngine shuts the engine down once. A signal that arrives before the shutdown ends makes the command exit at once with code 130.
func stopEngine(ctx context.Context, engine Runner, signals <-chan os.Signal) error {
	done := make(chan error, 1)

	go func() { done <- engine.Shutdown(ctx) }()

	select {
	case err := <-done:
		return err
	case <-signals:
		return &ExitError{Code: exitSecondSignal}
	}
}
