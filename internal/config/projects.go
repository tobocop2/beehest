package config

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// Project is one project profile and the path of its file.
type Project struct {
	model.Project

	Path string
	// SandboxUnset is true when the file sets no sandbox key, so the project has the sandbox on by default.
	SandboxUnset bool
}

// rawProject is a project block as written. At is the position of its call; every refusal after the call points there.
// A key that the call leaves out has its default, and the keys with no default record whether the call gave them.
type rawProject struct {
	At      syntax.Position
	Repo    text
	Source  text
	Tracker string
	Claims  string
	Forge   text
	// ForgeHost is the host of a forge that runs on a host of its own, such as a self-managed server. Empty means the forge picks its default.
	ForgeHost text
	// Blocks are the adapter blocks that the call holds, by block name.
	Blocks     map[string]*model.Block
	BaseBranch string
	Gate       string
	GateSteps  gateList
	BuildHost  hostNames
	Host       *rawHost
	TestReport text
	// TestCommand is the command that runs the test suite alone, without the lint of the gate. The new-tests check runs it on the base.
	TestCommand text
	// TestPaths are the globs of the test files that the revert run copies from the head onto the base, for a new test that needs a changed helper.
	TestPaths paths
	// Notify is the program and its arguments that the engine runs when a wait for the owner opens.
	Notify  command
	PinFile text
	// GateProgram lists the repository paths that hold the program of the gate. A directory ends in a slash.
	GateProgram paths
	Visibility  text
	Sandbox     text
	SandboxRead paths
	SandboxDeny paths

	GateNetwork    paths
	GateAllowWrite paths

	SandboxEnforcer text
	PRLabel         text
	// MaxSpawnDepth is the deepest level below the run a user started at which spawn may start a run.
	MaxSpawnDepth int
	// SecurityAlerts is true when a merge must find no open security alert at the gated head. It defaults to false.
	SecurityAlerts bool

	// Credentials are the credential blocks of the project, by role.
	Credentials credentials

	// Vars are the free settings of the workflow. The engine reads no key and no value.
	Vars vars
}

// loadProject reads one project file. The project name is the file name without ".star".
func loadProject(path string, registry Adapters) (Project, error) {
	raw, err := evalProject(path, registry)
	if err != nil {
		return Project{}, err
	}

	if raw == nil {
		return Project{}, refuse("%s: the file does not call `project`. Call project(source = ..., base_branch = ..., gate = ...) once.", path)
	}

	profile, err := profileOf(path, *raw, registry)
	if err != nil {
		return Project{}, err
	}

	return Project{Project: profile, Path: path, SandboxUnset: !raw.Sandbox.Set}, nil
}

// projectSpec is the schema of the project call. The arguments after the fixed ones are the adapter blocks that the registry declares, each optional and named as its block.
func projectSpec(declared []Block) spec {
	args := []string{"base_branch?", "gate?", "gate_steps?", "repo?", "source?", "tracker?", "claims?", "forge?", "forge_host?", "build_host?", "host?", "test_report?", "test_command?", "test_paths?", "notify?", "pin_file?", "gate_program?", "visibility?", "sandbox?", "sandbox_read?", "sandbox_deny?", "gate_network?", "gate_allow_write?", "sandbox_enforcer?", "pr_label?", "max_spawn_depth?", "security_alerts?", "credentials?", "vars?"}

	for _, block := range declared {
		args = append(args, block.Name+"?")
	}

	return spec{"project", args}
}

func projectSpecs(declared, hostDeclared []Block) []spec {
	specs := []spec{projectSpec(declared), hostSpec(hostDeclared), credentialSpec()}

	for _, block := range append(slices.Clone(declared), hostDeclared...) {
		specs = append(specs, block.spec())
	}

	return specs
}

// evalProject evaluates a project file and returns the one project block that it calls. The blocks that the registry declares are calls of the file.
func evalProject(path string, registry Adapters) (*rawProject, error) {
	declared, hostDeclared, err := registry.declaredBlocks()
	if err != nil {
		return nil, err
	}

	file := newLoader(path, projectSpecs(declared, hostDeclared))

	var raw *rawProject

	project := file.constructor(projectSpec(declared), true, func(at syntax.Position, kwargs []starlark.Tuple) error {
		var built error

		raw, built = newProject(at, kwargs, declared)

		return built
	})

	return raw, file.run(append([]*starlark.Builtin{project}, nestedBuiltins(file, declared, hostDeclared)...)...)
}

