package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/ci"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	exitProblems         = 2
	exitWorkflowProblems = 1
	exitDryRunEndedEarly = 3

	configFlag          = "config"
	projectFlag         = "project"
	workflowFlag        = "workflow"
	streamFlag          = "stream"
	defaultWorkflowFile = "workflow.star"
)

// ExitError carries the exit code of a command that failed on purpose.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit code %d", e.Code)
}

// GateRefusal returns the reason why the gate of a project does not run on this machine, or "". program is true for a gate that names its own program.
// A nil GateRefusal refuses every gate of a project that has its sandbox on and would run here, as if no enforcer could run.
type GateRefusal func(project config.Project, program bool) string

func (f GateRefusal) reason(project config.Project, program bool) string {
	if f != nil {
		return f(project, program)
	}

	if config.GateRefused(project.Project, program) {
		return config.GateSandboxRefusal
	}

	return ""
}

func newCheckCommand(ctx context.Context, env map[string]string, modules []step.Module, adapters func(context.Context, model.Project) error, runnerSkills RunnerSkills, runnerSandbox RunnerSandbox, read SandboxRead, registry config.Adapters, refusal GateRefusal, gateList ci.Reader) *cobra.Command {
	check := &cobra.Command{
		Use:   "check",
		Short: "Check files and settings before a round uses them",
	}
	check.AddCommand(newCheckConfigCommand(ctx, env, adapters, read, registry, refusal), newCheckWorkflowCommand(ctx, env, modules, runnerSkills, runnerSandbox, registry, refusal))

	if gateList != nil {
		check.AddCommand(newCheckGateListCommand(gateList))
	}

	return check
}

const (
	dryRunFlag      = "dry-run"
	dryRunItemFlag  = "item"
	dryRunItemValue = "1"
	fixtureFlag     = "fixture"
	dryRunPassFlag  = "dry-run-pass"
)

const checkWorkflowLong = "Check that a workflow file and the files it loads parse, that each name in them is defined, and that the file defines main. " +
	"The default file is " + defaultWorkflowFile + " in the current folder. " +
	"Exit 0 when the file is valid, 1 when it has problems, 2 when it cannot be read or parsed. " +
	"A line that starts with note: is a fact for the author, such as an agent step with sandbox = None. It is no problem and changes no exit code.\n\n" +
	"With --" + dryRunFlag + ", beehest then runs the file for one item over fakes and prints each step with its fake result. " +
	"The run uses a temporary state folder that beehest deletes at the end. It calls no forge, agent, tracker or host. " +
	"Every gate in the run passes, and every review approves. " +
	"A dry run takes no real time: a sleep reports 0 seconds, and a wait or a recv with no entry in the fixture times out at once. A wait with no timeout and no entry is refused, because a real run would wait for ever. " +
	"With --" + fixtureFlag + " <file.json>, the file scripts the result of each agent, gate, wait and recv call by key, so a review can reject twice and then approve, or a gate can be red once. " +
	"A key is agent, gate, wait or recv, or agent:<label>, gate:<label>, wait:<label> or recv:<label> for the call with that name. A key holds a list with one result for each call of that key, in order, or one object that every call of that key takes. " +
	"An agent result is {\"outputs\": {\"<name>\": \"<text>\"}}; an output that the result does not name keeps its base value. " +
	"A gate result is {\"passed\": false}, which is a red gate with one failed step, or {\"passed\": true}. " +
	"A wait result is {\"answer\": \"<text>\", \"timed_out\": <bool>}. A recv result is {\"value\": <JSON>, \"timed_out\": <bool>}. " +
	"With a fixture, an agent call or a gate call whose key the file does not list fails the run, so does a call past the end of a list, and so does a result that no call used. " +
	"The gate of a merge has no key and always passes. " +
	"The file must be valid: an unknown key or field, or a value of the wrong type, exits 2 and names the file. " +
	"A dry run has three exit codes. " +
	"Exit 0: the run reached the end of the file and every step passed. " +
	"Exit 1: a Starlark error, a REFUSE or a failed faked step; the output shows the error and the last step that ran. " +
	"Exit 3: the run ended early at a step the dry run does not fake, and the steps after it were not checked. " +
	"The last line says what that step does. " +
	"A dry run walks one run, so for a round item it walks pass 0, which ends at next_pass and shows none of the later passes. " +
	"With --" + dryRunPassFlag + " <n>, the dry run walks pass n of a round instead, over a pass that carries no state. The item must be round/<base>, or stream/<name>/<base> in a project with streams, and n must be 0 or more. " +
	"A pass above 0 of a round whose workflow never calls next_pass walks one run, with no chain state. " +
	"With --" + projectFlag + ", the dry run reads the vars and the max_spawn_depth of the project, and the runners of the config: " +
	"a step on a runner whose agent has no skill-load line is refused, as in a real run. " +
	"The dry run also lists the skills that the prompts declare, and checks that the config folder of each runner holds each one, as a step of that runner does at its start. " +
	"A runner that lacks a skill gets one line that starts with runner <name>: and the run exits 1. " +
	"The dry run also refuses a step whose sandbox stops its runner or its fallback runner on this machine, such as a Codex runner in a project with the sandbox on."

