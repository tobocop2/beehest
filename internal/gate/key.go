package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// Key names the gate that a request would run: the project (name, repository and the whole host definition), the tree it judges, the command, the test report,
// the build host, the pin file, the base commit that the engine read and, for a local gate, the version that each pinned tool reports on this machine.
// Two requests with the same ID run the same gate on the same tree, so a pass of one is a pass of the other.
// Head and Tree are the commit of the tree and its tree id. An empty ID means that no earlier pass may stand in for this gate.
type Key struct {
	ID   string
	Head string
	Tree string
}

// Key reads the key of the gate that Run would start for the request. It starts nothing.
// A tree with uncommitted changes, a pin file that cannot be read at the base commit, or a local tool that is not at its pin, gives an empty ID: Run then reports the problem.
func (g Gate) Key(ctx context.Context, request Request) (Key, error) {
	state, err := g.read(ctx, request.Dir)
	if err != nil {
		return Key{}, err
	}

	return Key{ID: g.keyID(ctx, request, state), Head: state.Head, Tree: state.Tree}, nil
}

// keyID is the ID of the key of the gate of the request on the tree, or empty when the gate has none.
func (g Gate) keyID(ctx context.Context, request Request, tree State) string {
	if !tree.Clean {
		return ""
	}

	pinned, ok := g.pinned(ctx, request)
	if !ok {
		return ""
	}

	return gateDigest(request, tree.Tree, pinned)
}

// gateDigest is the digest of the gate of the request: its project, its host, its commands and its base commit, with the tree and the pinned tools.
func gateDigest(request Request, tree, pinned string) string {
	project := request.Project

	return digest(project.Name, project.Repo, host(project), tree, project.Gate, stepsKey(project.GateSteps), project.TestReport, hostName(project), project.PinFile, fmt.Sprintf("%q", project.GateProgram), pinned, request.anchor())
}

// jobKey is the key of the host job that the request starts on the tree: the call, the head and the ID of the gate key. An empty JobKey stays empty.
// Two state folders can give one name to the calls of two gates, so a gate finds only a job that runs the same gate.
// A gate with no ID is known by its command and by its folder, which no other state folder has.
func (g Gate) jobKey(ctx context.Context, request Request, tree State) string {
	if request.JobKey == "" {
		return ""
	}

	id := g.keyID(ctx, request, tree)
	if id == "" {
		id = digest(request.Dir, gateDigest(request, "", ""))
	}

	return request.JobKey + "@" + tree.Head + ":" + id
}

// pinned is the pin file at the base commit and the installed tools, as one text. False means that the gate has no key.
func (g Gate) pinned(ctx context.Context, request Request) (string, bool) {
	pins, ok := g.pins(ctx, request)
	if !ok {
		return "", false
	}

	tools, ok := g.tools(ctx, request)

	return digest(pins, tools), ok
}

// host is the whole host definition of the project, so that two projects with the same host name but another machine never share a key.
// A project whose hosts share one block with limits has the block of each host in the order of its list, so the text is the same whichever host the gate runs on.
func host(project model.Project) string {
	if !project.LikeHosts {
		return fmt.Sprintf("%+v", project.Host)
	}

	blocks := make([]string, len(project.BuildHosts))
	for i, cluster := range project.BuildHosts {
		blocks[i] = fmt.Sprintf("%+v", project.ClusterHosts[cluster])
	}

	return strings.Join(blocks, " ")
}

// hostName is the build host that the key holds: the name of the host, or for a project whose clusters share one host block the whole list.
// The engine places a gate on any cluster of a shared block, so a pass on one stands for the same tree on another.
func hostName(project model.Project) string {
	if placed := project.PlacedHosts(); len(placed) > 1 {
		return fmt.Sprintf("%q", placed)
	}

	return project.BuildHost
}

// tools reads the version that each pinned tool reports on this machine, which is what the pin check of a local gate reads.
// False means that the pin check would void the gate (the file cannot be parsed, a tool is missing or not at its pin): the project then has no key, so the gate runs and voids.
// A gate on a build host does not run the pin check here, so it holds no installed versions.
func (g Gate) tools(ctx context.Context, request Request) (string, bool) {
	project := request.Project
	if project.PinFile == "" || project.BuildHost != config.LocalHost {
		return "", true
	}

	check := g.pinsOf(ctx, request)
	if check.Void != "" {
		return "", false
	}

	return g.versions(ctx, request.Dir, check.Tools)
}

func (g Gate) versions(ctx context.Context, dir string, pins []Pin) (string, bool) {
	var versions []string

	for _, p := range pins {
		output, code := g.installed(ctx, dir, p)
		if !atPin(p, output, code) {
			return "", false
		}

		versions = append(versions, p.Tool, output)
	}

	return digest(versions...), true
}

// stepsKey is the text of the gate list in the key: each step as its quoted name and command, then its timeout and its report glob only when it has one,
// so a list with neither keeps the text, and so the key, that it had before steps had timeouts. A step with a report and no timeout holds the timeout 0s.
func stepsKey(steps []model.GateSpec) string {
	parts := make([]string, 0, len(steps))

	for _, spec := range steps {
		parts = append(parts, stepKey(spec))
	}

	return "[" + strings.Join(parts, " ") + "]"
}

// stepKey is the text of one step in the key.
func stepKey(spec model.GateSpec) string {
	fields := []string{spec.Name, spec.Command}

	if spec.Timeout != 0 || spec.Report != "" {
		fields = append(fields, spec.Timeout.String())
	}

	if spec.Report != "" {
		fields = append(fields, spec.Report)
	}

	for n, field := range fields {
		fields[n] = fmt.Sprintf("%q", field)
	}

	return "{" + strings.Join(fields, " ") + "}"
}

// digest hashes the parts with their lengths, so that two lists of parts never give the same text.
func digest(parts ...string) string {
	sum := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(sum, "%d:%s;", len(part), part)
	}

	return hex.EncodeToString(sum.Sum(nil))
}

// pins reads the pin file of the project at the base commit. A project with no pin file has empty pins. False means that the file cannot be read.
func (g Gate) pins(ctx context.Context, request Request) (string, bool) {
	file := request.Project.PinFile
	if file == "" {
		return "", true
	}

	data, code := g.pinText(ctx, request, file)

	return data, code == 0
}