// nestedBuiltins returns the calls of the blocks that a project call holds: the fixed blocks and the adapter blocks that the registry declares, for the project and for the host.
func nestedBuiltins(file *loader, declared, hostDeclared []Block) []*starlark.Builtin {
	builtins := []*starlark.Builtin{
		blocks(file, hostSpec(hostDeclared), true, newHost(hostDeclared)),
		credentialBuiltin(file),
	}

	for _, block := range append(slices.Clone(declared), hostDeclared...) {
		builtins = append(builtins, blocks(file, block.spec(), true, func(at syntax.Position, kwargs []starlark.Tuple) (*model.Block, error) {
			return blockBuilt(at, block, kwargs)
		}))
	}

	return builtins
}

// newProject is the constructor of the project block. The tracker and the claim store default to local, and the build host to this machine.
func newProject(at syntax.Position, kwargs []starlark.Tuple, declared []Block) (*rawProject, error) {
	raw := &rawProject{At: at, Tracker: defaultTracker, Claims: defaultClaims, BuildHost: hostNames{LocalHost}, MaxSpawnDepth: DefaultMaxSpawnDepth}

	if err := refuseMovedKeys(at, kwargs); err != nil {
		return raw, err
	}

	host, held := nested[rawHost]{want: hostSpecName}, holders(declared)
	dests := []any{
		&raw.BaseBranch, &raw.Gate, &raw.GateSteps, &raw.Repo, &raw.Source, &raw.Tracker, &raw.Claims, &raw.Forge, &raw.ForgeHost, &raw.BuildHost, &host, &raw.TestReport, &raw.TestCommand, &raw.TestPaths, &raw.Notify, &raw.PinFile, &raw.GateProgram, &raw.Visibility, &raw.Sandbox, &raw.SandboxRead, &raw.SandboxDeny, &raw.GateNetwork, &raw.GateAllowWrite, &raw.SandboxEnforcer, &raw.PRLabel,
		&raw.MaxSpawnDepth, &raw.SecurityAlerts, &raw.Credentials, &raw.Vars,
	}

	err := projectSpec(declared).unpack(at, kwargs, append(dests, blockDests(held)...)...)
	raw.Host = host.block
	raw.Blocks = heldBlocks(declared, held)

	return raw, err
}

// profileOf checks the keys of a project file and returns the profile they describe.
func profileOf(path string, raw rawProject, registry Adapters) (model.Project, error) {
	names, err := adapterNames(raw, registry)
	if err != nil {
		return model.Project{}, err
	}

	host, source, err := checkKeys(raw, names)
	if err != nil {
		return model.Project{}, err
	}

	hostTable, visibility, sandbox, err := tables(host, raw, registry)
	if err != nil {
		return model.Project{}, err
	}

	return model.Project{
		Name: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), Repo: raw.Repo.Value, Source: source, Tracker: names.tracker, Claims: names.claims,
		Forge: names.forge, ForgeHost: raw.ForgeHost.Value, Blocks: blocksOf(raw, names), Tools: toolsOf(names), BaseBranch: raw.BaseBranch, Gate: raw.Gate, GateSteps: slices.Clone(raw.GateSteps), BuildHost: host, BuildHosts: declaredHosts(raw.BuildHost), Host: hostTable, TestReport: raw.TestReport.Value, TestCommand: raw.TestCommand.Value,
		TestPaths: slices.Clone(raw.TestPaths), Notify: slices.Clone(raw.Notify.Words), PinFile: raw.PinFile.Value, GateProgram: effectiveGateProgram(raw), PRLabel: labelOf(raw), Visibility: visibility, Sandbox: sandbox, SandboxRead: slices.Clone(raw.SandboxRead), SandboxDeny: slices.Clone(raw.SandboxDeny), GateNetwork: slices.Clone(raw.GateNetwork), GateAllowWrite: slices.Clone(raw.GateAllowWrite), SandboxEnforcer: raw.SandboxEnforcer.Value, MaxSpawnDepth: raw.MaxSpawnDepth, SecurityAlerts: raw.SecurityAlerts, Credentials: maps.Clone(raw.Credentials), Vars: raw.Vars,
	}, nil
}