// RunnerSkills says why a runner cannot start a step that declares the skills, one line for each skill that its config folder lacks. It returns "" when the runner holds each skill.
type RunnerSkills func(runner model.Runner, names []string) string

// RunnerSandbox says why a step of the project does not start on the runner for its sandbox, or returns "". boxed says whether the step has a sandbox.
type RunnerSandbox func(project config.Project, runner model.Runner, boxed bool) string

// SandboxRead judges the sandbox_read paths of each project as an agent step does at its start. It returns why a step does not start, and a text for each path
// that the agent cannot read.
type SandboxRead func(cfg config.Config) (refused config.Problems, unread []string)

// judge calls the check, or finds nothing when the build gives none.
func (f SandboxRead) judge(cfg config.Config) (config.Problems, []string) {
	if f == nil {
		return nil, nil
	}

	return f(cfg)
}

// printWarnings prints one line for each text. A warning is no problem and changes no exit code.
func printWarnings(stderr io.Writer, texts []string) {
	for _, text := range texts {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", text)
	}
}

// runCheckedWorkflow refuses the calls that the named project cannot make, then checks the file and runs it as runDryWorkflow does.
func runCheckedWorkflow(ctx context.Context, cmd *cobra.Command, env map[string]string, named projectCheck, args []string, item string, dry dryFlags) error {
	var err error

	if named.checker, err = flow.CheckerOf(named.modules); err != nil {
		return err
	}

	file, found, err := named.fileOf(cmd.ErrOrStderr(), env, args)
	if err != nil {
		return err
	}

	return runDryWorkflow(ctx, cmd, env, named.modules, named.checker, file, item, dry, found)
}

// admissionText lists the admission keys of the host block of the project. A project with a block per cluster lists the keys of each cluster
// after its name, also when the default is "local". It is empty for a project with no host block or no key.
func admissionText(project model.Project) string {
	if project.ClusterHosts == nil {
		if project.Host == nil {
			return ""
		}

		return project.Host.AdmissionText()
	}

	var clusters []string

	for _, cluster := range project.HostedClusters() {
		if keys := project.HostOf(cluster).AdmissionText(); keys != "" {
			clusters = append(clusters, cluster+": "+keys)
		}
	}

	return strings.Join(clusters, "; ")
}

// printAdmissionNote prints a note that lists the admission keys of the host of the project. A project with no key gets no note. A dry run prints the keys itself, so it prints no note.
func printAdmissionNote(stderr io.Writer, project model.Project) {
	if keys := admissionText(project); keys != "" {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "note: project %s sets these admission keys on its host: %s\n", project.Name, keys)
	}
}

// dryFlags holds the flags of a dry run: whether to run, the fixture file that scripts the agent calls and the gate calls, and the pass of a round to walk.
type dryFlags struct {
	run     bool
	fixture string
	pass    int
}

