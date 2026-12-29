package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/stubgen"
)

const (
	initGateDefault       = "make check"
	initTestReportDefault = "reports/*.xml"
	initNameFlag          = "name"
	initBranchFlag        = "base-branch"
	initGateFlag          = "gate"
	initTestReportFlag    = "test-report"
	initAgentFlag         = "agent"
	initModelFlag         = "model"
	templateModelLine     = `MODEL = "sonnet"`
	templateRunnerLine    = `RUNNER = ""`
	branchPrefix          = "refs/heads/"
	gitNotFound           = 127 // the exit code that the runner reports for a binary that is not on PATH
	dirMode               = 0o700
	fileMode              = 0o600
)

var (
	errNotARepository = errors.New("run beehest init in the top folder of a git repository")
	errGitNotFound    = errors.New("git was not found. Install git and put it on PATH")
)

// projectNamePattern is a project name that is also a file stem: letters, digits, "-", "_" and ".", with no leading dot.
var projectNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

const initLong = "Write the files that a project needs, in the current folder, which must be the top folder of a git repository. " +
	"The project file goes into the config folder as projects/<name>.star, and a folder with no runners.star gets one with a runner of your agent. " +
	"The workflow file " + defaultWorkflowFile + " and the folder prompts go into the repository. " +
	"The agent is --" + initAgentFlag + ", else the default agent of runners.star, else the one agent CLI on PATH. " +
	"The command refuses when a project file, the workflow or a prompt exists, and then it writes nothing. " +
	"The command also writes the editor stubs of the builtins into the config folder, as stubs/. The stubs are generated: init and each engine start replace them."

// initOptions are the flags of init.
type initOptions struct {
	folder     string
	name       string
	branch     string
	gate       string
	testReport string
	agent      string
	model      string
	// checkGate is true with no --gate: init then refuses a repository with no `make check`.
	checkGate bool
}

// initPlan is what init writes and what it says when it has.
type initPlan struct {
	files  []initFile
	folder string
	agent  InitAgent
	model  string
	choice runnerChoice
}

// initFile is a file that init creates.
type initFile struct {
	path string
	data []byte
}

func newInitCommand(ctx context.Context, env map[string]string, info BuildInfo) *cobra.Command {
	var opts initOptions

	command := &cobra.Command{
		Use:   "init",
		Short: "Write a project file, a workflow and its prompts for the current repository",
		Long:  initLong,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.checkGate = !cmd.Flags().Changed(initGateFlag)

			return runInit(ctx, cmd.OutOrStdout(), env, info, opts)
		},
	}
	opts.register(command)

	return command
}

// register adds the flags of init.
func (o *initOptions) register(command *cobra.Command) {
	flags := command.Flags()
	flags.StringVar(&o.folder, configFlag, "", "the config folder (default: $"+config.ConfigDirVariable+", then ~/.config/beehest)")
	flags.StringVar(&o.name, initNameFlag, "", "the project name (default: the name of the repository folder)")
	flags.StringVar(&o.branch, initBranchFlag, "", "the branch that rounds start from (default: the branch that HEAD names)")
	flags.StringVar(&o.gate, initGateFlag, initGateDefault, "the command that judges a change; set it to the test command of the repository")
	flags.StringVar(&o.testReport, initTestReportFlag, initTestReportDefault, "the glob of the JUnit XML files that the gate writes")
	flags.StringVar(&o.agent, initAgentFlag, "", "the agent that does the work (default: the default agent of runners.star, else the one agent CLI on PATH)")
	flags.StringVar(&o.model, initModelFlag, "", "the model of each agent step, by the name that the agent uses")
}

func runInit(ctx context.Context, out io.Writer, env map[string]string, info BuildInfo, opts initOptions) error {
	repo, _ := os.Getwd() //nolint:errcheck // a folder that cannot be read leaves repo empty, and git then refuses it as no top folder of a repository

	plan, err := planInit(ctx, env, info, opts, repo)
	if err != nil {
		return err
	}

	if err := refuseExisting(plan.files); err != nil {
		return err
	}

	written, err := writeInit(plan.files, filepath.Join(plan.folder, stubgen.FolderName), info.Modules)
	if err != nil {
		return err
	}

	_, err = io.WriteString(out, plan.report(written, opts))

	return err
}