// checkKeys checks the keys that the named adapters need and returns the build host and the source.
func checkKeys(raw rawProject, names adapters) (string, string, error) {
	if err := errors.Join(requiredKeys(raw, names), notifyCommand(raw), spawnDepth(raw)); err != nil {
		return "", "", err
	}

	host, err := buildHost(raw)
	if err != nil {
		return "", "", err
	}

	source, err := sourceOf(raw, host)
	if err != nil {
		return "", "", err
	}

	if source == "" && names.forge == "" {
		return host, source, noRepositoryKeys(raw)
	}

	return host, source, errors.Join(requireText(raw.At, "base_branch", raw.BaseBranch), gateKeys(raw), testReport(raw), testCommand(raw), testPaths(raw), pinFile(raw), gateProgram(raw), prLabel(raw))
}

// testPaths refuses an empty glob in test_paths: git reads it as every path, so the revert run would copy the code of the head too.
func testPaths(raw rawProject) error {
	if slices.ContainsFunc(raw.TestPaths, func(glob string) bool { return strings.TrimSpace(glob) == "" }) {
		return refuseAt(raw.At, "`test_paths` holds an empty glob. Each entry names test files, for example `\"**/*_test.go\"`. Remove the empty entry.")
	}

	return nil
}

// notifyCommand refuses a notify that is set and names no program: an empty list, or a first item with no text. An unset notify is allowed: the project then sends no notice.
func notifyCommand(raw rawProject) error {
	if !raw.Notify.Set {
		return nil
	}

	if len(raw.Notify.Words) == 0 {
		return refuseAt(raw.At, "`notify` is an empty list. Name the program, such as [\"ntfy\", \"publish\", \"beehest\"], or leave `notify` out.")
	}

	if strings.TrimSpace(raw.Notify.Words[0]) == "" {
		return refuseAt(raw.At, "`notify` names an empty program. Put the program first in the list, such as [\"ntfy\", \"publish\", \"beehest\"].")
	}

	return nil
}

// DefaultMaxSpawnDepth is the max_spawn_depth of a project that sets none: the research desk spawns sources, and each source spawns claims.
const DefaultMaxSpawnDepth = 3

// spawnDepth refuses a max_spawn_depth below 1: a project that must not fan out at all sets 1, and its runs spawn one level.
func spawnDepth(raw rawProject) error {
	if raw.MaxSpawnDepth < 1 {
		return refuseAt(raw.At, "max_spawn_depth is %d: set it to 1 or more.", raw.MaxSpawnDepth)
	}

	return nil
}

// noRepositoryKeys checks a project with no source and no forge. Its items run in plain folders, so base_branch, gate and test_report are optional unless a gate is set.
// A pin_file is read from the base commit, so it needs a repository. A gate that is set needs a test_report: a gate with no test count passes with no test run.
func noRepositoryKeys(raw rawProject) error {
	if raw.PinFile.Set {
		return refuseAt(raw.At, "`pin_file` is set, and the project has no `source` and no `forge`. The pin file is read from the base commit. Set `source` or `forge`, or remove `pin_file`.")
	}

	if len(raw.GateProgram) > 0 {
		return refuseAt(raw.At, "`gate_program` is set, and the project has no `source` and no `forge`. The gate program is read from the base branch. Set `source` or `forge`, or remove `gate_program`.")
	}

	if raw.Gate != "" || len(raw.GateSteps) > 0 {
		return errors.Join(gateKeys(raw), testReport(raw))
	}

	return nil
}

// tables returns the host block, the visibility and the sandbox mode of a project.
func tables(host string, raw rawProject, registry Adapters) (*model.HostConfig, model.Visibility, model.SandboxMode, error) {
	hostTable, err := hostConfig(host, raw, registry)
	if err != nil {
		return nil, "", "", err
	}

	visibility, err := visibilityOf(raw)
	if err != nil {
		return nil, "", "", err
	}

	sandbox, err := sandboxOf(raw)

	return hostTable, visibility, sandbox, err
}

// visibilityOf reads visibility. An unset key gives the empty visibility, which counts as public. A set key that is empty or unknown is refused.
func visibilityOf(raw rawProject) (model.Visibility, error) {
	if !raw.Visibility.Set {
		return "", nil
	}

	return parseKey(raw.At, "visibility", raw.Visibility.Value, model.ParseVisibility)
}