// runDryWorkflow checks the file, and with the run flag set it then runs the file over fakes and prints the steps. With a fixture file, the file scripts the agent calls and the gate calls.
// The facts of the run hold the vars and the max_spawn_depth of the named project. They are static config, so the dry run reads them.
func runDryWorkflow(ctx context.Context, cmd *cobra.Command, env map[string]string, modules []step.Module, checker workflow.Checker, file, item string, dry dryFlags, project checkedProject) error {
	if err := runCheckWorkflow(cmd.ErrOrStderr(), checker, file); err != nil {
		return err
	}

	if !dry.run {
		printAdmissionNote(cmd.ErrOrStderr(), project.Project)

		return refuseFlagsWithoutDryRun(cmd.ErrOrStderr(), dry)
	}

	return walkDryItem(ctx, cmd, env, modules, file, item, dry, project)
}

// walkDryItem refuses an item that is no item id and a pass that the item cannot have, then runs the file over fakes and prints the steps.
func walkDryItem(ctx context.Context, cmd *cobra.Command, env map[string]string, modules []step.Module, file, item string, dry dryFlags, project checkedProject) error {
	if err := itemID(item); err != nil {
		return err
	}

	if err := refusePass(cmd.ErrOrStderr(), item, dry.pass); err != nil {
		return err
	}

	options, err := dryOptions(cmd.ErrOrStderr(), dry, project)
	if err != nil {
		return err
	}

	return dryExit(flow.DryRun(ctx, modules, file, item, env, cmd.OutOrStdout(), options...))
}

// dryOptions turns the flags and the project of a dry run into its options. A fixture file that cannot be loaded prints its error and exits 2.
func dryOptions(stderr io.Writer, dry dryFlags, project checkedProject) ([]flow.DryOption, error) {
	options := []flow.DryOption{flow.WithPass(dry.pass), flow.WithVars(project.Vars), flow.WithSpawnDepth(project.MaxSpawnDepth), flow.WithRunnerSkillLoads(project.RunnerSkillLoads), flow.WithSandbox(project.RunSandboxMode()), flow.WithRemoteBuildHost(len(project.HostedClusters()) > 0), flow.WithHostAdmission(admissionText(project.Project)), flow.WithSkillCheck(project.skills), flow.WithSandboxCheck(project.sandbox)}
	if dry.fixture == "" {
		return options, nil
	}

	fixture, err := flow.LoadFixture(dry.fixture)
	if err != nil {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "%v\n", err)

		return nil, &ExitError{Code: exitProblems}
	}

	return append(options, flow.WithFixture(fixture)), nil
}

// refuseFlagsWithoutDryRun refuses a fixture file or a pass number on a check that runs nothing: they have no use there.
func refuseFlagsWithoutDryRun(stderr io.Writer, dry dryFlags) error {
	flag := fixtureFlag

	switch {
	case dry.fixture != "":
	case dry.pass != 0:
		flag = dryRunPassFlag
	default:
		return nil
	}

	// A failed write to stderr has no recovery.
	_, _ = fmt.Fprintf(stderr, "--%s needs --%s\n", flag, dryRunFlag)

	return &ExitError{Code: exitProblems}
}

// refusePass refuses a pass number below 0, and a pass above 0 of an item that is no round item, with the sentence of the check.
func refusePass(stderr io.Writer, item string, number int) error {
	err := flow.CheckDryPass(item, number)
	if err == nil {
		return nil
	}

	// A failed write to stderr has no recovery.
	_, _ = fmt.Fprintf(stderr, "--%s: %v\n", dryRunPassFlag, err)

	return &ExitError{Code: exitProblems}
}

// dryExit turns the error of a dry run into the exit code that the command ends with.
func dryExit(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, flow.ErrDryRunEndedEarly):
		return &ExitError{Code: exitDryRunEndedEarly}
	default:
		return &ExitError{Code: exitWorkflowProblems}
	}
}

