package agent

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"slices"
	"strings"
)

// ProviderQuery is how the runner learns the base URL of the provider of a model from a CLI that runs a step with no server.
type ProviderQuery struct {
	// Args are the arguments that make the CLI print its config. The call reaches no network.
	Args []string
	// BaseURL reads the base URL of model from what the call printed, or of the model that the config names when model is empty.
	// It is empty when the config names no base URL. An error says why beehest cannot tell the model, and what the user can do. It holds no text of the config.
	BaseURL func(printed, model string) (string, error)
}

// providerAsk asks the CLI of a confined run for the provider of its model before the run starts. words start the CLI, model is the model of the step, and
// temp and root are the temporary folder and the run folder, the only folders that the question may write.
type providerAsk struct {
	query      ProviderQuery
	words      []string
	model      string
	temp, root string
}

// starter returns the starter of the run under c with the loopback port of the provider opened, and no other port.
func (a providerAsk) starter(c confinement) starter {
	return func(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
		return a.start(ctx, c, cmd, stdout, stderr)
	}
}

// start fills the login folder, opens the port of a local provider and starts the command.
func (a providerAsk) start(ctx context.Context, c confinement, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
	if err := c.login.fill(); err != nil {
		return cmd, noStop, err
	}

	c.login = loginFill{}

	c, note, err := a.opened(ctx, c, cmd)
	if err != nil {
		return cmd, noStop, err
	}

	child, stop, err := c.start(ctx, cmd, stdout, stderr)
	if err != nil {
		return cmd, noStop, withNote(err, note)
	}

	return child, func() string { return joinNotes(note, stop()) }, nil
}

// opened returns c with the port of a provider on this machine open. A provider on another host changes nothing: its domain is in the plan when the step names it.
// A question that fails does not stop the run, because only a provider on this machine needs the answer: the note then says why the port is closed.
func (a providerAsk) opened(ctx context.Context, c confinement, cmd *exec.Cmd) (confinement, string, error) {
	base, err := a.baseURL(ctx, c, cmd)
	if err != nil {
		return c, fmt.Sprintf("beehest could not read the provider of the model from the CLI, so the sandbox opens no port of this machine to the step: %v.", err), nil
	}

	return withLocalProvider(c, base)
}

// baseURL runs the question under the closed plan of c, with no scope, and returns the base URL that the CLI names for the model. It ends after serverWait.
// The error leaves out what the CLI wrote on its stderr, because a CLI that refuses its config can print the text of the config, with the keys in it.
func (a providerAsk) baseURL(ctx context.Context, c confinement, cmd *exec.Cmd) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, serverWait)
	defer cancel()

	c.plan, c.scope = closedPlan(c.plan, a.temp, a.root), ""

	printed, _, err := runConfined(ctx, c, cmd.Dir, slices.Concat(a.words, a.query.Args), cmd.Env)
	if err != nil {
		return "", fmt.Errorf("%s: %w. Run the command by hand to see what it prints", strings.Join(a.query.Args, " "), err)
	}

	return a.query.BaseURL(printed, a.model)
}

// withLocalProvider adds the port of the base URL to the confinement when its host is a loopback address, and returns c for any other base URL. The note says
// that no port opens for a base URL that beehest cannot read, or whose host is in an unopenedForm. It holds no part of the base URL, and it is empty for any other host.
func withLocalProvider(c confinement, base string) (confinement, string, error) {
	if base == "" {
		return c, "", nil
	}

	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return c, "beehest cannot read the host and the port in the base URL of the provider of the model, so the sandbox opens no port of this machine to the step. If the provider is on this machine, write the whole address in the config of the CLI with no variable in it, such as http://127.0.0.1:8080/v1.", nil
	}

	if loopbackHost(u.Hostname()) {
		c, err = withProvider(c, base)

		return c, "", err
	}

	if unopenedForm(u.Hostname()) {
		return c, "The base URL of the provider of the model writes its host in a form for which the sandbox opens no port. If the provider is on this machine, write the host as 127.0.0.1 or localhost in the config of the CLI.", nil
	}

	return c, "", nil
}

// unopenedForm reports whether a host that is no loopbackHost has a form that can name this machine: localhost in capitals, with a dot at its end or below
// another name, the unspecified address, or digits and dots that are no full address. The last form can also name another machine, as 10.1 does.
func unopenedForm(host string) bool {
	name, ip := strings.ToLower(strings.TrimSuffix(host, ".")), net.ParseIP(host)
	if ip != nil {
		return ip.IsUnspecified()
	}

	return name == "localhost" || strings.HasSuffix(name, ".localhost") || strings.Trim(name, "0123456789.") == ""
}