// absolutePaths refuses the first path of sandbox_read or sandbox_deny that is neither absolute nor under ~/.
func absolutePaths(raw rawProject) error {
	for _, key := range []string{"sandbox_read", "sandbox_deny"} {
		list := raw.SandboxRead
		if key == "sandbox_deny" {
			list = raw.SandboxDeny
		}

		for _, path := range list {
			if !filepath.IsAbs(path) && !model.IsHomePath(path) {
				return refuseAt(raw.At, "`%s` lists %q. Write an absolute path, or one that starts with ~/.", key, path)
			}
		}
	}

	if err := errors.Join(model.CheckSandboxRead(raw.SandboxRead), model.CheckNetwork(raw.GateNetwork), model.CheckAllowWrite(raw.GateAllowWrite)); err != nil {
		return refuseAt(raw.At, "%w.", err)
	}

	return nil
}

// sandboxOf reads sandbox. An unset key gives on, which runs the steps in the sandbox. A set key that is empty or unknown is refused.
// The sandbox_read and sandbox_deny paths must be absolute, or start with ~/, so that a path never depends on the folder of a step.
func sandboxOf(raw rawProject) (model.SandboxMode, error) {
	if err := sandboxKeys(raw); err != nil {
		return "", err
	}

	if !raw.Sandbox.Set {
		return model.SandboxOn, nil
	}

	return parseKey(raw.At, "sandbox", raw.Sandbox.Value, model.ParseSandboxMode)
}

// sandboxKeys refuses a relative sandbox path and a sandbox_enforcer that is set and empty.
func sandboxKeys(raw rawProject) error {
	if err := absolutePaths(raw); err != nil {
		return err
	}

	if raw.SandboxEnforcer.Set {
		return requireText(raw.At, "sandbox_enforcer", raw.SandboxEnforcer.Value)
	}

	return nil
}

// DefaultPRLabel is the label of a pull request that the engine opens, for a project that sets no pr_label.
const DefaultPRLabel = "made-by-beehest"

// prLabel refuses a pr_label that is set and empty. An unset key is allowed and gives DefaultPRLabel.
func prLabel(raw rawProject) error {
	if !raw.PRLabel.Set {
		return nil
	}

	return requireText(raw.At, "pr_label", raw.PRLabel.Value)
}

// labelOf returns the pr_label of the project, or DefaultPRLabel when the project sets none.
func labelOf(raw rawProject) string {
	if !raw.PRLabel.Set {
		return DefaultPRLabel
	}

	return raw.PRLabel.Value
}

// pinFile refuses a pin_file that is set and empty, absolute or outside the work tree. An unset key is allowed. A gate on a build host checks the pins on the host.
func pinFile(raw rawProject) error {
	if !raw.PinFile.Set {
		return nil
	}

	if err := requireText(raw.At, "pin_file", raw.PinFile.Value); err != nil {
		return err
	}

	if filepath.IsAbs(raw.PinFile.Value) || slices.Contains(strings.Split(filepath.ToSlash(raw.PinFile.Value), "/"), "..") {
		return refuseAt(raw.At, "`pin_file` is %q. The pin file is read from the base commit, so its path must be inside the work tree. Use a relative path with no `..`.", raw.PinFile.Value)
	}

	return nil
}

// gateProgramGlobMeta are the characters that make a gate_program entry a glob. An entry names one path.
const gateProgramGlobMeta = `*?[]{}\`

// gateProgram refuses a gate_program with an entry that is not a plain repository path, a duplicate, an entry inside another, or an overlap with test_paths.
// It refuses a name that the gate tools add by the same rules. An empty list is the default. A path that the base branch lacks is legal: it means the path must stay absent.
func gateProgram(raw rawProject) error {
	for _, entry := range raw.GateProgram {
		if err := gateProgramEntry(raw.At, entry); err != nil {
			return err
		}
	}

	for i, entry := range raw.GateProgram {
		if err := gateProgramAgainst(raw, entry, raw.GateProgram[i+1:]); err != nil {
			return err
		}
	}

	return defaultNamesAgainst(raw, effectiveGateProgram(raw))
}

// gateProgramAgainst refuses an entry that repeats or contains one of the later entries, or that a test_paths glob can match.
func gateProgramAgainst(raw rawProject, entry string, later []string) error {
	for _, other := range later {
		if err := gateProgramPair(raw.At, entry, other); err != nil {
			return err
		}
	}

	for _, glob := range raw.TestPaths {
		if gateProgramOverlaps(entry, glob) {
			return refuseAt(raw.At, "`gate_program` entry %q overlaps `test_paths` entry %q. A new test file would count as a change of the gate program. Narrow the glob or the entry.", entry, glob)
		}
	}

	return nil
}

// gateProgramEntry refuses one entry that is empty, a pathspec magic, a glob, absolute, outside the work tree, the root, the git folder or not in plain form.
func gateProgramEntry(at syntax.Position, entry string) error {
	switch {
	case strings.TrimSpace(entry) == "":
		return refuseAt(at, "`gate_program` holds an empty entry. Name a path of the repository, for example `\"Makefile\"` or `\"scripts/\"`.")
	case strings.HasPrefix(entry, ":"):
		return refuseAt(at, "`gate_program` entry %q starts with a colon, which git reads as a pathspec magic. Name the path itself.", entry)
	case strings.ContainsAny(entry, gateProgramGlobMeta):
		return refuseAt(at, "`gate_program` entry %q holds a glob character. Name the path itself, and end a directory with `/`.", entry)
	case strings.IndexFunc(entry, notPortablePathRune) >= 0:
		return refuseAt(at, "`gate_program` entry %q holds a character outside A-Z, a-z, 0-9, `.`, `_`, `-` and `/` (a space, a control character or a non-ASCII character). Use only those characters.", entry)
	}

	return gateProgramLocation(at, entry)
}