func newCheckWorkflowCommand(ctx context.Context, env map[string]string, modules []step.Module, runnerSkills RunnerSkills, runnerSandbox RunnerSandbox, registry config.Adapters, refusal GateRefusal) *cobra.Command {
	var dry dryFlags

	var item string

	named := projectCheck{refusal: refusal, registry: registry, modules: modules, runnerSkills: runnerSkills, runnerSandbox: runnerSandbox}

	command := &cobra.Command{
		Use:   "workflow [file]",
		Short: "Check a workflow file and print one line for each problem",
		Long:  checkWorkflowLong,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheckedWorkflow(ctx, cmd, env, named, args, item, dry)
		},
	}

	return addDryRunFlags(named.flags(command), &dry, &item)
}

// flags adds --project and --config to the command.
func (p *projectCheck) flags(command *cobra.Command) *cobra.Command {
	command.Flags().StringVar(&p.project, projectFlag, "", "a project of the config: refuse each call of a builtin that needs a repository when the project has no repository")
	command.Flags().StringVar(&p.folder, configFlag, "", "the config folder for --"+projectFlag+" (default: $"+config.ConfigDirVariable+", then ~/.config/beehest)")

	return command
}

// projectCheck is the project that `check workflow` judges the calls against, and the config folder that holds it. The project is empty when none is named.
type projectCheck struct {
	project  string
	folder   string
	refusal  GateRefusal
	registry config.Adapters
	// runnerSkills judges the skills of a runner. A nil value skips the check of the skills.
	runnerSkills RunnerSkills
	// runnerSandbox judges the sandbox of a runner. A nil value skips the check.
	runnerSandbox RunnerSandbox
	// modules are the step modules of the binary, and checker checks the file against their builtins. The command builds the checker when it runs.
	modules []step.Module
	checker workflow.Checker
}

// find loads the config folder and returns the named project and the runners of the config. An unreadable config or an unknown name prints its problems and exits with code 2.
func (p projectCheck) find(stderr io.Writer, env map[string]string) (config.Project, []model.Runner, error) {
	dir, err := config.FolderPath(env, p.folder)
	if err != nil {
		return config.Project{}, nil, err
	}

	cfg, problems := loadTempChecked(dir, env, p.registry)
	if found, ok := cfg.Projects[p.project]; len(problems) == 0 && ok {
		found.RunnerSkillLoads = p.runnerSkillLoads(cfg.Runners)

		return found, cfg.Runners, nil
	}

	if len(problems) == 0 {
		problems = config.Problems{unknownProject(p.project, cfg)}
	}

	printLines(stderr, problems)

	return config.Project{}, nil, &ExitError{Code: exitProblems}
}

// runnerSkillLoads says for each runner of the config whether its agent CLI has a line that loads a skill before the first turn, as the facts of a real run say.
// The loader of the config refuses a runner whose agent the registry lacks, so each runner here has an entry.
func (p projectCheck) runnerSkillLoads(runners []model.Runner) map[string]bool {
	loads := make(map[string]bool, len(runners))

	for _, runner := range runners {
		loads[runner.Name] = p.registry.Agents[runner.Agent].LoadsSkills
	}

	return loads
}

// fileOf returns the workflow file that the arguments name, or the default file. It first refuses the calls that the named project cannot make.
// It also returns the named project, which is empty when no project is named.
func (p projectCheck) fileOf(stderr io.Writer, env map[string]string, args []string) (string, checkedProject, error) {
	file := defaultWorkflowFile
	if len(args) > 0 {
		file = args[0]
	}

	found, err := p.run(stderr, env, file)

	return file, found, err
}

// checkedProject is the named project of a check, and the check of the skills that a dry run declares. The check is nil when no project is named or the build has no skill reader.
type checkedProject struct {
	model.Project

	skills func(skills []string) string
	// sandbox judges the sandbox of the runner of a step of a dry run. It is nil when no project is named or the build has no check.
	sandbox func(runner string, boxed bool) string
}

// skillCheck returns the check of the declared skills of a dry run against each runner of the config. Each runner gives its own lines, in the order of the config.
// It is nil when the build gives no skill reader, as the adapters check is.
func (p projectCheck) skillCheck(runners []model.Runner) func([]string) string {
	if p.runnerSkills == nil {
		return nil
	}

	return func(skills []string) string {
		var lines []string

		for _, runner := range runners {
			if text := p.runnerSkills(runner, skills); text != "" {
				lines = append(lines, text)
			}
		}

		return strings.Join(lines, "\n")
	}
}