// report is the text that init prints: the files, the agent, what the gate must do, and the next command.
func (p initPlan) report(written []string, opts initOptions) string {
	lines := []string{
		"Wrote:\n  " + strings.Join(written, "\n  "),
		fmt.Sprintf("Agent: %s, model %s.", p.agent.Name, p.model),
		fmt.Sprintf("The gate is %q, and it must write JUnit XML to %s. The run tests this before it starts an agent.", opts.gate, opts.testReport),
	}
	if p.agent.OwnSandbox {
		lines = append(lines, p.agent.Title+" runs in its own sandbox, so the project has sandbox = \"off\". The gate runs with no sandbox.")
	}

	if p.choice.newFile {
		lines = append(lines, "No dollar cap is set. Set max_run_budget_usd in "+filepath.Join(p.folder, config.RunnersFileName)+".",
			"A round also needs max_week_budget_usd or allow_uncapped_rounds = True in that file.")
	}

	return strings.Join(append(lines, "Next: beehest doctor"), "\n") + "\n"
}

// planInit returns what init writes, after it checks every input.
func planInit(ctx context.Context, env map[string]string, info BuildInfo, opts initOptions, repo string) (initPlan, error) {
	name, branch, err := repoNames(ctx, opts, repo)
	if err != nil {
		return initPlan{}, err
	}

	plan, err := planAgent(env, info, opts)
	if err != nil {
		return initPlan{}, err
	}

	if err := refuseNoCheck(ctx, repo, opts.checkGate); err != nil {
		return initPlan{}, err
	}

	project := projectFile(repo, branch, opts, plan.agent.OwnSandbox)
	plan.files = plan.targets(filepath.Join(plan.folder, "projects", name+".star"), project, repo)

	return plan, nil
}

// repoNames returns the name of the project and its base branch.
func repoNames(ctx context.Context, opts initOptions, repo string) (string, string, error) {
	name, err := checkInputs(ctx, opts, repo)
	if err != nil {
		return "", "", err
	}

	branch, err := baseBranch(ctx, repo, opts.branch)

	return name, branch, err
}

// planAgent finds the config folder and reads its runners.
func planAgent(env map[string]string, info BuildInfo, opts initOptions) (initPlan, error) {
	folder, err := config.FolderPath(env, opts.folder)
	if err != nil {
		return initPlan{}, err
	}

	runners, err := config.LoadRunners(folder, info.Registry)
	if err != nil {
		return initPlan{}, err
	}

	return info.Agents.plan(folder, runners, opts, env["PATH"])
}

// plan finds the agent, its model and what init does about runners.star.
func (a InitAgents) plan(folder string, runners []model.Runner, opts initOptions, path string) (initPlan, error) {
	agent, err := a.chosen(opts.agent, runners, path)
	if err != nil {
		return initPlan{}, err
	}

	modelName, err := modelOf(agent, opts.model)
	if err != nil {
		return initPlan{}, err
	}

	choice, err := a.choiceOf(agent, runners, filepath.Join(folder, config.RunnersFileName))

	return initPlan{folder: folder, agent: agent, model: modelName, choice: choice}, err
}

// checkInputs refuses a folder that is not the top folder of a repository, an unusable name and an empty gate or test report. It returns the project name.
func checkInputs(ctx context.Context, opts initOptions, repo string) (string, error) {
	// Git prints "true" and the path below the top of the work tree, so only the top prints "true" alone; a bare repository or a .git folder prints "false".
	answer, err := askGit(ctx, repo, errNotARepository, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		return "", err
	}

	if answer != "true" {
		return "", errNotARepository
	}

	name, err := projectName(repo, opts.name)
	if err != nil {
		return "", err
	}

	return name, errors.Join(requireText(initGateFlag, opts.gate), requireText(initTestReportFlag, opts.testReport))
}

// requireText refuses an empty or blank flag value, with the words of check config for the same key.
func requireText(flag, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("`%s` must be a non-empty string. Set it with --%s", strings.ReplaceAll(flag, "-", "_"), flag)
	}

	return nil
}

// targets returns the project file, each file of the template with the paths that they get, and runners.star when the folder has none.
func (p initPlan) targets(projectPath, project, repo string) []initFile {
	files := []initFile{{path: projectPath, data: []byte(project)}}

	for _, file := range readTemplate() {
		data := file.data
		if file.path == defaultWorkflowFile {
			data = workflowFor(data, p.model, p.choice.runner)
		}

		files = append(files, initFile{path: filepath.Join(repo, filepath.FromSlash(file.path)), data: data})
	}

	if p.choice.newFile {
		files = append(files, initFile{path: filepath.Join(p.folder, config.RunnersFileName), data: []byte(runnersText(p.agent, p.model))})
	}

	return files
}

// workflowFor returns the workflow of the template with the model and the runner of this setup.
func workflowFor(data []byte, modelName, runner string) []byte {
	text := strings.Replace(string(data), templateModelLine, "MODEL = "+starlark.String(modelName).String(), 1)

	return []byte(strings.Replace(text, templateRunnerLine, "RUNNER = "+starlark.String(runner).String(), 1))
}