// notPortablePathRune reports whether a rune is outside the portable path set: A-Z, a-z, 0-9, ".", "_", "-" and "/".
func notPortablePathRune(r rune) bool {
	letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	digit := r >= '0' && r <= '9'

	return !letter && !digit && r != '.' && r != '_' && r != '-' && r != '/'
}

// gateProgramLocation refuses an entry that is absolute, outside the work tree, the root, in the git folder or not in plain form.
func gateProgramLocation(at syntax.Position, entry string) error {
	name := strings.TrimSuffix(entry, "/")
	parts := strings.Split(name, "/")

	switch {
	case strings.HasPrefix(entry, "/") || slices.Contains(parts, ".."):
		return refuseAt(at, "`gate_program` entry %q is absolute or leaves the work tree. Use a relative path with no `..`.", entry)
	case name == ".":
		return refuseAt(at, "`gate_program` entry %q names the whole repository. List the files and the directories of the gate program.", entry)
	case slices.ContainsFunc(parts, func(part string) bool { return strings.EqualFold(part, ".git") }):
		return refuseAt(at, "`gate_program` entry %q has a `.git` component, in any case, which is the git folder. Name a path of the work tree.", entry)
	case path.Clean(name) != name:
		return refuseAt(at, "`gate_program` entry %q is not a plain path. Write it with no `.` segment, no double slash and one trailing slash at most.", entry)
	}

	return nil
}

// gateProgramPair refuses two entries that name the same path, or one whose path components start with the components of the other.
func gateProgramPair(at syntax.Position, first, second string) error {
	one, two := strings.TrimSuffix(first, "/"), strings.TrimSuffix(second, "/")

	switch {
	case one == two:
		return refuseAt(at, "`gate_program` names %q twice, as %q and %q. Keep one entry.", one, first, second)
	case strings.HasPrefix(two, one+"/"):
		return refuseAt(at, "`gate_program` entry %q is inside entry %q. Remove the inner entry.", second, first)
	case strings.HasPrefix(one, two+"/"):
		return refuseAt(at, "`gate_program` entry %q is inside entry %q. Remove the inner entry.", first, second)
	}

	return nil
}

// gateProgramOverlaps reports whether a test_paths glob can match a path of the entry. A file entry is matched by the glob.
// A directory entry overlaps when the literal leading directories of the glob lie in it, contain it, or are empty.
func gateProgramOverlaps(entry, glob string) bool {
	if !strings.HasSuffix(entry, "/") {
		match, err := doublestar.Match(glob, entry)

		return err == nil && match
	}

	dir := strings.TrimSuffix(entry, "/")
	literal := globLiteralPrefix(glob)

	return literal == "" || literal == dir || strings.HasPrefix(literal, dir+"/") || strings.HasPrefix(dir, literal+"/")
}

// globLiteralPrefix is the leading directories of a glob that hold no glob character, joined by a slash.
func globLiteralPrefix(glob string) string {
	var literal []string

	for _, segment := range strings.Split(glob, "/") {
		if strings.ContainsAny(segment, gateProgramGlobMeta) {
			break
		}

		literal = append(literal, segment)
	}

	return strings.Join(literal, "/")
}