// sandboxCheck returns the check of the sandbox of a step of a dry run of the project. A runner that the config lacks has no answer.
// A call that names no runner gets one from the pool, so it is refused only when each runner of the config refuses it: the text is that of the first one.
// It is nil when the build gives no check.
func (p projectCheck) sandboxCheck(project config.Project, runners []model.Runner) func(string, bool) string {
	if p.runnerSandbox == nil {
		return nil
	}

	why := func(runner model.Runner, boxed bool) string { return p.runnerSandbox(project, runner, boxed) }

	return func(name string, boxed bool) string {
		if name == "" {
			return refusedByEach(runners, boxed, why)
		}

		at := slices.IndexFunc(runners, func(runner model.Runner) bool { return runner.Name == name })
		if at < 0 {
			return ""
		}

		return why(runners[at], boxed)
	}
}

// refusedByEach returns the text of the first runner when why refuses each runner, and "" when one runner can run the step or there is none.
func refusedByEach(runners []model.Runner, boxed bool, why func(model.Runner, bool) string) string {
	var first string

	for _, runner := range runners {
		text := why(runner, boxed)
		if text == "" {
			return ""
		}

		first = cmp.Or(first, text)
	}

	return first
}

// run refuses each call of a builtin that needs a repository when the named project has none. It does nothing when no project is named.
// It returns the named project.
func (p projectCheck) run(stderr io.Writer, env map[string]string, file string) (checkedProject, error) {
	if p.project == "" {
		return checkedProject{}, nil
	}

	project, runners, err := p.find(stderr, env)
	if err != nil {
		return checkedProject{}, err
	}

	found := checkedProject{Project: project.Project, skills: p.skillCheck(runners), sandbox: p.sandboxCheck(project, runners)}

	calls := append(p.refusedCalls(project, file), refusedSubagents(p.checker, p.registry, runners, file)...)
	if len(calls) == 0 {
		return found, nil
	}

	printProblems(stderr, file, calls)

	return found, &ExitError{Code: exitWorkflowProblems}
}

// refusedParentReads lists the item_read calls that read a parent, when the tracker of the project has no parent link between its items.
func refusedParentReads(checker workflow.Checker, registry config.Adapters, project config.Project, file string) []workflow.Diagnostic {
	if !registry.TrackerHasNoParents(project.Tracker) {
		return nil
	}

	return checker.CheckParentReads(file, project.Name, string(project.Tracker), registry.TrackersWithParents())
}

// refusedSubagents lists the agent calls that let a subagent edit files in a step with edits = False, on the runners of the config.
func refusedSubagents(checker workflow.Checker, registry config.Adapters, runners []model.Runner, file string) []workflow.Diagnostic {
	return checker.CheckSubagentEdits(file, func(name string) bool {
		return slices.ContainsFunc(runners, func(runner model.Runner) bool {
			return runner.Name == name && registry.Agents[runner.Agent].SubagentsEdit
		})
	})
}

// refusedCalls lists the calls that the named project cannot make: the git builtins of a project with no repository, a step with sandbox = None in a project with the sandbox on,
// the gates that its sandbox refuses on this machine, and the parent reads of a tracker that has no parent link.
func (p projectCheck) refusedCalls(found config.Project, file string) []workflow.Diagnostic {
	var calls []workflow.Diagnostic

	if !found.HasRepository() {
		calls = p.checker.CheckNoRepository(file, p.project)
	}

	calls = append(calls, p.checker.CheckSandboxNone(file, p.project, found.RunSandboxMode())...)
	calls = append(calls, refusedParentReads(p.checker, p.registry, found, file)...)

	if found.Forge == "" {
		calls = append(calls, p.checker.CheckWaitNeedsForge(file, p.project)...)
	}

	if reason := p.refusal.reason(found, true); reason != "" {
		calls = append(calls, p.checker.CheckSandboxedGates(file, p.project, reason, p.refusal.reason(found, false) != "")...)
	}

	return calls
}