// projectName returns the named project, else the name of the repository folder. The name is a file stem, so it must be a plain name.
func projectName(repo, named string) (string, error) {
	name := named
	if name == "" {
		name = filepath.Base(repo)
	}

	if !projectNamePattern.MatchString(name) {
		return "", fmt.Errorf("%q is not a usable project name: use letters, digits, \"-\", \"_\" and \".\", and no leading dot. Pass a name with --%s", name, initNameFlag)
	}

	return name, nil
}

// projectFile returns the text of a project file. starlark.String quotes each value, so a quote or a newline in a flag cannot break the file.
func projectFile(repo, branch string, opts initOptions, ownSandbox bool) string {
	sandbox := model.SandboxOn
	if ownSandbox {
		sandbox = model.SandboxOff
	}

	return fmt.Sprintf("project(\n    source = %s,\n    base_branch = %s,\n    sandbox = %s,\n    gate = %s,\n    test_report = %s,\n)\n",
		starlark.String(repo).String(), starlark.String(branch).String(), starlark.String(sandbox).String(), starlark.String(opts.gate).String(), starlark.String(opts.testReport).String())
}

// baseBranch returns the named branch, else the branch that HEAD of the repository names. Git reads the ref, so any ref storage works.
func baseBranch(ctx context.Context, repo, named string) (string, error) {
	if named != "" {
		return named, nil
	}

	refused := fmt.Errorf("HEAD of the repository names no branch. Pass the branch that rounds start from with --%s", initBranchFlag)

	head, err := askGit(ctx, repo, refused, "symbolic-ref", "HEAD")
	if err != nil {
		return "", err
	}

	branch, isBranch := strings.CutPrefix(head, branchPrefix)
	if !isBranch || branch == "" {
		return "", refused
	}

	return branch, nil
}

// askGit runs git in repo and returns its trimmed output. A git that is not on PATH gives errGitNotFound; any other failure gives refused.
func askGit(ctx context.Context, repo string, refused error, args ...string) (string, error) {
	result := gitexec.New(repo, proc.DefaultTimeout).Run(proc.WithReadOnly(ctx), args)

	switch {
	case result.ExitCode == gitNotFound:
		return "", errGitNotFound
	case result.ExitCode != 0 || result.SetupErr != nil:
		return "", refused
	}

	return strings.TrimSpace(result.Stdout), nil
}

// refuseExisting fails when any file exists, and names each one. A symbolic link counts as a file, also a dangling one, because Lstat does not follow it.
func refuseExisting(files []initFile) error {
	var existing []string

	for _, file := range files {
		if _, err := os.Lstat(file.path); err == nil {
			existing = append(existing, file.path)
		}
	}

	if len(existing) > 0 {
		return fmt.Errorf("these files exist: %s. Init never replaces a file, so no file was written. Move them away, or edit them by hand", strings.Join(existing, ", "))
	}

	return nil
}

// createFiles writes each file, never over an existing one, and returns the paths that it wrote. A failure names the files already written; nothing is rolled back.
func createFiles(files []initFile) ([]string, error) {
	var written []string

	for _, file := range files {
		if err := createFile(file); err != nil {
			return nil, alreadyWritten(err, written)
		}

		written = append(written, file.path)
	}

	return written, nil
}

// writeInit creates the files, then brings the stubs folder up to date. It returns the paths that it wrote, stubs included.
func writeInit(files []initFile, stubsFolder string, modules []step.Module) ([]string, error) {
	written, err := createFiles(files)
	if err != nil {
		return nil, err
	}

	stubs, err := stubgen.Sync(stubsFolder, modules)
	written = append(written, stubs...)

	if err != nil {
		return nil, alreadyWritten(err, written)
	}

	return written, nil
}

// alreadyWritten adds the files that init has already written to the error that stops it. It returns the error as it is when init wrote no file.
func alreadyWritten(err error, written []string) error {
	if len(written) == 0 {
		return err
	}

	return fmt.Errorf("%w. These files are already written: %s", err, strings.Join(written, ", "))
}

// createFile makes the folders of a file, then creates the file with O_EXCL so it never replaces one. Folders and files are private to the user.
func createFile(file initFile) error {
	if err := os.MkdirAll(filepath.Dir(file.path), dirMode); err != nil {
		return fmt.Errorf("make the folder of %s: %w", file.path, err)
	}

	handle, err := os.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return fmt.Errorf("create %s: %w", file.path, err)
	}

	_, err = handle.Write(file.data)

	return errors.Join(err, handle.Close())
}