// testReport refuses an unset test_report, and one that is set and empty. A gate with no test count would pass when it exits 0 with no test,
// on this machine and on a build host alike.
func testReport(raw rawProject) error {
	if !raw.TestReport.Set {
		return refuseAt(raw.At, "`test_report` is not set. A gate that sets no `test_report` has no test count, so a gate that exits 0 with no test would pass. Set `test_report` to a glob for the JUnit XML files of the gate, for example `test_report = \"reports/*.xml\"`.")
	}

	return requireText(raw.At, "test_report", raw.TestReport.Value)
}

// testCommand refuses a test_command that is set and empty. An unset test_command is allowed: the project then has no base suite run.
func testCommand(raw rawProject) error {
	if !raw.TestCommand.Set {
		return nil
	}

	return requireText(raw.At, "test_command", raw.TestCommand.Value)
}

// hostNames is the build_host argument: one name, or a list of names that a run may choose. The first name is the default of a run.
type hostNames []string

// Unpack stores a text as one name, or a list or a tuple of texts as the names. It refuses any other value.
func (h *hostNames) Unpack(v starlark.Value) error {
	if text, isText := starlark.AsString(v); isText {
		*h = hostNames{text}

		return nil
	}

	var names paths
	if err := names.Unpack(v); err != nil {
		return fmt.Errorf("got %s, want a name or a list of names", v.Type())
	}

	*h = hostNames(names)

	return nil
}

// declaredHosts returns the hosts of a project that names more than one. A project with one host has none to choose from: its BuildHost is the only one.
func declaredHosts(names hostNames) []string {
	if len(names) <= 1 {
		return nil
	}

	return slices.Clone(names)
}

// hostName checks one name of build_host against the names before it.
func hostName(raw rawProject, name string, earlier []string) error {
	if err := requireText(raw.At, "build_host", name); err != nil {
		return err
	}

	if !clusterName.MatchString(name) {
		return refuseAt(raw.At, "`build_host` must be %q or the name of a build host (a letter, then letters, digits, dots and hyphens, with no trailing dot, no `..` and no `.-`); got `%s`. Fix the value.", LocalHost, name)
	}

	if slices.Contains(earlier, name) {
		return refuseAt(raw.At, "`build_host` lists `%s` twice. Remove one.", name)
	}

	return nil
}

// buildHost checks build_host and returns the default build host: its first name. A project that builds on this machine declares only that name.
// Every other name is a cluster that shares the host block, and is no repeat.
func buildHost(raw rawProject) (string, error) {
	if len(raw.BuildHost) == 0 {
		return "", refuseAt(raw.At, "`build_host` is an empty list. Name at least one build host.")
	}

	for i, name := range raw.BuildHost {
		if err := hostName(raw, name, raw.BuildHost[:i]); err != nil {
			return "", err
		}
	}

	if len(raw.BuildHost) > 1 && slices.Contains(raw.BuildHost, LocalHost) {
		return "", refuseAt(raw.At, "`build_host` lists %q with other hosts. A project that builds on this machine names only %q.", LocalHost, LocalHost)
	}

	return raw.BuildHost[0], nil
}

// adapters holds the adapters that a project names: their names and their registry entries.
type adapters struct {
	tracker model.TrackerName
	claims  model.ClaimsName
	forge   model.ForgeName
	// entries are the registry entries of the named adapters, in the order tracker, claims, forge. A kind that the project names none of has no entry.
	entries []*Entry
}

// adapterNames returns the tracker, the claim store and the forge that the project names, checked against the registry.
// A key that the call leaves out gives the local tracker, the local claim store and no forge.
func adapterNames(raw rawProject, registry Adapters) (adapters, error) {
	tracker, err := parseKey(raw.At, "tracker", raw.Tracker, registry.parseTracker)
	if err != nil {
		return adapters{}, err
	}

	claims, err := parseKey(raw.At, "claims", raw.Claims, registry.parseClaims)
	if err != nil {
		return adapters{}, err
	}

	forge, err := forgeName(raw, registry)
	if err != nil {
		return adapters{}, err
	}

	return adapters{tracker: tracker, claims: claims, forge: forge, entries: registry.entriesOf(tracker, claims, forge)}, nil
}

func forgeName(raw rawProject, registry Adapters) (model.ForgeName, error) {
	if !raw.Forge.Set {
		return "", nil
	}

	return parseKey(raw.At, "forge", raw.Forge.Value, registry.parseForge)
}