func addDryRunFlags(command *cobra.Command, dry *dryFlags, item *string) *cobra.Command {
	command.Flags().BoolVar(&dry.run, dryRunFlag, false, "after the check, run the file over fakes and print each step")
	command.Flags().StringVar(&dry.fixture, fixtureFlag, "", "with --"+dryRunFlag+", a JSON file that scripts the result of each agent call and gate call by key, such as a review that rejects twice or a gate that is red once")
	command.Flags().IntVar(&dry.pass, dryRunPassFlag, 0, "with --"+dryRunFlag+", walk this pass of a round item, such as 1 for the pass that pass 0 queues with next_pass. The default 0 walks the round item as it starts")
	command.Flags().StringVar(item, dryRunItemFlag, dryRunItemValue, "the item id for --"+dryRunFlag)

	return command
}

func runCheckWorkflow(stderr io.Writer, checker workflow.Checker, file string) error {
	found, unparsed := checker.Check(file)

	for _, note := range checker.Notes(file) {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "note: %s\n", note)
	}

	if len(found) == 0 {
		return nil
	}

	printProblems(stderr, file, found)

	if unparsed {
		return &ExitError{Code: exitProblems}
	}

	return &ExitError{Code: exitWorkflowProblems}
}

func newCheckConfigCommand(ctx context.Context, env map[string]string, adapters func(context.Context, model.Project) error, read SandboxRead, registry config.Adapters, refusal GateRefusal) *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "config",
		Short: "Check the config folder and print one line for each problem",
		Long: "Check runners.star and projects/*.star, and the sandbox_read paths of each project on this machine. Exit 0 when the folder is valid, 2 when it has problems. " +
			"A line that starts with warning: names a sandbox_read path that the agent cannot read. It changes no exit code.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCheckConfig(ctx, cmd.ErrOrStderr(), env, adapters, read, registry, refusal, flag)
		},
	}
	addConfigFlag(command, &flag)

	return command
}

func runCheckConfig(ctx context.Context, stderr io.Writer, env map[string]string, adapters func(context.Context, model.Project) error, read SandboxRead, registry config.Adapters, refusal GateRefusal, flag string) error {
	dir, err := config.FolderPath(env, flag)
	if err != nil {
		return err
	}

	cfg, problems := configProblems(ctx, dir, env, adapters, registry)
	if len(problems) != 0 {
		return refuseConfig(stderr, problems)
	}

	refused, unread := read.judge(cfg)
	if len(refused) != 0 {
		return refuseConfig(stderr, refused)
	}

	printDefaultNotes(stderr, cfg)
	printHostNotes(stderr, cfg, refusal)
	printWarnings(stderr, unread)

	return nil
}

// refuseConfig prints the problems of the config folder and returns the exit for them.
func refuseConfig(stderr io.Writer, problems config.Problems) error {
	printLines(stderr, problems)

	return &ExitError{Code: exitProblems}
}

// configProblems loads the config folder. If the load reports a problem, it stops there. Otherwise it reports the problems of the adapters.
func configProblems(ctx context.Context, dir string, env map[string]string, adapters func(context.Context, model.Project) error, registry config.Adapters) (config.Config, config.Problems) {
	cfg, problems := config.LoadFolder(dir, env, registry)
	if len(problems) != 0 {
		return cfg, problems
	}

	return cfg, slices.Concat(stateProblems(cfg, env), problemOf(checkTempOutsideSource(cfg.Projects, env)), adapterProblems(ctx, cfg, adapters))
}

// loadTempChecked loads the config folder. If the load reports no problem, it refuses a temporary folder inside a source folder.
func loadTempChecked(dir string, env map[string]string, registry config.Adapters) (config.Config, config.Problems) {
	cfg, problems := config.LoadFolder(dir, env, registry)
	if len(problems) == 0 {
		problems = problemOf(checkTempOutsideSource(cfg.Projects, env))
	}

	return cfg, problems
}

// problemOf is the problems of one refusal: none when err is nil.
func problemOf(err error) config.Problems {
	if err != nil {
		return config.Problems{err}
	}

	return nil
}

// stateProblems reports a state folder inside the source folder of a project.
func stateProblems(cfg config.Config, env map[string]string) config.Problems {
	state, err := config.StateDir(env)
	if err != nil {
		// The commands that open the state folder refuse a path that does not resolve.
		return nil
	}

	if err = checkStateOutsideSource(cfg.Projects, state, env); err != nil {
		return config.Problems{err}
	}

	return nil
}

// unknownProject is the refusal for a project name that the config does not hold.
func unknownProject(name string, cfg config.Config) error {
	return fmt.Errorf("no project %q in the config: use one of %s", name, strings.Join(slices.Sorted(maps.Keys(cfg.Projects)), ", "))
}

func printLines(stderr io.Writer, problems config.Problems) {
	for _, problem := range problems {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintln(stderr, problem)
	}
}

// printDefaultNotes prints a note for each project whose file sets no sandbox key, so that the default it runs with is visible.
func printDefaultNotes(stderr io.Writer, cfg config.Config) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		if project := cfg.Projects[name]; project.SandboxUnset {
			// A failed write to stderr has no recovery.
			_, _ = fmt.Fprintf(stderr, "note: project %s sets no sandbox key, so its agent steps run in the sandbox. To run them with no sandbox, write sandbox = \"off\" in %s.\n", name, project.Path)
		}
	}
}

// printHostNotes prints a note for each project that has the sandbox on. A project on a host runs its gate there with no sandbox.
// A project on this machine cannot run its gate when no sandbox enforcer can run here. When one can, a project with no sandbox key
// gets a note that its gate cannot read the home folder there.
func printHostNotes(stderr io.Writer, cfg config.Config, refusal GateRefusal) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		project := cfg.Projects[name]
		if !project.SandboxByDefault() {
			continue
		}

		if project.BuildHost != config.LocalHost {
			// A failed write to stderr has no recovery.
			_, _ = fmt.Fprintf(stderr, "note: project %s builds on the host %s, so its gate runs there with no sandbox. The sandbox covers only a gate that runs on this machine.\n", name, project.BuildHost)

			continue
		}

		switch reason := refusal.reason(project, false); {
		case reason != "":
			_, _ = fmt.Fprintf(stderr, "note: project %s has the sandbox on, but %s\n", name, reason)
		case project.SandboxUnset:
			_, _ = fmt.Fprintf(stderr, "note: project %s sets no sandbox key, so its gate runs in the sandbox on this machine. The gate cannot read the home folder there, "+
				"so a gate tool under it, such as a mise or asdf shim or ~/go/bin, fails. Add the folders of those tools to sandbox_read, or write sandbox = \"off\" in %s.\n", name, project.Path)
		}
	}
}

// printProblems prints one line for each problem and then the count. The check reads the file by
// its name inside its folder, and each line shows the path that the user typed.
func printProblems(stderr io.Writer, file string, found []workflow.Diagnostic) {
	for _, problem := range found {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintln(stderr, problem)
	}

	noun := "problems"
	if len(found) == 1 {
		noun = "problem"
	}

	// A failed write to stderr has no recovery.
	_, _ = fmt.Fprintf(stderr, "%d %s in %s\n", len(found), noun, file)
}

// adapterProblems builds the adapters each project names, in name order, and reports each project that cannot build them.
func adapterProblems(ctx context.Context, cfg config.Config, adapters func(context.Context, model.Project) error) config.Problems {
	var problems config.Problems

	if adapters == nil {
		return problems
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		project := cfg.Projects[name]
		if err := adapters(ctx, project.Project); err != nil {
			// A refusal of a block already holds the file and the position of the call, so the file is not named a second time.
			if !strings.Contains(err.Error(), project.Path) {
				err = fmt.Errorf("%s: %w", project.Path, err)
			}

			problems = append(problems, err)
		}
	}

	return problems
}

func exitCode(err error) int {
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}

	return exitError
}