// repoKey is the project key that names the repository of the forge and of the GitHub tracker, the one key that an adapter entry can require.
const repoKey = "repo"

// requiredKeys checks the project keys that the named adapters require, repo first. A repo that the call gives is checked even when no adapter needs it.
// A key that an entry requires and no check reads is refused, so that a registration cannot name a key that nothing enforces.
func requiredKeys(raw rawProject, names adapters) error {
	if err := blockRules(raw, names); err != nil {
		return err
	}

	required := names.union(func(entry *Entry) []string { return entry.Keys })

	if required[repoKey] || raw.Repo.Set {
		subgroups := slices.ContainsFunc(names.entries, func(entry *Entry) bool { return entry.Subgroups })
		if err := requireRepo(raw, subgroups); err != nil {
			return err
		}
	}

	delete(required, repoKey)

	return errors.Join(requireOtherKeys(raw, required), requireForgeHost(raw, names))
}

// requireOtherKeys refuses the required keys besides repo: no check reads one, so an adapter that requires one is wrongly registered.
func requireOtherKeys(raw rawProject, required map[string]bool) error {
	if len(required) == 0 {
		return nil
	}

	return refuseAt(raw.At, "an adapter of the project needs the key `%s`, and no check reads it. Report the adapter.", slices.Sorted(maps.Keys(required))[0])
}

// chosenAdapter is one adapter of a project: the key that chose it, its name and its registry entry.
type chosenAdapter struct {
	key, name string
	entry     *Entry
}

// chosen returns the adapters that the project names, in the order tracker, claims, forge.
func (a adapters) chosen() []chosenAdapter {
	list := []chosenAdapter{{"tracker", string(a.tracker), a.entries[0]}, {"claims", string(a.claims), a.entries[1]}}
	if a.forge != "" {
		list = append(list, chosenAdapter{"forge", string(a.forge), a.entries[len(a.entries)-1]})
	}

	return list
}

// blockRules checks the adapter blocks of the project. An adapter that the project names and whose block has a required argument needs the block.
// A block that the project holds must be the block of an adapter that it names.
func blockRules(raw rawProject, names adapters) error {
	for _, adapter := range names.chosen() {
		block := adapter.entry.Block
		if block == nil || !block.required() {
			continue
		}

		if _, held := raw.Blocks[block.Name]; !held {
			return refuseAt(raw.At, "the %s `%s` needs the `%s` block. Write %s.", adapter.key, adapter.name, block.Name, block.call())
		}
	}

	for _, name := range slices.Sorted(maps.Keys(raw.Blocks)) {
		if !names.declares(name) {
			return refuseAt(raw.At, "the project holds the `%s` block, and the adapters it names (%s) do not take that block. Remove the block, or name the adapter that takes it.", name, names)
		}
	}

	return nil
}

// declares says whether one of the named adapters declares the block.
func (a adapters) declares(block string) bool {
	return slices.ContainsFunc(a.entries, func(entry *Entry) bool { return entry.Block != nil && entry.Block.Name == block })
}

// String lists the adapters that the project names, as the refusal of a block that none of them takes writes them.
func (a adapters) String() string {
	parts := []string{fmt.Sprintf("tracker `%s`", a.tracker), fmt.Sprintf("claims `%s`", a.claims)}
	if a.forge != "" {
		parts = append(parts, fmt.Sprintf("forge `%s`", a.forge))
	}

	return strings.Join(parts, ", ")
}

// blocksOf returns the blocks that the project holds for the named adapters, by block name: one for each adapter that declares a block and that the call gave.
// The tracker and the claim store that declare one block name share the one block. A project that holds none gets nil.
func blocksOf(raw rawProject, names adapters) map[string]*model.Block {
	var held map[string]*model.Block

	for _, entry := range names.entries {
		if entry.Block == nil || raw.Blocks[entry.Block.Name] == nil {
			continue
		}

		if held == nil {
			held = map[string]*model.Block{}
		}

		held[entry.Block.Name] = raw.Blocks[entry.Block.Name]
	}

	return held
}

// union returns the set of the values that the entries of the named adapters give.
func (a adapters) union(values func(*Entry) []string) map[string]bool {
	set := map[string]bool{}

	for _, entry := range a.entries {
		for _, value := range values(entry) {
			set[value] = true
		}
	}

	return set
}

// toolsOf returns the programs that the named adapters need on the path: git first, then each adapter tool once, in name order.
func toolsOf(names adapters) []string {
	needed := names.union(func(entry *Entry) []string { return entry.Tools })

	delete(needed, model.ToolGit)

	return append([]string{model.ToolGit}, slices.Sorted(maps.Keys(needed))...)
}

// requireRepo checks the repo key. It is owner/name, or, for a forge that has subgroups, group/project with any subgroups between.
func requireRepo(raw rawProject, subgroups bool) error {
	if err := requireText(raw.At, "repo", raw.Repo.Value); err != nil {
		return err
	}

	owner, name, found := strings.Cut(raw.Repo.Value, "/")
	if !found || owner == "" || name == "" || (!subgroups && strings.Contains(name, "/")) {
		return refuseAt(raw.At, "`repo` must be written owner/name. Fix the value.")
	}

	if slices.Contains(strings.Split(raw.Repo.Value, "/"), "") {
		return refuseAt(raw.At, "`repo` must be written group/project, with any subgroups between, and no empty part. Fix the value.")
	}

	return nil
}

// forgeHostName matches a host name: letters, digits, dots and hyphens, with an optional port.
var forgeHostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)

// requireForgeHost checks forge_host. Only a forge that runs on a host of its own takes it, and the value is a host name with no scheme and no path.
func requireForgeHost(raw rawProject, names adapters) error {
	if !raw.ForgeHost.Set {
		return nil
	}

	if !slices.ContainsFunc(names.entries, func(entry *Entry) bool { return entry.HostKey }) {
		return refuseAt(raw.At, "`forge_host` is set, and the forge of the project does not take it. Remove `forge_host`.")
	}

	if !forgeHostName.MatchString(raw.ForgeHost.Value) {
		return refuseAt(raw.At, "`forge_host` must be a host name such as git.example.com, with no scheme and no path. Fix the value.")
	}

	return nil
}

// urlSource matches a git URL: a scheme with "://", or the scp form [user@]host:path. As git reads it, a colon before any slash makes the scp form.
var urlSource = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://|([^/\s@:]+@)?[^/\s@:]+:)`)

// sourceOf checks the source of the project and returns it. A project may have none: its clone URL then comes from its forge, or it has no repository. A path expands a
// leading "~", must be absolute and needs a local build host, because a remote host cannot read a path on this machine.
func sourceOf(raw rawProject, host string) (string, error) {
	if !raw.Source.Set {
		return "", nil
	}

	if err := requireText(raw.At, "source", raw.Source.Value); err != nil {
		return "", err
	}

	if urlSource.MatchString(raw.Source.Value) {
		return lowerAuthority(raw.Source.Value), nil
	}

	return sourcePath(raw, host)
}

// lowerAuthority writes the scheme and the host of a scheme://host/path address in lower case, and keeps the rest. Git hands a credential helper the host as
// written, and the helper of a writer role compares it with the lower case host that the start check reads, so the address is made the same once, here.
func lowerAuthority(address string) string {
	scheme, rest, found := strings.Cut(address, "://")
	if !found {
		return address
	}

	authority, path := rest, ""
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority, path = rest[:end], rest[end:]
	}

	if at := strings.LastIndex(authority, "@"); at >= 0 {
		return strings.ToLower(scheme) + "://" + authority[:at+1] + strings.ToLower(authority[at+1:]) + path
	}

	return strings.ToLower(scheme) + "://" + strings.ToLower(authority) + path
}

func sourcePath(raw rawProject, host string) (string, error) {
	path, err := expandHome(raw.Source.Value)
	if err != nil {
		return "", err
	}

	if !filepath.IsAbs(path) {
		return "", refuseAt(raw.At, "`source` must be a git URL or an absolute path; got `%s`. Fix the value.", raw.Source.Value)
	}

	if host != LocalHost {
		return "", refuseAt(raw.At, "a path `source` needs `build_host = %q`, because the host %q cannot read a path on this machine. Use a git URL for `source`.", LocalHost, host)
	}

	return path, nil
}

// GateRefused is true when a gate runs on this machine only under a sandbox enforcer: the project has its sandbox on. The gate is refused when no enforcer can run here.
// A program gate (a gate call with run) always runs here. The project gate runs here when the project builds here.
func GateRefused(project model.Project, program bool) bool {
	return project.SandboxByDefault() && (program || project.BuildHost == LocalHost)
}
